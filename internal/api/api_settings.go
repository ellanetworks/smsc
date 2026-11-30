package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/ellanetworks/smsc/internal/numbering"
	"github.com/ellanetworks/smsc/internal/settings"
)

const maxSeconds = math.MaxInt64 / int64(time.Second)

const maxValiditySeconds = 10 * 365 * 24 * 60 * 60

const maxSettingsBody = 64 << 10

type OperatorSettings struct {
	MCC                  string            `json:"mcc"`
	MNC                  string            `json:"mnc"`
	ServiceCentreAddress string            `json:"service_centre_address"`
	Numbering            NumberingSettings `json:"numbering"`
}

type NumberingSettings struct {
	CountryCode         string `json:"country_code"`
	NationalPrefix      string `json:"national_prefix"`
	InternationalPrefix string `json:"international_prefix"`
}

type DeliverySettings struct {
	DefaultValiditySeconds int64   `json:"default_validity_seconds"`
	RetryIntervalsSeconds  []int64 `json:"retry_intervals_seconds"`
}

type RetentionSettings struct {
	Days                 int64  `json:"days"`
	EmergencyRecordsDays *int64 `json:"emergency_records_days,omitempty"`
}

const day = 24 * time.Hour

func GetOperator(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeResponse(w, r, operatorResponse(cfg.Settings.Get().Operator), http.StatusOK, cfg.Logger)
	})
}

func UpdateOperator(a *auth) http.Handler {
	cfg := a.cfg

	return updateHandler(a, "operator", func(ctx context.Context, p OperatorSettings) error {
		address, ok := e164Digits(p.ServiceCentreAddress)
		if !ok {
			return invalid(errors.New("service_centre_address must be an E.164 number such as +15550000000"))
		}

		o := settings.Operator{
			MCC:                  p.MCC,
			MNC:                  p.MNC,
			ServiceCentreAddress: address,
			Numbering: numbering.Plan{
				CountryCode:         p.Numbering.CountryCode,
				NationalPrefix:      p.Numbering.NationalPrefix,
				InternationalPrefix: p.Numbering.InternationalPrefix,
			},
		}

		if err := o.Validate(); err != nil {
			return invalid(err)
		}

		return cfg.Settings.UpdateOperator(ctx, o)
	}, func(s settings.Settings) any { return operatorResponse(s.Operator) })
}

func GetDelivery(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeResponse(w, r, deliveryResponse(cfg.Settings.Get().Delivery), http.StatusOK, cfg.Logger)
	})
}

func UpdateDelivery(a *auth) http.Handler {
	cfg := a.cfg

	return updateHandler(a, "delivery", func(ctx context.Context, p DeliverySettings) error {
		if !validValidity(p.DefaultValiditySeconds) {
			return invalid(fmt.Errorf("default_validity_seconds must be between 1 and %d", maxValiditySeconds))
		}

		d := settings.Delivery{
			DefaultValidity: time.Duration(p.DefaultValiditySeconds) * time.Second,
			RetryIntervals:  []time.Duration{},
		}

		for _, seconds := range p.RetryIntervalsSeconds {
			if !validSeconds(seconds) {
				return invalid(fmt.Errorf("retry_intervals_seconds must be between 1 and %d", maxSeconds))
			}

			d.RetryIntervals = append(d.RetryIntervals, time.Duration(seconds)*time.Second)
		}

		return cfg.Settings.UpdateDelivery(ctx, d)
	}, func(s settings.Settings) any { return deliveryResponse(s.Delivery) })
}

func GetRetention(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeResponse(w, r, retentionResponse(cfg.Settings.Get().Retention), http.StatusOK, cfg.Logger)
	})
}

