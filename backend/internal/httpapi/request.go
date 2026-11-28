package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

// Validation issues contain public diagnostics only. In particular, private
// storage and settings bodies cannot enter the response through input or ctx.
type validationIssue struct {
	Type string `json:"type"`
	Loc  []any  `json:"loc"`
	Msg  string `json:"msg"`
}

func invalidBody(kind, message string, location ...any) error {
	return validationFailure([]validationIssue{{
		Type: kind,
		Loc:  append([]any{"body"}, location...),
		Msg:  message,
	}})
}

func validationFailure(issues []validationIssue) error {
	return &fault.Error{
		Code:    fault.RequestValidation,
		Message: "Request validation failed",
		Details: map[string]any{"errors": issues},
	}
}

// Keep the original field bytes so each DTO can distinguish absence, null,
// and an empty value, and decide which unknown fields it accepts.
func readObject(r io.Reader) (map[string]json.RawMessage, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, invalidBody("missing", "Field required")
	}
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	err = decoder.Decode(&fields)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, invalidBody("json_invalid", "JSON decode error", utf8.RuneCount(raw))
	}
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return nil, invalidBody("json_invalid", "JSON decode error", utf8.RuneCount(raw[:syntax.Offset-1]))
	}
	if extra := bytes.TrimLeft(raw[decoder.InputOffset():], " \t\r\n"); len(extra) != 0 {
		return nil, invalidBody("json_invalid", "JSON decode error", utf8.RuneCount(raw[:len(raw)-len(extra)]))
	}
	if err != nil {
		return nil, invalidBody("model_attributes_type", "Input should be a valid dictionary or object to extract fields from")
	}
	if fields == nil {
		return nil, invalidBody("missing", "Field required")
	}
	return fields, nil
}

// objectDecoder validates fields on a JSON object and collects public validation
// issues along a shared location prefix without echoing raw input values.
type objectDecoder struct {
	fields map[string]json.RawMessage
	prefix []any
	known  map[string]bool
	issues *[]validationIssue
}

func newBodyDecoder(r io.Reader) (*objectDecoder, error) {
	fields, err := readObject(r)
	if err != nil {
		return nil, err
	}
	issues := []validationIssue{}
	return &objectDecoder{
		fields: fields,
		prefix: []any{"body"},
		known:  make(map[string]bool),
		issues: &issues,
	}, nil
}

func (d *objectDecoder) subObject(raw json.RawMessage, loc ...any) (*objectDecoder, bool) {
	fields, ok := decodeObjectMap[json.RawMessage](raw)
	if !ok {
		d.addIssue("model_attributes_type", "Input should be a valid dictionary or object to extract fields from", loc...)
		return nil, false
	}
	return &objectDecoder{
		fields: fields,
		prefix: d.loc(loc...),
		known:  make(map[string]bool),
		issues: d.issues,
	}, true
}

func (d *objectDecoder) loc(extra ...any) []any {
	out := make([]any, 0, len(d.prefix)+len(extra))
	out = append(out, d.prefix...)
	out = append(out, extra...)
	return out
}

func (d *objectDecoder) lookup(name string) (json.RawMessage, bool) {
	d.known[name] = true
	raw, ok := d.fields[name]
	return raw, ok
}

func (d *objectDecoder) addIssue(kind, message string, extraLoc ...any) {
	*d.issues = append(*d.issues, validationIssue{
		Type: kind,
		Loc:  d.loc(extraLoc...),
		Msg:  message,
	})
}

func (d *objectDecoder) err() error {
	if len(*d.issues) == 0 {
		return nil
	}
	return validationFailure(*d.issues)
}

func (d *objectDecoder) forbidExtra() {
	var extras []string
	for k := range d.fields {
		if !d.known[k] {
			extras = append(extras, k)
		}
	}
	if len(extras) == 0 {
		return
	}
	slices.Sort(extras)
	for _, k := range extras {
		d.addIssue("extra_forbidden", "Extra inputs are not permitted", k)
	}
}

func (d *objectDecoder) requiredString(name string, minLen, maxLen int) (string, bool) {
	raw, ok := d.lookup(name)
	if !ok {
		d.addIssue("missing", "Field required", name)
		return "", false
	}
	return d.parseBoundedString(raw, minLen, maxLen, name)
}

func (d *objectDecoder) optionalString(name string, minLen, maxLen int) (string, bool) {
	raw, ok := d.lookup(name)
	if !ok {
		return "", false
	}
	return d.parseBoundedString(raw, minLen, maxLen, name)
}

func (d *objectDecoder) optionalNullableString(name string, minLen, maxLen int) (*string, bool) {
	raw, ok := d.lookup(name)
	if !ok || isJSONNull(raw) {
		return nil, true
	}
	s, valid := d.parseBoundedString(raw, minLen, maxLen, name)
	if !valid {
		return nil, false
	}
	return &s, true
}

func (d *objectDecoder) optionalNullableClientSecret(name string) (*string, bool) {
	raw, ok := d.lookup(name)
	if !ok || isJSONNull(raw) {
		return nil, true
	}
	s, valid := d.parseBoundedString(raw, 1, storage.MaxClientSecretRunes, name)
	if !valid {
		return nil, false
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		d.addIssue("value_error", "OAuth client secret cannot be blank", name)
		return nil, false
	}
	return &trimmed, true
}

func (d *objectDecoder) optionalEnum(name string, valid func(string) bool, message string) (string, bool) {
	raw, ok := d.lookup(name)
	if !ok {
		return "", false
	}
	s, isStr := decodeString(raw)
	if !isStr || !valid(s) {
		d.addIssue("enum", message, name)
		return "", false
	}
	return s, true
}

