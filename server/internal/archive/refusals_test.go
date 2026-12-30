package archive_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// memSettings is a store.Settings in memory; down makes it fail.
type memSettings struct {
	values map[string][]byte
	down   error
}

func (m *memSettings) Get(_ context.Context, key string) ([]byte, error) {
	if m.down != nil {
		return nil, m.down
	}
	v, ok := m.values[key]
	if !ok {
		return nil, store.ErrNotFound
	}
	return v, nil
}

func (m *memSettings) Set(_ context.Context, key string, v []byte) error {
	m.values[key] = v
	return m.down
}

func (m *memSettings) Delete(_ context.Context, key string) error {
	delete(m.values, key)
	return m.down
}

func ptr[T any](v T) *T { return &v }

func TestSettingsFixedByTheEnvironment(t *testing.T) {
	ctx := context.Background()
	s := &archive.SettingsStore{Store: &memSettings{values: map[string][]byte{}},
		Fixed: archive.Fixed{Enabled: ptr(true), MaxAge: archive.MinAge, MaxBytes: archive.MinBytes}}
	want := []string{archive.FieldEnabled, archive.FieldMaxAge, archive.FieldMaxBytes}
	if got := s.FixedFields(); !reflect.DeepEqual(got, want) {
		t.Errorf("fixed fields = %v, want %v", got, want)
	}
	for field, p := range map[string]archive.Patch{
		archive.FieldEnabled:  {Enabled: ptr(false)},
		archive.FieldMaxAge:   {MaxAge: ptr(archive.MaxAge)},
		archive.FieldMaxBytes: {MaxBytes: ptr(int64(archive.MaxBytes))},
	} {
		_, err := s.Update(ctx, p)
		var fe *archive.FixedError
		if !errors.Is(err, archive.ErrFixed) || !errors.As(err, &fe) || fe.Field != field || !strings.HasSuffix(err.Error(), field) {
			t.Errorf("change of %s = %v", field, err)
		}
	}
	got, err := s.Update(ctx, archive.Patch{QueryString: ptr(true)})
	if err != nil || !got.Enabled || !got.QueryString || got.MaxAge != archive.MinAge || got.MaxBytes != archive.MinBytes {
		t.Errorf("change of a free value = %+v, %v", got, err)
	}
}

func TestSettingsOutOfBounds(t *testing.T) {
	ctx := context.Background()
	mem := &memSettings{values: map[string][]byte{}}
	s := &archive.SettingsStore{Store: mem}
	for field, p := range map[string]archive.Patch{
		archive.FieldMaxAge:        {MaxAge: ptr(archive.MaxAge + time.Hour)},
		archive.FieldMaxBytes:      {MaxBytes: ptr(int64(1))},
		archive.FieldClientAddress: {ClientAddress: ptr("synthetic")},
	} {
		_, err := s.Update(ctx, p)
		var se *archive.SettingsError
		if !errors.As(err, &se) || se.Field != field || !strings.HasPrefix(err.Error(), field+": ") {
			t.Errorf("bad %s = %v", field, err)
		}
	}
	if len(mem.values) != 0 {
		t.Errorf("a refused change was stored: %s", mem.values)
	}
	// Stored values that can't be used leave the archive as it starts: off.
	for _, raw := range []string{`{`, `{"enabled":true,"maxBytes":1}`} {
		mem.values[archive.SettingsKey] = []byte(raw)
		if got, err := s.Get(ctx); err != nil || got != archive.Defaults {
			t.Errorf("settings from %s = %+v, %v", raw, got, err)
		}
	}
	mem.down = errors.New("store down")
	if _, err := s.Get(ctx); !errors.Is(err, mem.down) {
		t.Errorf("settings with the store down = %v", err)
	}
	if _, err := s.Update(ctx, archive.Patch{Enabled: ptr(true)}); !errors.Is(err, mem.down) {
		t.Errorf("change with the store down = %v", err)
	}
}

func TestRedactOddRecords(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	set := archive.Defaults
	set.ClientAddress, set.QueryString = archive.ClientTruncated, true
	if _, ok := archive.Redact("a1", json.RawMessage(`"text"`), set, now); ok {
		t.Error("text was archived as a record")
	}
	for _, c := range []struct{ name, addr, want string }{
		{"IPv4 with a port", "192.0.2.77:5000", "192.0.2.0"},
		{"IPv4 alone", "192.0.2.77", "192.0.2.0"},
		{"IPv6 with a port", "[2001:db8:1:2::3]:5000", "2001:db8:1::"},
		{"no address", "example.com", ""},
	} {
		raw, _ := json.Marshal(map[string]any{"clientAddr": c.addr})
		if got, ok := archive.Redact("a1", raw, set, now); !ok || got.ClientIP != c.want {
			t.Errorf("%s: client = %q, %v; want %q", c.name, got.ClientIP, ok, c.want)
		}
	}
	for raw, want := range map[string]string{
		"": "", "flag&&token=synthetic&x=1": "flag&token=[redacted]&x=[redacted]",
	} {
		if got := archive.RedactQuery(raw); got != want {
			t.Errorf("query %q = %q, want %q", raw, got, want)
		}
	}
	raw, _ := json.Marshal(map[string]any{"requestPath": "/" + strings.Repeat("é", 10000)})
	got, ok := archive.Redact("a1", raw, set, now)
	if !ok || len(got.Path) > 10000 || strings.Trim(got.Path, "/é") != "" || !got.Time.Equal(now) {
		t.Errorf("long path is %d bytes, filed at %v", len(got.Path), got.Time)
	}
	if got := archive.Truncate(netip.Addr{}); got.IsValid() {
		t.Errorf("no address became %v", got)
	}
}
