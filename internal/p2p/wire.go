// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/project-abundance/abundance/protocol"
)

// ProtocolID is the stream protocol that carries the sync protocol of
// internal/sync over a libp2p stream. DEVELOPMENT.md §2.3 lists libp2p streams
// as the artifact and event transport; the version suffix is part of the ID so
// a future framing change is a new protocol, not a broken connection.
const ProtocolID = "/abundance/sync/1.0.0"

// MaxFrameBytes is the hard message cap: one length-prefixed frame may not be
// larger than 1 MiB. §15 A05 ("large malicious message") is the acceptance test
// for this constant, and the cap is checked on the declared length before any
// payload is allocated, so a 4 GiB length prefix costs a node nothing.
const MaxFrameBytes = 1 << 20

// MaxIDsPerRequest bounds one id list on the wire. internal/sync already pages
// its own requests; this is the receiving side's own limit, so a peer that
// ignores the paging cannot ask for the whole index in one frame.
const MaxIDsPerRequest = 256

// maxVarintBytes bounds the length prefix itself: a uvarint for a 64-bit value
// is at most 10 bytes, and anything longer is not a length this protocol speaks.
const maxVarintBytes = 10

var (
	// ErrFrameTooLarge reports a frame over the 1 MiB cap, either declared or real.
	ErrFrameTooLarge = errors.New("p2p: frame exceeds the 1 MiB message cap")
	// ErrMalformedFrame reports a frame that is not the JSON this protocol speaks.
	ErrMalformedFrame = errors.New("p2p: malformed frame")
	// ErrProtocolViolation reports a request/response sequence this node will not continue.
	ErrProtocolViolation = errors.New("p2p: protocol violation")
	// ErrPeerRefused reports that the remote node answered with an error.
	ErrPeerRefused = errors.New("p2p: peer refused the request")
)

// Request kinds. One stream carries any number of requests, each answered by
// one or more Response frames.
const (
	ReqHave          = "have"
	ReqGet           = "get"
	ReqHaveArtifacts = "have_artifacts"
	ReqGetArtifact   = "get_artifact"
)

// Request is one sync request: which ids do you have, give me these ids, which
// artifacts do you have, give me this artifact.
type Request struct {
	Kind string `json:"kind"`
	// IDs is the id list for ReqGet, and the filter for ReqHave when non-empty.
	IDs []string `json:"ids,omitempty"`
	// Hash is the artifact address for ReqGetArtifact.
	Hash string `json:"hash,omitempty"`
}

// Response answers one Request. More is true when this node is still sending
// the same answer in the next frame, which is how one answer stays under
// MaxFrameBytes without the client having to guess where it ends.
type Response struct {
	// Error is non-empty when this node refuses the request. It is always a
	// single frame and it always ends the answer.
	Error string `json:"error,omitempty"`
	// IDs answers ReqHave.
	IDs []string `json:"ids,omitempty"`
	// Events answers ReqGet.
	Events []protocol.Event `json:"events,omitempty"`
	// Artifacts answers ReqHaveArtifacts.
	Artifacts []string `json:"artifacts,omitempty"`
	// Artifact answers ReqGetArtifact.
	Artifact []byte `json:"artifact,omitempty"`
	// Has answers ReqGetArtifact for an address this node cannot serve.
	Has *bool `json:"has,omitempty"`
	// More continues this answer in the next frame.
	More bool `json:"more,omitempty"`
}

// writeFrame writes one varint-length-prefixed JSON frame.
func writeFrame(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("p2p: encoding frame: %w", err)
	}
	return writeRawFrame(w, data)
}

// writeRawFrame writes already-encoded bytes as one frame, enforcing the cap on
// the sender side too: a node must not send what it knows a peer must refuse.
func writeRawFrame(w io.Writer, data []byte) error {
	if len(data) > MaxFrameBytes {
		return fmt.Errorf("%w: %d bytes", ErrFrameTooLarge, len(data))
	}
	buf := binary.AppendUvarint(nil, uint64(len(data)))
	if _, err := w.Write(buf); err != nil {
		return fmt.Errorf("p2p: writing frame length: %w", err)
	}
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("p2p: writing frame: %w", err)
	}
	return nil
}

