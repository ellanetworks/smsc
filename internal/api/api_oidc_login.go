package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ellanetworks/smsc/internal/db"
	"github.com/ellanetworks/smsc/internal/oidc"
)

const (
	OIDCLoginCookieName = "__Host-smsc_oidc_login"
	maxErrorDetail      = 300
	maxListedGroups     = 10
	maxListedGroupBytes = 24
)

const (
	OIDCSuccess          = "success"
	OIDCRateLimited      = "rate_limited"
	OIDCUnavailable      = "unavailable"
	OIDCFailed           = "failed"
	OIDCDenied           = "denied"
	OIDCNotSetUp         = "not_set_up"
	OIDCEmailNotVerified = "email_not_verified"
	OIDCLinkedElsewhere  = "linked_elsewhere"
	OIDCNoGroup          = "no_group"
	OIDCGroupsOverage    = "groups_overage"
	OIDCTooManyUsers     = "too_many_users"
	OIDCLinkRequired     = "link_required"
	OIDCRoleConflict     = "role_conflict"
	OIDCError            = "error"
)

type OIDCLogin struct {
	Enabled     bool   `json:"enabled"`
	DisplayName string `json:"display_name,omitempty"`
}

type oidcRefusal struct {
	outcome string
	detail  string
}

func (e oidcRefusal) Error() string { return e.outcome + ": " + e.detail }

func refuse(outcome, format string, args ...any) error {
	return oidcRefusal{outcome: outcome, detail: clip(fmt.Sprintf(format, args...))}
}

var errNoLogin = refuse(OIDCFailed, "no login in progress")

func GetOIDCLogin(cfg Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o := cfg.OIDC.Get()

		resp := OIDCLogin{Enabled: o.Enabled}
		if o.Enabled {
			resp.DisplayName = o.DisplayName
		}

		writeResponse(w, r, resp, http.StatusOK, cfg.Logger)
	})
}

// OpenID Connect Core 1.0 section 3.1.2.1
func StartOIDCLogin(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")

		link := r.URL.Query().Get("link") == "1"

		if !a.logins.Allow(clientKey(r)) {
			a.oidcDone(w, r, "", link, refuse(OIDCRateLimited, "too many login attempts"))
			return
		}

		c, err := cfg.OIDC.Client(r.Context(), cfg.Now)
		if err != nil {
			a.oidcDone(w, r, "", link, refuse(OIDCUnavailable, "%v", err))
			return
		}

		l := c.NewLogin(cfg.Now())

		if link {
			s, err := a.cookieSession(r)
			if err != nil {
				a.oidcDone(w, r, "", link, refuse(OIDCFailed, "no session to link: %v", err))
				return
			}

			l.LinkUser = s.UserID
		}

		value, err := oidc.Seal(cfg.OIDCCookieKey(), OIDCLoginCookieName, l)
		if err != nil {
			a.oidcDone(w, r, "", link, err)
			return
		}

		http.SetCookie(w, &http.Cookie{
			Name:     OIDCLoginCookieName,
			Value:    value,
			Path:     "/",
			MaxAge:   int(oidc.LoginLifetime.Seconds()),
			HttpOnly: true,
			Secure:   true,
			SameSite: http.SameSiteLaxMode,
		})

		http.Redirect(w, r, c.AuthCodeURL(l.State, l.Nonce, l.Verifier), http.StatusSeeOther)
	})
}

// OpenID Connect Core 1.0 section 3.1.2.7
// RFC 6749 section 10.12
func OIDCCallback(a *auth) http.Handler {
	cfg := a.cfg

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.SetCookie(w, &http.Cookie{
			Name: OIDCLoginCookieName, Path: "/", MaxAge: -1, HttpOnly: true, Secure: true,
			SameSite: http.SameSiteLaxMode,
		})

		c, l, cl, err := a.oidcAuthenticate(r)
		link := l.LinkUser != 0

		if err != nil {
			a.oidcDone(w, r, "", link, err)
			return
		}

		if link {
			email, err := a.oidcLink(r, c, l, cl)
			a.oidcDone(w, r, email, link, err)

			return
		}

		if err := cfg.Auth.DeleteExpiredSessions(r.Context(), cfg.Now()); err != nil {
			a.oidcDone(w, r, actor(cl), link, err)
			return
		}

		u, err := a.oidcLogIn(w, r, c, cl)
		if err != nil {
			a.oidcDone(w, r, actor(cl), link, err)
			return
		}

		a.oidcDone(w, r, u.Email, link, nil)
	})
}

