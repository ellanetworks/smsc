package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ellanetworks/smsc/internal/encryption"
	"github.com/ellanetworks/smsc/internal/tpdu"
	"github.com/ellanetworks/smsc/internal/tracing"
)

type MessageStatus string

const (
	StatusPending   MessageStatus = "pending"
	StatusDelivered MessageStatus = "delivered"
	StatusFailed    MessageStatus = "failed"
	StatusExpired   MessageStatus = "expired"
	StatusReplaced  MessageStatus = "replaced"

	StatusDelegated MessageStatus = "delegated"
)

type MessageKind string

const (
	KindMessage      MessageKind = "message"
	KindStatusReport MessageKind = "status_report"
)

type MessageOrigin string

const (
	OriginMobile MessageOrigin = "mobile"
	OriginAPI    MessageOrigin = "api"
	OriginSMPP   MessageOrigin = "smpp"
)

var (
	ErrDuplicate  = errors.New("duplicate message")
	ErrNotPending = errors.New("message is no longer pending")
	ErrNoRoute    = errors.New("no route to the recipient")
	ErrMobileOTA  = errors.New("a phone may not send a short message for the device of a subscriber")
)

type Address struct {
	Digits        string
	TypeOfNumber  uint8
	NumberingPlan uint8
}

type Message struct {
	ID                  int64
	Kind                MessageKind
	ReportFor           int64
	ReportStatus        uint8
	Originator          Address
	Recipient           Address
	MSISDN              string
	Origin              MessageOrigin
	SubmittedBy         int64
	MessageReference    uint8
	ProtocolIdentifier  uint8
	TPDU                []byte
	Status              MessageStatus
	SingleShot          bool
	SubmittedAt         time.Time
	TimeStamp           time.Time
	ExpiresAt           time.Time
	NextAttemptAt       time.Time
	Retries             int
	UpdatedAt           time.Time
	TraceParent         string
	StatusReportRequest bool
	CipherID            []byte
	Priority            bool
}

type NewMessage struct {
	Originator         Address
	Recipient          Address
	MSISDN             string
	Origin             MessageOrigin
	SubmittedBy        int64
	MessageReference   uint8
	ProtocolIdentifier uint8
	RejectDuplicates   bool
	Replace            bool
	TPDU               []byte
	SingleShot         bool
	SubmittedAt        time.Time
	ExpiresAt          time.Time
	ReportReplaced     bool
	SMPP               *NewSMPPMessage
	TraceParent        string
	IMSI               string `json:",omitempty"`
}

// SMPP 3.4 section 2.11
type NewSMPPMessage struct {
	ESMEID               int64
	SourceNPI            uint8
	Receipt              uint8
	SIMAnswer            bool
	DataCoding           uint8
	UserMessageReference *uint16
}

// SMPP 3.4 section 5.2.17
const (
	ReceiptNone    uint8 = 0
	ReceiptFinal   uint8 = 1
	ReceiptFailure uint8 = 2
)

