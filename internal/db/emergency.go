package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ellanetworks/smsc/internal/tpdu"
)

const (
	maxEmergencyNumbers  = 8
	maxEmergencyESMEs    = 8
	bounceBackDedupe     = time.Hour
	emergencyAttemptNode = "emergency"
)

type EmergencyOutcome string

const (
	EmergencyDelivered EmergencyOutcome = "delivered"
	EmergencyBounced   EmergencyOutcome = "bounced"
	EmergencyFailed    EmergencyOutcome = "failed"
)

type EmergencyReason string

const (
	ReasonNoESME    EmergencyReason = "no_esme"
	ReasonSuspended EmergencyReason = "suspended"
	ReasonRefused   EmergencyReason = "refused"
	ReasonTimeout   EmergencyReason = "timeout"
)

var (
	ErrInUse           = errors.New("in use")
	ErrEmergencyNumber = errors.New("the recipient is an emergency number")
)

type BounceBack struct {
	Enabled bool
	Text    string
	Sender  string
}

type Suspension struct {
	At     time.Time
	By     string
	Reason string
}

type EmergencyService struct {
	ID         int64
	Name       string
	AML        bool
	Numbers    []string
	ESMEs      []int64
	Deadline   time.Duration
	BounceBack BounceBack
	Suspension *Suspension
	CreatedAt  time.Time
}

type EmergencyText struct {
	ID                  int64
	MessageID           int64
	ServiceID           int64
	ServiceName         string
	AML                 bool
	IMSI                string
	Originator          string
	Number              string
	ReceivedAt          time.Time
	ESME                string
	Failovers           int
	AcknowledgedAt      time.Time
	ClosedAt            time.Time
	Outcome             EmergencyOutcome
	Reason              EmergencyReason
	BounceBackMessageID int64
}

type EmergencyResult struct {
	MessageID    int64            `json:"message_id,omitempty"`
	Service      string           `json:"service,omitempty"`
	Outcome      EmergencyOutcome `json:"outcome,omitempty"`
	Reason       EmergencyReason  `json:"reason,omitempty"`
	FailedOver   bool             `json:"failed_over,omitempty"`
	Acknowledged time.Duration    `json:"acknowledged,omitempty"`
}

type emergencyIntake struct {
	AML           bool           `json:",omitempty"`
	Concatenation *int           `json:",omitempty"`
	BounceBack    *messageRecord `json:",omitempty"`
}

func (d *DB) emergencyEnabled() bool {
	return d.Schema() >= emergencySchema
}

const emergencyServiceColumns = `id, name, aml, deadline, bounce_back_enabled, bounce_back_text, bounce_back_sender,
	suspended_at, suspended_by, suspend_reason, created_at`

func scanEmergencyService(row rowScanner) (EmergencyService, error) {
	var (
		s         EmergencyService
		deadline  int64
		suspended sql.Null[int64]
		by        string
		reason    string
		created   int64
	)

	if err := row.Scan(&s.ID, &s.Name, &s.AML, &deadline, &s.BounceBack.Enabled, &s.BounceBack.Text,
		&s.BounceBack.Sender, &suspended, &by, &reason, &created); err != nil {
		return EmergencyService{}, err
	}

	s.Deadline = time.Duration(deadline)
	s.CreatedAt = time.Unix(0, created).UTC()

	if suspended.Valid {
		s.Suspension = &Suspension{At: time.Unix(0, suspended.V).UTC(), By: by, Reason: reason}
	}

	return s, nil
}

func loadEmergencyDetails(ctx context.Context, q querier, s *EmergencyService) error {
	rows, err := q.QueryContext(ctx, `SELECT number FROM emergency_numbers WHERE service_id = ? ORDER BY number`, s.ID)
	if err != nil {
		return err
	}

	s.Numbers = []string{}

	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			_ = rows.Close()
			return err
		}

		s.Numbers = append(s.Numbers, n)
	}

	if err := rows.Close(); err != nil {
		return err
	}

	rows, err = q.QueryContext(ctx, `SELECT esme_id FROM emergency_esmes WHERE service_id = ? ORDER BY position`, s.ID)
	if err != nil {
		return err
	}

	defer func() { _ = rows.Close() }()

	s.ESMEs = []int64{}

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}

		s.ESMEs = append(s.ESMEs, id)
	}

	return rows.Err()
}

func getEmergencyService(ctx context.Context, q querier, id int64) (EmergencyService, error) {
	s, err := scanEmergencyService(q.QueryRowContext(ctx, `SELECT `+emergencyServiceColumns+`
		FROM emergency_services WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return EmergencyService{}, ErrNotFound
	}

	if err != nil {
		return EmergencyService{}, err
	}

	if err := loadEmergencyDetails(ctx, q, &s); err != nil {
		return EmergencyService{}, err
	}

	return s, nil
}

func (d *DB) GetEmergencyService(ctx context.Context, id int64) (_ EmergencyService, err error) {
	defer d.observe(&err)()

	if !d.emergencyEnabled() {
		return EmergencyService{}, ErrNotFound
	}

	s, err := getEmergencyService(ctx, d.reader(), id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return EmergencyService{}, fmt.Errorf("get emergency service: %w", err)
	}

	return s, err
}

func (d *DB) ListEmergencyServices(ctx context.Context) (_ []EmergencyService, err error) {
	defer d.observe(&err)()

	out := []EmergencyService{}

	if !d.emergencyEnabled() {
		return out, nil
	}

	rows, err := d.reader().QueryContext(ctx, `SELECT `+emergencyServiceColumns+` FROM emergency_services ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list emergency services: %w", err)
	}

	for rows.Next() {
		s, err := scanEmergencyService(rows)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("list emergency services: %w", err)
		}

		out = append(out, s)
	}

	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("list emergency services: %w", err)
	}

	for i := range out {
		if err := loadEmergencyDetails(ctx, d.reader(), &out[i]); err != nil {
			return nil, fmt.Errorf("list emergency services: %w", err)
		}
	}

	return out, nil
}

