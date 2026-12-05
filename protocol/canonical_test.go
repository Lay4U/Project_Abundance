// SPDX-License-Identifier: Apache-2.0

package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestCanonicalKeyOrderUTF16(t *testing.T) {
	// Go's byte-wise (code point) ordering of these keys is "", B, _, a, ~,
	// \uffff, \uffffabc, U+1F600, U+1F600abc. RFC 8785 requires UTF-16 code unit
	// order, which places the astral emoji (leading surrogate D83D) before U+FFFF.
	obj := map[string]any{
		"~":             1,
		"a":             2,
		"B":             3,
		"_":             4,
		"\U0001F600":    5, // U+1F600 GRINNING FACE -> D83D DE00
		"\uffff":        6,
		"":              7,
		"\uffffabc":     8,
		"\U0001F600abc": 9,
	}

	got, err := Canonical(obj)
	if err != nil {
		t.Fatalf("Canonical: %v", err)
	}
	// RFC 8785 escapes only U+0000..U+001F, the quotation mark and the reverse
	// solidus (plus the \b \f \n \r \t shortcuts), so U+FFFF is emitted as raw
	// UTF-8 (EF BF BF), not as \uffff.
	want := `{"":7,"B":3,"_":4,"a":2,"~":1,` +
		"\"\U0001F600\":5,\"\U0001F600abc\":9,\"\uffff\":6,\"\uffffabc\":8}"
	if got != want {
		t.Fatalf("key order wrong\n got %s\nwant %s", got, want)
	}
}

