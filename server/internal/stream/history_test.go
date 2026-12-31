package stream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
)

const streamPath = "/api/v1/agents/" + testAgent + "/logs/stream"

// historyBatch is what the agent sends for a tail: the records from
// through to, marked historical, then its first checkpoint.
func historyBatch(from, to int) string {
	return strings.ReplaceAll(agentBatch(from, to), `"historical":false`, `"historical":true`)
}

// TestTailSendsRecentRecordsFirst: a new reader gets the agent's recent
// records, then the new ones, with a record that came over both agent
// streams sent once.
func TestTailSendsRecentRecordsFirst(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.openPath(streamPath+"?tail=3", nil)
	start := c.expect("checkpoint")
	up := agent.next(t)
	recent := agent.next(t)
	if r := agent.lastRequest(); r.tail != "3" || r.resume != "" {
		t.Errorf("history request = %+v", r)
	}
	// Records 6 and 7 were written after the hub connected and before the
	// agent fixed where its history ends, so both streams have them.
	up <- agentBatch(6, 9)
	recent <- historyBatch(5, 7)
	for i, n := range []int{5, 6, 7} {
		m := c.expectLog(n, int64(i+1))
		if m["_id"] != start["cursor"] {
			t.Errorf("record %d carries cursor %v, want the stream's start %v", n, m["_id"], start["cursor"])
		}
		if _, ok := m["historical"]; ok {
			t.Error("the agent's historical field reached the client")
		}
	}
	c.expectLog(8, 4)
	resume := c.expectLog(9, 5)["_id"].(string)
	c.expect("checkpoint")

	// A resumed stream has its position: no history is read for it.
	before := agent.requestCount()
	c2 := h.openPath(streamPath+"?tail=3", map[string]string{"Last-Event-ID": resume})
	c2.expect("checkpoint")
	up <- agentBatch(10, 10)
	c2.expect("checkpoint")
	c2.expectLog(10, 1)
	if n := agent.requestCount(); n != before {
		t.Errorf("a resumed stream made %d agent requests", n-before)
	}
}

// TestTailAfterExpiredCursor: a reader whose position is gone, as after a
// restart of the dashboard, gets the recent records after the gap.
func TestTailAfterExpiredCursor(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	stale := newSigner().encode(cursor{agentID: testAgent, epoch: 1, seq: 5})
	c := h.openPath(streamPath+"?tail=2", map[string]string{"Last-Event-ID": stale})
	c.expect("error")
	if m := c.expect("gap"); m["reason"] != "cursor_expired" {
		t.Fatalf("gap = %v", m)
	}
	c.expect("checkpoint")
	agent.next(t)
	agent.next(t) <- historyBatch(1, 2)
	c.expectLog(1, 1)
	c.expectLog(2, 2)
}

// TestTailFailureKeepsTheStream: the history is best effort. Whatever goes
// wrong with it, new records still arrive.
func TestTailFailureKeepsTheStream(t *testing.T) {
	for _, tt := range []struct {
		name string
		open func(ctx context.Context) (frameSource, error)
	}{
		{"refused", func(context.Context) (frameSource, error) { return nil, io.ErrUnexpectedEOF }},
		{"broken off", func(ctx context.Context) (frameSource, error) { return sourceOf(ctx), nil }},
		{"unreadable", func(ctx context.Context) (frameSource, error) { return sourceOf(ctx, "{}"), nil }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checkNoGoroutineLeak(t)
			agent := newFakeAgent(t)
			h := newHarness(t, agent.srv.URL)
			live := h.handler.o.Agent.opener()
			h.handler.o.Agent.open = func(ctx context.Context, resume string, tail int) (frameSource, error) {
				if tail > 0 {
					return tt.open(ctx)
				}
				return live(ctx, resume, tail)
			}
			c := h.openPath(streamPath+"?tail=2", nil)
			c.expect("checkpoint")
			agent.next(t) <- agentBatch(1, 1)
			c.expectLog(1, 1)
			if !strings.Contains(h.logs.String(), "recent records not read") {
				t.Error("the failure was not logged")
			}
		})
	}
}

// TestTailStopsWhenAccessEnds: a caller that loses access while the
// history is sent gets no more of it.
func TestTailStopsWhenAccessEnds(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	changes := policy.NewChanges()
	pol := &flipPolicy{}
	pol.allow.Store(true)
	h := newHarness(t, agent.srv.URL, func(o *Options, _ *agentclient.Options) {
		o.Policy, o.Changes, o.RecheckInterval = pol, changes, time.Hour
	})
	c := h.openPath(streamPath+"?tail=5", nil)
	c.expect("checkpoint")
	agent.next(t)
	recent := agent.next(t)
	pol.allow.Store(false)
	changes.Changed("tester")
	recent <- historyBatch(1, 2)
	for {
		f := c.next()
		if f.Event == "log" {
			var m map[string]any
			_ = json.Unmarshal([]byte(f.Data), &m)
			if m["seq"] != float64(1) {
				t.Fatalf("got record %v after access ended", m["seq"])
			}
			continue
		}
		if f.Event != "end" || !strings.Contains(f.Data, `"revoked"`) {
			t.Fatalf("got %s %s, want end revoked", f.Event, f.Data)
		}
		break
	}
	c.expectEOF()
}

func TestTailOutOfRange(t *testing.T) {
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	for _, tail := range []string{"-1", "5001"} {
		resp := h.get(t.Context(), streamPath+"?tail="+tail, nil)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `"validation_failed"`) {
			t.Errorf("tail=%s answers %d %s", tail, resp.StatusCode, body)
		}
	}
	if n := agent.requestCount(); n != 0 {
		t.Errorf("refused streams made %d agent requests", n)
	}
}

// flipPolicy lets the caller see every agent until allow is cleared.
type flipPolicy struct{ allow atomic.Bool }

func (p *flipPolicy) Subject(context.Context, auth.Principal) (policy.Subject, error) {
	return policy.Subject{Role: policy.Operator, AllAgents: p.allow.Load()}, nil
}

// sourceOf returns an agent stream that sends the data of some log events
// and then breaks off.
func sourceOf(ctx context.Context, data ...string) frameSource {
	frames := make(chan agentclient.Frame, len(data))
	for _, d := range data {
		frames <- agentclient.Frame{Event: "log", Data: d}
	}
	close(frames)
	return &chanSource{ctx: ctx, frames: frames}
}
