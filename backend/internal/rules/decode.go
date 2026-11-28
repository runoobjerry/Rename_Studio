package rules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type issue struct {
	Type  string          `json:"type"`
	Loc   []any           `json:"loc"`
	Msg   string          `json:"msg"`
	Ctx   map[string]any  `json:"ctx,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
}

func configIssue(kind, message string, ctx map[string]any) *issue {
	return &issue{Type: kind, Msg: message, Ctx: ctx}
}

// objectReader decodes fields from a validated JSON object in declaration order,
// collecting all validation issues without echoing raw config values.
type objectReader struct {
	raw    json.RawMessage
	fields map[string]json.RawMessage
	known  map[string]struct{}
	issues []issue
}

func newObjectReader(raw json.RawMessage) *objectReader {
	r := &objectReader{
		raw:   raw,
		known: make(map[string]struct{}),
	}
	if len(raw) != 0 {
		_ = json.Unmarshal(raw, &r.fields) // DecodeSpecs established that this is an object.
	}
	return r
}

func (r *objectReader) addIssue(field string, problem *issue) {
	if problem == nil {
		return
	}
	problem.Loc = []any{field}
	r.issues = append(r.issues, *problem)
}

func (r *objectReader) lookup(name string) (json.RawMessage, bool) {
	r.known[name] = struct{}{}
	v, ok := r.fields[name]
	return v, ok
}

func (r *objectReader) requiredEnum(name string, options []string) string {
	raw, ok := r.lookup(name)
	if !ok {
		r.addIssue(name, configIssue("missing", "Field required", nil))
		return ""
	}
	v, problem := parseEnum(raw, options)
	r.addIssue(name, problem)
	return v
}

func (r *objectReader) enum(name, fallback string, options []string) string {
	raw, ok := r.lookup(name)
	if !ok {
		return fallback
	}
	v, problem := parseEnum(raw, options)
	r.addIssue(name, problem)
	return v
}

func (r *objectReader) requiredString(name string, maxLen int) string {
	raw, ok := r.lookup(name)
	if !ok {
		r.addIssue(name, configIssue("missing", "Field required", nil))
		return ""
	}
	v, problem := parseString(raw, maxLen)
	r.addIssue(name, problem)
	return v
}

func (r *objectReader) text(name, fallback string, maxLen int) string {
	raw, ok := r.lookup(name)
	if !ok {
		return fallback
	}
	v, problem := parseString(raw, maxLen)
	r.addIssue(name, problem)
	return v
}

func (r *objectReader) requiredInt(name string, minVal, maxVal int) int {
	raw, ok := r.lookup(name)
	if !ok {
		r.addIssue(name, configIssue("missing", "Field required", nil))
		return 0
	}
	v, problem := parseStrictInt(raw, minVal, maxVal)
	r.addIssue(name, problem)
	return v
}

func (r *objectReader) integer(name string, fallback, minVal, maxVal int) int {
	raw, ok := r.lookup(name)
	if !ok {
		return fallback
	}
	v, problem := parseStrictInt(raw, minVal, maxVal)
	r.addIssue(name, problem)
	return v
}

// nullableInt returns nil when the field is omitted or explicitly null.
func (r *objectReader) nullableInt(name string, minVal, maxVal int) *int {
	raw, ok := r.lookup(name)
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	v, problem := parseStrictInt(raw, minVal, maxVal)
	if problem != nil {
		r.addIssue(name, problem)
		return nil
	}
	return &v
}

func (r *objectReader) flag(name string, fallback bool) bool {
	raw, ok := r.lookup(name)
	if !ok {
		return fallback
	}
	v, problem := parseStrictBool(raw)
	r.addIssue(name, problem)
	return v
}

func (r *objectReader) forbidExtra() {
	if len(r.raw) == 0 {
		return
	}
	for _, name := range objectKeys(r.raw) {
		if _, ok := r.known[name]; ok {
			continue
		}
		r.addIssue(name, configIssue("extra_forbidden", "Extra inputs are not permitted", nil))
	}
}

func parseStrictBool(raw json.RawMessage) (bool, *issue) {
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, configIssue("bool_type", "Input should be a valid boolean", nil)
	}
}

func parseStrictInt(raw json.RawMessage, minVal, maxVal int) (int, *issue) {
	trimmed := bytes.TrimSpace(raw)
	if !isJSONInteger(trimmed) {
		return 0, configIssue("int_type", "Input should be a valid integer", nil)
	}
	// ParseInt saturates to MinInt64/MaxInt64 with ErrRange on overflow.
	// All rule bounds fit inside int64, so oversized integers report the exact bound error.
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, configIssue("int_type", "Input should be a valid integer", nil)
	}
	if n < int64(minVal) {
		return 0, configIssue("greater_than_equal", fmt.Sprintf("Input should be greater than or equal to %d", minVal), map[string]any{"ge": minVal})
	}
	if n > int64(maxVal) {
		return 0, configIssue("less_than_equal", fmt.Sprintf("Input should be less than or equal to %d", maxVal), map[string]any{"le": maxVal})
	}
	return int(n), nil
}

func isJSONInteger(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	if raw[0] == '-' {
		raw = raw[1:]
		if len(raw) == 0 {
			return false
		}
	}
	for _, b := range raw {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}

func parseString(raw json.RawMessage, maxLen int) (string, *issue) {
	str, ok := jsonString(raw)
	if !ok {
		return "", configIssue("string_type", "Input should be a valid string", nil)
	}
	if maxLen > 0 && utf8.RuneCountInString(str) > maxLen {
		return "", configIssue("string_too_long", "String should have at most "+strconv.Itoa(maxLen)+" character"+plural(maxLen),
			map[string]any{"max_length": maxLen})
	}
	return str, nil
}

func parseEnum(raw json.RawMessage, options []string) (string, *issue) {
	str, ok := jsonString(raw)
	if ok && slices.Contains(options, str) {
		return str, nil
	}
	parts := make([]string, len(options))
	for i, option := range options {
		parts[i] = "'" + option + "'"
	}
	expected := parts[0]
	if last := len(parts) - 1; last > 0 {
		expected = strings.Join(parts[:last], ", ") + " or " + parts[last]
	}
	return "", configIssue("enum", "Input should be "+expected, map[string]any{"expected": expected})
}

func jsonString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// objectKeys keeps JSON object key order for extra-field diagnostics.
func objectKeys(raw json.RawMessage) []string {
	d := json.NewDecoder(bytes.NewReader(raw))
	if _, err := d.Token(); err != nil {
		return nil
	}
	var keys []string
	seen := make(map[string]struct{})
	for d.More() {
		key, err := d.Token()
		if err != nil {
			break
		}
		name, ok := key.(string)
		if !ok {
			break
		}
		if _, dup := seen[name]; !dup {
			keys = append(keys, name)
			seen[name] = struct{}{}
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			break
		}
	}
	return keys
}