type NewStatusReport struct {
	Originator Address
	Status     uint8
	TPDU       []byte
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

func (d *DB) CreateMessage(ctx context.Context, m NewMessage) (int64, error) {
	ids, err := d.CreateMessages(ctx, []NewMessage{m})
	if err != nil {
		return 0, err
	}

	return ids[0], nil
}

type storeMessages struct {
	Messages []messageRecord
}

type messageRecord struct {
	NewMessage
	StatusReportRequest bool
	CipherID            []byte           `json:",omitempty"`
	Priority            bool             `json:",omitempty"`
	EmergencyIntake     *emergencyIntake `json:",omitempty"`
}

func recordOf(m NewMessage) messageRecord {
	return messageRecord{NewMessage: m, StatusReportRequest: m.Origin == OriginMobile && tpdu.RequestsStatusReport(m.TPDU)}
}

type storedMessages struct {
	IDs       []int64
	Replaced  int
	Emergency []EmergencyResult `json:",omitempty"`
}

func (d *DB) CreateMessages(ctx context.Context, messages []NewMessage) (_ []int64, err error) {
	defer d.observe(&err)()

	tp := tracing.TraceParent(ctx)
	records := make([]messageRecord, len(messages))

	for i, m := range messages {
		if m.TraceParent == "" {
			m.TraceParent = tp
		}

		records[i] = recordOf(m)
	}

	for i := range records {
		if err := d.prepareEmergency(ctx, &records[i]); err != nil {
			return nil, fmt.Errorf("create message: %w", err)
		}

		if err := d.sealMessage(&records[i]); err != nil {
			return nil, err
		}
	}

	r, replayed, err := submitReplay[storedMessages](ctx, d, cmdStoreMessages, storeMessages{Messages: records})
	if err != nil {
		if errors.Is(err, ErrDuplicate) || errors.Is(err, ErrEmergencyNumber) {
			return nil, err
		}

		return nil, fmt.Errorf("create message: %w", err)
	}

	if !replayed {
		for range r.Replaced {
			d.metrics.count([]completion{{KindMessage, StatusReplaced}})
		}

		for _, e := range r.Emergency {
			d.metrics.emergency(e)
		}
	}

	return r.IDs, nil
}

func applyStoreMessages(a *applyCtx, p storeMessages) (storedMessages, error) {
	var r storedMessages

	for _, m := range p.Messages {
		id, replaced, err := createMessage(a, m)
		if err != nil {
			return storedMessages{}, err
		}

		r.IDs = append(r.IDs, id)

		if a.schema >= emergencySchema {
			var e EmergencyResult

			err := a.tx.QueryRowContext(a.ctx, `SELECT service_name, COALESCE(outcome, ''), COALESCE(reason, '')
				FROM emergency_texts WHERE message_id = ?`, id).Scan(&e.Service, &e.Outcome, &e.Reason)
			if err == nil && e.Outcome != "" {
				r.Emergency = append(r.Emergency, e)
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return storedMessages{}, err
			}
		}

		if replaced {
			r.Replaced++
		}
	}

	a.events.Messages = true

	return r, nil
}

func createMessage(a *applyCtx, record messageRecord) (int64, bool, error) {
	ctx, tx, m := a.ctx, a.tx, record.NewMessage

	record.Priority = false

	if a.schema >= emergencySchema {
		number := dialledNumber(m.Recipient)

		if m.Origin == OriginMobile {
			match, err := emergencyServiceFor(a, number, record.EmergencyIntake != nil && record.EmergencyIntake.AML)
			if err != nil {
				return 0, false, err
			}

			if match != nil {
				id, err := createEmergency(a, record, *match)
				return id, false, err
			}
		} else {
			if number != "" {
				if found, err := emergencyNumberIn(a, number, number); err != nil {
					return 0, false, err
				} else if found != "" {
					return 0, false, fmt.Errorf("%w: %s", ErrEmergencyNumber, found)
				}
			}

			if m.Origin == OriginSMPP && m.SMPP != nil {
				listed, err := isEmergencyESME(a, m.SMPP.ESMEID)
				if err != nil {
					return 0, false, err
				}

				record.Priority = listed
			}
		}
	}

	route, err := routeOf(a, m)
	if err != nil {
		return 0, false, err
	}

	if route == nil && !ServedByHSS(m.Recipient.TypeOfNumber) {
		return 0, false, fmt.Errorf("%w: type of number %d", ErrNoRoute, m.Recipient.TypeOfNumber)
	}

	if route == nil && m.Origin == OriginMobile && a.schema >= mobileOTASchema && tpdu.IsOTA(m.ProtocolIdentifier) {
		return 0, false, ErrMobileOTA
	}

	if m.RejectDuplicates {
		duplicate, err := isDuplicate(ctx, tx, m)
		if err != nil {
			return 0, false, err
		}

		if duplicate {
			return 0, false, ErrDuplicate
		}
	}

	var replaced bool

	if m.Replace {
		var err error
		if replaced, err = replacePending(a, m); err != nil {
			return 0, false, err
		}
	}

	id, err := insertMessage(a, record, route != nil)
	if err != nil {
		return 0, false, err
	}

	if r := m.SMPP; r != nil {
		var reference sql.Null[uint16]
		if r.UserMessageReference != nil {
			reference = sql.Null[uint16]{V: *r.UserMessageReference, Valid: true}
		}

		if _, err := tx.ExecContext(ctx, `INSERT INTO smpp_messages (message_id, esme_id, receipt, sim_answer, source_npi,
			data_coding, user_message_reference) VALUES (?, ?, ?, ?, ?, ?, ?)`, id, r.ESMEID, r.Receipt, r.SIMAnswer,
			r.SourceNPI, r.DataCoding, reference); err != nil {
			return 0, false, err
		}
	}

	if route != nil {
		if err := delegateMessage(a, id, m, *route); err != nil {
			return 0, false, err
		}
	}

	return id, replaced, nil
}

func delegateMessage(a *applyCtx, id int64, m NewMessage, r esmeRoute) error {
	if _, err := a.tx.ExecContext(a.ctx, `INSERT INTO esme_deliveries (message_id, esme_id, route, expires_at,
		next_attempt_at, attempts) VALUES (?, ?, ?, ?, ?, 0)`, id, r.esmeID, r.route, m.ExpiresAt.UTC().UnixNano(),
		m.SubmittedAt.UTC().UnixNano()); err != nil {
		return err
	}

	if err := insertAttempts(a, []DeliveryAttempt{{
		MessageID: id, StartedAt: m.SubmittedAt, CompletedAt: m.SubmittedAt,
		Step: StepRouting, Node: r.systemID, Outcome: "delegated_to_esme",
	}}); err != nil {
		return err
	}

	a.events.Notifications = true

	return nil
}

func due(ctx context.Context, tx *sql.Tx, msisdn string, at, expiresAt int64) (int64, error) {
	var held sql.Null[int64]

	err := tx.QueryRowContext(ctx, `SELECT held_until FROM recipients WHERE msisdn = ?`, msisdn).Scan(&held)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	next := at
	if held.Valid && held.V > at {
		next = held.V
	}

	return min(next, expiresAt), nil
}

// TS 23.040 clause 6.2
func stamp(ctx context.Context, tx *sql.Tx, msisdn string, at int64) (int64, error) {
	var last sql.Null[int64]

	err := tx.QueryRowContext(ctx, `SELECT last_time_stamp FROM recipients WHERE msisdn = ?`, msisdn).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	second := int64(time.Second)

	s := at - at%second
	if last.Valid && last.V >= s {
		s = last.V + second
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO recipients (msisdn, last_time_stamp, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (msisdn) DO UPDATE SET last_time_stamp = excluded.last_time_stamp, updated_at = excluded.updated_at`,
		msisdn, s, at)
	if err != nil {
		return 0, err
	}

	return s, nil
}

func insertMessage(a *applyCtx, record messageRecord, delegated bool) (int64, error) {
	ctx, tx, m := a.ctx, a.tx, record.NewMessage
	at, expiresAt := m.SubmittedAt.UTC().UnixNano(), m.ExpiresAt.UTC().UnixNano()

	status, next := StatusDelegated, expiresAt

	if !delegated {
		var err error

		status = StatusPending

		if next, err = due(ctx, tx, m.MSISDN, at, expiresAt); err != nil {
			return 0, err
		}

		if record.Priority {
			next = min(at, expiresAt)
		}
	}

	timeStamp, err := stamp(ctx, tx, m.MSISDN, at)
	if err != nil {
		return 0, err
	}

	if err := requireCipherID(record.CipherID, "a message"); err != nil {
		return 0, err
	}

	if m.TPDU == nil {
		return 0, fmt.Errorf("%w: a message is not encrypted", ErrInvalid)
	}

	if err := requireSealed(ctx, tx, m.TPDU); err != nil {
		return 0, err
	}

	res, err := tx.ExecContext(ctx, `INSERT INTO messages (kind, originator, originator_ton, originator_npi, recipient,
		recipient_ton, recipient_npi, msisdn, origin, submitted_by, message_reference, protocol_identifier, tpdu, status,
		single_shot, submitted_at, time_stamp, expires_at, next_attempt_at, retries, updated_at, traceparent,
		status_report_request, cipher_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`,
		KindMessage, m.Originator.Digits, m.Originator.TypeOfNumber, m.Originator.NumberingPlan,
		m.Recipient.Digits, m.Recipient.TypeOfNumber, m.Recipient.NumberingPlan, m.MSISDN, m.Origin,
		sql.Null[int64]{V: m.SubmittedBy, Valid: m.SubmittedBy != 0},
		m.MessageReference, m.ProtocolIdentifier, m.TPDU, status,
		m.SingleShot, at, timeStamp, expiresAt, next, at, nullableString(m.TraceParent), record.StatusReportRequest,
		record.CipherID)
	if err != nil {
		return 0, err
	}

	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}

	if a.schema >= emergencySchema && record.Priority {
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET priority = 1 WHERE id = ?`, id); err != nil {
			return 0, err
		}
	}

	return id, nil
}

func insertStatusReport(ctx context.Context, tx *sql.Tx, messageID int64, r NewStatusReport, traceparent string) error {
	var (
		recipient   Address
		reference   uint8
		submittedAt int64
	)

	err := tx.QueryRowContext(ctx,
		`SELECT originator, originator_ton, originator_npi, message_reference, submitted_at FROM messages
		WHERE id = ? AND kind = ? AND origin = ?`, messageID, KindMessage, OriginMobile).
		Scan(&recipient.Digits, &recipient.TypeOfNumber, &recipient.NumberingPlan, &reference, &submittedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("status report on message %d: %w: no message from an MS", messageID, ErrNotFound)
	}

	if err != nil {
		return err
	}

	at, expiresAt := r.CreatedAt.UTC().UnixNano(), r.ExpiresAt.UTC().UnixNano()

	next, err := due(ctx, tx, recipient.Digits, at, expiresAt)
	if err != nil {
		return err
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO messages (kind, report_for, report_status, originator, originator_ton, originator_npi, recipient,
		recipient_ton, recipient_npi, msisdn, origin, message_reference, protocol_identifier, tpdu, status, single_shot,
		submitted_at, time_stamp, expires_at, next_attempt_at, retries, updated_at, traceparent)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, 0, ?, ?, ?, ?, 0, ?, ?)`,
		KindStatusReport, messageID, r.Status, r.Originator.Digits, r.Originator.TypeOfNumber, r.Originator.NumberingPlan,
		recipient.Digits, recipient.TypeOfNumber, recipient.NumberingPlan, recipient.Digits, OriginMobile, reference,
		r.TPDU, StatusPending, at, submittedAt, expiresAt, next, at, nullableString(traceparent))

	return err
}

// TS 23.040 clause 2.1.1
// TS 23.040 clause 9.2.3.9
func replacePending(a *applyCtx, m NewMessage) (bool, error) {
	ctx, tx := a.ctx, a.tx

	query := `SELECT ` + messageColumns("") + ` FROM messages WHERE kind = ? AND originator = ? AND originator_ton = ?
		AND originator_npi = ? AND protocol_identifier = ? AND status IN (?, ?) AND origin = ?`

	args := []any{
		KindMessage, m.Originator.Digits, m.Originator.TypeOfNumber, m.Originator.NumberingPlan,
		m.ProtocolIdentifier, StatusPending, StatusDelegated, m.Origin,
	}

	switch m.Origin {
	case OriginMobile:
	case OriginSMPP:
		if m.SMPP == nil {
			return false, nil
		}

		query += ` AND id IN (SELECT message_id FROM smpp_messages WHERE esme_id = ?)`

		args = append(args, m.SMPP.ESMEID)
	default:
		if m.SubmittedBy == 0 {
			return false, nil
		}

		query += ` AND submitted_by = ?`

		args = append(args, m.SubmittedBy)
	}

	replaced, err := scanMessage(tx.QueryRowContext(ctx, query+` ORDER BY id DESC LIMIT 1`, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	at := m.SubmittedAt.UTC().UnixNano()

	if _, err := tx.ExecContext(ctx, `UPDATE messages SET status = ?, updated_at = ? WHERE id = ?`,
		StatusReplaced, at, replaced.ID); err != nil {
		return false, err
	}

	if replaced.Status == StatusDelegated {
		if _, err := tx.ExecContext(ctx, `UPDATE esme_deliveries SET result = ?, claimed_by = NULL
			WHERE message_id = ? AND result IS NULL`, NotificationReplaced, replaced.ID); err != nil {
			return false, err
		}
	}

	replaced.Status = StatusReplaced

	queued, err := queueNotifications(ctx, tx, replaced.ID, StatusReplaced, uint8(tpdu.StatusReplaced), at)
	if err != nil {
		return false, err
	}

	a.events.Notifications = a.events.Notifications || queued

	if !m.ReportReplaced {
		return true, nil
	}

	serviceCentre, validity, err := reportSettings(ctx, tx)
	if err != nil {
		return false, err
	}

	report, err := StatusReportFor(replaced, tpdu.StatusReplaced, m.SubmittedAt, serviceCentre, validity)
	if err != nil || report == nil {
		return true, nil
	}

	return true, insertStatusReport(ctx, tx, replaced.ID, *report, m.TraceParent)
}

func reportSettings(ctx context.Context, q querier) (string, time.Duration, error) {
	var (
		serviceCentre string
		validity      int64
	)

	if err := q.QueryRowContext(ctx, `SELECT service_centre_address FROM operator WHERE id = 1`).
		Scan(&serviceCentre); err != nil {
		return "", 0, err
	}

	if err := q.QueryRowContext(ctx, `SELECT default_validity FROM delivery WHERE id = 1`).Scan(&validity); err != nil {
		return "", 0, err
	}

	return serviceCentre, time.Duration(validity), nil
}

func isDuplicate(ctx context.Context, tx *sql.Tx, m NewMessage) (bool, error) {
	var held int

	err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM messages WHERE kind = ? AND originator = ? AND originator_ton = ? AND originator_npi = ?
		AND origin = ? AND message_reference = ? AND recipient = ? AND recipient_ton = ? AND recipient_npi = ?
		AND status IN (?, ?)`,
		KindMessage, m.Originator.Digits, m.Originator.TypeOfNumber, m.Originator.NumberingPlan, OriginMobile, m.MessageReference,
		m.Recipient.Digits, m.Recipient.TypeOfNumber, m.Recipient.NumberingPlan, StatusPending, StatusDelegated).
		Scan(&held)
	if err != nil {
		return false, err
	}

	if held > 0 {
		return true, nil
	}

	var previous uint8

	err = tx.QueryRowContext(ctx,
		`SELECT message_reference FROM messages WHERE kind = ? AND originator = ? AND originator_ton = ?
		AND originator_npi = ? AND origin = ? ORDER BY id DESC LIMIT 1`,
		KindMessage, m.Originator.Digits, m.Originator.TypeOfNumber, m.Originator.NumberingPlan, OriginMobile).
		Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	return previous == m.MessageReference, nil
}

var messageFields = []string{
	"id", "kind", "report_for", "report_status", "originator", "originator_ton", "originator_npi", "recipient",
	"recipient_ton", "recipient_npi", "msisdn", "origin", "submitted_by", "message_reference", "protocol_identifier",
	"tpdu", "status", "single_shot", "submitted_at", "time_stamp", "expires_at", "next_attempt_at", "retries",
	"updated_at", "traceparent", "status_report_request", "cipher_id",
}

func messageColumns(alias string) string {
	columns := make([]string, 0, len(messageFields))
	for _, f := range messageFields {
		columns = append(columns, alias+f)
	}

	return strings.Join(columns, ", ")
}

type rowScanner interface {
	Scan(dest ...any) error
}

type messageScan struct {
	m                                                           *Message
	reportFor                                                   sql.Null[int64]
	reportStatus                                                sql.Null[uint8]
	submittedBy                                                 sql.Null[int64]
	traceparent                                                 sql.Null[string]
	submittedAt, timeStamp, expiresAt, nextAttemptAt, updatedAt int64
}

func scanInto(m *Message) *messageScan {
	return &messageScan{m: m}
}

func (s *messageScan) targets() []any {
	m := s.m

	return []any{
		&m.ID, &m.Kind, &s.reportFor, &s.reportStatus, &m.Originator.Digits, &m.Originator.TypeOfNumber,
		&m.Originator.NumberingPlan, &m.Recipient.Digits, &m.Recipient.TypeOfNumber, &m.Recipient.NumberingPlan,
		&m.MSISDN, &m.Origin, &s.submittedBy, &m.MessageReference, &m.ProtocolIdentifier, &m.TPDU, &m.Status,
		&m.SingleShot, &s.submittedAt, &s.timeStamp, &s.expiresAt, &s.nextAttemptAt, &m.Retries, &s.updatedAt,
		&s.traceparent, &m.StatusReportRequest, &m.CipherID,
	}
}

func (s *messageScan) finish() {
	m := s.m
	m.ReportFor, m.ReportStatus, m.SubmittedBy, m.TraceParent = s.reportFor.V, s.reportStatus.V, s.submittedBy.V,
		s.traceparent.V
	m.SubmittedAt = time.Unix(0, s.submittedAt).UTC()
	m.TimeStamp = time.Unix(0, s.timeStamp).UTC()
	m.ExpiresAt = time.Unix(0, s.expiresAt).UTC()
	m.NextAttemptAt = time.Unix(0, s.nextAttemptAt).UTC()
	m.UpdatedAt = time.Unix(0, s.updatedAt).UTC()
}

func (d *DB) flagColumns() string {
	if d.emergencyEnabled() {
		return "priority AS flag_priority"
	}

	return "0 AS flag_priority"
}

func scanFlaggedMessage(row rowScanner) (Message, error) {
	var m Message

	s := scanInto(&m)
	if err := row.Scan(append(s.targets(), &m.Priority)...); err != nil {
		return Message{}, err
	}

	s.finish()

	return m, nil
}

func scanMessage(row rowScanner) (Message, error) {
	var m Message

	s := scanInto(&m)
	if err := row.Scan(s.targets()...); err != nil {
		return Message{}, err
	}

	s.finish()

	return m, nil
}

func (d *DB) GetMessage(ctx context.Context, id int64) (_ Message, err error) {
	defer d.observe(&err)()

	m, err := scanMessage(d.reader().QueryRowContext(ctx, `SELECT `+messageColumns("")+` FROM messages WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}

	if err != nil {
		return Message{}, fmt.Errorf("get message: %w", err)
	}

	if err := d.openMessage(&m); err != nil {
		return Message{}, err
	}

	return m, nil
}

type MessageFilter struct {
	MSISDN             string
	Originator         string
	OriginatorContains bool
	OriginatorTON      *uint8
	Status             MessageStatus
	SubmittedBy        int64
	Start, End         time.Time
}

func (f MessageFilter) where() (string, []any) {
	where, args := []string{"kind = ?"}, []any{KindMessage}

	if f.MSISDN != "" {
		where, args = append(where, "instr(msisdn, ?) > 0"), append(args, f.MSISDN)
	}

	switch {
	case f.Originator != "" && f.OriginatorContains:
		where, args = append(where, "instr(originator, ?) > 0"), append(args, f.Originator)
	case f.Originator != "":
		where, args = append(where, "originator = ? COLLATE NOCASE"), append(args, f.Originator)
	}

	if f.OriginatorTON != nil {
		where, args = append(where, "originator_ton = ?"), append(args, *f.OriginatorTON)
	}

	if f.Status != "" {
		where, args = append(where, "status = ?"), append(args, f.Status)
	}

	if f.SubmittedBy != 0 {
		where, args = append(where, "submitted_by = ?"), append(args, f.SubmittedBy)
	}

	if !f.Start.IsZero() {
		where, args = append(where, "submitted_at >= ?"), append(args, f.Start.UTC().UnixNano())
	}

	if !f.End.IsZero() {
		where, args = append(where, "submitted_at < ?"), append(args, f.End.UTC().UnixNano())
	}

	return " WHERE " + strings.Join(where, " AND "), args
}

var messageScanIDs int64 = 20000

func (d *DB) messageChunks(ctx context.Context, clause string, args []any, fn func(clause string, args []any) error) error {
	var last int64
	if err := d.reader().QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM messages`).Scan(&last); err != nil {
		return err
	}

	for high := last; high > 0; high -= messageScanIDs {
		if err := fn(clause+` AND id > ? AND id <= ?`, append(slices.Clone(args), high-messageScanIDs, high)); err != nil {
			return err
		}
	}

	return nil
}

func (d *DB) ListMessages(ctx context.Context, f MessageFilter, page, perPage int) (_ []Message, _ int, err error) {
	defer d.observe(&err)()

	clause, args := f.where()
	offset, total := (page-1)*perPage, 0
	messages := []Message{}

	if err := d.messageChunks(ctx, clause, args, func(clause string, args []any) error {
		var n int
		if err := d.reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages NOT INDEXED`+clause, args...).Scan(&n); err != nil {
			return err
		}

		if want := perPage - len(messages); want > 0 && total+n > offset {
			var err error

			messages, err = d.appendMessages(ctx, messages, `SELECT `+messageColumns("")+` FROM messages NOT INDEXED`+clause+
				` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, want, max(0, offset-total))...)
			if err != nil {
				return err
			}
		}

		total += n

		return nil
	}); err != nil {
		return nil, 0, fmt.Errorf("list messages: %w", err)
	}

	for i := range messages {
		err := d.openMessageOrLeaveOut(&messages[i])

		switch {
		case errors.Is(err, encryption.ErrLocked), errors.Is(err, encryption.ErrUnknownTerm):
			messages[i].TPDU, messages[i].CipherID = nil, nil
		case err != nil:
			return nil, 0, err
		}
	}

	return messages, total, nil
}

