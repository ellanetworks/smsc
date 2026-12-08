package sgd

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/ellanetworks/core/diameter"
	"github.com/ellanetworks/core/diameter/sgd"
	"github.com/ellanetworks/core/diameter/tgpp"
	"github.com/ellanetworks/smsc/internal/db"
	"github.com/ellanetworks/smsc/internal/intake"
	"github.com/ellanetworks/smsc/internal/settings"
	"github.com/ellanetworks/smsc/internal/tpdu"
)

type MessageStore interface {
	CreateMessage(ctx context.Context, m db.NewMessage) (int64, error)
}

type emergencyNumbers interface {
	IsEmergencyNumber(ctx context.Context, number string, aml bool) (bool, error)
}

type Handler struct {
	Identity func() diameter.Identity
	Settings func() settings.Settings
	Store    MessageStore
	Stored   func()
	Received *intake.Received
	Now      func() time.Time
	Logger   *slog.Logger
}

func (h *Handler) ServeDiameter(ctx context.Context, _ *diameter.Conn, req *diameter.Message) *diameter.Message {
	if req.CommandCode != sgd.CommandMOForwardShortMessage {
		return h.answer(req, diameter.ResultCommandUnsupported)
	}

	return h.moForwardShortMessage(ctx, req)
}

func (h *Handler) moForwardShortMessage(ctx context.Context, req *diameter.Message) *diameter.Message {
	result := intake.Rejected

	defer func() { h.Received.Add(intake.OriginMobile, result, 1) }()

	if err := sgd.CheckMOForwardShortMessage(req); err != nil {
		return tgpp.NewErrorAnswer(req, h.Identity(), err)
	}

	if _, ok := req.Find(tgpp.AVPSMSMICorrelationID, tgpp.VendorID); ok {
		return h.experimental(req, tgpp.ResultErrorFacilityNotSupported)
	}

	scAddress, _ := req.Find(tgpp.AVPSCAddress, tgpp.VendorID)

	scDigits, err := tgpp.DecodeE164(scAddress.Data)
	if err != nil {
		return h.invalidAVP(req, scAddress)
	}

	current := h.Settings()

	if scDigits != current.Operator.ServiceCentreAddress {
		return h.deliveryFailure(req, sgd.CauseUnknownServiceCentre, nil)
	}

	userIdentifier, _ := req.Find(tgpp.AVPUserIdentifier, tgpp.VendorID)

	user, err := tgpp.ParseUserIdentifier(userIdentifier)
	if err != nil {
		return h.invalidAVP(req, userIdentifier)
	}

	originator := user.MSISDN
	if originator == "" {
		return h.deliveryFailure(req, sgd.CauseUserNotSCUser, nil)
	}

	smRPUI, _ := req.Find(sgd.AVPSMRPUI, tgpp.VendorID)
	if len(smRPUI.Data) > sgd.MaxSMRPUILength {
		return h.invalidAVP(req, smRPUI)
	}

	receivedAt := h.Now()

	submit, err := tpdu.DecodeSubmit(smRPUI.Data)
	if err != nil {
		return h.submitRejected(ctx, req, submitFailureCause(smRPUI.Data, err), receivedAt)
	}

	if submit.Destination.Digits == "" || submit.Destination.TypeOfNumber == tpdu.TypeOfNumberAlphanumeric {
		return h.submitRejected(ctx, req, tpdu.FailureInvalidSMEAddress, receivedAt)
	}

	recipient := submit.Destination.Digits

	if db.ServedByHSS(submit.Destination.TypeOfNumber) {
		if recipient, err = current.Operator.Numbering.International(submit.Destination.TypeOfNumber,
			submit.Destination.Digits); err != nil || !tgpp.ValidE164(recipient) {
			if !h.emergencyNumber(ctx, submit.Destination, tpdu.IsAML(smRPUI.Data)) {
				return h.submitRejected(ctx, req, tpdu.FailureInvalidSMEAddress, receivedAt)
			}

			recipient, _, _ = strings.Cut(submit.Destination.Digits, "#")
		}
	}

	if tpdu.RequestsTelematicInterworking(submit.ProtocolIdentifier) {
		return h.submitRejected(ctx, req, tpdu.FailureTelematicInterworkingNotSupported, receivedAt)
	}

	if tpdu.IsDeviceTrigger(submit.ProtocolIdentifier) {
		return h.submitRejected(ctx, req, tpdu.FailureUnspecifiedTPPID, receivedAt)
	}

	expiresAt, hasValidity, err := submit.Expiry(receivedAt)
	if err != nil {
		return h.submitRejected(ctx, req, tpdu.FailureValidityPeriodNotSupported, receivedAt)
	}

	if !hasValidity {
		expiresAt = receivedAt.Add(current.Delivery.DefaultValidity)
	}

	id, err := h.Store.CreateMessage(withRequestID(ctx, req), db.NewMessage{
		Originator: db.Address{
			Digits:        originator,
			TypeOfNumber:  tpdu.TypeOfNumberInternational,
			NumberingPlan: tpdu.NumberingPlanISDN,
		},
		Recipient: db.Address{
			Digits:        submit.Destination.Digits,
			TypeOfNumber:  submit.Destination.TypeOfNumber,
			NumberingPlan: submit.Destination.NumberingPlan,
		},
		MSISDN:             recipient,
		Origin:             db.OriginMobile,
		IMSI:               user.IMSI,
		MessageReference:   submit.MessageReference,
		ProtocolIdentifier: submit.ProtocolIdentifier,
		RejectDuplicates:   submit.RejectDuplicates,
		Replace:            tpdu.IsReplaceType(submit.ProtocolIdentifier),
		TPDU:               smRPUI.Data,
		SingleShot:         submit.SingleShot(),
		SubmittedAt:        receivedAt,
		ExpiresAt:          expiresAt,
		ReportReplaced:     true,
	})
	if errors.Is(err, db.ErrDuplicate) {
		return h.submitRejected(ctx, req, tpdu.FailureRejectedDuplicate, receivedAt)
	}

	if errors.Is(err, db.ErrNoRoute) {
		return h.submitRejected(ctx, req, tpdu.FailureInvalidSMEAddress, receivedAt)
	}

	if errors.Is(err, db.ErrMobileOTA) {
		h.Logger.WarnContext(ctx, "refused a mobile-originated short message for the device of a subscriber",
			slog.String("originator", originator), slog.String("recipient", recipient),
			slog.Int("protocol_identifier", int(submit.ProtocolIdentifier)))

		return h.submitRejected(ctx, req, tpdu.FailureUnspecifiedTPPID, receivedAt)
	}

	if err != nil {
		result = intake.Error

		h.Logger.ErrorContext(ctx, "failed to store mobile-originated short message", slog.Any("error", err))

		return h.deliveryFailure(req, sgd.CauseSCCongestion, h.submitReport(ctx, tpdu.FailureSCSystemFailure, receivedAt))
	}

	result = intake.Accepted

	if h.Stored != nil {
		h.Stored()
	}

	h.Logger.DebugContext(ctx, "accepted mobile-originated short message",
		slog.Int64("message_id", id), slog.String("originator", originator), slog.String("recipient", recipient))

	return h.answer(req, diameter.ResultSuccess)
}

