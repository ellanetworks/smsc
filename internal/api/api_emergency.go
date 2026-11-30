package api

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ellanetworks/smsc/internal/db"
	"github.com/ellanetworks/smsc/internal/emergency"
)

const (
	maxSuspendReason      = 200
	defaultEmergencyTexts = 50
	maxEmergencyTexts     = 500
	exportPage            = 1000
)

type EmergencyStore interface {
	ListEmergencyServices(ctx context.Context) ([]db.EmergencyService, error)
	CreateEmergencyService(ctx context.Context, s db.EmergencyService) (int64, error)
	UpdateEmergencyService(ctx context.Context, s db.EmergencyService) error
	DeleteEmergencyService(ctx context.Context, id int64) error
	SuspendEmergencyService(ctx context.Context, id int64, by, reason string, at time.Time) error
	ResumeEmergencyService(ctx context.Context, id int64) error
	ListEmergencyTexts(ctx context.Context, f db.EmergencyTextFilter, before int64, limit int) ([]db.EmergencyText, error)
	GetEmergencyText(ctx context.Context, id int64) (db.EmergencyText, error)
	ReceivingESMEs(ctx context.Context) (map[int64]bool, error)
	EmergencyServicesUsing(ctx context.Context, esmeID int64) ([]string, error)
}

type EmergencyBounceBack struct {
	Enabled bool   `json:"enabled"`
	Text    string `json:"text"`
	Sender  string `json:"sender"`
}

type EmergencySuspension struct {
	At     string `json:"at"`
	By     string `json:"by"`
	Reason string `json:"reason"`
}

type EmergencyESME struct {
	SystemID string `json:"system_id"`
	Bound    bool   `json:"bound"`
}

type EmergencyService struct {
	Name            string               `json:"name"`
	AML             bool                 `json:"aml"`
	Numbers         []string             `json:"numbers"`
	ESMEs           []EmergencyESME      `json:"esmes"`
	DeadlineSeconds int64                `json:"deadline_seconds"`
	BounceBack      EmergencyBounceBack  `json:"bounce_back"`
	Suspension      *EmergencySuspension `json:"suspension"`
	Available       bool                 `json:"available"`
	CreatedAt       string               `json:"created_at"`
}

type EmergencyServiceParams struct {
	Name            string              `json:"name"`
	AML             bool                `json:"aml"`
	Numbers         []string            `json:"numbers"`
	ESMEs           []string            `json:"esmes"`
	DeadlineSeconds int64               `json:"deadline_seconds"`
	BounceBack      EmergencyBounceBack `json:"bounce_back"`
}

type SuspendEmergencyParams struct {
	Reason string `json:"reason"`
}

type ListEmergencyServicesResponse struct {
	Items []EmergencyService `json:"items"`
}

type EmergencyText struct {
	ID                  int64  `json:"id"`
	MessageID           int64  `json:"message_id"`
	Service             string `json:"service"`
	AML                 bool   `json:"aml"`
	IMSI                string `json:"imsi"`
	From                string `json:"from"`
	Number              string `json:"number"`
	ReceivedAt          string `json:"received_at"`
	ESME                string `json:"esme"`
	Failovers           int    `json:"failovers"`
	AcknowledgedAt      string `json:"acknowledged_at,omitempty"`
	ClosedAt            string `json:"closed_at,omitempty"`
	Outcome             string `json:"outcome"`
	Reason              string `json:"reason,omitempty"`
	BounceBackMessageID int64  `json:"bounce_back_message_id,omitempty"`
}

type ListEmergencyTextsResponse struct {
	Items      []EmergencyText `json:"items"`
	NextBefore int64           `json:"next_before,omitempty"`
}

type esmeNames struct {
	byID     map[int64]string
	bySystem map[string]int64
	bound    map[int64]bool
}

