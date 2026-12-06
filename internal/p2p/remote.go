// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/project-abundance/abundance/protocol"
)

// Remote is one peer as seen from this node. It implements sync.Peer,
// sync.StrictPeer and sync.ArtifactPeer, so internal/sync drives it unchanged:
// the transport layer adds no sync semantics of its own.
//
// The strict methods are the real ones. The sync.Peer methods are wrappers that
// return nil on failure, which is why internal/sync prefers StrictPeer: a
// transport failure must not be mistaken for "this peer has nothing".
type Remote struct {
	node    *Node
	info    peer.AddrInfo
	timeout time.Duration
}

// PeerID is the peer this client talks to.
func (r *Remote) PeerID() peer.ID { return r.info.ID }

// AddrInfo is the peer's known addresses.
func (r *Remote) AddrInfo() peer.AddrInfo { return r.info }

// HaveContext returns the event ids this peer says it can serve.
func (r *Remote) HaveContext(ctx context.Context) ([]string, error) {
	var ids []string
	err := r.withStream(ctx, func(s *syncStream) error {
		resp, err := s.request(Request{Kind: ReqHave})
		if err != nil {
			return err
		}
		ids = resp.IDs
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// GetContext returns the events this peer holds for the given ids, in as many
// cap-sized requests as the id list needs over one stream.
func (r *Remote) GetContext(ctx context.Context, ids []string) ([]protocol.Event, error) {
	var out []protocol.Event
	err := r.withStream(ctx, func(s *syncStream) error {
		for start := 0; start < len(ids); start += MaxIDsPerRequest {
			end := start + MaxIDsPerRequest
			if end > len(ids) {
				end = len(ids)
			}
			resp, err := s.request(Request{Kind: ReqGet, IDs: ids[start:end]})
			if err != nil {
				return err
			}
			out = append(out, resp.Events...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Have implements sync.Peer.
func (r *Remote) Have() []string {
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	ids, err := r.HaveContext(ctx)
	if err != nil {
		return nil
	}
	return ids
}

// Get implements sync.Peer.
func (r *Remote) Get(ids []string) []protocol.Event {
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	events, err := r.GetContext(ctx, ids)
	if err != nil {
		return nil
	}
	return events
}

// HaveArtifacts implements sync.ArtifactPeer.
func (r *Remote) HaveArtifacts() []string {
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	hashes, err := r.HaveArtifactsContext(ctx)
	if err != nil {
		return nil
	}
	return hashes
}

// GetArtifact implements sync.ArtifactPeer.
func (r *Remote) GetArtifact(hash string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	return r.GetArtifactContext(ctx, hash)
}

// HaveArtifactsContext returns the artifact addresses this peer has registered.
func (r *Remote) HaveArtifactsContext(ctx context.Context) ([]string, error) {
	var hashes []string
	err := r.withStream(ctx, func(s *syncStream) error {
		resp, err := s.request(Request{Kind: ReqHaveArtifacts})
		if err != nil {
			return err
		}
		hashes = resp.Artifacts
		return nil
	})
	if err != nil {
		return nil, err
	}
	return hashes, nil
}

// GetArtifactContext fetches one artifact's bytes. internal/store re-hashes them
// before trusting them; this layer only moves bytes and reports a refusal.
func (r *Remote) GetArtifactContext(ctx context.Context, hash string) ([]byte, error) {
	var data []byte
	err := r.withStream(ctx, func(s *syncStream) error {
		resp, err := s.request(Request{Kind: ReqGetArtifact, Hash: hash})
		if err != nil {
			return err
		}
		if resp.Has != nil && !*resp.Has {
			return fmt.Errorf("p2p: peer %s does not have artifact %s", r.info.ID, hash)
		}
		data = resp.Artifact
		return nil
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}

// syncStream is one open stream plus the buffered readers a request round needs.
type syncStream struct {
	stream  network.Stream
	reader  *bufio.Reader
	writer  *bufio.Writer
	timeout time.Duration
}

// request writes one request and reads its whole answer.
func (s *syncStream) request(req Request) (Response, error) {
	if err := s.stream.SetDeadline(time.Now().Add(s.timeout)); err != nil {
		return Response{}, fmt.Errorf("p2p: setting stream deadline: %w", err)
	}
	if err := writeRequest(s.writer, req); err != nil {
		return Response{}, err
	}
	return readResponseFor(s.reader, req)
}

// withStream opens one sync stream to this peer, runs fn on it, and closes it.
func (r *Remote) withStream(ctx context.Context, fn func(*syncStream) error) error {
	if r.node.isClosed() {
		return ErrClosed
	}
	if err := r.node.Connect(ctx, r.info); err != nil {
		return err
	}
	dialCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	// A peer reached through a relay has only a limited connection. libp2p refuses
	// streams on one unless the caller opts in, after waiting for a direct upgrade
	// that loopback and symmetric NATs often never produce. The relay budget bounds
	// what such a sync can carry.
	s, err := r.node.h.NewStream(network.WithAllowLimitedConn(dialCtx, "abundance sync over relay"), r.info.ID, ProtocolID)
	if err != nil {
		return fmt.Errorf("p2p: opening %s stream to %s: %w", ProtocolID, r.info.ID, err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			_ = s.Reset()
		}
	}()
	err = fn(&syncStream{stream: s, reader: bufio.NewReader(s), writer: bufio.NewWriter(s), timeout: r.timeout})
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	if isStreamReset(err) {
		return fmt.Errorf("p2p: stream to %s reset: %w", r.info.ID, err)
	}
	return err
}

// isStreamReset reports a transport-level stream failure, as opposed to a
// protocol error this node can explain to the caller.
func isStreamReset(err error) bool {
	return errors.Is(err, network.ErrReset) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, network.ErrNoConn)
}
