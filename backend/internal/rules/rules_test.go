package rules

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type expectedError struct {
	Code     fault.Code     `json:"code"`
	RuleType string         `json:"rule_type"`
	Reason   string         `json:"reason"`
	Params   map[string]any `json:"params"`
	Issues   []string       `json:"issues"`
}

func assertError(t *testing.T, err error, want expectedError) {
	t.Helper()
	var ruleErr *fault.Error
	if !errors.As(err, &ruleErr) {
		t.Fatalf("got error %v; want %s", err, want.Code)
	}
	var got expectedError
	got.Code = ruleErr.Code
	got.RuleType, _ = ruleErr.Details["rule_type"].(string)
	got.Reason, _ = ruleErr.Details["reason"].(string)
	if params, ok := ruleErr.Details["params"]; ok {
		data, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &got.Params); err != nil {
			t.Fatal(err)
		}
	}
	issues, _ := ruleErr.Details["errors"].([]fault.ValidationIssue)
	for _, problem := range issues {
		got.Issues = append(got.Issues, problem.Type)
		if problem.Msg == "" || problem.Loc == nil || ruleErr.Code == fault.RuleConfiguration && problem.Input != nil {
			t.Fatalf("invalid diagnostic: %+v", problem)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got error %+v; want %+v", got, want)
	}
}

