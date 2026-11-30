package esme

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/ellanetworks/smsc/internal/api"
	"github.com/ellanetworks/smsc/internal/db"
	"github.com/ellanetworks/smsc/internal/intake"
	"github.com/ellanetworks/smsc/internal/ratelimit"
	"github.com/ellanetworks/smsc/smpp"
)

func bindRequest(id smpp.CommandID, systemID, password string, remote string) smpp.BindRequest {
	ap := netip.MustParseAddrPort(remote)

	return smpp.BindRequest{
		Bind:       &smpp.Bind{ID: id, SystemID: systemID, Password: password, InterfaceVersion: 0x34},
		RemoteAddr: &net.TCPAddr{IP: ap.Addr().AsSlice(), Port: int(ap.Port())},
	}
}

// SMPP 3.4 section 4.1
func TestBindChecks(t *testing.T) {
	tests := []struct {
		name string
		role db.Role
		esme func(*db.ESME)
		req  smpp.BindRequest
		ok   bool
	}{
		{name: "transceiver", role: db.RoleSubmitter, req: bindRequest(smpp.CmdBindTransceiver, "ota", "secret", "127.0.0.1:4000"), ok: true},
		{name: "IPv4-mapped IPv6 address", role: db.RoleSubmitter, req: bindRequest(smpp.CmdBindReceiver, "ota", "secret", "[::ffff:127.0.0.1]:4000"), ok: true},
		{name: "unknown system_id", role: db.RoleSubmitter, req: bindRequest(smpp.CmdBindTransceiver, "nobody", "secret", "127.0.0.1:4000")},
		{name: "system_id in another case", role: db.RoleSubmitter, req: bindRequest(smpp.CmdBindTransceiver, "OTA", "secret", "127.0.0.1:4000")},
		{name: "wrong password", role: db.RoleSubmitter, req: bindRequest(smpp.CmdBindTransceiver, "ota", "wrong", "127.0.0.1:4000")},
		{
			name: "interface_version 3.3", role: db.RoleSubmitter,
			req: func() smpp.BindRequest {
				r := bindRequest(smpp.CmdBindTransceiver, "ota", "secret", "127.0.0.1:4000")
				r.Bind.InterfaceVersion = 0x33

				return r
			}(),
		},
		{name: "address outside the networks", role: db.RoleSubmitter, req: bindRequest(smpp.CmdBindTransceiver, "ota", "secret", "10.0.0.1:4000")},
		{
			name: "no networks", role: db.RoleSubmitter, esme: func(e *db.ESME) { e.AllowedNetworks = nil },
			req: bindRequest(smpp.CmdBindTransceiver, "ota", "secret", "127.0.0.1:4000"),
		},
		{name: "Read Only binds a receiver", role: db.RoleReadOnly, req: bindRequest(smpp.CmdBindReceiver, "ota", "secret", "127.0.0.1:4000")},
		{name: "Read Only binds a transmitter", role: db.RoleReadOnly, req: bindRequest(smpp.CmdBindTransmitter, "ota", "secret", "127.0.0.1:4000")},
		{name: "Network Manager binds a transceiver", role: db.RoleNetworkManager, req: bindRequest(smpp.CmdBindTransceiver, "ota", "secret", "127.0.0.1:4000"), ok: true},
		{name: "Admin binds a receiver", role: db.RoleAdmin, req: bindRequest(smpp.CmdBindReceiver, "ota", "secret", "127.0.0.1:4000"), ok: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t, tc.esme)

			if err := env.store.UpdateUserRole(context.Background(), env.user.ID, tc.role); err != nil {
				t.Fatal(err)
			}

			out := env.service.Authenticate(context.Background(), tc.req)

			if !tc.ok {
				if out.Status != smpp.StatusBindFail || out.Data != nil {
					t.Fatalf("Authenticate = %+v, want ESME_RBINDFAIL", out)
				}

				return
			}

			sess, _ := out.Data.(*Session)
			if out.Status != smpp.StatusOK || out.Account != strconv.FormatInt(env.esme.ID, 10) || out.MaxSessions != 4 ||
				sess == nil || sess.UserID != env.user.ID {
				t.Fatalf("Authenticate = %+v", out)
			}
		})
	}
}