// readFrame reads one frame. The declared length is checked before the payload
// is allocated, which is the whole point of the cap.
func readFrame(r io.Reader) ([]byte, error) {
	n, err := readFrameLength(r)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("%w: zero-length frame", ErrMalformedFrame)
	}
	if n > MaxFrameBytes {
		return nil, fmt.Errorf("%w: peer declared %d bytes", ErrFrameTooLarge, n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("%w: frame ended early: %v", ErrMalformedFrame, err)
		}
		return nil, err
	}
	return buf, nil
}

// readFrameLength reads the varint length prefix only, so an oversized message
// is rejected without reading a single payload byte.
func readFrameLength(r io.Reader) (int, error) {
	var (
		shift uint
		val   uint64
		read  int
	)
	for {
		b, err := readOneByte(r)
		if err != nil {
			return 0, err
		}
		read++
		if read > maxVarintBytes {
			return 0, fmt.Errorf("%w: length prefix longer than %d bytes", ErrMalformedFrame, maxVarintBytes)
		}
		val |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			if val > MaxFrameBytes {
				return 0, fmt.Errorf("%w: peer declared %d bytes", ErrFrameTooLarge, val)
			}
			return int(val), nil
		}
		shift += 7
	}
}

// readOneByte reads exactly one byte, mapping EOF to io.EOF so a clean stream
// close is not mistaken for a malformed frame.
func readOneByte(r io.Reader) (byte, error) {
	var tmp [1]byte
	if _, err := io.ReadFull(r, tmp[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return 0, io.EOF
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, io.EOF
		}
		return 0, err
	}
	return tmp[0], nil
}

// writeRequest writes one request frame and flushes it.
func writeRequest(w io.Writer, req Request) error {
	if len(req.IDs) > MaxIDsPerRequest {
		return fmt.Errorf("%w: %d ids in one request (max %d)", ErrProtocolViolation, len(req.IDs), MaxIDsPerRequest)
	}
	if err := writeFrame(w, req); err != nil {
		return err
	}
	return flush(w)
}

// writeResponse writes an answer, splitting it into as many frames as the cap
// requires and marking every frame but the last with More.
func writeResponse(w io.Writer, resp Response) error {
	if resp.Error != "" {
		if err := writeFrame(w, Response{Error: resp.Error}); err != nil {
			return err
		}
		return flush(w)
	}
	switch {
	case len(resp.Events) > 0:
		if err := writeEventFrames(w, resp.Events); err != nil {
			return err
		}
		return flush(w)
	case len(resp.IDs) > 0:
		if err := writeStringFrames(w, "ids", resp.IDs); err != nil {
			return err
		}
		return flush(w)
	case len(resp.Artifacts) > 0:
		if err := writeStringFrames(w, "artifacts", resp.Artifacts); err != nil {
			return err
		}
		return flush(w)
	default:
		if err := writeFrame(w, resp); err != nil {
			return err
		}
		return flush(w)
	}
}

// writeEventFrames sends events in frames that each fit under the cap. Sizes
// are measured by marshalling each event once, so the split is exact rather
// than an estimate that a strict reader then rejects.
func writeEventFrames(w io.Writer, events []protocol.Event) error {
	overhead, err := frameOverhead(func() Response { return Response{Events: []protocol.Event{}} })
	if err != nil {
		return err
	}
	start := 0
	cur := overhead
	for i := range events {
		data, err := json.Marshal(events[i])
		if err != nil {
			return fmt.Errorf("p2p: encoding event: %w", err)
		}
		if len(data) > MaxFrameBytes-overhead {
			return fmt.Errorf("%w: a single event needs %d bytes", ErrFrameTooLarge, len(data))
		}
		item := len(data)
		if i > start {
			item++ // the comma between two events
		}
		if cur+item > MaxFrameBytes && i > start {
			if err := writeFrame(w, Response{Events: events[start:i], More: true}); err != nil {
				return err
			}
			start = i
			cur = overhead
		}
		cur += item
	}
	return writeFrame(w, Response{Events: events[start:], More: false})
}

// writeStringFrames sends a long id or artifact list in cap-sized frames.
func writeStringFrames(w io.Writer, field string, values []string) error {
	overhead, err := frameOverhead(func() Response {
		if field == "artifacts" {
			return Response{Artifacts: []string{}}
		}
		return Response{IDs: []string{}}
	})
	if err != nil {
		return err
	}
	start := 0
	cur := overhead
	for i := range values {
		item := 3 + len(values[i]) // quotes and a comma
		if i == start {
			item--
		}
		if cur+item > MaxFrameBytes && i > start {
			batch := values[start:i]
			if err := writeFrame(w, chunk(field, batch, true)); err != nil {
				return err
			}
			start = i
			cur = overhead
		}
		cur += item
	}
	return writeFrame(w, chunk(field, values[start:], false))
}

