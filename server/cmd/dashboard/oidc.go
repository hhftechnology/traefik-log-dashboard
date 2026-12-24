package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// newOIDC prepares OpenID Connect sign-in when an issuer is configured,
// and returns nil otherwise. Only a client secret file that can't be read
// is an error; a provider that can't be reached is retried in the
// background while local sign-in works.
func newOIDC(cfg config.Config, s store.Store, accounts *identity.Service, log *slog.Logger) (*identity.OIDC, error) {
	o := cfg.OIDC()
	if !o.Enabled() {
		return nil, nil
	}
	secret := ""
	if o.ClientSecretFile != "" {
		data, err := os.ReadFile(o.ClientSecretFile)
		if err != nil {
			// The path is the operator's own setting, not a credential.
			return nil, fmt.Errorf("DASHBOARD_OIDC_CLIENT_SECRET_FILE can't be read: %w", errors.Unwrap(err))
		}
		if secret = strings.TrimSpace(string(data)); secret == "" {
			return nil, errors.New("DASHBOARD_OIDC_CLIENT_SECRET_FILE is empty")
		}
	}
	return identity.NewOIDC(identity.OIDCOptions{
		Config: identity.OIDCConfig{
			Issuer: o.Issuer, ClientID: o.ClientID, ClientSecret: secret, Scopes: o.Scopes,
			GroupsClaim: o.GroupsClaim, RoleMap: o.RoleMap, AutoCreate: o.AutoCreate,
			RedirectURL: o.CallbackURL(), PostLogoutURL: o.PublicURL + "/", BasePath: cfg.UI().BasePath,
			MobileRedirects: o.MobileRedirects,
		},
		Store: s.OIDC(), Users: s.Users(), Sessions: accounts.Sessions, Logger: log, Audit: accounts.Audit,
	})
}
