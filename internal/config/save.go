package config

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/1368129224/tgshelf/internal/fs"
)

// SaveKeepingComments writes cfg back to path **without dropping the file's comments**.
//
// Why this exists (see doc.go): toml.Marshal drops every comment, so [Save] is only good
// for initialising a file. The web panel, however, has to write back a hand-edited config
// whose comments document each field. This function therefore edits the TOML *text*:
// every known key has only its value rewritten in place, comments, blank lines, key order
// and unknown keys all stay exactly as the user left them.
//
// Behaviour:
//   - the file does not exist -> the commented default template is used as the base;
//   - a key exists in its section -> its value is replaced (a multi-line array is
//     collapsed into one line, a trailing comment on that line is kept);
//   - a key is missing -> it is appended at the end of its section (a missing section is
//     appended at the end of the file, a missing top-level key is inserted before the
//     first section header);
//   - the write is atomic (temp file + fsync + rename, see internal/fs).
//
// cfg is expected to have passed [Config.Validate] already; this function only persists.
func SaveKeepingComments(path string, cfg *Config) error {
	if cfg == nil {
		return errors.New("config.SaveKeepingComments: cfg is nil")
	}

	text, err := os.ReadFile(path) // #nosec G304 -- config path comes from CLI flag or env var
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("reading config file %q: %w", path, err)
		}
		text = []byte(defaultConfigTemplate)
	}

	updates, err := configUpdates(cfg)
	if err != nil {
		return err
	}

	doc := string(text)
	for _, u := range updates {
		doc = setTOMLValue(doc, u.section, u.key, u.value)
	}

	if err := fs.AtomicWriteFile(path, []byte(doc), 0o600); err != nil {
		return fmt.Errorf("writing config to %q: %w", path, err)
	}
	return nil
}

// tomlUpdate is one "section.key = value" pair ready to be written into the TOML text.
// An empty section means a top-level key.
type tomlUpdate struct {
	section string
	key     string
	value   string // already encoded as a TOML value (e.g. `"video"`, `4`, `true`, `["a"]`)
}

// configUpdates walks the Config struct through its toml tags and returns every field as
// an update. Reflection keeps the list in sync with the struct: adding a field with a toml
// tag makes it editable without touching this function.
func configUpdates(cfg *Config) ([]tomlUpdate, error) {
	v := reflect.ValueOf(*cfg)
	t := v.Type()
	out := make([]tomlUpdate, 0, t.NumField())

	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		key := tomlTagName(f)
		if key == "" {
			continue
		}
		fv := v.Field(i)

		// A nested struct is one [section]: recurse one level, the Config struct has no
		// deeper nesting.
		if fv.Kind() == reflect.Struct {
			st := fv.Type()
			for j := 0; j < st.NumField(); j++ {
				sf := st.Field(j)
				skey := tomlTagName(sf)
				if skey == "" {
					continue
				}
				enc, err := encodeTOMLValue(fv.Field(j).Interface())
				if err != nil {
					return nil, fmt.Errorf("encoding %s.%s: %w", key, skey, err)
				}
				out = append(out, tomlUpdate{section: key, key: skey, value: enc})
			}
			continue
		}

		enc, err := encodeTOMLValue(fv.Interface())
		if err != nil {
			return nil, fmt.Errorf("encoding %s: %w", key, err)
		}
		out = append(out, tomlUpdate{key: key, value: enc})
	}
	return out, nil
}

// tomlTagName returns the key name of a struct field, or "" when the field is not part of
// the TOML document. A tag may carry options ("name,omitempty"), only the name is used.
func tomlTagName(f reflect.StructField) string {
	tag := f.Tag.Get("toml")
	if tag == "" || tag == "-" {
		return ""
	}
	name, _, _ := strings.Cut(tag, ",")
	return name
}

// encodeTOMLValue encodes a single Go value as a TOML value by letting go-toml marshal it
// inside a one-key document and cutting the "v = " prefix off. This keeps the encoding
// rules (string quoting, array formatting, integer literals) in one place instead of
// re-implementing them here.
func encodeTOMLValue(v any) (string, error) {
	b, err := toml.Marshal(map[string]any{"v": v})
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(b))
	_, val, ok := strings.Cut(line, "=")
	if !ok {
		return "", fmt.Errorf("unexpected marshaled form %q", line)
	}
	return strings.TrimSpace(val), nil
}

// sectionHeader matches a TOML table header ("[telegram]", "[ download ]"). Array-of-table
// headers ("[[x]]") are deliberately not matched: the config struct has none, and treating
// them as a section would let a key be written into the wrong place.
var sectionHeader = regexp.MustCompile(`^\s*\[([^\[\]]+)\]\s*(#.*)?$`)

// setTOMLValue rewrites the value of section.key in doc, or inserts the pair when it is
// missing. Comments and formatting around it are preserved.
func setTOMLValue(doc, section, key, value string) string {
	lines := strings.Split(doc, "\n")

	// Locate the section's line range: [start, end) in which its keys live.
	start, end := sectionRange(lines, section)

	// Look for the key inside that range.
	keyRe := regexp.MustCompile(`^(\s*)` + regexp.QuoteMeta(key) + `(\s*)=(.*)$`)
	for i := start; i < end; i++ {
		m := keyRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		// The value may span several lines (a multi-line array). Find where it ends and
		// keep a trailing comment from the line where it started.
		last, trailing := valueEnd(lines, i, len(m[1])+len(key)+len(m[2])+1)

		// Leave the line completely alone when the value is already the one we want. This
		// is what keeps a save from rewriting the whole file: go-toml encodes strings as
		// single-quoted literals, so without this check every `key = "value"` would turn
		// into `key = 'value'` and the user's diff would be the entire file.
		if tomlValueEqual(valueText(lines, i, last, len(m[1])+len(key)+len(m[2])+1), value) {
			return doc
		}

		lines[i] = m[1] + key + " = " + value + trailing
		if last > i {
			// Drop the continuation lines of the old multi-line value.
			lines = append(lines[:i+1], lines[last+1:]...)
		}
		return strings.Join(lines, "\n")
	}

	// Missing key: insert it.
	return insertTOMLValue(lines, section, key, value, start, end)
}

