package db

import (
	"container/list"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"

	"github.com/mattn/go-sqlite3"
)

const (
	driverName    = "sqlite3-guarded"
	stmtCacheSize = 256
)

var guardedDriver = &sqlite3.SQLiteDriver{ConnectHook: guardForeignKeys}

func init() {
	sql.Register(driverName, guardedDriver)
}

var errForeignKeyGuard = errors.New("foreign key pragma guard is not in effect")

func guardForeignKeys(c *sqlite3.SQLiteConn) error {
	c.RegisterAuthorizer(func(action int, name, _, _ string) int {
		if action == sqlite3.SQLITE_PRAGMA && foreignKeyPragma(name) {
			return sqlite3.SQLITE_DENY
		}

		return sqlite3.SQLITE_OK
	})

	s, err := c.Prepare("PRAGMA foreign_keys")
	if err == nil {
		_ = s.Close()
		return errForeignKeyGuard
	}

	var serr sqlite3.Error
	if !errors.As(err, &serr) || serr.Code != sqlite3.ErrAuth {
		return err
	}

	return nil
}

func foreignKeyPragma(name string) bool {
	return strings.EqualFold(name, "foreign_keys") || strings.EqualFold(name, "defer_foreign_keys")
}

type writerConnector struct {
	dsn string
}

func (w writerConnector) Connect(context.Context) (driver.Conn, error) {
	c, err := guardedDriver.Open(w.dsn)
	if err != nil {
		return nil, err
	}

	conn, ok := c.(*sqlite3.SQLiteConn)
	if !ok {
		_ = c.Close()
		return nil, fmt.Errorf("unexpected driver connection %T", c)
	}

	return &cachingConn{SQLiteConn: conn, stmts: newStmtCache(stmtCacheSize)}, nil
}

func (w writerConnector) Driver() driver.Driver {
	return guardedDriver
}

type cachingConn struct {
	*sqlite3.SQLiteConn
	stmts *stmtCache
}

var (
	_ driver.ExecerContext      = (*cachingConn)(nil)
	_ driver.QueryerContext     = (*cachingConn)(nil)
	_ driver.ConnBeginTx        = (*cachingConn)(nil)
	_ driver.ConnPrepareContext = (*cachingConn)(nil)
	_ driver.Pinger             = (*cachingConn)(nil)
	_ driver.SessionResetter    = (*cachingConn)(nil)
	_ driver.Validator          = (*cachingConn)(nil)
)

func (c *cachingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if !cacheable(query) {
		return c.SQLiteConn.ExecContext(ctx, query, args)
	}

	s, err := c.take(ctx, query, len(args))
	if err != nil {
		return nil, err
	}

	res, err := s.ExecContext(ctx, args)
	c.release(query, s, err)

	return res, err
}

func (c *cachingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !cacheable(query) {
		return c.SQLiteConn.QueryContext(ctx, query, args)
	}

	s, err := c.take(ctx, query, len(args))
	if err != nil {
		return nil, err
	}

	rows, err := s.QueryContext(ctx, args)
	if err != nil {
		c.release(query, s, err)
		return nil, err
	}

	r, ok := rows.(*sqlite3.SQLiteRows)
	if !ok {
		_ = rows.Close()

		c.release(query, s, errors.New("unexpected rows"))

		return nil, fmt.Errorf("unexpected driver rows %T", rows)
	}

	return &cachedRows{SQLiteRows: r, done: func(err error) { c.release(query, s, err) }}, nil
}

func (c *cachingConn) Close() error {
	c.stmts.close()
	return c.SQLiteConn.Close()
}

func (c *cachingConn) take(ctx context.Context, query string, args int) (*sqlite3.SQLiteStmt, error) {
	s := c.stmts.take(query)
	if s == nil {
		ds, err := c.PrepareContext(ctx, query)
		if err != nil {
			return nil, err
		}

		var ok bool
		if s, ok = ds.(*sqlite3.SQLiteStmt); !ok {
			_ = ds.Close()
			return nil, fmt.Errorf("unexpected driver statement %T", ds)
		}
	}

	if want := s.NumInput(); want != args {
		c.stmts.put(query, s)
		return nil, fmt.Errorf("sql: expected %d arguments, got %d", want, args)
	}

	return s, nil
}

func (c *cachingConn) release(query string, s *sqlite3.SQLiteStmt, err error) {
	if err != nil {
		_ = s.Close()
		return
	}

	c.stmts.put(query, s)
}

func cacheable(query string) bool {
	q := strings.TrimSuffix(strings.TrimSpace(query), ";")
	if strings.Contains(q, ";") {
		return false
	}

	end := strings.IndexFunc(q, func(r rune) bool { return !unicode.IsLetter(r) })
	if end < 0 {
		end = len(q)
	}

	switch strings.ToUpper(q[:end]) {
	case "SELECT", "INSERT", "UPDATE", "DELETE", "REPLACE", "WITH", "VALUES":
		return true
	default:
		return false
	}
}

type cachedRows struct {
	*sqlite3.SQLiteRows
	done func(error)
	once sync.Once
}

func (r *cachedRows) Close() error {
	err := r.SQLiteRows.Close()
	r.once.Do(func() { r.done(err) })

	return err
}

type cachedStmt struct {
	query string
	stmt  *sqlite3.SQLiteStmt
}

type stmtCache struct {
	mu     sync.Mutex
	size   int
	closed bool
	order  *list.List
	byKey  map[string]*list.Element
}

func newStmtCache(size int) *stmtCache {
	return &stmtCache{size: size, order: list.New(), byKey: make(map[string]*list.Element)}
}

func (c *stmtCache) take(query string) *sqlite3.SQLiteStmt {
	c.mu.Lock()
	defer c.mu.Unlock()

	e, ok := c.byKey[query]
	if !ok {
		return nil
	}

	delete(c.byKey, query)
	c.order.Remove(e)

	return e.Value.(*cachedStmt).stmt
}

func (c *stmtCache) put(query string, s *sqlite3.SQLiteStmt) {
	evicted := c.insert(query, s)
	if evicted != nil {
		_ = evicted.Close()
	}
}

func (c *stmtCache) insert(query string, s *sqlite3.SQLiteStmt) *sqlite3.SQLiteStmt {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.byKey[query]; ok || c.closed {
		return s
	}

	c.byKey[query] = c.order.PushFront(&cachedStmt{query: query, stmt: s})

	if c.order.Len() <= c.size {
		return nil
	}

	oldest := c.order.Back()
	c.order.Remove(oldest)

	entry := oldest.Value.(*cachedStmt)
	delete(c.byKey, entry.query)

	return entry.stmt
}

func (c *stmtCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.order.Len()
}

func (c *stmtCache) close() {
	c.mu.Lock()

	c.closed = true

	stmts := make([]*sqlite3.SQLiteStmt, 0, c.order.Len())
	for e := c.order.Front(); e != nil; e = e.Next() {
		stmts = append(stmts, e.Value.(*cachedStmt).stmt)
	}

	c.order.Init()
	clear(c.byKey)
	c.mu.Unlock()

	for _, s := range stmts {
		_ = s.Close()
	}
}
