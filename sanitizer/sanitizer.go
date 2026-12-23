// Package sanitizer rewrites strings by composable rules of filter flags and
// transforms, and serializes values for the txt, json and raw formats.
// Configure a Sanitizer with Rule, RuleFunc or Policy before sharing it; it is
// then immutable, and it and its Serializers are safe for concurrent use.
package sanitizer

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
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
	TransformJSONEscape                    // Escapes quotes, backslashes, controls and line separators as JSON does ('\n', '\u2028'), keeping other runes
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

var policyRules = map[PolicyPreset][]rule{
	PolicyRaw: {},
	PolicyTxt: {
		{fn: func(r rune) bool { return r == '<' }, transform: TransformHexEncode},
		{filter: FilterNonPrintable, transform: TransformHexEncode},
	},
	PolicyJSON:  {{filter: FilterControl, transform: TransformJSONEscape}},
	PolicyShell: {{filter: FilterShellSpecial | FilterWhitespace | FilterControl, transform: TransformStrip}},
}

// Byte classes: what a byte asks of whoever writes a string holding it. One of
// no class takes the path rune by rune: a byte of a multi-byte rune, and every
// byte of a Sanitizer that was never indexed.
const (
	classClean uint8 = 1 << iota // ASCII that no rule matches: raw writes it as it is
	classPlain                   // clean, and as it is in txt and json too
	classQuote                   // as classPlain, but its txt value is quoted
)

// asciiClass holds the classes without rules
var asciiClass = func() (t [256]uint8) {
	for c := range utf8.RuneSelf {
		t[c] = classClean
		if quoteASCII[c] && !quoteEscapes[c] {
			t[c] |= classQuote
		} else if !quoteASCII[c] {
			t[c] |= classPlain
		}
	}
	return
}()

// Sanitizer provides chainable text sanitization
type Sanitizer struct {
	rules []rule
	class [256]uint8 // of each byte under these rules
}

func New() *Sanitizer {
	return &Sanitizer{
		rules: []rule{},
		class: asciiClass,
	}
}

// Rule adds a rule after the others; the earliest rule matching a rune decides it
func (s *Sanitizer) Rule(filter uint64, transform uint64) *Sanitizer {
	s.rules = append(s.rules, rule{filter: filter, transform: transform})
	s.index()
	return s
}

// RuleFunc adds a predicate rule after the others, as Rule does
func (s *Sanitizer) RuleFunc(fn func(rune) bool, transform uint64) *Sanitizer {
	s.rules = append(s.rules, rule{fn: fn, transform: transform})
	s.index()
	return s
}

// Policy adds a preset's rules after the others; an unknown preset adds none
func (s *Sanitizer) Policy(preset PolicyPreset) *Sanitizer {
	if rules, ok := policyRules[preset]; ok {
		s.rules = append(s.rules, rules...)
		s.index()
	}
	return s
}

// index takes their classes from the ASCII runes some rule matches, so a clean
// byte costs one lookup; a predicate must therefore depend on its rune alone
func (s *Sanitizer) index() {
	s.class = asciiClass
	for c := range utf8.RuneSelf {
		if slices.ContainsFunc(s.rules, func(rl rule) bool { return rl.matches(rune(c)) }) {
			s.class[c] = 0
		}
	}
}

