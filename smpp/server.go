package smpp

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

var (
	ErrServerClosed = errors.New("smpp: server closed")
	ErrNoSession    = errors.New("smpp: no session bound")
)

type BindRequest struct {
	Bind       *Bind
	Session    *Session
	RemoteAddr net.Addr
	TLS        bool
}

type BindOutcome struct {
	Status      CommandStatus
	Account     string
	Data        any
	MaxSessions int
	Reason      string
	Err         error
}

type ServerConfig struct {
	SystemID          string
	TLS               *tls.Config
	Session           SessionConfig
	Authenticate      func(ctx context.Context, req BindRequest) BindOutcome
	Handler           Handler
	OnBound, OnClosed func(*Session)
	OnDecodeError     func(s *Session, h Header, err error)
	OnRefused         func(s *Session, h Header, status CommandStatus)
	Logger            *slog.Logger

	MaxPendingConns        int
	MaxPendingConnsPerAddr int
}

const (
	DefaultMaxPendingConns        = 512
	DefaultMaxPendingConnsPerAddr = 16
)

type Server struct {
	cfg    ServerConfig
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	closing   bool
	listeners map[net.Listener]struct{}
	sessions  map[uint64]*Session
	accounts  map[string]map[uint64]*Session
	reserved  map[uint64]string
	next      uint64
	wg        sync.WaitGroup

	pending     int
	pendingFrom map[netip.Prefix]int
}

type admission struct {
	s    *Server
	from netip.Prefix
	once sync.Once
}

func (a *admission) release() {
	a.once.Do(func() {
		a.s.mu.Lock()
		defer a.s.mu.Unlock()

		a.s.pending--

		if a.s.pendingFrom[a.from]--; a.s.pendingFrom[a.from] <= 0 {
			delete(a.s.pendingFrom, a.from)
		}
	})
}

func (s *Server) admit(c net.Conn) (*admission, bool) {
	from := sourcePrefix(c.RemoteAddr())

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.pending >= s.cfg.MaxPendingConns || s.pendingFrom[from] >= s.cfg.MaxPendingConnsPerAddr {
		return nil, false
	}

	s.pending++
	s.pendingFrom[from]++

	return &admission{s: s, from: from}, true
}

func sourcePrefix(addr net.Addr) netip.Prefix {
	ta, ok := addr.(*net.TCPAddr)
	if !ok {
		return netip.Prefix{}
	}

	ip := ta.AddrPort().Addr().Unmap().WithZone("")
	if ip.Is4() {
		return netip.PrefixFrom(ip, 32)
	}

	p, _ := ip.Prefix(64)

	return p
}

func NewServer(cfg ServerConfig) (*Server, error) {
	switch {
	case cfg.SystemID == "" || len(cfg.SystemID) >= maxSystemID:
		return nil, fmt.Errorf("smpp: system_id %q must be 1 to %d characters", cfg.SystemID, maxSystemID-1)
	case cfg.Authenticate == nil:
		return nil, errors.New("smpp: Authenticate is required")
	case cfg.Handler == nil:
		return nil, errors.New("smpp: Handler is required")
	}

	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}

	if cfg.Session.Logger == nil {
		cfg.Session.Logger = cfg.Logger
	}

	if cfg.MaxPendingConns <= 0 {
		cfg.MaxPendingConns = DefaultMaxPendingConns
	}

	if cfg.MaxPendingConnsPerAddr <= 0 {
		cfg.MaxPendingConnsPerAddr = DefaultMaxPendingConnsPerAddr
	}

	ctx, cancel := context.WithCancel(context.Background())

	return &Server{
		cfg: cfg, log: cfg.Logger, ctx: ctx, cancel: cancel, listeners: map[net.Listener]struct{}{}, sessions: map[uint64]*Session{},
		accounts: map[string]map[uint64]*Session{}, reserved: map[uint64]string{}, pendingFrom: map[netip.Prefix]int{},
	}, nil
}

func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}

	return s.Serve(l)
}

func (s *Server) Serve(l net.Listener) error {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()

		_ = l.Close()

		return ErrServerClosed
	}

	s.listeners[l] = struct{}{}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.listeners, l)
		s.mu.Unlock()

		_ = l.Close()
	}()

	backoff := 5 * time.Millisecond

	for {
		c, err := l.Accept()
		if err != nil {
			s.mu.Lock()
			closing := s.closing
			s.mu.Unlock()

			if closing {
				return ErrServerClosed
			}

			if errors.Is(err, net.ErrClosed) {
				return err
			}

			s.log.Warn("SMPP accept failed", slog.Any("error", err), slog.Duration("retry_in", backoff))

			time.Sleep(backoff)
			backoff = min(2*backoff, time.Second)

			continue
		}

		backoff = 5 * time.Millisecond

		a, ok := s.admit(c)
		if !ok {
			s.log.Debug("SMPP connection refused: too many connections not bound",
				slog.String("remote", c.RemoteAddr().String()))

			_ = c.Close()

			continue
		}

		s.wg.Add(1)

		go func() {
			defer s.wg.Done()
			defer a.release()

			s.serveConn(c, a)
		}()
	}
}

