package db

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/smsc/internal/tpdu"
)

const bounceBackText = "Text to 911 is not available. Please make a voice call to 911."

type emergencyFixture struct {
	d     *DB
	user  int64
	tcc   int64
	other int64
	now   time.Time
}

func newEmergencyFixture(t *testing.T) emergencyFixture {
	t.Helper()

	d := openTestDB(t)
	user := createTestUser(t, d, "tcc@example.com", RoleSubmitter)

	return emergencyFixture{
		d:     d,
		user:  user,
		tcc:   createTestESME(t, d, testESME("tcc", user)),
		other: createTestESME(t, d, testESME("tcc2", user)),
		now:   time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC),
	}
}

func (f emergencyFixture) service(t *testing.T, esmes ...int64) int64 {
	t.Helper()

	id, err := f.d.CreateEmergencyService(context.Background(), EmergencyService{
		Name:       "text-to-911",
		Numbers:    []string{"911"},
		ESMEs:      esmes,
		BounceBack: bounceBackText,
		CreatedAt:  f.now,
	})
	if err != nil {
		t.Fatalf("CreateEmergencyService: %v", err)
	}

	return id
}

func (f emergencyFixture) bind(t *testing.T, esmeID int64, session uint64) {
	t.Helper()

	if err := f.d.OpenSMPPSession(context.Background(), SMPPSession{
		NodeID: "node-a", SessionID: session, ESMEID: esmeID, BindType: "transceiver", Remote: "192.0.2.7:1234",
		BoundAt: f.now,
	}, 10); err != nil {
		t.Fatalf("OpenSMPPSession: %v", err)
	}
}

func emergencySubmit(to string, udhi bool, dcs, udl byte, ud []byte) []byte {
	b, err := tpdu.Submit{
		Destination:      tpdu.Address{TypeOfNumber: 0, NumberingPlan: 1, Digits: to},
		UserDataHeader:   udhi,
		DataCodingScheme: dcs,
		UserDataLength:   udl,
		UserData:         ud,
	}.Encode()
	if err != nil {
		panic(err)
	}

	return b
}

