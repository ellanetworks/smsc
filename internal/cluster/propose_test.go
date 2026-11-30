package cluster

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ellanetworks/smsc/internal/db"
)

func TestProposeRefusesUnknownCommands(t *testing.T) {
	c := newCluster(t, 1)
	leader := c.leader()

	for name, body := range map[string]string{
		"unknown type":    `{"commands":[{"t":65000,"v":1,"p":{}}]}`,
		"unknown version": `{"commands":[{"t":1,"v":2,"p":{}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			leader.node.handlePropose(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost,
				"/cluster/v1/propose", strings.NewReader(body)))

			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"invalid"`) {
				t.Fatalf("propose = %d %s", rec.Code, rec.Body)
			}
		})
	}

	if _, err := leader.db.CreateUser(timeout(t), db.NewUser{Email: "a@example.com", Role: db.RoleAdmin, PasswordHash: "h"},
		10); err != nil {
		t.Fatalf("write after refused commands: %v", err)
	}
}