func (d *DB) appendMessages(ctx context.Context, messages []Message, query string, args ...any) ([]Message, error) {
	rows, err := d.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}

		messages = append(messages, m)
	}

	return messages, rows.Err()
}

func (d *DB) CountMessages(ctx context.Context, f MessageFilter) (_ map[MessageStatus]int, err error) {
	defer d.observe(&err)()

	clause, args := f.where()
	counts := map[MessageStatus]int{}

	if err := d.messageChunks(ctx, clause, args, func(clause string, args []any) error {
		return countStatuses(ctx, d.reader(), counts, `SELECT status, COUNT(*) FROM messages NOT INDEXED`+clause+
			` GROUP BY status`, args...)
	}); err != nil {
		return nil, fmt.Errorf("count messages: %w", err)
	}

	return counts, nil
}

func countStatuses(ctx context.Context, q *sql.DB, counts map[MessageStatus]int, query string, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			status MessageStatus
			n      int
		)

		if err := rows.Scan(&status, &n); err != nil {
			return err
		}

		counts[status] += n
	}

	return rows.Err()
}

func (d *DB) DueRecipients(ctx context.Context, now time.Time, limit int, skip func(msisdn string) bool) (
	_ []string, _ time.Time, err error,
) {
	defer d.observe(&err)()

	at := now.UTC().UnixNano()

	var due []string

	if d.emergencyEnabled() {
		priority, err := d.priorityRecipients(ctx, at, limit, skip)
		if err != nil {
			return nil, time.Time{}, err
		}

		due = priority

		if skip == nil {
			skip = func(string) bool { return false }
		}

		inner, seen := skip, make(map[string]bool, len(priority))
		for _, msisdn := range priority {
			seen[msisdn] = true
		}

		skip = func(msisdn string) bool { return seen[msisdn] || inner(msisdn) }
	}

	rows, err := d.reader().QueryContext(ctx,
		`SELECT msisdn, next_attempt_at FROM recipients WHERE next_attempt_at IS NOT NULL ORDER BY next_attempt_at, msisdn`)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("due recipients: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for len(due) < limit && rows.Next() {
		var (
			msisdn string
			next   int64
		)

		if err := rows.Scan(&msisdn, &next); err != nil {
			return nil, time.Time{}, fmt.Errorf("due recipients: %w", err)
		}

		if skip != nil && skip(msisdn) {
			continue
		}

		if next > at {
			return due, time.Unix(0, next).UTC(), nil
		}

		due = append(due, msisdn)
	}

	if err := rows.Err(); err != nil {
		return nil, time.Time{}, fmt.Errorf("due recipients: %w", err)
	}

	return due, time.Time{}, nil
}