func (d *DB) CreateEmergencyService(ctx context.Context, s EmergencyService) (_ int64, err error) {
	defer d.observe(&err)()

	id, err := submit[int64](ctx, d, cmdCreateEmergencyService, s)
	if err != nil {
		return 0, fmt.Errorf("create emergency service: %w", err)
	}

	return id, nil
}

func applyCreateEmergencyService(a *applyCtx, s EmergencyService) (int64, error) {
	res, err := a.tx.ExecContext(a.ctx, `INSERT INTO emergency_services (name, aml, deadline, bounce_back_enabled,
		bounce_back_text, bounce_back_sender, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, s.Name, s.AML,
		int64(s.Deadline), s.BounceBack.Enabled, s.BounceBack.Text, s.BounceBack.Sender, s.CreatedAt.UTC().UnixNano())
	if isUnique(err) {
		return 0, ErrAlreadyExists
	}

	if isConstraint(err) {
		return 0, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	if err != nil {
		return 0, err
	}

	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}

	if err := insertEmergencyDetails(a, id, s); err != nil {
		return 0, err
	}

	a.events.Settings = true

	return id, nil
}

func (d *DB) UpdateEmergencyService(ctx context.Context, s EmergencyService) (err error) {
	defer d.observe(&err)()

	if _, err := submit[struct{}](ctx, d, cmdUpdateEmergencyService, s); err != nil {
		return fmt.Errorf("update emergency service: %w", err)
	}

	return nil
}

func applyUpdateEmergencyService(a *applyCtx, s EmergencyService) (struct{}, error) {
	res, err := a.tx.ExecContext(a.ctx, `UPDATE emergency_services SET name = ?, aml = ?, deadline = ?,
		bounce_back_enabled = ?, bounce_back_text = ?, bounce_back_sender = ? WHERE id = ?`, s.Name, s.AML,
		int64(s.Deadline), s.BounceBack.Enabled, s.BounceBack.Text, s.BounceBack.Sender, s.ID)
	if isUnique(err) {
		return struct{}{}, ErrAlreadyExists
	}

	if isConstraint(err) {
		return struct{}{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	if err != nil {
		return struct{}{}, err
	}

	if n, err := res.RowsAffected(); err != nil {
		return struct{}{}, err
	} else if n == 0 {
		return struct{}{}, ErrNotFound
	}

	for _, table := range []string{"emergency_numbers", "emergency_esmes"} {
		if _, err := a.tx.ExecContext(a.ctx, `DELETE FROM `+table+` WHERE service_id = ?`, s.ID); err != nil {
			return struct{}{}, err
		}
	}

	if err := insertEmergencyDetails(a, s.ID, s); err != nil {
		return struct{}{}, err
	}

	a.events.Settings = true

	return struct{}{}, nil
}

func insertEmergencyDetails(a *applyCtx, id int64, s EmergencyService) error {
	if len(s.Numbers) == 0 || len(s.Numbers) > maxEmergencyNumbers {
		return fmt.Errorf("%w: an emergency service has 1 to %d numbers", ErrInvalid, maxEmergencyNumbers)
	}

	if len(s.ESMEs) > maxEmergencyESMEs {
		return fmt.Errorf("%w: an emergency service has at most %d ESMEs", ErrInvalid, maxEmergencyESMEs)
	}

	for _, n := range s.Numbers {
		var taken bool

		if err := a.tx.QueryRowContext(a.ctx, `SELECT EXISTS (SELECT 1 FROM esme_routes WHERE substr(low, 1, 1) != '+'
			AND length(low) = length(?1) AND ?1 BETWEEN low AND high)`, n).Scan(&taken); err != nil {
			return err
		}

		if taken {
			return fmt.Errorf("%w: %s is in an ESME route", ErrRouteOverlap, n)
		}

		if _, err := a.tx.ExecContext(a.ctx, `INSERT INTO emergency_numbers (number, aml, service_id) VALUES (?, ?, ?)`, n, s.AML,
			id); err != nil {
			if isUnique(err) {
				return fmt.Errorf("%w: %s belongs to another emergency service of the same AML setting", ErrAlreadyExists, n)
			}

			if isConstraint(err) {
				return fmt.Errorf("%w: %q is not a number of 1 to 20 digits", ErrInvalid, n)
			}

			return err
		}
	}

	for i, esmeID := range s.ESMEs {
		if _, err := a.tx.ExecContext(a.ctx, `INSERT INTO emergency_esmes (service_id, position, esme_id)
			VALUES (?, ?, ?)`, id, i, esmeID); err != nil {
			if isUnique(err) {
				return fmt.Errorf("%w: ESME %d is listed twice", ErrInvalid, esmeID)
			}

			if isConstraint(err) {
				return fmt.Errorf("ESME %d: %w", esmeID, ErrNotFound)
			}

			return err
		}
	}

	return nil
}

func (d *DB) DeleteEmergencyService(ctx context.Context, id int64) (err error) {
	defer d.observe(&err)()

	if _, err := submit[struct{}](ctx, d, cmdDeleteEmergencyService, id); err != nil {
		return fmt.Errorf("delete emergency service: %w", err)
	}

	return nil
}

func applyDeleteEmergencyService(a *applyCtx, id int64) (struct{}, error) {
	var open bool

	if err := a.tx.QueryRowContext(a.ctx, `SELECT EXISTS (SELECT 1 FROM esme_deliveries
		WHERE emergency_service_id = ? AND result IS NULL)`, id).Scan(&open); err != nil {
		return struct{}{}, err
	}

	if open {
		return struct{}{}, fmt.Errorf("%w: the service has emergency texts in delivery", ErrInUse)
	}

	res, err := a.tx.ExecContext(a.ctx, `DELETE FROM emergency_services WHERE id = ?`, id)
	if err != nil {
		return struct{}{}, err
	}

	if n, err := res.RowsAffected(); err != nil {
		return struct{}{}, err
	} else if n == 0 {
		return struct{}{}, ErrNotFound
	}

	a.events.Settings = true

	return struct{}{}, nil
}

type suspendEmergencyService struct {
	ID      int64     `json:"id"`
	Suspend bool      `json:"suspend"`
	At      time.Time `json:"at"`
	By      string    `json:"by"`
	Reason  string    `json:"reason"`
}

// 47 CFR 9.10(q)(6)
func (d *DB) SuspendEmergencyService(ctx context.Context, id int64, by, reason string, at time.Time) (err error) {
	defer d.observe(&err)()

	if _, err := submit[struct{}](ctx, d, cmdSuspendEmergencyService, suspendEmergencyService{
		ID: id, Suspend: true, At: at, By: by, Reason: reason,
	}); err != nil {
		return fmt.Errorf("suspend emergency service: %w", err)
	}

	return nil
}

func (d *DB) ResumeEmergencyService(ctx context.Context, id int64) (err error) {
	defer d.observe(&err)()

	if _, err := submit[struct{}](ctx, d, cmdSuspendEmergencyService, suspendEmergencyService{ID: id}); err != nil {
		return fmt.Errorf("resume emergency service: %w", err)
	}

	return nil
}

func applySuspendEmergencyService(a *applyCtx, p suspendEmergencyService) (struct{}, error) {
	var (
		res sql.Result
		err error
	)

	if p.Suspend {
		res, err = a.tx.ExecContext(a.ctx, `UPDATE emergency_services SET suspended_at = ?, suspended_by = ?,
			suspend_reason = ? WHERE id = ?`, p.At.UTC().UnixNano(), p.By, p.Reason, p.ID)
	} else {
		res, err = a.tx.ExecContext(a.ctx, `UPDATE emergency_services SET suspended_at = NULL, suspended_by = '',
			suspend_reason = '' WHERE id = ?`, p.ID)
	}

	if err != nil {
		return struct{}{}, err
	}

	if n, err := res.RowsAffected(); err != nil {
		return struct{}{}, err
	} else if n == 0 {
		return struct{}{}, ErrNotFound
	}

	a.events.Settings = true

	return struct{}{}, nil
}

func (d *DB) EmergencyServicesUsing(ctx context.Context, esmeID int64) (_ []string, err error) {
	defer d.observe(&err)()

	out := []string{}

	if !d.emergencyEnabled() {
		return out, nil
	}

	rows, err := d.reader().QueryContext(ctx, `SELECT s.name FROM emergency_esmes t
		JOIN emergency_services s ON s.id = t.service_id WHERE t.esme_id = ? ORDER BY s.name`, esmeID)
	if err != nil {
		return nil, fmt.Errorf("emergency services of an ESME: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("emergency services of an ESME: %w", err)
		}

		out = append(out, name)
	}

	return out, rows.Err()
}

func (d *DB) IsEmergencyNumber(ctx context.Context, number string) (_ bool, err error) {
	defer d.observe(&err)()

	if !d.emergencyEnabled() || number == "" {
		return false, nil
	}

	var found bool

	if err := d.reader().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM emergency_numbers WHERE number = ?)`,
		number).Scan(&found); err != nil {
		return false, fmt.Errorf("emergency number: %w", err)
	}

	return found, nil
}

