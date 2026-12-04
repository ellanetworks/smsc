//go:build integration && linux

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ellanetworks/core/diameter/s6c"
	"github.com/ellanetworks/core/diameter/tbcd"
	"github.com/ellanetworks/smsc/internal/tpdu"
)

const (
	tccSystemID = "tcc"
	tccPassword = "tccpass"
	amlSystemID = "aml"
	amlPassword = "amlpass"
	bounceBack  = "Text to 911 is not available. Please make a voice call to 911."
)

type psap struct {
	t         *testing.T
	container string
	base      string
	token     string
}

func startPSAP(t *testing.T, image string) *psap {
	t.Helper()

	port := freePort(t)
	config := filepath.Join(t.TempDir(), "psap.yaml")

	if err := os.WriteFile(config, fmt.Appendf(nil, "element_id: psap.example.org\nlogging:\n  level: debug\ndb:\n  path: /psap.db\napi:\n  address: 127.0.0.1\n  port: %d\n", port), 0o644); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer

	create := exec.CommandContext(context.Background(), "docker", "create", "--network", "host", image)
	create.Stderr = &stderr

	out, err := create.Output()
	if err != nil {
		t.Fatalf("docker create %s: %v: %s", image, err, stderr.Bytes())
	}

	p := &psap{t: t, container: strings.TrimSpace(string(out)), base: "http://127.0.0.1:" + strconv.Itoa(port) + "/api/v1"}

	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.CommandContext(context.Background(), "docker", "logs", p.container).CombinedOutput()
			fmt.Fprintf(os.Stderr, "--- psap log ---\n%s\n", tail(logs, 8<<10))
		}

		_ = exec.CommandContext(context.Background(), "docker", "rm", "--force", p.container).Run()
	})

	for _, args := range [][]string{{"cp", config, p.container + ":/psap.yaml"}, {"start", p.container}} {
		if out, err := exec.CommandContext(context.Background(), "docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("docker %s: %v: %s", args[0], err, out)
		}
	}

	eventually(t, "Ella PSAP to be ready", func() error { return p.do(http.MethodGet, "/readyz", nil, nil) })

	var session struct {
		Token string `json:"token"`
	}

	p.must(http.MethodPost, "/init", map[string]string{"email": "admin@example.com", "password": "correct horse"}, &session)
	p.token = session.Token

	return p
}

func (p *psap) do(method, path string, body, out any) error {
	var r io.Reader

	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}

		r = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(context.Background(), method, p.base+path, r)
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")

	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}

	defer func() { _ = resp.Body.Close() }()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, b)
	}

	if out == nil {
		return nil
	}

	var envelope struct {
		Result json.RawMessage `json:"result"`
	}

	if err := json.Unmarshal(b, &envelope); err != nil {
		return err
	}

	return json.Unmarshal(envelope.Result, out)
}

func (p *psap) must(method, path string, body, out any) {
	p.t.Helper()

	if err := p.do(method, path, body, out); err != nil {
		p.t.Fatal(err)
	}
}

type psapPDU struct {
	Source struct {
		Addr string `json:"addr"`
	} `json:"source"`
	Destination struct {
		Addr string `json:"addr"`
	} `json:"destination"`
	PriorityFlag int `json:"priority_flag"`
}

type psapText struct {
	Direction       string    `json:"direction"`
	Number          string    `json:"number"`
	EmergencyNumber string    `json:"emergency_number"`
	Text            string    `json:"text"`
	PDUs            []psapPDU `json:"pdus"`
}

func (p *psap) waitText(from int) psapText {
	p.t.Helper()

	var found psapText

	eventually(p.t, "a text from "+msisdnOf(from)+" at Ella PSAP", func() error {
		var list struct {
			Items []psapText `json:"items"`
		}

		q := url.Values{"number": {msisdnOf(from)}, "direction": {"in"}, "wait": {"5"}}
		if err := p.do(http.MethodGet, "/texts?"+q.Encode(), nil, &list); err != nil {
			return err
		}

		if len(list.Items) == 0 {
			return errors.New("no text")
		}

		found = list.Items[0]

		return nil
	})

	return found
}

type psapAML struct {
	Raw      string            `json:"raw"`
	Findings []json.RawMessage `json:"findings"`
}

func (p *psap) waitAML(from int) psapAML {
	p.t.Helper()

	var found psapAML

	eventually(p.t, "an AML report from "+msisdnOf(from)+" at Ella PSAP", func() error {
		var list struct {
			Items []psapAML `json:"items"`
		}

		if err := p.do(http.MethodGet, "/aml?msisdn="+msisdnOf(from), nil, &list); err != nil {
			return err
		}

		if len(list.Items) == 0 {
			return errors.New("no AML report")
		}

		found = list.Items[0]

		return nil
	})

	return found
}

