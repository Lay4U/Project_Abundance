// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"bytes"
	"regexp"
	"strings"
)

// redacted replaces every secret-shaped value. The worker has its own outbound
// check on results; this one covers what the Go side prints or stores: stderr,
// error messages and any artifact bytes before they are kept.
const redacted = "[REDACTED]"

var scrubRules = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`sk-(?:ant-|proj-)?[A-Za-z0-9_\-]{16,}`), redacted},
	{regexp.MustCompile(`AKIA[0-9A-Z]{16}`), redacted},
	{regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/\-]{16,}`), "Bearer " + redacted},
	{regexp.MustCompile(`(://[^/\s:@]+:)[^@\s/]+@`), "${1}" + redacted + "@"},
	{regexp.MustCompile(`(?i)([?&](?:api[_-]?key|key|token|access_token|secret)=)[^&\s"']+`), "${1}" + redacted},
	{regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`), redacted},
}

// scrubText returns s with every secret literal and every secret-shaped value replaced.
func scrubText(s string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, redacted)
		}
	}
	for _, rule := range scrubRules {
		s = rule.re.ReplaceAllString(s, rule.repl)
	}
	return s
}

// holdsSecret reports whether raw contains a secret literal, which must never be stored.
func holdsSecret(raw []byte, secrets ...string) bool {
	for _, secret := range secrets {
		if secret != "" && bytes.Contains(raw, []byte(secret)) {
			return true
		}
	}
	return false
}

// HasSecretShape reports whether s contains a value the scrubber would redact.
// It exists so other packages can refuse text (for example a manual result
// bundle) with the same rules, rather than keeping a second copy of them.
func HasSecretShape(s string) bool {
	return scrubText(s) != s
}
