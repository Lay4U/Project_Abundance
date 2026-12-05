// SPDX-License-Identifier: Apache-2.0

package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// TokenFileName is the file in the data directory that holds the local API token.
const TokenFileName = "api-token"

// LoadOrCreateToken returns the token stored at path, creating a fresh random
// one (32 bytes, hex) with mode 0600 when the file does not exist. The token is
// never printed by this package; the CLI prints only where it lives.
// On Windows the mode bits are not enforced, so the file's ACL is the protection.
func LoadOrCreateToken(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		tok := strings.TrimSpace(string(data))
		if len(tok) < 32 {
			return "", fmt.Errorf("api: token file %s is too short; delete it to create a new one", path)
		}
		return tok, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("api: reading token file: %w", err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("api: generating token: %w", err)
	}
	tok := hex.EncodeToString(raw)
	if err := os.WriteFile(path, []byte(tok+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("api: writing token file: %w", err)
	}
	return tok, nil
}
