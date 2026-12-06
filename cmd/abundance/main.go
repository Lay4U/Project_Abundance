// SPDX-License-Identifier: Apache-2.0

// Command abundance is the minimal CLI slice of DEVELOPMENT.md §10 that P1-a
// needs: a node that can be created, started on real transports, and inspected.
//
//	abundance init   --data-dir DIR
//	abundance start  --data-dir DIR --listen MULTIADDR --peer MULTIADDR
//	abundance status --data-dir DIR
//
// The layout is one directory per node, because §4 treats a node as one process
// with one identity, one index and one peer list:
//
//	<data-dir>/node.key   Ed25519 node key, 0600, loaded by internal/p2p
//	<data-dir>/peers.json known peers, re-dialled with backoff after a restart
//	<data-dir>/index.db   the SQLite event index of internal/store
//	<data-dir>/cas/       the content-addressed artifact store
//
// Everything beyond this slice — `peer add`, `campaign list`, `consent set`,
// `contribute`, `export`, the 127.0.0.1 API — is a later task's command; this
// one deliberately adds no second way to do what internal/p2p already does.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

const (
	keyFileName  = "node.key"
	peerFileName = "peers.json"
	indexName    = "index.db"
	casName      = "cas"
)

// defaultDataDir is where a node lives when --data-dir is absent. §10 does not
// fix a path, so the rule is: an environment variable when the operator set one,
// otherwise a directory next to the command, so a first run never writes inside
// the repository's own source tree by accident and never needs $HOME.
func defaultDataDir() string {
	if v := os.Getenv("ABUNDANCE_DATA_DIR"); v != "" {
		return v
	}
	return filepath.Join(".", "abundance-data")
}

// addrList collects a repeated flag: --listen and --peer may each be given more
// than once, which is how a node with both TCP and QUIC is spelled.
type addrList []string

func (a *addrList) String() string { return fmt.Sprintf("%v", *a) }