func (d *DB) priorityRecipients(ctx context.Context, at int64, limit int, skip func(string) bool) ([]string, error) {
	rows, err := d.reader().QueryContext(ctx, `SELECT DISTINCT msisdn FROM messages
		WHERE status = 'pending' AND priority = 1 AND next_attempt_at <= ? ORDER BY msisdn`, at)
	if err != nil {
		return nil, fmt.Errorf("due recipients: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []string

	for len(out) < limit && rows.Next() {
		var msisdn string
		if err := rows.Scan(&msisdn); err != nil {
			return nil, fmt.Errorf("due recipients: %w", err)
		}

		if skip == nil || !skip(msisdn) {
			out = append(out, msisdn)
		}
	}

	return out, rows.Err()
}

func (d *DB) NextDue(ctx context.Context, msisdn string, now time.Time) (_ Message, _ bool, err error) {
	defer d.observe(&err)()

	m, err := scanFlaggedMessage(d.reader().QueryRowContext(ctx,
		`SELECT `+messageColumns("")+`, `+d.flagColumns()+` FROM messages WHERE msisdn = ? AND status = ?
		AND next_attempt_at <= ? ORDER BY flag_priority DESC, next_attempt_at, id LIMIT 1`, msisdn, StatusPending,
		now.UTC().UnixNano()))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, false, nil
	}

	if err != nil {
		return Message{}, false, fmt.Errorf("next due message: %w", err)
	}

	if err := d.openMessageOrLeaveOut(&m); err != nil {
		return Message{}, false, err
	}

	return m, true, nil
}

type scheduleRetry struct {
	ID       int64
	At       time.Time
	Now      time.Time
	Hold     bool
	Since    time.Time
	Fence    Fence
	Attempts []DeliveryAttempt `json:",omitempty"`
}

func (d *DB) ScheduleRetry(ctx context.Context, id int64, at, now time.Time, hold bool, since time.Time, f Fence,
	attempts ...DeliveryAttempt,
) (err error) {
	defer d.observe(&err)()

	sealed, err := d.sealAttempts(attempts)
	if err != nil {
		return err
	}

	_, err = submit[struct{}](ctx, d, cmdScheduleRetry, scheduleRetry{
		ID: id, At: at, Now: now, Hold: hold, Since: since, Fence: f, Attempts: sealed,
	})
	if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrStaleTerm) {
		return fmt.Errorf("schedule retry: %w", err)
	}

	return err
}

