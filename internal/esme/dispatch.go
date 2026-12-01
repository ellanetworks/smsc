package esme

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/ellanetworks/smsc/internal/db"
	"github.com/ellanetworks/smsc/internal/tracing"
	"github.com/ellanetworks/smsc/smpp"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const (
	maxWait         = time.Minute
	dispatchBackoff = time.Second
	window          = smpp.DefaultWindow
	claimLease      = 2 * time.Minute
)

// SMPP 3.4 section 5.2.14
const emergencyPriority = 3

const (
	emergencyRetries         = 3
	emergencyResponseTimeout = 5 * time.Second
)

func (s *Service) NotificationsQueued() {
	s.init()
	s.wakeDispatcher()
}

func (s *Service) wakeDispatcher() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) Run(ctx context.Context) {
	s.init()

	for ctx.Err() == nil {
		wait := s.dispatch(ctx)

		timer := time.NewTimer(wait)

		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-timer.C:
		}

		timer.Stop()
	}
}

func (s *Service) Wait(ctx context.Context) error {
	done := make(chan struct{})

	go func() {
		s.sends.Wait()

		s.mu.Lock()
		s.stopping = true
		s.mu.Unlock()

		s.records.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) Expire(ctx context.Context) {
	s.init()

	expired, err := s.Store.ExpireNotifications(ctx, s.Now())
	if err != nil {
		if ctx.Err() == nil {
			s.Logger.ErrorContext(ctx, "failed to expire SMPP notifications", slog.Any("error", err))
		}

		return
	}

	for t, n := range expired {
		s.Metrics.notified(t, db.NotificationExpired, n)
	}

	mo, err := s.Store.ExpireMODeliveries(ctx, s.Now())
	if err != nil {
		if ctx.Err() == nil {
			s.Logger.ErrorContext(ctx, "failed to expire MO deliveries", slog.Any("error", err))
		}

		return
	}

	s.Metrics.notified(db.NotificationMO, db.NotificationExpired, mo)
}

func (s *Service) dispatch(ctx context.Context) time.Duration {
	now := s.Now()
	wait := maxWait

	for esmeID, sessions := range s.receivers() {
		free := 0
		for _, sess := range sessions {
			free += window - sess.inflight
		}

		if free > 0 {
			due, err := s.Store.ClaimNotifications(ctx, s.Node, esmeID, now, claimLease, free)
			if err != nil {
				if ctx.Err() == nil {
					s.Logger.WarnContext(ctx, "failed to claim the due SMPP notifications", slog.Any("error", err))
				}

				return dispatchBackoff
			}

			for _, n := range due {
				sess := s.reserve(sessions)
				if sess == nil {
					s.giveBack(context.WithoutCancel(ctx), n)
					continue
				}

				s.sends.Go(func() {
					s.send(context.WithoutCancel(ctx), sess, n)
					s.release(sess)
					s.wakeDispatcher()
				})
			}
		}

		next, ok, err := s.Store.NextNotificationAt(ctx, esmeID, now)
		if err != nil {
			s.Logger.ErrorContext(ctx, "failed to read the next SMPP notification", slog.Any("error", err))
			return dispatchBackoff
		}

		if ok && next.After(now) {
			wait = min(wait, next.Sub(now))
		}
	}

	return wait
}

type receiverSlot struct {
	sess     *Session
	inflight int
}

func (s *Service) receivers() map[int64][]receiverSlot {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := map[int64][]receiverSlot{}

	for _, sess := range s.sessions {
		if sess.conn != nil && !sess.closed && sess.BindType.receives() {
			out[sess.ESME.ID] = append(out[sess.ESME.ID], receiverSlot{sess: sess, inflight: sess.inflight})
		}
	}

	return out
}

func (s *Service) reserve(slots []receiverSlot) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()

	var best *Session

	for _, slot := range slots {
		sess := slot.sess
		if sess.closed || sess.inflight >= window {
			continue
		}

		if best == nil || sess.inflight < best.inflight {
			best = sess
		}
	}

	if best != nil {
		best.inflight++
	}

	return best
}

func (s *Service) release(sess *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess.inflight--
}

