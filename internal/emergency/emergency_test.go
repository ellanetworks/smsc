package emergency

import (
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/smsc/internal/db"
)

func valid() db.EmergencyService {
	return db.EmergencyService{
		Name:       "text-to-911",
		Numbers:    []string{"911"},
		ESMEs:      []int64{1, 2},
		Deadline:   30 * time.Second,
		BounceBack: db.BounceBack{Enabled: true, Text: "Call 911.", Sender: "911"},
	}
}

func TestValidate(t *testing.T) {
	if err := Validate(valid()); err != nil {
		t.Fatal(err)
	}

	for name, change := range map[string]func(*db.EmergencyService){
		"an empty name":          func(s *db.EmergencyService) { s.Name = "" },
		"an uppercase name":      func(s *db.EmergencyService) { s.Name = "Text" },
		"a trailing hyphen":      func(s *db.EmergencyService) { s.Name = "text-" },
		"no number":              func(s *db.EmergencyService) { s.Numbers = nil },
		"a number with a plus":   func(s *db.EmergencyService) { s.Numbers = []string{"+911"} },
		"a repeated number":      func(s *db.EmergencyService) { s.Numbers = []string{"911", "911"} },
		"too many numbers":       func(s *db.EmergencyService) { s.Numbers = strings.Split("1 2 3 4 5 6 7 8 9", " ") },
		"a repeated ESME":        func(s *db.EmergencyService) { s.ESMEs = []int64{1, 1} },
		"a short deadline":       func(s *db.EmergencyService) { s.Deadline = 4 * time.Second },
		"a long deadline":        func(s *db.EmergencyService) { s.Deadline = 301 * time.Second },
		"a fractional deadline":  func(s *db.EmergencyService) { s.Deadline = 5500 * time.Millisecond },
		"an empty text":          func(s *db.EmergencyService) { s.BounceBack.Text = "" },
		"a two-part text":        func(s *db.EmergencyService) { s.BounceBack.Text = strings.Repeat("a", 161) },
		"a two-part UCS-2 text":  func(s *db.EmergencyService) { s.BounceBack.Text = strings.Repeat("é€ж", 24) },
		"a bad sender":           func(s *db.EmergencyService) { s.BounceBack.Sender = "+911" },
		"AML with a bounce-back": func(s *db.EmergencyService) { s.AML = true },
	} {
		s := valid()
		change(&s)

		if err := Validate(s); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestDisabledBounceBackNeedsNoText(t *testing.T) {
	s := valid()
	s.BounceBack = db.BounceBack{}

	if err := Validate(s); err != nil {
		t.Fatal(err)
	}
}

func TestBounceBackEncoding(t *testing.T) {
	if enc, n, err := BounceBackEncoding(strings.Repeat("a", 160)); err != nil || n != 1 || enc != "gsm7" {
		t.Fatalf("160 GSM characters = %s, %d, %v", enc, n, err)
	}

	if _, n, err := BounceBackEncoding(strings.Repeat("ж", 71)); err == nil || n != 2 {
		t.Fatalf("71 UCS-2 characters = %d, %v", n, err)
	}
}
