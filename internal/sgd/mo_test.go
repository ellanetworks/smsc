package sgd

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/core/diameter"
	"github.com/ellanetworks/core/diameter/sgd"
	"github.com/ellanetworks/core/diameter/tgpp"
	"github.com/ellanetworks/smsc/internal/db"
	"github.com/ellanetworks/smsc/internal/numbering"
	"github.com/ellanetworks/smsc/internal/settings"
	"github.com/ellanetworks/smsc/internal/tpdu"
)

type fakeStore struct {
	stored []db.NewMessage
	err    error
}

func (s *fakeStore) CreateMessage(_ context.Context, m db.NewMessage) (int64, error) {
	if s.err != nil {
		return 0, s.err
	}

	s.stored = append(s.stored, m)

	return int64(len(s.stored)), nil
}

var testNow = time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)

const testSCTS = "62907221000000"

func newTestHandler(store *fakeStore) *Handler {
	return &Handler{
		Identity: func() diameter.Identity {
			return diameter.Identity{OriginHost: "smsc.example.org", OriginRealm: "example.org"}
		},
		Settings: func() settings.Settings {
			return settings.Settings{
				Operator: settings.Operator{
					ServiceCentreAddress: "15550000000",
					Numbering:            numbering.Plan{CountryCode: "1", NationalPrefix: "0", InternationalPrefix: "011"},
				},
				Delivery: settings.Delivery{DefaultValidity: 7 * 24 * time.Hour},
			}
		},
		Store:  store,
		Now:    func() time.Time { return testNow },
		Logger: slog.New(slog.DiscardHandler),
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()

	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

const validSubmit = "15" + "07" + "0b91" + "5155210300f2" + "00" + "00" + "aa" + "05" + "e8329bfd06"

func baseAVPs() []diameter.AVP {
	return []diameter.AVP{
		diameter.UTF8String(diameter.AVPSessionID, diameter.AVPFlagMandatory, 0, "mme.example.org;1"),
		diameter.Unsigned32(diameter.AVPAuthSessionState, diameter.AVPFlagMandatory, 0, diameter.AuthSessionStateNoStateMaintained),
		diameter.UTF8String(diameter.AVPOriginHost, diameter.AVPFlagMandatory, 0, "mme.example.org"),
		diameter.UTF8String(diameter.AVPOriginRealm, diameter.AVPFlagMandatory, 0, "example.org"),
		diameter.UTF8String(diameter.AVPDestinationRealm, diameter.AVPFlagMandatory, 0, "example.org"),
	}
}

func ofr(avps ...diameter.AVP) *diameter.Message {
	return &diameter.Message{
		Flags:         diameter.FlagRequest | diameter.FlagProxiable,
		CommandCode:   sgd.CommandMOForwardShortMessage,
		ApplicationID: sgd.ApplicationID,
		HopByHopID:    1,
		EndToEndID:    2,
		AVPs:          append(baseAVPs(), avps...),
	}
}

func scAddress(t *testing.T, hexDigits string) diameter.AVP {
	return diameter.OctetString(tgpp.AVPSCAddress, diameter.AVPFlagMandatory, tgpp.VendorID, mustHex(t, hexDigits))
}

func userIdentifier(avps ...diameter.AVP) diameter.AVP {
	return diameter.Grouped(tgpp.AVPUserIdentifier, diameter.AVPFlagMandatory, tgpp.VendorID, avps...)
}

func msisdn(t *testing.T) diameter.AVP {
	return diameter.OctetString(tgpp.AVPMSISDN, diameter.AVPFlagMandatory, tgpp.VendorID, mustHex(t, "5155210300f1"))
}

func smRPUI(t *testing.T, hexTPDU string) diameter.AVP {
	return diameter.OctetString(sgd.AVPSMRPUI, diameter.AVPFlagMandatory, tgpp.VendorID, mustHex(t, hexTPDU))
}

func ofrWithSubmit(t *testing.T, hexTPDU string) *diameter.Message {
	return ofr(
		scAddress(t, "5155000000f0"),
		userIdentifier(diameter.UTF8String(1, diameter.AVPFlagMandatory, 0, "001010000000001"), msisdn(t)),
		smRPUI(t, hexTPDU),
	)
}

func resultCode(t *testing.T, ans *diameter.Message) uint32 {
	t.Helper()

	a, ok := ans.Find(diameter.AVPResultCode, 0)
	if !ok {
		t.Fatal("Result-Code missing")
	}

	v, _ := a.Unsigned32()

	return v
}

func experimentalCode(t *testing.T, ans *diameter.Message) uint32 {
	t.Helper()

	if _, ok := ans.Find(diameter.AVPResultCode, 0); ok {
		t.Fatal("unexpected Result-Code alongside Experimental-Result")
	}

	er, ok := ans.Find(diameter.AVPExperimentalResult, 0)
	if !ok {
		t.Fatal("Experimental-Result missing")
	}

	inner, err := er.Grouped()
	if err != nil {
		t.Fatal(err)
	}

	code, _ := diameter.Find(inner, diameter.AVPExperimentalResultCode, 0)
	v, _ := code.Unsigned32()

	return v
}

func deliveryFailure(t *testing.T, ans *diameter.Message) (sgd.DeliveryFailureCause, []byte) {
	t.Helper()

	if code := experimentalCode(t, ans); code != tgpp.ResultErrorSMDeliveryFailure {
		t.Fatalf("Experimental-Result-Code = %d, want %d", code, tgpp.ResultErrorSMDeliveryFailure)
	}

	cause, ok := ans.Find(sgd.AVPSMDeliveryFailureCause, tgpp.VendorID)
	if !ok {
		t.Fatal("SM-Delivery-Failure-Cause missing")
	}

	inner, err := cause.Grouped()
	if err != nil {
		t.Fatal(err)
	}

	enum, _ := diameter.Find(inner, sgd.AVPSMEnumeratedDeliveryFailureCause, tgpp.VendorID)
	c, _ := enum.Unsigned32()

	var diagnostic []byte
	if d, ok := diameter.Find(inner, sgd.AVPSMDiagnosticInfo, tgpp.VendorID); ok {
		diagnostic = d.Data
	}

	return sgd.DeliveryFailureCause(c), diagnostic
}

func submitReport(t *testing.T, failureCause byte) []byte {
	t.Helper()

	return mustHex(t, "01"+hex.EncodeToString([]byte{failureCause})+"00"+testSCTS)
}

func failedAVP(t *testing.T, ans *diameter.Message) diameter.AVP {
	t.Helper()

	failed, ok := ans.Find(diameter.AVPFailedAVP, 0)
	if !ok {
		t.Fatal("Failed-AVP missing")
	}

	inner, err := failed.Grouped()
	if err != nil || len(inner) != 1 {
		t.Fatalf("Failed-AVP contents = %+v, %v", inner, err)
	}

	return inner[0]
}

func assertCommon(t *testing.T, ans *diameter.Message) {
	t.Helper()

	if ans.IsRequest() || ans.HopByHopID != 1 || ans.EndToEndID != 2 || ans.CommandCode != sgd.CommandMOForwardShortMessage {
		t.Fatalf("header = %+v", ans)
	}

	if ans.AVPs[0].Code != diameter.AVPSessionID {
		t.Fatalf("first AVP = %d, want Session-Id", ans.AVPs[0].Code)
	}

	state, ok := ans.Find(diameter.AVPAuthSessionState, 0)
	if !ok {
		t.Fatal("Auth-Session-State missing")
	}

	if v, _ := state.Unsigned32(); v != diameter.AuthSessionStateNoStateMaintained {
		t.Fatalf("Auth-Session-State = %d", v)
	}
}

func TestMOForwardStoresMessage(t *testing.T) {
	store := &fakeStore{}

	ans := newTestHandler(store).ServeDiameter(context.Background(), nil, ofrWithSubmit(t, validSubmit))
	assertCommon(t, ans)

	if code := resultCode(t, ans); code != diameter.ResultSuccess {
		t.Fatalf("Result-Code = %d", code)
	}

	if len(store.stored) != 1 {
		t.Fatalf("stored %d messages", len(store.stored))
	}

	got := store.stored[0]
	wantOriginator := db.Address{Digits: "15551230001", TypeOfNumber: 1, NumberingPlan: 1}
	wantRecipient := db.Address{Digits: "15551230002", TypeOfNumber: 1, NumberingPlan: 1}

	if got.Originator != wantOriginator || got.Recipient != wantRecipient || got.MSISDN != "15551230002" || got.MessageReference != 7 ||
		!got.RejectDuplicates || got.Replace || got.SingleShot || !got.SubmittedAt.Equal(testNow) ||
		!got.ExpiresAt.Equal(testNow.Add(4*24*time.Hour)) || !bytes.Equal(got.TPDU, mustHex(t, validSubmit)) {
		t.Fatalf("stored = %+v", got)
	}
}

func TestMOForwardKeepsNationalNumberType(t *testing.T) {
	store := &fakeStore{}

	newTestHandler(store).ServeDiameter(context.Background(), nil,
		ofrWithSubmit(t, "01"+"00"+"04a1"+"2143"+"00"+"00"+"00"))

	if len(store.stored) != 1 || store.stored[0].Recipient != (db.Address{Digits: "1234", TypeOfNumber: 2, NumberingPlan: 1}) ||
		store.stored[0].MSISDN != "11234" ||
		!store.stored[0].ExpiresAt.Equal(testNow.Add(7*24*time.Hour)) {
		t.Fatalf("stored = %+v", store.stored)
	}
}

func TestMOForwardUnknownServiceCentre(t *testing.T) {
	req := ofr(scAddress(t, "5155000000f9"), userIdentifier(msisdn(t)), smRPUI(t, validSubmit))

	ans := newTestHandler(&fakeStore{}).ServeDiameter(context.Background(), nil, req)
	assertCommon(t, ans)

	if cause, diag := deliveryFailure(t, ans); cause != sgd.CauseUnknownServiceCentre || diag != nil {
		t.Fatalf("cause = %d, diagnostic = %x", cause, diag)
	}
}

func TestMOForwardNoMSISDN(t *testing.T) {
	req := ofr(scAddress(t, "5155000000f0"),
		userIdentifier(diameter.UTF8String(1, diameter.AVPFlagMandatory, 0, "001010000000001")),
		smRPUI(t, validSubmit))

	ans := newTestHandler(&fakeStore{}).ServeDiameter(context.Background(), nil, req)
	assertCommon(t, ans)

	if cause, _ := deliveryFailure(t, ans); cause != sgd.CauseUserNotSCUser {
		t.Fatalf("cause = %d", cause)
	}
}

func TestMOForwardSubmitRejections(t *testing.T) {
	tests := map[string]struct {
		tpdu string
		fcs  byte
	}{
		"alphanumeric destination":  {"01" + "00" + "04d0" + "c1e1" + "00" + "00" + "00", tpdu.FailureInvalidSMEAddress},
		"named destination":         {"01" + "00" + "07d0" + "45363b0c" + "00" + "00" + "00", tpdu.FailureInvalidSMEAddress},
		"empty destination":         {"01" + "00" + "0091" + "00" + "00" + "00", tpdu.FailureInvalidSMEAddress},
		"21-digit destination":      {"01" + "00" + "1591" + "21436587092143658709f1" + "00" + "00" + "00", tpdu.FailureInvalidSMEAddress},
		"16-digit destination":      {"01" + "00" + "1091" + "2143658709214365" + "00" + "00" + "00", tpdu.FailureInvalidSMEAddress},
		"destination with *":        {"01" + "00" + "0391" + "a1f2" + "00" + "00" + "00", tpdu.FailureInvalidSMEAddress},
		"only the prefix":           {"01" + "00" + "0381" + "10f1" + "00" + "00" + "00", tpdu.FailureInvalidSMEAddress},
		"sms-command":               {"02" + "00" + "00" + "00" + "00" + "0281" + "21" + "00", tpdu.FailureCommandUnsupported},
		"reserved message type":     {"03" + "00", tpdu.FailureTPDUNotSupported},
		"reserved validity format":  {"09" + "00" + "0281" + "21" + "00" + "00" + "04000000000000" + "00", tpdu.FailureValidityPeriodNotSupported},
		"truncated":                 {"01" + "00" + "0b91" + "5155", tpdu.FailureUnspecified},
		"user data too long":        {"01" + "00" + "0281" + "21" + "00" + "04" + "8d" + strings.Repeat("00", 141), tpdu.FailureUnspecified},
		"telematic interworking":    {"01" + "00" + "0281" + "21" + "22" + "00" + "00", tpdu.FailureTelematicInterworkingNotSupported},
		"device trigger":            {"01" + "00" + "0281" + "21" + "48" + "00" + "00", tpdu.FailureUnspecifiedTPPID},
		"invalid absolute validity": {"19" + "00" + "0281" + "21" + "00" + "00" + "62313150403000" + "00", tpdu.FailureValidityPeriodNotSupported},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			store := &fakeStore{}

			ans := newTestHandler(store).ServeDiameter(context.Background(), nil, ofrWithSubmit(t, tt.tpdu))
			assertCommon(t, ans)

			cause, diag := deliveryFailure(t, ans)
			if cause != sgd.CauseInvalidSMEAddress || !bytes.Equal(diag, submitReport(t, tt.fcs)) {
				t.Fatalf("cause = %d, diagnostic = %x", cause, diag)
			}

			if len(store.stored) != 0 {
				t.Fatal("rejected message was stored")
			}
		})
	}
}

