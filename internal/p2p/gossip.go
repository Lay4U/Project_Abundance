// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p-pubsub"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"

	absync "github.com/project-abundance/abundance/internal/sync"
	"github.com/project-abundance/abundance/protocol"
)

// AnnouncementProtocol tags the gossip payload so a node can tell an abundance
// announcement from anything else that lands on the topic.
const AnnouncementProtocol = "abundance-announcement"

// TopicFor builds the GossipSub topic of one campaign. The network ID is part
// of the topic name so two networks on the same transport never share a topic,
// and the campaign ID must be a real content-hash reference (§5.2), which keeps
// a topic name derived from user input from becoming an arbitrary string.
func TopicFor(networkID, campaignID string) (string, error) {
	if networkID == "" {
		return "", fmt.Errorf("p2p: a gossip topic needs a network id")
	}
	if !protocol.ValidID(campaignID) {
		return "", fmt.Errorf("p2p: campaign id %q is not a content-hash reference", campaignID)
	}
	if strings.ContainsAny(networkID, "/ ") {
		return "", fmt.Errorf("p2p: network id %q cannot be used in a topic name", networkID)
	}
	topic := "/abundance/" + networkID + "/" + campaignID + "/events"
	if !validTopicName(topic) {
		return "", fmt.Errorf("p2p: campaign %q gives the invalid topic name %q", campaignID, topic)
	}
	return topic, nil
}

// Announcement is what GossipSub carries: the existence of one event, not the
// event. §4.1 is explicit that gossip announces and a stream delivers, so this
// payload stays small enough that a node never receives an event it did not ask
// for.
type Announcement struct {
	Protocol   string `json:"protocol"`
	NetworkID  string `json:"network_id"`
	CampaignID string `json:"campaign_id"`
	EventID    string `json:"event_id"`
	AuthorKey  string `json:"author_key"`
}

// gossip is one node's GossipSub router and its joined topics.
type gossip struct {
	ps   *pubsub.PubSub
	node *Node

	mu     sync.Mutex
	topics map[string]*pubsub.Topic
	joined map[string]string // campaign id -> topic name
}

// newGossip builds the GossipSub router for a node. Message signing is on, so
// an announcement names the peer that published it and a node can pull the
// announced event from that peer instead of from whoever answers first.
func newGossip(ctx context.Context, h host.Host, n *Node) (*gossip, error) {
	params := pubsub.DefaultGossipSubParams()
	if n.cfg.GossipHeartbeat > 0 {
		params.HeartbeatInterval = n.cfg.GossipHeartbeat
	}
	ps, err := pubsub.NewGossipSub(ctx, h,
		pubsub.WithMessageSigning(true),
		pubsub.WithMaxMessageSize(MaxFrameBytes),
		pubsub.WithGossipSubParams(params),
	)
	if err != nil {
		return nil, fmt.Errorf("p2p: creating GossipSub: %w", err)
	}
	return &gossip{
		ps:     ps,
		node:   n,
		topics: map[string]*pubsub.Topic{},
		joined: map[string]string{},
	}, nil
}

// addDirectPeer tells GossipSub to treat a peer as a direct peer, which is how a
// manually added peer joins the mesh immediately instead of waiting for a
// discovery service this node does not run.
func (g *gossip) addDirectPeer(info peer.AddrInfo) {
	if err := g.ps.AddDirectPeer(info); err != nil {
		return
	}
}

// removeDirectPeer undoes that when the user forgets the peer.
func (g *gossip) removeDirectPeer(id peer.ID) {
	_ = g.ps.RemoveDirectPeer(id)
}

// topicFor joins (once) and returns the topic of a campaign.
func (g *gossip) topicFor(campaignID string) (*pubsub.Topic, string, error) {
	topicName, err := TopicFor(g.node.cfg.NetworkID, campaignID)
	if err != nil {
		return nil, "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if t := g.topics[topicName]; t != nil {
		return t, topicName, nil
	}
	t, err := g.ps.Join(topicName)
	if err != nil {
		return nil, "", fmt.Errorf("p2p: joining topic %s: %w", topicName, err)
	}
	g.topics[topicName] = t
	g.joined[campaignID] = topicName
	return t, topicName, nil
}

// announce publishes that this node holds an event.
func (g *gossip) announce(ctx context.Context, e *protocol.Event) error {
	t, topicName, err := g.topicFor(e.CampaignID)
	if err != nil {
		return err
	}
	ann := Announcement{
		Protocol:   AnnouncementProtocol,
		NetworkID:  e.NetworkID,
		CampaignID: e.CampaignID,
		EventID:    e.EventID,
		AuthorKey:  e.AuthorKey,
	}
	data, err := json.Marshal(ann)
	if err != nil {
		return fmt.Errorf("p2p: encoding announcement: %w", err)
	}
	if len(data) > MaxFrameBytes {
		return fmt.Errorf("%w: announcement is %d bytes", ErrFrameTooLarge, len(data))
	}
	if err := t.Publish(ctx, data); err != nil {
		return fmt.Errorf("p2p: publishing announcement of event %s on %s: %w", e.EventID, topicName, err)
	}
	return nil
}