func UpdateRetention(a *auth) http.Handler {
	cfg := a.cfg

	return updateHandler(a, "retention", func(ctx context.Context, p RetentionSettings) error {
		if p.Days < 1 || p.Days > maxSeconds/int64(day/time.Second) {
			return invalid(fmt.Errorf("days must be between 1 and %d", maxSeconds/int64(day/time.Second)))
		}

		r := settings.Retention{Messages: time.Duration(p.Days) * day, EmergencyRecords: cfg.Settings.Get().Retention.EmergencyRecords}

		if p.EmergencyRecordsDays != nil {
			if *p.EmergencyRecordsDays < 1 || *p.EmergencyRecordsDays > maxSeconds/int64(day/time.Second) {
				return invalid(fmt.Errorf("emergency_records_days must be between 1 and %d", maxSeconds/int64(day/time.Second)))
			}

			r.EmergencyRecords = time.Duration(*p.EmergencyRecordsDays) * day
		}

		return cfg.Settings.UpdateRetention(ctx, r)
	}, func(s settings.Settings) any { return retentionResponse(s.Retention) })
}

func retentionResponse(r settings.Retention) RetentionSettings {
	resp := RetentionSettings{Days: int64(r.Messages / day)}

	if r.EmergencyRecords > 0 {
		days := int64(r.EmergencyRecords / day)
		resp.EmergencyRecordsDays = &days
	}

	return resp
}

type invalidError struct{ error }

func invalid(err error) error { return invalidError{err} }

func updateHandler[P any](a *auth, subject string, apply func(context.Context, P) error,
	respond func(settings.Settings) any,
) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params P

		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettingsBody))
		dec.DisallowUnknownFields()

		if err := dec.Decode(&params); err != nil {
			writeError(w, r, http.StatusBadRequest, "Invalid request data", err, cfg.Logger)
			return
		}

		before := respond(cfg.Settings.Get())

		if err := apply(r.Context(), params); err != nil {
			if bad := (invalidError{}); errors.As(err, &bad) {
				writeError(w, r, http.StatusBadRequest, bad.Error(), nil, cfg.Logger)
				return
			}

			if errors.Is(err, settings.ErrConflict) {
				writeError(w, r, http.StatusConflict, err.Error(), nil, cfg.Logger)
				return
			}

			writeError(w, r, http.StatusInternalServerError, "Failed to update "+subject, err, cfg.Logger)

			return
		}

		after := respond(cfg.Settings.Get())

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "update_"+subject, p.Email, settingsChanges(subject, before, after))
		writeResponse(w, r, after, http.StatusOK, cfg.Logger)
	})
}

func settingsChanges(subject string, before, after any) string {
	was, _ := json.Marshal(before)
	now, _ := json.Marshal(after)

	name := strings.ToUpper(subject[:1]) + subject[1:]

	if bytes.Equal(was, now) {
		return fmt.Sprintf("%s settings saved unchanged: %s", name, now)
	}

	return fmt.Sprintf("%s settings changed from %s to %s", name, was, now)
}

func validSeconds(seconds int64) bool {
	return seconds >= 1 && seconds <= maxSeconds
}

func validValidity(seconds int64) bool {
	return seconds >= 1 && seconds <= maxValiditySeconds
}

func operatorResponse(o settings.Operator) OperatorSettings {
	return OperatorSettings{
		MCC:                  o.MCC,
		MNC:                  o.MNC,
		ServiceCentreAddress: "+" + o.ServiceCentreAddress,
		Numbering: NumberingSettings{
			CountryCode:         o.Numbering.CountryCode,
			NationalPrefix:      o.Numbering.NationalPrefix,
			InternationalPrefix: o.Numbering.InternationalPrefix,
		},
	}
}

func deliveryResponse(d settings.Delivery) DeliverySettings {
	resp := DeliverySettings{
		DefaultValiditySeconds: int64(d.DefaultValidity / time.Second),
		RetryIntervalsSeconds:  []int64{},
	}

	for _, interval := range d.RetryIntervals {
		resp.RetryIntervalsSeconds = append(resp.RetryIntervalsSeconds, int64(interval/time.Second))
	}

	return resp
}
