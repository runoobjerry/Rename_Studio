package rules_test

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/rules"
)

type expectedError struct {
	Code     fault.Code     `json:"code"`
	RuleType string         `json:"rule_type"`
	Reason   string         `json:"reason"`
	Params   map[string]any `json:"params"`
	Issues   []string       `json:"issues"`
}

func TestCompatibility(t *testing.T) {
	r, err := rules.NewRegistry()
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
			items := make([]rules.Item, len(tc.Items))
			for i, name := range tc.Items {
				items[i] = rules.Item{Name: name, IsDirectory: slices.Contains(tc.Dirs, i)}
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

func runChain(r *rules.Registry, raw json.RawMessage, items []rules.Item) ([]string, error) {
	specs, err := rules.DecodeSpecs(raw)
	if err != nil {
		return nil, err
	}
	return r.Apply(specs, items)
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

func TestRuleValidationLocations(t *testing.T) {
	registry, err := rules.NewRegistry()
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
		for _, problem := range ruleErr.Details["errors"].([]fault.ValidationIssue) {
			locations = append(locations, problem.Loc)
		}
		if !reflect.DeepEqual(locations, tc.want) {
			t.Fatalf("got locations %v; want %v", locations, tc.want)
		}
	}
}

func TestStrictJSONValidation(t *testing.T) {
	r, err := rules.NewRegistry()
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
			got, err := runChain(r, json.RawMessage(tc.rules), []rules.Item{{Name: "one.txt"}})
			if got != nil {
				t.Fatalf("expected error, got names %q", got)
			}
			assertError(t, err, tc.want)
		})
	}
}

func TestGoNativeValidationDiagnostics(t *testing.T) {
	r, err := rules.NewRegistry()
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

func TestNativeUnicode17(t *testing.T) {
	major, _, _ := strings.Cut(unicode.Version, ".")
	v, err := strconv.Atoi(major)
	if err != nil {
		t.Fatalf("parse unicode.Version %q: %v", unicode.Version, err)
	}
	if v < 17 {
		t.Skipf("requires stdlib Unicode 17+ (Go 1.27+); current unicode.Version is %s", unicode.Version)
	}
	r, err := rules.NewRegistry()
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
			got, err := runChain(r, json.RawMessage(tc.rules), []rules.Item{{Name: tc.item}})
			if err != nil || !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("got %q, %v; want %q", got, err, []string{tc.want})
			}
		})
	}
}

func TestRegistryDefinitionsImmutable(t *testing.T) {
	r, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	first := r.Definitions()
	if len(first) == 0 {
		t.Fatal("expected built-in definitions")
	}
	snapshot := make([][]byte, len(first))
	for i, def := range first {
		snapshot[i] = slices.Clone(def.ConfigSchema)
	}
	first[0].Type = "mutated"
	first[0].ConfigSchema[0] = 'X'

	second := r.Definitions()
	if len(second) != len(first) {
		t.Fatalf("got %d definitions; want %d", len(second), len(first))
	}
	if second[0].Type == "mutated" {
		t.Fatal("mutating Definitions slice affected registry state")
	}
	for i, def := range second {
		if !slices.Equal(def.ConfigSchema, snapshot[i]) {
			t.Fatalf("definition %d ConfigSchema mutated", i)
		}
	}
}

