package storetest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// codeHashes returns n made-up recovery code hashes with a prefix.
func codeHashes(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = idHash(fmt.Sprintf("synthetic-code-%s-%d", prefix, i))
	}
	return out
}

func testSecondFactorsTOTP(t *testing.T, s store.Store) {
	ctx := context.Background()
	sf := s.SecondFactors()
	u := must(s.Users().Create(ctx, store.NewUser{Username: "dora", Role: store.RoleViewer, PasswordHash: "h"}))(t)
	if u.SecondFactor {
		t.Fatal("a new user has a second factor")
	}
	isErr(t, store.ErrNotFound)(sf.TOTP(ctx, u.ID))
	isErr(t, store.ErrNotFound)(nil, sf.BeginTOTP(ctx, "usr_missing", "ct", "k1", time.Now()))
	isErr(t, store.ErrInvalid)(nil, sf.BeginTOTP(ctx, u.ID, "", "k1", time.Now()))
	isErr(t, store.ErrNotFound)(nil, sf.AcceptTOTPStep(ctx, u.ID, 5))

	at := time.Date(2026, 12, 23, 10, 0, 0, 123456789, time.UTC)
	ok(t, sf.BeginTOTP(ctx, u.ID, "ct-1", "k1", at))
	ok(t, sf.BeginTOTP(ctx, u.ID, "ct-2", "k1", at.Add(time.Second)))
	got := must(sf.TOTP(ctx, u.ID))(t)
	if got.Confirmed() || got.PendingCiphertext != "ct-2" || got.PendingKeyID != "k1" || got.PendingCreatedAt == nil ||
		!got.PendingCreatedAt.Equal(at.Add(time.Second).Truncate(time.Microsecond)) {
		t.Fatalf("pending enrollment = %+v", got)
	}
	if u := must(s.Users().Get(ctx, u.ID))(t); u.SecondFactor {
		t.Fatal("a pending enrollment counts as a second factor")
	}
	// An unconfirmed enrollment accepts no code.
	isErr(t, store.ErrNotFound)(nil, sf.AcceptTOTPStep(ctx, u.ID, 5))
	isErr(t, store.ErrConflict)(nil, sf.ConfirmTOTP(ctx, u.ID, "ct-1", 100, at, codeHashes("a", 2)))
	ok(t, sf.ConfirmTOTP(ctx, u.ID, "ct-2", 100, at, codeHashes("a", store.RecoveryCodeCount)))
	got = must(sf.TOTP(ctx, u.ID))(t)
	if !got.Confirmed() || got.SecretCiphertext != "ct-2" || got.KeyID != "k1" || got.LastStep != 100 ||
		got.PendingCiphertext != "" || got.PendingCreatedAt != nil || !got.ConfirmedAt.Equal(at.Truncate(time.Microsecond)) {
		t.Fatalf("confirmed enrollment = %+v", got)
	}
	isErr(t, store.ErrNotFound)(nil, sf.ConfirmTOTP(ctx, u.ID, "ct-2", 101, at, nil))
	if u := must(s.Users().Get(ctx, u.ID))(t); !u.SecondFactor {
		t.Fatal("a confirmed enrollment is not shown on the user")
	}
	if c := must(s.Users().Credential(ctx, "dora"))(t); !c.User.SecondFactor {
		t.Fatal("the credential does not show the second factor")
	}

	// Steps only move forward.
	isErr(t, store.ErrConflict)(nil, sf.AcceptTOTPStep(ctx, u.ID, 100))
	isErr(t, store.ErrConflict)(nil, sf.AcceptTOTPStep(ctx, u.ID, 99))
	ok(t, sf.AcceptTOTPStep(ctx, u.ID, 101))
	isErr(t, store.ErrConflict)(nil, sf.AcceptTOTPStep(ctx, u.ID, 101))

	// Re-enrollment keeps the confirmed secret until it is confirmed.
	ok(t, sf.BeginTOTP(ctx, u.ID, "ct-3", "k2", at))
	got = must(sf.TOTP(ctx, u.ID))(t)
	if got.SecretCiphertext != "ct-2" || got.PendingCiphertext != "ct-3" || got.LastStep != 101 {
		t.Fatalf("re-enrollment replaced the secret early: %+v", got)
	}
	if n := must(sf.SecretsNotUnder(ctx, "k1"))(t); n != 1 {
		t.Fatalf("secrets not under k1 = %d, want 1 (the pending one)", n)
	}
	if n := must(sf.SecretsNotUnder(ctx, ""))(t); n != 1 {
		t.Fatalf("secrets under no key = %d, want 1", n)
	}
	ok(t, sf.ConfirmTOTP(ctx, u.ID, "ct-3", 200, at, codeHashes("b", store.RecoveryCodeCount)))
	if n := must(sf.SecretsNotUnder(ctx, "k2"))(t); n != 0 {
		t.Fatalf("secrets not under k2 = %d, want 0", n)
	}

	ok(t, sf.DisableTOTP(ctx, u.ID))
	isErr(t, store.ErrNotFound)(nil, sf.DisableTOTP(ctx, u.ID))
	isErr(t, store.ErrNotFound)(sf.TOTP(ctx, u.ID))
	if n := must(sf.RecoveryCodesLeft(ctx, u.ID))(t); n != 0 {
		t.Fatalf("codes left after disable = %d", n)
	}
	if u := must(s.Users().Get(ctx, u.ID))(t); u.SecondFactor {
		t.Fatal("the second factor is still shown after disable")
	}

	// Deleting the user removes the enrollment and its codes.
	other := must(s.Users().Create(ctx, store.NewUser{Username: "eve", Role: store.RoleViewer, PasswordHash: "h"}))(t)
	ok(t, sf.BeginTOTP(ctx, other.ID, "ct-e", "k1", at))
	ok(t, sf.ConfirmTOTP(ctx, other.ID, "ct-e", 1, at, codeHashes("e", 3)))
	ok(t, s.Users().Delete(ctx, other.ID))
	isErr(t, store.ErrNotFound)(sf.TOTP(ctx, other.ID))
	if n := must(sf.RecoveryCodesLeft(ctx, other.ID))(t); n != 0 {
		t.Fatalf("codes left after delete = %d", n)
	}
}