// SMPP 3.4 section 4.6.2
// SMPP 3.4 section 7.2
func (s *Service) send(ctx context.Context, sess *Session, n db.Notification) {
	log := s.Logger.With(slog.String("system_id", sess.ESME.SystemID), slog.Int64("message_id", n.Message.ID),
		slog.String("type", string(n.Type)))

	d, err := deliverSM(n)
	if n.EmergencyServiceID != 0 && (errors.Is(err, errNoUserData) || errors.Is(err, errUndecodable)) {
		log.WarnContext(ctx, "failed to make a deliver_sm of an emergency text; it goes to the next ESME",
			slog.Any("error", err))
		s.failover(ctx, log, n)

		return
	}

	if errors.Is(err, errNoUserData) {
		s.close(ctx, log, n, db.NotificationNoUserData)
		return
	}

	if errors.Is(err, errUndecodable) {
		log.ErrorContext(ctx, "failed to make a deliver_sm of a routed message; it fails", slog.Any("error", err))
		s.close(ctx, log, n, db.NotificationNoUserData)

		return
	}

	if err != nil {
		log.ErrorContext(ctx, "failed to make an SMPP notification", slog.Any("error", err))
		s.retry(ctx, log, n)

		return
	}

	s.mu.Lock()
	conn := sess.conn
	s.mu.Unlock()

	ctx, span := s.startSpan(ctx, trace.SpanKindClient, smpp.CmdDeliverSM, sess, tracing.Links(n.Message.TraceParent)...)
	deliverCtx := ctx

	if n.EmergencyServiceID != 0 {
		wait := min(emergencyResponseTimeout, n.ExpiresAt.Sub(s.Now()))
		if wait <= 0 {
			span.End()
			return
		}

		var cancel context.CancelFunc

		deliverCtx, cancel = context.WithTimeout(ctx, wait)
		defer cancel()
	}

	started := s.Now()
	status, err := conn.Deliver(deliverCtx, d)
	elapsed := s.Now().Sub(started)
	result := deliverOutcome(status, err)
	s.Metrics.deliverAttempt(n.Type, result, elapsed)

	endDeliverSpan(span, status, err)

	switch result {
	case deliverClosed:
		log.DebugContext(ctx, "deliver_sm on a session that ended", slog.Any("error", err))

		s.mu.Lock()
		sess.closed = true
		s.mu.Unlock()

		s.giveBack(ctx, n)
	case deliverTimeout:
		log.DebugContext(ctx, "deliver_sm unanswered", slog.Any("error", err))

		if n.EmergencyServiceID != 0 {
			s.failover(ctx, log, n)
			return
		}

		s.retry(ctx, log, n)
	case deliverCanceled, deliverNack, deliverError:
		log.DebugContext(ctx, "deliver_sm failed", slog.Any("error", err))
		s.retry(ctx, log, n)
	case deliverAcknowledged:
		s.close(ctx, log, n, db.NotificationAcknowledged)
	case deliverRejected:
		log.InfoContext(ctx, "deliver_sm rejected", slog.String("status", status.String()))

		if n.EmergencyServiceID != 0 {
			s.failover(ctx, log, n)
			return
		}

		s.close(ctx, log, n, db.NotificationRejected)
	default:
		if n.EmergencyServiceID != 0 && !temporaryRefusal(status) {
			log.InfoContext(ctx, "deliver_sm of an emergency text refused", slog.String("status", status.String()))
			s.failover(ctx, log, n)

			return
		}

		log.DebugContext(ctx, "deliver_sm refused for now", slog.String("status", status.String()))
		s.retry(ctx, log, n)
	}
}

func deliverOutcome(status smpp.CommandStatus, err error) deliverResult {
	var (
		stateErr  *smpp.StateError
		statusErr *smpp.StatusError
	)

	switch {
	case errors.Is(err, smpp.ErrClosed) || errors.As(err, &stateErr):
		return deliverClosed
	case errors.Is(err, smpp.ErrResponseTimeout) || errors.Is(err, context.DeadlineExceeded):
		return deliverTimeout
	case errors.Is(err, context.Canceled):
		return deliverCanceled
	case errors.As(err, &statusErr) && statusErr.Command == smpp.CmdGenericNack:
		return deliverNack
	case err != nil:
		return deliverError
	case status == smpp.StatusOK:
		return deliverAcknowledged
	case status == smpp.StatusXPAppn || status == smpp.StatusXRAppn:
		return deliverRejected
	default:
		return deliverRefused
	}
}

func (s *Service) close(ctx context.Context, log *slog.Logger, n db.Notification, result db.NotificationResult) {
	var err error

	if n.Type == db.NotificationMO {
		err = s.Store.CloseMODelivery(ctx, n.ID, result, s.Now())
	} else {
		err = s.Store.CloseNotification(ctx, n.ID, result)
	}

	if errors.Is(err, db.ErrNotFound) {
		return
	}

	if err != nil {
		log.ErrorContext(ctx, "failed to store the outcome of an SMPP notification", slog.Any("error", err))
		return
	}

	if n.EmergencyServiceID != 0 && result == db.NotificationAcknowledged {
		log.InfoContext(ctx, "emergency text closed", slog.String("outcome", string(db.EmergencyDelivered)))
	}

	s.Metrics.notified(n.Type, result, 1)
}

