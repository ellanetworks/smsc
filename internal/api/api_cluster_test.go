package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/smsc/internal/api"
	"github.com/ellanetworks/smsc/internal/cluster"
	"github.com/ellanetworks/smsc/internal/cluster/pki"
	"github.com/ellanetworks/smsc/internal/db"
	"github.com/ellanetworks/smsc/internal/settings"
)

type fakeCluster struct {
	err error
}

func (fakeCluster) ID() string { return "node" }

func (fakeCluster) Clustered() bool { return true }

func (f fakeCluster) Status(context.Context) (cluster.Status, error) { return cluster.Status{}, f.err }

func (fakeCluster) HealthSummary(context.Context) cluster.HealthSummary {
	healthy, tolerance := 2, 0
	return cluster.HealthSummary{State: cluster.HealthDegraded, TotalVoters: 3, HealthyVoters: &healthy, FailureTolerance: &tolerance}
}

func (f fakeCluster) MintToken(context.Context, time.Duration) (cluster.Token, error) {
	return cluster.Token{}, f.err
}

func (f fakeCluster) Join(context.Context, string) error { return f.err }

func (f fakeCluster) RemoveMember(context.Context, string, bool) error { return f.err }

func (f fakeCluster) SetDrainState(context.Context, string, db.DrainState) error { return f.err }

func (f fakeCluster) SetDisplayName(context.Context, string, string) error { return f.err }

func (fakeCluster) DisplayName(context.Context) string { return "" }

func (fakeCluster) DiameterLabel() string { return "smsc-a" }

func (fakeCluster) LabelGenerated() bool { return false }

func (fakeCluster) Formation() cluster.Formation {
	return cluster.Formation{State: cluster.FormationMember}
}

func clusterHandler(t *testing.T, err error) http.Handler {
	t.Helper()

	cfg := testConfig(t, openStore(t))
	cfg.Cluster = fakeCluster{err: err}

	return api.NewHandler(cfg)
}

func TestJoinClusterErrorCodes(t *testing.T) {
	tests := map[string]struct {
		err  error
		want int
	}{
		"token expired before redeeming": {fmt.Errorf("%w: %w", cluster.ErrInvalidJoin, pki.ErrInvalidToken), http.StatusBadRequest},
		"token expired at admission":     {fmt.Errorf("join token x: %w", db.ErrTokenExpired), http.StatusBadRequest},
		"token expired on the leader": {
			&cluster.RemoteError{Status: http.StatusConflict, Code: db.CodeOf(db.ErrTokenExpired)}, http.StatusBadRequest,
		},
		"token used":      {db.ErrTokenUsed, http.StatusConflict},
		"no member":       {cluster.ErrJoinUnavailable, http.StatusBadGateway},
		"already member":  {cluster.ErrAlreadyMember, http.StatusConflict},
		"invalid request": {cluster.ErrInvalidJoin, http.StatusBadRequest},
		"label taken": {
			&cluster.RemoteError{Status: http.StatusConflict, Code: db.CodeOf(settings.ErrConflict)}, http.StatusConflict,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rec := serve(clusterHandler(t, tt.err), request(http.MethodPost, "/api/v1/cluster/join", `{"token": "x"}`, ""))
			if rec.Code != tt.want {
				t.Fatalf("join = %d %s, want %d", rec.Code, rec.Body.String(), tt.want)
			}
		})
	}
}

func TestJoinClusterHidesDialErrors(t *testing.T) {
	err := fmt.Errorf("%w: dial tcp 10.0.0.7:7000: connect: connection refused", cluster.ErrJoinUnavailable)

	rec := serve(clusterHandler(t, err), request(http.MethodPost, "/api/v1/cluster/join", `{"token": "x"}`, ""))
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "10.0.0.7") ||
		strings.Contains(rec.Body.String(), "refused") {
		t.Fatalf("join = %d %s", rec.Code, rec.Body.String())
	}
}

type ttlCluster struct {
	fakeCluster
	ttl *time.Duration
}

func (c ttlCluster) MintToken(_ context.Context, ttl time.Duration) (cluster.Token, error) {
	*c.ttl = ttl
	return cluster.Token{}, nil
}

func TestCreateJoinTokenTTLDoesNotOverflow(t *testing.T) {
	var got time.Duration

	cfg := testConfig(t, openStore(t))
	cfg.Cluster = ttlCluster{ttl: &got}
	h := api.NewHandler(cfg)
	token := initialize(t, h)

	for _, ttl := range []string{"18446747674", "-18446747674", "9223372036854775807", "-9223372036854775808"} {
		serve(h, request(http.MethodPost, "/api/v1/cluster/tokens", `{"ttl_seconds": `+ttl+`}`, token))

		if got >= pki.MinTokenTTL && got <= pki.MaxTokenTTL {
			t.Errorf("ttl_seconds %s became %s, want a lifetime out of range", ttl, got)
		}
	}
}

func TestRemovedNodeAnswersGone(t *testing.T) {
	h := clusterHandler(t, cluster.ErrRemoved)
	token := initialize(t, h)

	for _, r := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/cluster/tokens", `{}`},
		{http.MethodPut, "/api/v1/cluster/members/x", `{"display_name": "a"}`},
		{http.MethodPost, "/api/v1/cluster/members/x/drain", ``},
		{http.MethodPost, "/api/v1/cluster/members/x/resume", ``},
	} {
		if rec := serve(h, request(r.method, r.path, r.body, token)); rec.Code != http.StatusGone {
			t.Errorf("%s %s = %d %s, want %d", r.method, r.path, rec.Code, rec.Body.String(), http.StatusGone)
		}
	}
}

func TestGetClusterHealth(t *testing.T) {
	h := clusterHandler(t, nil)
	token := initialize(t, h)

	rec := serve(h, request(http.MethodGet, "/api/v1/cluster/health", ``, token))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/cluster/health = %d %s", rec.Code, rec.Body.String())
	}

	var body struct {
		Result map[string]any `json:"result"`
	}

	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}

	want := map[string]any{"state": "degraded", "total_voters": 3.0, "healthy_voters": 2.0, "failure_tolerance": 0.0}
	if fmt.Sprint(body.Result) != fmt.Sprint(want) {
		t.Fatalf("result = %v, want %v", body.Result, want)
	}
}