func (f emergencyFixture) text(t *testing.T, to string, ton uint8) int64 {
	t.Helper()

	parts, _, err := tpdu.EncodeText("help", 0)
	if err != nil {
		t.Fatal(err)
	}

	id, err := f.d.CreateMessage(context.Background(), NewMessage{
		Originator:  testOriginator,
		Recipient:   Address{Digits: to, TypeOfNumber: ton, NumberingPlan: 1},
		MSISDN:      "1" + to,
		Origin:      OriginMobile,
		IMSI:        "001010000000001",
		TPDU:        emergencySubmit(to, false, parts[0].DataCodingScheme, parts[0].UserDataLength, parts[0].UserData),
		SubmittedAt: f.now,
		ExpiresAt:   f.now.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateMessage: %v", err)
	}

	return id
}

func (f emergencyFixture) record(t *testing.T, messageID int64) EmergencyText {
	t.Helper()

	texts, err := f.d.ListEmergencyTexts(context.Background(), EmergencyTextFilter{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range texts {
		if r.MessageID == messageID {
			return r
		}
	}

	t.Fatalf("no emergency record for message %d", messageID)

	return EmergencyText{}
}

func (f emergencyFixture) bounceBack(t *testing.T, r EmergencyText) Message {
	t.Helper()

	if r.BounceBackMessageID == 0 {
		t.Fatalf("record %+v has no bounce-back", r)
	}

	m, err := f.d.GetMessage(context.Background(), r.BounceBackMessageID)
	if err != nil {
		t.Fatal(err)
	}

	return m
}

func (f emergencyFixture) claim(t *testing.T, esmeID int64, at time.Time) []Notification {
	t.Helper()

	due, err := f.d.ClaimNotifications(context.Background(), "node-a", esmeID, at, time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}

	return due
}

func TestEmergencyTextWithoutAnESMEBouncesBack(t *testing.T) {
	f := newEmergencyFixture(t)
	f.service(t)

	id := f.text(t, "911", 0)

	r := f.record(t, id)
	if r.Outcome != EmergencyBounced || r.Reason != ReasonNoESME || r.Number != "911" ||
		r.Originator != testOriginator.Digits || r.IMSI != "001010000000001" {
		t.Fatalf("record = %+v, want bounced for no ESME", r)
	}

	m, err := f.d.GetMessage(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}

	if m.Status != StatusFailed {
		t.Fatalf("emergency text status = %s, want failed", m.Status)
	}

	b := f.bounceBack(t, r)
	if b.Status != StatusPending || b.MSISDN != testOriginator.Digits || b.Originator.Digits != "911" ||
		b.Recipient.TypeOfNumber != tpdu.TypeOfNumberInternational || !b.NextAttemptAt.Equal(f.now) {
		t.Fatalf("bounce-back = %+v", b)
	}

	submit, err := tpdu.DecodeSubmit(b.TPDU)
	if err != nil {
		t.Fatal(err)
	}

	content, err := submit.Content()
	if err != nil || content.Text != bounceBackText {
		t.Fatalf("bounce-back text = %q, %v", content.Text, err)
	}

	next, ok, err := f.d.NextDue(context.Background(), testOriginator.Digits, f.now)
	if err != nil || !ok || next.ID != b.ID || !next.Priority {
		t.Fatalf("NextDue = %+v, %t, %v; want the bounce-back with priority", next, ok, err)
	}
}

func TestEmergencyTextWhileSuspendedBouncesBack(t *testing.T) {
	f := newEmergencyFixture(t)
	f.bind(t, f.tcc, 1)
	service := f.service(t, f.tcc)

	if err := f.d.SuspendEmergencyService(context.Background(), service, "admin@example.com", "PSAP outage",
		f.now); err != nil {
		t.Fatal(err)
	}

	r := f.record(t, f.text(t, "911", 0))
	if r.Outcome != EmergencyBounced || r.Reason != ReasonSuspended {
		t.Fatalf("record = %+v, want bounced while suspended", r)
	}

	if err := f.d.ResumeEmergencyService(context.Background(), service); err != nil {
		t.Fatal(err)
	}

	if r := f.record(t, f.text(t, "911", 6)); r.Outcome != "" || r.ESME != "tcc" {
		t.Fatalf("record after resuming = %+v, want in delivery to tcc", r)
	}
}

func TestEmergencyTextGoesToTheBoundESMEFirst(t *testing.T) {
	f := newEmergencyFixture(t)
	f.bind(t, f.tcc, 1)
	f.service(t, f.tcc)

	tcc := testESME("tcc", f.user)
	tcc.ID, tcc.Routes = f.tcc, []string{testRange}

	if err := f.d.UpdateESME(context.Background(), tcc); err != nil {
		t.Fatal(err)
	}

	if _, err := f.d.CreateMessage(context.Background(), delegatedMessage(moFixture{d: f.d, now: f.now}, "40000", false,
		f.now.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}

	id := f.text(t, "911", 0)

	due := f.claim(t, f.tcc, f.now)
	if len(due) != 2 || due[0].Message.ID != id || due[0].EmergencyServiceID == 0 || due[0].ESMEPosition != 0 {
		t.Fatalf("claimed = %+v, want the emergency text first", due)
	}

	if err := f.d.CloseMODelivery(context.Background(), due[0].ID, NotificationAcknowledged,
		f.now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}

	r := f.record(t, id)
	if r.Outcome != EmergencyDelivered || r.ESME != "tcc" || !r.AcknowledgedAt.Equal(f.now.Add(2*time.Second)) ||
		r.BounceBackMessageID != 0 {
		t.Fatalf("record = %+v, want delivered to tcc", r)
	}
}

func TestEmergencyTextFailsOverThenBouncesBack(t *testing.T) {
	f := newEmergencyFixture(t)
	f.bind(t, f.tcc, 1)
	f.bind(t, f.other, 2)
	f.service(t, f.tcc, f.other)

	id := f.text(t, "911", 0)

	first := f.claim(t, f.tcc, f.now)
	if len(first) != 1 {
		t.Fatalf("claimed %d at the first ESME", len(first))
	}

	r, err := f.d.FailoverEmergency(context.Background(), first[0].ID, 0, f.now.Add(time.Second))
	if err != nil || !r.FailedOver {
		t.Fatalf("FailoverEmergency = %+v, %v", r, err)
	}

	if r, err := f.d.FailoverEmergency(context.Background(), first[0].ID, 0, f.now.Add(time.Second)); err != nil ||
		r.FailedOver || r.Outcome != "" {
		t.Fatalf("a stale failover = %+v, %v; want nothing", r, err)
	}

	second := f.claim(t, f.other, f.now.Add(time.Second))
	if len(second) != 1 || second[0].ESMEPosition != 1 || second[0].Attempts != 0 {
		t.Fatalf("claimed at the second ESME = %+v", second)
	}

	r, err = f.d.FailoverEmergency(context.Background(), second[0].ID, 1, f.now.Add(2*time.Second))
	if err != nil || r.Outcome != EmergencyBounced || r.Reason != ReasonRefused {
		t.Fatalf("last failover = %+v, %v", r, err)
	}

	rec := f.record(t, id)
	if rec.Failovers != 1 || rec.ESME != "tcc2" || rec.Reason != ReasonRefused {
		t.Fatalf("record = %+v", rec)
	}

	f.bounceBack(t, rec)
}

func TestEmergencySweep(t *testing.T) {
	f := newEmergencyFixture(t)
	f.bind(t, f.tcc, 1)
	f.service(t, f.tcc)

	timedOut := f.text(t, "911", 0)

	if results, err := f.d.SweepEmergencies(context.Background(), f.now.Add(10*time.Second)); err != nil ||
		len(results) != 0 {
		t.Fatalf("sweep before the deadline = %+v, %v", results, err)
	}

	results, err := f.d.SweepEmergencies(context.Background(), f.now.Add(30*time.Second))
	if err != nil || len(results) != 1 || results[0].Reason != ReasonTimeout || results[0].MessageID != timedOut {
		t.Fatalf("sweep at the deadline = %+v, %v", results, err)
	}

	unbound := f.text(t, "911", 0)

	if err := f.d.CloseSMPPSession(context.Background(), "node-a", 1); err != nil {
		t.Fatal(err)
	}

	results, err = f.d.SweepEmergencies(context.Background(), f.now.Add(time.Second))
	if err != nil || len(results) != 1 || results[0].Reason != ReasonNoESME || results[0].MessageID != unbound {
		t.Fatalf("sweep of an unbound ESME = %+v, %v", results, err)
	}

	if r := f.record(t, unbound); r.BounceBackMessageID == 0 {
		t.Fatalf("record = %+v, want a bounce-back", r)
	}
}

func TestValidityExpiryLeavesEmergencyTextsToTheDeadline(t *testing.T) {
	f := newEmergencyFixture(t)
	f.bind(t, f.tcc, 1)
	f.service(t, f.tcc)

	id := f.text(t, "911", 0)

	if n, err := f.d.ExpireMODeliveries(context.Background(), f.now.Add(time.Hour)); err != nil || n != 0 {
		t.Fatalf("ExpireMODeliveries = %d, %v; want the emergency text left alone", n, err)
	}

	if r := f.record(t, id); r.Outcome != "" {
		t.Fatalf("record = %+v, want still open", r)
	}
}

func TestOneBounceBackPerConcatenatedText(t *testing.T) {
	f := newEmergencyFixture(t)
	f.service(t)

	parts, _, err := tpdu.EncodeText(strings.Repeat("help ", 50), 7)
	if err != nil || len(parts) < 2 {
		t.Fatalf("EncodeText = %d parts, %v", len(parts), err)
	}

	bounced := 0

	for i, p := range parts {
		id, err := f.d.CreateMessage(context.Background(), NewMessage{
			Originator:       testOriginator,
			Recipient:        Address{Digits: "911", NumberingPlan: 1},
			MSISDN:           "1911",
			Origin:           OriginMobile,
			MessageReference: uint8(i),
			TPDU:             emergencySubmit("911", p.UserDataHeader, p.DataCodingScheme, p.UserDataLength, p.UserData),
			SubmittedAt:      f.now,
			ExpiresAt:        f.now.Add(time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}

		r := f.record(t, id)
		if r.Outcome != EmergencyBounced {
			t.Fatalf("part %d record = %+v", i, r)
		}

		if r.BounceBackMessageID != 0 {
			bounced++
		}
	}

	if bounced != 1 {
		t.Fatalf("%d bounce-backs, want 1", bounced)
	}
}

func TestEmergencyWithoutBounceBackFails(t *testing.T) {
	f := newEmergencyFixture(t)

	if _, err := f.d.CreateEmergencyService(context.Background(), EmergencyService{
		Name: "emergency-sms", Numbers: []string{"999", "112"},
		CreatedAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}

	r := f.record(t, f.text(t, "112", 0))
	if r.Outcome != EmergencyFailed || r.Reason != ReasonNoESME || r.BounceBackMessageID != 0 {
		t.Fatalf("record = %+v, want failed without a bounce-back", r)
	}
}

func TestSubmissionsToEmergencyNumbersAreRefused(t *testing.T) {
	f := newEmergencyFixture(t)
	f.service(t)

	api := NewMessage{
		Originator:  Address{Digits: "Ella", TypeOfNumber: tpdu.TypeOfNumberAlphanumeric},
		Recipient:   Address{Digits: "911", NumberingPlan: 1},
		MSISDN:      "1911",
		Origin:      OriginAPI,
		TPDU:        submitTPDU("911", false),
		SubmittedAt: f.now,
		ExpiresAt:   f.now.Add(time.Hour),
	}

	if _, err := f.d.CreateMessage(context.Background(), api); !errors.Is(err, ErrEmergencyNumber) {
		t.Fatalf("API submission to 911 = %v, want %v", err, ErrEmergencyNumber)
	}

	smpp := smppMessage(f.tcc, f.user, ReceiptNone, false, f.now)
	smpp.Recipient = Address{Digits: "911", NumberingPlan: 1}

	if _, err := f.d.CreateMessage(context.Background(), smpp); !errors.Is(err, ErrEmergencyNumber) {
		t.Fatalf("SMPP submission to 911 = %v, want %v", err, ErrEmergencyNumber)
	}

	international := f.text(t, "1911", 1)

	texts, err := f.d.ListEmergencyTexts(context.Background(), EmergencyTextFilter{}, 0, 0)
	if err != nil || len(texts) != 0 {
		t.Fatalf("an international +1911 made a record: %+v, %v (message %d)", texts, err, international)
	}
}

func TestRepliesFromEmergencyESMEsHavePriority(t *testing.T) {
	f := newEmergencyFixture(t)
	f.service(t, f.tcc)

	reply := smppMessage(f.tcc, f.user, ReceiptNone, false, f.now)
	reply.SubmittedAt = f.now.Add(time.Second)

	routine := smppMessage(f.other, f.user, ReceiptNone, false, f.now)

	routineID, err := f.d.CreateMessage(context.Background(), routine)
	if err != nil {
		t.Fatal(err)
	}

	replyID, err := f.d.CreateMessage(context.Background(), reply)
	if err != nil {
		t.Fatal(err)
	}

	next, ok, err := f.d.NextDue(context.Background(), reply.MSISDN, f.now.Add(time.Minute))
	if err != nil || !ok || next.ID != replyID || !next.Priority {
		t.Fatalf("NextDue = %d (priority %t), %t, %v; want the reply %d before %d", next.ID, next.Priority, ok, err,
			replyID, routineID)
	}

	due, _, err := f.d.DueRecipients(context.Background(), f.now.Add(time.Minute), 10, nil)
	if err != nil || len(due) != 1 || due[0] != reply.MSISDN {
		t.Fatalf("DueRecipients = %v, %v", due, err)
	}
}

func TestEmergencyServicesAreChecked(t *testing.T) {
	ctx := context.Background()
	f := newEmergencyFixture(t)
	f.service(t, f.tcc)

	routed := testESME("routed", f.user)
	routed.Routes = []string{"900-919"}

	if _, err := f.d.CreateESME(ctx, routed); !errors.Is(err, ErrRouteOverlap) {
		t.Fatalf("a route over 911 = %v, want %v", err, ErrRouteOverlap)
	}

	routed.Routes = []string{"500-519"}
	routedID := createTestESME(t, f.d, routed)

	for name, s := range map[string]EmergencyService{
		"a routed number": {Name: "a", Numbers: []string{"510"}},
		"a taken number":  {Name: "b", Numbers: []string{"911"}},
		"no number":       {Name: "d"},
		"a letter":        {Name: "e", Numbers: []string{"99a"}},
		"a missing ESME":  {Name: "g", Numbers: []string{"999"}, ESMEs: []int64{999}},
		"an ESME twice":   {Name: "h", Numbers: []string{"999"}, ESMEs: []int64{routedID, routedID}},
		"the same name":   {Name: "text-to-911", Numbers: []string{"999"}},
	} {
		if _, err := f.d.CreateEmergencyService(ctx, s); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}

	if err := f.d.DeleteESME(ctx, f.tcc); !errors.Is(err, ErrInUse) {
		t.Fatalf("DeleteESME of a listed ESME = %v, want %v", err, ErrInUse)
	}

	if err := f.d.DeleteUser(ctx, f.user); !errors.Is(err, ErrInUse) {
		t.Fatalf("DeleteUser owning a listed ESME = %v, want %v", err, ErrInUse)
	}

	using, err := f.d.EmergencyServicesUsing(ctx, f.tcc)
	if err != nil || len(using) != 1 || using[0] != "text-to-911" {
		t.Fatalf("EmergencyServicesUsing = %v, %v", using, err)
	}
}

func TestEmergencyServiceLifecycle(t *testing.T) {
	ctx := context.Background()
	f := newEmergencyFixture(t)
	f.bind(t, f.tcc, 1)
	id := f.service(t, f.tcc)

	s, err := f.d.GetEmergencyService(ctx, id)
	if err != nil || s.Name != "text-to-911" || len(s.ESMEs) != 1 || s.ESMEs[0] != f.tcc || s.Suspension != nil {
		t.Fatalf("GetEmergencyService = %+v, %v", s, err)
	}

	s.Numbers, s.ESMEs = []string{"911", "9911"}, []int64{f.other, f.tcc}

	if err := f.d.UpdateEmergencyService(ctx, s); err != nil {
		t.Fatal(err)
	}

	if s, err = f.d.GetEmergencyService(ctx, id); err != nil || len(s.Numbers) != 2 || s.ESMEs[0] != f.other {
		t.Fatalf("after the update = %+v, %v", s, err)
	}

	f.text(t, "9911", 0)

	if err := f.d.DeleteEmergencyService(ctx, id); !errors.Is(err, ErrInUse) {
		t.Fatalf("DeleteEmergencyService with a text in delivery = %v, want %v", err, ErrInUse)
	}

	if _, err := f.d.SweepEmergencies(ctx, f.now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	if err := f.d.DeleteEmergencyService(ctx, id); err != nil {
		t.Fatal(err)
	}

	texts, err := f.d.ListEmergencyTexts(ctx, EmergencyTextFilter{}, 0, 0)
	if err != nil || len(texts) != 1 || texts[0].ServiceID != 0 || texts[0].ServiceName != "text-to-911" {
		t.Fatalf("records after deleting the service = %+v, %v", texts, err)
	}
}

func TestEmergencyRecordsOutliveTheirMessage(t *testing.T) {
	ctx := context.Background()
	f := newEmergencyFixture(t)
	f.service(t)

	id := f.text(t, "911", 0)

	if _, err := f.d.PurgeMessages(ctx, f.now.Add(time.Hour), 100); err != nil {
		t.Fatal(err)
	}

	if _, err := f.d.GetMessage(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetMessage after the purge = %v", err)
	}

	f.record(t, id)

	if n, err := f.d.PurgeEmergencyTexts(ctx, f.now, 100); err != nil || n != 0 {
		t.Fatalf("PurgeEmergencyTexts before the cutoff = %d, %v", n, err)
	}

	if n, err := f.d.PurgeEmergencyTexts(ctx, f.now.Add(time.Second), 100); err != nil || n != 1 {
		t.Fatalf("PurgeEmergencyTexts = %d, %v", n, err)
	}
}

func TestEmergencyRetention(t *testing.T) {
	ctx := context.Background()
	f := newEmergencyFixture(t)

	current, err := f.d.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}

	r := current.Retention
	if r.EmergencyRecords != 730*24*time.Hour {
		t.Fatalf("default emergency records retention = %s", r.EmergencyRecords)
	}

	r.EmergencyRecords = 48 * time.Hour
	if err := f.d.UpdateRetention(ctx, r); err != nil {
		t.Fatal(err)
	}

	if got, err := f.d.GetSettings(ctx); err != nil || got.Retention.EmergencyRecords != 48*time.Hour {
		t.Fatalf("emergency records retention = %s, %v", got.Retention.EmergencyRecords, err)
	}

	r.EmergencyRecords = time.Hour
	if err := f.d.UpdateRetention(ctx, r); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an hour of retention = %v, want %v", err, ErrInvalid)
	}
}

func (f emergencyFixture) amlService(t *testing.T, esmes ...int64) {
	t.Helper()

	if _, err := f.d.CreateEmergencyService(context.Background(), EmergencyService{
		Name: "aml", AML: true, Numbers: []string{"999", "112"}, ESMEs: esmes,
		CreatedAt: f.now,
	}); err != nil {
		t.Fatalf("CreateEmergencyService: %v", err)
	}
}

func (f emergencyFixture) smsService(t *testing.T, esmes ...int64) {
	t.Helper()

	if _, err := f.d.CreateEmergencyService(context.Background(), EmergencyService{
		Name: "emergency-sms", Numbers: []string{"999", "112"}, ESMEs: esmes,
		BounceBack: "Please call 999.", CreatedAt: f.now,
	}); err != nil {
		t.Fatalf("CreateEmergencyService: %v", err)
	}
}

func (f emergencyFixture) amlText(t *testing.T, to string) int64 {
	t.Helper()

	septets, ok := tpdu.GSM7Septets(`A"ML=1;lt=+54.76397;lg=-0.18305;rd=50`)
	if !ok {
		t.Fatal("not GSM 7-bit")
	}

	udl, ud := tpdu.PackSeptets(nil, septets)

	id, err := f.d.CreateMessage(context.Background(), NewMessage{
		Originator:  testOriginator,
		Recipient:   Address{Digits: to, NumberingPlan: 1},
		MSISDN:      "44" + to,
		Origin:      OriginMobile,
		TPDU:        emergencySubmit(to, false, 0x00, udl, ud),
		SubmittedAt: f.now,
		ExpiresAt:   f.now.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateMessage: %v", err)
	}

	return id
}

func TestAMLTextsGoToTheAMLService(t *testing.T) {
	f := newEmergencyFixture(t)
	f.bind(t, f.tcc, 1)
	f.smsService(t)
	f.amlService(t, f.tcc)

	aml := f.amlText(t, "999")

	due := f.claim(t, f.tcc, f.now)
	if len(due) != 1 || due[0].Message.ID != aml {
		t.Fatalf("claimed = %+v, want the AML text at the AML service's ESME", due)
	}

	if r := f.record(t, aml); r.ServiceName != "aml" || !r.AML {
		t.Fatalf("AML record = %+v", r)
	}

	if r := f.record(t, f.text(t, "999", 0)); r.ServiceName != "emergency-sms" || r.AML ||
		r.Outcome != EmergencyBounced {
		t.Fatalf("text record = %+v, want bounced by emergency-sms", r)
	}
}

func TestAMLTextsAreNeverBouncedBack(t *testing.T) {
	f := newEmergencyFixture(t)
	f.smsService(t)

	r := f.record(t, f.amlText(t, "999"))
	if r.ServiceName != "emergency-sms" || !r.AML || r.Outcome != EmergencyFailed || r.BounceBackMessageID != 0 {
		t.Fatalf("AML text without an AML service = %+v, want failed without a bounce-back", r)
	}

	f.amlService(t)

	r = f.record(t, f.amlText(t, "112"))
	if r.ServiceName != "aml" || r.Outcome != EmergencyFailed || r.Reason != ReasonNoESME || r.BounceBackMessageID != 0 {
		t.Fatalf("AML text without an ESME = %+v, want failed without a bounce-back", r)
	}
}

func TestAMLServiceAloneLeavesOtherTextsAlone(t *testing.T) {
	f := newEmergencyFixture(t)
	f.amlService(t)

	id := f.text(t, "999", 0)

	texts, err := f.d.ListEmergencyTexts(context.Background(), EmergencyTextFilter{}, 0, 0)
	if err != nil || len(texts) != 0 {
		t.Fatalf("a text to 999 with only an AML service made records %+v, %v (message %d)", texts, err, id)
	}
}

func TestAMLAndTextServicesShareNumbersOnly(t *testing.T) {
	f := newEmergencyFixture(t)
	f.smsService(t)
	f.amlService(t)

	if _, err := f.d.CreateEmergencyService(context.Background(), EmergencyService{
		Name: "second", Numbers: []string{"999"},
	}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("a second text service on 999 = %v, want %v", err, ErrAlreadyExists)
	}

	if _, err := f.d.CreateEmergencyService(context.Background(), EmergencyService{
		Name: "second-aml", AML: true, Numbers: []string{"112"},
	}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("a second AML service on 112 = %v, want %v", err, ErrAlreadyExists)
	}
}

func TestEmergencySweepReleasesTheClaimsOfALostNode(t *testing.T) {
	f := newEmergencyFixture(t)
	ctx := context.Background()

	f.bind(t, f.tcc, 1)
	f.service(t, f.tcc)

	if err := f.d.OpenSMPPSession(ctx, SMPPSession{
		NodeID: "node-b", SessionID: 2, ESMEID: f.tcc, BindType: "receiver", Remote: "192.0.2.8:1234", BoundAt: f.now,
	}, 10); err != nil {
		t.Fatal(err)
	}

	id := f.text(t, "911", 0)

	if due := f.claim(t, f.tcc, f.now); len(due) != 1 || due[0].Message.ID != id {
		t.Fatalf("claimed = %+v", due)
	}

	if results, err := f.d.SweepEmergencies(ctx, f.now.Add(time.Second)); err != nil || len(results) != 0 {
		t.Fatalf("sweep while node-a holds the claim = %+v, %v", results, err)
	}

	if due, err := f.d.ClaimNotifications(ctx, "node-b", f.tcc, f.now.Add(time.Second), time.Minute, 10); err != nil ||
		len(due) != 0 {
		t.Fatalf("node-b claimed %+v, %v while node-a holds the claim", due, err)
	}

	if err := f.d.SyncSMPPSessions(ctx, "node-a", nil); err != nil {
		t.Fatal(err)
	}

	if results, err := f.d.SweepEmergencies(ctx, f.now.Add(2*time.Second)); err != nil || len(results) != 0 {
		t.Fatalf("sweep after node-a is lost = %+v, %v", results, err)
	}

	due, err := f.d.ClaimNotifications(ctx, "node-b", f.tcc, f.now.Add(2*time.Second), time.Minute, 10)
	if err != nil || len(due) != 1 || due[0].Message.ID != id {
		t.Fatalf("node-b claimed %+v, %v, want the text", due, err)
	}
}

func TestIsEmergencyNumber(t *testing.T) {
	f := newEmergencyFixture(t)
	ctx := context.Background()

	if _, err := f.d.CreateEmergencyService(ctx, EmergencyService{
		Name: "aml", AML: true, Numbers: []string{"999"}, CreatedAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}

	f.service(t)

	for _, tc := range []struct {
		number string
		aml    bool
		want   bool
	}{
		{"911", false, true},
		{"911", true, true},
		{"999", true, true},
		{"999", false, false},
		{"112", false, false},
	} {
		if got, err := f.d.IsEmergencyNumber(ctx, tc.number, tc.aml); err != nil || got != tc.want {
			t.Errorf("IsEmergencyNumber(%q, %v) = %v, %v, want %v", tc.number, tc.aml, got, err, tc.want)
		}
	}
}

func TestBounceBackComesFromTheNumberDialled(t *testing.T) {
	f := newEmergencyFixture(t)

	if _, err := f.d.CreateEmergencyService(context.Background(), EmergencyService{
		Name: "emergency-sms", Numbers: []string{"999", "112"}, BounceBack: "Please call 999 or 112.", CreatedAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}

	for _, number := range []string{"999", "112"} {
		b := f.bounceBack(t, f.record(t, f.text(t, number, 0)))
		if b.Originator != (Address{Digits: number, TypeOfNumber: tonUnknown, NumberingPlan: tpdu.NumberingPlanISDN}) {
			t.Errorf("bounce-back of a text to %s comes from %+v", number, b.Originator)
		}
	}
}

func TestCountEmergencyTexts(t *testing.T) {
	f := newEmergencyFixture(t)
	f.bind(t, f.tcc, 1)
	service := f.service(t, f.tcc)

	f.text(t, "911", 0)

	if err := f.d.SuspendEmergencyService(context.Background(), service, "admin@example.com", "PSAP outage",
		f.now); err != nil {
		t.Fatal(err)
	}

	f.text(t, "911", 6)

	tests := map[string]struct {
		since time.Time
		want  []EmergencyCount
	}{
		"all": {time.Time{}, []EmergencyCount{
			{"text-to-911", "pending", 1}, {"text-to-911", EmergencyBounced, 1},
		}},
		"none since": {f.now.Add(time.Hour), []EmergencyCount{}},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := f.d.CountEmergencyTexts(context.Background(), tc.since)
			if err != nil {
				t.Fatalf("CountEmergencyTexts: %v", err)
			}

			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("counts = %v, want %v", got, tc.want)
			}
		})
	}
}
