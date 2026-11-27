package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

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

// Validation issues contain public diagnostics only. In particular, private
// storage and settings bodies cannot enter the response through input or ctx.
type validationIssue struct {
	Type string `json:"type"`
	Loc  []any  `json:"loc"`
	Msg  string `json:"msg"`
}

func invalidBody(kind, message string, location ...any) error {
	issue := validationIssue{kind, append([]any{"body"}, location...), message}
	return &fault.Error{Code: fault.RequestValidation, Message: "Request validation failed",
		Details: map[string]any{"errors": []validationIssue{issue}}}
}

// The execution contract ignores extra properties and requires a nonempty
// string. Its handler will be registered when batch execution is available.
type executeRequest struct {
	PreviewID string
}

func readExecuteRequest(r io.Reader) (executeRequest, error) {
	fields, err := readObject(r)
	if err != nil {
		return executeRequest{}, err
	}
	raw, ok := fields["preview_id"]
	if !ok {
		return executeRequest{}, invalidBody("missing", "Field required", "preview_id")
	}
	var id *string
	if err := json.Unmarshal(raw, &id); err != nil || id == nil {
		return executeRequest{}, invalidBody("string_type", "Input should be a valid string", "preview_id")
	}
	if *id == "" {
		return executeRequest{}, invalidBody("string_too_short", "String should have at least 1 character", "preview_id")
	}
	return executeRequest{PreviewID: *id}, nil
}
