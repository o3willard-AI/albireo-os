// Canonical JSON: the byte form the model-advice list is hashed in.
//
// The list's digest is taken over the *exact bytes* of advice-list.json, not
// over a re-serialisation of its values. That makes verification possible with
// tools everybody already has (`sha256sum -c`) and removes the cross-language
// float/key-order traps that a "hash the values" scheme has. It also means the
// committed file has to *be* the canonical form, which is what Canonicalize and
// CanonicalFormBytes below check and produce.
//
// Canonical form v1 (also written up in docs/installer-model-advice.md):
//
//   - UTF-8, LF line endings, exactly one trailing LF
//   - object keys sorted by UTF-8 byte order, at every level
//   - two spaces per nesting level, ": " after keys, one array element per line
//   - integers only: no floats, no exponents (prices are decimal *strings*, so
//     a price never depends on a float formatter)
//   - the minimum JSON escapes for strings; non-ASCII stays raw UTF-8
//
// Reproducible in Python as
//
//	json.dumps(obj, sort_keys=True, indent=2, ensure_ascii=False) + "\n"
//
// which is what makes the list verifiable without any Albireo tooling.
package modeladvice

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// intNumber matches the only number form canonical form v1 allows.
var intNumber = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)$`)

// DecodeValue decodes JSON into the generic shape Canonicalize works on.
// Numbers stay textual (json.Number), so nothing is lost to float rounding.
func DecodeValue(data []byte) (any, error) {
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	// Trailing content means the file is not a single JSON document.
	if err := dec.Decode(new(any)); err == nil {
		return nil, fmt.Errorf("trailing content after the JSON document")
	}
	return v, nil
}

// Canonicalize renders a decoded value in canonical form v1.
func Canonicalize(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeCanonical(&buf, v, 0); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// CanonicalFormBytes reports whether data is already in canonical form v1, and
// returns the canonical rendering for comparison when it is not.
func CanonicalFormBytes(data []byte) (canonical []byte, ok bool, err error) {
	v, err := DecodeValue(data)
	if err != nil {
		return nil, false, err
	}
	canonical, err = Canonicalize(v)
	if err != nil {
		return nil, false, err
	}
	return canonical, bytes.Equal(canonical, data), nil
}

func writeCanonical(buf *bytes.Buffer, v any, depth int) error {
	switch t := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if t {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		return writeString(buf, t)
	case json.Number:
		s := t.String()
		if !intNumber.MatchString(s) {
			return fmt.Errorf("number %q is not an integer; canonical form v1 allows integers only "+
				"(write prices as decimal strings)", s)
		}
		buf.WriteString(s)
	case []any:
		if len(t) == 0 {
			buf.WriteString("[]")
			return nil
		}
		buf.WriteString("[\n")
		for i, el := range t {
			indent(buf, depth+1)
			if err := writeCanonical(buf, el, depth+1); err != nil {
				return err
			}
			if i < len(t)-1 {
				buf.WriteByte(',')
			}
			buf.WriteByte('\n')
		}
		indent(buf, depth)
		buf.WriteByte(']')
	case map[string]any:
		if len(t) == 0 {
			buf.WriteString("{}")
			return nil
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteString("{\n")
		for i, k := range keys {
			indent(buf, depth+1)
			if err := writeString(buf, k); err != nil {
				return err
			}
			buf.WriteString(": ")
			if err := writeCanonical(buf, t[k], depth+1); err != nil {
				return err
			}
			if i < len(keys)-1 {
				buf.WriteByte(',')
			}
			buf.WriteByte('\n')
		}
		indent(buf, depth)
		buf.WriteByte('}')
	default:
		return fmt.Errorf("unsupported value type %T", v)
	}
	return nil
}

func indent(buf *bytes.Buffer, depth int) {
	for i := 0; i < depth; i++ {
		buf.WriteString("  ")
	}
}

// writeString escapes exactly what JSON requires and nothing else: control
// characters, the quote and the backslash. Non-ASCII stays raw UTF-8, and
// <, > and & are left alone (Go's encoder escapes them as \u003c and friends,
// which would make the canonical form depend on the encoder, not the format).
func writeString(buf *bytes.Buffer, s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("string is not valid UTF-8")
	}
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r < 0x20 {
				buf.WriteString(`\u`)
				buf.WriteString(strings.ToLower(pad4(strconv.FormatInt(int64(r), 16))))
				continue
			}
			buf.WriteRune(r)
		}
	}
	buf.WriteByte('"')
	return nil
}

func pad4(s string) string {
	for len(s) < 4 {
		s = "0" + s
	}
	return s
}
