package db

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMobileOTAToASubscriberIsRefused(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	for pid := 0x7c; pid <= 0x7f; pid++ {
		m := testMessage(uint8(pid), false, []byte{0x01}, at)
		m.ProtocolIdentifier = uint8(pid)

		if _, err := d.CreateMessage(ctx, m); !errors.Is(err, ErrMobileOTA) {
			t.Errorf("TP-PID 0x%02x from a phone to a subscriber: err = %v, want %v", pid, err, ErrMobileOTA)
		}
	}

	for _, pid := range []uint8{0x00, 0x40, 0x7b} {
		m := testMessage(pid, false, []byte{0x01}, at)
		m.ProtocolIdentifier = pid

		if _, err := d.CreateMessage(ctx, m); err != nil {
			t.Errorf("TP-PID 0x%02x from a phone to a subscriber: %v", pid, err)
		}
	}
}

func TestMobileOTAToAnESMEIsStored(t *testing.T) {
	ctx := context.Background()
	f := newMOFixture(t, "40001")

	m := delegatedMessage(f, "40001", false, f.now.Add(time.Hour))
	m.ProtocolIdentifier = 0x7f

	id, err := f.d.CreateMessage(ctx, m)
	if err != nil {
		t.Fatalf("CreateMessage: %v", err)
	}

	if got, err := f.d.GetMessage(ctx, id); err != nil || got.Status != StatusDelegated {
		t.Fatalf("message = %+v, %v; want %v", got, err, StatusDelegated)
	}
}

func TestOTAFromAnESMEToASubscriberIsStored(t *testing.T) {
	ctx := context.Background()
	f := newMOFixture(t)

	m := testMessage(1, false, []byte{0x01}, f.now)
	m.Origin = OriginSMPP
	m.ProtocolIdentifier = 0x7f
	m.SMPP = &NewSMPPMessage{ESMEID: f.app}

	if _, err := f.d.CreateMessage(ctx, m); err != nil {
		t.Fatalf("CreateMessage: %v", err)
	}
}

func TestMobileOTAIsStoredBeforeTheUpgrade(t *testing.T) {
	ctx := context.Background()
	d := openBaselineDB(t)
	newTestCluster(t, d)

	m := testMessage(1, false, []byte{0x01}, time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	m.ProtocolIdentifier = 0x7f

	if _, err := d.CreateMessage(ctx, m); err != nil {
		t.Fatalf("CreateMessage at schema %d: %v", d.Schema(), err)
	}
}