// watch joins a campaign topic and returns the pull loop that follows it.
func (g *gossip) watch(ctx context.Context, campaignID string) (*campaignWatch, error) {
	t, topicName, err := g.topicFor(campaignID)
	if err != nil {
		return nil, err
	}
	sub, err := t.Subscribe()
	if err != nil {
		return nil, fmt.Errorf("p2p: subscribing to %s: %w", topicName, err)
	}
	return &campaignWatch{
		gossip:     g,
		campaignID: campaignID,
		topicName:  topicName,
		topic:      t,
		sub:        sub,
		done:       make(chan struct{}),
	}, nil
}

// Watching lists the campaigns this node currently follows.
func (n *Node) Watching() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]string, 0, len(n.campaign))
	for id := range n.campaign {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// GossipPeers lists the peers GossipSub believes are subscribed to this node's
// topic for a campaign. A status command uses it to show who a node is actually
// exchanging with, and a test uses it as the point where a mesh is formed and a
// publish is guaranteed to be seen.
func (n *Node) GossipPeers(campaignID string) []peer.ID {
	if n.gossip == nil {
		return nil
	}
	name, err := TopicFor(n.cfg.NetworkID, campaignID)
	if err != nil {
		return nil
	}
	g := n.gossip
	g.mu.Lock()
	_, joined := g.joined[campaignID]
	g.mu.Unlock()
	if !joined {
		// A topic this node never joined has no view of who follows it.
		return nil
	}
	out := g.ps.ListPeers(name)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// close leaves every topic and shuts the router down.
func (g *gossip) close() {
	g.mu.Lock()
	topics := make([]*pubsub.Topic, 0, len(g.topics))
	for name, t := range g.topics {
		topics = append(topics, t)
		delete(g.topics, name)
	}
	g.joined = map[string]string{}
	g.mu.Unlock()
	sort.Slice(topics, func(i, j int) bool { return topics[i].String() < topics[j].String() })
	for _, t := range topics {
		_ = t.Close()
	}
}

// campaignWatch is one campaign's subscription plus the loop that turns
// announcements into pulled events.
type campaignWatch struct {
	gossip     *gossip
	campaignID string
	topicName  string
	topic      *pubsub.Topic
	sub        *pubsub.Subscription

	once sync.Once
	done chan struct{}
}

// CampaignID is the campaign this watcher follows.
func (w *campaignWatch) CampaignID() string { return w.campaignID }

// run reads announcements until ctx ends or the watcher is stopped. One
// announcement at a time keeps a node's pull requests sequential, which is what
// DEVELOPMENT.md §2.5 means by a small replication plan rather than a fan-out.
func (w *campaignWatch) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-w.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	for {
		msg, err := w.sub.Next(ctx)
		if err != nil {
			// A watcher ends in three ways: the caller's context ended, this node
			// stopped following the campaign, or the router really did fail. Only
			// the third is worth reporting.
			if errors.Is(err, context.Canceled) || errors.Is(err, pubsub.ErrSubscriptionCancelled) {
				return nil
			}
			return fmt.Errorf("p2p: reading %s: %w", w.topicName, err)
		}
		if err := w.gossip.node.handleAnnouncement(ctx, w.campaignID, msg); err != nil {
			// A bad announcement is dropped rather than fatal: one malformed
			// message from one peer must not stop this node's replication.
			continue
		}
	}
}

// stop leaves the subscription. The topic stays joined while any other watcher
// or announcement needs it, and gossip.close() on node shutdown closes it.
func (w *campaignWatch) stop() {
	w.once.Do(func() {
		close(w.done)
		w.sub.Cancel()
	})
}

// handleAnnouncement validates one announcement and pulls the event it names
// from the peer that announced it.
func (n *Node) handleAnnouncement(ctx context.Context, campaignID string, msg *pubsub.Message) error {
	from := msg.GetFrom()
	if from == "" {
		return fmt.Errorf("%w: announcement with no author", ErrMalformedAnnouncement)
	}
	if from == n.id.ID {
		return nil // our own announcement echoed back
	}
	if !n.budget.admitAnnouncement(from) {
		// Refused before decoding or pulling. The sender's next announcement, or
		// the periodic anti-entropy sync, carries whatever this one would have said.
		return fmt.Errorf("%w: announcement from %s dropped", ErrRateLimited, from)
	}
	if msg.GetTopic() != "" {
		expected, err := TopicFor(n.cfg.NetworkID, campaignID)
		if err == nil && msg.GetTopic() != expected {
			return fmt.Errorf("%w: announcement on topic %s for campaign %s", ErrMalformedAnnouncement, msg.GetTopic(), campaignID)
		}
	}
	var ann Announcement
	dec := json.NewDecoder(readerOf(msg.Data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ann); err != nil {
		return fmt.Errorf("%w: %v", ErrMalformedAnnouncement, err)
	}
	if ann.Protocol != AnnouncementProtocol {
		return fmt.Errorf("%w: payload protocol %q", ErrMalformedAnnouncement, ann.Protocol)
	}
	if ann.NetworkID != n.cfg.NetworkID {
		return fmt.Errorf("%w: announcement belongs to network %q", ErrMalformedAnnouncement, ann.NetworkID)
	}
	if ann.CampaignID != campaignID {
		return fmt.Errorf("%w: announcement for campaign %q on campaign %s", ErrMalformedAnnouncement, ann.CampaignID, campaignID)
	}
	if !protocol.ValidID(ann.EventID) {
		return fmt.Errorf("%w: event id %q is not a content hash", ErrMalformedAnnouncement, ann.EventID)
	}

	// An announced event this node already holds needs no pull at all.
	missing, err := n.index.MissingIDs(ctx, []string{ann.EventID})
	if err != nil {
		return fmt.Errorf("p2p: checking announced event %s: %w", ann.EventID, err)
	}
	if len(missing) == 0 {
		return nil
	}

	// §4.1: gossip announces, a stream delivers. Ask the announcing peer, not
	// the first peer that answers, for the announced id only (and the bounded
	// parent chase that keeps the DAG whole). Anything else is repaired by the
	// periodic anti-entropy sync, not by one announcement.
	res, err := n.pullAnnounced(ctx, from, ann.EventID)
	if err != nil {
		return fmt.Errorf("p2p: pulling announced event %s from %s: %w", ann.EventID, from, err)
	}
	if res.Ingested == 0 {
		// The peer announced something it would not serve. §12 rule 6 lets a node
		// drop a failed exchange, but it must say which one it dropped.
		missing, err := n.index.MissingIDs(ctx, []string{ann.EventID})
		if err != nil {
			return fmt.Errorf("p2p: checking announced event %s: %w", ann.EventID, err)
		}
		if len(missing) > 0 {
			return fmt.Errorf("p2p: peer %s announced event %s and did not serve it", from, ann.EventID)
		}
	}
	n.addSeen(res.Ingested)
	return nil
}

// Bounds of an announcement-triggered pull: the announced event plus a short
// chase of its missing parents, and no artifacts.
const (
	announcePullRounds = 4
	announcePullEvents = 64
)

// MaxPullDuration bounds one whole sync exchange, including the wait for the
// node's single pull slot, so a slow remote cannot hold the slot indefinitely.
const MaxPullDuration = 2 * time.Minute

// announcedPeer is a remote that advertises only the announced id and serves at
// most announcePullEvents ids in total.
type announcedPeer struct {
	*Remote
	id        string
	requested int
}

func (a *announcedPeer) HaveContext(context.Context) ([]string, error) { return []string{a.id}, nil }

func (a *announcedPeer) GetContext(ctx context.Context, ids []string) ([]protocol.Event, error) {
	if a.requested+len(ids) > announcePullEvents {
		return nil, fmt.Errorf("%w: announcement pull wants more than %d events", ErrRateLimited, announcePullEvents)
	}
	a.requested += len(ids)
	return a.Remote.GetContext(ctx, ids)
}

// pullAnnounced pulls one announced event (and bounded parents) from one peer.
func (n *Node) pullAnnounced(ctx context.Context, id peer.ID, eventID string) (absync.Result, error) {
	return n.runPull(ctx, func(ctx context.Context) (absync.Result, error) {
		r, err := n.Remote(id)
		if err != nil {
			return absync.Result{}, err
		}
		return absync.SyncFrom(ctx, n.local, &announcedPeer{Remote: r, id: eventID},
			absync.Options{MaxRounds: announcePullRounds, NoArtifacts: true})
	})
}

// pullFrom runs one full internal/sync exchange with one peer.
func (n *Node) pullFrom(ctx context.Context, id peer.ID) (absync.Result, error) {
	return n.runPull(ctx, func(ctx context.Context) (absync.Result, error) {
		r, err := n.Remote(id)
		if err != nil {
			return absync.Result{}, err
		}
		return absync.SyncFrom(ctx, n.local, r, absync.Options{})
	})
}

// runPull takes the node's single pull slot under a bounded deadline and runs fn.
func (n *Node) runPull(ctx context.Context, fn func(context.Context) (absync.Result, error)) (absync.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, MaxPullDuration)
	defer cancel()
	select {
	case n.pullSem <- struct{}{}:
	case <-ctx.Done():
		return absync.Result{}, ctx.Err()
	}
	defer func() { <-n.pullSem }()
	return fn(ctx)
}

// validTopicName checks the shape GossipSub expects: slash-separated non-empty
// segments. Join itself does not validate a name, so this node checks its own
// before it publishes anything into a topic it cannot name back.
func validTopicName(name string) bool {
	if len(name) < 3 || name[0] != '/' {
		return false
	}
	segments := strings.Split(strings.TrimPrefix(name, "/"), "/")
	if len(segments) < 2 {
		return false
	}
	for _, s := range segments {
		if s == "" {
			return false
		}
	}
	return true
}

// ErrMalformedAnnouncement reports a gossip payload this node will not act on.
var ErrMalformedAnnouncement = errors.New("p2p: malformed event announcement")
