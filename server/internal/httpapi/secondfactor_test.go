package httpapi_test

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // RFC 6238 test authenticator
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
)

// totpAt acts as the authenticator app: the RFC 6238 code (SHA-1, 30 s,
// 6 digits) for secret at t.
func totpAt(secret []byte, t time.Time) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(t.Unix()/30)) //nolint:gosec // test times are positive
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:off+4])&0x7fffffff)%1_000_000)
}

func decodeBody[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	return v
}

// enrollAdmin turns on an authenticator for the administrator over the
// API and returns its base32 secret, its bytes and the recovery codes.
func enrollAdmin(t *testing.T, x *site, c *clock, cookies []*http.Cookie) (string, []byte, []string) {
	t.Helper()
	w := x.do(t, http.MethodPost, "/api/v1/me/totp", map[string]string{"password": adminPassword}, cookies)
	if w.Code != http.StatusCreated || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("start enrollment = %d %q %s", w.Code, w.Header().Get("Cache-Control"), w.Body)
	}
	e := decodeBody[gen.TotpEnrollment](t, w.Body.Bytes())
	if !strings.HasPrefix(e.OtpauthUri, "otpauth://totp/") || e.Secret == nil || len(*e.Secret) != 32 {
		t.Fatalf("enrollment = %+v", e)
	}
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(*e.Secret)
	if err != nil {
		t.Fatal(err)
	}
	w = x.do(t, http.MethodPost, "/api/v1/me/totp/confirm", map[string]string{"totpCode": "000000"}, cookies)
	if w.Code != http.StatusUnprocessableEntity || errorBody(t, w).Details == nil {
		t.Fatalf("confirm with a wrong code = %d %s", w.Code, w.Body)
	}
	w = x.do(t, http.MethodPost, "/api/v1/me/totp/confirm", map[string]string{"totpCode": totpAt(secret, c.now())}, cookies)
	if w.Code != http.StatusOK {
		t.Fatalf("confirm = %d %s", w.Code, w.Body)
	}
	codes := decodeBody[gen.RecoveryCodes](t, w.Body.Bytes()).Codes
	if len(codes) != 10 {
		t.Fatalf("%d recovery codes", len(codes))
	}
	c.add(identity.TOTPPeriod)
	return *e.Secret, secret, codes
}

