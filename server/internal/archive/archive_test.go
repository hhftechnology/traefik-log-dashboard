package archive_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// secrets are values in every test record that no table may hold: the
// client address (stored only when asked for), the query string's values,
// headers, the basic auth user and the user agent.
var secrets = []string{"198.51.100.77", "s3cr3t-token", "header-secret", "cookie-secret", "alice-basic-auth", "ua-secret-detail"}

// TestAnalyticsOnlyNoRawRows: with the archive off (the default), 10,000
// ingested records are all counted by the summaries, the archive holds
// none, and no table holds a client address or any other raw detail. The
// only place a path appears is the summaries' bounded top lists (T12.2),
// which hold counts, not requests.
func TestAnalyticsOnlyNoRawRows(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, dump func(t *testing.T) string) {
		h := newHarness(t, s)
		if h.svc.Current().Enabled {
			t.Fatal("archive is on by default")
		}
		for i := range 10 {
			h.commit(t, "a1", records(t0.Add(time.Duration(i)*20*time.Minute), 1000, i*1000))
		}
		if n := summaryRequests(t, s, "a1"); n != 10_000 {
			t.Fatalf("summaries count %d requests, want 10000", n)
		}
		if u := usage(t, s, "a1"); u.Records != 0 || u.Bytes != 0 {
			t.Fatalf("archive holds %+v with the archive off", u)
		}
		text := dump(t)
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Errorf("the store holds %q with the archive off", secret)
			}
		}
		if st := h.svc.Status(); st != archive.StatusOff {
			t.Fatalf("status = %s, want off", st)
		}
	})
}

// TestArchiveOffByDefault: a new store's settings are off, three days, 1
// GiB, no client addresses and no query strings.
func TestArchiveOffByDefault(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, _ func(t *testing.T) string) {
		h := newHarness(t, s)
		got := h.svc.Current()
		want := archive.Settings{MaxAge: 72 * time.Hour, MaxBytes: 1 << 30, ClientAddress: archive.ClientNone}
		if got != want {
			t.Fatalf("defaults = %+v, want %+v", got, want)
		}
		h.commit(t, "a1", records(t0, 10, 0))
		if len(all(t, s, "a1")) != 0 {
			t.Fatal("records archived by default")
		}
	})
}

// TestRedactionBeforePersist: what the archive writes is the redacted
// record. By default no client address or query string is stored; with
// both turned on, the address is cut to its network and every query value
// is replaced. Headers, the user agent, the basic auth user and the
// backend address are never stored, in any mode.
func TestRedactionBeforePersist(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, dump func(t *testing.T) string) {
		h := newHarness(t, s)
		h.on(nil)
		h.commit(t, "a1", records(t0, 3, 0))
		got := all(t, s, "a1")
		if len(got) != 3 {
			t.Fatalf("archived %d, want 3", len(got))
		}
		r := got[0]
		if r.ClientIP != "" || r.Query != "" || r.Path != "/orders/2" || r.Method != "GET" || r.Host != "app.example.test" ||
			r.Service != "svc-2@docker" || r.Router != "orders@docker" || r.EntryPoint != "websecure" ||
			r.Status == nil || *r.Status != 400 || r.SizeBytes == nil || *r.SizeBytes != 1002 || !r.Time.Equal(t0) {
			t.Fatalf("default record = %+v", r)
		}
		h.on(func(set *archive.Settings) { set.ClientAddress, set.QueryString = archive.ClientTruncated, true })
		h.commit(t, "a1", records(t0.Add(time.Minute), 1, 7))
		r = all(t, s, "a1")[0]
		if r.ClientIP != "198.51.100.0" || r.Query != "token=[redacted]&page=[redacted]" {
			t.Fatalf("truncated record = %+v", r)
		}
		text := dump(t)
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Errorf("the store holds %q", secret)
			}
		}
		h.on(func(set *archive.Settings) { set.ClientAddress = archive.ClientFull })
		h.commit(t, "a1", records(t0.Add(2*time.Minute), 1, 8))
		if r = all(t, s, "a1")[0]; r.ClientIP != "198.51.100.77" || r.Query != "" {
			t.Fatalf("full-address record = %+v", r)
		}
	})
}

