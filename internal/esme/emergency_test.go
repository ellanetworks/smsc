package esme

import (
	"context"
	"testing"
	"time"

	"github.com/ellanetworks/smsc/internal/db"
	"github.com/ellanetworks/smsc/smpp"
)

func emergencyEnv(t *testing.T) (*testEnv, db.ESME) {
	t.Helper()

	ctx := context.Background()
	env := newTestEnv(t, nil)

	for v := env.store.Schema() + 1; v <= db.SchemaVersion(); v++ {
		if err := env.store.Migrate(ctx, v); err != nil {
			t.Fatal(err)
		}
	}

	second := db.ESME{SystemID: "tcc2", UserID: env.esme.UserID, PasswordHash: env.esme.PasswordHash, CreatedAt: testNow}

	var err error
	if second.ID, err = env.store.CreateESME(ctx, second); err != nil {
		t.Fatal(err)
	}

	if _, err := env.store.CreateEmergencyService(ctx, db.EmergencyService{
		Name: "text-to-911", Numbers: []string{"911"},
		ESMEs:      []int64{env.esme.ID, second.ID},
		BounceBack: "Call 911.", CreatedAt: testNow,
	}); err != nil {
		t.Fatal(err)
	}

	for i, id := range []int64{env.esme.ID, second.ID} {
		if err := env.store.OpenSMPPSession(ctx, db.SMPPSession{
			NodeID: env.service.Node, SessionID: uint64(100 + i), ESMEID: id, BindType: "transceiver",
			Remote: "127.0.0.1:1", BoundAt: testNow,
		}, 10); err != nil {
			t.Fatal(err)
		}
	}

	return env, second
}

func emergencyText(t *testing.T, env *testEnv) int64 {
	t.Helper()

	id, err := env.store.CreateMessage(context.Background(), db.NewMessage{
		Originator:  db.Address{Digits: "15551230001", TypeOfNumber: 1, NumberingPlan: 1},
		Recipient:   db.Address{Digits: "911", NumberingPlan: 1},
		MSISDN:      "1911",
		Origin:      db.OriginMobile,
		TPDU:        []byte{0x01, 0x2a, 0x03, 0x81, 0x19, 0xf1, 0x00, 0x04, 0x04, 'h', 'e', 'l', 'p'},
		SubmittedAt: env.service.Now(),
		ExpiresAt:   env.service.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	return id
}

func emergencyRecord(t *testing.T, env *testEnv, messageID int64) db.EmergencyText {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for time.Now().Before(deadline) {
		texts, err := env.store.ListEmergencyTexts(context.Background(), db.EmergencyTextFilter{}, 0, 0)
		if err != nil {
			t.Fatal(err)
		}

		for _, r := range texts {
			if r.MessageID == messageID && r.Outcome != "" {
				return r
			}
		}

		time.Sleep(10 * time.Millisecond)
	}

	t.Fatalf("emergency text %d has no outcome", messageID)

	return db.EmergencyText{}
}

func TestEmergencyTextFailsOverToTheNextESME(t *testing.T) {
	env, second := emergencyEnv(t)
	env.run(t)

	first := env.bindAnswering(1, Transceiver, env.esme, func(*smpp.DeliverSM) (smpp.CommandStatus, error) {
		return smpp.StatusXPAppn, nil
	})
	next := env.bind(2, Receiver, second)

	id := emergencyText(t, env)

	for _, conn := range []*fakeConn{first, next} {
		d := conn.next(t)
		if d.PriorityFlag != emergencyPriority || d.Destination.Addr != "911" || d.Source.Addr != "15551230001" ||
			string(d.ShortMessage) != "help" {
			t.Fatalf("deliver_sm = priority %d from %+v to %+v %q", d.PriorityFlag, d.Source, d.Destination,
				d.ShortMessage)
		}
	}

	if r := emergencyRecord(t, env, id); r.Outcome != db.EmergencyDelivered || r.ESME != "tcc2" || r.Failovers != 1 {
		t.Fatalf("record = %+v", r)
	}
}

func TestEmergencyTextRetriesThenFailsOver(t *testing.T) {
	env, second := emergencyEnv(t)
	c := env.run(t)

	first := env.bindAnswering(1, Transceiver, env.esme, func(*smpp.DeliverSM) (smpp.CommandStatus, error) {
		return smpp.StatusThrottled, nil
	})
	next := env.bindAnswering(2, Receiver, second, func(*smpp.DeliverSM) (smpp.CommandStatus, error) {
		return smpp.StatusSysErr, nil
	})

	id := emergencyText(t, env)

	for range emergencyRetries {
		first.next(t)
		c.advance(5 * time.Second)
		env.service.NotificationsQueued()
	}

	for range emergencyRetries {
		next.next(t)
		c.advance(5 * time.Second)
		env.service.NotificationsQueued()
	}

	r := emergencyRecord(t, env, id)
	if r.Outcome != db.EmergencyBounced || r.Reason != db.ReasonRefused || r.BounceBackMessageID == 0 {
		t.Fatalf("record = %+v", r)
	}
}

func TestUnansweredEmergencyTextFailsOverAtOnce(t *testing.T) {
	env, second := emergencyEnv(t)
	env.run(t)

	first := env.bindAnswering(1, Transceiver, env.esme, func(*smpp.DeliverSM) (smpp.CommandStatus, error) {
		return 0, context.DeadlineExceeded
	})
	next := env.bind(2, Receiver, second)

	id := emergencyText(t, env)

	first.next(t)

	ctx := <-first.ctxs
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > emergencyResponseTimeout {
		t.Fatalf("deliver_sm deadline = %v, %v, want within %v", deadline, ok, emergencyResponseTimeout)
	}

	next.next(t)

	if r := emergencyRecord(t, env, id); r.Outcome != db.EmergencyDelivered || r.ESME != "tcc2" || r.Failovers != 1 {
		t.Fatalf("record = %+v", r)
	}
}
