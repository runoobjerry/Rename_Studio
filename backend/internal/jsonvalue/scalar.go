// Package jsonvalue decodes individual JSON values for request and rule validation.
package jsonvalue

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// String decodes a JSON string, including an empty string.
func String(raw json.RawMessage) (string, bool) {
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

// Bool decodes a JSON boolean.
func Bool(raw json.RawMessage) (bool, bool) {
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

// IsNull reports whether raw contains an explicit JSON null.
func IsNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// Int parses an integer from a JSON value. It returns the saturated value and
// a range error on overflow, following strconv.ParseInt.
func Int(raw json.RawMessage, bitSize int) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	digits := bytes.TrimPrefix(trimmed, []byte("-"))
	if len(digits) == 0 {
		return 0, strconv.ErrSyntax
	}
	for _, digit := range digits {
		if digit < '0' || digit > '9' {
			return 0, strconv.ErrSyntax
		}
	}
	return strconv.ParseInt(string(trimmed), 10, bitSize)
}
