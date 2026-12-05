// SPDX-License-Identifier: Apache-2.0

package protocol_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/project-abundance/abundance/internal/testkeys"
	"github.com/project-abundance/abundance/protocol"
)

// jcsDir holds the upstream cyberphone/json-canonicalization testdata (input/ and
// output/), vendored unmodified. See testvectors/jcs/LICENSE (Apache-2.0),
// testvectors/jcs/UPSTREAM_COMMIT.txt and the NOTICE file at the repository root.
const jcsDir = "testvectors/jcs"

// jcsNonMatching is the explicit list of upstream vectors that this integer-only
// profile does not reproduce byte-for-byte. Each one must be rejected with the
// named sentinel error. A vector that changes outcome in either direction fails
// TestJCSUpstreamVectors, so nothing is skipped silently.
var jcsNonMatching = map[string]struct {
	wantErr error
	reason  string
}{
	"structures.json": {
		wantErr: protocol.ErrNonIntegerNumber,
		reason:  `contains 56.0. RFC 8785 serializes it as 56; this profile rejects non-canonical integer literals ("56.0") rather than guessing their meaning.`,
	},
	"values.json": {
		wantErr: protocol.ErrNonIntegerNumber,
		reason:  "contains fractional and exponent numbers (333333333.33333329, 1E30, 4.50, 2e-3, 1e-27). Non-integer numbers are outside the integer-only profile (see the protocol package documentation).",
	},
}

// jcsStrictDecode parses a JSON document for the JCS tests. Unlike encoding/json
// into a map, it rejects what the canonicalizer must never see: invalid UTF-8,
// duplicate object names (which encoding/json silently keeps the last of), and
// trailing data after the top-level value. Numbers stay as json.Number so the
// literal text is preserved exactly.
func jcsStrictDecode(raw []byte) (any, error) {
	if !utf8.Valid(raw) {
		return nil, errors.New("input is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := jcsDecodeValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after the top-level JSON value")
	}
	return v, nil
}

func jcsDecodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return tok, nil
	}
	switch delim {
	case '{':
		obj := map[string]any{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, fmt.Errorf("object name is %T, not a string", keyTok)
			}
			if _, dup := obj[key]; dup {
				return nil, fmt.Errorf("duplicate object name %q", key)
			}
			val, err := jcsDecodeValue(dec)
			if err != nil {
				return nil, err
			}
			obj[key] = val
		}
		if _, err := dec.Token(); err != nil { // closing '}'
			return nil, err
		}
		return obj, nil
	case '[':
		arr := []any{}
		for dec.More() {
			val, err := jcsDecodeValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		if _, err := dec.Token(); err != nil { // closing ']'
			return nil, err
		}
		return arr, nil
	default:
		return nil, fmt.Errorf("unexpected delimiter %v", delim)
	}
}

func jcsInputNames(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(jcsDir, "input"))
	if err != nil {
		t.Fatalf("read upstream input vectors: %v", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatal("no upstream JCS input vectors found")
	}
	return names
}

// TestJCSUpstreamVectors runs every upstream input vector. Vectors inside the
// integer-only profile must match the upstream output byte-for-byte; every other
// vector must be rejected, and must be listed in jcsNonMatching with a reason.
func TestJCSUpstreamVectors(t *testing.T) {
	names := jcsInputNames(t)
	matched := 0
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(jcsDir, "input", name))
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join(jcsDir, "output", name))
			if err != nil {
				t.Fatalf("upstream output missing for %s: %v", name, err)
			}
			v, err := jcsStrictDecode(raw)
			if err != nil {
				t.Fatalf("strict decode of upstream input: %v", err)
			}

			expect, nonMatching := jcsNonMatching[name]
			got, err := protocol.Canonical(v)
			if nonMatching {
				if err == nil {
					t.Fatalf("listed as non-matching (%s) but was accepted with output %q", expect.reason, got)
				}
				if !errors.Is(err, expect.wantErr) {
					t.Fatalf("rejected with %v, want %v", err, expect.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("in-profile vector rejected: %v", err)
			}
			if got != string(want) {
				t.Fatalf("canonical output mismatch\n got: %s\nwant: %s", got, want)
			}
			matched++
		})
	}
	for name := range jcsNonMatching {
		if _, err := os.Stat(filepath.Join(jcsDir, "input", name)); err != nil {
			t.Errorf("jcsNonMatching lists %s, which is not in the vendored input set", name)
		}
	}
	if matched != len(names)-len(jcsNonMatching) {
		t.Errorf("matched %d vectors, want %d", matched, len(names)-len(jcsNonMatching))
	}
}