func (a *addrList) Set(v string) error {
	if v == "" {
		return errors.New("an empty multiaddr")
	}
	*a = append(*a, v)
	return nil
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

// run is the whole CLI behind one function so a test can drive it with its own
// context and buffers instead of spawning a process.
func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		usage(out)
		return 2
	}
	switch args[0] {
	case "init":
		return cmdInit(ctx, out, errOut, args[1:])
	case "start":
		return cmdStart(ctx, out, errOut, args[1:])
	case "status":
		return cmdStatus(ctx, out, errOut, args[1:])
	case "relay":
		return cmdRelay(out, errOut, args[1:])
	case "archive":
		return cmdArchive(out, errOut, args[1:])
	case "consent":
		return cmdConsent(out, errOut, args[1:])
	case "contribute":
		return cmdContribute(ctx, out, errOut, args[1:])
	case "export":
		return cmdExport(ctx, out, errOut, args[1:])
	case "site":
		return cmdSite(out, errOut, args[1:])
	case "eval":
		return cmdEval(out, errOut, args[1:])
	case "api":
		return cmdAPI(ctx, out, errOut, args[1:])
	case "campaign":
		return cmdCampaign(os.Stdin, out, errOut, args[1:])
	case "task":
		return cmdTask(out, errOut, args[1:])
	case "result":
		return cmdResult(os.Stdin, out, errOut, args[1:])
	case "verify":
		return cmdVerify(ctx, out, errOut, args[1:])
	case "-h", "--help", "help":
		usage(out)
		return 0
	default:
		fmt.Fprintf(errOut, "abundance: unknown command %q\n\n", args[0])
		usage(errOut)
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `usage:
  abundance init   [--data-dir DIR] [--network NETWORK_ID]
  abundance start  [--data-dir DIR] [--network NETWORK_ID]
                   [--listen MULTIADDR ...] [--peer MULTIADDR ...] [--quiet]
                   [--telemetry FILE] [--allow-private-relay-addrs]
                   [--bootstrap MULTIADDR ...] [--relay MULTIADDR ...]
  abundance status [--data-dir DIR] [--no-probe]
  abundance relay enable   [--data-dir DIR] --max-kbps N
  abundance archive enable [--data-dir DIR] --max-gb N
  abundance consent set|show [--data-dir DIR] [--contribute|--no-contribute] [--daily-api-usd X]
                   [--max-minutes N] [--executors IDS] [--adapters NAMES]
                   [--approve-campaigns IDS] [--openai-url URL --openai-model M ...]
                   [--operator-id ID] [--external-model] [--publish-evidence]
                   [--relay] [--archive] [--max-input-kb N] [--max-output-kb N]
                   [--max-memory-mb N] [--max-disk-mb N] [--openai-key-file PATH]
  abundance contribute start|stop|verify [--data-dir DIR] [--result EVENT_ID]
  abundance export <campaign> --format zip [--out PATH] [--data-dir DIR]
  abundance site build --bundle DIR|ZIP --out DIR
  abundance api serve [--data-dir DIR] [--listen 127.0.0.1:PORT]
  abundance eval run --campaign DIR --submissions DIR --out DIR [--split dev|heldout]
                   [--heldout-answers FILE]
  abundance campaign inspect <campaign-dir|id>
  abundance campaign publish --dir <campaign-dir> [--data-dir DIR] [--yes]
  abundance eval generate --campaign DIR --split dev --adapter none|ollama|openai-compatible --arms S1,S2,S3,S4 --budget-tokens N --out DIR
  abundance task export <task-id> --campaign DIR --out FILE
  abundance result import --bundle FILE [--campaign DIR] [--data-dir DIR] [--yes]
  abundance verify <result-id> [--data-dir DIR] [--python P] [--worker-dir D]

init   create the node's key, index and peer list if they do not exist yet
start  run the node: QUIC and TCP transports, GossipSub announcements,
       /abundance/sync/1.0.0 streams, and a reconnect loop for --peer, the
       Kademlia DHT seeded from --bootstrap, and reservations on --relay
status report identity, peers, relay and archive settings, and replica
       availability (probes saved peers unless --no-probe)
relay  enable the circuit relay service for other peers, capped at N kbps
archive keep pulled artifacts, up to N GB, so other peers can recover them
consent  local permission for contribution: off by default, zero paid spend by default
contribute start runs approved tasks until none is left, the time cap, or 'contribute stop';
         verify re-runs a deterministic result and records a signed verdict
`)
}

// nodePaths is one node's data directory resolved into its four files.
type nodePaths struct {
	dir       string
	key       string
	peers     string
	index     string
	cas       string
	networkID string
}

func (p nodePaths) ensureDir() error {
	if p.dir == "" {
		return errors.New("--data-dir must not be empty")
	}
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return fmt.Errorf("creating the data directory %s: %w", p.dir, err)
	}
	return nil
}

// openStore opens this node's CAS and index. The CAS is opened first because
// internal/store attaches it to the index, and an index without it cannot hold
// artifact bytes at all.
func (p nodePaths) openStore(ctx context.Context) (*store.CAS, *store.Index, error) {
	cas, err := store.NewCAS(filepath.Join(p.dir, casName))
	if err != nil {
		return nil, nil, err
	}
	index, err := store.OpenIndex(ctx, filepath.Join(p.dir, indexName), cas)
	if err != nil {
		return nil, nil, err
	}
	return cas, index, nil
}

