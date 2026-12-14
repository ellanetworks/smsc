package db

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestMessageScansMatchOneQuery(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	previous := messageScanIDs

	t.Cleanup(func() { messageScanIDs = previous })

	var batch []NewMessage

	for i := range 30 {
		m := testMessage(uint8(i), false, []byte{0x01}, now.Add(time.Duration(i/3)*time.Hour))
		m.MSISDN = fmt.Sprintf("1555123%04d", i%4)
		m.Originator.Digits = fmt.Sprintf("1555999%04d", i%3)
		batch = append(batch, m)
	}

	ids, err := d.CreateMessages(ctx, batch)
	if err != nil {
		t.Fatal(err)
	}

	for i, id := range ids {
		if i%5 == 0 {
			if err := d.CompleteMessage(ctx, id, StatusDelivered, now, nil, 0, Fence{}); err != nil {
				t.Fatal(err)
			}
		}
	}

	for _, f := range []MessageFilter{
		{},
		{MSISDN: "0001"},
		{MSISDN: "nobody"},
		{Originator: "15559990002"},
		{Originator: "9990001", OriginatorContains: true},
		{Status: StatusDelivered},
		{Start: now.Add(2 * time.Hour), End: now.Add(7 * time.Hour)},
		{MSISDN: "0002", Status: StatusPending, End: now.Add(6 * time.Hour)},
	} {
		clause, args := f.where()

		var want [][]int64

		for _, page := range []int{1, 2, 3, 9} {
			messages, err := d.appendMessages(ctx, nil, `SELECT `+messageColumns("")+` FROM messages`+clause+
				` ORDER BY id DESC LIMIT ? OFFSET ?`, append(slices.Clone(args), 4, (page-1)*4)...)
			if err != nil {
				t.Fatal(err)
			}

			want = append(want, messageIDs(messages))
		}

		var total int
		if err := d.reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`+clause, args...).Scan(&total); err != nil {
			t.Fatal(err)
		}

		counts := map[MessageStatus]int{}
		if err := countStatuses(ctx, d.reader(), counts, `SELECT status, COUNT(*) FROM messages`+clause+` GROUP BY status`,
			args...); err != nil {
			t.Fatal(err)
		}

		for _, size := range []int64{1, 2, 3, 7, 2000} {
			messageScanIDs = size

			for i, page := range []int{1, 2, 3, 9} {
				messages, n, err := d.ListMessages(ctx, f, page, 4)
				if err != nil || !reflect.DeepEqual(messageIDs(messages), want[i]) || n != total {
					t.Fatalf("%+v, %d ids a scan, page %d = %v of %d, %v; want %v of %d", f, size, page, messageIDs(messages), n,
						err, want[i], total)
				}
			}

			got, err := d.CountMessages(ctx, f)
			if err != nil || !maps.Equal(got, counts) {
				t.Fatalf("%+v, %d ids a scan: counts = %v, %v; want %v", f, size, got, err, counts)
			}
		}
	}
}

func messageIDs(messages []Message) []int64 {
	ids := []int64{}
	for _, m := range messages {
		ids = append(ids, m.ID)
	}

	return ids
}
