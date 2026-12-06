// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"bytes"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/protocol"
)

// endlessFrames is a reader that never stops producing More=true frames, as a
// hostile server would. produced counts how many bytes were ever handed out.
type endlessFrames struct {
	frame    []byte
	pos      int
	produced int64
}

func (e *endlessFrames) Read(p []byte) (int, error) {
	if e.pos >= len(e.frame) {
		e.pos = 0
	}
	n := copy(p, e.frame[e.pos:])
	e.pos += n
	e.produced += int64(n)
	return n, nil
}

func frameBytes(t *testing.T, resp Response) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := writeFrame(&b, resp); err != nil {
		t.Fatalf("writeFrame: %v", err)
	}
	return b.Bytes()
}

func TestReadResponseCutsOffEndlessMoreFrames(t *testing.T) {
	big := strings.Repeat("a", 64)
	ids := make([]string, 10000)
	for i := range ids {
		ids[i] = big
	}
	cases := []struct {
		name string
		req  Request
		resp Response
	}{
		{"have ids", Request{Kind: ReqHave}, Response{IDs: ids, More: true}},
		{"have artifacts", Request{Kind: ReqHaveArtifacts}, Response{Artifacts: ids, More: true}},
		{"artifact bytes", Request{Kind: ReqGetArtifact, Hash: big}, Response{Artifact: make([]byte, 500<<10), More: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := &endlessFrames{frame: frameBytes(t, tc.resp)}
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			_, err := readResponseFor(src, tc.req)
			runtime.ReadMemStats(&after)
			if !errors.Is(err, ErrResponseTooLarge) {
				t.Fatalf("error = %v, want ErrResponseTooLarge", err)
			}
			if grown := after.TotalAlloc - before.TotalAlloc; grown > 256<<20 {
				t.Fatalf("allocated %d bytes before the cut-off", grown)
			}
			limit := int64(limitsFor(tc.req).maxBytes) + 2*MaxFrameBytes
			if src.produced > limit {
				t.Fatalf("read %d bytes from the peer, cap is about %d", src.produced, limit)
			}
		})
	}
}

func TestReadResponseRefusesUnrequestedEvents(t *testing.T) {
	asked := strings.Repeat("1", 64)
	other := strings.Repeat("2", 64)

	var wire bytes.Buffer
	if err := writeFrame(&wire, Response{Events: []protocol.Event{{EventID: other}}}); err != nil {
		t.Fatal(err)
	}
	_, err := readResponseFor(&wire, Request{Kind: ReqGet, IDs: []string{asked}})
	if !errors.Is(err, ErrUnrequestedData) {
		t.Fatalf("unrequested event error = %v, want ErrUnrequestedData", err)
	}

	// More events than ids requested.
	wire.Reset()
	_ = writeFrame(&wire, Response{Events: []protocol.Event{{EventID: asked}, {EventID: asked}}})
	if _, err := readResponseFor(&wire, Request{Kind: ReqGet, IDs: []string{asked}}); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("too many events error = %v, want ErrResponseTooLarge", err)
	}

	// Stray field for the kind.
	wire.Reset()
	_ = writeFrame(&wire, Response{Events: []protocol.Event{{EventID: asked}}})
	if _, err := readResponseFor(&wire, Request{Kind: ReqHave}); !errors.Is(err, ErrUnrequestedData) {
		t.Fatalf("stray events in have = %v, want ErrUnrequestedData", err)
	}
}
