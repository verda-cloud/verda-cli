// Copyright 2026 Verda Cloud Oy
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package inference

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// TOML edits are text-level: our tables are cut out and re-inserted so every
// byte outside them survives. go-toml validates the result and checks that
// nothing outside our tables changed.

var tomlHeaderRe = regexp.MustCompile(`^\s*\[\[?\s*(.+?)\s*\]\]?\s*(#.*)?$`)

var tomlBareKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type tomlHeader struct {
	line int
	key  []string
}

func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, "\\u%04X", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func tomlKeySegment(s string) string {
	if tomlBareKeyRe.MatchString(s) {
		return s
	}
	return tomlString(s)
}

func tomlKey(segments ...string) string {
	parts := make([]string, len(segments))
	for i, s := range segments {
		parts[i] = tomlKeySegment(s)
	}
	return strings.Join(parts, ".")
}

// parseTOMLKey parses a dotted key such as models."verda/x"; ok=false when s is
// not a key (e.g. an array literal line inside a multi-line value).
func parseTOMLKey(s string) (segments []string, ok bool) {
	for {
		seg, rest, ok := parseTOMLKeySegment(strings.TrimLeft(s, " \t"))
		if !ok {
			return nil, false
		}
		segments = append(segments, seg)
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			return segments, true
		}
		if rest[0] != '.' {
			return nil, false
		}
		s = rest[1:]
	}
}

