package logs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/agentclient"
)

// agentAt returns a client for the test agent at url.
func agentAt(t *testing.T, url, token string) Getter {
	t.Helper()
	c, err := agentclient.New(agentclient.Options{BaseURL: url, Token: token, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func ptr[T any](v T) *T { return &v }

// pagedAgent serves n numbered access records, newest first, in pages of
// at most the requested limit, with an opaque cursor. dup repeats the last
// record of each page at the start of the next one, as an agent may after
// a rotation. It counts the requests it served.
type pagedAgent struct {
	n   int
	dup bool

	mu       sync.Mutex
	requests []string
}

func (a *pagedAgent) record(i int) AccessRecordV1 {
	t := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Second)
	return AccessRecordV1{
		ID:         "rec-" + strconv.Itoa(i),
		Time:       t.Format(contractTime),
		Method:     ptr("GET"),
		Path:       ptr("/n/" + strconv.Itoa(i)),
		Status:     ptr(200),
		DurationMs: ptr(int64(i % 50)),
		Service:    ptr("svc"),
	}
}

func (a *pagedAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.requests = append(a.requests, r.URL.RawQuery)
	a.mu.Unlock()
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	start := a.n // newest record number still to send
	if c := q.Get("cursor"); c != "" {
		start, _ = strconv.Atoi(c)
		if a.dup {
			start++
		}
	}
	page := PageV1[AccessRecordV1]{Items: []AccessRecordV1{}}
	i := start
	for ; i >= 1 && len(page.Items) < limit; i-- {
		page.Items = append(page.Items, a.record(i))
	}
	if i >= 1 {
		page.NextCursor = ptr(strconv.Itoa(i))
	}
	_ = json.NewEncoder(w).Encode(page)
}

// TestFetchAccessLogs_V1Page: the access page is read from the v1
// operation, with the token header, and returned oldest first.
func TestFetchAccessLogs_V1Page(t *testing.T) {
	var gotPath, gotQuery, gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotToken = r.URL.Path, r.URL.RawQuery, r.Header.Get(agentclient.TokenHeader)
		_, _ = w.Write(fixture(t, "v1/access-page.json"))
	}))
	defer srv.Close()

	got, err := FetchAccessLogs(context.Background(), agentAt(t, srv.URL, "tok"), 500, Window{})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != AccessLogsPath || gotQuery != "from=1970-01-01T00%3A00%3A00.000Z&limit=500" || gotToken != "tok" {
		t.Errorf("request %s?%s token %q", gotPath, gotQuery, gotToken)
	}
	if len(got) != 102 || got[0].ID != "rec-0001" || got[101].ID != "rec-0102" {
		t.Fatalf("got %d records, first %q last %q; want 102 oldest first", len(got), got[0].ID, got[len(got)-1].ID)
	}
	if got[0].RequestPath != "/api/users" || got[0].Duration != 12*int64(time.Millisecond) || got[0].DownstreamStatus != 200 {
		t.Errorf("first record %+v", got[0])
	}
}

