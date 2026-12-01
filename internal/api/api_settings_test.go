package api_test

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/smsc/internal/api"
)

const (
	validOperator = `{"mcc": "208", "mnc": "10", "service_centre_address": "+33600000000", "numbering": {"country_code": "33", "national_prefix": "0", "international_prefix": "00"}}`
	validDelivery = `{"default_validity_seconds": 172800, "retry_intervals_seconds": [30, 600]}`
)

func TestGetSettings(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	_, result, _ := a.do(t, http.MethodGet, "/api/v1/operator", "")
	if got, want := decode[api.OperatorSettings](t, result), (api.OperatorSettings{
		MCC:                  "001",
		MNC:                  "01",
		ServiceCentreAddress: "+15550000000",
		Numbering:            api.NumberingSettings{CountryCode: "1", NationalPrefix: "1", InternationalPrefix: "011"},
	}); !reflect.DeepEqual(got, want) {
		t.Fatalf("operator = %+v, want %+v", got, want)
	}

	_, result, _ = a.do(t, http.MethodGet, "/api/v1/delivery", "")
	if got, want := decode[api.DeliverySettings](t, result), (api.DeliverySettings{
		DefaultValiditySeconds: 86400,
		RetryIntervalsSeconds:  []int64{60, 300, 900, 3600},
	}); !reflect.DeepEqual(got, want) {
		t.Fatalf("delivery = %+v, want %+v", got, want)
	}
}

func TestUpdateSettings(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	for path, body := range map[string]string{
		"/api/v1/operator": validOperator,
		"/api/v1/delivery": validDelivery,
	} {
		if code, _, errMsg := a.do(t, http.MethodPut, path, body); code != http.StatusOK {
			t.Fatalf("PUT %s = %d %q", path, code, errMsg)
		}
	}

	stored, err := a.store.GetSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if stored.Operator.ServiceCentreAddress != "33600000000" || stored.Operator.Realm() != "epc.mnc010.mcc208.3gppnetwork.org" ||
		stored.Delivery.DefaultValidity != 48*time.Hour || len(stored.Delivery.RetryIntervals) != 2 {
		t.Fatalf("stored = %+v", stored)
	}

	a.create(t, "+15550001111", "+15551230002", "hello")

	m, err := a.store.GetMessage(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}

	if got := m.ExpiresAt.Sub(m.SubmittedAt); got != 48*time.Hour {
		t.Fatalf("validity of a new message = %s, want the updated 48h", got)
	}
}

func TestUpdateSettingsKeepsOtherAreas(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	if code, _, errMsg := a.do(t, http.MethodPut, "/api/v1/operator", validOperator); code != http.StatusOK {
		t.Fatalf("PUT operator = %d %q", code, errMsg)
	}

	_, result, _ := a.do(t, http.MethodGet, "/api/v1/delivery", "")
	if got := decode[api.DeliverySettings](t, result); got.DefaultValiditySeconds != 86400 {
		t.Fatalf("delivery changed by an operator update: %+v", got)
	}
}