func loadESMENames(ctx context.Context, cfg Config) (esmeNames, error) {
	esmes, err := cfg.ESMEs.ListESMEs(ctx)
	if err != nil {
		return esmeNames{}, err
	}

	names := esmeNames{byID: map[int64]string{}, bySystem: map[string]int64{}}

	for _, e := range esmes {
		names.byID[e.ID], names.bySystem[e.SystemID] = e.SystemID, e.ID
	}

	if names.bound, err = cfg.Emergency.ReceivingESMEs(ctx); err != nil {
		return esmeNames{}, err
	}

	return names, nil
}

func emergencyServiceResponse(s db.EmergencyService, names esmeNames) EmergencyService {
	resp := EmergencyService{
		Name:            s.Name,
		AML:             s.AML,
		Numbers:         s.Numbers,
		ESMEs:           make([]EmergencyESME, 0, len(s.ESMEs)),
		DeadlineSeconds: int64(s.Deadline / time.Second),
		BounceBack:      EmergencyBounceBack(s.BounceBack),
		CreatedAt:       formatTime(s.CreatedAt),
	}

	for _, id := range s.ESMEs {
		t := EmergencyESME{SystemID: names.byID[id], Bound: names.bound[id]}
		resp.ESMEs = append(resp.ESMEs, t)
		resp.Available = resp.Available || t.Bound
	}

	if s.Suspension != nil {
		resp.Suspension = &EmergencySuspension{
			At: formatTime(s.Suspension.At), By: s.Suspension.By, Reason: s.Suspension.Reason,
		}
		resp.Available = false
	}

	return resp
}

func ListEmergencyServices(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		services, err := cfg.Emergency.ListEmergencyServices(r.Context())
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, "Failed to list emergency services", err, cfg.Logger)
			return
		}

		names, err := loadESMENames(r.Context(), cfg)
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, "Failed to list emergency services", err, cfg.Logger)
			return
		}

		resp := ListEmergencyServicesResponse{Items: make([]EmergencyService, 0, len(services))}
		for _, s := range services {
			resp.Items = append(resp.Items, emergencyServiceResponse(s, names))
		}

		writeResponse(w, r, resp, http.StatusOK, cfg.Logger)
	})
}

func GetEmergencyService(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, ok := lookupEmergencyService(w, r, cfg)
		if !ok {
			return
		}

		names, err := loadESMENames(r.Context(), cfg)
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, "Failed to retrieve the emergency service", err, cfg.Logger)
			return
		}

		writeResponse(w, r, emergencyServiceResponse(s, names), http.StatusOK, cfg.Logger)
	})
}

func lookupEmergencyService(w http.ResponseWriter, r *http.Request, cfg Config) (db.EmergencyService, bool) {
	services, err := cfg.Emergency.ListEmergencyServices(r.Context())
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "Failed to retrieve the emergency service", err, cfg.Logger)
		return db.EmergencyService{}, false
	}

	name := r.PathValue("name")

	for _, s := range services {
		if s.Name == name {
			return s, true
		}
	}

	writeError(w, r, http.StatusNotFound, "Emergency service not found", nil, cfg.Logger)

	return db.EmergencyService{}, false
}

func emergencyServiceOf(w http.ResponseWriter, r *http.Request, cfg Config, p EmergencyServiceParams,
	names esmeNames,
) (db.EmergencyService, bool) {
	s := db.EmergencyService{
		Name:       p.Name,
		AML:        p.AML,
		Numbers:    p.Numbers,
		ESMEs:      make([]int64, 0, len(p.ESMEs)),
		Deadline:   time.Duration(p.DeadlineSeconds) * time.Second,
		BounceBack: db.BounceBack(p.BounceBack),
		CreatedAt:  cfg.Now(),
	}

	if s.Numbers == nil {
		s.Numbers = []string{}
	}

	if p.DeadlineSeconds == 0 {
		s.Deadline = emergency.DefaultDeadline
	}

	for _, systemID := range p.ESMEs {
		id, ok := names.bySystem[systemID]
		if !ok {
			writeError(w, r, http.StatusBadRequest, fmt.Sprintf("esme %q is not an ESME", systemID), nil, cfg.Logger)
			return db.EmergencyService{}, false
		}

		s.ESMEs = append(s.ESMEs, id)
	}

	if err := emergency.Validate(s); err != nil {
		writeError(w, r, http.StatusBadRequest, strings.ReplaceAll(err.Error(), "\n", "; "), nil, cfg.Logger)
		return db.EmergencyService{}, false
	}

	return s, true
}