func (d *objectDecoder) optionalBool(name string) (bool, bool) {
	raw, ok := d.lookup(name)
	if !ok {
		return false, false
	}
	b, valid := decodeStrictBool(raw)
	if !valid {
		d.addIssue("bool_type", "Input should be a valid boolean", name)
		return false, false
	}
	return b, true
}

func (d *objectDecoder) requiredMap(name string) (map[string]any, bool) {
	raw, ok := d.lookup(name)
	if !ok {
		d.addIssue("missing", "Field required", name)
		return nil, false
	}
	m, valid := decodeObjectMap[any](raw)
	if !valid {
		d.addIssue("dict_type", "Input should be a valid dictionary", name)
		return nil, false
	}
	return m, true
}

func (d *objectDecoder) optionalNullableMap(name string) (map[string]any, bool) {
	raw, ok := d.lookup(name)
	if !ok || isJSONNull(raw) {
		return nil, true
	}
	m, valid := decodeObjectMap[any](raw)
	if !valid {
		d.addIssue("dict_type", "Input should be a valid dictionary", name)
		return nil, false
	}
	return m, true
}

func (d *objectDecoder) optionalRawMap(name string) (map[string]json.RawMessage, bool) {
	raw, ok := d.lookup(name)
	if !ok {
		return nil, false
	}
	m, valid := decodeObjectMap[json.RawMessage](raw)
	if !valid {
		d.addIssue("dict_type", "Input should be a valid dictionary", name)
		return nil, false
	}
	return m, true
}

// requiredLocation decodes a strict StorageLocation object at field name.
// Structural/type failures are recorded as validation issues; path traversal
// errors return an application fault directly to match the API contract.
func (d *objectDecoder) requiredLocation(name string) (storage.Location, bool, error) {
	raw, ok := d.lookup(name)
	if !ok {
		d.addIssue("missing", "Field required", name)
		return storage.Location{}, false, nil
	}
	return d.decodeLocation(raw, name)
}

func (d *objectDecoder) decodeLocation(raw json.RawMessage, loc ...any) (storage.Location, bool, error) {
	sub, ok := d.subObject(raw, loc...)
	if !ok {
		return storage.Location{}, false, nil
	}
	rawKind, exists := sub.lookup("kind")
	if !exists {
		sub.addIssue("missing", "Field required", "kind")
		return storage.Location{}, false, nil
	}
	kind, isStr := decodeString(rawKind)
	if !isStr {
		sub.addIssue("union_tag_invalid", "Input tag should be 'root', 'id' or 'path'", "kind")
		return storage.Location{}, false, nil
	}

	beforeIssues := len(*d.issues)
	switch kind {
	case storage.LocationRoot:
		sub.forbidExtra()
		if len(*d.issues) > beforeIssues {
			return storage.Location{}, false, nil
		}
		return storage.RootLocation(), true, nil
	case storage.LocationID:
		val, valid := sub.requiredString("value", 1, 0)
		sub.forbidExtra()
		if !valid || len(*d.issues) > beforeIssues {
			return storage.Location{}, false, nil
		}
		return storage.IDLocation(val), true, nil
	case storage.LocationPath:
		val, valid := sub.requiredString("value", 0, 0)
		var normalized string
		if valid {
			var err error
			normalized, err = storage.NormalizeStoragePath(val)
			if err != nil {
				return storage.Location{}, false, err
			}
		}
		sub.forbidExtra()
		if !valid || len(*d.issues) > beforeIssues {
			return storage.Location{}, false, nil
		}
		return storage.PathLocation(normalized), true, nil
	default:
		sub.addIssue("union_tag_invalid", "Input tag should be 'root', 'id' or 'path'", "kind")
		return storage.Location{}, false, nil
	}
}

func (d *objectDecoder) parseBoundedString(raw json.RawMessage, minLen, maxLen int, loc ...any) (string, bool) {
	s, ok := decodeString(raw)
	if !ok {
		d.addIssue("string_type", "Input should be a valid string", loc...)
		return "", false
	}
	n := utf8.RuneCountInString(s)
	if minLen > 0 && n < minLen {
		d.addIssue("string_too_short", fmt.Sprintf("String should have at least %d %s", minLen, charUnit(minLen)), loc...)
		return "", false
	}
	if maxLen > 0 && n > maxLen {
		d.addIssue("string_too_long", fmt.Sprintf("String should have at most %d %s", maxLen, charUnit(maxLen)), loc...)
		return "", false
	}
	return s, true
}

func charUnit(n int) string {
	if n == 1 {
		return "character"
	}
	return "characters"
}

func decodeObjectMap[V any](raw json.RawMessage) (map[string]V, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var m map[string]V
	if err := json.Unmarshal(trimmed, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

func decodeString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	return s, true
}

func decodeStrictBool(raw json.RawMessage) (bool, bool) {
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// The execution contract ignores extra properties and requires a nonempty
// string. Its handler will be registered when batch execution is available.
type executeRequest struct {
	PreviewID string
}

func readExecuteRequest(r io.Reader) (executeRequest, error) {
	d, err := newBodyDecoder(r)
	if err != nil {
		return executeRequest{}, err
	}
	id, _ := d.requiredString("preview_id", 1, 0)
	if err := d.err(); err != nil {
		return executeRequest{}, err
	}
	return executeRequest{PreviewID: id}, nil
}
