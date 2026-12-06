// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/libp2p/go-libp2p/core/network"

	"github.com/project-abundance/abundance/protocol"
)

// handleStream serves one inbound sync stream: requests in, answers out, until
// the peer closes it or breaks the framing. A stream carries any number of
// requests so a paged Get does not pay a new connection per page.
func (n *Node) handleStream(s network.Stream) {
	defer func() {
		if err := s.Close(); err != nil {
			_ = s.Reset()
		}
	}()
	id := s.Conn().RemotePeer()
	meter := &countingWriter{w: s}
	w := bufio.NewWriter(meter)
	if !n.budget.openStream(id) {
		n.reject(w, ErrTooManyStreams)
		return
	}
	defer n.budget.closeStream(id)
	r := bufio.NewReader(s)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for {
		// The deadline is per request: a peer may keep the stream open for a
		// whole sync round, but it may not hold a stream open while silent.
		if err := s.SetDeadline(time.Now().Add(n.timeout)); err != nil {
			return
		}
		data, err := readFrame(r)
		if err != nil {
			switch {
			case errors.Is(err, io.EOF):
				return // the peer finished
			case errors.Is(err, ErrFrameTooLarge):
				n.budget.countOversize()
				n.reject(w, err)
			case errors.Is(err, ErrMalformedFrame):
				n.reject(w, err)
			}
			return
		}
		// Over budget ends the stream: the peer gets one protocol error frame
		// and nothing it asked for is served.
		if !n.budget.admitRequest(id, len(data)) {
			n.reject(w, ErrRateLimited)
			return
		}
		req, err := decodeRequest(data)
		if err != nil {
			n.reject(w, err)
			return
		}
		// The DB work gets the same budget as the wire work, so a slow query
		// cannot outlive the stream that asked for it.
		reqCtx, cancelReq := context.WithTimeout(ctx, n.timeout)
		resp, err := n.serve(reqCtx, req)
		cancelReq()
		if err != nil {
			n.reject(w, err)
			return
		}
		before := meter.n
		if err := writeResponse(w, resp); err != nil {
			return
		}
		n.budget.chargeBytes(id, meter.n-before)
	}
}

// countingWriter counts the bytes that reach the stream, so a response is charged
// to the peer's byte budget as it is actually sent.
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	m, err := c.w.Write(p)
	c.n += int64(m)
	return m, err
}

// reject answers with an error frame and flushes it. The stream is closed
// afterwards by the handler, so one malformed frame ends one stream, not one
// node: §12 rule 6 lets a node drop a failed exchange, and this is where this
// transport exercises that right.
func (n *Node) reject(w *bufio.Writer, cause error) {
	if err := writeFrame(w, Response{Error: cause.Error()}); err != nil {
		return
	}
	_ = w.Flush()
}

// decodeRequest parses one request frame and rejects anything this protocol does
// not define. Unknown fields are refused rather than ignored, because a peer
// that sends a field this node does not understand is speaking a different
// protocol.
func decodeRequest(data []byte) (Request, error) {
	var req Request
	dec := json.NewDecoder(readerOf(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return Request{}, fmt.Errorf("%w: %v", ErrMalformedFrame, err)
	}
	switch req.Kind {
	case ReqHave, ReqGet, ReqHaveArtifacts, ReqGetArtifact:
	default:
		return Request{}, fmt.Errorf("%w: unknown request kind %q", ErrProtocolViolation, req.Kind)
	}
	if len(req.IDs) > MaxIDsPerRequest {
		return Request{}, fmt.Errorf("%w: %d ids in one request (max %d)", ErrProtocolViolation, len(req.IDs), MaxIDsPerRequest)
	}
	return req, nil
}

// serve answers one request out of the local index. Nothing here reads a peer's
// data, and nothing here returns a row the peer did not ask for.
func (n *Node) serve(ctx context.Context, req Request) (Response, error) {
	switch req.Kind {
	case ReqHave:
		ids, err := n.index.HaveIDs(ctx)
		if err != nil {
			return Response{}, fmt.Errorf("p2p: listing event ids: %w", err)
		}
		if len(req.IDs) > 0 {
			// A filtered ask is answered with the intersection, which is how a
			// peer with a huge local index pages its own request.
			want := make(map[string]struct{}, len(req.IDs))
			for _, id := range req.IDs {
				if !protocol.ValidID(id) {
					return Response{}, fmt.Errorf("%w: event id %q is not a content hash", ErrProtocolViolation, id)
				}
				want[id] = struct{}{}
			}
			filtered := ids[:0]
			for _, id := range ids {
				if _, ok := want[id]; ok {
					filtered = append(filtered, id)
				}
			}
			ids = filtered
		}
		return Response{IDs: ids}, nil

	case ReqGet:
		if len(req.IDs) == 0 {
			return Response{Events: nil}, nil
		}
		for _, id := range req.IDs {
			if !protocol.ValidID(id) {
				return Response{}, fmt.Errorf("%w: event id %q is not a content hash", ErrProtocolViolation, id)
			}
		}
		events, err := n.index.Events(ctx, req.IDs)
		if err != nil {
			return Response{}, fmt.Errorf("p2p: serving events: %w", err)
		}
		out := make([]protocol.Event, 0, len(events))
		for _, e := range events {
			if e == nil {
				continue
			}
			if e.NetworkID != n.cfg.NetworkID {
				continue // this node only serves its own network
			}
			out = append(out, *e)
		}
		return Response{Events: out}, nil

	case ReqHaveArtifacts:
		hashes, err := n.index.HaveArtifacts(ctx)
		if err != nil {
			return Response{}, fmt.Errorf("p2p: listing artifacts: %w", err)
		}
		return Response{Artifacts: hashes}, nil

	case ReqGetArtifact:
		if req.Hash == "" {
			return Response{}, fmt.Errorf("%w: get_artifact with no address", ErrProtocolViolation)
		}
		// An artifact address is the bare hex digest §4.1 stores in the CAS, and a
		// peer may spell it the §5.2 way too. Both mean the same bytes; anything
		// else is not an address.
		addr, ok := protocol.ArtifactAddress(req.Hash)
		if !ok {
			return Response{}, fmt.Errorf("%w: artifact address %q is not a content address", ErrProtocolViolation, req.Hash)
		}
		data, err := n.index.ArtifactBytes(ctx, addr)
		if err != nil {
			return Response{}, fmt.Errorf("p2p: serving artifact %s: %w", req.Hash, err)
		}
		if data == nil {
			absent := false
			return Response{Has: &absent}, nil
		}
		if len(data) > MaxFrameBytes {
			return Response{}, fmt.Errorf("%w: artifact %s is %d bytes", ErrFrameTooLarge, req.Hash, len(data))
		}
		present := true
		return Response{Artifact: data, Has: &present}, nil
	}
	return Response{}, fmt.Errorf("%w: unknown request kind %q", ErrProtocolViolation, req.Kind)
}