func writeEmergencyError(w http.ResponseWriter, r *http.Request, cfg Config, action string, err error) {
	switch {
	case errors.Is(err, db.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "Emergency service not found", nil, cfg.Logger)
	case errors.Is(err, db.ErrAlreadyExists):
		writeError(w, r, http.StatusConflict, "The name or a number belongs to another emergency service", nil,
			cfg.Logger)
	case errors.Is(err, db.ErrRouteOverlap):
		writeError(w, r, http.StatusConflict, "A number is in the route of an ESME", nil, cfg.Logger)
	case errors.Is(err, db.ErrInUse):
		writeError(w, r, http.StatusConflict, "The emergency service has texts in delivery; retry once they close",
			nil, cfg.Logger)
	case errors.Is(err, db.ErrInvalid):
		writeError(w, r, http.StatusBadRequest, "Invalid emergency service", err, cfg.Logger)
	default:
		writeError(w, r, http.StatusInternalServerError, "Failed to "+action+" the emergency service", err, cfg.Logger)
	}
}

func CreateEmergencyService(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params EmergencyServiceParams
		if !decodeBody(w, r, &params, cfg) {
			return
		}

		names, err := loadESMENames(r.Context(), cfg)
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, "Failed to create the emergency service", err, cfg.Logger)
			return
		}

		s, ok := emergencyServiceOf(w, r, cfg, params, names)
		if !ok {
			return
		}

		if s.ID, err = cfg.Emergency.CreateEmergencyService(r.Context(), s); err != nil {
			writeEmergencyError(w, r, cfg, "create", err)
			return
		}

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "create_emergency_service", p.Email, fmt.Sprintf("Emergency service %q created: numbers %s, "+
			"ESMEs %s", s.Name, strings.Join(s.Numbers, ", "), strings.Join(params.ESMEs, ", ")))

		writeResponse(w, r, emergencyServiceResponse(s, names), http.StatusCreated, cfg.Logger)
	})
}

func UpdateEmergencyService(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params EmergencyServiceParams
		if !decodeBody(w, r, &params, cfg) {
			return
		}

		before, ok := lookupEmergencyService(w, r, cfg)
		if !ok {
			return
		}

		if params.Name == "" {
			params.Name = before.Name
		}

		names, err := loadESMENames(r.Context(), cfg)
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, "Failed to update the emergency service", err, cfg.Logger)
			return
		}

		s, ok := emergencyServiceOf(w, r, cfg, params, names)
		if !ok {
			return
		}

		s.ID, s.CreatedAt, s.Suspension = before.ID, before.CreatedAt, before.Suspension

		if err := cfg.Emergency.UpdateEmergencyService(r.Context(), s); err != nil {
			writeEmergencyError(w, r, cfg, "update", err)
			return
		}

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "update_emergency_service", p.Email, fmt.Sprintf("Emergency service %q updated: numbers %s, "+
			"ESMEs %s", s.Name, strings.Join(s.Numbers, ", "), strings.Join(params.ESMEs, ", ")))

		writeResponse(w, r, emergencyServiceResponse(s, names), http.StatusOK, cfg.Logger)
	})
}

func DeleteEmergencyService(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, ok := lookupEmergencyService(w, r, cfg)
		if !ok {
			return
		}

		if err := cfg.Emergency.DeleteEmergencyService(r.Context(), s.ID); err != nil {
			writeEmergencyError(w, r, cfg, "delete", err)
			return
		}

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "delete_emergency_service", p.Email, fmt.Sprintf("Emergency service %q deleted", s.Name))
		writeResponse(w, r, SuccessResponse{Message: "Emergency service deleted successfully"}, http.StatusOK, cfg.Logger)
	})
}

