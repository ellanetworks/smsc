package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStripSecretsLeavesNoDeletedRows(t *testing.T) {
	ctx := context.Background()

	d, err := Open(ctx, filepath.Join(t.TempDir(), "smsc.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = d.Close() })

	marker := "deleted-row-marker-7f3a"

	if _, err := d.writer.ExecContext(ctx, `INSERT INTO users (email, role_id) VALUES (?, 1)`, marker+"@example.com"); err != nil {
		t.Fatal(err)
	}

	if _, err := d.writer.ExecContext(ctx, `DELETE FROM users WHERE email = ?`, marker+"@example.com"); err != nil {
		t.Fatal(err)
	}

	c, err := d.CopyTo(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err := StripSecrets(ctx, c.Path); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(c.Path)
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(raw, []byte(marker)) {
		t.Fatal("the backup copy holds a row deleted before the copy")
	}

	stripped, err := sql.Open("sqlite3", "file:"+c.Path)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = stripped.Close() })

	var version int
	if err := stripped.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}

	if version != c.Position.Schema || version == 0 {
		t.Fatalf("schema of the stripped copy = %d, want %d", version, c.Position.Schema)
	}
}

func TestCheckBackupSchema(t *testing.T) {
	ctx := context.Background()

	d, err := Open(ctx, filepath.Join(t.TempDir(), "smsc.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = d.Close() })

	tamper := map[string]string{
		"genuine": ``,
		"trigger": `CREATE TRIGGER t AFTER INSERT ON sessions BEGIN UPDATE users SET role_id = 1; END`,
		"table":   `CREATE TABLE extra (id INTEGER)`,
		"view":    `CREATE VIEW v AS SELECT email FROM users`,
		"index":   `CREATE INDEX extra_email ON users (role_id)`,
		"version": `PRAGMA user_version = 0`,
	}

	for name, stmt := range tamper {
		t.Run(name, func(t *testing.T) {
			c, err := d.CopyTo(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}

			if stmt != "" {
				f, err := sql.Open("sqlite3", "file:"+c.Path)
				if err != nil {
					t.Fatal(err)
				}

				if _, err := f.ExecContext(ctx, stmt); err != nil {
					t.Fatal(err)
				}

				_ = f.Close()
			}

			err = CheckBackupSchema(ctx, c.Path, c.Position.Schema)
			if (stmt == "") != (err == nil) || (err != nil && !errors.Is(err, ErrUnexpectedSchema)) {
				t.Fatalf("CheckBackupSchema = %v", err)
			}
		})
	}
}
