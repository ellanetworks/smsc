package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/ellanetworks/smsc/internal/cluster"
)

type Backups interface {
	Backup(ctx context.Context, w io.Writer) error
	Restore(ctx context.Context, r io.Reader) error
}

func Backup(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cfg.Backups == nil {
			writeError(w, r, http.StatusServiceUnavailable, "Backups are not available", nil, cfg.Logger)
			return
		}

		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

		p, _ := PrincipalFrom(r.Context())
		name := fmt.Sprintf("smsc-backup-%s.tar.gz", cfg.Now().UTC().Format("20060102T150405Z"))

		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)

		if err := cfg.Backups.Backup(r.Context(), w); err != nil {
			cfg.Logger.ErrorContext(r.Context(), "failed to back up the database", "error", err)
			panic(http.ErrAbortHandler)
		}

		a.audit(r, "backup", p.Email, "Database backed up")
	})
}

func Restore(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cfg.Backups == nil {
			writeError(w, r, http.StatusServiceUnavailable, "Backups are not available", nil, cfg.Logger)
			return
		}

		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Time{})
		_ = rc.SetWriteDeadline(time.Time{})

		err := cfg.Backups.Restore(r.Context(), r.Body)
		p, _ := PrincipalFrom(r.Context())

		if err != nil {
			a.audit(r, "restore", p.Email, "Failed to restore the database from a backup: "+restoreFailure(err))
		}

		if notLeader(w, r, cfg, err) {
			return
		}

		switch {
		case errors.Is(err, cluster.ErrInvalidBackup):
			writeError(w, r, http.StatusBadRequest, err.Error(), err, cfg.Logger)
			return
		case errors.Is(err, cluster.ErrUnrestorableBackup):
			writeError(w, r, http.StatusConflict, err.Error(), err, cfg.Logger)
			return
		case errors.Is(err, cluster.ErrNotLeader):
			writeError(w, r, http.StatusServiceUnavailable, "Not ready to restore, retry later", err, cfg.Logger)
			return
		case err != nil:
			writeError(w, r, http.StatusInternalServerError, "Failed to restore the backup", err, cfg.Logger)
			return
		}

		a.audit(r, "restore", p.Email, "Database restored from a backup")
		writeResponse(w, r, SuccessResponse{Message: "Backup restored successfully"}, http.StatusOK, cfg.Logger)
	})
}

func restoreFailure(err error) string {
	var le *cluster.LeaderError

	switch {
	case errors.Is(err, cluster.ErrInvalidBackup), errors.Is(err, cluster.ErrUnrestorableBackup):
		return err.Error()
	case errors.As(err, &le), errors.Is(err, cluster.ErrNotLeader):
		return "not the cluster leader"
	default:
		return "internal error"
	}
}