func emergencyNumberIn(a *applyCtx, low, high string) (string, error) {
	var number sql.Null[string]

	err := a.tx.QueryRowContext(a.ctx, `SELECT MIN(number) FROM emergency_numbers WHERE length(number) = length(?1)
		AND number BETWEEN ?1 AND ?2`, low, high).Scan(&number)

	return number.V, err
}

type emergencyMatch struct {
	service EmergencyService
	number  string
}

// ETSI TS 103 625 clause 6.1.1
const emergencyServiceQuery = `SELECT service_id FROM emergency_numbers WHERE number = ?1
	AND aml = (SELECT MAX(aml) FROM emergency_numbers WHERE number = ?1 AND aml <= ?2)`

func emergencyServiceFor(a *applyCtx, number string, aml bool) (*emergencyMatch, error) {
	if number == "" {
		return nil, nil
	}

	var id int64

	err := a.tx.QueryRowContext(a.ctx, emergencyServiceQuery, number, aml).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	s, err := getEmergencyService(a.ctx, a.tx, id)
	if err != nil {
		return nil, err
	}

	return &emergencyMatch{service: s, number: number}, nil
}

func isEmergencyESME(a *applyCtx, esmeID int64) (bool, error) {
	var found bool

	err := a.tx.QueryRowContext(a.ctx, `SELECT EXISTS (SELECT 1 FROM emergency_esmes WHERE esme_id = ?)`, esmeID).
		Scan(&found)

	return found, err
}