type emergencyService struct {
	ESMEs []struct {
		SystemID string `json:"system_id"`
		Bound    bool   `json:"bound"`
	} `json:"esmes"`
}

func waitBound(t *testing.T, n *node, service string, bound bool) {
	t.Helper()

	eventually(t, fmt.Sprintf("the ESMEs of %s bound=%v", service, bound), func() error {
		var s emergencyService

		if _, err := n.request(http.MethodGet, "/api/v1/emergency/services/"+service, nil, &s); err != nil {
			return err
		}

		for _, e := range s.ESMEs {
			if e.Bound != bound {
				return fmt.Errorf("%s bound=%v", e.SystemID, e.Bound)
			}
		}

		return nil
	})
}

type emergencyRecord struct {
	AML     bool   `json:"aml"`
	From    string `json:"from"`
	Number  string `json:"number"`
	ESME    string `json:"esme"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

func waitRecord(t *testing.T, n *node, from int, outcome string) emergencyRecord {
	t.Helper()

	var found emergencyRecord

	eventually(t, "an emergency record "+outcome+" from "+msisdnOf(from), func() error {
		var list struct {
			Items []emergencyRecord `json:"items"`
		}

		q := url.Values{"from": {"+" + msisdnOf(from)}, "outcome": {outcome}}
		if _, err := n.request(http.MethodGet, "/api/v1/emergency/texts?"+q.Encode(), nil, &list); err != nil {
			return err
		}

		if len(list.Items) == 0 {
			return errors.New("no record")
		}

		found = list.Items[0]

		return nil
	})

	return found
}

// TS 23.040 clause 9.2.2.2
func emergencySubmit(to, text string) []byte {
	septets, ok := tpdu.GSM7Septets(text)
	if !ok {
		panic("not GSM 7-bit: " + text)
	}

	udl, ud := tpdu.PackSeptets(nil, septets)

	out := []byte{0x01, 0x00, byte(len(to)), 0x81}
	out = append(out, mustTBCD(to)...)
	out = append(out, 0x00, 0x00, udl)

	return append(out, ud...)
}

type smsDeliver struct {
	originator string
	ton        byte
	text       string
}

// TS 23.040 clause 9.2.2.1
func decodeDeliver(b []byte) (smsDeliver, error) {
	if len(b) < 2 {
		return smsDeliver{}, errors.New("short SMS-DELIVER")
	}

	digits := int(b[1])
	end := 3 + (digits+1)/2

	if len(b) < end+10 || b[0]&0x40 != 0 || b[end+1] != 0x00 {
		return smsDeliver{}, fmt.Errorf("unexpected SMS-DELIVER % x", b)
	}

	oa, err := tbcd.Decode(b[3:end])
	if err != nil {
		return smsDeliver{}, err
	}

	udl := int(b[end+9])
	text := tpdu.SeptetsText(tpdu.UnpackSeptets(b[end+10:], 0, udl))

	return smsDeliver{originator: oa, ton: b[2] >> 4 & 0x07, text: text}, nil
}

func waitDeliver(t *testing.T, c *core, to int, text string) smsDeliver {
	t.Helper()

	var found smsDeliver

	eventually(t, fmt.Sprintf("%q delivered to %s", text, msisdnOf(to)), func() error {
		for _, b := range c.received(to) {
			d, err := decodeDeliver(b)
			if err == nil && d.text == text {
				found = d
				return nil
			}
		}

		return errors.New("not delivered")
	})

	return found
}

// ETSI TS 103 625 Annex A
func amlMessage() string {
	body := `A"ML=1;lt=+54.76397;lg=-0.18305;rd=50;top=20261201120000;lc=90;pm=W;si=001010000000006;ei=1234567890123456;mcc=001;mnc=01;ml=`

	n := len(body) + 3

	for len(body)+len(strconv.Itoa(n)) != n {
		n = len(body) + len(strconv.Itoa(n))
	}

	return body + strconv.Itoa(n)
}

