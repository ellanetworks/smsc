package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/smsc/internal/api"
	"github.com/ellanetworks/smsc/internal/db"
)

const tccESMEBody = `{"system_id": "tcc", "user": "tcc@example.com", "password": "secret"}`

func newEmergencyAPI(t *testing.T) *testAPI {
	t.Helper()

	a := newTestAPI(t, fakeDiameter{})
	a.createUser(t, "tcc@example.com", db.RoleSubmitter)
	a.createESME(t, tccESMEBody)

	return a
}

func (a *testAPI) createEmergencyService(t *testing.T, params api.EmergencyServiceParams) api.EmergencyService {
	t.Helper()

	body, _ := json.Marshal(params)

	code, result, msg := a.do(t, http.MethodPost, "/api/v1/emergency/services", string(body))
	if code != http.StatusCreated {
		t.Fatalf("POST /api/v1/emergency/services = %d %q", code, msg)
	}

	return decode[api.EmergencyService](t, result)
}

func textTo911() api.EmergencyServiceParams {
	return api.EmergencyServiceParams{
		Name: "text-to-911", Numbers: []string{"911"}, ESMEs: []string{},
		BounceBack: new("Text to 911 is not available. Please make a voice call to 911."),
	}
}

func (a *testAPI) emergencyText(t *testing.T, to string) int64 {
	t.Helper()

	id, err := a.store.CreateMessage(context.Background(), db.NewMessage{
		Originator: db.Address{Digits: "15550001111", TypeOfNumber: 1, NumberingPlan: 1},
		Recipient:  db.Address{Digits: to, NumberingPlan: 1},
		MSISDN:     "1" + to, Origin: db.OriginMobile,
		TPDU:        []byte{0x01, 0x00, 0x03, 0x81, 0x19, 0xf1, 0x00, 0x00, 0x04, 0xe8, 0x32, 0x9b, 0x0e},
		SubmittedAt: testNow, ExpiresAt: testNow.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	return id
}

func TestEmergencyServiceLifecycle(t *testing.T) {
	a := newEmergencyAPI(t)

	params := textTo911()
	params.ESMEs = []string{"tcc"}

	created := a.createEmergencyService(t, params)
	if len(created.ESMEs) != 1 || created.ESMEs[0].SystemID != "tcc" || created.ESMEs[0].Bound ||
		created.Suspension != nil {
		t.Fatalf("created = %+v", created)
	}

	code, result, _ := a.do(t, http.MethodGet, "/api/v1/esmes/tcc", "")
	if esme := decode[api.ESME](t, result); code != http.StatusOK || len(esme.EmergencyServices) != 1 {
		t.Fatalf("GET /api/v1/esmes/tcc = %d %+v", code, esme)
	}

	if code, _, msg := a.do(t, http.MethodPost, "/api/v1/emergency/services/text-to-911/suspend",
		`{"reason": "PSAP maintenance"}`); code != http.StatusOK {
		t.Fatalf("suspend = %d %q", code, msg)
	}

	code, result, _ = a.do(t, http.MethodGet, "/api/v1/emergency/services/text-to-911", "")
	if s := decode[api.EmergencyService](t, result); code != http.StatusOK || s.Suspension == nil ||
		s.Suspension.Reason != "PSAP maintenance" || s.Suspension.By != testAdmin {
		t.Fatalf("suspended service = %d %+v", code, s)
	}

	if events := a.auditEvents(t, "suspend_emergency_service"); len(events) != 1 ||
		!strings.Contains(events[0], "PSAP maintenance") {
		t.Fatalf("suspend audit = %v", events)
	}

	if code, _, msg := a.do(t, http.MethodPost, "/api/v1/emergency/services/text-to-911/resume", ""); code != http.StatusOK {
		t.Fatalf("resume = %d %q", code, msg)
	}

	params.Numbers = []string{"911", "9911"}
	body, _ := json.Marshal(params)

	code, result, msg := a.do(t, http.MethodPut, "/api/v1/emergency/services/text-to-911", string(body))
	if s := decode[api.EmergencyService](t, result); code != http.StatusOK || len(s.Numbers) != 2 ||
		s.Suspension != nil {
		t.Fatalf("PUT = %d %q %+v", code, msg, s)
	}

	if code, _, _ := a.do(t, http.MethodDelete, "/api/v1/esmes/tcc", ""); code != http.StatusConflict {
		t.Fatalf("DELETE of a listed ESME ESME = %d, want %d", code, http.StatusConflict)
	}

	if code, _, msg := a.do(t, http.MethodDelete, "/api/v1/emergency/services/text-to-911", ""); code != http.StatusOK {
		t.Fatalf("DELETE = %d %q", code, msg)
	}

	if code, _, _ := a.do(t, http.MethodGet, "/api/v1/emergency/services/text-to-911", ""); code != http.StatusNotFound {
		t.Fatalf("GET after DELETE = %d", code)
	}
}

func TestEmergencyServiceRefusals(t *testing.T) {
	a := newEmergencyAPI(t)

	params := textTo911()
	a.createEmergencyService(t, params)

	for name, c := range map[string]struct {
		change func(*api.EmergencyServiceParams)
		code   int
	}{
		"the same name":       {func(p *api.EmergencyServiceParams) { p.Numbers = []string{"999"} }, http.StatusConflict},
		"a taken number":      {func(p *api.EmergencyServiceParams) { p.Name = "other" }, http.StatusConflict},
		"an unknown ESME":     {func(p *api.EmergencyServiceParams) { p.Name, p.ESMEs = "other", []string{"nope"} }, http.StatusBadRequest},
		"a long bounce-back":  {func(p *api.EmergencyServiceParams) { p.Name, p.BounceBack = "other", new(strings.Repeat("a", 161)) }, http.StatusBadRequest},
		"a name with a space": {func(p *api.EmergencyServiceParams) { p.Name = "text to 911" }, http.StatusBadRequest},
	} {
		p := textTo911()
		c.change(&p)
		body, _ := json.Marshal(p)

		if code, _, msg := a.do(t, http.MethodPost, "/api/v1/emergency/services", string(body)); code != c.code {
			t.Errorf("%s = %d %q, want %d", name, code, msg, c.code)
		}
	}

	if code, _, msg := a.do(t, http.MethodPost, "/api/v1/esmes",
		`{"system_id": "app", "user": "tcc@example.com", "password": "secret", "routes": ["900-919"]}`); code != http.StatusConflict {
		t.Fatalf("an ESME route over 911 = %d %q", code, msg)
	}

	if code, _, msg := a.do(t, http.MethodPost, "/api/v1/emergency/services/text-to-911/suspend",
		`{"reason": ""}`); code != http.StatusBadRequest {
		t.Fatalf("suspend without a reason = %d %q", code, msg)
	}
}

func TestEmergencyTextRecords(t *testing.T) {
	a := newEmergencyAPI(t)
	a.createEmergencyService(t, textTo911())

	id := a.emergencyText(t, "911")

	code, result, msg := a.do(t, http.MethodGet, "/api/v1/emergency/texts?service=text-to-911&outcome=bounced", "")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/emergency/texts = %d %q", code, msg)
	}

	texts := decode[api.ListEmergencyTextsResponse](t, result).Items

	code, result, _ = a.do(t, http.MethodGet, "/api/v1/messages/"+strconv.FormatInt(id, 10), "")
	if m := decode[api.Message](t, result); code != http.StatusOK || m.To != "911" {
		t.Fatalf("GET the emergency text = %d, to %q; want 911", code, m.To)
	}

	if len(texts) != 1 || texts[0].MessageID != id || texts[0].From != "+15550001111" || texts[0].Reason != "no_esme" ||
		texts[0].BounceBackMessageID == 0 {
		t.Fatalf("texts = %+v", texts)
	}

	code, result, _ = a.do(t, http.MethodGet, "/api/v1/emergency/texts?outcome=delivered", "")
	if texts := decode[api.ListEmergencyTextsResponse](t, result).Items; code != http.StatusOK || len(texts) != 0 {
		t.Fatalf("delivered texts = %d %+v", code, texts)
	}

	if code, _, _ := a.do(t, http.MethodGet, "/api/v1/emergency/texts?outcome=lost", ""); code != http.StatusBadRequest {
		t.Fatalf("an unknown outcome = %d", code)
	}

	code, result, _ = a.do(t, http.MethodGet, "/api/v1/emergency/texts/"+strconv.FormatInt(texts[0].ID, 10), "")
	if got := decode[api.EmergencyText](t, result); code != http.StatusOK || got.ID != texts[0].ID {
		t.Fatalf("GET one text = %d %+v", code, got)
	}

	if events := a.auditEvents(t, "read_emergency_texts"); len(events) != 3 {
		t.Fatalf("read audit = %v", events)
	}
}

func TestEmergencyTextsPage(t *testing.T) {
	a := newEmergencyAPI(t)
	a.createEmergencyService(t, textTo911())

	for range 3 {
		a.emergencyText(t, "911")
	}

	code, result, _ := a.do(t, http.MethodGet, "/api/v1/emergency/texts?limit=2", "")

	page := decode[api.ListEmergencyTextsResponse](t, result)
	if code != http.StatusOK || len(page.Items) != 2 || page.NextBefore != page.Items[1].ID {
		t.Fatalf("first page = %d %+v", code, page)
	}

	_, result, _ = a.do(t, http.MethodGet, "/api/v1/emergency/texts?limit=2&before="+strconv.FormatInt(page.NextBefore, 10), "")

	if next := decode[api.ListEmergencyTextsResponse](t, result); len(next.Items) != 1 || next.NextBefore != 0 {
		t.Fatalf("second page = %+v", next)
	}
}

func TestEmergencyRecordsRetention(t *testing.T) {
	a := newTestAPI(t, fakeDiameter{})

	code, result, _ := a.do(t, http.MethodGet, "/api/v1/messages/retention", "")
	if r := decode[api.RetentionSettings](t, result); code != http.StatusOK || r.EmergencyRecordsDays == nil ||
		*r.EmergencyRecordsDays != 730 {
		t.Fatalf("retention = %d %+v", code, r)
	}

	code, result, msg := a.do(t, http.MethodPut, "/api/v1/messages/retention", `{"days": 10, "emergency_records_days": 365}`)
	if r := decode[api.RetentionSettings](t, result); code != http.StatusOK || r.Days != 10 ||
		*r.EmergencyRecordsDays != 365 {
		t.Fatalf("PUT retention = %d %q %+v", code, msg, r)
	}

	code, result, _ = a.do(t, http.MethodPut, "/api/v1/messages/retention", `{"days": 11}`)
	if r := decode[api.RetentionSettings](t, result); code != http.StatusOK || *r.EmergencyRecordsDays != 365 {
		t.Fatalf("PUT retention without emergency records = %d %+v", code, r)
	}

	if code, _, _ := a.do(t, http.MethodPut, "/api/v1/messages/retention",
		`{"days": 11, "emergency_records_days": 0}`); code != http.StatusBadRequest {
		t.Fatalf("no emergency records retention = %d", code)
	}
}

func TestAMLServiceSharesNumbersWithoutBounceBack(t *testing.T) {
	a := newEmergencyAPI(t)
	a.createEmergencyService(t, textTo911())

	aml := api.EmergencyServiceParams{Name: "aml", AML: true, Numbers: []string{"911"}, ESMEs: []string{"tcc"}}

	created := a.createEmergencyService(t, aml)
	if !created.AML || created.BounceBack != nil {
		t.Fatalf("AML service = %+v", created)
	}

	aml.Name, aml.BounceBack = "aml-bounce", textTo911().BounceBack
	body, _ := json.Marshal(aml)

	if code, _, msg := a.do(t, http.MethodPost, "/api/v1/emergency/services", string(body)); code != http.StatusBadRequest ||
		!strings.Contains(msg, "AML") {
		t.Fatalf("an AML service with a bounce-back = %d %q", code, msg)
	}
}

func TestAtMostEightEmergencyServices(t *testing.T) {
	a := newEmergencyAPI(t)

	for i := range 8 {
		a.createEmergencyService(t, api.EmergencyServiceParams{
			Name: "service-" + strconv.Itoa(i), Numbers: []string{strconv.Itoa(900 + i)}, ESMEs: []string{}, BounceBack: textTo911().BounceBack,
		})
	}

	body, _ := json.Marshal(api.EmergencyServiceParams{Name: "ninth", Numbers: []string{"999"}, ESMEs: []string{}, BounceBack: textTo911().BounceBack})

	if code, _, msg := a.do(t, http.MethodPost, "/api/v1/emergency/services", string(body)); code != http.StatusBadRequest ||
		!strings.Contains(msg, "8 emergency services") {
		t.Fatalf("a ninth service = %d %q", code, msg)
	}
}

func TestCountEmergencyTexts(t *testing.T) {
	a := newEmergencyAPI(t)
	a.createEmergencyService(t, textTo911())
	a.emergencyText(t, "911")

	code, result, msg := a.do(t, http.MethodGet, "/api/v1/emergency/texts/counts", "")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/emergency/texts/counts = %d %q", code, msg)
	}

	want := []api.EmergencyTextCount{{Service: "text-to-911", Outcome: "bounced", Count: 1}}
	if got := decode[api.EmergencyTextCounts](t, result).Items; !reflect.DeepEqual(got, want) {
		t.Fatalf("counts = %+v, want %+v", got, want)
	}

	code, result, _ = a.do(t, http.MethodGet, "/api/v1/emergency/texts/counts?start=2100-01-01T00:00:00Z", "")
	if got := decode[api.EmergencyTextCounts](t, result).Items; code != http.StatusOK || len(got) != 0 {
		t.Fatalf("counts after the texts = %d %+v", code, got)
	}

	if code, _, _ := a.do(t, http.MethodGet, "/api/v1/emergency/texts/counts?start=yesterday", ""); code != http.StatusBadRequest {
		t.Fatalf("an invalid start = %d", code)
	}

	if events := a.auditEvents(t, "read_emergency_texts"); len(events) != 0 {
		t.Fatalf("read audit = %v, want none for counts", events)
	}
}