func submitFailureCause(b []byte, err error) byte {
	switch {
	case errors.Is(err, tpdu.ErrUnsupportedAddress):
		return tpdu.FailureInvalidSMEAddress
	case errors.Is(err, tpdu.ErrUnsupportedValidityPeriod):
		return tpdu.FailureValidityPeriodNotSupported
	case errors.Is(err, tpdu.ErrUnsupportedMessageType):
		if mti, _ := tpdu.MessageType(b); mti == tpdu.MessageTypeCommand {
			return tpdu.FailureCommandUnsupported
		}

		return tpdu.FailureTPDUNotSupported
	default:
		return tpdu.FailureUnspecified
	}
}

func (h *Handler) submitRejected(ctx context.Context, req *diameter.Message, failureCause byte, receivedAt time.Time) *diameter.Message {
	return h.deliveryFailure(req, sgd.CauseInvalidSMEAddress, h.submitReport(ctx, failureCause, receivedAt))
}

func (h *Handler) submitReport(ctx context.Context, failureCause byte, receivedAt time.Time) []byte {
	report, err := tpdu.EncodeSubmitReportError(failureCause, receivedAt)
	if err != nil {
		h.Logger.ErrorContext(ctx, "failed to encode SMS-SUBMIT-REPORT", slog.Any("error", err))
		return nil
	}

	return report
}

func (h *Handler) answer(req *diameter.Message, resultCode uint32) *diameter.Message {
	return tgpp.NewAnswer(req, h.Identity(), resultCode)
}

func (h *Handler) experimental(req *diameter.Message, resultCode uint32) *diameter.Message {
	return tgpp.NewExperimentalAnswer(req, h.Identity(), resultCode)
}

func (h *Handler) invalidAVP(req *diameter.Message, offending diameter.AVP) *diameter.Message {
	ans := h.answer(req, diameter.ResultInvalidAVPValue)
	ans.AVPs = append(ans.AVPs, diameter.FailedAVP(offending))

	return ans
}

func (h *Handler) deliveryFailure(req *diameter.Message, cause sgd.DeliveryFailureCause, diagnostic []byte) *diameter.Message {
	ans, err := sgd.NewDeliveryFailureAnswer(req, h.Identity(), cause, diagnostic)
	if err != nil {
		return h.answer(req, diameter.ResultUnableToComply)
	}

	return ans
}

func withRequestID(ctx context.Context, req *diameter.Message) context.Context {
	sessionID, ok := req.Find(diameter.AVPSessionID, 0)
	if !ok || len(sessionID.Data) == 0 {
		return ctx
	}

	originHost, ok := req.Find(diameter.AVPOriginHost, 0)
	if !ok || len(originHost.Data) == 0 {
		return ctx
	}

	var e2e [4]byte
	binary.BigEndian.PutUint32(e2e[:], req.EndToEndID)

	return db.WithRequestID(ctx, db.RequestIDOf(originHost.Data, sessionID.Data, e2e[:]))
}

func (h *Handler) emergencyNumber(ctx context.Context, a tpdu.Address, aml bool) bool {
	numbers, ok := h.Store.(emergencyNumbers)
	if !ok || a.TypeOfNumber == tpdu.TypeOfNumberInternational {
		return false
	}

	number, _, _ := strings.Cut(a.Digits, "#")

	found, err := numbers.IsEmergencyNumber(ctx, number, aml)
	if err != nil {
		h.Logger.WarnContext(ctx, "failed to check for an emergency number", slog.Any("error", err))
	}

	return found
}