func TestSpecAccessors(t *testing.T) {
	specs, err := rules.DecodeSpecs(json.RawMessage(`[{"type":"case","enabled":true,"config":{"mode":"lower"}},{"type":"padding","enabled":false}]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 2 {
		t.Fatalf("got %d specs; want 2", len(specs))
	}
	spec := specs[0]
	if spec.Type() != "case" || !spec.Enabled() {
		t.Fatalf("unexpected spec metadata: type=%q enabled=%v", spec.Type(), spec.Enabled())
	}
	cfg := spec.Config()
	if string(cfg) != `{"mode":"lower"}` {
		t.Fatalf("got config %s; want {\"mode\":\"lower\"}", cfg)
	}
	cfg[0] = 'Y'
	if string(spec.Config()) != `{"mode":"lower"}` {
		t.Fatalf("Config mutated via returned slice: %s", spec.Config())
	}
	if specs[1].Type() != "padding" || specs[1].Enabled() || specs[1].Config() != nil {
		t.Fatalf("unexpected disabled/omitted spec: type=%q enabled=%v config=%v", specs[1].Type(), specs[1].Enabled(), specs[1].Config())
	}

	r, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`[{"type":"case"}]`, `[{"type":"case","config":{}}]`} {
		omitted, err := rules.DecodeSpecs(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		chain, err := r.Prepare(omitted)
		if err != nil {
			t.Fatal(err)
		}
		got, err := chain.Apply([]rules.Item{{Name: "hello world.txt"}})
		if err != nil || !slices.Equal(got, []string{"Hello World.txt"}) {
			t.Fatalf("%s apply: got %q, %v", raw, got, err)
		}
	}
}

func TestReplaceLastNonOverlapping(t *testing.T) {
	r, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, caseSensitive := range []bool{true, false} {
		specs, err := rules.DecodeSpecs(json.RawMessage(`[{"type":"replace","config":{"search":"aa","replacement":"x","occurrence":"last","case_sensitive":` + strconv.FormatBool(caseSensitive) + `}}]`))
		if err != nil {
			t.Fatal(err)
		}
		chain, err := r.Prepare(specs)
		if err != nil {
			t.Fatal(err)
		}
		got, err := chain.Apply([]rules.Item{{Name: "aaaaa.txt"}, {Name: "aaa.txt"}, {Name: "bb.txt"}})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, []string{"aaxa.txt", "xa.txt", "bb.txt"}) {
			t.Fatalf("case_sensitive=%v: got %q; want [aaxa.txt xa.txt bb.txt]", caseSensitive, got)
		}
	}
}

func BenchmarkChainApply(b *testing.B) {
	r, err := rules.NewRegistry()
	if err != nil {
		b.Fatal(err)
	}
	items := make([]rules.Item, 64)
	for i := range items {
		items[i] = rules.Item{
			Name:        "track_" + strconv.Itoa(i+1) + "_Alpha_Beta_γΣ.TXT",
			IsDirectory: i%10 == 0,
		}
	}
	benchmarks := []struct {
		name  string
		rules string
	}{
		{
			name:  "replace_fast_all",
			rules: `[{"type":"replace","config":{"search":"_","replacement":"-","occurrence":"all","case_sensitive":true,"whole_word":false}}]`,
		},
		{
			name:  "replace_fast_last",
			rules: `[{"type":"replace","config":{"search":"_","replacement":"-","occurrence":"last","case_sensitive":true,"whole_word":false}}]`,
		},
		{
			name:  "replace_slow_icase_word",
			rules: `[{"type":"replace","config":{"search":"alpha","replacement":"omega","occurrence":"all","case_sensitive":false,"whole_word":true}}]`,
		},
		{
			name:  "case_capitalize_words",
			rules: `[{"type":"case","config":{"mode":"capitalize_words","fragments":"Alpha,TXT"}}]`,
		},
		{
			name:  "case_lower_sigma",
			rules: `[{"type":"case","config":{"mode":"lower"}}]`,
		},
		{
			name:  "padding_digits",
			rules: `[{"type":"padding","config":{"mode":"number","length":4}}]`,
		},
		{
			name:  "multi_rule_chain",
			rules: `[{"type":"padding","config":{"mode":"number","length":3}},{"type":"replace","config":{"search":"_","replacement":" "}},{"type":"case","config":{"mode":"capitalize_words"}},{"type":"serialize","config":{"pad_length":3}}]`,
		},
	}
	for _, bm := range benchmarks {
		specs, err := rules.DecodeSpecs([]byte(bm.rules))
		if err != nil {
			b.Fatal(err)
		}
		chain, err := r.Prepare(specs)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(bm.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out, err := chain.Apply(items)
				if err != nil || len(out) != len(items) {
					b.Fatalf("apply failed: len=%d err=%v", len(out), err)
				}
			}
		})
	}
}

func FuzzDecodeSpecs(f *testing.F) {
	const maxRules = 20
	r, err := rules.NewRegistry()
	if err != nil {
		f.Fatal(err)
	}
	for _, seed := range []string{
		`[]`,
		`null`,
		`[null]`,
		`[{"type":"case"}]`,
		`[{"type":"unknown","enabled":false,"config":{}}]`,
		`[{"type":"padding","config":{"mode":"number","length":3}}]`,
		`[{"type":"serialize","config":{"reset_every":null,"pad_length":2}}]`,
		`[{"type":"","enabled":"yes","config":123}]`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		specs, err := rules.DecodeSpecs(raw)
		if err != nil {
			return
		}
		if len(specs) > maxRules {
			t.Fatalf("decoded %d specs > maxRules %d", len(specs), maxRules)
		}
		for i, s := range specs {
			if s.Type() == "" {
				t.Fatalf("spec %d has empty type", i)
			}
		}
		_, _ = r.Prepare(specs)
	})
}

func FuzzChainApply(f *testing.F) {
	r, err := rules.NewRegistry()
	if err != nil {
		f.Fatal(err)
	}
	seeds := []struct {
		rules string
		name  string
		isDir bool
	}{
		{`[{"type":"padding","config":{"mode":"number","length":4}}]`, "file12.txt", false},
		{`[{"type":"padding","config":{"mode":"text","length":6,"fill_character":"0","side":"right"}}]`, "abc.txt", false},
		{`[{"type":"replace","config":{"search":"aa","replacement":"x","occurrence":"last"}}]`, "aaaaa.txt", false},
		{`[{"type":"replace","config":{"search":"foo","replacement":"bar","case_sensitive":false,"whole_word":true}}]`, "FOO_bar.txt", false},
		{`[{"type":"remove","config":{"search":"tmp","occurrence":"first"}}]`, "tmp_tmp.log", false},
		{`[{"type":"insert","config":{"text":"_v1","position":"suffix"}}]`, "report.pdf", false},
		{`[{"type":"delete","config":{"from_mode":"delimiter","from_delimiter":"_","until_mode":"end","from_right":true}}]`, "a_b_c.txt", false},
		{`[{"type":"case","config":{"mode":"lower","extension_case":"upper"}}]`, "ΑΛΦΑ Σ.txt", false},
		{`[{"type":"case","config":{"mode":"invert","fragments":"iOS,TCP"}}]`, "İOS tcp Folder", true},
		{`[{"type":"serialize","config":{"numbering_system":"roman","start":4}}]`, "chapter.md", false},
		{`[{"type":"user_input","config":{"text":"one\r\ntwo\rthree","position":"replace"}}]`, "old.txt", false},
	}
	for _, s := range seeds {
		f.Add([]byte(s.rules), s.name, s.isDir)
	}
	f.Fuzz(func(t *testing.T, rulesRaw []byte, name string, isDir bool) {
		specs, err := rules.DecodeSpecs(rulesRaw)
		if err != nil {
			return
		}
		chain, err := r.Prepare(specs)
		if err != nil {
			return
		}
		out, err := chain.Apply([]rules.Item{{Name: name, IsDirectory: isDir}})
		if err == nil && len(out) != 1 {
			t.Fatalf("got %d outputs; want 1", len(out))
		}
	})
}

func TestPaddingIgnoreExtension(t *testing.T) {
	r, err := rules.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	items := []rules.Item{
		{Name: "track1.mp3"},
		{Name: "a.txt"},
		{Name: "dir1.v2", IsDirectory: true},
	}

	gotNumber, err := runChain(r, json.RawMessage(`[{"type":"padding","config":{"mode":"number","length":3,"ignore_extension":false}}]`), items)
	if err != nil {
		t.Fatalf("number mode with ignore_extension=false failed: %v", err)
	}
	wantNumber := []string{"track001.mp003", "a.txt", "dir001.v002"}
	if !slices.Equal(gotNumber, wantNumber) {
		t.Fatalf("number mode got %q; want %q", gotNumber, wantNumber)
	}

	gotText, err := runChain(r, json.RawMessage(`[{"type":"padding","config":{"mode":"text","length":7,"fill_character":"_","side":"left","ignore_extension":false}}]`), items)
	if err != nil {
		t.Fatalf("text mode with ignore_extension=false failed: %v", err)
	}
	wantText := []string{"track1.mp3", "__a.txt", "dir1.v2"}
	if !slices.Equal(gotText, wantText) {
		t.Fatalf("text mode got %q; want %q", gotText, wantText)
	}

	gotDefault, err := runChain(r, json.RawMessage(`[{"type":"padding","config":{"mode":"number","length":3}}]`), items)
	if err != nil {
		t.Fatalf("default padding failed: %v", err)
	}
	wantDefault := []string{"track001.mp3", "a.txt", "dir001.v002"}
	if !slices.Equal(gotDefault, wantDefault) {
		t.Fatalf("default padding got %q; want %q", gotDefault, wantDefault)
	}

	_, err = runChain(r, json.RawMessage(`[{"type":"padding","config":{"mode":"number","length":3,"ignore_extension":"no"}}]`), items)
	assertError(t, err, expectedError{
		Code:     fault.RuleConfiguration,
		RuleType: "padding",
		Issues:   []string{"bool_type"},
	})
}