// TestFetchAccessLogs_Window: a period becomes the agent's from and to.
func TestFetchAccessLogs_Window(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"items":[],"nextCursor":null}`))
	}))
	defer srv.Close()
	from := time.Date(2026, 1, 14, 0, 0, 0, 0, time.FixedZone("x", 3600))
	to := from.Add(24 * time.Hour)
	if _, err := FetchAccessLogs(context.Background(), agentAt(t, srv.URL, ""), 10, Window{From: from, To: to}); err != nil {
		t.Fatal(err)
	}
	want := "from=2026-01-13T23%3A00%3A00.000Z&limit=10&to=2026-01-14T23%3A00%3A00.000Z"
	if gotQuery != want {
		t.Errorf("query %s, want %s", gotQuery, want)
	}
}

// TestFetchAccessLogs_FollowsCursors: more records than a page follow the
// cursor, and stop at max.
func TestFetchAccessLogs_FollowsCursors(t *testing.T) {
	a := &pagedAgent{n: 2500}
	srv := httptest.NewServer(a)
	defer srv.Close()
	got, err := FetchAccessLogs(context.Background(), agentAt(t, srv.URL, ""), 2200, Window{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2200 || got[0].ID != "rec-301" || got[2199].ID != "rec-2500" {
		t.Fatalf("got %d, %s..%s; want the newest 2200 oldest first", len(got), got[0].ID, got[len(got)-1].ID)
	}
	if len(a.requests) != 3 {
		t.Errorf("%d page requests, want 3: %v", len(a.requests), a.requests)
	}
}

// TestFetchAccessLogs_DedupesByID: a record that comes back on two pages
// is counted once.
func TestFetchAccessLogs_DedupesByID(t *testing.T) {
	srv := httptest.NewServer(&pagedAgent{n: 1500, dup: true})
	defer srv.Close()
	got, err := FetchAccessLogs(context.Background(), agentAt(t, srv.URL, ""), 5000, Window{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, l := range got {
		if seen[l.ID] {
			t.Fatalf("record %s twice", l.ID)
		}
		seen[l.ID] = true
	}
	if len(got) != 1500 {
		t.Errorf("got %d records, want 1500", len(got))
	}
}

// TestNoDuplicateCountsAcrossPolls: 1,000 numbered records polled 10 times
// give a requests card total of 1,000 every time.
func TestNoDuplicateCountsAcrossPolls(t *testing.T) {
	srv := httptest.NewServer(&pagedAgent{n: 1000})
	defer srv.Close()
	agent := agentAt(t, srv.URL, "")
	for poll := 1; poll <= 10; poll++ {
		got, err := FetchAccessLogs(context.Background(), agent, 1000, Window{})
		if err != nil {
			t.Fatal(err)
		}
		if m := CalculateMetrics(got); m.TotalRequests != 1000 || m.Status2xx != 1000 {
			t.Fatalf("poll %d: total %d, 2xx %d; want 1000", poll, m.TotalRequests, m.Status2xx)
		}
	}
}

func TestFetchAccessLogs_PageBound(t *testing.T) {
	// An agent that always answers an empty page with a cursor (its scan
	// budget used up) is asked a bounded number of times.
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n++
		_, _ = w.Write([]byte(`{"items":[],"nextCursor":"more"}`))
	}))
	defer srv.Close()
	if _, err := FetchAccessLogs(context.Background(), agentAt(t, srv.URL, ""), 1000, Window{}); err != nil {
		t.Fatal(err)
	}
	if n != 1000/pageLimit+extraPages {
		t.Errorf("%d requests, want %d", n, 1000/pageLimit+extraPages)
	}
}

func TestFetchAccessLogs_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"code":"internal"}}`, http.StatusInternalServerError)
	}))
	defer srv.Close()
	if _, err := FetchAccessLogs(context.Background(), agentAt(t, srv.URL, ""), 10, Window{}); err == nil {
		t.Fatal("no error for a 500")
	}
}

func TestFetchAccessLogs_BadBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":"nope"}`))
	}))
	defer srv.Close()
	if _, err := FetchAccessLogs(context.Background(), agentAt(t, srv.URL, ""), 10, Window{}); err == nil {
		t.Fatal("no error for an answer that is not a page")
	}
}

