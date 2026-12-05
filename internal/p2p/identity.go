// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"crypto/ed25519"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/project-abundance/abundance/protocol"
)

// KeyFileMode keeps the private half of a node identity readable by its owner
// only: DEVELOPMENT.md §9 makes the node key the one secret a node must not
// leak, and a world-readable key file is how that gets leaked.
const KeyFileMode = 0o600

// keyPEMType labels the on-disk key so a wrong file is noticed instead of
// silently accepted as some other PEM payload.
const keyPEMType = "ABUNDANCE ED25519 PRIVATE KEY"

// Identity is a node's long-lived Ed25519 identity. One key does two jobs: it
// is the libp2p host key that decides the peer ID, and it is the author key
// DEVELOPMENT.md §5.1 signs events with. Keeping them the same key is what
// makes "who published this event" and "which peer served it" the same answer.
type Identity struct {
	// PrivKey is the key handed to libp2p.
	PrivKey crypto.PrivKey
	// PubKey is its public half.
	PubKey crypto.PubKey
	// ID is the libp2p peer ID derived from PubKey.
	ID peer.ID
	// Ed25519 is the same key in the standard library shape, for protocol.Sign.
	Ed25519 ed25519.PrivateKey
	// AuthorKey is the hex public key written into Event.AuthorKey.
	AuthorKey string

	// fileModeWarning records a key file that other users can read. It is
	// reported by Warning, not returned as an error.
	fileModeWarning string
}

// NewIdentity generates a fresh identity. It does not touch the disk; use
// Identity.Save or LoadOrCreateIdentity to persist it.
func NewIdentity() (*Identity, error) {
	priv, pub, err := crypto.GenerateEd25519Key(crand.Reader)
	if err != nil {
		return nil, fmt.Errorf("p2p: generating node identity: %w", err)
	}
	return identityFrom(priv, pub)
}

// identityFrom builds the rest of the identity around a libp2p key pair.
func identityFrom(priv crypto.PrivKey, pub crypto.PubKey) (*Identity, error) {
	id, err := peer.IDFromPublicKey(pub)
	if err != nil {
		return nil, fmt.Errorf("p2p: deriving peer ID: %w", err)
	}
	raw, err := pub.Raw()
	if err != nil {
		return nil, fmt.Errorf("p2p: raw public key: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("p2p: node identity must be Ed25519, got %d public key bytes", len(raw))
	}
	privRaw, err := priv.Raw()
	if err != nil {
		return nil, fmt.Errorf("p2p: raw private key: %w", err)
	}
	if len(privRaw) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("p2p: node identity must be Ed25519, got %d private key bytes", len(privRaw))
	}
	return &Identity{
		PrivKey:   priv,
		PubKey:    pub,
		ID:        id,
		Ed25519:   ed25519.PrivateKey(privRaw),
		AuthorKey: hex.EncodeToString(raw),
	}, nil
}

// Save writes the identity to path, creating parent directories as needed.
func (i *Identity) Save(path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("p2p: creating key directory: %w", err)
		}
	}
	raw, err := i.PrivKey.Raw()
	if err != nil {
		return fmt.Errorf("p2p: raw private key: %w", err)
	}
	// The key is written in one step: a partially written key file is worse than
	// no key file, because it parses as a different node.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, pem.EncodeToMemory(&pem.Block{
		Type:  keyPEMType,
		Bytes: []byte(base64.StdEncoding.EncodeToString(raw)),
	}), KeyFileMode); err != nil {
		return fmt.Errorf("p2p: writing key file: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("p2p: replacing key file: %w", err)
	}
	return nil
}

// LoadIdentity reads a node identity from path.
func LoadIdentity(path string) (*Identity, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("p2p: reading key file: %w", err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("p2p: %s is not a PEM key file", path)
	}
	if block.Type != keyPEMType {
		return nil, fmt.Errorf("p2p: key file has PEM type %q, expected %q", block.Type, keyPEMType)
	}
	raw, err := base64.StdEncoding.DecodeString(string(block.Bytes))
	if err != nil {
		return nil, fmt.Errorf("p2p: key file is not base64: %w", err)
	}
	priv, err := crypto.UnmarshalEd25519PrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("p2p: key file is not an Ed25519 node key: %w", err)
	}
	pub := priv.GetPublic()
	id, err := identityFrom(priv, pub)
	if err != nil {
		return nil, err
	}
	if w := keyFileModeWarning(path); w != "" {
		// Not fatal: a key file that other users can read still works, but the
		// node says so instead of quietly accepting it.
		id.fileModeWarning = w
	}
	return id, nil
}

// LoadOrCreateIdentity loads the key at path, or generates and saves one when
// the file does not exist yet. This is `abundance init` and the first run of
// `abundance start`.
func LoadOrCreateIdentity(path string) (*Identity, error) {
	id, err := LoadIdentity(path)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	id, err = NewIdentity()
	if err != nil {
		return nil, err
	}
	if err := id.Save(path); err != nil {
		return nil, err
	}
	// The file this node just wrote is checked too: on a filesystem that cannot
	// express 0600 the key is still usable, and the node says what it is holding
	// instead of assuming the mode it asked for.
	id.fileModeWarning = keyFileModeWarning(path)
	return id, nil
}

// keyFileModeWarning describes a key file other users can read, or "" when the
// mode is private or the file cannot be stat'ed.
func keyFileModeWarning(path string) string {
	if mode := fileInfoMode(path); mode != 0 && mode&0o077 != 0 {
		return fmt.Sprintf("key file %s is readable by others (mode %04o)", path, mode)
	}
	return ""
}

// fileInfoMode returns the file's permission bits, or 0 when stat fails.
func fileInfoMode(path string) os.FileMode {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Mode().Perm()
}

// SignEvent signs an event with the node's own author key, the §5.1 rule that
// only the author key is published and only the author key signs.
func (i *Identity) SignEvent(e *protocol.Event) (*protocol.Event, error) {
	return protocol.Sign(e, i.Ed25519)
}

// Warning returns a non-nil string when the identity is usable but weaker than
// it should be, currently only a world-readable key file.
func (i *Identity) Warning() string { return i.fileModeWarning }