func TestMOForwardDuplicate(t *testing.T) {
	ans := newTestHandler(&fakeStore{err: db.ErrDuplicate}).ServeDiameter(context.Background(), nil, ofrWithSubmit(t, validSubmit))
	assertCommon(t, ans)

	cause, diag := deliveryFailure(t, ans)
	if cause != sgd.CauseInvalidSMEAddress || !bytes.Equal(diag, submitReport(t, tpdu.FailureRejectedDuplicate)) {
		t.Fatalf("cause = %d, diagnostic = %x", cause, diag)
	}
}

func TestMOForwardToAServiceNumber(t *testing.T) {
	store := &fakeStore{}

	ans := newTestHandler(store).ServeDiameter(context.Background(), nil,
		ofrWithSubmit(t, "01"+"00"+"04b1"+"2143"+"00"+"00"+"00"))
	assertCommon(t, ans)

	if len(store.stored) != 1 {
		t.Fatalf("stored = %d messages; a network-specific number is for the routes to resolve", len(store.stored))
	}

	if m := store.stored[0]; m.MSISDN != "1234" || m.Recipient != (db.Address{Digits: "1234", TypeOfNumber: 3, NumberingPlan: 1}) {
		t.Fatalf("stored recipient %+v, msisdn %q", m.Recipient, m.MSISDN)
	}
}