// sectionRange returns the [start, end) line range of a section's body. For the top-level
// section ("") it is [0, first section header).
func sectionRange(lines []string, section string) (int, int) {
	if section == "" {
		for i, line := range lines {
			if sectionHeader.MatchString(line) {
				return 0, i
			}
		}
		return 0, len(lines)
	}

	header := -1
	for i, line := range lines {
		m := sectionHeader.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if strings.TrimSpace(m[1]) == section {
			header = i
			continue
		}
		if header >= 0 {
			// First header after ours ends the section.
			return header + 1, i
		}
	}
	if header >= 0 {
		return header + 1, len(lines)
	}
	// Section does not exist: an empty range, so the insertion helper appends a new block.
	return len(lines), len(lines)
}

// insertTOMLValue appends key = value to the section body. When the section itself is
// missing, a new [section] block is appended at the end of the document.
func insertTOMLValue(lines []string, section, key, value string, start, end int) string {
	pair := key + " = " + value

	if section != "" && !sectionExists(lines, section) {
		out := strings.TrimRight(strings.Join(lines, "\n"), "\n")
		if out != "" {
			out += "\n\n"
		}
		return out + "[" + section + "]\n" + pair + "\n"
	}

	// Insert after the last non-blank line of the section body, so the new key stays with
	// its own section and does not drift under the next header.
	idx := end
	for idx > start && strings.TrimSpace(lines[idx-1]) == "" {
		idx--
	}
	lines = append(lines, "")
	copy(lines[idx+1:], lines[idx:])
	lines[idx] = pair
	return strings.Join(lines, "\n")
}

// sectionExists reports whether the document contains a [section] header.
func sectionExists(lines []string, section string) bool {
	for _, line := range lines {
		if m := sectionHeader.FindStringSubmatch(line); m != nil && strings.TrimSpace(m[1]) == section {
			return true
		}
	}
	return false
}

// valueText returns the raw TOML text of the value occupying lines[start..last], starting
// at column col of the first line. Comments inside the range are left in: the TOML parser
// ignores them, so the result still parses to the same value.
func valueText(lines []string, start, last, col int) string {
	if start >= len(lines) {
		return ""
	}
	first := lines[start]
	if col > len(first) {
		col = len(first)
	}
	parts := make([]string, 0, last-start+1)
	parts = append(parts, first[col:])
	if last > start {
		parts = append(parts, lines[start+1:last+1]...)
	}
	return strings.Join(parts, "\n")
}

// tomlValueEqual reports whether two TOML value literals parse to the same value.
// Comparing parsed values instead of text is what makes `"x"` and `'x'` equal.
func tomlValueEqual(a, b string) bool {
	pa, err := parseTOMLValue(a)
	if err != nil {
		return false
	}
	pb, err := parseTOMLValue(b)
	if err != nil {
		return false
	}
	return reflect.DeepEqual(pa, pb)
}

// parseTOMLValue parses a bare TOML value by wrapping it into a one-key document.
func parseTOMLValue(v string) (any, error) {
	var m map[string]any
	if err := toml.Unmarshal([]byte("v = "+v+"\n"), &m); err != nil {
		return nil, err
	}
	return m["v"], nil
}

// valueEnd finds the line on which the value starting at lines[start][col] ends.
// It returns that line index and a trailing comment from the starting line (with the
// leading blanks the caller should re-append), so "threads = 4  # per file" keeps its
// comment after an edit.
//
// The scan understands TOML strings (basic, literal, multi-line) and bracket nesting for
// arrays and inline tables, so a "]" or "#" inside a string never terminates the value.
func valueEnd(lines []string, start, col int) (int, string) {
	depth := 0
	quote := ""
	started := false

	for i := start; i < len(lines); i++ {
		line := lines[i]
		j := 0
		if i == start {
			j = col
		}

		for j < len(line) {
			c := line[j]

			if quote != "" {
				switch {
				case quote == `"""` || quote == `'''`:
					if strings.HasPrefix(line[j:], quote) {
						j += 3
						quote = ""
						continue
					}
					if quote == `"""` && c == '\\' {
						j += 2
						continue
					}
				case quote == `"` && c == '\\':
					j += 2
					continue
				case string(c) == quote:
					quote = ""
				}
				j++
				continue
			}

			switch c {
			case ' ', '\t':
				j++
				continue
			case '"', '\'':
				started = true
				if strings.HasPrefix(line[j:], `"""`) {
					quote = `"""`
					j += 3
					continue
				}
				if strings.HasPrefix(line[j:], `'''`) {
					quote = `'''`
					j += 3
					continue
				}
				quote = string(c)
				j++
				continue
			case '[', '{':
				started = true
				depth++
			case ']', '}':
				started = true
				depth--
			case '#':
				// A comment ends the line. Inside a multi-line array it is just skipped;
				// after a complete value it is the trailing comment we want to keep.
				if depth <= 0 {
					if i == start {
						return i, "  " + line[j:]
					}
					return i, ""
				}
				j = len(line)
				continue
			default:
				started = true
			}
			j++
		}

		if started && quote == "" && depth <= 0 {
			return i, ""
		}
	}
	return len(lines) - 1, ""
}