func TestCanonicalStringEscaping(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{``, `""`},
		{`a"b\c`, `"a\"b\\c"`},
		{`a/b`, `"a/b"`},
		{"\t\n\r\b\f", `"\t\n\r\b\f"`},
		{"\x00\x01\x1f", `"\u0000\u0001\u001f"`},
		{"\x7f", "\"\u007f\""},
		// U+2028, U+2029 and U+00AD are not escaped by RFC 8785.
		{"\u20ac\u2028\u2029\u00ad", "\"\u20ac\u2028\u2029\u00ad\""},
		{"\u65e5\u672c\u8a9e", "\"\u65e5\u672c\u8a9e\""},
		{"\U0001F600", "\"\U0001F600\""},
		{"caf\u00e9", "\"caf\u00e9\""},
		{"<a>&b", `"<a>&b"`},
	}
	for _, c := range cases {
		got, err := Canonical(c.in)
		if err != nil {
			t.Fatalf("Canonical(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("Canonical(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestCanonicalLoneSurrogateAndInvalidUTF8(t *testing.T) {
	lone := string([]byte{0xED, 0xA0, 0x80}) // U+D800 stored as WTF-8
	got, err := Canonical(lone)
	if err != nil {
		t.Fatalf("lone surrogate: %v", err)
	}
	if got != `"\ud800"` {
		t.Fatalf("lone surrogate canonical = %s, want \"\\ud800\"", got)
	}
	// A surrogate pair written as two WTF-8 lone surrogates (CESU-8) must order and
	// escape as the two code units.
	cesu8 := string([]byte{0xED, 0xA0, 0x80, 0xED, 0xBF, 0xBF})
	got, err = Canonical(cesu8)
	if err != nil {
		t.Fatalf("cesu-8: %v", err)
	}
	if want := `"\ud800\udfff"`; got != want {
		t.Fatalf("cesu-8 canonical = %s, want %s", got, want)
	}

	if _, err := Canonical(string([]byte{0xFF})); !errors.Is(err, ErrInvalidString) {
		t.Fatalf("invalid UTF-8: got %v, want ErrInvalidString", err)
	}
	if !ValidUTF8(lone) {
		t.Error("ValidUTF8 should accept a WTF-8 lone surrogate")
	}
	if ValidUTF8(string([]byte{0xC3})) {
		t.Error("ValidUTF8 should reject a truncated sequence")
	}
}

func TestCanonicalNumbers(t *testing.T) {
	ok := []struct {
		in   any
		want string
	}{
		{int(0), "0"},
		{int(-42), "-42"},
		{int64(math.MaxInt64), "9223372036854775807"},
		{int64(math.MinInt64), "-9223372036854775808"},
		{uint64(12345), "12345"},
		{float64(3.0), "3"},
		{float64(-0.0), "0"},
		{float32(7.0), "7"},
		// 1.5e3 is integral: it is accepted and serialized as the integer 1500.
		{float64(1.5e3), "1500"},
		{json.Number("10000000000000000000000"), "10000000000000000000000"},
		{json.Number("-0"), "0"},
		{[]string{"b", "a"}, `["b","a"]`},
		{[]string{}, "[]"},
		{[]any{}, "[]"},
		{nil, "null"},
		{true, "true"},
		{false, "false"},
	}
	for _, c := range ok {
		got, err := Canonical(c.in)
		if err != nil {
			t.Fatalf("Canonical(%v): unexpected error %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("Canonical(%v) = %s, want %s", c.in, got, c.want)
		}
	}

	bad := []struct {
		in   any
		want error
	}{
		{0.5, ErrNonIntegerNumber},
		{float64(1.5), ErrNonIntegerNumber},
		{float64(1500.5), ErrNonIntegerNumber},
		{float32(0.25), ErrNonIntegerNumber},
		{math.NaN(), ErrNonIntegerNumber},
		{math.Inf(1), ErrNonIntegerNumber},
		{math.Inf(-1), ErrNonIntegerNumber},
		{float64(1e300), ErrNumberOutOfRange},
		{uint64(math.MaxInt64) + 1, ErrNumberOutOfRange},
		{json.Number("1.0"), ErrNonIntegerNumber},
		{json.Number("1e3"), ErrNonIntegerNumber},
		{json.Number("01"), ErrNonIntegerNumber},
		{json.Number("+1"), ErrNonIntegerNumber},
		{json.Number("-0.5"), ErrNonIntegerNumber},
		{json.Number(""), ErrNonIntegerNumber},
		{struct{ A int }{1}, ErrUnsupportedValue},
		{map[string]string{"a": "b"}, ErrUnsupportedValue},
		{[]int{1}, ErrUnsupportedValue},
	}
	for _, c := range bad {
		_, err := Canonical(c.in)
		if !errors.Is(err, c.want) {
			t.Errorf("Canonical(%v) error = %v, want %v", c.in, err, c.want)
		}
	}

	// A non-integer float nested inside an array inside an object is reported.
	if _, err := Canonical(map[string]any{"a": []any{1, 0.5}}); !errors.Is(err, ErrNonIntegerNumber) {
		t.Errorf("nested float: got %v, want ErrNonIntegerNumber", err)
	}
}

func TestCanonicalFloatErrorNamesTheKey(t *testing.T) {
	_, err := Canonical(map[string]any{"ratio": 0.75})
	if !errors.Is(err, ErrNonIntegerNumber) {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(err.Error(), "ratio") {
		t.Fatalf("error should name the offending key: %v", err)
	}
}

func TestCanonicalShapeAndDepth(t *testing.T) {
	got, err := Canonical(map[string]any{"a": []any{}, "b": map[string]any{}, "c": []any{nil, []any{}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"a":[],"b":{},"c":[null,[]]}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}

	var deep any = map[string]any{"x": 1}
	for i := 0; i < MaxDepth+2; i++ {
		deep = []any{deep}
	}
	if _, err := Canonical(deep); !errors.Is(err, ErrMaxDepth) {
		t.Fatalf("deep value: got %v, want ErrMaxDepth", err)
	}
}

// Canonicalization must be idempotent: canonicalizing the re-parsed canonical form
// yields the same text. This is what makes content addresses stable across nodes.
func TestCanonicalIsIdempotent(t *testing.T) {
	inputs := []string{
		`{"b":1,"a":[1,2,{"z":null,"y":"x"}]}`,
		`{"":""}`,
		`[]`,
		"{}",
		`{"k":" \u0001\u001f"}`,
		`{"k":"\u2028","k2":"\u0000"}`,
		`{"b":2,"a":1,"A":0}`,
	}
	for _, in := range inputs {
		first, err := decodeCanonical(in)
		if err != nil {
			t.Fatalf("decode %s: %v", in, err)
		}
		var again any
		d := json.NewDecoder(strings.NewReader(first))
		d.UseNumber()
		if err := d.Decode(&again); err != nil {
			t.Fatalf("re-decode %s: %v", first, err)
		}
		second, err := Canonical(again)
		if err != nil {
			t.Fatalf("canonical again %s: %v", first, err)
		}
		if first != second {
			t.Errorf("not idempotent for %s: %s vs %s", in, first, second)
		}
	}
}

func decodeCanonical(raw string) (string, error) {
	var v any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return "", err
	}
	return Canonical(v)
}

func TestCanonicalKeepsLargeIntegersExact(t *testing.T) {
	type wrapper struct {
		Amount json.Number `json:"amount"`
	}
	raw := `{"amount":12345678901234567890123}`
	var w wrapper
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&w); err != nil {
		t.Fatal(err)
	}
	got, err := Canonical(map[string]any{"amount": w.Amount})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"amount":12345678901234567890123}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestSHA256HexMatchesCanonical(t *testing.T) {
	v := map[string]any{"a": 1}
	text, err := Canonical(v)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := SHA256Hex(v)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256Hex([]byte(text))
	if sum != want {
		t.Fatalf("SHA256Hex = %s, want %s", sum, want)
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