// TS 23.040 clause 9.2.3.24.1
// TS 23.040 clause 9.2.3.24.8
func concatenationOf(b []byte) *int {
	submit, err := tpdu.DecodeSubmit(b)
	if err != nil {
		return nil
	}

	content, err := submit.Content()
	if err != nil || content.Concatenation == nil {
		return nil
	}

	ref := int(content.Concatenation.Reference)

	return &ref
}

func (d *DB) prepareEmergency(ctx context.Context, r *messageRecord) error {
	if r.Origin != OriginMobile || !d.emergencyEnabled() {
		return nil
	}

	number := dialledNumber(r.Recipient)
	if number == "" {
		return nil
	}

	aml := tpdu.IsAML(r.TPDU)

	var id int64

	err := d.reader().QueryRowContext(ctx, emergencyServiceQuery, number, aml).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return err
	}

	intake := &emergencyIntake{AML: aml, Concatenation: concatenationOf(r.TPDU)}

	if !aml {
		bounce, err := d.bounceBack(ctx, id, r.Originator.Digits, r.SubmittedAt)
		if err != nil {
			return err
		}

		intake.BounceBack = bounce
	}

	r.EmergencyIntake = intake

	return nil
}

// TS 23.040 clause 9.1.2.5
func senderAddress(sender string) Address {
	for i := range len(sender) {
		if sender[i] < '0' || sender[i] > '9' {
			return Address{Digits: sender, TypeOfNumber: tpdu.TypeOfNumberAlphanumeric}
		}
	}

	return Address{Digits: sender, TypeOfNumber: tonUnknown, NumberingPlan: tpdu.NumberingPlanISDN}
}

