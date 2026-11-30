package emergency

import (
	"errors"
	"fmt"
	"time"

	"github.com/ellanetworks/smsc/internal/db"
	"github.com/ellanetworks/smsc/internal/submission"
	"github.com/ellanetworks/smsc/internal/tpdu"
)

const (
	MinDeadline     = 5 * time.Second
	MaxDeadline     = 300 * time.Second
	DefaultDeadline = 30 * time.Second
	MaxNumbers      = 8
	MaxESMEs        = 8
	MaxNameLength   = 63
	maxNumberDigits = 20
)

func ValidName(name string) bool {
	if name == "" || len(name) > MaxNameLength {
		return false
	}

	for i := range len(name) {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}

	return name[0] != '-' && name[len(name)-1] != '-'
}

func ValidNumber(n string) bool {
	if n == "" || len(n) > maxNumberDigits {
		return false
	}

	for i := range len(n) {
		if n[i] < '0' || n[i] > '9' {
			return false
		}
	}

	return true
}

// TS 23.040 clause 9.1.2.5
func ValidSender(s string) bool {
	return ValidNumber(s) || submission.IsOriginatorName(s)
}

// TS 23.038 clause 4
func BounceBackEncoding(text string) (tpdu.Encoding, int, error) {
	parts, encoding, err := tpdu.EncodeText(text, 0)
	if err != nil {
		return "", 0, err
	}

	if len(parts) != 1 {
		return encoding, len(parts), errors.New("the text must fit one short message: 160 GSM 7-bit or 70 UCS-2 characters")
	}

	return encoding, 1, nil
}

func Validate(s db.EmergencyService) error {
	var errs []error

	if !ValidName(s.Name) {
		errs = append(errs, fmt.Errorf("name must be 1 to %d lowercase letters, digits and inner hyphens", MaxNameLength))
	}

	if len(s.Numbers) == 0 || len(s.Numbers) > MaxNumbers {
		errs = append(errs, fmt.Errorf("numbers must have 1 to %d numbers", MaxNumbers))
	}

	for _, n := range s.Numbers {
		if !ValidNumber(n) {
			errs = append(errs, fmt.Errorf("number %q must be 1 to %d digits", n, maxNumberDigits))
		}
	}

	if hasDuplicates(s.Numbers) {
		errs = append(errs, errors.New("numbers must not repeat"))
	}

	if len(s.ESMEs) > MaxESMEs {
		errs = append(errs, fmt.Errorf("esmes must have at most %d ESMEs", MaxESMEs))
	}

	if hasDuplicates(s.ESMEs) {
		errs = append(errs, errors.New("esmes must not repeat"))
	}

	if s.Deadline < MinDeadline || s.Deadline > MaxDeadline || s.Deadline%time.Second != 0 {
		errs = append(errs, fmt.Errorf("deadline must be %d to %d seconds", int(MinDeadline.Seconds()),
			int(MaxDeadline.Seconds())))
	}

	if s.AML && s.BounceBack.Enabled {
		errs = append(errs, errors.New("an AML service has no bounce-back: the phone does not show AML messages"))
	}

	if b := s.BounceBack; b.Enabled || b.Text != "" || b.Sender != "" {
		if b.Text == "" {
			errs = append(errs, errors.New("bounce_back text must not be empty"))
		} else if _, _, err := BounceBackEncoding(b.Text); err != nil {
			errs = append(errs, fmt.Errorf("bounce_back text: %w", err))
		}

		if !ValidSender(b.Sender) {
			errs = append(errs, errors.New("bounce_back sender must be 1 to 20 digits, or a name of 1 to 11 letters and digits"))
		}
	}

	return errors.Join(errs...)
}

func hasDuplicates[T comparable](items []T) bool {
	seen := make(map[T]bool, len(items))

	for _, v := range items {
		if seen[v] {
			return true
		}

		seen[v] = true
	}

	return false
}