func applyScheduleRetry(a *applyCtx, p scheduleRetry) (struct{}, error) {
	ctx, tx := a.ctx, a.tx

	next, updated := p.At.UTC().UnixNano(), p.Now.UTC().UnixNano()

	var msisdn string

	if err := tx.QueryRowContext(ctx, `SELECT msisdn FROM messages WHERE id = ?`, p.ID).Scan(&msisdn); errors.Is(err,
		sql.ErrNoRows) {
		return struct{}{}, ErrNotFound
	} else if err != nil {
		return struct{}{}, err
	}

	if err := fenced(a, msisdn, p.Fence); err != nil {
		return struct{}{}, err
	}

	if err := insertAttempts(a, p.Attempts); err != nil {
		return struct{}{}, err
	}

	err := tx.QueryRowContext(ctx,
		`UPDATE messages SET next_attempt_at = MIN(?, expires_at), retries = retries + 1, updated_at = ?
		WHERE id = ? AND status = ?
		RETURNING msisdn`,
		next, updated, p.ID, StatusPending).Scan(&msisdn)
	if errors.Is(err, sql.ErrNoRows) {
		return struct{}{}, ErrNotFound
	}

	if err != nil {
		return struct{}{}, err
	}

	if p.Hold {
		alerted, err := alertedSince(a, msisdn, p.Since)
		if err != nil {
			return struct{}{}, err
		}

		if !alerted {
			if err := holdRecipient(a, msisdn, next, updated); err != nil {
				return struct{}{}, err
			}
		}
	}

	if p.Fence.Keep {
		return struct{}{}, nil
	}

	return struct{}{}, release(a, msisdn, p.Fence.Claim)
}