func TestFetchAccessLogs_ContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FetchAccessLogs(ctx, agentAt(t, srv.URL, ""), 10, Window{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// TestFromAccessRecord is the adapter's table: every contract field, and
// null status and duration marked missing rather than 0.
func TestFromAccessRecord(t *testing.T) {
	tests := []struct {
		name string
		in   AccessRecordV1
		want TraefikLog
	}{
		{
			name: "every field",
			in: AccessRecordV1{ID: "r1", Time: "2026-01-02T03:04:05.678Z", ClientIP: ptr("2001:db8::1"), Method: ptr("POST"),
				Host: ptr("app.example.test"), Path: ptr("/orders/42"), Status: ptr(201), DurationMs: ptr(int64(1250)),
				SizeBytes: ptr(int64(2048)), Service: ptr("orders@docker"), Router: ptr("orders-rt@docker"), EntryPoint: ptr("websecure")},
			want: TraefikLog{ID: "r1", StartUTC: "2026-01-02T03:04:05.678Z", ClientHost: "2001:db8::1", ClientAddr: "2001:db8::1",
				RequestMethod: "POST", RequestHost: "app.example.test", RequestPath: "/orders/42", DownstreamStatus: 201,
				Duration: 1250 * int64(time.Millisecond), DownstreamContentSize: 2048, ServiceName: "orders@docker",
				RouterName: "orders-rt@docker", EntryPointName: "websecure"},
		},
		{
			name: "zero status and duration are kept",
			in:   AccessRecordV1{ID: "r2", Time: "2026-01-02T03:04:05.000Z", Status: ptr(0), DurationMs: ptr(int64(0))},
			want: TraefikLog{ID: "r2", StartUTC: "2026-01-02T03:04:05.000Z"},
		},
		{
			name: "nulls",
			in:   AccessRecordV1{ID: "r3", Time: "2026-01-02T03:04:05.000Z"},
			want: TraefikLog{ID: "r3", StartUTC: "2026-01-02T03:04:05.000Z", StatusMissing: true, DurationMissing: true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := FromAccessRecord(tc.in); got != tc.want {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// TestMissingValuesNotCountedAsZero: records with no duration or status
// are counted as requests but stay out of the averages and the status
// classes.
func TestMissingValuesNotCountedAsZero(t *testing.T) {
	recs := []TraefikLog{
		FromAccessRecord(AccessRecordV1{ID: "a", Time: "2026-01-02T03:04:05.000Z", Method: ptr("GET"), Path: ptr("/x"), Status: ptr(200), DurationMs: ptr(int64(100)), Service: ptr("s"), Router: ptr("r")}),
		FromAccessRecord(AccessRecordV1{ID: "b", Time: "2026-01-02T03:04:06.000Z", Method: ptr("GET"), Path: ptr("/x"), Service: ptr("s"), Router: ptr("r")}),
	}
	m := CalculateMetrics(recs)
	if m.TotalRequests != 2 || m.Status2xx != 1 {
		t.Errorf("total %d, 2xx %d; want 2 and 1", m.TotalRequests, m.Status2xx)
	}
	if m.AvgResponseTime != 100 || m.P99ResponseTime != 100 {
		t.Errorf("avg %v p99 %v; want 100 (the missing duration is not a 0)", m.AvgResponseTime, m.P99ResponseTime)
	}
	if m.TopRoutes[0].Count != 2 || m.TopRoutes[0].AvgDuration != 100 {
		t.Errorf("route %+v, want 2 requests averaging 100 ms", m.TopRoutes[0])
	}
	if m.TopServices[0].AvgDuration != 100 || m.TopRouters[0].AvgDuration != 100 {
		t.Errorf("service %+v router %+v, want 100 ms", m.TopServices[0], m.TopRouters[0])
	}
}

// TestContractFixturesDecode decodes the contract's own example answers
// strictly into the CLI's types, so a contract field the CLI doesn't know
// fails here.
func TestContractFixturesDecode(t *testing.T) {
	strict := func(t *testing.T, name string, v any) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "fixtures", name))
		if err != nil {
			t.Fatal(err)
		}
		var f struct {
			Response struct {
				Body json.RawMessage `json:"body"`
			} `json:"response"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(f.Response.Body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"listAccessLogs/valid.json", "listAccessLogs/missing-values.json"} {
		var p PageV1[AccessRecordV1]
		strict(t, name, &p)
		if len(p.Items) == 0 {
			t.Errorf("%s: no items", name)
		}
	}
	var missing PageV1[AccessRecordV1]
	strict(t, "listAccessLogs/missing-values.json", &missing)
	if l := FromAccessRecord(missing.Items[0]); !l.StatusMissing || !l.DurationMissing {
		t.Errorf("missing values not marked: %+v", l)
	}
	for _, name := range []string{"listErrorLogs/valid.json", "listErrorLogs/missing-values.json"} {
		var p PageV1[ErrorRecordV1]
		strict(t, name, &p)
	}
	var sys SystemV1
	strict(t, "getAgentSystem/valid.json", &sys)
	if s := FromSystem(sys); s == nil || s.CPU.Cores != 42 || s.Disk.Total != 107374182400 {
		t.Errorf("system %+v", s)
	}
	var off SystemV1
	strict(t, "getAgentSystem/monitoring-disabled.json", &off)
	if FromSystem(off) != nil {
		t.Error("monitoring disabled gave system stats")
	}
}

func TestFromSystem(t *testing.T) {
	var s SystemV1
	s.Monitoring = "enabled"
	if FromSystem(s) != nil {
		t.Error("nothing known gave system stats")
	}
	s.CPU.Cores = ptr(2)
	got := FromSystem(s)
	if got == nil || got.CPU.Cores != 2 || got.Memory.Total != 0 {
		t.Errorf("cores only: %+v", got)
	}
	s.Memory.TotalBytes, s.Memory.UsedBytes = ptr(uint64(1000)), ptr(uint64(250))
	if got = FromSystem(s); got.Memory.UsedPercent != 25 || got.Memory.Free != 750 {
		t.Errorf("memory %+v", got.Memory)
	}
}

func TestFetchErrorLogs_V1Page(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		_, _ = w.Write(fixture(t, "v1/error-page.json"))
	}))
	defer srv.Close()
	got, err := FetchErrorLogs(context.Background(), agentAt(t, srv.URL, ""), 100, Window{})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != ErrorLogsPath || gotQuery != "from=1970-01-01T00%3A00%3A00.000Z&limit=100" {
		t.Errorf("request %s?%s", gotPath, gotQuery)
	}
	if len(got) != 5 || got[0].Level != "error" || got[0].Source != "orders-service@docker" || got[4].Level != "unknown" {
		t.Errorf("got %+v", got)
	}
}

func TestFetchErrorLogs_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	if _, err := FetchErrorLogs(context.Background(), agentAt(t, srv.URL, ""), 10, Window{}); err == nil {
		t.Fatal("no error for a 500")
	}
}

func TestFetchSystemStats(t *testing.T) {
	for _, tc := range []struct {
		body    string
		wantNil bool
	}{
		{string(fixture(t, "v1/system.json")), false},
		{`{"monitoring":"disabled","collectedAt":null,"cpu":{"usagePercent":null,"cores":null},"memory":{"totalBytes":null,"usedBytes":null},"disks":[]}`, true},
	} {
		var gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			_, _ = w.Write([]byte(tc.body))
		}))
		got, err := FetchSystemStats(context.Background(), agentAt(t, srv.URL, ""))
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if gotPath != SystemPath || (got == nil) != tc.wantNil {
			t.Errorf("path %s, stats %+v", gotPath, got)
		}
		if got != nil && (got.CPU.UsagePercent != 37.5 || got.Memory.UsedPercent != 62.5 || got.Disk.UsedPercent != 80) {
			t.Errorf("stats %+v", got)
		}
	}
}

func TestFetchSystemStats_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	_, err := FetchSystemStats(context.Background(), agentAt(t, srv.URL, ""))
	var se *agentclient.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusForbidden {
		t.Fatalf("err = %v, want a 403 StatusError", err)
	}
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(fmt.Errorf("fixture %s: %w", name, err))
	}
	return b
}