func TestUpdateSettingsRejectsInvalidInput(t *testing.T) {
	tests := map[string]struct{ path, body, from, to, want string }{
		"not JSON":                {"/api/v1/operator", validOperator, `{`, `[`, "Invalid request data"},
		"unknown field":           {"/api/v1/operator", validOperator, `"numbering"`, `"unknown": 1, "numbering"`, "Invalid request data"},
		"short mcc":               {"/api/v1/operator", validOperator, `"mcc": "208"`, `"mcc": "20"`, "mcc must be 3 digits"},
		"long mnc":                {"/api/v1/operator", validOperator, `"mnc": "10"`, `"mnc": "0010"`, "mnc must be 2 or 3 digits"},
		"missing sc address":      {"/api/v1/operator", validOperator, `"+33600000000"`, `""`, "service_centre_address must be an E.164 number such as +15550000000"},
		"sc address without +":    {"/api/v1/operator", validOperator, `"+33600000000"`, `"33600000000"`, "service_centre_address must be an E.164 number such as +15550000000"},
		"long sc address":         {"/api/v1/operator", validOperator, `"+33600000000"`, `"+3360000000000000"`, "service_centre_address must be an E.164 number such as +15550000000"},
		"long country code":       {"/api/v1/operator", validOperator, `"country_code": "33"`, `"country_code": "3333"`, "numbering.country_code must be 1 to 3 digits, not starting with 0"},
		"country code with 0":     {"/api/v1/operator", validOperator, `"country_code": "33"`, `"country_code": "033"`, "numbering.country_code must be 1 to 3 digits, not starting with 0"},
		"long national prefix":    {"/api/v1/operator", validOperator, `"national_prefix": "0"`, `"national_prefix": "00000"`, "numbering.national_prefix must be up to 4 digits"},
		"same prefixes":           {"/api/v1/operator", validOperator, `"international_prefix": "00"`, `"international_prefix": "0"`, "numbering.national_prefix and numbering.international_prefix must differ"},
		"bad national prefix":     {"/api/v1/operator", validOperator, `"national_prefix": "0"`, `"national_prefix": "+"`, "numbering.national_prefix must be up to 4 digits"},
		"bad intl prefix":         {"/api/v1/operator", validOperator, `"international_prefix": "00"`, `"international_prefix": "+"`, "numbering.international_prefix must be up to 4 digits"},
		"zero validity":           {"/api/v1/delivery", validDelivery, `172800`, `0`, "default_validity_seconds must be between 1 and 315360000"},
		"validity over 10 years":  {"/api/v1/delivery", validDelivery, `172800`, `315360001`, "default_validity_seconds must be between 1 and 315360000"},
		"zero retry interval":     {"/api/v1/delivery", validDelivery, `[30, 600]`, `[30, 0]`, "retry_intervals_seconds must be between 1 and 9223372036"},
		"negative retry interval": {"/api/v1/delivery", validDelivery, `[30, 600]`, `[-30]`, "retry_intervals_seconds must be between 1 and 9223372036"},
		"body over 64 KiB":        {"/api/v1/delivery", validDelivery, `[30, 600]`, `[30` + strings.Repeat(", 600", 20000) + `]`, "Invalid request data"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			a := newTestAPI(t, fakeDiameter{})

			body := strings.Replace(tc.body, tc.from, tc.to, 1)
			if body == tc.body {
				t.Fatalf("test edit %q did not apply", tc.from)
			}

			_, before, _ := a.do(t, http.MethodGet, tc.path, "")

			code, _, errMsg := a.do(t, http.MethodPut, tc.path, body)
			if code != http.StatusBadRequest || errMsg != tc.want {
				t.Fatalf("put = %d %q, want 400 %q", code, errMsg, tc.want)
			}

			if _, after, _ := a.do(t, http.MethodGet, tc.path, ""); string(after) != string(before) {
				t.Fatalf("settings changed after a rejected update: %s -> %s", before, after)
			}
		})
	}
}

func TestUpdateDeliveryAcceptsNoRetries(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	body := strings.Replace(validDelivery, `[30, 600]`, `[]`, 1)

	code, result, errMsg := a.do(t, http.MethodPut, "/api/v1/delivery", body)
	if code != http.StatusOK {
		t.Fatalf("put = %d %q", code, errMsg)
	}

	if got := decode[api.DeliverySettings](t, result); len(got.RetryIntervalsSeconds) != 0 {
		t.Fatalf("delivery = %+v", got)
	}
}

