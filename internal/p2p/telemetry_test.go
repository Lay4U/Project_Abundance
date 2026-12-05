// SPDX-License-Identifier: Apache-2.0
package p2p

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
)

func TestNilTelemetryIsSilent(t *testing.T) {
	if got := NewTelemetry(nil); got != nil {
		t.Fatalf("NewTelemetry(nil) = %v, want nil", got)
	}
	var tel *Telemetry
	tel.Record(StageEvent{Stage: StageAutoNAT, Result: "public"}) // must not panic
}

func TestRecordWritesOneJSONLinePerStage(t *testing.T) {
	var buf bytes.Buffer
	tel := NewTelemetry(&buf)
	tel.now = func() time.Time { return time.Date(2026, 12, 6, 1, 2, 3, 0, time.UTC) }

	tel.Record(StageEvent{Stage: StageRelayReservation, Result: "reserved", Peer: "12D3Koo"})
	tel.Record(StageEvent{Stage: StageDCUtR, Result: "attempt", Attempt: 2})

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2: %q", len(lines), buf.String())
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("line 1 is not JSON: %v", err)
	}
	if first["stage"] != StageRelayReservation || first["result"] != "reserved" || first["peer"] != "12D3Koo" {
		t.Errorf("line 1 = %v", first)
	}
	if first["time"] != "2026-12-06T01:02:03Z" {
		t.Errorf("time = %v", first["time"])
	}
	if _, ok := first["attempt"]; ok {
		t.Errorf("zero attempt should be omitted, got %v", first)
	}
	var second map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("line 2 is not JSON: %v", err)
	}
	if second["attempt"] != float64(2) {
		t.Errorf("attempt = %v, want 2", second["attempt"])
	}
}

func TestConnectionType(t *testing.T) {
	tests := []struct {
		name string
		stat network.ConnStats
		want string
	}{
		{"direct connection", network.ConnStats{}, ConnDirect},
		{"relayed connection is limited", network.ConnStats{Stats: network.Stats{Limited: true}}, ConnRelayed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ConnectionType(tc.stat); got != tc.want {
				t.Errorf("ConnectionType = %q, want %q", got, tc.want)
			}
		})
	}
}

// holePunchEvents collects what the tracer writes, so the mapping can be
// checked without a real hole punch.
func holePunchEvents(t *testing.T, evts ...*holepunch.Event) []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	tr := holePunchTracer{t: NewTelemetry(&buf)}
	for _, e := range evts {
		tr.Trace(e)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func TestHolePunchTracerMapsStages(t *testing.T) {
	remote := peer.ID("remote")
	tests := []struct {
		name       string
		evt        *holepunch.Event
		wantResult string
		wantReason string
		wantMS     float64
	}{
		{
			name:       "attempt",
			evt:        &holepunch.Event{Remote: remote, Evt: &holepunch.HolePunchAttemptEvt{Attempt: 1}},
			wantResult: "attempt",
		},
		{
			name:       "end success",
			evt:        &holepunch.Event{Remote: remote, Evt: &holepunch.EndHolePunchEvt{Success: true, EllapsedTime: 250 * time.Millisecond}},
			wantResult: "success",
			wantMS:     250,
		},
		{
			name:       "end failure keeps reason",
			evt:        &holepunch.Event{Remote: remote, Evt: &holepunch.EndHolePunchEvt{Success: false, Error: "no direct path"}},
			wantResult: "failure",
			wantReason: "no direct path",
		},
		{
			name:       "direct dial failure",
			evt:        &holepunch.Event{Remote: remote, Evt: &holepunch.DirectDialEvt{Success: false, Error: "refused"}},
			wantResult: "direct_dial_failure",
			wantReason: "refused",
		},
		{
			name:       "protocol error",
			evt:        &holepunch.Event{Remote: remote, Evt: &holepunch.ProtocolErrorEvt{Error: "bad msg"}},
			wantResult: "protocol_error",
			wantReason: "bad msg",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := holePunchEvents(t, tc.evt)
			if len(got) != 1 {
				t.Fatalf("got %d records, want 1", len(got))
			}
			m := got[0]
			if m["stage"] != StageDCUtR || m["result"] != tc.wantResult {
				t.Errorf("record = %v, want stage %s result %s", m, StageDCUtR, tc.wantResult)
			}
			if tc.wantReason != "" && m["reason"] != tc.wantReason {
				t.Errorf("reason = %v, want %q", m["reason"], tc.wantReason)
			}
			if tc.wantMS != 0 && m["elapsed_ms"] != tc.wantMS {
				t.Errorf("elapsed_ms = %v, want %v", m["elapsed_ms"], tc.wantMS)
			}
		})
	}
}

func TestHolePunchTracerIgnoresNilAndUnknown(t *testing.T) {
	got := holePunchEvents(t, nil, &holepunch.Event{Evt: &holepunch.StartHolePunchEvt{}})
	if len(got) != 0 {
		t.Fatalf("got %d records for nil and start events, want 0", len(got))
	}
}
