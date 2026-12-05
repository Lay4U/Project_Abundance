// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"strings"
	"testing"
)

func TestScrubTextRemovesSecretsFromErrorText(t *testing.T) {
	const literal = "my-literal-secret-0123456789"
	tests := []struct {
		name, in string
		secrets  []string
		gone     string
	}{
		{"literal value", "failed with " + literal, []string{literal}, literal},
		{"api key shape", "key sk-abcdefghijklmnopqrstuvwx1234 rejected", nil, "sk-abcdef"},
		{"bearer", "Authorization: Bearer abcdefghijklmnop1234", nil, "abcdefghijklmnop1234"},
		{"url credentials", "GET https://user:hunter2pass@example.org/x", nil, "hunter2pass"},
		{"url query key", "GET https://example.org/v1?api_key=abc123def456&page=2", nil, "abc123def456"},
		{"email", "contact jane.doe@example.org", nil, "jane.doe@"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := scrubText(tt.in, tt.secrets...)
			if strings.Contains(out, tt.gone) {
				t.Fatalf("%q still contains %q", out, tt.gone)
			}
			if !strings.Contains(out, redacted) {
				t.Fatalf("no redaction marker in %q", out)
			}
		})
	}
}

func TestHoldsSecretDetectsAKeyInAnArtifact(t *testing.T) {
	const key = "test-only-key-value-0123456789"
	if !holdsSecret([]byte(`{"x":"`+key+`"}`), key) {
		t.Fatal("secret in artifact not detected")
	}
	if holdsSecret([]byte(`{"x":"clean"}`), key) {
		t.Fatal("clean artifact flagged")
	}
}