type PendingCount struct {
	Due     int
	Waiting int
}

func (d *DB) CountPending(ctx context.Context, now time.Time) (_ map[MessageKind]PendingCount, err error) {
	defer d.observe(&err)()

	rows, err := d.reader().QueryContext(ctx,
		`SELECT kind, COALESCE(SUM(next_attempt_at <= ?), 0), COUNT(*) FROM messages WHERE status = ? GROUP BY kind`,
		now.UTC().UnixNano(), StatusPending)
	if err != nil {
		return nil, fmt.Errorf("count pending messages: %w", err)
	}

	defer func() { _ = rows.Close() }()

	counts := map[MessageKind]PendingCount{KindMessage: {}, KindStatusReport: {}}

	for rows.Next() {
		var (
			kind       MessageKind
			due, total int
		)

		if err := rows.Scan(&kind, &due, &total); err != nil {
			return nil, fmt.Errorf("count pending messages: %w", err)
		}

		counts[kind] = PendingCount{Due: due, Waiting: total - due}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count pending messages: %w", err)
	}

	return counts, nil
}

func (d *DB) NextDueFor(ctx context.Context, msisdn string, excludeID int64, now time.Time) (_ Message, _ bool, err error) {
	defer d.observe(&err)()

	at := now.UTC().UnixNano()

	m, err := scanFlaggedMessage(d.reader().QueryRowContext(ctx,
		`SELECT `+messageColumns("")+`, `+d.flagColumns()+` FROM messages WHERE msisdn = ? AND status = ?
		AND next_attempt_at <= ? AND expires_at > ? AND id != ? ORDER BY flag_priority DESC, next_attempt_at, id LIMIT 1`,
		msisdn, StatusPending, at, at, excludeID))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, false, nil
	}

	if err != nil {
		return Message{}, false, fmt.Errorf("next due message for a recipient: %w", err)
	}

	if err := d.openMessageOrLeaveOut(&m); err != nil {
		return Message{}, false, err
	}

	return m, true, nil
}