func SuspendEmergencyService(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params SuspendEmergencyParams
		if !decodeBody(w, r, &params, cfg) {
			return
		}

		reason := strings.TrimSpace(params.Reason)
		if reason == "" || len(reason) > maxSuspendReason {
			writeError(w, r, http.StatusBadRequest, fmt.Sprintf("reason must be 1 to %d characters", maxSuspendReason), nil,
				cfg.Logger)

			return
		}

		s, ok := lookupEmergencyService(w, r, cfg)
		if !ok {
			return
		}

		p, _ := PrincipalFrom(r.Context())

		if err := cfg.Emergency.SuspendEmergencyService(r.Context(), s.ID, p.Email, reason, cfg.Now()); err != nil {
			writeEmergencyError(w, r, cfg, "suspend", err)
			return
		}

		cfg.Logger.WarnContext(r.Context(), "emergency service suspended", "service", s.Name, "reason", reason)
		a.audit(r, "suspend_emergency_service", p.Email, fmt.Sprintf("Emergency service %q suspended: %s", s.Name, reason))
		writeResponse(w, r, SuccessResponse{Message: "Emergency service suspended"}, http.StatusOK, cfg.Logger)
	})
}

func ResumeEmergencyService(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, ok := lookupEmergencyService(w, r, cfg)
		if !ok {
			return
		}

		if err := cfg.Emergency.ResumeEmergencyService(r.Context(), s.ID); err != nil {
			writeEmergencyError(w, r, cfg, "resume", err)
			return
		}

		p, _ := PrincipalFrom(r.Context())
		cfg.Logger.WarnContext(r.Context(), "emergency service resumed", "service", s.Name)
		a.audit(r, "resume_emergency_service", p.Email, fmt.Sprintf("Emergency service %q resumed", s.Name))
		writeResponse(w, r, SuccessResponse{Message: "Emergency service resumed"}, http.StatusOK, cfg.Logger)
	})
}

func emergencyTextResponse(t db.EmergencyText) EmergencyText {
	resp := EmergencyText{
		ID: t.ID, MessageID: t.MessageID, Service: t.ServiceName, AML: t.AML, IMSI: t.IMSI, From: "+" + t.Originator,
		Number: t.Number, ReceivedAt: formatTime(t.ReceivedAt), ESME: t.ESME, Failovers: t.Failovers,
		Outcome: string(t.Outcome), Reason: string(t.Reason), BounceBackMessageID: t.BounceBackMessageID,
	}

	if resp.Outcome == "" {
		resp.Outcome = "pending"
	}

	if !t.AcknowledgedAt.IsZero() {
		resp.AcknowledgedAt = formatTime(t.AcknowledgedAt)
	}

	if !t.ClosedAt.IsZero() {
		resp.ClosedAt = formatTime(t.ClosedAt)
	}

	return resp
}

func emergencyTextFilter(w http.ResponseWriter, r *http.Request, cfg Config) (db.EmergencyTextFilter, bool) {
	q := r.URL.Query()

	var f db.EmergencyTextFilter

	if name := q.Get("service"); name != "" {
		services, err := cfg.Emergency.ListEmergencyServices(r.Context())
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, "Failed to list emergency texts", err, cfg.Logger)
			return f, false
		}

		f.ServiceID = -1

		for _, s := range services {
			if s.Name == name {
				f.ServiceID = s.ID
			}
		}
	}

	switch outcome := db.EmergencyOutcome(q.Get("outcome")); outcome {
	case "", "pending", db.EmergencyDelivered, db.EmergencyBounced, db.EmergencyFailed:
		f.Outcome = outcome
	default:
		writeError(w, r, http.StatusBadRequest, "outcome must be pending, delivered, bounced or failed", nil, cfg.Logger)
		return f, false
	}

	if from := q.Get("from"); from != "" {
		digits, ok := e164Digits(from)
		if !ok {
			writeError(w, r, http.StatusBadRequest, "from must be an E.164 number such as +15551230001", nil, cfg.Logger)
			return f, false
		}

		f.Originator = digits
	}

	for _, bound := range []struct {
		name string
		at   *time.Time
	}{{"start", &f.Start}, {"end", &f.End}} {
		if s := q.Get(bound.name); s != "" {
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				writeError(w, r, http.StatusBadRequest, bound.name+" must be an RFC 3339 time", nil, cfg.Logger)
				return f, false
			}

			*bound.at = t
		}
	}

	return f, true
}