func TestBindRateLimit(t *testing.T) {
	env := newTestEnv(t, nil)

	for i := range api.LoginRateLimit {
		if out := env.service.Authenticate(context.Background(), bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
			"127.0.0.1:4000")); out.Status != smpp.StatusOK {
			t.Fatalf("bind %d = %s", i+1, out.Status)
		}

		env.endSessions(t)
	}

	if out := env.service.Authenticate(context.Background(), bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
		"127.0.0.1:4001")); out.Status != smpp.StatusBindFail {
		t.Fatalf("bind %d from one address = %s, want ESME_RBINDFAIL", api.LoginRateLimit+1, out.Status)
	}

	if out := env.service.Authenticate(context.Background(), bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
		"127.0.0.2:4000")); out.Status != smpp.StatusOK {
		t.Fatalf("bind from another address = %s", out.Status)
	}
}

func TestBindAccountFailures(t *testing.T) {
	env := newTestEnv(t, nil)

	for i := range api.AccountFailureLimit {
		remote := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 1, byte(i / 256), byte(i % 256)}), 4000).String()
		env.service.Authenticate(context.Background(), bindRequest(smpp.CmdBindTransceiver, "ota", "wrong", remote))
	}

	if out := env.service.Authenticate(context.Background(), bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
		"127.0.0.1:4000")); out.Status != smpp.StatusBindFail {
		t.Fatalf("bind after %d wrong passwords = %s, want ESME_RBINDFAIL", api.AccountFailureLimit, out.Status)
	}
}

func TestBindFailuresOutsideTheNetworks(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := context.Background()

	outside := func(i int) string {
		return netip.AddrPortFrom(netip.AddrFrom4([4]byte{10, 1, byte(i / 256), byte(i % 256)}), 4000).String()
	}

	for i := range api.AccountFailureLimit {
		env.service.Authenticate(ctx, bindRequest(smpp.CmdBindTransceiver, "ota", "wrong", outside(i)))
	}

	if out := env.service.Authenticate(ctx, bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
		"127.0.0.1:4000")); out.Status != smpp.StatusOK {
		t.Fatalf("bind after %d wrong passwords from outside = %s, want ESME_ROK", api.AccountFailureLimit, out.Status)
	}

	if out := env.service.Authenticate(ctx, bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
		outside(1000))); out.Status != smpp.StatusBindFail {
		t.Fatalf("bind from outside = %s, want ESME_RBINDFAIL", out.Status)
	}

	for i := range ratelimit.MaxKeys {
		env.service.outsiders.Allow("unknown" + strconv.Itoa(i))
	}

	if out := env.service.Authenticate(ctx, bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
		"127.0.0.2:4000")); out.Status != smpp.StatusOK {
		t.Fatalf("bind with a full limiter of unknown system_ids = %s, want ESME_ROK", out.Status)
	}
}

type fakeAccounts struct{ closed []string }

func (f *fakeAccounts) CloseAccount(account string) int {
	f.closed = append(f.closed, account)
	return 0
}

func TestRevocation(t *testing.T) {
	env := newTestEnv(t, nil)
	accounts := &fakeAccounts{}
	env.service.Accounts = accounts

	if out := env.service.Authenticate(context.Background(), bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
		"127.0.0.1:4000")); out.Status != smpp.StatusOK {
		t.Fatal(out.Status)
	}

	conn := env.bind(1, Transceiver, env.esme)

	if got := env.service.Sessions(env.esme.ID); len(got) != 1 || got[0].BindType != Transceiver {
		t.Fatalf("Sessions = %+v", got)
	}

	env.service.CloseESME(env.esme.ID + 1)

	if conn.closed.Load() {
		t.Fatal("closing another ESME closed the session")
	}

	env.service.CloseESME(env.esme.ID)

	if !conn.closed.Load() || len(accounts.closed) != 2 || accounts.closed[1] != strconv.FormatInt(env.esme.ID, 10) {
		t.Fatalf("CloseESME: session closed %t, accounts closed %v", conn.closed.Load(), accounts.closed)
	}

	conn2 := env.bind(2, Receiver, env.esme)
	env.service.CloseESME(env.esme.ID)

	if !conn2.closed.Load() {
		t.Fatal("CloseESME did not close the session")
	}
}

