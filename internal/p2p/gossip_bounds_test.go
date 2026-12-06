// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	pubsub "github.com/libp2p/go-libp2p-pubsub"
	pb "github.com/libp2p/go-libp2p-pubsub/pb"
	"github.com/libp2p/go-libp2p/core/peer"

	absync "github.com/project-abundance/abundance/internal/sync"
	"github.com/project-abundance/abundance/protocol"
)

func TestGlobalAnnouncementBudgetAcrossSenders(t *testing.T) {
	b, _ := newTestBudgets(Limits{
		AnnouncementsPerSec: 100, AnnouncementBurst: 100,
		GlobalAnnouncementsPerSec: 0.001, GlobalAnnouncementBurst: 3,
	})
	admitted := 0
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} { // six free authors, one each
		if b.admitAnnouncement(peer.ID(id)) {
			admitted++
		}
	}
	if admitted != 3 {
		t.Fatalf("admitted %d announcements from fresh senders, want the global burst of 3", admitted)
	}
}

func TestAnnouncedPeerIsBounded(t *testing.T) {
	id := refOf("event-announced")
	a := &announcedPeer{id: id}
	have, err := a.HaveContext(context.Background())
	if err != nil || len(have) != 1 || have[0] != id {
		t.Fatalf("HaveContext = %v, %v, want only the announced id", have, err)
	}
	many := make([]string, announcePullEvents+1)
	if _, err := a.GetContext(context.Background(), many); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("GetContext past the cap = %v, want ErrRateLimited", err)
	}
}

func TestOnlyConfiguredPeersAreDirectGossipPeers(t *testing.T) {
	a := startNode(t, "direct-A", nil, true)
	b := startNode(t, "direct-B", nil, true)
	b.addPeer(a)
	waitForConnected(t, a, b.node.PeerID())
	waitForConnected(t, b, a.node.PeerID())
	if a.node.isConfiguredPeer(b.node.PeerID()) {
		t.Fatal("an inbound connection counts as a configured peer")
	}
	if !b.node.isConfiguredPeer(a.node.PeerID()) {
		t.Fatal("a peer added with AddPeer is not a configured peer")
	}
}

func announcementMsg(t *testing.T, from peer.ID, campaignID, eventID string) *pubsub.Message {
	t.Helper()
	topic, err := TopicFor(testNetworkID, campaignID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(Announcement{
		Protocol: AnnouncementProtocol, NetworkID: testNetworkID, CampaignID: campaignID,
		EventID: eventID, AuthorKey: "k",
	})
	if err != nil {
		t.Fatal(err)
	}
	return &pubsub.Message{Message: &pb.Message{From: []byte(from), Data: data, Topic: &topic}}
}

func TestAnnouncementOfHeldEventStartsNoPull(t *testing.T) {
	a := startNode(t, "held-A", nil, true)
	campaign := refOf("campaign-held")
	held := a.event(protocol.KindCampaignCreate, campaign, "", nil, 1700002000, map[string]any{"title": "held"})
	if _, err := a.index.Ingest(context.Background(), held); err != nil {
		t.Fatal(err)
	}
	// The sender is not a reachable peer: any attempted pull would fail.
	stranger := peer.ID("stranger-not-reachable")
	if err := a.node.handleAnnouncement(context.Background(), campaign, announcementMsg(t, stranger, campaign, held.EventID)); err != nil {
		t.Fatalf("announcement of a held event = %v, want no pull and no error", err)
	}
	unheld := refOf("event-not-held")
	if err := a.node.handleAnnouncement(context.Background(), campaign, announcementMsg(t, stranger, campaign, unheld)); err == nil {
		t.Fatal("announcement of an unheld event from an unreachable peer succeeded")
	}
}

func TestPullSlotWaitIsBoundedByDeadline(t *testing.T) {
	a := startNode(t, "slot-A", nil, true)
	a.node.pullSem <- struct{}{} // another pull holds the slot
	defer func() { <-a.node.pullSem }()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := a.node.runPull(ctx, func(context.Context) (absync.Result, error) { return absync.Result{}, nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("runPull = %v, want the deadline error", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("waiting for the pull slot was not bounded")
	}
}
