package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ellanetworks/smsc/internal/api"
	"github.com/ellanetworks/smsc/version"
)

func TestGetStatus(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	code, result, _ := a.do(t, http.MethodGet, "/api/v1/status", "")
	if code != http.StatusOK {
		t.Fatalf("code = %d", code)
	}

	if got, want := decode[api.Status](t, result), (api.Status{Version: version.Get().Version, Revision: version.Get().Revision, Initialized: true}); got != want {
		t.Fatalf("status = %+v, want %+v", got, want)
	}
}

func TestGetStatusEncryptionKey(t *testing.T) {
	for _, keyType := range []string{"file", "pkcs11"} {
		t.Run(keyType, func(t *testing.T) {
			cfg := testConfig(t, openStore(t))
			cfg.EncryptionKey = keyType

			rec := serve(api.NewHandler(cfg), request(http.MethodGet, "/api/v1/status", "", ""))
			if rec.Code != http.StatusOK {
				t.Fatalf("code = %d", rec.Code)
			}

			var resp struct {
				Result api.Status `json:"result"`
			}

			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}

			if resp.Result.EncryptionKey != keyType {
				t.Fatalf("encryption_key = %q, want %q", resp.Result.EncryptionKey, keyType)
			}
		})
	}
}
