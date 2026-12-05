// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/ipfs/go-cid"
	kad "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/peer"
	libp2pproto "github.com/libp2p/go-libp2p/core/protocol"
	"github.com/multiformats/go-multihash"
)

// DHTProtocolPrefix keeps the abundance DHT apart from the public IPFS DHT: this
// node only asks and answers peers that speak the same prefix.
const DHTProtocolPrefix = libp2pproto.ID("/abundance")

// ErrNoDHT reports a discovery call on a node that was started without the DHT.
var ErrNoDHT = errors.New("p2p: this node runs without the DHT")

// parseBootstrap turns configured bootstrap multiaddrs into AddrInfo. The list
// is supplied by the operator; nothing in this package names a bootstrap node.
// A malformed entry is an error, but an unreachable one is not: liveness is only
// learned by dialling, and bootstrap tolerates dead entries.
func parseBootstrap(raw []string) ([]peer.AddrInfo, error) {
	out := make([]peer.AddrInfo, 0, len(raw))
	for _, s := range raw {
		info, err := peer.AddrInfoFromString(s)
		if err != nil {
			return nil, fmt.Errorf("p2p: bootstrap address %q: %w", s, err)
		}
		out = append(out, *info)
	}
	return out, nil
}

// startDHT creates the Kademlia DHT in server mode, seeded from the bootstrap
// list in order. The DHT keeps every entry that answers and skips the rest, so
// a dead first entry does not stop a node from joining.
func startDHT(ctx context.Context, n *Node, boot []peer.AddrInfo) (*kad.IpfsDHT, error) {
	d, err := kad.New(n.h,
		kad.ProtocolPrefix(DHTProtocolPrefix),
		kad.Mode(kad.ModeServer),
		kad.BootstrapPeers(boot...),
	)
	if err != nil {
		return nil, fmt.Errorf("p2p: starting DHT: %w", err)
	}
	if err := d.Bootstrap(ctx); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("p2p: bootstrapping DHT: %w", err)
	}
	return d, nil
}

// campaignKey is the DHT key a campaign's provider records live under. It is a
// hash of the network and campaign IDs, so two networks never share provider
// records for the same campaign name.
func campaignKey(networkID, campaignID string) (cid.Cid, error) {
	sum := sha256.Sum256([]byte("abundance/campaign/" + networkID + "/" + campaignID))
	mh, err := multihash.Encode(sum[:], multihash.SHA2_256)
	if err != nil {
		return cid.Undef, fmt.Errorf("p2p: campaign key: %w", err)
	}
	return cid.NewCidV1(cid.Raw, mh), nil
}

// ProvideCampaign advertises this node as a holder of a campaign's events in the
// DHT, so a node that knows only the campaign ID can find it.
func (n *Node) ProvideCampaign(ctx context.Context, campaignID string) error {
	if n.dht == nil {
		return ErrNoDHT
	}
	key, err := campaignKey(n.cfg.NetworkID, campaignID)
	if err != nil {
		return err
	}
	if err := n.dht.Provide(ctx, key, true); err != nil {
		return fmt.Errorf("p2p: providing campaign %s: %w", campaignID, err)
	}
	return nil
}

// CampaignProviders asks the DHT which peers provide a campaign, up to count of
// them, excluding this node. It returns what it found before ctx ended.
func (n *Node) CampaignProviders(ctx context.Context, campaignID string, count int) ([]peer.AddrInfo, error) {
	if n.dht == nil {
		return nil, ErrNoDHT
	}
	key, err := campaignKey(n.cfg.NetworkID, campaignID)
	if err != nil {
		return nil, err
	}
	var out []peer.AddrInfo
	for info := range n.dht.FindProvidersAsync(ctx, key, count) {
		if info.ID == n.id.ID {
			continue
		}
		out = append(out, info)
	}
	return out, nil
}

// RoutingTableSize is how many peers the DHT currently knows, for status output
// and for tests waiting on bootstrap.
func (n *Node) RoutingTableSize() int {
	if n.dht == nil {
		return 0
	}
	return n.dht.RoutingTable().Size()
}
