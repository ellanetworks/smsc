package listener

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/ellanetworks/smsc/internal/cluster/pki"
)

func newTestListener(t *testing.T, pinned map[string]bool) (*Listener, *tls.Certificate) {
	t.Helper()

	cert, err := pki.GenerateCert(pki.NewID(), pki.NewID(), time.Now())
	if err != nil {
		t.Fatal(err)
	}

	l := New(Config{
		Address: "127.0.0.1:0",
		Cert:    func() *tls.Certificate { return &cert },
		Pins: func(fp string) (string, bool) {
			return AnyNode, pinned[fp]
		},
	})

	if err := l.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(l.Close)

	return l, &cert
}

func echo(s *Stream) {
	for {
		c, err := s.Accept()
		if err != nil {
			return
		}

		go func() {
			defer func() { _ = c.Close() }()

			_, _ = io.Copy(c, c)
		}()
	}
}

func TestRevalidateKeepsJoinConnections(t *testing.T) {
	server, serverCert := newTestListener(t, nil)
	client, _ := newTestListener(t, nil)

	join := server.Stream(ALPNJoin, "")

	t.Cleanup(func() { _ = join.Close() })

	go echo(join)

	serverFP := pki.Fingerprint(serverCert.Leaf)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	conn, _, err := client.Dial(ctx, server.Addr().String(), ALPNJoin, func(fp string) (string, bool) {
		return AnyNode, fp == serverFP
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = conn.Close() })

	roundTrip(t, conn, "before")

	server.Revalidate()

	roundTrip(t, conn, "after")
}

func roundTrip(t *testing.T, conn net.Conn, msg string) {
	t.Helper()

	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	if _, err := conn.Write([]byte(msg)); err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("%s revalidating: %v", msg, err)
	}
}

func TestRemovedCertificateIsFenced(t *testing.T) {
	cert, err := pki.GenerateCert(pki.NewID(), pki.NewID(), time.Now())
	if err != nil {
		t.Fatal(err)
	}

	serverFP := pki.Fingerprint(cert.Leaf)
	client, clientCert := newTestListener(t, map[string]bool{serverFP: true})
	removedFP := pki.Fingerprint(clientCert.Leaf)

	server := New(Config{
		Address: "127.0.0.1:0",
		Cert:    func() *tls.Certificate { return &cert },
		Pins:    func(string) (string, bool) { return "", false },
		Removed: func(fp string) bool { return fp == removedFP },
	})

	if err := server.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(server.Close)

	fenced := make(chan bool, 1)
	httpStream := server.Stream(ALPNHTTP, "")
	raftStream := server.Stream(ALPNRaft, "")

	t.Cleanup(func() { _ = httpStream.Close(); _ = raftStream.Close() })

	go func() {
		c, err := httpStream.Accept()
		if err != nil {
			return
		}

		fenced <- Fenced(c)

		_ = c.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	conn, _, err := client.Dial(ctx, server.Addr().String(), ALPNHTTP, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = conn.Close() })

	select {
	case f := <-fenced:
		if !f {
			t.Fatal("a removed node's connection is not fenced")
		}
	case <-ctx.Done():
		t.Fatal("the removed node's HTTP connection was not accepted")
	}

	raft, _, err := client.Dial(ctx, server.Addr().String(), ALPNRaft, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = raft.Close() })

	_ = raft.SetDeadline(time.Now().Add(5 * time.Second))

	if _, err := raft.Read(make([]byte, 1)); err == nil {
		t.Fatal("a removed node's raft connection was served")
	}

	other, _ := newTestListener(t, map[string]bool{serverFP: true})

	unknown, _, err := other.Dial(ctx, server.Addr().String(), ALPNHTTP, nil)
	if err != nil {
		return
	}

	t.Cleanup(func() { _ = unknown.Close() })

	_ = unknown.SetDeadline(time.Now().Add(5 * time.Second))

	if _, err := unknown.Read(make([]byte, 1)); err == nil {
		t.Fatal("an unknown certificate was accepted")
	}
}

func (l *Listener) pendingConns() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.pending
}

func waitPending(t *testing.T, l *Listener, want int) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for l.pendingConns() != want {
		if time.Now().After(deadline) {
			t.Fatalf("%d connections in the handshake, want %d", l.pendingConns(), want)
		}

		time.Sleep(5 * time.Millisecond)
	}
}

func stall(t *testing.T, l *Listener, from string) net.Conn {
	t.Helper()

	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}}

	c, err := d.DialContext(t.Context(), "tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

func refused(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(time.Second))

	_, err := c.Read(make([]byte, 1))

	var ne net.Error

	return err != nil && (!errors.As(err, &ne) || !ne.Timeout())
}

func TestPendingHandshakeLimits(t *testing.T) {
	for _, tt := range []struct {
		name          string
		all, each     int
		second, third string
		refused       bool
	}{
		{"in all", 2, 16, "127.0.0.2", "127.0.0.3", true},
		{"per address", 512, 2, "127.0.0.1", "127.0.0.1", true},
		{"another address", 512, 2, "127.0.0.1", "127.0.0.3", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client, _ := newTestListener(t, nil)
			server, serverCert := newTestListener(t, nil)
			serverFP := pki.Fingerprint(serverCert.Leaf)

			server.mu.Lock()
			server.maxPending, server.maxPendingPerAddr = tt.all, tt.each
			server.mu.Unlock()

			join := server.Stream(ALPNJoin, "")

			t.Cleanup(func() { _ = join.Close() })

			go echo(join)

			first := stall(t, server, "127.0.0.1")
			second := stall(t, server, tt.second)

			waitPending(t, server, 2)

			third := stall(t, server, tt.third)
			if got := refused(third); got != tt.refused {
				t.Fatalf("third connection refused = %v, want %v", got, tt.refused)
			}

			_ = first.Close()
			_ = second.Close()
			_ = third.Close()

			waitPending(t, server, 0)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			t.Cleanup(cancel)

			conn, _, err := client.Dial(ctx, server.Addr().String(), ALPNJoin, func(fp string) (string, bool) {
				return AnyNode, fp == serverFP
			})
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = conn.Close() })

			roundTrip(t, conn, "handshaken")

			if n := server.pendingConns(); n != 0 {
				t.Fatalf("%d connections in the handshake after it completed, want 0", n)
			}
		})
	}
}

func TestSourcePrefix(t *testing.T) {
	for addr, want := range map[string]string{
		"192.0.2.7:1":              "192.0.2.7/32",
		"[::ffff:192.0.2.7]:1":     "192.0.2.7/32",
		"[2001:db8:1:2:3:4:5:6]:1": "2001:db8:1:2::/64",
		"[fe80::1%eth0]:1":         "fe80::/64",
	} {
		ta, err := net.ResolveTCPAddr("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}

		if got := sourcePrefix(ta).String(); got != want {
			t.Errorf("sourcePrefix(%s) = %s, want %s", addr, got, want)
		}
	}
}
