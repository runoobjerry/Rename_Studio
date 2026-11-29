package rules

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type expectedError struct {
	Code     fault.Code     `json:"code"`
	RuleType string         `json:"rule_type"`
	Reason   string         `json:"reason"`
	Params   map[string]any `json:"params"`
	Issues   []string       `json:"issues"`
}

func TestCompatibility(t *testing.T) {
	r, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/compatibility.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID    string          `json:"id"`
		Rules json.RawMessage `json:"rules"`
		Items []string        `json:"items"`
		Dirs  []int           `json:"dirs"`
		Want  []string        `json:"want"`
		Error *expectedError  `json:"error"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.ID, func(t *testing.T) {
			items := make([]Item, len(tc.Items))
			for i, name := range tc.Items {
				items[i] = Item{Name: name, IsDirectory: slices.Contains(tc.Dirs, i)}
			}
			got, err := runChain(r, tc.Rules, items)
			if tc.Error != nil {
				if got != nil {
					t.Fatalf("failed chain exposed partial names: %q", got)
				}
				assertError(t, err, *tc.Error)
				return
			}
			if err != nil || !slices.Equal(got, tc.Want) {
				t.Fatalf("got %q, %v; want %q", got, err, tc.Want)
			}
		})
	}
}

func runChain(r *Registry, raw json.RawMessage, items []Item) ([]string, error) {
	specs, err := DecodeSpecs(raw)
	if err != nil {
		return nil, err
	}
	chain, err := r.Prepare(specs)
	if err != nil {
		return nil, err
	}
	return chain.Apply(items)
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
	issues, _ := ruleErr.Details["errors"].([]issue)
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

func TestRuleValidationLocations(t *testing.T) {
	registry, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		input string
		want  [][]any
	}{
		{`[{"type":"", "enabled":null, "config":null}]`, [][]any{{"body", "rules", 0, "type"}, {"body", "rules", 0, "enabled"}, {"body", "rules", 0, "config"}}},
		{`[{"type":"serialize", "config":{"repeat":0,"start":1e400,"private":"data"}}]`, [][]any{{"start"}, {"repeat"}, {"private"}}},
	} {
		_, err := runChain(registry, json.RawMessage(tc.input), nil)
		var ruleErr *fault.Error
		if !errors.As(err, &ruleErr) {
			t.Fatalf("input %s: got %v", tc.input, err)
		}
		var locations [][]any
		for _, problem := range ruleErr.Details["errors"].([]issue) {
			locations = append(locations, problem.Loc)
		}
		if !reflect.DeepEqual(locations, tc.want) {
			t.Fatalf("got locations %v; want %v", locations, tc.want)
		}
	}
}

func TestStrictJSONValidation(t *testing.T) {
	r, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		rules string
		want  expectedError
	}{
		{
			name:  "reject string enabled flag",
			rules: `[{"type":"delete","config":{"until_count":"no"},"enabled":"off"}]`,
			want:  expectedError{Code: fault.RequestValidation, Issues: []string{"bool_type"}},
		},
		{
			name:  "reject string integer in padding",
			rules: `[{"type":"padding","config":{"mode":"text","length":"5"}}]`,
			want:  expectedError{Code: fault.RuleConfiguration, RuleType: "padding", Issues: []string{"int_type"}},
		},
		{
			name:  "reject decimal string in insert index",
			rules: `[{"type":"insert","config":{"text":"-","position":"index","index":"02.0"}}]`,
			want:  expectedError{Code: fault.RuleConfiguration, RuleType: "insert", Issues: []string{"int_type"}},
		},
		{
			name:  "reject float in insert index",
			rules: `[{"type":"insert","config":{"text":"X","index":2.5}}]`,
			want:  expectedError{Code: fault.RuleConfiguration, RuleType: "insert", Issues: []string{"int_type"}},
		},
		{
			name:  "reject whole float in insert index",
			rules: `[{"type":"insert","config":{"text":"X","index":2.0}}]`,
			want:  expectedError{Code: fault.RuleConfiguration, RuleType: "insert", Issues: []string{"int_type"}},
		},
		{
			name:  "reject boolean in insert index",
			rules: `[{"type":"insert","config":{"text":"X","index":true}}]`,
			want:  expectedError{Code: fault.RuleConfiguration, RuleType: "insert", Issues: []string{"int_type"}},
		},
		{
			name:  "reject numeric boolean in insert from_right",
			rules: `[{"type":"insert","config":{"text":"-","position":"index","index":1,"from_right":1}}]`,
			want:  expectedError{Code: fault.RuleConfiguration, RuleType: "insert", Issues: []string{"bool_type"}},
		},
		{
			name:  "reject negative oversized integer",
			rules: `[{"type":"serialize","config":{"start":-922337203685477580888}}]`,
			want:  expectedError{Code: fault.RuleConfiguration, RuleType: "serialize", Issues: []string{"greater_than_equal"}},
		},
		{
			name:  "reject positive oversized integer",
			rules: `[{"type":"serialize","config":{"start":9223372036854775808}}]`,
			want:  expectedError{Code: fault.RuleConfiguration, RuleType: "serialize", Issues: []string{"less_than_equal"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runChain(r, json.RawMessage(tc.rules), []Item{{Name: "one.txt"}})
			if got != nil {
				t.Fatalf("expected error, got names %q", got)
			}
			assertError(t, err, tc.want)
		})
	}
}

func TestGoNativeValidationDiagnostics(t *testing.T) {
	r, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		rules string
		want  expectedError
	}{
		{
			name:  "case enum uses unified enum issue type",
			rules: `[{"type":"case","config":{"mode":"other","extra":"unpublished","another":12}}]`,
			want:  expectedError{Code: fault.RuleConfiguration, RuleType: "case", Issues: []string{"enum", "extra_forbidden", "extra_forbidden"}},
		},
		{
			name:  "non-object config uses object_type",
			rules: `[{"type":"future","enabled":false,"config":null}]`,
			want:  expectedError{Code: fault.RequestValidation, Issues: []string{"object_type"}},
		},
		{
			name:  "non-object rule envelope uses object_type",
			rules: `[null]`,
			want:  expectedError{Code: fault.RequestValidation, Issues: []string{"object_type"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runChain(r, json.RawMessage(tc.rules), nil)
			assertError(t, err, tc.want)
			var ruleErr *fault.Error
			_ = errors.As(err, &ruleErr)
			raw, marshalErr := json.Marshal(ruleErr.Details)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			body := string(raw)
			for _, forbidden := range []string{"pydantic.dev", "RuleSpec", "dictionary"} {
				if strings.Contains(body, forbidden) {
					t.Fatalf("diagnostic leaked Python/Pydantic artifact %q: %s", forbidden, body)
				}
			}
		})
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
				if kind == "integer" && minVal != nil {
					cfg := maps.Clone(minimal)
					cfg[name] = *minVal - 1
					if _, issues := compile(encode(cfg)); len(issues) != 1 || issues[0].Type != "greater_than_equal" {
						t.Fatalf("field %q below min: got %+v", name, issues)
					}
				}
				if kind == "integer" && maxVal != nil {
					cfg := maps.Clone(minimal)
					cfg[name] = *maxVal + 1
					if _, issues := compile(encode(cfg)); len(issues) != 1 || issues[0].Type != "less_than_equal" {
						t.Fatalf("field %q above max: got %+v", name, issues)
					}
				}
				if kind == "string" && maxLen > 0 {
					cfg := maps.Clone(minimal)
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
		_, err = chain.actions[0]("old.txt", itemContext{index: math.MaxInt - 1})
		assertError(t, err, expectedError{Code: fault.RuleConfiguration, RuleType: "serialize", Reason: "SERIALIZE_NUMBER_OUT_OF_RANGE",
			Params: map[string]any{"item": float64(math.MaxInt), "min": float64(-maxSequenceInteger), "max": float64(maxSequenceInteger)}})
	}
}

func TestNativeUnicode17(t *testing.T) {
	r, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		rules string
		item  string
		want  string
	}{
		{
			name:  "uppercase uses Unicode 17 mapping",
			rules: `[{"type":"case","config":{"mode":"upper"}}]`,
			item:  "ɤ ɕ Ꟍ.txt",
			want:  "Ɤ ɕ Ꟍ.txt",
		},
		{
			name:  "uncased letter under Unicode 17 does not trigger final sigma",
			rules: `[{"type":"case","config":{"mode":"lower"}}]`,
			item:  "ʕΣ.txt",
			want:  "ʕσ.txt",
		},
		{
			name:  "Unicode 17 letter participates in whole word boundary",
			rules: `[{"type":"replace","config":{"search":"x","replacement":"Y","whole_word":true}}]`,
			item:  "xꟌ.txt",
			want:  "xꟌ.txt",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runChain(r, json.RawMessage(tc.rules), []Item{{Name: tc.item}})
			if err != nil || !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("got %q, %v; want %q", got, err, []string{tc.want})
			}
		})
	}
}
