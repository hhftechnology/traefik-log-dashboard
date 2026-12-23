// Package archive is the opt-in raw request archive (T12.4). It is off by
// default. When an administrator turns it on, every ingested request is
// redacted to a short list of fields and stored with the ingest batch, so
// a request is archived exactly once, and kept within an age and a byte
// budget, whichever is reached first. Analytics and the live log stream
// never depend on it: when the archive is off, full, short of disk or
// failing, ingestion goes on and the archive only counts what it dropped.
package archive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Client address modes.
const (
	ClientNone      = "none"
	ClientTruncated = "truncated"
	ClientFull      = "full"
)

// Day is 24 hours.
const Day = 24 * time.Hour

// Settings say whether and how requests are archived.
type Settings struct {
	Enabled bool
	// MaxAge is how long records are kept; MaxBytes how many bytes of
	// records, as Size counts them. Records go when either is reached.
	MaxAge   time.Duration
	MaxBytes int64
	// ClientAddress is ClientNone, ClientTruncated or ClientFull.
	ClientAddress string
	// QueryString stores query strings with every value redacted.
	QueryString bool
}

// Defaults: off, 3 days, 1 GiB, no client addresses, no query strings.
var Defaults = Settings{MaxAge: 3 * Day, MaxBytes: 1 << 30, ClientAddress: ClientNone}

// Bounds of the budgets.
const (
	MinAge   = time.Hour
	MaxAge   = 7 * Day
	MinBytes = 16 << 20
	MaxBytes = 1 << 40
)

// Field names, as the API spells them.
const (
	FieldEnabled       = "enabled"
	FieldMaxAge        = "maxAgeMs"
	FieldMaxBytes      = "maxBytes"
	FieldClientAddress = "clientAddress"
	FieldQueryString   = "storeQueryString"
)

// SettingsError is a value that cannot be used.
type SettingsError struct{ Field, Reason string }

func (e *SettingsError) Error() string { return e.Field + ": " + e.Reason }

// Validate checks every value against its bounds.
func (s Settings) Validate() error {
	switch {
	case s.MaxAge < MinAge || s.MaxAge > MaxAge || s.MaxAge%time.Millisecond != 0:
		return &SettingsError{FieldMaxAge, fmt.Sprintf("want %d to %d milliseconds", MinAge.Milliseconds(), MaxAge.Milliseconds())}
	case s.MaxBytes < MinBytes || s.MaxBytes > MaxBytes:
		return &SettingsError{FieldMaxBytes, fmt.Sprintf("want %d to %d bytes", int64(MinBytes), int64(MaxBytes))}
	case s.ClientAddress != ClientNone && s.ClientAddress != ClientTruncated && s.ClientAddress != ClientFull:
		return &SettingsError{FieldClientAddress, "want none, truncated or full"}
	}
	return nil
}

// Fixed are the values the environment sets (DASHBOARD_ARCHIVE_ENABLED,
// _MAX_AGE and _MAX_BYTES); they cannot be changed through the API.
type Fixed struct {
	Enabled  *bool
	MaxAge   time.Duration // 0: not set
	MaxBytes int64         // 0: not set
}

// ErrFixed means a value is set by an environment variable.
var ErrFixed = errors.New("archive: value is fixed by the environment")

// FixedError names the field the environment fixes. It matches ErrFixed.
type FixedError struct{ Field string }

func (e *FixedError) Error() string { return ErrFixed.Error() + ": " + e.Field }

// Unwrap returns ErrFixed.
func (e *FixedError) Unwrap() error { return ErrFixed }

// Patch changes the values that are not nil.
type Patch struct {
	Enabled       *bool
	MaxAge        *time.Duration
	MaxBytes      *int64
	ClientAddress *string
	QueryString   *bool
}

// Empty reports whether p changes nothing.
func (p Patch) Empty() bool {
	return p.Enabled == nil && p.MaxAge == nil && p.MaxBytes == nil && p.ClientAddress == nil && p.QueryString == nil
}

// SettingsKey is the settings key the administrator's values are stored
// under; PurgeKey holds a purge that has not finished.
const (
	SettingsKey = "archive"
	PurgeKey    = "archive_purge"
)

type stored struct {
	Enabled       *bool   `json:"enabled,omitempty"`
	MaxAgeMs      *int64  `json:"maxAgeMs,omitempty"`
	MaxBytes      *int64  `json:"maxBytes,omitempty"`
	ClientAddress *string `json:"clientAddress,omitempty"`
	QueryString   *bool   `json:"storeQueryString,omitempty"`
}

