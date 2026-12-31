package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storeopen"
)

const adminUsage = `usage:
  dashboard admin reset-password --user NAME
                                    give NAME a new random password, print it once
                                    and end all of NAME's sessions
Run it where the dashboard's state directory and store are reachable, with the
same environment as the server; it never runs over HTTP.`

// runAdmin runs "dashboard admin ...": recovery for someone who controls
// the installation, such as an administrator who lost their password.
func runAdmin(ctx context.Context, cfg config.Config, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "reset-password" {
		_, _ = fmt.Fprintln(stderr, adminUsage)
		return 2
	}
	fs := newFlags("admin reset-password", stderr)
	fs.Usage = func() { _, _ = fmt.Fprintln(stderr, adminUsage) }
	user := fs.String("user", "", "the username whose password to reset")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 || *user == "" {
		fs.Usage()
		return 2
	}
	st, code := inspectState(cfg, stderr)
	if st == nil {
		return code
	}
	s, _, err := storeopen.Open(ctx, cfg.Store(), st.Dir, st.Marker.InstallID)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "store can't be opened:", store.PublicMessage(err))
		return 1
	}
	defer func() { _ = s.Close() }()
	accounts := identity.NewAccounts(identity.AccountsOptions{Users: s.Users()})
	password, u, err := accounts.ResetPassword(ctx, *user)
	switch {
	case errors.Is(err, store.ErrNotFound):
		_, _ = fmt.Fprintf(stderr, "no user is named %q\n", *user)
		return 1
	case err != nil:
		_, _ = fmt.Fprintln(stderr, "password reset failed:", store.PublicMessage(err))
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "The password of %s is reset and all of its sessions are ended.\n", u.Username)
	_, _ = fmt.Fprintf(stdout, "New password, shown only this once: %s\n", password)
	_, _ = fmt.Fprintln(stdout, "Sign in with it, then change it under your account.")
	if u.Disabled {
		_, _ = fmt.Fprintln(stdout, "The account is disabled; an administrator has to enable it before it can sign in.")
	}
	return 0
}

// sessionOptions turns the configured session settings into the session
// manager's options.
func sessionOptions(cfg config.Config) session.Options {
	s := cfg.Session()
	secure := session.SecureAuto
	switch s.CookieSecure {
	case config.CookieSecureAlways:
		secure = session.SecureAlways
	case config.CookieSecureNever:
		secure = session.SecureNever
	}
	return session.Options{
		IdleTimeout: s.IdleTimeout,
		MaxAge:      s.MaxAge,
		Cookie:      session.CookieOptions{BasePath: cfg.UI().BasePath, Secure: secure},
	}
}