func TestSubmitOnReceiver(t *testing.T) {
	env := newTestEnv(t, nil)

	if _, status := env.service.SubmitSM(context.Background(), env.session(Receiver),
		&smpp.SubmitSM{Message: baseSubmit(0x04, "aa")}); status != smpp.StatusInvBndSts {
		t.Fatalf("submit_sm on a receiver = %s", status)
	}

	if got := receivedCount(t, env.received, intake.Rejected); got != 1 {
		t.Fatalf("rejected = %v, want 1", got)
	}
}

func TestRefusedSubmitCounted(t *testing.T) {
	env := newTestEnv(t, nil)

	env.service.OnRefused(nil, smpp.Header{ID: smpp.CmdSubmitSM}, smpp.StatusThrottled)
	env.service.OnRefused(nil, smpp.Header{ID: smpp.CmdSubmitSM}, smpp.StatusInvBndSts)
	env.service.OnRefused(nil, smpp.Header{ID: smpp.CmdQuerySM}, smpp.StatusThrottled)

	if got := receivedCount(t, env.received, intake.Throttled); got != 1 {
		t.Fatalf("throttled = %v, want 1", got)
	}

	if got := receivedCount(t, env.received, intake.Rejected); got != 1 {
		t.Fatalf("rejected = %v, want 1", got)
	}
}

func TestSubmitStoresSMPP(t *testing.T) {
	tests := []struct {
		name      string
		esme      func(*db.ESME)
		sm        smpp.Message
		receipt   uint8
		simAnswer bool
		expires   time.Time
	}{
		{name: "none", sm: baseSubmit(0x04, "aa")},
		{name: "final receipt", sm: with(baseSubmit(0x04, "aa"), func(m *smpp.Message) { m.RegisteredDelivery = 0x01 }), receipt: 1},
		{name: "failure receipt", sm: with(baseSubmit(0x04, "aa"), func(m *smpp.Message) { m.RegisteredDelivery = 0x02 }), receipt: 2},
		{name: "reserved receipt", sm: with(baseSubmit(0x04, "aa"), func(m *smpp.Message) { m.RegisteredDelivery = 0x03 })},
		{name: "SME delivery acknowledgement", sm: with(baseSubmit(0x04, "aa"), func(m *smpp.Message) { m.RegisteredDelivery = 0x04 })},
		{name: "user acknowledgement", sm: with(baseSubmit(0x04, "aa"), func(m *smpp.Message) { m.RegisteredDelivery = 0x08 }), simAnswer: true},
		{name: "both acknowledgements and intermediate", sm: with(baseSubmit(0x04, "aa"), func(m *smpp.Message) { m.RegisteredDelivery = 0x1d }), receipt: 1, simAnswer: true},
		{
			name: "PID 0x7F without a user acknowledgement",
			sm:   with(baseSubmit(0x04, "aa"), func(m *smpp.Message) { m.ProtocolID = 0x7f }),
		},
		{
			name: "relative validity", sm: with(baseSubmit(0x04, "aa"), func(m *smpp.Message) { m.ValidityPeriod = "000001020000000R" }),
			expires: testNow.Add(26 * time.Hour),
		},
		{
			name: "absolute validity", sm: with(baseSubmit(0x04, "aa"), func(m *smpp.Message) { m.ValidityPeriod = "261029120000004+" }),
			expires: time.Date(2026, 10, 29, 11, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t, tc.esme)

			m := mapping{esme: env.esme, userID: env.user.ID, plan: env.settings.Operator.Numbering, now: testNow}

			r, rej := m.request(&tc.sm)
			if rej != nil {
				t.Fatal(rej)
			}

			if r.SMPP.Receipt != tc.receipt || r.SMPP.SIMAnswer != tc.simAnswer || !r.ExpiresAt.Equal(tc.expires) ||
				r.SMPP.ESMEID != env.esme.ID || r.Origin != db.OriginSMPP || r.SubmittedBy != env.user.ID {
				t.Fatalf("request %+v, smpp %+v", r, *r.SMPP)
			}
		})
	}
}

type revokingStore struct {
	Store
	revoke func()
}