// SMPP 5.0 section 4.7.6
func temporaryRefusal(status smpp.CommandStatus) bool {
	return status == smpp.StatusThrottled || status == smpp.StatusXTAppn || status == smpp.StatusSysErr
}

func (s *Service) failover(ctx context.Context, log *slog.Logger, n db.Notification) {
	r, err := s.Store.FailoverEmergency(ctx, n.ID, n.ESMEPosition, s.Now())
	if err != nil {
		log.ErrorContext(ctx, "failed to move an emergency text to its next ESME", slog.Any("error", err))
		return
	}

	if r.FailedOver {
		log.WarnContext(ctx, "an emergency text goes to the next ESME of its service", slog.String("service", r.Service))
	}

	if r.Outcome != "" {
		logEmergencyOutcome(ctx, s.Logger, r)
	}
}

func logEmergencyOutcome(ctx context.Context, log *slog.Logger, r db.EmergencyResult) {
	log.InfoContext(ctx, "emergency text closed", slog.Int64("message_id", r.MessageID), slog.String("service", r.Service),
		slog.String("outcome", string(r.Outcome)),
		slog.String("reason", string(r.Reason)))
}

func (s *Service) SweepEmergencies(ctx context.Context) {
	s.init()

	results, err := s.Store.SweepEmergencies(ctx, s.Now())
	if err != nil {
		if ctx.Err() == nil {
			s.Logger.ErrorContext(ctx, "failed to check emergency texts against their deadline and ESMEs",
				slog.Any("error", err))
		}

		return
	}

	for _, r := range results {
		if r.FailedOver {
			s.Logger.WarnContext(ctx, "an emergency text goes to the next ESME of its service: its ESME is not bound",
				slog.Int64("message_id", r.MessageID), slog.String("service", r.Service))
		}

		if r.Outcome != "" {
			logEmergencyOutcome(ctx, s.Logger, r)
		}
	}
}

func (s *Service) retry(ctx context.Context, log *slog.Logger, n db.Notification) {
	var err error

	if n.EmergencyServiceID != 0 {
		if n.Attempts+1 >= emergencyRetries {
			s.failover(ctx, log, n)
			return
		}

		err = s.Store.RetryMODelivery(ctx, n.ID, s.Now().Add(time.Second<<n.Attempts), s.Node)
		if err != nil {
			log.ErrorContext(ctx, "failed to schedule an emergency text again", slog.Any("error", err))
		}

		return
	}

	if n.Type == db.NotificationMO {
		err = s.Store.RetryMODelivery(ctx, n.ID, s.Now().Add(retryDelay(n.Attempts)), s.Node)
	} else {
		err = s.Store.RetryNotification(ctx, n.ID, s.Now().Add(retryDelay(n.Attempts)), s.Node)
	}

	if err != nil {
		log.ErrorContext(ctx, "failed to schedule an SMPP notification again", slog.Any("error", err))
	}
}

func endDeliverSpan(span trace.Span, status smpp.CommandStatus, err error) {
	var stateErr *smpp.StateError

	switch {
	case errors.Is(err, smpp.ErrClosed) || errors.As(err, &stateErr):
		endSpan(span, nil, "session_closed", err)
	case errors.Is(err, smpp.ErrResponseTimeout) || errors.Is(err, context.DeadlineExceeded):
		endSpan(span, nil, "timeout", err)
	case errors.Is(err, context.Canceled):
		endSpan(span, nil, "canceled", err)
	case err != nil:
		endSpan(span, nil, semconv.ErrorTypeOther.Value.AsString(), err)
	case status != smpp.StatusOK:
		endSpan(span, &status, statusErrorType(status), nil)
	default:
		endSpan(span, &status, "", nil)
	}
}

func statusErrorType(status smpp.CommandStatus) string {
	if name := status.String(); strings.HasPrefix(name, "ESME_") {
		return name
	}

	return semconv.ErrorTypeOther.Value.AsString()
}

func (s *Service) giveBack(ctx context.Context, n db.Notification) {
	var err error

	if n.Type == db.NotificationMO {
		err = s.Store.ReleaseMODelivery(ctx, n.ID, s.Node, s.Now())
	} else {
		err = s.Store.ReleaseNotification(ctx, n.ID, s.Node, s.Now())
	}

	if err != nil {
		s.Logger.DebugContext(ctx, "failed to give back an SMPP notification; it is retried when its claim ends",
			slog.Int64("message_id", n.Message.ID), slog.Any("error", err))
	}
}
