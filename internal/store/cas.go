// SPDX-License-Identifier: Apache-2.0

// cas.go implements the content-addressed artifact store of the node: an
// address is the SHA-256 of the exact bytes, so every read re-verifies it.
package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Errors returned by the CAS.
var (
	// ErrTampered means the bytes stored under a hash do not hash to that hash.
	ErrTampered = errors.New("store: content does not match its address (tampered)")
	// ErrNotFound means no artifact is stored under the hash.
	ErrNotFound = errors.New("store: artifact not found")
	// ErrInvalidHash means the address is not 64 lowercase hex characters.
	ErrInvalidHash = errors.New("store: hash is not 64 lowercase hex characters")
)

// CAS is a content-addressed store on disk. Artifacts live at
// <root>/sha256/<first two hex characters>/<64 hex hash>. Addresses are SHA-256
// digests of the exact bytes, so an address can never be reused for different
// content and Get always re-verifies the digest before returning bytes.
type CAS struct {
	root string
}

// NewCAS returns a CAS rooted at root, creating <root>/sha256 if needed.
func NewCAS(root string) (*CAS, error) {
	if root == "" {
		return nil, errors.New("store: CAS root must not be empty")
	}
	if err := os.MkdirAll(filepath.Join(root, "sha256"), 0o755); err != nil {
		return nil, err
	}
	return &CAS{root: root}, nil
}

// Root returns the store root directory.
func (c *CAS) Root() string { return c.root }

// Hash returns the SHA-256 hex address of data without storing it.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Path returns the on-disk path of an address. It validates the address so a
// hostile hash can never escape the store directory.
func (c *CAS) Path(hash string) (string, error) {
	if !validHash(hash) {
		return "", fmt.Errorf("%w: %q", ErrInvalidHash, hash)
	}
	return filepath.Join(c.root, "sha256", hash[:2], hash), nil
}

// Put stores data and returns its address. It is idempotent: storing identical
// bytes twice returns the same address and does not rewrite the file. If a file
// already exists at that address but no longer hashes to it, Put reports
// ErrTampered instead of silently overwriting.
func (c *CAS) Put(data []byte) (string, error) {
	hash := Hash(data)
	path, err := c.Path(hash)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}

	if existing, err := os.Stat(path); err == nil {
		if existing.IsDir() {
			return "", fmt.Errorf("store: %s is a directory", path)
		}
		stored, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		if Hash(stored) != hash {
			return "", fmt.Errorf("%w: %s", ErrTampered, hash)
		}
		return hash, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	// Write to a temporary file in the same directory, then rename so a reader
	// never observes a partially written artifact.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", err
	}
	cleanup = false

	stored, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if Hash(stored) != hash {
		return "", fmt.Errorf("%w: %s", ErrTampered, hash)
	}
	return hash, nil
}

// Get reads an artifact and re-verifies its SHA-256 digest. It returns ErrNotFound
// when the artifact is absent and ErrTampered when the stored bytes were modified.
func (c *CAS) Get(hash string) ([]byte, error) {
	path, err := c.Path(hash)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, hash)
		}
		return nil, err
	}
	if Hash(data) != hash {
		return nil, fmt.Errorf("%w: %s", ErrTampered, hash)
	}
	return data, nil
}

// Has reports whether an artifact is present. It does not verify the digest; use
// Get or Verify for that.
func (c *CAS) Has(hash string) bool {
	path, err := c.Path(hash)
	if err != nil {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// Verify re-reads an artifact and reports whether its bytes still hash to the
// address, without returning the bytes.
func (c *CAS) Verify(hash string) error {
	_, err := c.Get(hash)
	return err
}

// Size returns the stored size in bytes of an artifact.
func (c *CAS) Size(hash string) (int64, error) {
	path, err := c.Path(hash)
	if err != nil {
		return 0, err
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, fmt.Errorf("%w: %s", ErrNotFound, hash)
		}
		return 0, err
	}
	return info.Size(), nil
}

func validHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	if strings.ToLower(hash) != hash {
		return false
	}
	for i := 0; i < len(hash); i++ {
		h := hash[i]
		if (h >= '0' && h <= '9') || (h >= 'a' && h <= 'f') {
			continue
		}
		return false
	}
	return true
}
