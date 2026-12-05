// SPDX-License-Identifier: Apache-2.0

// Package protocol implements the Project Abundance signed-event protocol:
// RFC 8785 (JSON Canonicalization Scheme) canonical JSON, event identity, and
// Ed25519 signatures.
//
// # Documented limitation: numbers
//
// RFC 8785 serializes IEEE-754 double precision numbers. This implementation
// only supports integers exactly, because event identity must survive every
// JSON implementation that a verifier might use:
//
//   - Go integer types (int, int8..int64, uint..uint64) are serialized in plain
//     decimal form.
//   - json.Number literals are accepted only when they are already in canonical
//     integer form (optional '-', digits, no leading zeros, no fraction, no
//     exponent). Arbitrary-precision integer literals are passed through
//     unchanged.
//   - float32/float64 values are accepted only when they are integral and inside
//     the int64 range; they are then serialized as integers.
//   - Non-integral floats (for example 0.5 or 1.5e3), NaN, Inf, floats outside the
//     int64 range, non-canonical numeric literals ("1.0", "1e3", "01", "+1") and
//     -0 (which canonicalizes to 0) are rejected with an error.
//
// Any JSON value shape is accepted as a Go value: nil, bool, string, all Go
// integer types, float32/float64 under the rules above, json.Number, map[string]
// any, []any, and []string (a convenience for hand-built fields such as parents).
// Any other Go type is rejected with ErrUnsupportedValue rather than being
// guessed at, so two nodes can never disagree about what a value means.
//
// Callers that must transport fractional measurements encode them as strings or
// as scaled integers (for example microseconds, basis points) inside the payload.
package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Errors returned by the canonicalizer.
var (
	// ErrNonIntegerNumber is returned for non-integral floats, NaN, Inf and
	// non-canonical numeric literals. See the package documentation.
	ErrNonIntegerNumber = errors.New("protocol: non-integer number is not supported")
	// ErrNumberOutOfRange is returned for integer values outside the int64 range
	// that arrive through a Go float or uint64 value.
	ErrNumberOutOfRange = errors.New("protocol: number out of supported range")
	// ErrUnsupportedValue is returned for Go types that cannot appear in a JSON value.
	ErrUnsupportedValue = errors.New("protocol: unsupported Go value type")
	// ErrInvalidString is returned for a Go string that is not valid UTF-8. Lone
	// surrogates encoded as WTF-8 are accepted and escaped as \udxxx.
	ErrInvalidString = errors.New("protocol: string is not valid UTF-8")
	// ErrMaxDepth is returned when a value is nested deeper than MaxDepth.
	ErrMaxDepth = errors.New("protocol: value nested deeper than the maximum depth")
)

// MaxDepth limits recursion through objects and arrays so that hostile payloads
// cannot exhaust the stack during canonicalization.
const MaxDepth = 64

// HashHexLen is the length of a lowercase hex SHA-256 digest: every content
// address and every Ed25519 public key has exactly this many hex characters.
const HashHexLen = sha256.Size * 2

// HashHex returns the lowercase hex SHA-256 of b. Callers that need the §5.2
// identifier form wrap the result with Ref.
func HashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Canonical returns the RFC 8785 canonical JSON text of v: object keys sorted in
// UTF-16 code unit order, no insignificant whitespace, and the minimal RFC 8785
// string escaping.
func Canonical(v any) (string, error) {
	var sb strings.Builder
	if err := writeValue(&sb, v, 0); err != nil {
		return "", err
	}
	return sb.String(), nil
}

// CanonicalBytes returns the canonical JSON text encoded as UTF-8 bytes.
func CanonicalBytes(v any) ([]byte, error) {
	s, err := Canonical(v)
	if err != nil {
		return nil, err
	}
	return []byte(s), nil
}

