package rules

import (
	"bytes"
	"encoding/json"
	"strconv"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/jsonvalue"
)

const maxRules = 20

// Spec holds a validated rule envelope. Its configuration is interpreted by Prepare.
type Spec struct {
	kind    string
	enabled bool
	config  json.RawMessage
}

// DecodeSpecs validates a preview request's rules field, including disabled
// envelopes. A nil RawMessage means the field was omitted.
func DecodeSpecs(raw json.RawMessage) ([]Spec, error) {
	if raw == nil {
		return nil, nil
	}
	base := []any{"body", "rules"}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
		problem := issue{Type: "list_type", Msg: "Input should be a valid list", Loc: base}
		if json.Valid(raw) {
			problem.Input = raw
		}
		return nil, specError([]issue{problem})
	}
	if len(entries) > maxRules {
		return nil, specError([]issue{{Type: "too_long", Loc: base, Input: raw,
			Msg: "List should have at most 20 items after validation, not " + strconv.Itoa(len(entries)),
			Ctx: map[string]any{"field_type": "List", "max_length": maxRules, "actual_length": len(entries)}}})
	}
	var issues []issue
	specs := make([]Spec, len(entries))
	for i, entry := range entries {
		trimmed := bytes.TrimSpace(entry)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			issues = append(issues, issue{
				Type:  "object_type",
				Loc:   []any{"body", "rules", i},
				Input: entry,
				Msg:   "Input should be a valid object",
			})
			continue
		}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(trimmed, &fields)
		kind, ok := jsonvalue.String(fields["type"])
		switch {
		case fields["type"] == nil:
			issues = append(issues, issue{Type: "missing", Loc: fieldLoc(i, "type"), Msg: "Field required", Input: entry})
		case !ok:
			issues = append(issues, issue{Type: "string_type", Loc: fieldLoc(i, "type"), Msg: "Input should be a valid string", Input: fields["type"]})
		case kind == "":
			issues = append(issues, issue{Type: "string_too_short", Loc: fieldLoc(i, "type"), Msg: "String should have at least 1 character",
				Input: fields["type"], Ctx: map[string]any{"min_length": 1}})
		}
		enabled := true
		if value := fields["enabled"]; value != nil {
			parsed, problem := parseStrictBool(value)
			if problem != nil {
				problem.Loc, problem.Input = fieldLoc(i, "enabled"), value
				issues = append(issues, *problem)
			} else {
				enabled = parsed
			}
		}
		config := fields["config"]
		if config != nil {
			cfgTrimmed := bytes.TrimSpace(config)
			if len(cfgTrimmed) == 0 || cfgTrimmed[0] != '{' {
				issues = append(issues, issue{Type: "object_type", Loc: fieldLoc(i, "config"), Msg: "Input should be a valid object", Input: config})
			} else {
				config = cfgTrimmed
			}
		}
		specs[i] = Spec{kind, enabled, config}
	}
	if len(issues) != 0 {
		return nil, specError(issues)
	}
	return specs, nil
}

func fieldLoc(index int, name string) []any {
	return []any{"body", "rules", index, name}
}

func specError(issues []issue) error {
	return &fault.Error{Code: fault.RequestValidation, Message: "Request validation failed", Details: map[string]any{"errors": issues}}
}