func TestEmergencyTextsReachEllaPSAP(t *testing.T) {
	image := os.Getenv("ELLA_PSAP_IMAGE")
	if image == "" {
		t.Skip("ELLA_PSAP_IMAGE is not set")
	}

	cl := newCluster(t)
	leader := cl.leader()
	c := newCore(t, cl.nodes)
	p := startPSAP(t, image)

	tcc, aml := tccPassword, amlPassword

	leader.must(http.MethodPost, "/api/v1/users",
		map[string]any{"email": "psap@example.com", "password": "correct horse", "role_id": 4}, nil)

	for _, e := range []struct{ id, password *string }{{ptr(tccSystemID), &tcc}, {ptr(amlSystemID), &aml}} {
		leader.must(http.MethodPost, "/api/v1/esmes", map[string]any{
			"system_id": *e.id, "user": "psap@example.com", "password": e.password,
			"allowed_networks": []string{"127.0.0.0/8"},
		}, nil)
	}

	leader.must(http.MethodPost, "/api/v1/emergency/services", map[string]any{
		"name": "text-to-911", "numbers": []string{"911", "999", "112"}, "esmes": []string{tccSystemID},
		"bounce_back": bounceBack,
	}, nil)
	leader.must(http.MethodPost, "/api/v1/emergency/services", map[string]any{
		"name": "aml", "aml": true, "numbers": []string{"999", "112"}, "esmes": []string{amlSystemID},
	}, nil)

	var addresses []string
	for _, n := range cl.nodes {
		addresses = append(addresses, "127.0.0.1:"+strconv.Itoa(n.smppPort))
	}

	smsc := map[string]any{
		"name": "ella", "addresses": addresses,
		"texts": map[string]string{"system_id": tccSystemID, "password": tccPassword},
		"aml":   map[string]string{"system_id": amlSystemID, "password": amlPassword},
	}

	p.must(http.MethodPost, "/smscs", smsc, nil)
	waitBound(t, leader, "text-to-911", true)
	waitBound(t, leader, "aml", true)

	t.Run("a text to 911 reaches the PSAP", func(t *testing.T) {
		if err := c.forward(leader, 1, emergencySubmit("911", "fire at 1 main street")); err != nil {
			t.Fatal(err)
		}

		got := p.waitText(1)

		if got.Text != "fire at 1 main street" || got.EmergencyNumber != "911" || len(got.PDUs) != 1 || got.PDUs[0].PriorityFlag != 3 {
			t.Fatalf("got %+v", got)
		}

		if r := waitRecord(t, leader, 1, "delivered"); r.ESME != tccSystemID || r.Number != "911" || r.AML {
			t.Fatalf("record %+v", r)
		}
	})

	t.Run("a PSAP reply reaches the phone with priority", func(t *testing.T) {
		p.must(http.MethodPost, "/texts", map[string]string{"to": msisdnOf(1), "text": "help is on the way"}, nil)

		d := waitDeliver(t, c, 1, "help is on the way")

		if d.originator != "911" {
			t.Fatalf("reply from %q, want 911", d.originator)
		}

		if c.routingFlags(1)&s6c.SRRFlagSMRPPRI == 0 {
			t.Fatal("SM-RP-PRI not set for the reply")
		}
	})

	t.Run("a text and an AML message to 999 reach their services", func(t *testing.T) {
		message := amlMessage()

		if err := c.forward(leader, 2, emergencySubmit("999", "car crash on the bridge")); err != nil {
			t.Fatal(err)
		}

		if err := c.forward(leader, 2, emergencySubmit("999", message)); err != nil {
			t.Fatal(err)
		}

		if got := p.waitText(2); got.Text != "car crash on the bridge" || got.EmergencyNumber != "999" {
			t.Fatalf("got %+v", got)
		}

		report := p.waitAML(2)
		if report.Raw != message || len(report.Findings) != 0 {
			t.Fatalf("AML report %+v, sent %q", report, message)
		}

		if r := waitRecord(t, leader, 2, "delivered"); r.Number != "999" {
			t.Fatalf("record %+v", r)
		}

		for _, b := range c.received(2) {
			if d, err := decodeDeliver(b); err == nil && d.text == bounceBack {
				t.Fatal("a bounce-back reached the phone")
			}
		}
	})

	t.Run("a text reaches the PSAP when a node dies", func(t *testing.T) {
		followers := cl.followers(leader)
		followers[0].kill()

		if err := c.forward(followers[1], 3, emergencySubmit("112", "smoke in the basement")); err != nil {
			t.Fatal(err)
		}

		if got := p.waitText(3); got.Text != "smoke in the basement" || got.EmergencyNumber != "112" {
			t.Fatalf("got %+v", got)
		}
	})

	t.Run("a text gets a bounce-back when no PSAP is bound", func(t *testing.T) {
		smsc["enabled"] = false
		p.must(http.MethodPut, "/smscs/ella", smsc, nil)
		waitBound(t, leader, "text-to-911", false)

		if err := c.forward(leader, 4, emergencySubmit("911", "intruder in the house")); err != nil {
			t.Fatal(err)
		}

		d := waitDeliver(t, c, 4, bounceBack)

		if d.originator != "911" || d.ton != 0 {
			t.Fatalf("bounce-back from %q, type of number %d", d.originator, d.ton)
		}

		if r := waitRecord(t, leader, 4, "bounced"); r.Reason != "no_esme" {
			t.Fatalf("record %+v", r)
		}
	})
}

func ptr[T any](v T) *T { return &v }