func TestMOForwardWithoutARoute(t *testing.T) {
	ans := newTestHandler(&fakeStore{err: db.ErrNoRoute}).ServeDiameter(context.Background(), nil,
		ofrWithSubmit(t, "01"+"00"+"04b1"+"2143"+"00"+"00"+"00"))
	assertCommon(t, ans)

	cause, diag := deliveryFailure(t, ans)
	if cause != sgd.CauseInvalidSMEAddress || !bytes.Equal(diag, submitReport(t, tpdu.FailureInvalidSMEAddress)) {
		t.Fatalf("cause = %d, diagnostic = %x", cause, diag)
	}
}

func TestMOForwardOTAToASubscriber(t *testing.T) {
	ans := newTestHandler(&fakeStore{err: db.ErrMobileOTA}).ServeDiameter(context.Background(), nil,
		ofrWithSubmit(t, validSubmit))
	assertCommon(t, ans)

	cause, diag := deliveryFailure(t, ans)
	if cause != sgd.CauseInvalidSMEAddress || !bytes.Equal(diag, submitReport(t, tpdu.FailureUnspecifiedTPPID)) {
		t.Fatalf("cause = %d, diagnostic = %x", cause, diag)
	}
}

func TestMOForwardStoreFailure(t *testing.T) {
	ans := newTestHandler(&fakeStore{err: errors.New("disk full")}).ServeDiameter(context.Background(), nil, ofrWithSubmit(t, validSubmit))
	assertCommon(t, ans)

	cause, diag := deliveryFailure(t, ans)
	if cause != sgd.CauseSCCongestion || !bytes.Equal(diag, submitReport(t, tpdu.FailureSCSystemFailure)) {
		t.Fatalf("cause = %d, diagnostic = %x", cause, diag)
	}
}