func TestJCSStrictDecodeRejectsDuplicateNames(t *testing.T) {
	cases := map[string]string{
		"top level":        `{"a":1,"a":2}`,
		"nested":           `{"x":{"b":true,"b":false}}`,
		"in array object":  `[{"k":"v","k":"w"}]`,
		"escaped spelling": `{"a":1,"a":2}`,
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := jcsStrictDecode([]byte(in)); err == nil || !strings.Contains(err.Error(), "duplicate") {
				t.Fatalf("got %v, want duplicate-name rejection", err)
			}
		})
	}
	if _, err := jcsStrictDecode([]byte(`{"a":1,"b":{"a":2}}`)); err != nil {
		t.Fatalf("same name at different levels must be accepted: %v", err)
	}
}

func TestJCSStrictDecodeRejectsInvalidUTF8AndTrailingData(t *testing.T) {
	if _, err := jcsStrictDecode([]byte("{\"a\":\"\xff\"}")); err == nil {
		t.Fatal("invalid UTF-8 byte in input was accepted")
	}
	if _, err := jcsStrictDecode([]byte("{\"a\":\"\xed\xa0\x80\"}")); err == nil {
		t.Fatal("WTF-8 surrogate in raw input was accepted; the parser must refuse it, not escape it")
	}
	if _, err := jcsStrictDecode([]byte(`{"a":1} {"b":2}`)); err == nil {
		t.Fatal("trailing JSON value was accepted")
	}
}

func TestJCSInvalidUTF8StringIsRejected(t *testing.T) {
	_, err := protocol.Canonical(map[string]any{"s": "bad\xffbyte"})
	if !errors.Is(err, protocol.ErrInvalidString) {
		t.Fatalf("got %v, want ErrInvalidString", err)
	}
	_, err = protocol.Canonical(map[string]any{"bad\xff": "key"})
	if !errors.Is(err, protocol.ErrInvalidString) {
		t.Fatalf("invalid UTF-8 object name: got %v, want ErrInvalidString", err)
	}
}

// TestJCSIntegerBounds pins the integer range the profile accepts today.
// int64 is exact at both ends. Float inputs must be integral and inside the int64
// range. Arbitrary-precision json.Number literals pass through unchanged.
func TestJCSIntegerBounds(t *testing.T) {
	exact := []struct {
		name string
		in   any
		want string
	}{
		{"int64 max", int64(math.MaxInt64), "9223372036854775807"},
		{"int64 min", int64(math.MinInt64), "-9223372036854775808"},
		{"2^53", float64(1 << 53), "9007199254740992"},
		{"2^53+1 as literal", json.Number("9007199254740993"), "9007199254740993"},
		{"uint64 max int64", uint64(math.MaxInt64), "9223372036854775807"},
		{"-0 literal", json.Number("-0"), "0"},
		{"-0.0 float", math.Copysign(0, -1), "0"},
	}
	for _, c := range exact {
		t.Run(c.name, func(t *testing.T) {
			got, err := protocol.Canonical(c.in)
			if err != nil || got != c.want {
				t.Fatalf("got (%q, %v), want %q", got, err, c.want)
			}
		})
	}

	rejected := []struct {
		name    string
		in      any
		wantErr error
	}{
		{"uint64 int64 max +1", uint64(math.MaxInt64) + 1, protocol.ErrNumberOutOfRange},
		{"uint64 max", uint64(math.MaxUint64), protocol.ErrNumberOutOfRange},
		{"float 2^63", float64(1 << 63), protocol.ErrNumberOutOfRange},
		{"float 1e300", 1e300, protocol.ErrNumberOutOfRange},
		{"fraction 0.5", 0.5, protocol.ErrNonIntegerNumber},
		{"NaN", math.NaN(), protocol.ErrNonIntegerNumber},
		{"+Inf", math.Inf(1), protocol.ErrNonIntegerNumber},
		{"literal 1.0", json.Number("1.0"), protocol.ErrNonIntegerNumber},
		{"literal 01", json.Number("01"), protocol.ErrNonIntegerNumber},
		{"literal +1", json.Number("+1"), protocol.ErrNonIntegerNumber},
	}
	for _, c := range rejected {
		t.Run(c.name, func(t *testing.T) {
			if _, err := protocol.Canonical(c.in); !errors.Is(err, c.wantErr) {
				t.Fatalf("got %v, want %v", err, c.wantErr)
			}
		})
	}
}