func (a *auth) oidcAuthenticate(r *http.Request) (*oidc.Client, oidc.Login, oidc.Claims, error) {
	cfg := a.cfg

	var l oidc.Login

	cookie, err := r.Cookie(OIDCLoginCookieName)
	if err != nil {
		return nil, l, oidc.Claims{}, errNoLogin
	}

	l, err = oidc.Open(cfg.OIDCCookieKey(), OIDCLoginCookieName, cookie.Value, cfg.Now())
	if err != nil {
		return nil, l, oidc.Claims{}, refuse(OIDCFailed, "%v", err)
	}

	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(l.State)) != 1 {
		return nil, l, oidc.Claims{}, refuse(OIDCFailed, "the state does not match the login")
	}

	state := sha256.Sum256([]byte(l.State))

	err = cfg.Auth.UseOIDCState(r.Context(), state[:], time.Unix(l.ExpiresAt, 0), cfg.Now())
	if errors.Is(err, db.ErrStateUsed) {
		return nil, l, oidc.Claims{}, refuse(OIDCFailed, "the login was already used")
	}

	if err != nil {
		return nil, l, oidc.Claims{}, err
	}

	c, err := cfg.OIDC.Client(r.Context(), cfg.Now)
	if err != nil {
		return nil, l, oidc.Claims{}, refuse(OIDCUnavailable, "%v", err)
	}

	if !c.Owns(l) {
		return nil, l, oidc.Claims{}, refuse(OIDCFailed, "the OIDC settings changed during the login")
	}

	if err := c.CheckIssuer(q.Get("iss"), q.Has("iss")); err != nil {
		return nil, l, oidc.Claims{}, refuse(OIDCFailed, "%v", err)
	}

	if e := q.Get("error"); e != "" {
		outcome := OIDCFailed
		if e == "access_denied" {
			outcome = OIDCDenied
		}

		return nil, l, oidc.Claims{}, refuse(outcome, "the identity provider returned %s: %s", e, q.Get("error_description"))
	}

	code := q.Get("code")
	if code == "" {
		return nil, l, oidc.Claims{}, refuse(OIDCFailed, "no authorization code")
	}

	cl, err := c.Exchange(r.Context(), code, l.Verifier, l.Nonce)
	if err != nil {
		return nil, l, oidc.Claims{}, refuse(OIDCFailed, "%v", err)
	}

	return c, l, cl, nil
}

func (a *auth) oidcLink(r *http.Request, c *oidc.Client, l oidc.Login, cl oidc.Claims) (string, error) {
	cfg := a.cfg

	s, err := a.cookieSession(r)
	if err != nil || s.UserID != l.LinkUser {
		return "", refuse(OIDCFailed, "the session that started the link has ended")
	}

	u, err := cfg.Auth.GetUserByID(r.Context(), s.UserID)
	if err != nil {
		return "", refuse(OIDCFailed, "the user that started the link no longer exists")
	}

	o := c.Settings()

	err = cfg.Auth.LinkOIDCIdentity(r.Context(), db.OIDCLink{
		Issuer: o.Issuer, ClientID: o.ClientID, Subject: cl.Subject, Email: cl.Email, UserID: u.ID, At: cfg.Now(),
	})

	switch {
	case errors.Is(err, db.ErrOIDCDisabled):
		return u.Email, refuse(OIDCUnavailable, "%v", oidc.ErrDisabled)
	case errors.Is(err, db.ErrOIDCChanged):
		return u.Email, refuse(OIDCFailed, "the OIDC settings changed during the login")
	case errors.Is(err, db.ErrLinkedElsewhere):
		return u.Email, refuse(OIDCLinkedElsewhere, "the account at the identity provider, or %s, is already linked", u.Email)
	case errors.Is(err, db.ErrNotFound):
		return u.Email, refuse(OIDCFailed, "the user that started the link no longer exists")
	case errors.Is(err, db.ErrUpgradePending):
		return u.Email, refuse(OIDCUnavailable, "%v", err)
	case err != nil:
		return u.Email, err
	}

	a.audit(r, "link_user_oidc", u.Email, "User linked to the identity provider account "+cl.Subject)

	return u.Email, nil
}

