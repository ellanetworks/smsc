package db

import (
	"context"
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fastCheckpoints(t *testing.T) {
	previous := checkpointInterval
	checkpointInterval = 5 * time.Millisecond

	t.Cleanup(func() { checkpointInterval = previous })
}

func openBench(t *testing.T) *applyBench {
	ctx := context.Background()
	d := openTestDB(t)

	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

	user, err := d.CreateUser(ctx, NewUser{Email: "esme@example.com", Role: RoleSubmitter, PasswordHash: "h"}, 10)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := d.CreateESME(ctx, ESME{SystemID: "esme", UserID: user, PasswordHash: "x", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	return &applyBench{d: d, sealer: d, index: d.AppliedIndex(), now: now}
}

func walFrames(t *testing.T, d *DB) int {
	info, err := os.Stat(d.path + "-wal")
	if err != nil {
		t.Fatal(err)
	}

	var pageSize int
	if err := d.reader().QueryRowContext(context.Background(), "PRAGMA page_size").Scan(&pageSize); err != nil {
		t.Fatal(err)
	}

	return int(info.Size()) / (pageSize + 24)
}

func stopped(c *checkpointer) bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func walSequence(t *testing.T, d *DB) uint32 {
	f, err := os.Open(d.path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	header := make([]byte, 16)
	if _, err := f.ReadAt(header, 0); err != nil {
		t.Fatal(err)
	}

	return binary.BigEndian.Uint32(header[12:])
}

func TestCheckpointerRestartsWALUnderSustainedWrites(t *testing.T) {
	fastCheckpoints(t)

	ctx := context.Background()
	d := openTestDB(t)

	if _, err := d.writer.ExecContext(ctx, "CREATE TABLE filler (b BLOB)"); err != nil {
		t.Fatal(err)
	}

	var sequence uint32

	crossed := false

	for range 6 * walCheckpointPages / 10 {
		if _, err := d.writer.ExecContext(ctx, "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 10) INSERT INTO filler SELECT randomblob(4000) FROM n"); err != nil {
			t.Fatal(err)
		}

		if !crossed && walFrames(t, d) >= walCheckpointPages {
			crossed = true
			sequence = walSequence(t, d)
		}
	}

	if !crossed {
		t.Fatalf("WAL never reached %d frames", walCheckpointPages)
	}

	if walSequence(t, d) == sequence {
		t.Fatalf("WAL grew to %d frames without restarting", walFrames(t, d))
	}
}

func TestCheckpointerSyncsCheckpoints(t *testing.T) {
	d := openTestDB(t)

	var level int
	if err := d.checkpoints.conn.QueryRowContext(context.Background(), "PRAGMA synchronous").Scan(&level); err != nil {
		t.Fatal(err)
	}

	if level < 1 {
		t.Fatalf("checkpoint connection synchronous = %d, want NORMAL or FULL", level)
	}
}

func TestCheckpointerStopsOnClose(t *testing.T) {
	fastCheckpoints(t)

	d, err := Open(context.Background(), filepath.Join(t.TempDir(), "smsc.db"))
	if err != nil {
		t.Fatal(err)
	}

	c := d.checkpoints

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	if !stopped(c) {
		t.Fatal("checkpointer still running after Close")
	}
}

func TestCheckpointerRestartsOnInstall(t *testing.T) {
	fastCheckpoints(t)

	ctx := context.Background()
	a := openBench(t)

	for range 50 {
		a.apply(t, a.entry())
	}

	for range 3 {
		c, err := a.d.CopyTo(ctx, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}

		before := a.d.checkpoints

		if err := a.d.Install(ctx, c.Path, nil); err != nil {
			t.Fatal(err)
		}

		if !stopped(before) {
			t.Fatal("previous checkpointer still running after Install")
		}

		if stopped(a.d.checkpoints) {
			t.Fatal("no checkpointer running after Install")
		}

		a.index = a.d.AppliedIndex()

		for range 20 {
			a.apply(t, a.entry())
		}
	}
}

func TestRestartRewindsWALAfterReaders(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

	create := func(n int) {
		for i := range n {
			if _, err := d.CreateMessage(ctx, testMessage(uint8(i), false, []byte{0x01}, now)); err != nil {
				t.Fatal(err)
			}
		}
	}

	create(50)

	tx, err := d.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}

	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM messages").Scan(&n); err != nil {
		t.Fatal(err)
	}

	create(50)

	before := walSequence(t, d)

	go func() {
		time.Sleep(walRestartWait / 4)

		_ = tx.Rollback()
	}()

	if err := restart(ctx, d.writer); err != nil {
		t.Fatalf("restart: %v", err)
	}

	create(1)

	if walSequence(t, d) == before {
		t.Fatal("the WAL did not restart once the reader finished")
	}

	var wait int
	if err := d.writer.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&wait); err != nil || wait != 5000 {
		t.Fatalf("busy_timeout after restart = %d, %v", wait, err)
	}
}

func sampleWALSequence(path string) (uint32, bool) {
	f, err := os.Open(path + "-wal")
	if err != nil {
		return 0, false
	}

	defer func() { _ = f.Close() }()

	header := make([]byte, 16)
	if _, err := f.ReadAt(header, 0); err != nil {
		return 0, false
	}

	return binary.BigEndian.Uint32(header[12:]), true
}

func TestWALRestartsUnderMessageListing(t *testing.T) {
	fastCheckpoints(t)

	ctx := context.Background()
	d := openTestDB(t)
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

	if _, err := d.writer.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 300000)
		INSERT INTO messages (kind, originator, originator_ton, originator_npi, recipient, recipient_ton, recipient_npi, msisdn,
			origin, message_reference, protocol_identifier, tpdu, status, single_shot, submitted_at, time_stamp, expires_at,
			next_attempt_at, retries, updated_at, cipher_id)
		SELECT 'message', '15551230001', 1, 1, printf('1555%07d', i % 5000), 1, 1, printf('1555%07d', i % 5000), 'mobile',
			i % 256, 0, randomblob(160), 'delivered', 0, ?, ?, ?, ?, 0, ?, randomblob(16) FROM n`,
		now.UnixNano(), now.UnixNano(), now.Add(time.Hour).UnixNano(), now.UnixNano(), now.UnixNano()); err != nil {
		t.Fatal(err)
	}

	if _, err := d.writer.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(60 * time.Second)

	var (
		wg       sync.WaitGroup
		done     atomic.Bool
		restarts atomic.Int64
		peak     atomic.Int64
	)

	running := func() bool { return !done.Load() && time.Now().Before(deadline) }

	for range 4 {
		wg.Go(func() {
			for running() {
				batch := make([]NewMessage, 20)
				for j := range batch {
					batch[j] = testMessage(uint8(j), false, make([]byte, 140), now)
				}

				if _, err := d.CreateMessages(ctx, batch); err != nil {
					t.Errorf("CreateMessages: %v", err)
				}
			}
		})
	}

	for range 2 {
		wg.Go(func() {
			for running() {
				_, _, _ = d.ListMessages(ctx, MessageFilter{}, 1, 25)
				_, _ = d.CountMessages(ctx, MessageFilter{})
			}
		})
	}

	wg.Go(func() {
		defer done.Store(true)

		last, seen := sampleWALSequence(d.path)

		for running() {
			if sequence, ok := sampleWALSequence(d.path); ok {
				if seen && sequence != last {
					restarts.Add(1)

					if restarts.Load() >= 2 {
						return
					}
				}

				last, seen = sequence, true
			}

			if info, err := os.Stat(d.path + "-wal"); err == nil && info.Size() > peak.Load() {
				peak.Store(info.Size())
			}

			time.Sleep(time.Millisecond)
		}
	})

	wg.Wait()

	t.Logf("WAL restarted %d times, peak %d bytes", restarts.Load(), peak.Load())

	if restarts.Load() == 0 {
		t.Fatal("the WAL never restarted under message listing")
	}
}