func isBareKeyByte(c byte) bool {
	return c == '_' || c == '-' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func parseTOMLKeySegment(s string) (seg, rest string, ok bool) {
	if s == "" {
		return "", "", false
	}
	switch s[0] {
	case '"':
		end := 1
		for end < len(s) && s[end] != '"' {
			if s[end] == '\\' {
				end++
			}
			end++
		}
		if end >= len(s) {
			return "", "", false
		}
		unq, err := strconv.Unquote(s[:end+1])
		if err != nil {
			return "", "", false
		}
		return unq, s[end+1:], true
	case '\'':
		end := strings.IndexByte(s[1:], '\'')
		if end < 0 {
			return "", "", false
		}
		return s[1 : end+1], s[end+2:], true
	}
	end := 0
	for end < len(s) && isBareKeyByte(s[end]) {
		end++
	}
	if end == 0 {
		return "", "", false
	}
	return s[:end], s[end:], true
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func isBlankLine(l string) bool { return strings.TrimSpace(l) == "" }

func isBlankOrCommentLine(l string) bool {
	t := strings.TrimSpace(l)
	return t == "" || strings.HasPrefix(t, "#")
}

// scanTOMLHeaders finds table headers outside multi-line strings, where
// "[x]" is data. Strings and comments are tokenized, so quotes inside a
// comment or escaped in a string do not toggle the state.
func scanTOMLHeaders(lines []string) []tomlHeader {
	var headers []tomlHeader
	open := "" // the delimiter of the multi-line string we are in
	for i, l := range lines {
		if open == "" {
			if m := tomlHeaderRe.FindStringSubmatch(strings.TrimRight(l, "\r\n")); m != nil {
				if key, ok := parseTOMLKey(m[1]); ok {
					headers = append(headers, tomlHeader{line: i, key: key})
					continue
				}
			}
		}
		open = scanTOMLLine(l, open)
	}
	return headers
}

// scanTOMLLine returns the multi-line string delimiter still open at the end of l.
func scanTOMLLine(l, open string) string {
	for i := 0; i < len(l); {
		if open != "" {
			switch {
			case open == `"""` && l[i] == '\\':
				i += 2
			case strings.HasPrefix(l[i:], open):
				// Up to two quotes before the delimiter belong to the string: """"" closes after "".
				n := 3
				for n < 5 && i+n < len(l) && l[i+n] == open[0] {
					n++
				}
				i += n
				open = ""
			default:
				i++
			}
			continue
		}
		switch {
		case l[i] == '#':
			return ""
		case strings.HasPrefix(l[i:], `"""`), strings.HasPrefix(l[i:], `'''`):
			open = l[i : i+3]
			i += 3
		case l[i] == '"':
			i = skipTOMLBasic(l, i+1)
		case l[i] == '\'':
			if end := strings.IndexByte(l[i+1:], '\''); end >= 0 {
				i += end + 2
			} else {
				i = len(l)
			}
		default:
			i++
		}
	}
	return open
}

// skipTOMLBasic returns the index after the closing quote of a one-line basic string.
func skipTOMLBasic(l string, i int) int {
	for i < len(l) {
		switch l[i] {
		case '\\':
			i += 2
		case '"':
			return i + 1
		default:
			i++
		}
	}
	return len(l)
}

// replaceTOMLTables cuts every table whose header owned() claims (plus the
// blank line before it) and inserts block where the first one was, else at the
// end. An empty block only removes. Re-running with the same block is a no-op.
func replaceTOMLTables(src string, owned func(key []string) bool, block string) string {
	lines := splitLines(src)
	headers := scanTOMLHeaders(lines)
	remove := make([]bool, len(lines))
	insertAt := -1
	for i, h := range headers {
		if !owned(h.key) {
			continue
		}
		end := len(lines)
		if i+1 < len(headers) {
			end = headers[i+1].line
		}
		for end > h.line+1 && isBlankOrCommentLine(lines[end-1]) {
			end--
		}
		start := h.line
		for j := start; j < end; j++ {
			remove[j] = true
		}
		if start > 0 && !remove[start-1] && isBlankLine(lines[start-1]) {
			start--
			remove[start] = true
		}
		if insertAt < 0 {
			insertAt = start
		}
	}

	out := make([]string, 0, len(lines)+1)
	newInsert := -1
	for i, l := range lines {
		if i == insertAt {
			newInsert = len(out)
		}
		if !remove[i] {
			out = append(out, l)
		}
	}
	if block == "" {
		return strings.Join(out, "")
	}
	if newInsert < 0 {
		newInsert = len(out)
	}
	ins := block
	if newInsert > 0 {
		if !strings.HasSuffix(out[newInsert-1], "\n") {
			out[newInsert-1] += "\n"
		}
		ins = "\n" + block
	}
	out = append(out[:newInsert], append([]string{ins}, out[newInsert:]...)...)
	return strings.Join(out, "")
}

func parseTOMLDoc(path string, data []byte) (map[string]any, error) {
	doc := map[string]any{}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s is not valid TOML: %w", path, err)
	}
	return doc, nil
}

func tomlTableAt(doc map[string]any, path ...string) (map[string]any, bool) {
	cur := doc
	for _, p := range path {
		next, ok := cur[p].(map[string]any)
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

// tomlKV renders `key = value` lines; values are string, int64 or []string.
type tomlKV struct {
	Key   string
	Value any
}

func renderTOMLTable(key string, kvs []tomlKV) string {
	return "[" + key + "]\n" + renderTOMLKVs(kvs)
}

func renderTOMLKVs(kvs []tomlKV) string {
	var b strings.Builder
	for _, kv := range kvs {
		b.WriteString(tomlKeySegment(kv.Key) + " = ")
		switch v := kv.Value.(type) {
		case string:
			b.WriteString(tomlString(v))
		case int64:
			b.WriteString(strconv.FormatInt(v, 10))
		default:
			b.WriteString(fmt.Sprint(v))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// editTOMLFile replaces our tables in data and validates both input and result,
// so a file we cannot parse is never rewritten.
func editTOMLFile(path string, data []byte, owned func([]string) bool, block string) ([]byte, error) {
	before, err := parseTOMLDoc(path, data)
	if err != nil {
		return nil, err
	}
	out := []byte(replaceTOMLTables(string(data), owned, block))
	after, err := parseTOMLDoc(path, out)
	if err != nil {
		return nil, fmt.Errorf("refusing to write %s: the edit would not parse (are verda entries defined inline?): %w", path, err)
	}
	if !sameExceptOwned(before, after, owned) {
		return nil, fmt.Errorf("refusing to write %s: the edit would change settings outside the verda entries", path)
	}
	return out, nil
}

// sameExceptOwned: before and after hold the same settings once the tables
// owned() claims, and tables left empty by that, are taken out of both.
func sameExceptOwned(before, after map[string]any, owned func([]string) bool) bool {
	return reflect.DeepEqual(withoutOwned(before, nil, owned), withoutOwned(after, nil, owned))
}

func withoutOwned(m map[string]any, prefix []string, owned func([]string) bool) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		key := append(slices.Clone(prefix), k)
		if owned(key) {
			continue
		}
		if sub, ok := v.(map[string]any); ok {
			v = withoutOwned(sub, key, owned)
			if len(v.(map[string]any)) == 0 {
				continue
			}
		}
		out[k] = v
	}
	return out
}