// TestJCSNestingDepthBoundary checks MaxDepth at the exact boundary. A leaf
// wrapped in n containers sits at depth n, so n == MaxDepth is accepted and
// n == MaxDepth+1 is rejected, for both arrays and objects.
func TestJCSNestingDepthBoundary(t *testing.T) {
	wrapArray := func(n int) any {
		var v any = "leaf"
		for i := 0; i < n; i++ {
			v = []any{v}
		}
		return v
	}
	wrapObject := func(n int) any {
		var v any = "leaf"
		for i := 0; i < n; i++ {
			v = map[string]any{"k": v}
		}
		return v
	}
	for _, wrap := range []struct {
		name string
		fn   func(int) any
	}{{"arrays", wrapArray}, {"objects", wrapObject}} {
		t.Run(wrap.name, func(t *testing.T) {
			if _, err := protocol.Canonical(wrap.fn(protocol.MaxDepth)); err != nil {
				t.Fatalf("depth %d: %v", protocol.MaxDepth, err)
			}
			if _, err := protocol.Canonical(wrap.fn(protocol.MaxDepth + 1)); !errors.Is(err, protocol.ErrMaxDepth) {
				t.Fatalf("depth %d: got %v, want ErrMaxDepth", protocol.MaxDepth+1, err)
			}
		})
	}
}

// TestJCSPayloadSizeBoundary checks the canonical payload cap through
// protocol.Validate: exactly MaxPayloadCanonicalBytes is accepted, one more byte
// is rejected. The payload size is measured with protocol.Canonical itself.
func TestJCSPayloadSizeBoundary(t *testing.T) {
	const key = "blob"
	overhead := func(s string) int {
		c, err := protocol.Canonical(map[string]any{key: s})
		if err != nil {
			t.Fatal(err)
		}
		return len(c) - len(s)
	}
	fill := protocol.MaxPayloadCanonicalBytes - overhead("")

	pub, _, _ := testkeys.KeyPair()
	withAuthor := func(e *protocol.Event) *protocol.Event {
		e.AuthorKey = hex.EncodeToString(pub)
		return e
	}

	atLimit := withAuthor(baseEvent())
	atLimit.Payload = map[string]any{key: strings.Repeat("a", fill)}
	if err := protocol.Validate(atLimit); err != nil {
		t.Fatalf("payload at exactly %d canonical bytes: %v", protocol.MaxPayloadCanonicalBytes, err)
	}

	over := withAuthor(baseEvent())
	over.Payload = map[string]any{key: strings.Repeat("a", fill+1)}
	if err := protocol.Validate(over); !errors.Is(err, protocol.ErrPayloadTooLarge) {
		t.Fatalf("payload one byte over the limit: got %v, want ErrPayloadTooLarge", err)
	}
}