func (d *DB) bounceBack(ctx context.Context, serviceID int64, msisdn string, at time.Time) (*messageRecord, error) {
	var (
		enabled      bool
		text, sender string
		validity     int64
	)

	err := d.reader().QueryRowContext(ctx, `SELECT s.bounce_back_enabled, s.bounce_back_text, s.bounce_back_sender,
		dl.default_validity FROM emergency_services s, delivery dl WHERE s.id = ? AND dl.id = 1`, serviceID).
		Scan(&enabled, &text, &sender, &validity)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !enabled {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	parts, _, err := tpdu.EncodeText(text, 0)
	if err != nil || len(parts) != 1 {
		return nil, fmt.Errorf("%w: the bounce-back text does not fit one short message", ErrInvalid)
	}

	p := parts[0]

	b, err := tpdu.Submit{
		Destination: tpdu.Address{
			TypeOfNumber: tpdu.TypeOfNumberInternational, NumberingPlan: tpdu.NumberingPlanISDN, Digits: msisdn,
		},
		UserDataHeader:   p.UserDataHeader,
		DataCodingScheme: p.DataCodingScheme,
		UserDataLength:   p.UserDataLength,
		UserData:         p.UserData,
	}.Encode()
	if err != nil {
		return nil, fmt.Errorf("encode the bounce-back: %w", err)
	}

	r := messageRecord{
		NewMessage: NewMessage{
			Originator:  senderAddress(sender),
			Recipient:   Address{Digits: msisdn, TypeOfNumber: tpdu.TypeOfNumberInternational, NumberingPlan: tpdu.NumberingPlanISDN},
			MSISDN:      msisdn,
			Origin:      OriginAPI,
			TPDU:        b,
			SubmittedAt: at,
			ExpiresAt:   at.Add(time.Duration(validity)),
			TraceParent: "",
		},
		Priority: true,
	}

	if err := d.sealMessage(&r); err != nil {
		return nil, err
	}

	return &r, nil
}

type emergencyESME struct {
	position int
	esmeID   int64
	systemID string
	bound    bool
}

func emergencyESMEs(a *applyCtx, serviceID int64) ([]emergencyESME, error) {
	rows, err := a.tx.QueryContext(a.ctx, `SELECT t.position, t.esme_id, e.system_id, EXISTS (SELECT 1 FROM smpp_sessions s
		WHERE s.esme_id = t.esme_id AND s.bind_type IN ('receiver', 'transceiver'))
		FROM emergency_esmes t JOIN esmes e ON e.id = t.esme_id WHERE t.service_id = ? ORDER BY t.position`, serviceID)
	if err != nil {
		return nil, err
	}

	defer func() { _ = rows.Close() }()

	var out []emergencyESME

	for rows.Next() {
		var t emergencyESME
		if err := rows.Scan(&t.position, &t.esmeID, &t.systemID, &t.bound); err != nil {
			return nil, err
		}

		out = append(out, t)
	}

	return out, rows.Err()
}

func nextBoundESME(esmes []emergencyESME, after int) *emergencyESME {
	for i := range esmes {
		if esmes[i].position > after && esmes[i].bound {
			return &esmes[i]
		}
	}

	return nil
}

func createEmergency(a *applyCtx, record messageRecord, match emergencyMatch) (int64, error) {
	ctx, tx, m, s := a.ctx, a.tx, record.NewMessage, match.service

	if m.RejectDuplicates {
		duplicate, err := isDuplicate(ctx, tx, m)
		if err != nil {
			return 0, err
		}

		if duplicate {
			return 0, ErrDuplicate
		}
	}

	id, err := insertMessage(a, record, true)
	if err != nil {
		return 0, err
	}

	intake := record.EmergencyIntake
	if intake == nil {
		intake = &emergencyIntake{}
	}

	if intake.AML {
		intake.BounceBack = nil
	}

	var concatenation sql.Null[int]
	if intake.Concatenation != nil {
		concatenation = sql.Null[int]{V: *intake.Concatenation, Valid: true}
	}

	at := m.SubmittedAt.UTC().UnixNano()

	if _, err := tx.ExecContext(ctx, `INSERT INTO emergency_texts (message_id, service_id, service_name, aml, imsi,
		originator, number, received_at, concatenation) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, s.ID, s.Name, intake.AML, m.IMSI,
		m.Originator.Digits, match.number, at, concatenation); err != nil {
		return 0, err
	}

	if s.Suspension != nil {
		_, err := closeEmergency(a, id, 0, ReasonSuspended, m.SubmittedAt, intake.BounceBack)
		return id, err
	}

	esmes, err := emergencyESMEs(a, s.ID)
	if err != nil {
		return 0, err
	}

	t := nextBoundESME(esmes, -1)
	if t == nil {
		_, err := closeEmergency(a, id, 0, ReasonNoESME, m.SubmittedAt, intake.BounceBack)
		return id, err
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO esme_deliveries (message_id, esme_id, route, expires_at,
		next_attempt_at, attempts, emergency_service_id, esme_position) VALUES (?, ?, ?, ?, ?, 0, ?, ?)`, id, t.esmeID,
		match.number, m.SubmittedAt.Add(s.Deadline).UTC().UnixNano(), at, s.ID, t.position); err != nil {
		return 0, err
	}

	if _, err := tx.ExecContext(ctx, `UPDATE emergency_texts SET esme = ? WHERE message_id = ?`, t.systemID,
		id); err != nil {
		return 0, err
	}

	if err := insertAttempts(a, []DeliveryAttempt{{
		MessageID: id, StartedAt: m.SubmittedAt, CompletedAt: m.SubmittedAt,
		Step: StepRouting, Node: t.systemID, Outcome: "delegated_to_emergency_esme",
	}}); err != nil {
		return 0, err
	}

	a.events.Notifications = true

	return id, nil
}

func closeEmergency(a *applyCtx, messageID, deliveryID int64, reason EmergencyReason, at time.Time,
	bounce *messageRecord,
) (EmergencyResult, error) {
	ctx, tx := a.ctx, a.tx

	var (
		originator, number, name string
		concatenation            sql.Null[int]
		aml                      bool
	)

	if err := tx.QueryRowContext(ctx, `SELECT originator, number, concatenation, service_name, aml FROM emergency_texts
		WHERE message_id = ? AND outcome IS NULL`, messageID).Scan(&originator, &number, &concatenation, &name,
		&aml); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return EmergencyResult{}, ErrNotFound
		}

		return EmergencyResult{}, err
	}

	if deliveryID != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE esme_deliveries SET result = ?, claimed_by = NULL WHERE id = ?`,
			NotificationRejected, deliveryID); err != nil {
			return EmergencyResult{}, err
		}
	}

	if aml {
		bounce = nil
	}

	var bounceID sql.Null[int64]

	if bounce != nil && bounce.MSISDN == originator {
		send := true

		if concatenation.Valid {
			if err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM emergency_texts WHERE originator = ?
				AND number = ? AND concatenation = ? AND bounce_back_message_id IS NOT NULL AND received_at >= ?)`,
				originator, number, concatenation.V, at.Add(-bounceBackDedupe).UTC().UnixNano()).Scan(&send); err != nil {
				return EmergencyResult{}, err
			}
		}

		if send {
			id, err := insertMessage(a, *bounce, false)
			if err != nil {
				return EmergencyResult{}, err
			}

			bounceID = sql.Null[int64]{V: id, Valid: true}
			a.events.Messages = true
		}
	}

	outcome := EmergencyFailed
	if bounceID.Valid || bounce != nil && bounce.MSISDN == originator {
		outcome = EmergencyBounced
	}

	if _, err := tx.ExecContext(ctx, `UPDATE emergency_texts SET outcome = ?, reason = ?, closed_at = ?,
		bounce_back_message_id = ? WHERE message_id = ?`, outcome, reason, at.UTC().UnixNano(), bounceID,
		messageID); err != nil {
		return EmergencyResult{}, err
	}

	if _, err := finishDelegated(a, messageID, emergencyAttemptNode, StatusFailed, tpdu.StatusConnectionRejected,
		"emergency_"+string(reason), at, ""); err != nil {
		return EmergencyResult{}, err
	}

	return EmergencyResult{MessageID: messageID, Service: name, Outcome: outcome, Reason: reason}, nil
}