// chunk builds a partial answer frame for the named list field.
func chunk(field string, values []string, more bool) Response {
	if field == "artifacts" {
		return Response{Artifacts: values, More: more}
	}
	return Response{IDs: values, More: more}
}

// frameOverhead measures the framing cost of an empty answer of this shape,
// so the chunk boundary is computed from real byte counts.
func frameOverhead(build func() Response) (int, error) {
	data, err := json.Marshal(build())
	if err != nil {
		return 0, fmt.Errorf("p2p: measuring frame overhead: %w", err)
	}
	return len(data), nil
}

// Response bounds. They are checked as frames arrive, so a peer streaming
// More=true frames is cut off at the cap instead of at memory exhaustion.
const (
	// MaxListEntries bounds an id or artifact-address list in one answer.
	MaxListEntries = 1 << 17
	// maxEventWireBytes is the declared size limit of one event on the wire: the
	// 64 KiB canonical payload plus envelope, parents and signature.
	maxEventWireBytes = 128 << 10
	// listBytesPerEntry is the wire cost of one quoted 64-hex id and its comma,
	// with slack for a "sha256:" prefix.
	listBytesPerEntry = 80
)

var (
	// ErrResponseTooLarge reports an answer that went past the byte, frame or
	// entry cap for its request kind.
	ErrResponseTooLarge = errors.New("p2p: response exceeds the cap for its request")
	// ErrUnrequestedData reports an answer carrying data that was not asked for.
	ErrUnrequestedData = errors.New("p2p: response carries data that was not requested")
)

// respLimits is what one request kind may be answered with.
type respLimits struct {
	maxBytes   int // total frame bytes across the whole answer
	maxFrames  int
	maxIDs     int
	maxEvents  int
	maxArtfct  int // raw artifact bytes
	maxAddrs   int
	wantEvents map[string]struct{} // nil: any event is acceptable
	kind       string              // "" accepts every field (kind unknown)
}

// limitsFor derives the answer caps from the request that was sent.
func limitsFor(req Request) respLimits {
	switch req.Kind {
	case ReqHave:
		return respLimits{kind: req.Kind, maxIDs: MaxListEntries,
			maxBytes: MaxListEntries * listBytesPerEntry, maxFrames: MaxListEntries*listBytesPerEntry/(MaxFrameBytes/2) + 2}
	case ReqHaveArtifacts:
		return respLimits{kind: req.Kind, maxAddrs: MaxListEntries,
			maxBytes: MaxListEntries * listBytesPerEntry, maxFrames: MaxListEntries*listBytesPerEntry/(MaxFrameBytes/2) + 2}
	case ReqGet:
		want := make(map[string]struct{}, len(req.IDs))
		for _, id := range req.IDs {
			want[id] = struct{}{}
		}
		n := len(req.IDs)
		return respLimits{kind: req.Kind, maxEvents: n, wantEvents: want,
			maxBytes: n*maxEventWireBytes + 4096, maxFrames: n + 1}
	case ReqGetArtifact:
		// An artifact is base64 inside one JSON frame, so one frame is the answer.
		return respLimits{kind: req.Kind, maxArtfct: MaxFrameBytes, maxBytes: MaxFrameBytes, maxFrames: 1}
	}
	return respLimits{kind: req.Kind}
}

// readResponse reads answer frames for a request of unknown kind, under the
// generic caps. Callers that know the request use readResponseFor.
func readResponse(r io.Reader) (Response, error) {
	return readResponseLimited(r, respLimits{
		maxIDs: MaxListEntries, maxAddrs: MaxListEntries, maxEvents: MaxListEntries,
		maxArtfct: MaxFrameBytes, maxBytes: MaxListEntries * listBytesPerEntry, maxFrames: 64,
	})
}

// readResponseFor reads the answer to req under the caps for its kind.
func readResponseFor(r io.Reader, req Request) (Response, error) {
	return readResponseLimited(r, limitsFor(req))
}