func TestTOTPSignInOverHTTP(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 23, 12, 0, 5, 0, time.UTC)}
	x := newSite(t, siteOptions{clock: c})
	admin := x.signIn(t, adminName, adminPassword)
	text, secret, codes := enrollAdmin(t, x, c, admin)

	w := x.do(t, http.MethodGet, "/api/v1/me/totp", nil, admin)
	st := decodeBody[gen.TotpStatus](t, w.Body.Bytes())
	if w.Code != http.StatusOK || !st.Enabled || st.EnrollmentPending || st.RecoveryCodesRemaining != 10 || !st.ConfirmedAt.IsSpecified() {
		t.Fatalf("status = %d %+v", w.Code, st)
	}

	// The password alone answers 202 with a challenge cookie, and no session.
	w = x.trySignIn(t, adminName, adminPassword)
	if w.Code != http.StatusAccepted {
		t.Fatalf("password alone = %d %s", w.Code, w.Body)
	}
	ch := decodeBody[gen.SignInChallenge](t, w.Body.Bytes())
	if ch.SecondFactor != "required" || len(ch.Methods) != 2 {
		t.Fatalf("challenge = %+v", ch)
	}
	challenge := cookieByName(w.Result().Cookies(), session.ChallengeCookieName)
	if challenge == nil || !challenge.HttpOnly || challenge.SameSite != http.SameSiteStrictMode || challenge.MaxAge <= 0 || challenge.MaxAge > 300 {
		t.Fatalf("challenge cookie = %+v", challenge)
	}
	if cookieByName(w.Result().Cookies(), session.CookieName) != nil {
		t.Fatal("the password alone set a session cookie")
	}
	if strings.Contains(w.Body.String(), challenge.Value) {
		t.Fatal("the challenge secret is in the body")
	}

	// Without the cookie, with both codes, or with a wrong code: refused.
	w = x.do(t, http.MethodPost, "/api/v1/sessions/second-factor", map[string]string{"totpCode": "000000"}, nil)
	if w.Code != http.StatusUnauthorized || errorBody(t, w).Error != "sign_in_expired" {
		t.Fatalf("no challenge = %d %s", w.Code, w.Body)
	}
	both := map[string]string{"totpCode": "000000", "recoveryCode": codes[0]}
	if w = x.do(t, http.MethodPost, "/api/v1/sessions/second-factor", both, []*http.Cookie{challenge}); w.Code != http.StatusBadRequest {
		t.Fatalf("both codes = %d %s", w.Code, w.Body)
	}
	w = x.do(t, http.MethodPost, "/api/v1/sessions/second-factor", map[string]string{"totpCode": "000000"}, []*http.Cookie{challenge})
	if w.Code != http.StatusUnauthorized || errorBody(t, w).Error != "second_factor_invalid" {
		t.Fatalf("wrong code = %d %s", w.Code, w.Body)
	}
	w = x.do(t, http.MethodPost, "/api/v1/sessions/second-factor",
		map[string]string{"totpCode": totpAt(secret, c.now())}, []*http.Cookie{challenge})
	if w.Code != http.StatusCreated {
		t.Fatalf("second step = %d %s", w.Code, w.Body)
	}
	if s := cookieByName(w.Result().Cookies(), session.CookieName); s == nil || s.Value == "" {
		t.Fatal("the second step set no session cookie")
	}
	if cleared := cookieByName(w.Result().Cookies(), session.ChallengeCookieName); cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("challenge cookie not expired: %+v", cleared)
	}
	sess := decodeBody[gen.Session](t, w.Body.Bytes())
	if sess.User == nil || sess.User.Username != adminName {
		t.Fatalf("session = %+v", sess)
	}

	// One request with a recovery code signs in, once.
	in := map[string]string{"username": adminName, "password": adminPassword, "recoveryCode": codes[0]}
	if w = x.do(t, http.MethodPost, "/api/v1/sessions", in, nil); w.Code != http.StatusCreated {
		t.Fatalf("one-step recovery code = %d %s", w.Code, w.Body)
	}
	if w = x.do(t, http.MethodPost, "/api/v1/sessions", in, nil); w.Code != http.StatusUnauthorized || errorBody(t, w).Error != "second_factor_invalid" {
		t.Fatalf("reused recovery code = %d %s", w.Code, w.Body)
	}
	for _, s := range []string{text, "otpauth", codes[0], challenge.Value} {
		if strings.Contains(x.logs.String(), s) {
			t.Fatalf("the log holds a secret or a code: %q", s)
		}
	}
}