func TestMOForwardOversizedSMRPUI(t *testing.T) {
	big := diameter.OctetString(sgd.AVPSMRPUI, diameter.AVPFlagMandatory, tgpp.VendorID, make([]byte, sgd.MaxSMRPUILength+1))
	req := ofr(scAddress(t, "5155000000f0"), userIdentifier(msisdn(t)), big)

	ans := newTestHandler(&fakeStore{}).ServeDiameter(context.Background(), nil, req)

	if code := resultCode(t, ans); code != diameter.ResultInvalidAVPValue {
		t.Fatalf("Result-Code = %d", code)
	}

	if failed := failedAVP(t, ans); failed.Code != sgd.AVPSMRPUI {
		t.Fatalf("Failed-AVP holds %d", failed.Code)
	}
}

func TestMOForwardMSISDNLessDeliveryNotSupported(t *testing.T) {
	req := ofrWithSubmit(t, validSubmit)
	req.AVPs = append(req.AVPs, diameter.Grouped(tgpp.AVPSMSMICorrelationID, 0, tgpp.VendorID))

	ans := newTestHandler(&fakeStore{}).ServeDiameter(context.Background(), nil, req)
	assertCommon(t, ans)

	if code := experimentalCode(t, ans); code != tgpp.ResultErrorFacilityNotSupported {
		t.Fatalf("Experimental-Result-Code = %d", code)
	}
}

