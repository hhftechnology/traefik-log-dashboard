package analytics

import (
	"strings"
	"testing"
)

// tableLocator answers from a table keyed by client host and address and
// records what it was given.
type tableLocator struct {
	keys map[string]string
	seen []string
}

func (l *tableLocator) CountryKey(host, addr string) string {
	l.seen = append(l.seen, host+"|"+addr)
	if k, ok := l.keys[host+"|"+addr]; ok {
		return k
	}
	return Unknown
}

// TestRecordCountryFromLocator: the locator gets Traefik's client host
// and address, the record keeps only the key it answers, and a summary
// counts that key; without a locator every request is Unknown.
func TestRecordCountryFromLocator(t *testing.T) {
	loc := &tableLocator{keys: map[string]string{"192.0.2.1|192.0.2.1:443": "DE", "10.0.0.1|": Private}}
	s := NewSummary()
	for _, f := range []map[string]any{
		{"clientHost": "192.0.2.1", "clientAddr": "192.0.2.1:443"},
		{"clientHost": "10.0.0.1"},
		{"clientHost": "198.51.100.1"},
		{},
	} {
		r, err := ParseRecordWith(recordJSON(f), loc)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(r.Country, ".") || strings.Contains(r.Country, ":") {
			t.Fatalf("record keeps an address: %+v", r)
		}
		s.Add(r)
	}
	if want := []string{"192.0.2.1|192.0.2.1:443", "10.0.0.1|", "198.51.100.1|", "|"}; strings.Join(loc.seen, ",") != strings.Join(want, ",") {
		t.Fatalf("locator saw %v, want %v", loc.seen, want)
	}
	if s.Countries.Items["DE"] != 1 || s.Countries.Items[Private] != 1 || s.Countries.Items[Unknown] != 2 {
		t.Fatalf("countries = %+v", s.Countries)
	}
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
	b, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "192.0.2.1") || strings.Contains(string(b), "10.0.0.1") {
		t.Fatalf("summary holds an address: %s", b)
	}

	r, _ := ParseRecord(recordJSON(map[string]any{"clientHost": "192.0.2.1"}))
	plain := NewSummary()
	plain.Add(r)
	if plain.Countries.Items[Unknown] != 1 || len(plain.Countries.Items) != 1 {
		t.Fatalf("without a locator = %+v", plain.Countries)
	}
}