func ListEmergencyTexts(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := emergencyTextFilter(w, r, cfg)
		if !ok {
			return
		}

		limit, before := defaultEmergencyTexts, int64(0)
		q := r.URL.Query()

		if s := q.Get("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > maxEmergencyTexts {
				writeError(w, r, http.StatusBadRequest, fmt.Sprintf("limit must be 1 to %d", maxEmergencyTexts), nil, cfg.Logger)
				return
			}

			limit = n
		}

		if s := q.Get("before"); s != "" {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil || n < 1 {
				writeError(w, r, http.StatusBadRequest, "before must be the id of an emergency text", nil, cfg.Logger)
				return
			}

			before = n
		}

		texts, err := cfg.Emergency.ListEmergencyTexts(r.Context(), f, before, limit+1)
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, "Failed to list emergency texts", err, cfg.Logger)
			return
		}

		resp := ListEmergencyTextsResponse{Items: make([]EmergencyText, 0, min(len(texts), limit))}

		for i, t := range texts {
			if i == limit {
				resp.NextBefore = texts[i-1].ID
				break
			}

			resp.Items = append(resp.Items, emergencyTextResponse(t))
		}

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "read_emergency_texts", p.Email, fmt.Sprintf("%d emergency text records read", len(resp.Items)))

		writeResponse(w, r, resp, http.StatusOK, cfg.Logger)
	})
}

func GetEmergencyText(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id < 1 {
			writeError(w, r, http.StatusNotFound, "Emergency text not found", nil, cfg.Logger)
			return
		}

		t, err := cfg.Emergency.GetEmergencyText(r.Context(), id)
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, "Emergency text not found", nil, cfg.Logger)
			return
		}

		if err != nil {
			writeError(w, r, http.StatusInternalServerError, "Failed to retrieve the emergency text", err, cfg.Logger)
			return
		}

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "read_emergency_texts", p.Email, fmt.Sprintf("Emergency text record %d read", t.ID))

		writeResponse(w, r, emergencyTextResponse(t), http.StatusOK, cfg.Logger)
	})
}

var emergencyCSVHeader = []string{
	"id", "message_id", "service", "aml", "imsi", "from", "number", "received_at", "esme", "failovers", "acknowledged_at",
	"closed_at", "outcome", "reason", "bounce_back_message_id",
}

func ExportEmergencyTexts(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := emergencyTextFilter(w, r, cfg)
		if !ok {
			return
		}

		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="emergency_texts.csv"`)

		out := csv.NewWriter(w)
		_ = out.Write(emergencyCSVHeader)

		var (
			before int64
			rows   int
		)

		for {
			texts, err := cfg.Emergency.ListEmergencyTexts(r.Context(), f, before, exportPage)
			if err != nil {
				cfg.Logger.ErrorContext(r.Context(), "failed to export emergency texts", "error", err)
				break
			}

			for _, t := range texts {
				e := emergencyTextResponse(t)
				_ = out.Write([]string{
					strconv.FormatInt(e.ID, 10), strconv.FormatInt(e.MessageID, 10), e.Service, strconv.FormatBool(e.AML), e.IMSI, e.From, e.Number,
					e.ReceivedAt, e.ESME, strconv.Itoa(e.Failovers), e.AcknowledgedAt, e.ClosedAt, e.Outcome, e.Reason,
					optionalID(e.BounceBackMessageID),
				})
			}

			rows += len(texts)

			if len(texts) < exportPage {
				break
			}

			before = texts[len(texts)-1].ID
		}

		out.Flush()

		p, _ := PrincipalFrom(r.Context())
		a.audit(r, "export_emergency_texts", p.Email, fmt.Sprintf("%d emergency text records exported", rows))
	})
}

func optionalID(id int64) string {
	if id == 0 {
		return ""
	}

	return strconv.FormatInt(id, 10)
}