func TestBuiltinSchemaMatchesConfigs(t *testing.T) {
	r, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	type schemaProperty struct {
		Type    string           `json:"type"`
		Ref     string           `json:"$ref"`
		Default json.RawMessage  `json:"default"`
		Enum    []string         `json:"enum"`
		AnyOf   []schemaProperty `json:"anyOf"`
		Min     *int             `json:"minimum"`
		Max     *int             `json:"maximum"`
		MaxLen  int              `json:"maxLength"`
	}
	for _, def := range r.Definitions() {
		t.Run(def.Type, func(t *testing.T) {
			var spec struct {
				Defs                 map[string]schemaProperty `json:"$defs"`
				Properties           map[string]schemaProperty `json:"properties"`
				Required             []string                  `json:"required"`
				AdditionalProperties *bool                     `json:"additionalProperties"`
			}
			if err := json.Unmarshal(def.ConfigSchema, &spec); err != nil {
				t.Fatal(err)
			}
			compile := r.compilers[def.Type]
			resolve := func(p schemaProperty) (kind string, enum []string, minVal, maxVal *int, maxLen int, nullable bool) {
				if p.Ref != "" {
					d := spec.Defs[strings.TrimPrefix(p.Ref, "#/$defs/")]
					return d.Type, d.Enum, d.Min, d.Max, d.MaxLen, false
				}
				if len(p.AnyOf) == 2 && p.AnyOf[1].Type == "null" {
					return p.AnyOf[0].Type, p.AnyOf[0].Enum, p.AnyOf[0].Min, p.AnyOf[0].Max, p.AnyOf[0].MaxLen, true
				}
				return p.Type, p.Enum, p.Min, p.Max, p.MaxLen, false
			}
			minimal := make(map[string]any)
			for _, req := range spec.Required {
				kind, enum, minVal, _, _, _ := resolve(spec.Properties[req])
				switch {
				case len(enum) > 0:
					minimal[req] = enum[0]
				case kind == "integer":
					minimal[req] = *minVal
				case kind == "string":
					minimal[req] = "x"
				case kind == "boolean":
					minimal[req] = false
				default:
					t.Fatalf("unexpected required field type %q for %s", kind, req)
				}
			}
			encode := func(m map[string]any) json.RawMessage {
				raw, err := json.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				return raw
			}
			if _, issues := compile(encode(minimal)); len(issues) != 0 {
				t.Fatalf("minimal required config failed: %+v", issues)
			}
			withDefaults := maps.Clone(minimal)
			for name, prop := range spec.Properties {
				if len(prop.Default) != 0 {
					var val any
					if err := json.Unmarshal(prop.Default, &val); err != nil {
						t.Fatal(err)
					}
					withDefaults[name] = val
				}
			}
			if _, issues := compile(encode(withDefaults)); len(issues) != 0 {
				t.Fatalf("defaults from builtin.json failed: %+v", issues)
			}
			minChain, err := r.Prepare([]Spec{{kind: def.Type, enabled: true, config: encode(minimal)}})
			if err != nil {
				t.Fatalf("prepare minimal failed: %v", err)
			}
			defChain, err := r.Prepare([]Spec{{kind: def.Type, enabled: true, config: encode(withDefaults)}})
			if err != nil {
				t.Fatalf("prepare defaults failed: %v", err)
			}
			sampleItems := []Item{
				{Name: "a1b.TXT"},
				{Name: "Hello World_02.md"},
				{Name: "Folder.v1", IsDirectory: true},
			}
			minOut, err := minChain.Apply(sampleItems)
			if err != nil {
				t.Fatalf("apply minimal failed: %v", err)
			}
			defOut, err := defChain.Apply(sampleItems)
			if err != nil {
				t.Fatalf("apply defaults failed: %v", err)
			}
			if !slices.Equal(minOut, defOut) {
				t.Fatalf("minimal output %q != defaults output %q", minOut, defOut)
			}
			// Verify extra-field policy matches additionalProperties.
			withExtra := maps.Clone(minimal)
			withExtra["__unknown_probe__"] = 1
			_, extraIssues := compile(encode(withExtra))
			forbidExtra := spec.AdditionalProperties != nil && !*spec.AdditionalProperties
			if forbidExtra {
				if len(extraIssues) != 1 || extraIssues[0].Type != "extra_forbidden" {
					t.Fatalf("expected extra_forbidden, got %+v", extraIssues)
				}
			} else if len(extraIssues) != 0 {
				t.Fatalf("expected unknown field to be ignored, got %+v", extraIssues)
			}
			// Verify required fields, enums, bounds, maxLength, and nullability.
			for _, req := range spec.Required {
				missing := maps.Clone(minimal)
				delete(missing, req)
				_, issues := compile(encode(missing))
				if len(issues) != 1 || issues[0].Type != "missing" || !reflect.DeepEqual(issues[0].Loc, []any{req}) {
					t.Fatalf("omitting required %q: got %+v", req, issues)
				}
			}
			for name, prop := range spec.Properties {
				kind, enum, minVal, maxVal, maxLen, nullable := resolve(prop)
				if nullable {
					cfg := maps.Clone(minimal)
					cfg[name] = nil
					if _, issues := compile(encode(cfg)); len(issues) != 0 {
						t.Fatalf("nullable field %q rejected null: %+v", name, issues)
					}
				} else {
					cfg := maps.Clone(minimal)
					cfg[name] = nil
					if _, issues := compile(encode(cfg)); len(issues) == 0 || !reflect.DeepEqual(issues[0].Loc, []any{name}) {
						t.Fatalf("non-nullable field %q accepted null or wrong loc: %+v", name, issues)
					}
				}
				for _, opt := range enum {
					cfg := maps.Clone(minimal)
					cfg[name] = opt
					if _, issues := compile(encode(cfg)); len(issues) != 0 {
						t.Fatalf("enum %q=%q rejected: %+v", name, opt, issues)
					}
				}
				if len(enum) > 0 {
					cfg := maps.Clone(minimal)
					cfg[name] = "__invalid_enum__"
					if _, issues := compile(encode(cfg)); len(issues) != 1 || issues[0].Type != "enum" {
						t.Fatalf("field %q invalid enum: got %+v", name, issues)
					}
				}
				if kind == "integer" && minVal != nil {
					cfg := maps.Clone(minimal)
					cfg[name] = *minVal
					if _, issues := compile(encode(cfg)); len(issues) != 0 {
						t.Fatalf("field %q at min %d rejected: %+v", name, *minVal, issues)
					}
					cfg[name] = *minVal - 1
					if _, issues := compile(encode(cfg)); len(issues) != 1 || issues[0].Type != "greater_than_equal" {
						t.Fatalf("field %q below min: got %+v", name, issues)
					}
				}
				if kind == "integer" && maxVal != nil {
					cfg := maps.Clone(minimal)
					cfg[name] = *maxVal
					if _, issues := compile(encode(cfg)); len(issues) != 0 {
						t.Fatalf("field %q at max %d rejected: %+v", name, *maxVal, issues)
					}
					cfg[name] = *maxVal + 1
					if _, issues := compile(encode(cfg)); len(issues) != 1 || issues[0].Type != "less_than_equal" {
						t.Fatalf("field %q above max: got %+v", name, issues)
					}
				}
				if kind == "string" && maxLen > 0 {
					cfg := maps.Clone(minimal)
					cfg[name] = strings.Repeat("猫", maxLen)
					if _, issues := compile(encode(cfg)); len(issues) != 0 {
						t.Fatalf("field %q at maxLength %d rejected: %+v", name, maxLen, issues)
					}
					cfg[name] = strings.Repeat("猫", maxLen+1)
					if _, issues := compile(encode(cfg)); len(issues) != 1 || issues[0].Type != "string_too_long" {
						t.Fatalf("field %q above maxLength: got %+v", name, issues)
					}
				}
			}
		})
	}
}