func TestMessageRetention(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	code, result, _ := a.do(t, http.MethodGet, "/api/v1/messages/retention", "")
	if got := decode[api.RetentionSettings](t, result); code != http.StatusOK || got.Days != 30 {
		t.Fatalf("GET = %d %+v, want 30 days", code, got)
	}

	code, result, errMsg := a.do(t, http.MethodPut, "/api/v1/messages/retention", `{"days": 7}`)
	if got := decode[api.RetentionSettings](t, result); code != http.StatusOK || got.Days != 7 {
		t.Fatalf("PUT = %d %+v %q", code, got, errMsg)
	}

	s, err := a.store.GetSettings(context.Background())
	if err != nil || s.Retention.Messages != 7*24*time.Hour {
		t.Fatalf("stored retention = %v, %v", s.Retention, err)
	}

	for body, want := range map[string]string{
		`{"days": 0}`:             "days must be between 1 and 106751",
		`{"days": -1}`:            "days must be between 1 and 106751",
		`{"days": 106752}`:        "days must be between 1 and 106751",
		`{"days": 1.5}`:           "Invalid request data",
		`{"days": "7"}`:           "Invalid request data",
		`{"days": 7, "hours": 1}`: "Invalid request data",
	} {
		if code, _, errMsg := a.do(t, http.MethodPut, "/api/v1/messages/retention", body); code != http.StatusBadRequest ||
			errMsg != want {
			t.Errorf("PUT %s = %d %q, want 400 %q", body, code, errMsg, want)
		}
	}

	if _, result, _ := a.do(t, http.MethodGet, "/api/v1/messages/retention", ""); decode[api.RetentionSettings](t, result).Days != 7 {
		t.Fatalf("retention changed after rejected updates: %s", result)
	}
}

func TestSettingsChangesAreAudited(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	for path, body := range map[string]string{
		"/api/v1/operator":           validOperator,
		"/api/v1/delivery":           validDelivery,
		"/api/v1/messages/retention": `{"days": 1}`,
	} {
		if code, _, errMsg := a.do(t, http.MethodPut, path, body); code != http.StatusOK {
			t.Fatalf("PUT %s = %d %q", path, code, errMsg)
		}
	}

	if code, _, _ := a.do(t, http.MethodPut, "/api/v1/messages/retention", `{"days": 0}`); code != http.StatusBadRequest {
		t.Fatalf("invalid PUT retention = %d", code)
	}

	for action, want := range map[string]string{
		"update_operator": testAdmin + `: Operator settings changed from {"mcc":"001","mnc":"01",` +
			`"service_centre_address":"+15550000000","numbering":{"country_code":"1","national_prefix":"1",` +
			`"international_prefix":"011"}} to {"mcc":"208","mnc":"10","service_centre_address":"+33600000000",` +
			`"numbering":{"country_code":"33","national_prefix":"0","international_prefix":"00"}}`,
		"update_delivery": testAdmin + `: Delivery settings changed from {"default_validity_seconds":86400,` +
			`"retry_intervals_seconds":[60,300,900,3600]} to {"default_validity_seconds":172800,"retry_intervals_seconds":[30,600]}`,
	} {
		if got := a.auditEvents(t, action); len(got) != 1 || got[0] != want {
			t.Errorf("%s events = %q, want %q", action, got, want)
		}
	}

	got := a.auditEvents(t, "update_retention")
	if len(got) != 1 || !strings.HasPrefix(got[0], testAdmin+`: Retention settings changed from {"days":`) ||
		!strings.HasSuffix(got[0], ` to {"days":1,"emergency_records_days":730}`) {
		t.Fatalf("update_retention events = %q", got)
	}

	if code, _, _ := a.do(t, http.MethodPut, "/api/v1/messages/retention", `{"days": 1}`); code != http.StatusOK {
		t.Fatalf("second PUT retention = %d", code)
	}

	if got := a.auditEvents(t, "update_retention"); len(got) != 2 ||
		got[1] != testAdmin+`: Retention settings saved unchanged: {"days":1,"emergency_records_days":730}` {
		t.Fatalf("update_retention events = %q", got)
	}
}
