package s6c

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/ellanetworks/core/diameter"
	"github.com/ellanetworks/core/diameter/s6c"
	"github.com/ellanetworks/core/diameter/tgpp"
	"github.com/ellanetworks/smsc/internal/settings"
)

const mismatchLogWindow = time.Minute

type AlertHandler struct {
	Identity func() diameter.Identity
	Settings func() settings.Settings
	Alert    func(ctx context.Context, msisdn string) error
	Logger   *slog.Logger

	warned atomic.Int64
}

func (h *AlertHandler) ServeDiameter(ctx context.Context, _ *diameter.Conn, req *diameter.Message) *diameter.Message {
	alert, err := s6c.ParseAlertServiceCentreRequest(req)
	if err != nil {
		return tgpp.NewErrorAnswer(req, h.Identity(), err)
	}

	if alert.ServiceCentreAddress != h.Settings().Operator.ServiceCentreAddress {
		h.logMismatch(ctx, alert.ServiceCentreAddress)
		return h.answer(req, diameter.ResultSuccess)
	}

	msisdn := alert.User.MSISDN
	if msisdn == "" {
		h.Logger.DebugContext(ctx, "ignoring alert without an MSISDN")
		return h.answer(req, diameter.ResultSuccess)
	}

	if err := h.Alert(ctx, msisdn); err != nil {
		h.Logger.ErrorContext(ctx, "failed to act on service centre alert", slog.String("msisdn", msisdn), slog.Any("error", err))
		return h.answer(req, diameter.ResultUnableToComply)
	}

	h.Logger.DebugContext(ctx, "recipient alerted", slog.String("msisdn", msisdn))

	return h.answer(req, diameter.ResultSuccess)
}

func (h *AlertHandler) logMismatch(ctx context.Context, scAddress string) {
	now, last := time.Now().UnixNano(), h.warned.Load()

	level := slog.LevelDebug
	if now-last >= int64(mismatchLogWindow) && h.warned.CompareAndSwap(last, now) {
		level = slog.LevelWarn
	}

	h.Logger.Log(ctx, level, "ignoring alert for another service centre", slog.String("sc_address", scAddress))
}

func (h *AlertHandler) answer(req *diameter.Message, resultCode uint32) *diameter.Message {
	return tgpp.NewAnswer(req, h.Identity(), resultCode)
}