func testRecoveryCodes(t *testing.T, s store.Store) {
	ctx := context.Background()
	sf := s.SecondFactors()
	u := must(s.Users().Create(ctx, store.NewUser{Username: "fay", Role: store.RoleViewer, PasswordHash: "h"}))(t)
	at := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)
	first := codeHashes("first", store.RecoveryCodeCount)
	isErr(t, store.ErrNotFound)(nil, sf.ReplaceRecoveryCodes(ctx, u.ID, first, at))
	ok(t, sf.BeginTOTP(ctx, u.ID, "ct", "k1", at))
	isErr(t, store.ErrNotFound)(nil, sf.ReplaceRecoveryCodes(ctx, u.ID, first, at))
	ok(t, sf.ConfirmTOTP(ctx, u.ID, "ct", 1, at, first))
	if n := must(sf.RecoveryCodesLeft(ctx, u.ID))(t); n != store.RecoveryCodeCount {
		t.Fatalf("codes left = %d", n)
	}

	used := at.Add(time.Minute)
	ok(t, sf.UseRecoveryCode(ctx, u.ID, first[0], used))
	isErr(t, store.ErrNotFound)(nil, sf.UseRecoveryCode(ctx, u.ID, first[0], used))
	isErr(t, store.ErrNotFound)(nil, sf.UseRecoveryCode(ctx, u.ID, idHash("unknown"), used))
	if n := must(sf.RecoveryCodesLeft(ctx, u.ID))(t); n != store.RecoveryCodeCount-1 {
		t.Fatalf("codes left after one use = %d", n)
	}
	if got := must(sf.TOTP(ctx, u.ID))(t); got.RecoveryCodeUsedAt == nil || !got.RecoveryCodeUsedAt.Equal(used) {
		t.Fatalf("recovery code use not recorded: %+v", got.RecoveryCodeUsedAt)
	}

	// Concurrent use of one code: exactly one caller wins.
	const callers = 20
	var wg sync.WaitGroup
	results := make([]error, callers)
	for i := range callers {
		wg.Go(func() { results[i] = sf.UseRecoveryCode(ctx, u.ID, first[1], used) })
	}
	wg.Wait()
	wins := 0
	for _, err := range results {
		switch {
		case err == nil:
			wins++
		case !errors.Is(err, store.ErrNotFound):
			t.Fatalf("concurrent use: %v", err)
		}
	}
	if wins != 1 {
		t.Fatalf("%d of %d concurrent uses of one code succeeded, want 1", wins, callers)
	}

	// Regenerating invalidates every earlier code, used or not.
	second := codeHashes("second", store.RecoveryCodeCount)
	ok(t, sf.ReplaceRecoveryCodes(ctx, u.ID, second, at))
	isErr(t, store.ErrNotFound)(nil, sf.UseRecoveryCode(ctx, u.ID, first[2], used))
	if n := must(sf.RecoveryCodesLeft(ctx, u.ID))(t); n != store.RecoveryCodeCount {
		t.Fatalf("codes left after regenerate = %d", n)
	}
	ok(t, sf.UseRecoveryCode(ctx, u.ID, second[2], used))
	// The same hash may belong to two users without either one's use
	// touching the other's.
	v := must(s.Users().Create(ctx, store.NewUser{Username: "gil", Role: store.RoleViewer, PasswordHash: "h"}))(t)
	ok(t, sf.BeginTOTP(ctx, v.ID, "ct", "k1", at))
	ok(t, sf.ConfirmTOTP(ctx, v.ID, "ct", 1, at, second[:1]))
	ok(t, sf.UseRecoveryCode(ctx, v.ID, second[0], used))
	ok(t, sf.UseRecoveryCode(ctx, u.ID, second[0], used))
}