func TestMOForwardUnknownMandatoryAVP(t *testing.T) {
	unknown := diameter.Unsigned32(9999, diameter.AVPFlagMandatory, tgpp.VendorID, 1)
	req := ofrWithSubmit(t, validSubmit)
	req.AVPs = append(req.AVPs, unknown)

	ans := newTestHandler(&fakeStore{}).ServeDiameter(context.Background(), nil, req)
	assertCommon(t, ans)

	if code := resultCode(t, ans); code != diameter.ResultAVPUnsupported {
		t.Fatalf("Result-Code = %d", code)
	}

	if failed := failedAVP(t, ans); failed.Code != 9999 || failed.VendorID != tgpp.VendorID {
		t.Fatalf("Failed-AVP = %+v", failed)
	}
}

func TestMOForwardUnknownOptionalAVPIgnored(t *testing.T) {
	req := ofrWithSubmit(t, validSubmit)
	req.AVPs = append(req.AVPs, diameter.Unsigned32(9999, 0, tgpp.VendorID, 1))

	ans := newTestHandler(&fakeStore{}).ServeDiameter(context.Background(), nil, req)

	if code := resultCode(t, ans); code != diameter.ResultSuccess {
		t.Fatalf("Result-Code = %d", code)
	}
}

func TestMOForwardMissingAVPs(t *testing.T) {
	tests := map[string]struct {
		code, vendorID uint32
		minimum        int
	}{
		"Session-Id":         {diameter.AVPSessionID, 0, 1},
		"Auth-Session-State": {diameter.AVPAuthSessionState, 0, 4},
		"Origin-Host":        {diameter.AVPOriginHost, 0, 1},
		"Origin-Realm":       {diameter.AVPOriginRealm, 0, 1},
		"Destination-Realm":  {diameter.AVPDestinationRealm, 0, 1},
		"SC-Address":         {tgpp.AVPSCAddress, tgpp.VendorID, 1},
		"User-Identifier":    {tgpp.AVPUserIdentifier, tgpp.VendorID, 1},
		"SM-RP-UI":           {sgd.AVPSMRPUI, tgpp.VendorID, 1},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			req := ofrWithSubmit(t, validSubmit)

			var kept []diameter.AVP

			for _, a := range req.AVPs {
				if a.Code != tt.code || a.VendorID != tt.vendorID {
					kept = append(kept, a)
				}
			}

			req.AVPs = kept

			ans := newTestHandler(&fakeStore{}).ServeDiameter(context.Background(), nil, req)

			if code := resultCode(t, ans); code != diameter.ResultMissingAVP {
				t.Fatalf("Result-Code = %d", code)
			}

			failed := failedAVP(t, ans)
			if failed.Code != tt.code || failed.VendorID != tt.vendorID || len(failed.Data) != tt.minimum {
				t.Fatalf("Failed-AVP = %+v", failed)
			}
		})
	}
}

