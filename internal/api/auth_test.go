package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ellanetworks/smsc/internal/api"
	"github.com/ellanetworks/smsc/internal/db"
	"gopkg.in/yaml.v3"
)

type specOperation struct {
	Security *[]map[string][]string `yaml:"security"`
}

func (o specOperation) bearer(global []map[string][]string) bool {
	security := global
	if o.Security != nil {
		security = *o.Security
	}

	for _, s := range security {
		if _, ok := s["BearerAuth"]; ok {
			return true
		}
	}

	return false
}

func loadSpec(t *testing.T, a *testAPI) (map[string]specOperation, []map[string][]string) {
	t.Helper()

	rec := serve(a.handler, request(http.MethodGet, "/api/v1/openapi.yaml", "", ""))

	var spec struct {
		Security []map[string][]string               `yaml:"security"`
		Paths    map[string]map[string]specOperation `yaml:"paths"`
	}

	if err := yaml.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}

	ops := map[string]specOperation{}

	for path, methods := range spec.Paths {
		for method, op := range methods {
			ops[strings.ToUpper(method)+" "+path] = op
		}
	}

	return ops, spec.Security
}

func TestRoutesMatchSpec(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})
	ops, global := loadSpec(t, a)
	routes := api.Routes()

	for pattern, public := range routes {
		if pattern == "GET /" {
			if !public {
				t.Errorf("the frontend is not public")
			}

			continue
		}

		op, ok := ops[strings.TrimSuffix(pattern, "{$}")]
		if !ok {
			t.Errorf("spec is missing %s", pattern)
			continue
		}

		if op.bearer(global) == public {
			t.Errorf("%s: public %t, but the spec says it needs a bearer token: %t", pattern, public, op.bearer(global))
		}
	}

	for pattern := range ops {
		_, ok := routes[pattern]
		_, exact := routes[pattern+"{$}"]

		if !ok && !exact {
			t.Errorf("spec documents %s, which is not a route", pattern)
		}
	}
}

func TestProtectedRoutesRequireToken(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	paths := strings.NewReplacer("{id}", "1", "{email}", testAdmin, "{$}", "")

	for pattern, public := range api.Routes() {
		if public {
			continue
		}

		method, path, _ := strings.Cut(pattern, " ")
		path = paths.Replace(path)

		for name, header := range map[string]string{
			"no header":      "",
			"basic":          "Basic YWRtaW46cGFzc3dvcmQ=",
			"empty bearer":   "Bearer ",
			"garbage":        "Bearer garbage",
			"bad API token":  "Bearer " + api.APITokenPrefix + "bad",
			"token alone":    a.token,
			"another scheme": "Token " + a.token,
		} {
			req := request(method, path, "{}", "")
			if header != "" {
				req.Header.Set("Authorization", header)
			}

			rec := serve(a.handler, req)

			var resp api.ErrorResponse

			_ = json.Unmarshal(rec.Body.Bytes(), &resp)

			if rec.Code != http.StatusUnauthorized || resp.Error != "Invalid token" ||
				rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("%s with %s: %d %q, WWW-Authenticate %q", pattern, name, rec.Code, resp.Error,
					rec.Header().Get("WWW-Authenticate"))
			}
		}
	}
}

func TestPublicRoutes(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	for _, route := range []string{"GET /api/v1/status", "GET /api/v1/metrics", "GET /api/v1/openapi.yaml"} {
		method, path, _ := strings.Cut(route, " ")
		if code := serve(a.handler, request(method, path, "", "")).Code; code != http.StatusOK {
			t.Errorf("%s without a token = %d, want %d", route, code, http.StatusOK)
		}
	}
}