// SHA256Hex returns the lowercase hex SHA-256 of the canonical JSON of v.
func SHA256Hex(v any) (string, error) {
	b, err := CanonicalBytes(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func writeValue(sb *strings.Builder, v any, depth int) error {
	if depth > MaxDepth {
		return fmt.Errorf("%w: depth %d", ErrMaxDepth, depth)
	}
	switch t := v.(type) {
	case nil:
		sb.WriteString("null")
		return nil
	case bool:
		if t {
			sb.WriteString("true")
		} else {
			sb.WriteString("false")
		}
		return nil
	case string:
		return writeString(sb, t)
	case json.Number:
		s, err := canonicalNumberLiteral(string(t))
		if err != nil {
			return err
		}
		sb.WriteString(s)
		return nil
	case int:
		sb.WriteString(strconv.FormatInt(int64(t), 10))
		return nil
	case int8:
		sb.WriteString(strconv.FormatInt(int64(t), 10))
		return nil
	case int16:
		sb.WriteString(strconv.FormatInt(int64(t), 10))
		return nil
	case int32:
		sb.WriteString(strconv.FormatInt(int64(t), 10))
		return nil
	case int64:
		sb.WriteString(strconv.FormatInt(t, 10))
		return nil
	case uint:
		return writeUint(sb, uint64(t))
	case uint8:
		return writeUint(sb, uint64(t))
	case uint16:
		return writeUint(sb, uint64(t))
	case uint32:
		return writeUint(sb, uint64(t))
	case uint64:
		return writeUint(sb, t)
	case float32:
		return writeFloat(sb, float64(t))
	case float64:
		return writeFloat(sb, t)
	case map[string]any:
		return writeObject(sb, t, depth)
	case []any:
		return writeArray(sb, t, depth)
	case []string:
		// Convenience for hand-built event fields such as parents: written as a JSON
		// array of strings, element by element.
		return writeStringArray(sb, t, depth)
	default:
		return fmt.Errorf("%w: %T", ErrUnsupportedValue, v)
	}
}

func writeStringArray(sb *strings.Builder, arr []string, depth int) error {
	sb.WriteByte('[')
	for i, item := range arr {
		if i > 0 {
			sb.WriteByte(',')
		}
		if err := writeString(sb, item); err != nil {
			return fmt.Errorf("index %d: %w", i, err)
		}
	}
	sb.WriteByte(']')
	return nil
}

func writeUint(sb *strings.Builder, u uint64) error {
	if u > math.MaxInt64 {
		return fmt.Errorf("%w: uint64 %d", ErrNumberOutOfRange, u)
	}
	sb.WriteString(strconv.FormatUint(u, 10))
	return nil
}

func writeFloat(sb *strings.Builder, f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("%w: %v", ErrNonIntegerNumber, f)
	}
	if f != math.Trunc(f) {
		return fmt.Errorf("%w: %v", ErrNonIntegerNumber, f)
	}
	if f < -9.2233720368547758e18 || f > 9.223372036854775e18 {
		return fmt.Errorf("%w: float %v", ErrNumberOutOfRange, f)
	}
	sb.WriteString(strconv.FormatInt(int64(f), 10))
	return nil
}

// canonicalNumberLiteral validates a json.Number literal and returns it in
// canonical integer form. Only arbitrary-precision integers are accepted.
func canonicalNumberLiteral(s string) (string, error) {
	if s == "" {
		return "", fmt.Errorf("%w: empty number", ErrNonIntegerNumber)
	}
	digits := s
	if digits[0] == '-' {
		digits = digits[1:]
	}
	if digits == "" {
		return "", fmt.Errorf("%w: %q", ErrNonIntegerNumber, s)
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return "", fmt.Errorf("%w: %q is not a canonical integer literal", ErrNonIntegerNumber, s)
		}
	}
	if len(digits) > 1 && digits[0] == '0' {
		return "", fmt.Errorf("%w: %q has a leading zero", ErrNonIntegerNumber, s)
	}
	if s == "-0" {
		return "0", nil
	}
	return s, nil
}

func writeObject(sb *strings.Builder, obj map[string]any, depth int) error {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return lessUTF16(keys[i], keys[j]) })

	sb.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte(',')
		}
		if err := writeString(sb, k); err != nil {
			return err
		}
		sb.WriteByte(':')
		if err := writeValue(sb, obj[k], depth+1); err != nil {
			return fmt.Errorf("key %q: %w", k, err)
		}
	}
	sb.WriteByte('}')
	return nil
}

