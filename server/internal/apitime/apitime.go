// Package apitime is the time type of the API v1 contract.
//
// The contract writes every timestamp as an RFC 3339 time in UTC with
// exactly three fractional digits ("2026-01-02T03:04:05.000Z"). Go's
// time.Time drops trailing zeros and keeps the offset it was parsed with, so
// the generated bindings use Time instead (api/codegen.yaml maps the
// date-time format to it).
package apitime

import (
	"errors"
	"time"
)

// Layout is the contract's timestamp format.
const Layout = "2006-01-02T15:04:05.000Z"

// Time is a time.Time that is written in the contract's format.
type Time struct {
	time.Time
}

// New returns t as a Time.
func New(t time.Time) Time {
	return Time{Time: t}
}

// String returns t in the contract's format: UTC, milliseconds, a Z suffix.
func (t Time) String() string {
	return t.UTC().Format(Layout)
}

// MarshalText implements encoding.TextMarshaler, used for query and path
// values.
func (t Time) MarshalText() ([]byte, error) {
	if y := t.UTC().Year(); y < 0 || y > 9999 {
		return nil, errors.New("apitime: year outside of range [0,9999]")
	}
	return []byte(t.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler. It accepts any RFC 3339
// time, with or without fractional seconds and with any offset.
func (t *Time) UnmarshalText(b []byte) error {
	parsed, err := time.Parse(time.RFC3339Nano, string(b))
	if err != nil {
		return err
	}
	t.Time = parsed
	return nil
}

// Bind implements the generated bindings' Binder, so a time in a query or
// path parameter is read as UnmarshalText reads it. Without it the
// bindings read a date-time parameter as a date and refuse the time part.
func (t *Time) Bind(src string) error {
	return t.UnmarshalText([]byte(src))
}

// MarshalJSON implements json.Marshaler.
func (t Time) MarshalJSON() ([]byte, error) {
	b, err := t.MarshalText()
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(b)+2)
	out = append(out, '"')
	out = append(out, b...)
	return append(out, '"'), nil
}

// UnmarshalJSON implements json.Unmarshaler. A JSON null leaves t unchanged,
// as for time.Time.
func (t *Time) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	if len(b) < 2 || b[0] != '"' || b[len(b)-1] != '"' {
		return errors.New("apitime: a time must be a JSON string")
	}
	return t.UnmarshalText(b[1 : len(b)-1])
}
