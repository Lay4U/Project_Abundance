// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// ErrKeyFile means an API key file is missing, empty or malformed.
var ErrKeyFile = errors.New("policy: API key file is not usable")

// ErrKeyFilePerms means an API key file can be read by someone other than the
// owner, the system or the administrators. Such a file is refused, not fixed.
var ErrKeyFilePerms = errors.New("policy: API key file is readable by other accounts")

// ReadAPIKeyFile reads an API key from a local file the operator owns. The file
// must be private to the operator: mode 0600 (or stricter) on Unix, and on
// Windows a DACL that grants access only to the current user, the file owner,
// SYSTEM and Administrators. The returned key must go only into the worker's
// environment. It must never reach an event, a log, an argument or a result.
func ReadAPIKeyFile(path string) (string, error) {
	if err := checkKeyFilePerms(path); err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrKeyFile, err)
	}
	key := strings.TrimSpace(string(data))
	if key == "" || strings.ContainsAny(key, "\r\n") {
		return "", fmt.Errorf("%w: expected one line holding the key", ErrKeyFile)
	}
	return key, nil
}