// TestSearchCursorPagination: paging with the store's keyset returns every
// matching record once, newest first, and filters apply; the service's
// cursors only continue the search they came from.
func TestSearchCursorPagination(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, _ func(t *testing.T) string) {
		h := newHarness(t, s)
		h.on(nil)
		// 250 records over 125 seconds: two per second, so pages split
		// records with the same time.
		var batch [][]byte
		for i := range 250 {
			batch = append(batch, rec(t0.Add(time.Duration(i/2)*time.Second), i))
		}
		recs := make([]json.RawMessage, len(batch))
		for i := range batch {
			recs[i] = batch[i]
		}
		h.commit(t, "a1", recs)
		h.commit(t, "a2", records(t0, 20, 0))
		ctx := context.Background()
		q := store.ArchiveQuery{AgentID: "a1", From: time.UnixMilli(0), To: t0.Add(time.Hour), Limit: 100}
		key := archive.FilterKey(store.ArchiveQuery{})
		var seen []int64
		cursor := ""
		for pages := 0; ; pages++ {
			pq := q
			if cursor != "" {
				if err := h.svc.ParseCursor(cursor, key, &pq); err != nil {
					t.Fatal(err)
				}
			}
			page, more, err := h.svc.Search(ctx, pq)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range page {
				seen = append(seen, r.ID)
			}
			if !more {
				break
			}
			cursor = h.svc.Cursor("a1", key, page[len(page)-1])
			if pages > 5 {
				t.Fatal("too many pages")
			}
		}
		if len(seen) != 250 || len(slices.Compact(slices.Sorted(slices.Values(seen)))) != 250 {
			t.Fatalf("paged %d records, %d distinct, want 250", len(seen), len(slices.Compact(slices.Sorted(slices.Values(seen)))))
		}
		page, _, err := h.svc.Search(ctx, q)
		if err != nil || !slices.IsSortedFunc(page, func(a, b store.ArchiveRecord) int {
			if c := b.Time.Compare(a.Time); c != 0 {
				return c
			}
			return int(b.ID - a.ID)
		}) {
			t.Fatalf("not newest first: %v", err)
		}
		// Filters: 5xx, one service, a path prefix.
		fq := q
		fq.StatusMin, fq.StatusMax, fq.Service, fq.PathPrefix, fq.Limit = 500, 599, "svc-3@docker", "/orders/3", 1000
		got, _, err := h.svc.Search(ctx, fq)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range got {
			if *r.Status < 500 || r.Service != "svc-3@docker" || !strings.HasPrefix(r.Path, "/orders/3") {
				t.Fatalf("filter let through %+v", r)
			}
		}
		if n, err := h.svc.Count(ctx, fq, 1000); err != nil || n != len(got) || n == 0 {
			t.Fatalf("count = %d %v, search found %d", n, err, len(got))
		}
		// A cursor continues only its own search.
		c := h.svc.Cursor("a1", key, page[len(page)-1])
		// Change one character in the middle, which always changes the
		// decoded bytes. The last character also carries padding bits, so
		// replacing the end could leave the cursor as it was.
		mid := len(c) / 2
		swap := byte('A')
		if c[mid] == swap {
			swap = 'B'
		}
		tampered := c[:mid] + string(swap) + c[mid+1:]
		other := q
		other.AgentID = "a2"
		for name, try := range map[string]func() error{
			"other agent":   func() error { return h.svc.ParseCursor(c, key, &other) },
			"other filters": func() error { return h.svc.ParseCursor(c, archive.FilterKey(fq), &q) },
			"tampered":      func() error { return h.svc.ParseCursor(tampered, key, &q) },
			"not a cursor":  func() error { return h.svc.ParseCursor("u1.abc", key, &q) },
		} {
			if err := try(); !errors.Is(err, archive.ErrCursor) {
				t.Errorf("%s: %v, want ErrCursor", name, err)
			}
		}
	})
}