func (s *Server) serveConn(c net.Conn, a *admission) {
	isTLS := false
	sessionCfg := s.cfg.Session

	if s.cfg.TLS != nil {
		tc := tls.Server(c, s.cfg.TLS)
		initTimeout := sessionCfg.withDefaults().SessionInitTimeout

		timeout := initTimeout
		if timeout == 0 {
			timeout = DefaultSessionInitTimeout
		}

		deadline := time.Now().Add(timeout)

		ctx, cancel := context.WithDeadline(s.ctx, deadline)
		err := tc.HandshakeContext(ctx)

		cancel()

		if err != nil {
			if s.ctx.Err() != nil {
				_ = c.Close()

				return
			}

			s.log.Info("SMPP TLS handshake failed", slog.String("remote", c.RemoteAddr().String()), slog.Any("error", err))

			_ = c.Close()

			return
		}

		if initTimeout > 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				_ = c.Close()

				return
			}

			sessionCfg.SessionInitTimeout = remaining
		}

		c, isTLS = tc, true
	}

	sess := newSession(c, roleSMSC, sessionCfg, s.cfg.Handler, hooks{
		systemID: s.cfg.SystemID,
		bind: func(ctx context.Context, sess *Session, b *Bind) bindDecision {
			d := s.bind(ctx, sess, b, isTLS)
			if d.status == StatusOK {
				a.release()
			}

			return d
		},
		bound:       s.cfg.OnBound,
		closed:      s.closed,
		decodeError: s.cfg.OnDecodeError,
		refused:     s.cfg.OnRefused,
	})

	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()

		_ = c.Close()

		return
	}

	s.sessions[sess.id] = sess
	s.mu.Unlock()

	sess.start()
	<-sess.Done()
}

func (s *Server) bind(ctx context.Context, sess *Session, b *Bind, isTLS bool) bindDecision {
	out := s.cfg.Authenticate(ctx, BindRequest{Bind: b, Session: sess, RemoteAddr: sess.RemoteAddr(), TLS: isTLS})
	if out.Status != StatusOK {
		return bindDecision{status: out.Status, reason: out.Reason, err: out.Err}
	}

	account := out.Account
	if account == "" {
		account = b.SystemID
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closing {
		return bindDecision{status: StatusSysErr, reason: "server is shutting down"}
	}

	select {
	case <-sess.Done():
		return bindDecision{status: StatusBindFail, reason: "session closed during bind"}
	default:
	}

	if out.MaxSessions > 0 && len(s.accounts[account]) >= out.MaxSessions {
		return bindDecision{status: StatusBindFail, reason: "too many sessions for the account"}
	}

	if s.accounts[account] == nil {
		s.accounts[account] = map[uint64]*Session{}
	}

	s.accounts[account][sess.id] = sess
	s.reserved[sess.id] = account

	return bindDecision{status: StatusOK, account: account, data: out.Data}
}

func (s *Server) closed(sess *Session) {
	s.mu.Lock()
	delete(s.sessions, sess.id)

	if acc, ok := s.reserved[sess.id]; ok {
		delete(s.reserved, sess.id)
		delete(s.accounts[acc], sess.id)

		if len(s.accounts[acc]) == 0 {
			delete(s.accounts, acc)
		}
	}
	s.mu.Unlock()

	if s.cfg.OnClosed != nil {
		s.cfg.OnClosed(sess)
	}
}

func (s *Server) bound(account string) []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []*Session

	add := func(m map[uint64]*Session) {
		for _, sess := range m {
			if sess.State().Bound() && !sess.isUnbinding() {
				out = append(out, sess)
			}
		}
	}

	if account == "" {
		for _, m := range s.accounts {
			add(m)
		}
	} else {
		add(s.accounts[account])
	}

	slices.SortFunc(out, func(a, b *Session) int { return cmp.Compare(a.id, b.id) })

	return out
}

func (s *Server) Sessions(account string) []SessionInfo {
	sessions := s.bound(account)
	out := make([]SessionInfo, len(sessions))

	for i, sess := range sessions {
		out[i] = sess.Info()
	}

	return out
}

func (s *Server) CloseAccount(account string) int {
	s.mu.Lock()
	sessions := make([]*Session, 0, len(s.accounts[account]))

	for _, sess := range s.accounts[account] {
		sessions = append(sessions, sess)
	}
	s.mu.Unlock()

	for _, sess := range sessions {
		_ = sess.Close()
	}

	return len(sessions)
}

func (s *Server) Deliver(ctx context.Context, account string, m *DeliverSM) (SessionInfo, error) {
	var receivers []*Session

	for _, sess := range s.bound(account) {
		if sess.State().Receiver() {
			receivers = append(receivers, sess)
		}
	}

	if len(receivers) == 0 {
		return SessionInfo{}, ErrNoSession
	}

	s.mu.Lock()
	sess := receivers[s.next%uint64(len(receivers))]
	s.next++
	s.mu.Unlock()

	return sess.Info(), sess.DeliverSM(ctx, m)
}

// SMPP 3.4 section 4.2
func (s *Server) Shutdown(ctx context.Context) error {
	sessions := s.stop()

	var wg sync.WaitGroup

	for _, sess := range sessions {
		wg.Go(func() {
			if sess.State().Bound() {
				_ = sess.Unbind(ctx)
			}

			_ = sess.Close()
		})
	}

	done := make(chan struct{})

	go func() {
		wg.Wait()
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		for _, sess := range sessions {
			_ = sess.Close()
		}

		return ctx.Err()
	}
}

func (s *Server) Close() error {
	for _, sess := range s.stop() {
		_ = sess.Close()
	}

	s.wg.Wait()

	return nil
}

func (s *Server) stop() []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.closing = true
	s.cancel()

	for l := range s.listeners {
		_ = l.Close()
	}

	sessions := make([]*Session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		sessions = append(sessions, sess)
	}

	return sessions
}