func acknowledgeEmergency(a *applyCtx, messageID, esmeID int64, at time.Time) (EmergencyResult, error) {
	var (
		name     string
		received int64
		systemID string
	)

	err := a.tx.QueryRowContext(a.ctx, `SELECT t.service_name, t.received_at, COALESCE(e.system_id, t.esme) FROM emergency_texts t
		LEFT JOIN esmes e ON e.id = ? WHERE t.message_id = ? AND t.outcome IS NULL`, esmeID, messageID).
		Scan(&name, &received, &systemID)
	if errors.Is(err, sql.ErrNoRows) {
		return EmergencyResult{}, nil
	}

	if err != nil {
		return EmergencyResult{}, err
	}

	stamp := at.UTC().UnixNano()

	if _, err := a.tx.ExecContext(a.ctx, `UPDATE emergency_texts SET outcome = ?, acknowledged_at = ?, closed_at = ?,
		esme = ? WHERE message_id = ?`, EmergencyDelivered, stamp, stamp, systemID, messageID); err != nil {
		return EmergencyResult{}, err
	}

	return EmergencyResult{
		MessageID: messageID, Service: name, Outcome: EmergencyDelivered,
		Acknowledged: time.Duration(stamp - received),
	}, nil
}

type openEmergency struct {
	id        int64
	messageID int64
	serviceID int64
	position  int
	expiresAt int64
	claimed   bool
}

func openEmergencyDelivery(a *applyCtx, id int64) (*openEmergency, error) {
	var (
		e       openEmergency
		claimed sql.Null[string]
	)

	err := a.tx.QueryRowContext(a.ctx, `SELECT id, message_id, emergency_service_id, esme_position, expires_at,
		claimed_by FROM esme_deliveries WHERE id = ? AND result IS NULL AND emergency_service_id IS NOT NULL`, id).
		Scan(&e.id, &e.messageID, &e.serviceID, &e.position, &e.expiresAt, &claimed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	e.claimed = claimed.Valid

	return &e, nil
}

func advanceEmergency(a *applyCtx, e openEmergency, at time.Time, reason EmergencyReason, bounce *messageRecord) (
	EmergencyResult, error,
) {
	if at.UTC().UnixNano() >= e.expiresAt {
		return closeEmergency(a, e.messageID, e.id, ReasonTimeout, at, bounce)
	}

	esmes, err := emergencyESMEs(a, e.serviceID)
	if err != nil {
		return EmergencyResult{}, err
	}

	t := nextBoundESME(esmes, e.position)
	if t == nil {
		return closeEmergency(a, e.messageID, e.id, reason, at, bounce)
	}

	if _, err := a.tx.ExecContext(a.ctx, `UPDATE esme_deliveries SET esme_id = ?, esme_position = ?, attempts = 0,
		next_attempt_at = ?, claimed_by = NULL WHERE id = ?`, t.esmeID, t.position, at.UTC().UnixNano(), e.id); err != nil {
		return EmergencyResult{}, err
	}

	var name string

	if err := a.tx.QueryRowContext(a.ctx, `UPDATE emergency_texts SET esme = ?, failovers = failovers + 1
		WHERE message_id = ? RETURNING service_name`, t.systemID, e.messageID).Scan(&name); err != nil {
		return EmergencyResult{}, err
	}

	if err := insertAttempts(a, []DeliveryAttempt{{
		MessageID: e.messageID, StartedAt: at, CompletedAt: at,
		Step: StepRouting, Node: t.systemID, Outcome: "emergency_failover",
	}}); err != nil {
		return EmergencyResult{}, err
	}

	a.events.Notifications = true

	return EmergencyResult{MessageID: e.messageID, Service: name, FailedOver: true}, nil
}

type failoverEmergency struct {
	ID         int64          `json:"id"`
	Position   int            `json:"position"`
	At         time.Time      `json:"at"`
	BounceBack *messageRecord `json:"bounce_back,omitempty"`
}

func (d *DB) FailoverEmergency(ctx context.Context, id int64, position int, at time.Time) (_ EmergencyResult,
	err error,
) {
	defer d.observe(&err)()

	bounce, err := d.bounceBackForDelivery(ctx, id, at)
	if err != nil {
		return EmergencyResult{}, err
	}

	r, err := submit[EmergencyResult](ctx, d, cmdFailoverEmergency, failoverEmergency{
		ID: id, Position: position, At: at, BounceBack: bounce,
	})
	if err != nil {
		return EmergencyResult{}, fmt.Errorf("fail over an emergency text: %w", err)
	}

	d.metrics.emergency(r)

	return r, nil
}

func applyFailoverEmergency(a *applyCtx, p failoverEmergency) (EmergencyResult, error) {
	e, err := openEmergencyDelivery(a, p.ID)
	if err != nil || e == nil || e.position != p.Position {
		return EmergencyResult{}, err
	}

	return advanceEmergency(a, *e, p.At, ReasonRefused, p.BounceBack)
}

func (d *DB) bounceBackForDelivery(ctx context.Context, id int64, at time.Time) (*messageRecord, error) {
	var (
		serviceID int64
		msisdn    string
	)

	err := d.reader().QueryRowContext(ctx, `SELECT d.emergency_service_id, m.originator FROM esme_deliveries d
		JOIN messages m ON m.id = d.message_id JOIN emergency_texts t ON t.message_id = d.message_id
		WHERE d.id = ? AND d.emergency_service_id IS NOT NULL AND t.aml = 0`, id).
		Scan(&serviceID, &msisdn)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	return d.bounceBack(ctx, serviceID, msisdn, at)
}

type sweepItem struct {
	ID         int64          `json:"id"`
	BounceBack *messageRecord `json:"bounce_back,omitempty"`
}

type sweepEmergencies struct {
	Now   time.Time   `json:"now"`
	Items []sweepItem `json:"items"`
}

func (d *DB) SweepEmergencies(ctx context.Context, now time.Time) (_ []EmergencyResult, err error) {
	defer d.observe(&err)()

	if !d.emergencyEnabled() {
		return nil, nil
	}

	rows, err := d.reader().QueryContext(ctx, `SELECT d.id FROM esme_deliveries d
		WHERE d.result IS NULL AND d.emergency_service_id IS NOT NULL AND (d.expires_at <= ?
		OR d.claimed_by IS NULL AND NOT EXISTS (SELECT 1 FROM smpp_sessions s WHERE s.esme_id = d.esme_id
		AND s.bind_type IN ('receiver', 'transceiver'))) ORDER BY d.id`, now.UTC().UnixNano())
	if err != nil {
		return nil, fmt.Errorf("sweep emergency texts: %w", err)
	}

	var ids []int64

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("sweep emergency texts: %w", err)
		}

		ids = append(ids, id)
	}

	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("sweep emergency texts: %w", err)
	}

	if len(ids) == 0 {
		return nil, nil
	}

	items := make([]sweepItem, 0, len(ids))

	for _, id := range ids {
		bounce, err := d.bounceBackForDelivery(ctx, id, now)
		if err != nil {
			return nil, err
		}

		items = append(items, sweepItem{ID: id, BounceBack: bounce})
	}

	results, err := submit[[]EmergencyResult](ctx, d, cmdSweepEmergencies, sweepEmergencies{Now: now, Items: items})
	if err != nil {
		return nil, fmt.Errorf("sweep emergency texts: %w", err)
	}

	for _, r := range results {
		d.metrics.emergency(r)
	}

	return results, nil
}