func cmdInit(ctx context.Context, out, errOut io.Writer, args []string) int {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	dir := fs.String("data-dir", defaultDataDir(), "directory holding this node's key, index and peer list")
	network := fs.String("network", protocol.DefaultNetworkID, "network id this node gossips and ingests")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p := nodePaths{
		dir:       *dir,
		key:       filepath.Join(*dir, keyFileName),
		peers:     filepath.Join(*dir, peerFileName),
		index:     filepath.Join(*dir, indexName),
		cas:       filepath.Join(*dir, casName),
		networkID: *network,
	}
	if err := p.ensureDir(); err != nil {
		return fail(errOut, err)
	}

	// init is idempotent: an existing key is loaded, not replaced. Replacing it
	// would silently change the peer id a network already knows this node by, and
	// internal/p2p refuses a key file that disagrees with an identity anyway.
	existed := true
	if _, err := os.Stat(p.key); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fail(errOut, err)
		}
		existed = false
	}
	identity, err := p2p.LoadOrCreateIdentity(p.key)
	if err != nil {
		return fail(errOut, err)
	}
	_, index, err := p.openStore(ctx)
	if err != nil {
		return fail(errOut, err)
	}
	// init only creates the schema, so it closes what it opened: an index left
	// open here would sit on the file the next command is about to open.
	defer func() { _ = index.Close() }()
	book, err := p2p.OpenPeerBook(p.peers)
	if err != nil {
		return fail(errOut, err)
	}
	// init writes the peer list even when it is empty, so the file a node will
	// later read exists from the first run and `status` never reports a node whose
	// peer list was lost.
	if err := book.Save(); err != nil {
		return fail(errOut, err)
	}

	state := "created"
	if existed {
		state = "already existed"
	}
	fmt.Fprintf(out, "abundance node at %s\n", p.dir)
	fmt.Fprintf(out, "  key     %s (%s, mode %04o)\n", p.key, state, keyFileMode(p.key))
	fmt.Fprintf(out, "  peer id %s\n", identity.ID)
	fmt.Fprintf(out, "  author  %s\n", identity.AuthorKey)
	fmt.Fprintf(out, "  network %s\n", p.networkID)
	fmt.Fprintf(out, "  index   %s\n", p.index)
	fmt.Fprintf(out, "  cas     %s\n", p.cas)
	fmt.Fprintf(out, "  peers   %s\n", p.peers)
	if w := identity.Warning(); w != "" {
		fmt.Fprintf(out, "  warning %s\n", w)
	}
	fmt.Fprint(out, "\nstart it with:\n  abundance start --data-dir "+p.dir+"\n")
	return 0
}

