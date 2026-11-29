// Package sanitizer rewrites strings by composable rules of filter flags and
// transforms, and serializes values for the txt, json and raw formats.
// Configure a Sanitizer with Rule, RuleFunc or Policy before sharing it; it is
// then immutable, and it and its Serializers are safe for concurrent use.
package sanitizer

import (
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Filter flags for character matching
const (
	FilterNonPrintable  uint64 = 1 << iota // Matches runes not classified as printable by strconv.IsPrint
	FilterControl                          // Matches control characters (unicode.IsControl)
	FilterWhitespace                       // Matches whitespace characters (unicode.IsSpace)
	FilterShellSpecial                     // Matches shell metacharacters including quotes, backslash, globs, and: '`', '$', ';', '|', '&', '>', '<', '(', ')', '#'
	FilterLineSeparator                    // Matches U+2028 and U+2029, which many readers take as line breaks
)

// Transform flags for character transformation
const (
	TransformStrip      uint64 = 1 << iota // Removes the character
	TransformHexEncode                     // Encodes the character's UTF-8 bytes as "<XXYY>"
	TransformJSONEscape                    // Escapes the character with JSON-style backslashes (e.g., '\n', '\u0000')
)

// PolicyPreset defines pre-configured sanitization policies
type PolicyPreset string

const (
	PolicyRaw  PolicyPreset = "raw"  // Raw is a no-op (passthrough)
	PolicyJSON PolicyPreset = "json" // Policy for sanitizing strings to be embedded in JSON
	PolicyTxt  PolicyPreset = "txt"  // Policy for sanitizing text written to log files
	// PolicyShell strips shell metacharacters, whitespace, and control characters. NOT sufficient for safe shell construction. Pass arguments via exec argv instead.
	PolicyShell PolicyPreset = "shell" // Lossy text filter; not shell quoting
)

// rule represents a single sanitization rule
type rule struct {
	fn        func(rune) bool // predicate rules (RuleFunc)
	filter    uint64
	transform uint64
}

func (rl rule) matches(r rune) bool {
	if rl.fn != nil {
		return rl.fn(r)
	}
	return matchesFilter(r, rl.filter)
}

// policyRules contains pre-configured rules for each policy
var policyRules = map[PolicyPreset][]rule{
	PolicyRaw: {},
	PolicyTxt: {
		{fn: func(r rune) bool { return r == '<' }, transform: TransformHexEncode},
		{filter: FilterNonPrintable, transform: TransformHexEncode},
	},
	PolicyJSON:  {{filter: FilterControl, transform: TransformJSONEscape}},
	PolicyShell: {{filter: FilterShellSpecial | FilterWhitespace | FilterControl, transform: TransformStrip}},
}

// Sanitizer provides chainable text sanitization
type Sanitizer struct {
	rules []rule
	ascii [utf8.RuneSelf]bool // the ASCII runes some rule matches
}

// New creates a new Sanitizer instance
func New() *Sanitizer {
	return &Sanitizer{
		rules: []rule{},
	}
}

// Rule adds a custom rule to the sanitizer (appended, earliest rule applies first)
func (s *Sanitizer) Rule(filter uint64, transform uint64) *Sanitizer {
	// Append rule in natural order
	s.rules = append(s.rules, rule{filter: filter, transform: transform})
	s.index()
	return s
}

// RuleFunc adds a predicate-based rule (appended, earliest rule applies first)
func (s *Sanitizer) RuleFunc(fn func(rune) bool, transform uint64) *Sanitizer {
	s.rules = append(s.rules, rule{fn: fn, transform: transform})
	s.index()
	return s
}

// Policy applies a pre-configured policy (appended)
func (s *Sanitizer) Policy(preset PolicyPreset) *Sanitizer {
	if rules, ok := policyRules[preset]; ok {
		s.rules = append(s.rules, rules...)
		s.index()
	}
	return s
}

// index records the ASCII runes some rule matches, so a clean byte costs one
// lookup; a predicate must therefore depend on its rune alone
func (s *Sanitizer) index() {
	for c := range s.ascii {
		s.ascii[c] = false
		for _, rl := range s.rules {
			if rl.matches(rune(c)) {
				s.ascii[c] = true
				break
			}
		}
	}
}

// ruleFor returns the index of the first rule matching r, or -1
func (s *Sanitizer) ruleFor(r rune) int {
	if r < utf8.RuneSelf && !s.ascii[r] {
		return -1
	}
	for i, rl := range s.rules {
		if rl.matches(r) {
			return i
		}
	}
	return -1
}

// Sanitize applies all configured rules. Returns the input unchanged (no
// allocation) when no rule matches. Safe for concurrent use.
func (s *Sanitizer) Sanitize(data string) string {
	if len(s.rules) == 0 {
		return data
	}
	data = normalizeUTF8(data)
	i := s.firstMatch(data)
	if i < 0 {
		return data
	}
	buf := make([]byte, 0, len(data)+16)
	buf = append(buf, data[:i]...)
	buf = s.appendSanitized(buf, data[i:])
	return string(buf)
}

// AppendSanitize appends the sanitized form of data to dst and returns the extended slice. Safe for concurrent use.
func (s *Sanitizer) AppendSanitize(dst []byte, data string) []byte {
	if len(s.rules) == 0 {
		return append(dst, data...)
	}
	// As Sanitize: what precedes the first match is copied whole
	data = normalizeUTF8(data)
	i := s.firstMatch(data)
	if i < 0 {
		return append(dst, data...)
	}
	return s.appendSanitized(append(dst, data[:i]...), data[i:])
}

// Repair malformed sequences before removing characters: otherwise deleting
// separators can join invalid bytes into a new control rune or metacharacter.
func normalizeUTF8(data string) string {
	if utf8.ValidString(data) {
		return data
	}
	return strings.ToValidUTF8(data, "\ufffd")
}

// firstMatch returns the byte index of the first rune matching any rule, -1 if none
func (s *Sanitizer) firstMatch(data string) int {
	for i := 0; i < len(data); i++ {
		if c := data[i]; c < utf8.RuneSelf {
			if s.ascii[c] {
				return i
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(data[i:])
		if s.ruleFor(r) >= 0 {
			return i
		}
		i += size - 1
	}
	return -1
}

func (s *Sanitizer) appendSanitized(dst []byte, data string) []byte {
	start := 0
	for i, r := range data {
		if j := s.ruleFor(r); j >= 0 { // first match wins
			// A rule without a known transform is a passthrough rule.
			if rl := s.rules[j]; rl.transform&(TransformStrip|TransformHexEncode|TransformJSONEscape) != 0 {
				dst = append(dst, data[start:i]...)
				applyTransform(&dst, r, rl.transform)
				_, size := utf8.DecodeRuneInString(data[i:])
				start = i + size
			}
		}
	}
	dst = append(dst, data[start:]...)
	return dst
}

// matchesFilter checks if a rune matches any filter in the mask
func matchesFilter(r rune, filterMask uint64) bool {
	if filterMask&FilterNonPrintable != 0 && !strconv.IsPrint(r) ||
		filterMask&FilterControl != 0 && unicode.IsControl(r) ||
		filterMask&FilterWhitespace != 0 && unicode.IsSpace(r) ||
		filterMask&FilterLineSeparator != 0 && (r == '\u2028' || r == '\u2029') {
		return true
	}
	if filterMask&FilterShellSpecial != 0 {
		switch r {
		case '`', '$', ';', '|', '&', '>', '<', '(', ')', '#',
			'\'', '"', '\\', '*', '?', '[', ']', '{', '}', '~', '!':
			return true
		}
	}
	return false
}

// applyTransform applies the specified transform to the buffer
func applyTransform(buf *[]byte, r rune, transformMask uint64) {
	switch {
	case (transformMask & TransformStrip) != 0:
		// Do nothing (strip)

	case (transformMask & TransformHexEncode) != 0:
		var runeBytes [utf8.UTFMax]byte
		n := utf8.EncodeRune(runeBytes[:], r)
		*buf = append(*buf, '<')
		*buf = hex.AppendEncode(*buf, runeBytes[:n])
		*buf = append(*buf, '>')

	case (transformMask & TransformJSONEscape) != 0:
		switch r {
		case '\n':
			*buf = append(*buf, '\\', 'n')
		case '\r':
			*buf = append(*buf, '\\', 'r')
		case '\t':
			*buf = append(*buf, '\\', 't')
		case '\b':
			*buf = append(*buf, '\\', 'b')
		case '\f':
			*buf = append(*buf, '\\', 'f')
		case '"':
			*buf = append(*buf, '\\', '"')
		case '\\':
			*buf = append(*buf, '\\', '\\')
		default:
			if r < 0x20 || r >= 0x7f && r <= 0x9f || r == '\u2028' || r == '\u2029' {
				const digits = "0123456789abcdef"
				*buf = append(*buf, '\\', 'u', digits[r>>12], digits[r>>8&0xf], digits[r>>4&0xf], digits[r&0xf])
			} else {
				*buf = utf8.AppendRune(*buf, r)
			}
		}
	}
}

// Serializer implements format-specific output behaviors
type Serializer struct {
	sanitizer *Sanitizer
	format    string
}

// NewSerializer creates a handler with format-specific behavior
func NewSerializer(format string, san *Sanitizer) *Serializer {
	if san == nil {
		san = New()
	}
	if format != "raw" && format != "json" && format != "txt" {
		format = "txt"
	}
	return &Serializer{
		format:    format,
		sanitizer: san,
	}
}

// WriteString writes a string with format-specific handling. The sanitizer
// runs first as a content transform; the txt and json transport encodings run
// last whatever the policy, so a value cannot break its record. Raw has none.
func (se *Serializer) WriteString(buf *[]byte, s string) {
	switch se.format {
	case "raw":
		*buf = append(*buf, se.sanitizer.Sanitize(s)...)

	case "txt":
		sanitized := normalizeUTF8(se.sanitizer.Sanitize(s))
		if se.NeedsQuotes(sanitized) {
			*buf = append(*buf, '"')
			*buf = appendQuoted(*buf, sanitized)
			*buf = append(*buf, '"')
		} else {
			*buf = append(*buf, sanitized...)
		}

	case "json":
		// AppendQuote always produces valid UTF-8 JSON. Its error only reports
		// replacement of malformed UTF-8, which is intentional for log output.
		*buf, _ = jsontext.AppendQuote(*buf, se.sanitizer.Sanitize(s))

	}
}

// appendQuoted escapes the quote, the backslash, control characters and the
// line separators as JSON does, so a quoted txt value is a valid JSON string
func appendQuoted(dst []byte, s string) []byte {
	start := 0
	for i, r := range s {
		if r == '"' || r == '\\' || matchesFilter(r, FilterControl|FilterLineSeparator) {
			dst = append(dst, s[start:i]...)
			applyTransform(&dst, r, TransformJSONEscape)
			start = i + utf8.RuneLen(r)
		}
	}
	return append(dst, s[start:]...)
}

// WriteNumber writes a valid JSON number as it is, anything else as the
// format's string, so a txt number cannot break its record either
func (se *Serializer) WriteNumber(buf *[]byte, n string) {
	if strings.TrimSpace(n) != n || len(n) == 0 || n[0] != '-' && (n[0] < '0' || n[0] > '9') || !json.Valid([]byte(n)) {
		se.WriteString(buf, n)
		return
	}
	*buf = append(*buf, n...)
}

// WriteBool writes a boolean value
func (se *Serializer) WriteBool(buf *[]byte, b bool) {
	*buf = strconv.AppendBool(*buf, b)
}

// WriteNil writes a nil value
func (se *Serializer) WriteNil(buf *[]byte) {
	switch se.format {
	case "raw":
		*buf = append(*buf, "nil"...)
	default:
		*buf = append(*buf, "null"...)
	}
}

// WriteComplex writes complex types
func (se *Serializer) WriteComplex(buf *[]byte, v any) {
	// fmt recursively traverses maps and slices without cycle detection. Bound
	// that traversal before calling it; scalar and Stringer paths are separate.
	budget := 10000
	if !boundedValue(reflect.ValueOf(v), 0, &budget) {
		se.WriteString(buf, "<cyclic or oversized value>")
		return
	}
	str := fmt.Sprintf("%+v", v)
	se.WriteString(buf, str)
}

// boundedValue limits depth and total traversal work without allocating a
// visited map. A cycle necessarily exceeds the depth bound. Application-defined
// formatting/marshal methods remain responsible for their own termination.
func boundedValue(v reflect.Value, depth int, budget *int) bool {
	*budget -= 1
	if depth > 64 || *budget < 0 {
		return false
	}
	if !v.IsValid() {
		return true
	}
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		return v.IsNil() || boundedValue(v.Elem(), depth+1, budget)
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			if !boundedValue(iter.Key(), depth+1, budget) || !boundedValue(iter.Value(), depth+1, budget) {
				return false
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if !boundedValue(v.Index(i), depth+1, budget) {
				return false
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if !boundedValue(v.Field(i), depth+1, budget) {
				return false
			}
		}
	}
	return true
}

// WriteJSON marshals v with encoding/json semantics, then applies the content
// policy to every JSON string (including nested keys). On error buf is unchanged.
func (se *Serializer) WriteJSON(buf *[]byte, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(se.sanitizer.rules) == 0 {
		*buf = append(*buf, data...)
		return nil
	}
	// Marshal has already validated the JSON. Only string tokens need rewriting;
	// copying the other bytes preserves numbers, booleans, and container shapes.
	text := string(data) // tokens are cut from it for firstMatch, without a copy each
	start := 0
	for i := 0; i < len(data); i++ {
		if data[i] != '"' {
			continue
		}
		end, escaped := i+1, false
		for data[end] != '"' {
			if data[end] == '\\' {
				end, escaped = end+1, true
			}
			end++
		}
		// A token without an escape that no rule matches is already what the
		// policy and the quoting write: it stays among the bytes copied
		if !escaped && se.sanitizer.firstMatch(text[i+1:end]) < 0 {
			i = end
			continue
		}
		*buf = append(*buf, data[start:i]...)
		var value string
		_ = json.Unmarshal(data[i:end+1], &value)
		quoted := Serializer{format: "json", sanitizer: se.sanitizer}
		quoted.WriteString(buf, value)
		i, start = end, end+1
	}
	*buf = append(*buf, data[start:]...)
	return nil
}

// quoteASCII marks the ASCII runes that make a txt value need quotes: space,
// control characters, and the shell and syntax specials
var quoteASCII = func() (t [utf8.RuneSelf]bool) {
	for c := range t {
		r := rune(c)
		t[c] = unicode.IsSpace(r) || !unicode.IsPrint(r) || strings.ContainsRune("\"'\\$`!&|;()<>*?[]{}~#%=", r)
	}
	return
}()

// NeedsQuotes determines if quoting is needed
func (se *Serializer) NeedsQuotes(s string) bool {
	switch se.format {
	case "json":
		return true
	case "txt":
		if len(s) == 0 {
			return true
		}
		for _, r := range s {
			if r < utf8.RuneSelf {
				if quoteASCII[r] {
					return true
				}
				continue
			}
			if unicode.IsSpace(r) || !unicode.IsPrint(r) {
				return true
			}
		}
		return false
	default:
		return false
	}
}