func holdRecipient(a *applyCtx, msisdn string, until, now int64) error {
	ctx, tx := a.ctx, a.tx

	_, err := tx.ExecContext(ctx,
		`INSERT INTO recipients (msisdn, held_until, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (msisdn) DO UPDATE SET held_until = MAX(COALESCE(held_until, 0), excluded.held_until),
		updated_at = excluded.updated_at`,
		msisdn, until, now)
	if err != nil {
		return err
	}

	priority := ``
	if a.schema >= emergencySchema {
		priority = ` AND priority = 0`
	}

	_, err = tx.ExecContext(ctx,
		`UPDATE messages SET next_attempt_at = MIN(?, expires_at), updated_at = ?
		WHERE msisdn = ? AND status = ? AND next_attempt_at < MIN(?, expires_at)`+priority,
		until, now, msisdn, StatusPending, until)

	return err
}

type alertRecipient struct {
	MSISDN string
	Now    time.Time
}

func (d *DB) AlertRecipient(ctx context.Context, msisdn string, now time.Time) (_ []string, err error) {
	defer d.observe(&err)()

	recipients, err := submit[[]string](ctx, d, cmdAlertRecipient, alertRecipient{MSISDN: msisdn, Now: now})
	if err != nil {
		return nil, fmt.Errorf("alert recipient: %w", err)
	}

	return recipients, nil
}

func applyAlertRecipient(a *applyCtx, p alertRecipient) ([]string, error) {
	ctx, tx := a.ctx, a.tx

	recipients := []string{p.MSISDN}

	rows, err := tx.QueryContext(ctx, `SELECT msisdn FROM recipients WHERE alert_msisdn = ? AND msisdn != ?
		ORDER BY msisdn`, p.MSISDN, p.MSISDN)
	if err != nil {
		return nil, err
	}

	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			_ = rows.Close()
			return nil, err
		}

		recipients = append(recipients, r)
	}

	if err := rows.Close(); err != nil {
		return nil, err
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	at := p.Now.UTC().UnixNano()

	for _, r := range recipients {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO recipients (msisdn, alerted_at, updated_at) VALUES (?1, ?2, ?2)
			ON CONFLICT (msisdn) DO UPDATE SET held_until = NULL, alerted_at = ?2, updated_at = ?2`, r, at); err != nil {
			return nil, err
		}

		if _, err := tx.ExecContext(ctx,
			`UPDATE messages SET next_attempt_at = ?, updated_at = ? WHERE msisdn = ? AND status = ? AND next_attempt_at > ?`,
			at, at, r, StatusPending, at); err != nil {
			return nil, err
		}
	}

	a.events.Messages = true
	a.events.Alerted = append(a.events.Alerted, recipients...)

	return recipients, nil
}

type setAlertMSISDN struct {
	MSISDN      string
	AlertMSISDN string
	Now         time.Time
}

func (d *DB) SetAlertMSISDN(ctx context.Context, msisdn, alertMSISDN string, now time.Time) (err error) {
	defer d.observe(&err)()

	var current sql.NullString

	err = d.reader().QueryRowContext(ctx, `SELECT alert_msisdn FROM recipients WHERE msisdn = ?`, msisdn).Scan(&current)
	if err == nil && current.String == alertMSISDNOf(msisdn, alertMSISDN).V {
		return nil
	}

	_, err = submit[struct{}](ctx, d, cmdSetAlertMSISDN, setAlertMSISDN{MSISDN: msisdn, AlertMSISDN: alertMSISDN, Now: now})
	if err != nil {
		return fmt.Errorf("set alert MSISDN: %w", err)
	}

	return nil
}

func alertMSISDNOf(msisdn, alertMSISDN string) sql.Null[string] {
	if alertMSISDN == "" || alertMSISDN == msisdn {
		return sql.Null[string]{}
	}

	return sql.Null[string]{V: alertMSISDN, Valid: true}
}

func applySetAlertMSISDN(a *applyCtx, p setAlertMSISDN) (struct{}, error) {
	alert := alertMSISDNOf(p.MSISDN, p.AlertMSISDN)

	_, err := a.tx.ExecContext(a.ctx,
		`INSERT INTO recipients (msisdn, alert_msisdn, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (msisdn) DO UPDATE SET alert_msisdn = excluded.alert_msisdn, updated_at = excluded.updated_at`,
		p.MSISDN, alert, p.Now.UTC().UnixNano())

	return struct{}{}, err
}

type completeMessage struct {
	ID          int64
	Status      MessageStatus
	At          time.Time
	Report      *NewStatusReport
	TPStatus    uint8
	TraceParent string
	Fence       Fence
	Attempts    []DeliveryAttempt `json:",omitempty"`
}

func (d *DB) CompleteMessage(ctx context.Context, id int64, status MessageStatus, at time.Time, report *NewStatusReport,
	tpStatus uint8, f Fence, attempts ...DeliveryAttempt,
) (err error) {
	defer d.observe(&err)()

	sealed, err := d.sealAttempts(attempts)
	if err != nil {
		return err
	}

	kind, replayed, err := submitReplay[MessageKind](ctx, d, cmdCompleteMessage, completeMessage{
		ID: id, Status: status, At: at, Report: report, TPStatus: tpStatus, TraceParent: tracing.TraceParent(ctx),
		Fence: f, Attempts: sealed,
	})
	if errors.Is(err, ErrNotPending) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrStaleTerm) {
		return err
	}

	if err != nil {
		return fmt.Errorf("complete message: %w", err)
	}

	if !replayed {
		d.metrics.count([]completion{{kind, status}})
	}

	return nil
}

func applyCompleteMessage(a *applyCtx, p completeMessage) (MessageKind, error) {
	ctx, tx := a.ctx, a.tx

	switch p.Status {
	case StatusDelivered, StatusFailed, StatusExpired:
	default:
		return "", fmt.Errorf("%w: %q is not a final status of a delivery", ErrInvalid, p.Status)
	}

	at := p.At.UTC().UnixNano()

	var msisdn string

	if err := tx.QueryRowContext(ctx, `SELECT msisdn FROM messages WHERE id = ?`, p.ID).Scan(&msisdn); errors.Is(err,
		sql.ErrNoRows) {
		return "", ErrNotFound
	} else if err != nil {
		return "", err
	}

	var kind MessageKind

	err := tx.QueryRowContext(ctx,
		`UPDATE messages SET status = ?, updated_at = ? WHERE id = ? AND status = ? RETURNING kind`,
		p.Status, at, p.ID, StatusPending).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE id = ?)`, p.ID).Scan(&exists); err != nil {
			return "", err
		}

		if exists {
			return "", ErrNotPending
		}

		return "", ErrNotFound
	}

	if err != nil {
		return "", err
	}

	if err := insertAttempts(a, p.Attempts); err != nil {
		return "", err
	}

	if p.Report != nil {
		if err := insertStatusReport(ctx, tx, p.ID, *p.Report, p.TraceParent); err != nil {
			return "", err
		}

		a.events.Messages = true
	}

	queued, err := queueNotifications(ctx, tx, p.ID, p.Status, p.TPStatus, at)
	if err != nil {
		return "", err
	}

	a.events.Notifications = a.events.Notifications || queued

	if p.Fence.Keep {
		return kind, nil
	}

	return kind, release(a, msisdn, p.Fence.Claim)
}

