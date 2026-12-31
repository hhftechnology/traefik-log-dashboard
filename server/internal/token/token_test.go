package token

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
)

// sample is shaped like a token; it opens nothing.
var sample = Prefix + "_0123456789abcdef_" + strings.Repeat("A", secretLen)

func TestParseAcceptsOnlyTheTokenFormat(t *testing.T) {
	id, secret, ok := parse(sample)
	if !ok || id != "0123456789abcdef" || secret != strings.Repeat("A", secretLen) {
		t.Fatalf("parse(sample) = %q %q %v", id, secret, ok)
	}
	for name, v := range map[string]string{
		"empty":         "",
		"no prefix":     "xyz_0123456789abcdef_" + strings.Repeat("A", secretLen),
		"short secret":  Prefix + "_0123456789abcdef_" + strings.Repeat("A", secretLen-1),
		"long secret":   sample + "A",
		"upper-case id": Prefix + "_0123456789ABCDEF_" + strings.Repeat("A", secretLen),
		"non-hex id":    Prefix + "_0123456789abcdeg_" + strings.Repeat("A", secretLen),
		"bad separator": Prefix + "_0123456789abcdef-" + strings.Repeat("A", secretLen),
		"bad secret":    Prefix + "_0123456789abcdef_" + strings.Repeat("A", secretLen-1) + "*",
	} {
		if _, _, ok := parse(v); ok {
			t.Errorf("%s: parse accepted %q", name, v)
		}
	}
}

func TestFromRequestHeaders(t *testing.T) {
	other := Prefix + "_1123456789abcdef_" + strings.Repeat("B", secretLen)
	for name, c := range map[string]struct {
		auth, alt string
		want      string
		err       error
	}{
		"nothing":                {err: ErrNoToken},
		"bearer":                 {auth: "Bearer " + sample, want: sample},
		"bearer any case":        {auth: "bEaReR " + sample, want: sample},
		"alternate header":       {alt: sample, want: sample},
		"basic and alternate":    {auth: "Basic c3ludGhldGljOnN5bnRoZXRpYw==", alt: sample, want: sample},
		"basic alone":            {auth: "Basic c3ludGhldGljOnN5bnRoZXRpYw==", err: ErrNoToken},
		"proxy bearer alone":     {auth: "Bearer synthetic-proxy-credential", err: ErrNoToken},
		"proxy bearer and token": {auth: "Bearer synthetic-proxy-credential", alt: sample, want: sample},
		"same in both":           {auth: "Bearer " + sample, alt: sample, want: sample},
		"different in both":      {auth: "Bearer " + sample, alt: other, err: auth.ErrCredentialConflict},
	} {
		r := httptest.NewRequest("GET", "/api/v1/users", nil)
		if c.auth != "" {
			r.Header.Set("Authorization", c.auth)
		}
		if c.alt != "" {
			r.Header.Set(Header, c.alt)
		}
		got, err := fromRequest(r)
		if !errors.Is(err, c.err) || got != c.want {
			t.Errorf("%s: got %q, %v; want %q, %v", name, got, err, c.want, c.err)
		}
		if present := Present(r); present != !errors.Is(c.err, ErrNoToken) {
			t.Errorf("%s: Present = %v", name, present)
		}
	}
	if !errors.Is(auth.ErrCredentialConflict, auth.ErrUnauthenticated) || !errors.Is(ErrNoToken, auth.ErrUnauthenticated) {
		t.Fatal("token errors must read as unauthenticated")
	}
}