func applySweepEmergencies(a *applyCtx, p sweepEmergencies) ([]EmergencyResult, error) {
	var out []EmergencyResult

	now := p.Now.UTC().UnixNano()

	for _, item := range p.Items {
		e, err := openEmergencyDelivery(a, item.ID)
		if err != nil {
			return nil, err
		}

		if e == nil {
			continue
		}

		if e.expiresAt <= now {
			r, err := closeEmergency(a, e.messageID, e.id, ReasonTimeout, p.Now, item.BounceBack)
			if err != nil {
				return nil, err
			}

			out = append(out, r)

			continue
		}

		if e.claimed {
			continue
		}

		var esmeID int64
		if err := a.tx.QueryRowContext(a.ctx, `SELECT esme_id FROM esme_deliveries WHERE id = ?`, e.id).
			Scan(&esmeID); err != nil {
			return nil, err
		}

		esmes, err := emergencyESMEs(a, e.serviceID)
		if err != nil {
			return nil, err
		}

		bound := slices.ContainsFunc(esmes, func(t emergencyESME) bool {
			return t.position == e.position && t.esmeID == esmeID && t.bound
		})
		if bound {
			continue
		}

		r, err := advanceEmergency(a, *e, p.Now, ReasonNoESME, item.BounceBack)
		if err != nil {
			return nil, err
		}

		out = append(out, r)
	}

	return out, nil
}

const emergencyTextColumns = `id, message_id, service_id, service_name, aml, imsi, originator, number, received_at, esme,
	failovers, acknowledged_at, closed_at, outcome, reason, bounce_back_message_id`

func scanEmergencyText(row rowScanner) (EmergencyText, error) {
	var (
		t                    EmergencyText
		serviceID, bounceID  sql.Null[int64]
		received             int64
		acknowledged, closed sql.Null[int64]
		outcome, reason      sql.Null[string]
	)

	if err := row.Scan(&t.ID, &t.MessageID, &serviceID, &t.ServiceName, &t.AML, &t.IMSI, &t.Originator, &t.Number, &received,
		&t.ESME, &t.Failovers, &acknowledged, &closed, &outcome, &reason, &bounceID); err != nil {
		return EmergencyText{}, err
	}

	t.ServiceID, t.BounceBackMessageID = serviceID.V, bounceID.V
	t.ReceivedAt = time.Unix(0, received).UTC()
	t.Outcome, t.Reason = EmergencyOutcome(outcome.V), EmergencyReason(reason.V)

	if acknowledged.Valid {
		t.AcknowledgedAt = time.Unix(0, acknowledged.V).UTC()
	}

	if closed.Valid {
		t.ClosedAt = time.Unix(0, closed.V).UTC()
	}

	return t, nil
}

type EmergencyTextFilter struct {
	ServiceID  int64
	Outcome    EmergencyOutcome
	Originator string
	Start, End time.Time
}

func (f EmergencyTextFilter) where() (string, []any) {
	var (
		clauses []string
		args    []any
	)

	if f.ServiceID != 0 {
		clauses, args = append(clauses, "service_id = ?"), append(args, f.ServiceID)
	}

	switch f.Outcome {
	case "":
	case "pending":
		clauses = append(clauses, "outcome IS NULL")
	default:
		clauses, args = append(clauses, "outcome = ?"), append(args, f.Outcome)
	}

	if f.Originator != "" {
		clauses, args = append(clauses, "originator = ?"), append(args, f.Originator)
	}

	if !f.Start.IsZero() {
		clauses, args = append(clauses, "received_at >= ?"), append(args, f.Start.UTC().UnixNano())
	}

	if !f.End.IsZero() {
		clauses, args = append(clauses, "received_at < ?"), append(args, f.End.UTC().UnixNano())
	}

	if len(clauses) == 0 {
		return "", nil
	}

	return " WHERE " + strings.Join(clauses, " AND "), args
}