// SettingsStore reads and changes the settings: the environment's values
// first, then the stored ones, then Defaults.
type SettingsStore struct {
	Store store.Settings
	Fixed Fixed
}

// FixedFields names the values the environment sets.
func (s *SettingsStore) FixedFields() []string {
	var out []string
	if s.Fixed.Enabled != nil {
		out = append(out, FieldEnabled)
	}
	if s.Fixed.MaxAge != 0 {
		out = append(out, FieldMaxAge)
	}
	if s.Fixed.MaxBytes != 0 {
		out = append(out, FieldMaxBytes)
	}
	return out
}

func (s *SettingsStore) base() Settings {
	b := Defaults
	if s.Fixed.Enabled != nil {
		b.Enabled = *s.Fixed.Enabled
	}
	if s.Fixed.MaxAge != 0 {
		b.MaxAge = s.Fixed.MaxAge
	}
	if s.Fixed.MaxBytes != 0 {
		b.MaxBytes = s.Fixed.MaxBytes
	}
	return b
}

// Get returns the settings in effect. A stored value that cannot be used
// is ignored with the rest of the stored values: the archive stays as the
// environment and the defaults say, which keeps it off unless the
// environment turns it on.
func (s *SettingsStore) Get(ctx context.Context) (Settings, error) {
	base := s.base()
	raw, err := s.Store.Get(ctx, SettingsKey)
	if errors.Is(err, store.ErrNotFound) {
		return base, nil
	}
	if err != nil {
		return Settings{}, err
	}
	var v stored
	if err := json.Unmarshal(raw, &v); err != nil {
		return base, nil //nolint:nilerr // an unreadable value means the defaults, as when none is stored
	}
	out := base
	if v.Enabled != nil && s.Fixed.Enabled == nil {
		out.Enabled = *v.Enabled
	}
	if v.MaxAgeMs != nil && s.Fixed.MaxAge == 0 {
		out.MaxAge = time.Duration(*v.MaxAgeMs) * time.Millisecond
	}
	if v.MaxBytes != nil && s.Fixed.MaxBytes == 0 {
		out.MaxBytes = *v.MaxBytes
	}
	if v.ClientAddress != nil {
		out.ClientAddress = *v.ClientAddress
	}
	if v.QueryString != nil {
		out.QueryString = *v.QueryString
	}
	if out.Validate() != nil {
		return base, nil
	}
	return out, nil
}

// Update applies p and stores the result. It returns a *FixedError for a
// value the environment sets and a *SettingsError for a value out of
// bounds; nothing is stored then.
func (s *SettingsStore) Update(ctx context.Context, p Patch) (Settings, error) {
	switch {
	case p.Enabled != nil && s.Fixed.Enabled != nil:
		return Settings{}, &FixedError{FieldEnabled}
	case p.MaxAge != nil && s.Fixed.MaxAge != 0:
		return Settings{}, &FixedError{FieldMaxAge}
	case p.MaxBytes != nil && s.Fixed.MaxBytes != 0:
		return Settings{}, &FixedError{FieldMaxBytes}
	}
	cur, err := s.Get(ctx)
	if err != nil {
		return Settings{}, err
	}
	if p.Enabled != nil {
		cur.Enabled = *p.Enabled
	}
	if p.MaxAge != nil {
		cur.MaxAge = *p.MaxAge
	}
	if p.MaxBytes != nil {
		cur.MaxBytes = *p.MaxBytes
	}
	if p.ClientAddress != nil {
		cur.ClientAddress = *p.ClientAddress
	}
	if p.QueryString != nil {
		cur.QueryString = *p.QueryString
	}
	if err := cur.Validate(); err != nil {
		return Settings{}, err
	}
	v := stored{ClientAddress: &cur.ClientAddress, QueryString: &cur.QueryString}
	if s.Fixed.Enabled == nil {
		v.Enabled = &cur.Enabled
	}
	if s.Fixed.MaxAge == 0 {
		ms := cur.MaxAge.Milliseconds()
		v.MaxAgeMs = &ms
	}
	if s.Fixed.MaxBytes == 0 {
		v.MaxBytes = &cur.MaxBytes
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return Settings{}, err
	}
	if err := s.Store.Set(ctx, SettingsKey, raw); err != nil {
		return Settings{}, err
	}
	return cur, nil
}