const purgeableMessages = `SELECT m.id FROM messages m
	WHERE m.kind = 'message' AND m.status != 'pending' AND m.status != 'delegated' AND m.updated_at < ?1
	AND NOT EXISTS (SELECT 1 FROM messages r WHERE r.report_for = m.id AND (r.status = 'pending' OR r.updated_at >= ?1))
	AND NOT EXISTS (SELECT 1 FROM smpp_notifications n WHERE n.message_id = m.id AND n.result IS NULL AND n.expires_at >= ?1)
	AND NOT EXISTS (SELECT 1 FROM esme_deliveries d WHERE d.message_id = m.id AND d.result IS NULL AND d.expires_at >= ?1)
	ORDER BY m.updated_at, m.id LIMIT ?2`

type purgeMessages struct {
	Cutoff time.Time
	Limit  int
}

func (d *DB) PurgeMessages(ctx context.Context, cutoff time.Time, limit int) (_ int, err error) {
	defer d.observe(&err)()

	n, err := submit[int](ctx, d, cmdPurgeMessages, purgeMessages{Cutoff: cutoff, Limit: limit})
	if err != nil {
		return 0, fmt.Errorf("purge messages: %w", err)
	}

	d.metrics.purged.Add(float64(n))

	return n, nil
}

func applyPurgeMessages(a *applyCtx, p purgeMessages) (int, error) {
	res, err := a.tx.ExecContext(a.ctx, `DELETE FROM messages WHERE id IN (`+purgeableMessages+`)`,
		p.Cutoff.UTC().UnixNano(), p.Limit)
	if err != nil {
		return 0, err
	}

	n, err := res.RowsAffected()

	return int(n), err
}

func (d *DB) StatusReportsFor(ctx context.Context, messageIDs []int64) (_ map[int64][]Message, err error) {
	defer d.observe(&err)()

	reports := map[int64][]Message{}
	if len(messageIDs) == 0 {
		return reports, nil
	}

	args := make([]any, len(messageIDs))
	for i, id := range messageIDs {
		args[i] = id
	}

	rows, err := d.reader().QueryContext(ctx,
		`SELECT `+messageColumns("")+` FROM messages WHERE report_for IN (?`+strings.Repeat(`, ?`, len(messageIDs)-1)+`)
		ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list status reports: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("list status reports: %w", err)
		}

		reports[m.ReportFor] = append(reports[m.ReportFor], m)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list status reports: %w", err)
	}

	return reports, nil
}

func alertedSince(a *applyCtx, msisdn string, since time.Time) (bool, error) {
	if since.IsZero() {
		return false, nil
	}

	var alerted sql.NullInt64

	err := a.tx.QueryRowContext(a.ctx, `SELECT alerted_at FROM recipients WHERE msisdn = ?`, msisdn).Scan(&alerted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	return alerted.Valid && alerted.Int64 >= since.UTC().UnixNano(), err
}
