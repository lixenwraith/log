package sanitizer

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func FuzzSanitize(f *testing.F) {
	for _, s := range []string{"", "plain", "\xff\xfe\n\x80", "<00>\x00", "\u0085\u009b[31m", "世界\u202e", "a'$(id)\\*"} {
		f.Add(s, uint8(0), uint64(FilterControl), uint64(TransformHexEncode))
	}
	f.Fuzz(func(t *testing.T, input string, policy uint8, filter, transform uint64) {
		policies := []PolicyPreset{PolicyRaw, PolicyTxt, PolicyJSON, PolicyShell}
		s := New().Policy(policies[int(policy)%len(policies)]).Rule(filter, transform)
		want := s.Sanitize(input)
		got := s.AppendSanitize([]byte("prefix:"), input)
		if string(got) != "prefix:"+want {
			t.Fatalf("append/string disagreement: %q != %q", got, want)
		}
		if want != s.Sanitize(input) {
			t.Fatal("non-deterministic sanitizer")
		}
		if policy%4 == 3 {
			for _, r := range New().Policy(PolicyShell).Sanitize(input) {
				if unicode.IsControl(r) || unicode.IsSpace(r) || matchesFilter(r, FilterShellSpecial) {
					t.Fatalf("shell filter leaked %U", r)
				}
			}
		}
	})
}

func FuzzSerializerJSON(f *testing.F) {
	for _, s := range []string{"", "\xff\xfe\x00", "a\"\\\nb", "\u0085", "世界", "\x7f\u2028"} {
		f.Add(s, uint8(0))
	}
	f.Fuzz(func(t *testing.T, input string, policy uint8) {
		policies := []PolicyPreset{PolicyRaw, PolicyTxt, PolicyJSON, PolicyShell}
		s := New().Policy(policies[int(policy)%len(policies)])
		out := []byte("prefix:")
		NewSerializer("json", s).WriteString(&out, input)
		if !strings.HasPrefix(string(out), "prefix:") {
			t.Fatal("prefix changed")
		}
		data := out[len("prefix:"):]
		if !utf8.Valid(data) || !json.Valid(data) {
			t.Fatalf("invalid JSON string %q", data)
		}
		for _, r := range string(data) {
			if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
				t.Fatalf("raw %U in %q", r, data)
			}
		}
		var got, want string
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		// encoding/json is an independent oracle for malformed UTF-8 replacement.
		oracle, err := json.Marshal(s.Sanitize(input))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(oracle, &want); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("round trip: %q != %q", got, want)
		}
	})
}

func TestSanitizerMalformedUTF8AndTransforms(t *testing.T) {
	for _, input := range []string{"\xff", "\xff\n\xfe", "\n\xff"} {
		s := New().Policy(PolicyJSON)
		eq(t, string(s.AppendSanitize(nil, input)), s.Sanitize(input), "malformed UTF-8 consistency")
	}
	eq(t, New().Rule(FilterControl, 0).Sanitize("a\x00b"), "a\x00b", "zero transform preserves")
	eq(t, New().Policy(PolicyJSON).Sanitize("\u0085\u009b"), `\u0085\u009b`, "C1 controls escaped")
	var out []byte
	NewSerializer("unknown", nil).WriteString(&out, "a b")
	eq(t, string(out), `"a b"`, "nil sanitizer and unknown format")
}

// In every format a valid JSON number is written as is, anything else as a string
func TestSerializerNumbers(t *testing.T) {
	for _, format := range []string{"json", "txt", "raw"} {
		se := NewSerializer(format, nil)
		for _, input := range []string{"", "NaN", "+Inf", "-Inf", "01", "1,2", "null", "1\n", "1 "} {
			var number, str []byte
			se.WriteNumber(&number, input)
			se.WriteString(&str, input)
			eq(t, string(number), string(str), format+" invalid number "+input)
		}
		for _, valid := range []string{"42", "-1.5e3"} {
			var out []byte
			se.WriteNumber(&out, valid)
			eq(t, string(out), valid, format+" valid number "+valid)
		}
	}
}

// The byte classes are a cache of the rules: for every rune, the sanitizer
// applies the rule a scan of all rules picks, txt quoting agrees with the rune
// classes it stands for, and a string written in one look is written as the
// sanitizer, the quotes and the escapes after one another write it
func FuzzIndexAgreesWithRules(f *testing.F) {
	for _, s := range []string{"", "plain <tag> a=b", "\x00\x7f\u0085‮世界", "\xff$(id)\t"} {
		f.Add(s, uint8(1), uint64(FilterControl), uint64(TransformHexEncode), byte('a'))
	}
	f.Fuzz(func(t *testing.T, input string, policy uint8, filter, transform uint64, mark byte) {
		policies := []PolicyPreset{PolicyRaw, PolicyTxt, PolicyJSON, PolicyShell}
		s := New()
		forms := map[string]*Serializer{}
		for _, format := range []string{"raw", "txt", "bare", "json"} {
			forms[format] = NewSerializer(format, s) // before the rules, which count all the same
		}
		s.Policy(policies[int(policy)%len(policies)]).Rule(filter, transform).
			RuleFunc(func(r rune) bool { return r == rune(mark) }, TransformStrip)
		scan := func(r rune) int {
			for i, rl := range s.rules {
				if rl.matches(r) {
					return i
				}
			}
			return -1
		}
		for r := range rune(utf8.RuneSelf) {
			if got, want := s.ruleFor(r), scan(r); got != want {
				t.Fatalf("rune %U: rule %d, scan %d", r, got, want)
			}
		}
		var want []byte
		start, clean := 0, normalizeUTF8(input)
		for i, r := range clean {
			if got, j := s.ruleFor(r), scan(r); got != j {
				t.Fatalf("rune %U: rule %d, scan %d", r, got, j)
			} else if j >= 0 && s.rules[j].transform&(TransformStrip|TransformHexEncode|TransformJSONEscape) != 0 {
				want = append(want, clean[start:i]...)
				applyTransform(&want, r, s.rules[j].transform)
				start = i + utf8.RuneLen(r)
			}
		}
		if got := s.Sanitize(input); got != string(append(want, clean[start:]...)) {
			t.Fatalf("Sanitize(%q) = %q, scan %q", input, got, append(want, clean[start:]...))
		}
		quotes := input == ""
		for _, r := range input {
			quotes = quotes || unicode.IsSpace(r) || !unicode.IsPrint(r) || r == utf8.RuneError || strings.ContainsRune("\"'\\$`!&|;()<>*?[]{}~#%=", r)
		}
		if got := NewSerializer("txt", nil).NeedsQuotes(input); got != quotes {
			t.Fatalf("NeedsQuotes(%q) = %v, want %v", input, got, quotes)
		}
		for format, se := range forms {
			want := []byte(s.Sanitize(input))
			switch {
			case se.NeedsQuotes(string(want)):
				want = append(appendEscaped([]byte{'"'}, string(want), true), '"')
			case format == "bare":
				want = appendEscaped(nil, string(want), false)
			}
			var text, bytes []byte
			se.WriteString(&text, input)
			se.WriteBytes(&bytes, []byte(input))
			if string(text) != string(want) || string(bytes) != string(want) {
				t.Fatalf("%s %q: string %q, bytes %q, want %q", format, input, text, bytes, want)
			}
		}
	})
}