func (d *DB) ListEmergencyTexts(ctx context.Context, f EmergencyTextFilter, before int64, limit int) (
	_ []EmergencyText, err error,
) {
	defer d.observe(&err)()

	out := []EmergencyText{}

	if !d.emergencyEnabled() {
		return out, nil
	}

	where, args := f.where()

	if before > 0 {
		if where == "" {
			where = " WHERE id < ?"
		} else {
			where += " AND id < ?"
		}

		args = append(args, before)
	}

	if limit <= 0 {
		limit = -1
	}

	rows, err := d.reader().QueryContext(ctx, `SELECT `+emergencyTextColumns+` FROM emergency_texts`+where+
		` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list emergency texts: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		t, err := scanEmergencyText(rows)
		if err != nil {
			return nil, fmt.Errorf("list emergency texts: %w", err)
		}

		out = append(out, t)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list emergency texts: %w", err)
	}

	return out, nil
}

func (d *DB) GetEmergencyText(ctx context.Context, id int64) (_ EmergencyText, err error) {
	defer d.observe(&err)()

	if !d.emergencyEnabled() {
		return EmergencyText{}, ErrNotFound
	}

	t, err := scanEmergencyText(d.reader().QueryRowContext(ctx, `SELECT `+emergencyTextColumns+`
		FROM emergency_texts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return EmergencyText{}, ErrNotFound
	}

	if err != nil {
		return EmergencyText{}, fmt.Errorf("get emergency text: %w", err)
	}

	return t, nil
}

type EmergencyCount struct {
	ServiceName string
	Outcome     EmergencyOutcome
	Count       int
}

func (d *DB) CountEmergencyTexts(ctx context.Context, since time.Time) (_ []EmergencyCount, err error) {
	defer d.observe(&err)()

	out := []EmergencyCount{}

	if !d.emergencyEnabled() {
		return out, nil
	}

	rows, err := d.reader().QueryContext(ctx, `SELECT service_name, COALESCE(outcome, 'pending'), COUNT(*)
		FROM emergency_texts WHERE received_at >= ? GROUP BY service_name, outcome ORDER BY service_name, outcome`,
		since.UTC().UnixNano())
	if err != nil {
		return nil, fmt.Errorf("count emergency texts: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var c EmergencyCount
		if err := rows.Scan(&c.ServiceName, &c.Outcome, &c.Count); err != nil {
			return nil, fmt.Errorf("count emergency texts: %w", err)
		}

		out = append(out, c)
	}

	return out, rows.Err()
}

type EmergencyAvailability struct {
	ServiceID int64
	Name      string
	Suspended bool
	Available bool
}

func (d *DB) EmergencyAvailability(ctx context.Context) (_ []EmergencyAvailability, err error) {
	defer d.observe(&err)()

	out := []EmergencyAvailability{}

	if !d.emergencyEnabled() {
		return out, nil
	}

	rows, err := d.reader().QueryContext(ctx, `SELECT s.id, s.name, s.suspended_at IS NOT NULL,
		EXISTS (SELECT 1 FROM emergency_esmes t JOIN smpp_sessions ss ON ss.esme_id = t.esme_id
		WHERE t.service_id = s.id AND ss.bind_type IN ('receiver', 'transceiver'))
		FROM emergency_services s ORDER BY s.name`)
	if err != nil {
		return nil, fmt.Errorf("emergency availability: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var a EmergencyAvailability
		if err := rows.Scan(&a.ServiceID, &a.Name, &a.Suspended, &a.Available); err != nil {
			return nil, fmt.Errorf("emergency availability: %w", err)
		}

		a.Available = a.Available && !a.Suspended
		out = append(out, a)
	}

	return out, rows.Err()
}

type purgeEmergencyTexts struct {
	Before time.Time `json:"before"`
	Limit  int       `json:"max"`
}

func (d *DB) PurgeEmergencyTexts(ctx context.Context, before time.Time, limit int) (_ int, err error) {
	defer d.observe(&err)()

	if !d.emergencyEnabled() {
		return 0, nil
	}

	n, err := submit[int](ctx, d, cmdPurgeEmergencyTexts, purgeEmergencyTexts{Before: before, Limit: limit})
	if err != nil {
		return 0, fmt.Errorf("purge emergency texts: %w", err)
	}

	return n, nil
}

func applyPurgeEmergencyTexts(a *applyCtx, p purgeEmergencyTexts) (int, error) {
	res, err := a.tx.ExecContext(a.ctx, `DELETE FROM emergency_texts WHERE id IN (SELECT id FROM emergency_texts
		WHERE received_at < ? AND outcome IS NOT NULL ORDER BY id LIMIT ?)`, p.Before.UTC().UnixNano(), max(p.Limit, 1))
	if err != nil {
		return 0, err
	}

	n, err := res.RowsAffected()

	return int(n), err
}

func (d *DB) ReceivingESMEs(ctx context.Context) (_ map[int64]bool, err error) {
	defer d.observe(&err)()

	rows, err := d.reader().QueryContext(ctx, `SELECT DISTINCT esme_id FROM smpp_sessions
		WHERE bind_type IN ('receiver', 'transceiver')`)
	if err != nil {
		return nil, fmt.Errorf("receiving ESMEs: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := map[int64]bool{}

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("receiving ESMEs: %w", err)
		}

		out[id] = true
	}

	return out, rows.Err()
}
