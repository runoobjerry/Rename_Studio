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

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/jsonvalue"
)

func configIssue(kind, message string, ctx map[string]any) *fault.ValidationIssue {
	return &fault.ValidationIssue{Type: kind, Msg: message, Ctx: ctx}
}

type extraPolicy uint8

const (
	ignoreExtra extraPolicy = iota
	forbidExtra
)

// objectReader decodes fields from a validated JSON object (preserving
// declaration order for forbidExtra), collecting validation issues without
// echoing raw config values.
type objectReader struct {
	extra  extraPolicy
	fields map[string]json.RawMessage
	keys   []string
	known  map[string]struct{}
	issues []fault.ValidationIssue
}

// newObjectReader requires raw to be empty or a valid JSON object {...}, as
// guaranteed by DecodeSpecs.
func newObjectReader(raw json.RawMessage, extra extraPolicy) *objectReader {
	r := &objectReader{
		extra: extra,
		known: make(map[string]struct{}),
	}
	if len(raw) == 0 {
		return r
	}
	if extra == forbidExtra {
		r.fields, r.keys = parseObjectOrdered(raw)
		return r
	}
	if err := json.Unmarshal(raw, &r.fields); err != nil {
		panic(fmt.Sprintf("rules: invalid rule config object: %v", err))
	}
	return r
}

func parseObjectOrdered(raw json.RawMessage) (map[string]json.RawMessage, []string) {
	d := json.NewDecoder(bytes.NewReader(raw))
	tok, err := d.Token()
	if err != nil {
		panic(fmt.Sprintf("rules: invalid rule config object: %v", err))
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		panic(fmt.Sprintf("rules: expected rule config object, got %T", tok))
	}
	fields := make(map[string]json.RawMessage)
	var keys []string
	for d.More() {
		keyTok, err := d.Token()
		if err != nil {
			panic(fmt.Sprintf("rules: invalid rule config key: %v", err))
		}
		name, ok := keyTok.(string)
		if !ok {
			panic(fmt.Sprintf("rules: expected string key in rule config, got %T", keyTok))
		}
		var val json.RawMessage
		if err := d.Decode(&val); err != nil {
			panic(fmt.Sprintf("rules: invalid rule config value for %q: %v", name, err))
		}
		if _, exists := fields[name]; !exists {
			keys = append(keys, name)
		}
		fields[name] = val
	}
	return fields, keys
}

func (r *objectReader) addIssue(field string, problem *fault.ValidationIssue) {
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

func readRequiredEnum[T ~string](r *objectReader, name string, options []T) T {
	raw, ok := r.lookup(name)
	if !ok {
		r.addIssue(name, configIssue("missing", "Field required", nil))
		return ""
	}
	v, problem := parseEnum(raw, options)
	r.addIssue(name, problem)
	return v
}

func readEnum[T ~string](r *objectReader, name string, fallback T, options []T) T {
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
	if !ok || jsonvalue.IsNull(raw) {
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

func (r *objectReader) finish() []fault.ValidationIssue {
	if r.extra == forbidExtra {
		for _, name := range r.keys {
			if _, ok := r.known[name]; ok {
				continue
			}
			r.addIssue(name, configIssue("extra_forbidden", "Extra inputs are not permitted", nil))
		}
	}
	if len(r.issues) == 0 {
		return nil
	}
	return r.issues
}

func parseStrictBool(raw json.RawMessage) (bool, *fault.ValidationIssue) {
	value, ok := jsonvalue.Bool(raw)
	if !ok {
		return false, configIssue("bool_type", "Input should be a valid boolean", nil)
	}
	return value, nil
}

func parseStrictInt(raw json.RawMessage, minVal, maxVal int) (int, *fault.ValidationIssue) {
	// Use the saturated value on overflow to report the rule's bound error.
	n, err := jsonvalue.Int(raw, 64)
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

func parseString(raw json.RawMessage, maxLen int) (string, *fault.ValidationIssue) {
	str, ok := jsonvalue.String(raw)
	if !ok {
		return "", configIssue("string_type", "Input should be a valid string", nil)
	}
	if maxLen > 0 && utf8.RuneCountInString(str) > maxLen {
		return "", configIssue("string_too_long", "String should have at most "+strconv.Itoa(maxLen)+" character"+plural(maxLen),
			map[string]any{"max_length": maxLen})
	}
	return str, nil
}

func parseEnum[T ~string](raw json.RawMessage, options []T) (T, *fault.ValidationIssue) {
	if len(options) == 0 {
		panic("rules: enum options must not be empty")
	}
	if str, ok := jsonvalue.String(raw); ok {
		val := T(str)
		if slices.Contains(options, val) {
			return val, nil
		}
	}
	parts := make([]string, len(options))
	for i, option := range options {
		parts[i] = "'" + string(option) + "'"
	}
	expected := parts[0]
	if last := len(parts) - 1; last > 0 {
		expected = strings.Join(parts[:last], ", ") + " or " + parts[last]
	}
	return "", configIssue("enum", "Input should be "+expected, map[string]any{"expected": expected})
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