func TestSerializationChecksBoundBeforeMultiplication(t *testing.T) {
	r, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"99999999", "-99999999"} {
		specs, err := DecodeSpecs([]byte(`[{"type":"serialize","config":{"step":` + step + `}}]`))
		if err != nil {
			t.Fatal(err)
		}
		chain, err := r.Prepare(specs)
		if err != nil {
			t.Fatal(err)
		}
		// Use a large index without allocating millions of dummy filenames.
		_, err = chain.applyAt(math.MaxInt-1, Item{Name: "old.txt"})
		assertError(t, err, expectedError{Code: fault.RuleConfiguration, RuleType: "serialize", Reason: "SERIALIZE_NUMBER_OUT_OF_RANGE",
			Params: map[string]any{"item": float64(math.MaxInt), "min": float64(-maxSequenceInteger), "max": float64(maxSequenceInteger)}})
	}
}

func TestObjectReaderSinglePassEdgeCases(t *testing.T) {
	r, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("duplicate known key uses last value", func(t *testing.T) {
		specs, err := DecodeSpecs(json.RawMessage(`[{"type":"case","config":{"mode":"lower","mode":"upper"}}]`))
		if err != nil {
			t.Fatal(err)
		}
		chain, err := r.Prepare(specs)
		if err != nil {
			t.Fatal(err)
		}
		got, err := chain.Apply([]Item{{Name: "Abc.txt"}})
		if err != nil || !slices.Equal(got, []string{"ABC.txt"}) {
			t.Fatalf("got %q, %v; want [ABC.txt]", got, err)
		}
	})

	t.Run("duplicate extra keys preserve first-seen unique order", func(t *testing.T) {
		specs, err := DecodeSpecs(json.RawMessage(`[{"type":"case","config":{"extra1":1,"mode":"lower","extra2":2,"extra1":3}}]`))
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.Prepare(specs)
		assertError(t, err, expectedError{
			Code:     fault.RuleConfiguration,
			RuleType: "case",
			Issues:   []string{"extra_forbidden", "extra_forbidden"},
		})
		var ruleErr *fault.Error
		_ = errors.As(err, &ruleErr)
		var locations [][]any
		for _, problem := range ruleErr.Details["errors"].([]fault.ValidationIssue) {
			locations = append(locations, problem.Loc)
		}
		wantLocs := [][]any{{"extra1"}, {"extra2"}}
		if !reflect.DeepEqual(locations, wantLocs) {
			t.Fatalf("got locations %v; want %v", locations, wantLocs)
		}
	})

	for _, tc := range []struct {
		name  string
		rules string
	}{
		{name: "non-object config string", rules: `[{"type":"padding","config":"invalid"}]`},
		{name: "non-object config array", rules: `[{"type":"serialize","config":[]}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeSpecs(json.RawMessage(tc.rules))
			assertError(t, err, expectedError{
				Code:   fault.RequestValidation,
				Issues: []string{"object_type"},
			})
		})
	}
}

func TestUnicodeDataConsistency(t *testing.T) {
	fullUpperString := func(ch rune) string {
		if expanded, ok := fullUpper[ch]; ok {
			return expanded
		}
		return string(unicode.ToUpper(ch))
	}
	for ch, upper := range fullUpper {
		if upper == "" || !utf8.ValidString(upper) || utf8.RuneCountInString(upper) <= 1 {
			t.Fatalf("fullUpper[%#x] = %q must be valid multi-rune string", ch, upper)
		}
		if upper == string(unicode.ToUpper(ch)) {
			t.Fatalf("fullUpper[%#x] = %q duplicates unicode.ToUpper", ch, upper)
		}
	}
	for ch, canonical := range extraMatchCase {
		if ch == canonical {
			t.Fatalf("extraMatchCase[%#x] maps to itself", ch)
		}
		if canonical >= ch {
			t.Fatalf("extraMatchCase[%#x] = %#x is not mapped to lowest member", ch, canonical)
		}
		if unicode.ToLower(ch) != ch {
			t.Fatalf("extraMatchCase key %#x is not already lowercase (ToLower=%#x)", ch, unicode.ToLower(ch))
		}
		if unicode.ToLower(canonical) != canonical {
			t.Fatalf("extraMatchCase value %#x is not already lowercase (ToLower=%#x)", canonical, unicode.ToLower(canonical))
		}
		if _, chained := extraMatchCase[canonical]; chained {
			t.Fatalf("extraMatchCase[%#x] = %#x chains to another key", ch, canonical)
		}
		if got := matchCase(ch); got != canonical {
			t.Fatalf("matchCase(%#x) = %#x; want %#x", ch, got, canonical)
		}
		if got := matchCase(canonical); got != canonical {
			t.Fatalf("matchCase(%#x) = %#x; want %#x", canonical, got, canonical)
		}
		if fullUpperString(ch) != fullUpperString(canonical) {
			t.Fatalf("fullUpper mismatch for %#x (%q) and %#x (%q)", ch, fullUpperString(ch), canonical, fullUpperString(canonical))
		}
	}
}

func TestNewRegistryWithValidation(t *testing.T) {
	noop := func(json.RawMessage) (action, []fault.ValidationIssue) {
		return func(name string, _ itemContext) (string, error) {
			return name, nil
		}, nil
	}

	if _, err := newRegistryWith([]descriptor{{
		Definition: Definition{Type: ""},
		compile:    noop,
	}}); err == nil {
		t.Fatal("expected error for empty rule type")
	}

	if _, err := newRegistryWith([]descriptor{
		{Definition: Definition{Type: "dup"}, compile: noop},
		{Definition: Definition{Type: "dup"}, compile: noop},
	}); err == nil {
		t.Fatal("expected error for duplicate rule type")
	}

	if _, err := newRegistryWith([]descriptor{{
		Definition: Definition{Type: "nil_compiler"},
		compile:    nil,
	}}); err == nil {
		t.Fatal("expected error for nil compiler")
	}

	reg, err := newRegistryWith([]descriptor{
		{Definition: Definition{Type: "zeta", ConfigSchema: json.RawMessage(`{"type":"object"}`)}, compile: noop},
		{Definition: Definition{Type: "alpha"}, compile: func(json.RawMessage) (action, []fault.ValidationIssue) {
			return func(name string, _ itemContext) (string, error) {
				return "custom-" + name, nil
			}, nil
		}},
		{Definition: Definition{Type: "mu"}, compile: noop},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	defs := reg.Definitions()
	if len(defs) != 3 || defs[0].Type != "zeta" || defs[1].Type != "alpha" || defs[2].Type != "mu" {
		t.Fatalf("unexpected registration order: %+v", defs)
	}
	if string(defs[0].ConfigSchema) != `{"type":"object"}` {
		t.Fatalf("ConfigSchema mismatch: %s", defs[0].ConfigSchema)
	}

	got, err := reg.Apply([]Spec{{kind: "alpha", enabled: true}}, []Item{{Name: "one.txt"}})
	if err != nil || !slices.Equal(got, []string{"custom-one.txt"}) {
		t.Fatalf("Apply failed: got %q, %v", got, err)
	}
}