func (s revokingStore) OpenSMPPSession(ctx context.Context, sess db.SMPPSession, limit int) error {
	s.revoke()
	return s.Store.OpenSMPPSession(ctx, sess, limit)
}

func TestRevocationDuringABind(t *testing.T) {
	tests := []struct {
		name   string
		revoke func(*Service, int64)
		closed bool
	}{
		{name: "the ESME", revoke: func(s *Service, id int64) { s.CloseESME(id) }, closed: true},
		{name: "all ESMEs", revoke: func(s *Service, _ int64) { s.CloseAll() }, closed: true},
		{name: "another ESME", revoke: func(s *Service, id int64) { s.CloseESME(id + 1) }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t, nil)
			env.service.Accounts = &fakeAccounts{}
			env.service.Store = revokingStore{Store: env.store, revoke: func() { tc.revoke(env.service, env.esme.ID) }}

			out := env.service.Authenticate(context.Background(), bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
				"127.0.0.1:4000"))

			sess, ok := out.Data.(*Session)
			if out.Status != smpp.StatusOK || !ok {
				t.Fatalf("Authenticate = %+v", out)
			}

			conn := newFakeConn()
			env.service.attach(sess, conn)

			if conn.closed.Load() != tc.closed {
				t.Fatalf("session closed = %t, want %t", conn.closed.Load(), tc.closed)
			}

			if bound := len(env.service.Sessions(env.esme.ID)) == 1; bound == tc.closed {
				t.Fatalf("session listed = %t, want %t", bound, !tc.closed)
			}
		})
	}
}

func TestCloseESMEWithoutABind(t *testing.T) {
	env := newTestEnv(t, nil)
	accounts := &fakeAccounts{}
	env.service.Accounts = accounts

	env.service.CloseESME(env.esme.ID)

	if want := strconv.FormatInt(env.esme.ID, 10); len(accounts.closed) != 1 || accounts.closed[0] != want {
		t.Fatalf("accounts closed = %v, want [%s]", accounts.closed, want)
	}
}

func (e *testEnv) endSessions(t *testing.T) {
	t.Helper()

	e.service.mu.Lock()
	clear(e.service.opened)
	e.service.mu.Unlock()

	if err := e.store.SyncSMPPSessions(context.Background(), e.service.Node, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSessionLimitAcrossTheCluster(t *testing.T) {
	env := newTestEnv(t, nil)

	for i := range MaxSessions {
		if err := env.store.OpenSMPPSession(context.Background(), db.SMPPSession{
			NodeID: "other", SessionID: uint64(i + 1), ESMEID: env.esme.ID, BindType: string(Receiver),
			Remote: "127.0.0.1:1", BoundAt: testNow,
		}, MaxSessions); err != nil {
			t.Fatal(err)
		}
	}

	if out := env.service.Authenticate(context.Background(), bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
		"127.0.0.1:4000")); out.Status != smpp.StatusBindFail {
		t.Fatalf("a fifth session across the cluster = %s, want ESME_RBINDFAIL", out.Status)
	}

	if err := env.store.SyncSMPPSessions(context.Background(), "other", nil); err != nil {
		t.Fatal(err)
	}

	if out := env.service.Authenticate(context.Background(), bindRequest(smpp.CmdBindTransceiver, "ota", "secret",
		"127.0.0.1:4000")); out.Status != smpp.StatusOK {
		t.Fatalf("a bind once the other node's sessions are gone = %s", out.Status)
	}
}

func TestBindsFromManyNetworksDoNotLockOutOthers(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := &Service{Now: func() time.Time { return now }}
	s.init()

	for i := range ratelimit.MaxKeys {
		addr := netip.MustParseAddrPort(fmt.Sprintf("[2001:db8:%x:%x::1]:2775", i>>16, i&0xffff))
		if _, reason, _ := s.bind(context.Background(), uint64(i), addr, &smpp.Bind{}); reason != "not a bind" {
			t.Fatalf("bind %d: %q", i, reason)
		}
	}

	_, reason, _ := s.bind(context.Background(), ratelimit.MaxKeys, netip.MustParseAddrPort("192.0.2.10:2775"), &smpp.Bind{})
	if reason != "not a bind" {
		t.Fatalf("bind from a new client once the clients are full: %q", reason)
	}
}