// readResponseLimited reads answer frames until a frame says the answer is
// finished, and turns a remote error frame into an error. Every frame is
// counted against lim before its content is kept.
func readResponseLimited(r io.Reader, lim respLimits) (Response, error) {
	var out Response
	frames, total := 0, 0
	var got map[string]struct{}
	if lim.wantEvents != nil {
		got = map[string]struct{}{}
	}
	for {
		data, err := readFrame(r)
		if err != nil {
			return out, err
		}
		frames++
		total += len(data)
		if frames > lim.maxFrames && lim.maxFrames > 0 {
			return Response{}, fmt.Errorf("%w: more than %d frames", ErrResponseTooLarge, lim.maxFrames)
		}
		if total > lim.maxBytes && lim.maxBytes > 0 {
			return Response{}, fmt.Errorf("%w: more than %d bytes", ErrResponseTooLarge, lim.maxBytes)
		}
		var resp Response
		dec := json.NewDecoder(readerOf(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&resp); err != nil {
			return out, fmt.Errorf("%w: %v", ErrMalformedFrame, err)
		}
		if resp.Error != "" {
			return out, fmt.Errorf("%w: %s", ErrPeerRefused, resp.Error)
		}
		if err := checkShape(lim, resp); err != nil {
			return Response{}, err
		}
		if len(out.IDs)+len(resp.IDs) > lim.maxIDs && lim.maxIDs > 0 {
			return Response{}, fmt.Errorf("%w: id list over %d entries", ErrResponseTooLarge, lim.maxIDs)
		}
		if len(out.Artifacts)+len(resp.Artifacts) > lim.maxAddrs && lim.maxAddrs > 0 {
			return Response{}, fmt.Errorf("%w: artifact list over %d entries", ErrResponseTooLarge, lim.maxAddrs)
		}
		if len(out.Events)+len(resp.Events) > lim.maxEvents && lim.maxEvents > 0 {
			return Response{}, fmt.Errorf("%w: more than %d events", ErrResponseTooLarge, lim.maxEvents)
		}
		if len(out.Artifact)+len(resp.Artifact) > lim.maxArtfct {
			return Response{}, fmt.Errorf("%w: artifact over %d bytes", ErrResponseTooLarge, lim.maxArtfct)
		}
		for i := range resp.Events {
			if got == nil {
				break
			}
			id := resp.Events[i].EventID
			if _, ok := lim.wantEvents[id]; !ok {
				return Response{}, fmt.Errorf("%w: event %q was not requested", ErrUnrequestedData, id)
			}
			if _, dup := got[id]; dup {
				return Response{}, fmt.Errorf("%w: event %q served twice", ErrUnrequestedData, id)
			}
			got[id] = struct{}{}
		}
		out.IDs = append(out.IDs, resp.IDs...)
		out.Events = append(out.Events, resp.Events...)
		out.Artifacts = append(out.Artifacts, resp.Artifacts...)
		if len(resp.Artifact) > 0 {
			out.Artifact = append(out.Artifact, resp.Artifact...)
		}
		if resp.Has != nil {
			v := *resp.Has
			out.Has = &v
		}
		if !resp.More {
			return out, nil
		}
	}
}

// checkShape refuses fields that do not belong to the request kind.
func checkShape(lim respLimits, resp Response) error {
	var stray string
	switch lim.kind {
	case ReqHave:
		if len(resp.Events) > 0 || len(resp.Artifacts) > 0 || len(resp.Artifact) > 0 {
			stray = "events, artifacts or artifact bytes for a have request"
		}
	case ReqHaveArtifacts:
		if len(resp.Events) > 0 || len(resp.IDs) > 0 || len(resp.Artifact) > 0 {
			stray = "events, ids or artifact bytes for a have_artifacts request"
		}
	case ReqGet:
		if len(resp.IDs) > 0 || len(resp.Artifacts) > 0 || len(resp.Artifact) > 0 {
			stray = "ids, artifacts or artifact bytes for a get request"
		}
	case ReqGetArtifact:
		if len(resp.IDs) > 0 || len(resp.Events) > 0 || len(resp.Artifacts) > 0 {
			stray = "ids, events or artifacts for a get_artifact request"
		}
	}
	if stray != "" {
		return fmt.Errorf("%w: %s", ErrUnrequestedData, stray)
	}
	return nil
}

// flush flushes w when it is a buffered writer.
func flush(w io.Writer) error {
	if f, ok := w.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

// readerOf wraps bytes as a reader without copying them.
func readerOf(b []byte) io.Reader { return &byteReader{b: b} }

// byteReader is a slice reader, kept explicit so readResponse can decode a
// frame it already holds.
type byteReader struct {
	b   []byte
	pos int
}

func (r *byteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.pos:])
	r.pos += n
	return n, nil
}