func writeArray(sb *strings.Builder, arr []any, depth int) error {
	sb.WriteByte('[')
	for i, item := range arr {
		if i > 0 {
			sb.WriteByte(',')
		}
		if err := writeValue(sb, item, depth+1); err != nil {
			return fmt.Errorf("index %d: %w", i, err)
		}
	}
	sb.WriteByte(']')
	return nil
}

// writeString emits an RFC 8785 JSON string: quote and reverse solidus escaped,
// \b \f \n \r \t shortcuts, every other C0 control character as \u00xx, lone
// surrogates as \udxxx (all escape digits lowercase), and every other code point
// written as literal UTF-8 (including U+2028 and U+2029).
func writeString(sb *strings.Builder, s string) error {
	sb.WriteByte('"')
	for i := 0; i < len(s); {
		b := s[i]
		if b < 0x80 {
			switch b {
			case '"':
				sb.WriteString(`\"`)
			case '\\':
				sb.WriteString(`\\`)
			case '\b':
				sb.WriteString(`\b`)
			case '\f':
				sb.WriteString(`\f`)
			case '\n':
				sb.WriteString(`\n`)
			case '\r':
				sb.WriteString(`\r`)
			case '\t':
				sb.WriteString(`\t`)
			default:
				if b < 0x20 {
					fmt.Fprintf(sb, `\u%04x`, b)
				} else {
					sb.WriteByte(b)
				}
			}
			i++
			continue
		}
		r, size := decodeRune(s[i:])
		if r == runeRuneError && size == 1 {
			return fmt.Errorf("%w: byte offset %d", ErrInvalidString, i)
		}
		if r >= 0xD800 && r <= 0xDFFF {
			// Lone surrogate stored as WTF-8: escape it so the output is valid JSON.
			fmt.Fprintf(sb, `\u%04x`, r)
			i += size
			continue
		}
		sb.WriteRune(r)
		i += size
	}
	sb.WriteByte('"')
	return nil
}

const runeRuneError = 0xFFFD

// decodeRune decodes one UTF-8 rune. A 3-byte WTF-8 lone surrogate (U+D800..U+DFFF)
// is decoded instead of being reported as invalid, so callers may carry lone
// surrogates and still get valid canonical JSON. Invalid bytes decode to
// (0xFFFD, 1).
func decodeRune(s string) (r rune, size int) {
	if len(s) >= 3 && s[0] == 0xED && s[1] >= 0xA0 && s[1] <= 0xBF && s[2] >= 0x80 && s[2] <= 0xBF {
		r = rune((rune(s[0]&0x0F) << 12) | (rune(s[1]&0x3F) << 6) | rune(s[2]&0x3F))
		return r, 3
	}
	return utf8.DecodeRuneInString(s)
}

// ValidUTF8 reports whether s is valid UTF-8, allowing lone surrogates encoded as
// WTF-8. It is used by callers that validate externally supplied strings.
func ValidUTF8(s string) bool {
	for i := 0; i < len(s); {
		r, size := decodeRune(s[i:])
		if r == runeRuneError && size == 1 {
			return false
		}
		i += size
	}
	return true
}

// lessUTF16 orders strings by UTF-16 code unit, as required by RFC 8785. This
// differs from Go's byte-wise (code point) string ordering for non-BMP characters,
// which sort by their leading surrogate U+D800..U+DFFF.
func lessUTF16(a, b string) bool {
	au := utf16Units(a)
	bu := utf16Units(b)
	n := len(au)
	if len(bu) < n {
		n = len(bu)
	}
	for i := 0; i < n; i++ {
		if au[i] != bu[i] {
			return au[i] < bu[i]
		}
	}
	return len(au) < len(bu)
}

// utf16Units returns the UTF-16 code units of s. Lone surrogates decoded by
// decodeRune stay single code units; astral code points become surrogate pairs;
// invalid bytes become U+FFFD.
func utf16Units(s string) []uint16 {
	units := make([]uint16, 0, len(s))
	for i := 0; i < len(s); {
		r, size := decodeRune(s[i:])
		i += size
		switch {
		case r >= 0xD800 && r <= 0xDFFF:
			units = append(units, uint16(r))
		case r < 0x10000:
			units = append(units, uint16(r))
		default:
			r -= 0x10000
			units = append(units, uint16(0xD800+(r>>10)), uint16(0xDC00+(r&0x3FF)))
		}
	}
	return units
}