func cmdStart(ctx context.Context, out, errOut io.Writer, args []string) int {
	fs := flag.NewFlagSet("start", flag.ExitOnError)
	dir := fs.String("data-dir", defaultDataDir(), "directory holding this node's key, index and peer list")
	network := fs.String("network", protocol.DefaultNetworkID, "network id this node gossips and ingests")
	var listen, peers, bootstrap, relays addrList
	fs.Var(&listen, "listen", "multiaddr to listen on; repeat for more than one transport")
	fs.Var(&peers, "peer", "multiaddr of a peer to add; repeat for more than one peer")
	fs.Var(&bootstrap, "bootstrap", "DHT bootstrap multiaddr (with /p2p/ID); repeat, dead entries are tolerated")
	fs.Var(&relays, "relay", "relay multiaddr (with /p2p/ID) to hold a reservation on; repeat for more than one")
	quiet := fs.Bool("quiet", false, "log only to stderr at warn level and above")
	telemetryPath := fs.String("telemetry", "", "append per-stage connectivity telemetry (JSON lines) to this file")
	allowPrivateRelay := fs.Bool("allow-private-relay-addrs", false, "LAB ONLY: let this relay advertise loopback and private addresses")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *allowPrivateRelay {
		fmt.Fprintln(errOut, "warning: --allow-private-relay-addrs is lab-only; relay reservations may advertise loopback and private addresses")
	}
	p := nodePaths{
		dir:       *dir,
		key:       filepath.Join(*dir, keyFileName),
		peers:     filepath.Join(*dir, peerFileName),
		index:     filepath.Join(*dir, indexName),
		cas:       filepath.Join(*dir, casName),
		networkID: *network,
	}
	if err := p.ensureDir(); err != nil {
		return fail(errOut, err)
	}

	level := slog.LevelInfo
	if *quiet {
		level = slog.LevelWarn
	}
	log := slog.New(slog.NewTextHandler(errOut, &slog.HandlerOptions{Level: level}))

	_, index, err := p.openStore(ctx)
	if err != nil {
		return fail(errOut, err)
	}
	defer func() { _ = index.Close() }()

	identity, err := p2p.LoadOrCreateIdentity(p.key)
	if err != nil {
		return fail(errOut, err)
	}

	listenAddrs := []string(listen)
	if len(listenAddrs) == 0 {
		listenAddrs = p2p.DefaultListenAddrs
	}
	policy, err := loadSettings(filepath.Join(*dir, settingsFileName))
	if err != nil {
		return fail(errOut, err)
	}
	// Flags add to the saved settings rather than replacing them, so a bootstrap
	// list written to settings.json survives a start that passes one more address.
	bootstrapAddrs := append(append([]string(nil), policy.Bootstrap...), bootstrap...)
	relayPolicy := policy.relayPolicy()
	relayPolicy.StaticRelays = append(relayPolicy.StaticRelays, relays...)
	relayPolicy.AllowPrivateAddrs = *allowPrivateRelay

	// The telemetry file is opened before the node so it is still open while the
	// node's last events are written; defers run in reverse order.
	var telemetry io.Writer
	if *telemetryPath != "" {
		f, err := os.OpenFile(*telemetryPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return fail(errOut, err)
		}
		defer func() { _ = f.Close() }()
		telemetry = f
	}

	// start owns the whole node: the key, the index, the peer file and the
	// transports all come from the same directory, so a restarted command is the
	// same peer at the same addresses rather than a new node.
	node, err := p2p.NewNode(ctx, p2p.Config{
		Identity:        identity,
		KeyFile:         p.key,
		Index:           index,
		PeerFile:        p.peers,
		NetworkID:       p.networkID,
		ListenAddrs:     listenAddrs,
		DHT:             true,
		BootstrapPeers:  bootstrapAddrs,
		Relay:           relayPolicy,
		ArchiveMaxBytes: policy.archiveBudget(),
		Log:             log,
		Telemetry:       telemetry,
	})
	if err != nil {
		return fail(errOut, err)
	}
	defer func() { _ = node.Close() }()

	fmt.Fprintf(out, "peer id %s\n", node.PeerID())
	fmt.Fprintf(out, "author  %s\n", node.AuthorKey())
	fmt.Fprintf(out, "network %s\n", node.NetworkID())
	fmt.Fprintf(out, "dht     %d bootstrap address(es) configured\n", len(bootstrapAddrs))
	if relayPolicy.Service {
		fmt.Fprintf(out, "relay   service on, %d kbps budget per relayed connection\n", relayPolicy.MaxKbps)
	}
	if n := len(relayPolicy.StaticRelays); n > 0 {
		fmt.Fprintf(out, "relay   holding reservations on %d relay(s)\n", n)
	}
	if policy.ArchiveMaxGB > 0 {
		fmt.Fprintf(out, "archive on, up to %d GB of artifacts\n", policy.ArchiveMaxGB)
	}
	for _, a := range node.Addrs() {
		// Node.Addrs already spells each address in the dialable form
		// (/.../p2p/<peer id>), which is exactly what --peer of a second node takes.
		fmt.Fprintf(out, "listen  %s\n", a)
	}

	// A peer that cannot be dialled now stays in the peer file: the reconnect
	// loop retries it with backoff, which is what makes "add a peer that was
	// offline" a normal operation instead of an error the operator has to retry.
	for _, raw := range peers {
		id, err := node.AddPeer(ctx, raw)
		if err != nil {
			fmt.Fprintf(errOut, "peer %s: %v (kept in %s, retried with backoff)\n", raw, err, p.peers)
			continue
		}
		fmt.Fprintf(out, "peer    %s -> %s\n", raw, id)
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// A peer given on the command line is also synced once here: an announcement
	// only reaches a node that has joined the campaign topic, and the first pull
	// is what closes the gap between "we are connected" and "we have the events".
	for _, id := range node.ConnectedPeers() {
		if res, err := node.SyncPeer(ctx, id); err != nil {
			fmt.Fprintf(errOut, "syncing %s: %v\n", short(id), err)
		} else if res.Ingested > 0 {
			fmt.Fprintf(out, "synced  %s: %d events\n", short(id), res.Ingested)
		}
	}

	log.Info("node running", "peer", node.PeerID().String(), "events", countEvents(ctx, index))
	<-ctx.Done()
	fmt.Fprintln(errOut, "shutting down")
	return 0
}

func cmdStatus(ctx context.Context, out, errOut io.Writer, args []string) int {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	dir := fs.String("data-dir", defaultDataDir(), "directory holding this node's key, index and peer list")
	noProbe := fs.Bool("no-probe", false, "do not dial saved peers to measure artifact replicas")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p := nodePaths{
		dir:   *dir,
		key:   filepath.Join(*dir, keyFileName),
		peers: filepath.Join(*dir, peerFileName),
		index: filepath.Join(*dir, indexName),
		cas:   filepath.Join(*dir, casName),
	}

	// status reports what is on disk. Unless --no-probe is given it also dials the
	// saved peers, through an ephemeral node with its own key, to count reachable
	// artifact replicas. It never changes what `start` serves, and it works while
	// `start` runs somewhere else.
	identity, err := p2p.LoadIdentity(p.key)
	if err != nil {
		return fail(errOut, fmt.Errorf("%s: %w (run `abundance init --data-dir %s` first)", p.key, err, p.dir))
	}
	book, err := p2p.OpenPeerBook(p.peers)
	if err != nil {
		return fail(errOut, err)
	}
	cas, err := store.NewCAS(p.cas)
	if err != nil {
		return fail(errOut, err)
	}
	index, err := store.OpenIndex(ctx, p.index, cas)
	if err != nil {
		return fail(errOut, err)
	}
	defer func() { _ = index.Close() }()
	policy, err := loadSettings(filepath.Join(p.dir, settingsFileName))
	if err != nil {
		return fail(errOut, err)
	}

	events, err := index.Count(ctx)
	if err != nil {
		return fail(errOut, err)
	}
	artifacts, err := index.HaveArtifacts(ctx)
	if err != nil {
		return fail(errOut, err)
	}

	fmt.Fprintf(out, "data dir  %s\n", p.dir)
	fmt.Fprintf(out, "key       %s (mode %04o)\n", p.key, keyFileMode(p.key))
	fmt.Fprintf(out, "peer id   %s\n", identity.ID)
	fmt.Fprintf(out, "author    %s\n", identity.AuthorKey)
	fmt.Fprintf(out, "index     %s (%d events)\n", p.index, events)
	fmt.Fprintf(out, "cas       %s\n", p.cas)
	fmt.Fprintf(out, "artifacts %d addresses registered\n", len(artifacts))
	fmt.Fprintf(out, "peers     %d saved in %s\n", book.Len(), p.peers)
	for _, info := range book.All() {
		fmt.Fprintf(out, "  %s\n", info.ID)
		for _, a := range info.Addrs {
			// The peer file holds the transport address; the peer id is what makes
			// it dialable, so status prints the spelling --peer accepts.
			fmt.Fprintf(out, "    %s/p2p/%s\n", a.String(), info.ID)
		}
	}
	printPolicy(out, policy)
	if err := reportReplicas(ctx, out, index, book, !*noProbe); err != nil {
		return fail(errOut, err)
	}
	if w := identity.Warning(); w != "" {
		fmt.Fprintf(out, "warning   %s\n", w)
	}
	return 0
}

func keyFileMode(path string) os.FileMode {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Mode().Perm()
}

func countEvents(ctx context.Context, index *store.Index) int {
	n, err := index.Count(ctx)
	if err != nil {
		return -1
	}
	return n
}

func fail(w io.Writer, err error) int {
	fmt.Fprintf(w, "abundance: %v\n", err)
	return 1
}

func short(id peer.ID) string {
	s := id.String()
	if len(s) <= 16 {
		return s
	}
	return s[:12] + "..."
}