// ruleFor returns the index of the first rule matching r, or -1
func (s *Sanitizer) ruleFor(r rune) int {
	if r < utf8.RuneSelf && s.class[r] != 0 {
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
	b := make([]byte, 0, len(data)+8)
	for _, r := range data { // a malformed byte ranges as one U+FFFD, as encoding/json writes it
		b = utf8.AppendRune(b, r)
	}
	return string(b)
}

// firstMatch returns the byte index of the first rune matching any rule, -1 if none
func (s *Sanitizer) firstMatch(data string) int {
	for i := 0; i < len(data); i++ {
		if s.class[data[i]] != 0 {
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

// form is a Serializer's format
type form uint8

const (
	formRaw form = iota + 1
	formTxt
	formBare
	formJSON
)

// Serializer implements format-specific output behaviors; NewSerializer makes one
type Serializer struct {
	sanitizer *Sanitizer
	form      form
}

// NewSerializer writes for format, txt when it is unknown, through san or a
// sanitizer without rules when san is nil. The format bare is txt without its
// quotes, for a field that its place marks, as a record's timestamp.
func NewSerializer(format string, san *Sanitizer) *Serializer {
	if san == nil {
		san = New()
	}
	se := &Serializer{form: formTxt, sanitizer: san}
	switch format {
	case "raw":
		se.form = formRaw
	case "json":
		se.form = formJSON
	case "bare":
		se.form = formBare
	}
	return se
}

// WriteString writes a string with format-specific handling. The sanitizer
// runs first as a content transform; the txt and json transport encodings run
// last whatever the policy, so a value cannot break its record. Raw has none.
func (se *Serializer) WriteString(buf *[]byte, s string) {
	if se.verbatim() {
		*buf = append(*buf, s...)
		return
	}
	n, quotes := unchanged(se, s)
	switch {
	case n < len(s) || n == 0:
		se.write(buf, s, n, quotes)
	case se.form == formJSON || se.form == formTxt && quotes:
		*buf = append(append(append(*buf, '"'), s...), '"')
	default:
		*buf = append(*buf, s...)
	}
}

// write writes s as WriteString does where not all of it is written as it is:
// its first n bytes are, as unchanged found
func (se *Serializer) write(buf *[]byte, s string, n int, quotes bool) {
	if se.form == formRaw {
		*buf = se.sanitizer.AppendSanitize(append(*buf, s[:n]...), s[n:])
		return
	}
	rest := ""
	if n < len(s) {
		rest = se.sanitizer.Sanitize(s[n:])
		quotes = quotes || rest != "" && se.NeedsQuotes(rest)
	}
	switch {
	case se.form == formJSON || se.form == formTxt && (quotes || n == 0 && rest == ""):
		*buf = append(append(*buf, '"'), s[:n]...)
		*buf = append(appendEscaped(*buf, rest, true), '"')
	case se.form == formBare:
		*buf = appendEscaped(append(*buf, s[:n]...), rest, false)
	default:
		*buf = append(append(*buf, s[:n]...), rest...)
	}
}

// WriteBytes writes b as WriteString does a string, without an allocation for a
// b that is written unchanged. b is appended first and judged there: its owner
// may still write to it, and what was not looked at must not reach the output.
func (se *Serializer) WriteBytes(buf *[]byte, b []byte) {
	at := len(*buf)
	dst := append(*buf, b...)
	if se.verbatim() {
		*buf = dst
		return
	}
	n, quotes := unchanged(se, dst[at:])
	switch {
	case n < len(dst)-at || n == 0:
		text := string(dst[at:])
		*buf = dst[:at]
		se.write(buf, text, n, quotes)
	case se.form == formJSON || se.form == formTxt && quotes:
		dst = append(dst, `""`...)
		copy(dst[at+1:], dst[at:at+n])
		dst[at] = '"'
		*buf = dst
	default:
		*buf = dst
	}
}

// verbatim reports whether every text is written as it is: in raw, without a rule
func (se *Serializer) verbatim() bool {
	return se.form == formRaw && len(se.sanitizer.rules) == 0
}

// unchanged returns how many bytes at the start of s are written as they are,
// and whether one of them asks for the quotes of a txt value
func unchanged[T string | []byte](se *Serializer, s T) (n int, quotes bool) {
	mask := classPlain | classQuote
	if se.form == formRaw {
		mask = classClean
	}
	seen, classes := uint8(0), &se.sanitizer.class
	for ; n < len(s); n++ {
		class := classes[s[n]]
		if class&mask == 0 {
			break
		}
		seen |= class
	}
	return n, seen&classQuote != 0
}

// appendEscaped escapes the quote when quoted, the backslash, control
// characters and the line separators as JSON does, and replaces malformed
// UTF-8: the transport encoding of every txt and json string
func appendEscaped(dst []byte, s string, quoted bool) []byte {
	start := 0
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			if quoteEscapes[c] && (quoted || c != '"') {
				dst = append(dst, s[start:i]...)
				applyTransform(&dst, rune(c), TransformJSONEscape)
				start = i + 1
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 { // malformed: U+FFFD, as encoding/json writes it
			dst = append(append(dst, s[start:i]...), "\ufffd"...)
			start = i + 1
		} else if r <= 0x9f || r == '\u2028' || r == '\u2029' { // quotedFilters, beyond ASCII
			dst = append(dst, s[start:i]...)
			applyTransform(&dst, r, TransformJSONEscape)
			start = i + size
		}
		i += size
	}
	return append(dst, s[start:]...)
}

// quotedFilters match the runes appendEscaped escapes besides the quote and
// the backslash; quoteEscapes caches their verdict on the ASCII runes
const quotedFilters = FilterControl | FilterLineSeparator

var quoteEscapes = func() (t [utf8.RuneSelf]bool) {
	for c := range t {
		t[c] = c == '"' || c == '\\' || matchesFilter(rune(c), quotedFilters)
	}
	return
}()

// WriteNumber writes a valid JSON number as it is, anything else as the
// format's string, so a txt number cannot break its record either
func (se *Serializer) WriteNumber(buf *[]byte, n string) {
	if strings.TrimSpace(n) != n || len(n) == 0 || n[0] != '-' && (n[0] < '0' || n[0] > '9') || !json.Valid([]byte(n)) {
		se.WriteString(buf, n)
		return
	}
	*buf = append(*buf, n...)
}

func (se *Serializer) WriteBool(buf *[]byte, b bool) {
	*buf = strconv.AppendBool(*buf, b)
}

// WriteNil writes nil in raw and null otherwise
func (se *Serializer) WriteNil(buf *[]byte) {
	if se.form == formRaw {
		*buf = append(*buf, "nil"...)
	} else {
		*buf = append(*buf, "null"...)
	}
}

// WriteComplex writes any other value as %+v text, as a string
func (se *Serializer) WriteComplex(buf *[]byte, v any) {
	// fmt recursively traverses maps and slices without cycle detection. Bound
	// that traversal before calling it; scalar and Stringer paths are separate.
	budget := 10000
	if !boundedValue(reflect.ValueOf(v), 0, &budget) {
		se.WriteString(buf, "<cyclic or oversized value>")
		return
	}
	se.WriteBytes(buf, fmt.Appendf((*buf)[len(*buf):], "%+v", v)) // written where it goes, if there is room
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
// policy to every JSON string (including nested keys), and the quoting of
// WriteString to a string holding the DEL or C1 controls Marshal leaves raw.
// On error buf is unchanged.
func (se *Serializer) WriteJSON(buf *[]byte, v any) error {
	// Given an interface's address, encoding/json walks a map[string]any
	// without reflection, an allocation a value less
	target := v
	if fields, ok := v.(map[string]any); ok {
		var walked any = fields
		target = &walked
	}
	data, err := json.Marshal(target)
	if err != nil {
		return err
	}
	if len(se.sanitizer.rules) == 0 && !hasRawControl(data) {
		*buf = append(*buf, data...)
		return nil
	}
	// Marshal has already validated the JSON. Only string tokens need rewriting;
	// copying the other bytes preserves numbers, booleans, and container shapes.
	start, text := 0, "" // data, once a token of it is matched rune by rune
	for i := 0; i < len(data); i++ {
		if data[i] != '"' {
			continue
		}
		end, escaped, plain := i+1, false, true
		for data[end] != '"' {
			if data[end] == '\\' {
				end, escaped = end+1, true
			} else if se.sanitizer.class[data[end]]&(classPlain|classQuote) == 0 {
				plain = false
			}
			end++
		}
		// Marshal's escapes are the transport's but for DEL and C1, so a token
		// without those, and without an escape or a match to decode, is copied
		copied := !escaped && plain
		if !copied && !hasRawControl(data[i+1:end]) {
			if copied = len(se.sanitizer.rules) == 0; !copied && !escaped {
				if text == "" {
					text = string(data)
				}
				copied = se.sanitizer.firstMatch(text[i+1:end]) < 0
			}
		}
		if copied {
			i = end
			continue
		}
		*buf = append(*buf, data[start:i]...)
		var value string
		_ = json.Unmarshal(data[i:end+1], &value)
		quoted := Serializer{form: formJSON, sanitizer: se.sanitizer}
		quoted.WriteString(buf, value)
		i, start = end, end+1
	}
	*buf = append(*buf, data[start:]...)
	return nil
}

// hasRawControl reports a DEL or C1 control in valid UTF-8, where a C1 control
// is a 0xc2 lead byte before 0x80 to 0x9f
func hasRawControl(b []byte) bool {
	for i, c := range b {
		if c == 0x7f || c == 0xc2 && i+1 < len(b) && b[i+1] <= 0x9f {
			return true
		}
	}
	return false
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

// NeedsQuotes reports whether WriteString quotes s: always in json, never in
// raw and bare
func (se *Serializer) NeedsQuotes(s string) bool {
	switch se.form {
	case formJSON:
		return true
	case formTxt:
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
			// U+FFFD too, for a malformed byte is quoted to be replaced
			if unicode.IsSpace(r) || !unicode.IsPrint(r) || r == utf8.RuneError {
				return true
			}
		}
		return false
	default:
		return false
	}
}
