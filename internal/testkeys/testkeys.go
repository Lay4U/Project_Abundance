// SPDX-License-Identifier: Apache-2.0

// Package testkeys holds the fixed Ed25519 keys the test suite signs with.
//
// It exists as a separate internal package because P0-c requires that no fixed
// test key be exported from production code: protocol, internal/store,
// internal/sync and internal/export must not carry a key whose private half is
// published in a documentation or test fixture. Import this package from _test
// files only.
//
// TEST ONLY: Seed is 32 bytes of 0x01 and is published in
// protocol/testvectors/signed_event.json. Never use it to sign a real event.
package testkeys

import (
	"crypto/ed25519"
	"encoding/hex"
)

// Seed is the fixed 32-byte Ed25519 seed of the reference test key.
// TEST ONLY.
var Seed = func() []byte {
	s := make([]byte, ed25519.SeedSize)
	for i := range s {
		s[i] = 0x01
	}
	return s
}()

// KeyPair returns the fixed reference test key: public key, private key, and
// the hex-encoded public key used as an event author_key. TEST ONLY.
func KeyPair() (ed25519.PublicKey, ed25519.PrivateKey, string) {
	return fromSeed(Seed)
}

// Deterministic returns a key pair derived from a single repeated byte, so a
// test can use several distinct authors without randomness. Two different
// seeds always produce two different authors. TEST ONLY.
func Deterministic(seed byte) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	raw := make([]byte, ed25519.SeedSize)
	for i := range raw {
		raw[i] = seed
	}
	return fromSeed(raw)
}

func fromSeed(seed []byte) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return pub, priv, hex.EncodeToString(pub)
}