func TestRoles(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	tokens := map[db.Role]string{
		db.RoleAdmin:          a.token,
		db.RoleReadOnly:       a.userLogin(t, "readonly@example.com", db.RoleReadOnly),
		db.RoleNetworkManager: a.userLogin(t, "nm@example.com", db.RoleNetworkManager),
		db.RoleSubmitter:      a.userLogin(t, "ota@example.com", db.RoleSubmitter),
	}

	const (
		admin = 1 << iota
		readOnly
		networkManager
		submitter
		all = admin | readOnly | networkManager | submitter
	)

	bits := map[db.Role]int{
		db.RoleAdmin: admin, db.RoleReadOnly: readOnly, db.RoleNetworkManager: networkManager, db.RoleSubmitter: submitter,
	}

	routes := map[string]int{
		"POST /api/v1/messages":                                admin | networkManager | submitter,
		"GET /api/v1/messages":                                 all,
		"GET /api/v1/messages/counts":                          all,
		"GET /api/v1/messages/1":                               all,
		"GET /api/v1/messages/1/attempts":                      all,
		"GET /api/v1/messages/1/content":                       admin | networkManager | submitter,
		"GET /api/v1/messages/retention":                       admin | readOnly | networkManager,
		"PUT /api/v1/messages/retention":                       admin | networkManager,
		"GET /api/v1/diameter":                                 admin | readOnly | networkManager,
		"GET /api/v1/diameter/peers":                           admin | readOnly | networkManager,
		"POST /api/v1/diameter/peers":                          admin | networkManager,
		"GET /api/v1/diameter/peers/1":                         admin | readOnly | networkManager,
		"PUT /api/v1/diameter/peers/1":                         admin | networkManager,
		"DELETE /api/v1/diameter/peers/1":                      admin | networkManager,
		"GET /api/v1/esmes":                                    admin | readOnly | networkManager,
		"POST /api/v1/esmes":                                   admin,
		"GET /api/v1/esmes/x":                                  admin | readOnly | networkManager,
		"PUT /api/v1/esmes/x":                                  admin,
		"DELETE /api/v1/esmes/x":                               admin,
		"GET /api/v1/emergency/services":                       admin | readOnly | networkManager,
		"POST /api/v1/emergency/services":                      admin | networkManager,
		"GET /api/v1/emergency/services/x":                     admin | readOnly | networkManager,
		"PUT /api/v1/emergency/services/x":                     admin | networkManager,
		"DELETE /api/v1/emergency/services/x":                  admin | networkManager,
		"POST /api/v1/emergency/services/x/suspend":            admin | networkManager,
		"POST /api/v1/emergency/services/x/resume":             admin | networkManager,
		"GET /api/v1/emergency/texts":                          admin | networkManager,
		"GET /api/v1/emergency/texts/counts":                   admin | readOnly | networkManager,
		"GET /api/v1/emergency/texts/1":                        admin | networkManager,
		"GET /api/v1/operator":                                 admin | readOnly | networkManager,
		"PUT /api/v1/operator":                                 admin | networkManager,
		"GET /api/v1/delivery":                                 admin | readOnly | networkManager,
		"PUT /api/v1/delivery":                                 admin | networkManager,
		"GET /api/v1/oidc":                                     admin,
		"PUT /api/v1/oidc":                                     admin,
		"GET /api/v1/cluster":                                  admin | readOnly | networkManager,
		"GET /api/v1/cluster/health":                           admin | readOnly | networkManager,
		"POST /api/v1/cluster/tokens":                          admin,
		"PUT /api/v1/cluster/members/x":                        admin,
		"DELETE /api/v1/cluster/members/x":                     admin,
		"POST /api/v1/cluster/members/x/drain":                 admin,
		"POST /api/v1/cluster/members/x/resume":                admin,
		"POST /api/v1/encryption/rotate":                       admin,
		"GET /api/v1/backup":                                   admin,
		"POST /api/v1/restore":                                 admin,
		"GET /api/v1/users/me":                                 all,
		"PUT /api/v1/users/me/password":                        all,
		"GET /api/v1/users/me/api-tokens":                      all,
		"POST /api/v1/users/me/api-tokens":                     all,
		"DELETE /api/v1/users/me/api-tokens/x":                 all,
		"GET /api/v1/users":                                    admin,
		"POST /api/v1/users":                                   admin,
		"GET /api/v1/users/nobody@example.com":                 admin,
		"PUT /api/v1/users/nobody@example.com":                 admin,
		"DELETE /api/v1/users/nobody@example.com":              admin,
		"PUT /api/v1/users/nobody@example.com/password":        admin,
		"DELETE /api/v1/users/nobody@example.com/password":     admin,
		"DELETE /api/v1/users/nobody@example.com/oidc":         admin,
		"GET /api/v1/users/nobody@example.com/api-tokens":      admin,
		"POST /api/v1/users/nobody@example.com/api-tokens":     admin,
		"DELETE /api/v1/users/nobody@example.com/api-tokens/x": admin,
		"GET /api/v1/pprof/":                                   admin,
		"GET /api/v1/pprof/allocs":                             admin,
		"GET /api/v1/pprof/goroutine":                          admin,
		"GET /api/v1/pprof/goroutineleak":                      admin,
		"GET /api/v1/pprof/heap":                               admin,
		"GET /api/v1/pprof/threadcreate":                       admin,
		"GET /api/v1/pprof/cmdline":                            admin,
		"GET /api/v1/pprof/profile?seconds=1":                  admin,
		"GET /api/v1/pprof/symbol":                             admin,
		"POST /api/v1/pprof/symbol":                            admin,
		"GET /api/v1/pprof/trace?seconds=0.01":                 admin,
	}

	protected := 0

	for _, public := range api.Routes() {
		if !public {
			protected++
		}
	}

	if len(routes) != protected {
		t.Fatalf("the test covers %d routes, but %d need a token", len(routes), protected)
	}

	for route, allowedRoles := range routes {
		method, path, _ := strings.Cut(route, " ")

		for role, token := range tokens {
			code := serve(a.handler, request(method, path, `{"invalid": true}`, token)).Code

			if allowed := allowedRoles&bits[role] != 0; allowed != (code != http.StatusForbidden) || code == http.StatusUnauthorized {
				t.Errorf("%s as role %d = %d, allowed %t", route, role, code, allowed)
			}
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	for _, req := range []*http.Request{
		request(http.MethodGet, "/api/v1/status", "", ""),
		request(http.MethodGet, "/api/v1/messages", "", ""),
		request(http.MethodGet, "/api/v1/messages", "", a.token),
		request(http.MethodGet, "/api/v1/metrics", "", ""),
		request(http.MethodGet, "/api/v1/openapi.yaml", "", ""),
		request(http.MethodGet, "/api/v1/unknown", "", ""),
	} {
		h := serve(a.handler, req).Header()

		for name, want := range map[string]string{
			"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer",
			"Strict-Transport-Security": "", "Cache-Control": "no-store",
		} {
			if got := h.Get(name); got != want {
				t.Errorf("%s %s: %s = %q, want %q", req.Method, req.URL, name, got, want)
			}
		}
	}

	cfg := testConfig(t, openStore(t))
	cfg.SecureCookie = true
	cfg.Frontend = fstest.MapFS{
		"index.html":         {Data: []byte("<html></html>")},
		"assets/index-a1.js": {Data: []byte("console.log(1)")},
	}

	for path, want := range map[string]string{"/": "", "/assets/index-a1.js": "public, max-age=31536000, immutable"} {
		if got := serve(api.NewHandler(cfg), request(http.MethodGet, path, "", "")).Header().Get("Cache-Control"); got != want {
			t.Errorf("GET %s: Cache-Control = %q, want %q", path, got, want)
		}
	}

	if got := serve(api.NewHandler(cfg), request(http.MethodGet, "/api/v1/status", "", "")).Header().
		Get("Strict-Transport-Security"); got != "max-age=31536000" {
		t.Fatalf("Strict-Transport-Security with TLS = %q", got)
	}
}

func TestCrossOriginRequestsAreRejected(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})
	_, cookie := a.login(t, testAdmin, testPassword)

	tests := map[string]struct {
		headers map[string]string
		want    int
	}{
		"from another site":            {map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		"from another origin":          {map[string]string{"Origin": "http://evil.example"}, http.StatusForbidden},
		"from the UI":                  {map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusOK},
		"from a client without a page": {nil, http.StatusOK},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			req := request(http.MethodPost, "/api/v1/auth/refresh", "", "")
			req.AddCookie(cookie)

			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}

			if code := serve(a.handler, req).Code; code != tc.want {
				t.Fatalf("refresh = %d, want %d", code, tc.want)
			}
		})
	}
}