func TestMOForwardInvalidSCAddress(t *testing.T) {
	req := ofr(scAddress(t, "5a"), userIdentifier(msisdn(t)), smRPUI(t, validSubmit))

	ans := newTestHandler(&fakeStore{}).ServeDiameter(context.Background(), nil, req)

	if code := resultCode(t, ans); code != diameter.ResultInvalidAVPValue {
		t.Fatalf("Result-Code = %d", code)
	}

	if failed := failedAVP(t, ans); failed.Code != tgpp.AVPSCAddress {
		t.Fatalf("Failed-AVP holds %d", failed.Code)
	}
}

func TestUnsupportedCommand(t *testing.T) {
	req := ofrWithSubmit(t, validSubmit)
	req.CommandCode = 8388646

	ans := newTestHandler(&fakeStore{}).ServeDiameter(context.Background(), nil, req)

	if ans.Flags&diameter.FlagError == 0 || resultCode(t, ans) != diameter.ResultCommandUnsupported {
		t.Fatalf("answer = %+v", ans)
	}
}

func TestMOForwardNotifiesWhenStored(t *testing.T) {
	var notified int

	h := newTestHandler(&fakeStore{})
	h.Stored = func() { notified++ }

	h.ServeDiameter(context.Background(), nil, ofrWithSubmit(t, validSubmit))
	h.ServeDiameter(context.Background(), nil, ofrWithSubmit(t, "03"+"00"))

	if notified != 1 {
		t.Fatalf("notified %d times, want once for the stored message only", notified)
	}
}

func TestMOForwardReportsTheMessageItReplaces(t *testing.T) {
	store := &fakeStore{}

	newTestHandler(store).ServeDiameter(context.Background(), nil,
		ofrWithSubmit(t, "01"+"08"+"0b91"+"5155210300f2"+"41"+"00"+"00"))

	if len(store.stored) != 1 || !store.stored[0].Replace || !store.stored[0].ReportReplaced {
		t.Fatalf("stored = %+v", store.stored)
	}
}

type emergencyStore struct {
	fakeStore
	numbers []string
	aml     []bool
}

func (s *emergencyStore) IsEmergencyNumber(_ context.Context, number string, aml bool) (bool, error) {
	s.numbers = append(s.numbers, number)
	s.aml = append(s.aml, aml)

	return number == "911", nil
}

func TestMOForwardToAnEmergencyNumberWithAHash(t *testing.T) {
	store := &emergencyStore{}
	h := newTestHandler(&store.fakeStore)
	h.Store = store

	ans := h.ServeDiameter(context.Background(), nil, ofrWithSubmit(t, "01"+"00"+"0681"+"19b122"+"00"+"00"+"04e8329b0e"))
	assertCommon(t, ans)

	if len(store.numbers) != 1 || store.numbers[0] != "911" || store.aml[0] {
		t.Fatalf("emergency number checks = %q, AML %v; want 911, not AML", store.numbers, store.aml)
	}

	if len(store.stored) != 1 || store.stored[0].MSISDN != "911" ||
		store.stored[0].Recipient != (db.Address{Digits: "911#22", NumberingPlan: 1}) {
		t.Fatalf("stored = %+v", store.stored)
	}
}