func (a *auth) oidcLogIn(w http.ResponseWriter, r *http.Request, c *oidc.Client, cl oidc.Claims) (db.User, error) {
	o := c.Settings()
	role, groupErr := groupRole(c, cl)

	l := db.OIDCLogin{
		Issuer: o.Issuer, ClientID: o.ClientID, Subject: cl.Subject, Email: cl.Email, MapsGroups: c.MapsGroups(),
		Role: role, MaxUsers: MaxNumUsers, MaxSessionsPerUser: MaxSessionsPerUser,
	}

	var unlinked error

	email, ok := normalEmail(cl.Email)

	switch {
	case !ok:
		unlinked = refuse(OIDCNotSetUp, "the identity provider gave no email address")
	case !c.TrustsEmail(cl):
		unlinked = refuse(OIDCEmailNotVerified, "the identity provider has not verified %s", email)
	default:
		l.LinkEmail = email
	}

	raw, s := a.newSession(db.SessionOIDC, o.SessionLifetime)
	l.Session = s

	res, err := a.cfg.Auth.LogInWithOIDC(r.Context(), l)

	switch {
	case errors.Is(err, db.ErrOIDCDisabled):
		return db.User{}, refuse(OIDCUnavailable, "%v", oidc.ErrDisabled)
	case errors.Is(err, db.ErrOIDCChanged):
		return db.User{}, refuse(OIDCFailed, "the OIDC settings changed during the login")
	case errors.Is(err, db.ErrNotLinked):
		return db.User{}, unlinked
	case errors.Is(err, db.ErrNoUser):
		return db.User{}, refuse(OIDCNotSetUp, "no user has the email %s", email)
	case errors.Is(err, db.ErrNoRole):
		return db.User{}, groupErr
	case errors.Is(err, db.ErrLinkedElsewhere):
		return db.User{}, refuse(OIDCLinkedElsewhere, "%s is linked to another account at the identity provider", email)
	case errors.Is(err, db.ErrLinkRequired):
		return db.User{}, refuse(OIDCLinkRequired, "%s has a password, so the account must be linked from the profile", email)
	case errors.Is(err, db.ErrTooManyUsers):
		return db.User{}, refuse(OIDCTooManyUsers, "%d users exist", MaxNumUsers)
	case err != nil:
		return db.User{}, err
	}

	u := res.User

	switch {
	case res.Created:
		a.audit(r, "create_user", u.Email, fmt.Sprintf("User %s created from the identity provider with role %d", u.Email,
			u.Role))
	case res.Linked:
		a.audit(r, "link_user_oidc", u.Email, "User linked to the identity provider account "+cl.Subject)
	}

	switch {
	case res.RoleKept:
		a.audit(r, "update_user", u.Email, fmt.Sprintf("Role %d from the identity provider not applied to %s, the last admin with a password", role, u.Email))
	case res.RoleChanged():
		a.audit(r, "update_user", u.Email, fmt.Sprintf("Role of %s set to %d from the identity provider", u.Email, u.Role))
	}

	a.replaceSessionCookie(w, r, raw, s.ExpiresAt)

	return u, nil
}

func groupRole(c *oidc.Client, cl oidc.Claims) (db.Role, error) {
	if !c.MapsGroups() {
		return 0, nil
	}

	if cl.GroupsOverage {
		return 0, refuse(OIDCGroupsOverage, "%v", oidc.ErrOverage)
	}

	role, err := c.RoleFor(cl.Groups)

	switch {
	case errors.Is(err, oidc.ErrConflict):
		return 0, refuse(OIDCRoleConflict, "%v: %s", err, listGroups(cl.Groups))
	case err != nil && len(cl.Groups) == 0:
		return 0, refuse(OIDCNoGroup, "the user has no groups")
	case err != nil:
		return 0, refuse(OIDCNoGroup, "none of the user's %d groups is mapped to a role: %s", len(cl.Groups), listGroups(cl.Groups))
	}

	return role, nil
}

func (a *auth) oidcDone(w http.ResponseWriter, r *http.Request, who string, link bool, err error) {
	outcome, target, failure := OIDCSuccess, "/", "/login?"
	if link {
		target, failure = "/profile", "/profile?"
	}

	var refusal oidcRefusal

	switch {
	case err == nil && link:
	case err == nil:
		a.audit(r, "auth_oidc_login", who, "User logged in through OIDC")
	case errors.Is(err, errNoLogin):
		outcome = OIDCFailed

		a.cfg.Logger.DebugContext(r.Context(), "OIDC callback with no login in progress")
	case errors.As(err, &refusal):
		outcome = refusal.outcome
		a.audit(r, "auth_oidc_login", who, "User failed to log in through OIDC: "+refusal.Error())
	default:
		outcome = OIDCError

		a.cfg.Logger.ErrorContext(r.Context(), "OIDC login failed", slog.Any("error", err))
		a.audit(r, "auth_oidc_login", who, "User failed to log in through OIDC: internal error")
	}

	a.cfg.Requests.oidcLogin(outcome)

	if outcome != OIDCSuccess {
		target = failure + url.Values{"error": {outcome}}.Encode()
	}

	http.Redirect(w, r, target, http.StatusSeeOther)
}

func actor(cl oidc.Claims) string {
	if cl.Email != "" {
		return cl.Email
	}

	return cl.Subject
}

func listGroups(groups []string) string {
	shown := groups[:min(len(groups), maxListedGroups)]
	quoted := make([]string, len(shown))

	for i, g := range shown {
		if len(g) > maxListedGroupBytes {
			g = strings.ToValidUTF8(g[:maxListedGroupBytes], "") + "…"
		}

		quoted[i] = strconv.Quote(g)
	}

	list := strings.Join(quoted, ", ")
	if more := len(groups) - len(shown); more > 0 {
		list += fmt.Sprintf(", and %d more", more)
	}

	return list
}

func clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}

		return r
	}, s)

	if len(s) > maxErrorDetail {
		s = strings.ToValidUTF8(s[:maxErrorDetail], "")
	}

	return s
}