func TestTOTPAccountOperationsOverHTTP(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 23, 12, 0, 5, 0, time.UTC)}
	x := newSite(t, siteOptions{clock: c})
	admin := x.signIn(t, adminName, adminPassword)
	user := x.createUser(t, admin, userName, userPassword)
	if user.TotpEnabled {
		t.Fatal("a new user shows an authenticator")
	}
	// Without an authenticator there is nothing to regenerate.
	if w := x.do(t, http.MethodPost, "/api/v1/me/recovery-codes", map[string]string{"totpCode": "123456"}, admin); w.Code != http.StatusConflict {
		t.Fatalf("regenerate without an authenticator = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodPost, "/api/v1/me/totp", map[string]string{"password": newPassword}, admin); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("enroll with a wrong password = %d %s", w.Code, w.Body)
	}
	_, secret, _ := enrollAdmin(t, x, c, admin)

	w := x.do(t, http.MethodPost, "/api/v1/me/recovery-codes", map[string]string{"totpCode": totpAt(secret, c.now())}, admin)
	if w.Code != http.StatusOK || len(decodeBody[gen.RecoveryCodes](t, w.Body.Bytes()).Codes) != 10 {
		t.Fatalf("regenerate = %d %s", w.Code, w.Body)
	}
	c.add(identity.TOTPPeriod)

	// The administrator's account shows the authenticator; only
	// administrators reset one.
	page := x.do(t, http.MethodGet, "/api/v1/users", nil, admin)
	var adminID string
	for _, u := range decodeBody[gen.UserPage](t, page.Body.Bytes()).Items {
		if u.Username == adminName {
			adminID = u.Id
			if !u.TotpEnabled {
				t.Fatal("the administrator's totpEnabled is false")
			}
		}
	}
	viewer := x.signIn(t, userName, userPassword)
	if w := x.do(t, http.MethodDelete, "/api/v1/users/"+adminID+"/totp", nil, viewer); w.Code != http.StatusForbidden {
		t.Fatalf("viewer resets = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodDelete, "/api/v1/users/"+user.Id+"/totp", nil, admin); w.Code != http.StatusNotFound {
		t.Fatalf("reset without an authenticator = %d %s", w.Code, w.Body)
	}

	// Disable: a wrong code names its field; a right one removes it.
	w = x.do(t, http.MethodPost, "/api/v1/me/totp/disable", map[string]string{"password": adminPassword, "totpCode": "000000"}, admin)
	if w.Code != http.StatusUnprocessableEntity || (*errorBody(t, w).Details)["field"] != "totpCode" {
		t.Fatalf("disable with a wrong code = %d %s", w.Code, w.Body)
	}
	w = x.do(t, http.MethodPost, "/api/v1/me/totp/disable", map[string]string{"password": adminPassword, "totpCode": totpAt(secret, c.now())}, admin)
	if w.Code != http.StatusNoContent {
		t.Fatalf("disable = %d %s", w.Code, w.Body)
	}
	if w := x.trySignIn(t, adminName, adminPassword); w.Code != http.StatusCreated {
		t.Fatalf("sign-in after disable = %d %s", w.Code, w.Body)
	}

	// An administrator's reset ends the user's sessions.
	c.add(identity.TOTPPeriod)
	enrollAdmin(t, x, c, admin)
	other := x.createUser(t, admin, "synthetic-admin-2", newPassword)
	if w := x.do(t, http.MethodPatch, "/api/v1/users/"+other.Id, map[string]string{"role": "admin"}, admin); w.Code != http.StatusOK {
		t.Fatalf("promote = %d %s", w.Code, w.Body)
	}
	second := x.signIn(t, "synthetic-admin-2", newPassword)
	if w := x.do(t, http.MethodDelete, "/api/v1/users/"+adminID+"/totp", nil, second); w.Code != http.StatusNoContent {
		t.Fatalf("reset = %d %s", w.Code, w.Body)
	}
	if code := status(t, x, http.MethodGet, "/api/v1/sessions/current", admin); code != http.StatusUnauthorized {
		t.Fatalf("the reset user's session answers %d, want 401", code)
	}
}

func TestSecondFactorRouteIsPublicButAccountRoutesNeedSession(t *testing.T) {
	x := newSite(t)
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/me/totp"},
		{http.MethodPost, "/api/v1/me/totp"},
		{http.MethodPost, "/api/v1/me/totp/confirm"},
		{http.MethodPost, "/api/v1/me/totp/disable"},
		{http.MethodPost, "/api/v1/me/recovery-codes"},
		{http.MethodDelete, "/api/v1/users/usr_x/totp"},
	} {
		if code := status(t, x, r.method, r.path, nil); code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session = %d, want 401", r.method, r.path, code)
		}
	}
	w := x.do(t, http.MethodPost, "/api/v1/sessions/second-factor", map[string]string{"totpCode": "123456"}, nil)
	if w.Code != http.StatusUnauthorized || errorBody(t, w).Error != "sign_in_expired" {
		t.Fatalf("second step without a challenge = %d %s", w.Code, w.Body)
	}
}
