// Package rules validates and applies filename rules without accessing storage.
package rules

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

//go:embed builtin.json
var builtin []byte

type Definition struct {
	Type         string          `json:"type"`
	ConfigSchema json.RawMessage `json:"config_schema"`
}

type ruleCompiler func(json.RawMessage) (action, []issue)

// Registry is assembled before serving requests and is immutable afterwards.
type Registry struct {
	definitions []Definition
	compilers   map[string]ruleCompiler
}

func NewRegistry() (*Registry, error) {
	implementations := map[string]ruleCompiler{
		"padding":    compilePadding,
		"replace":    compileReplace,
		"remove":     compileRemove,
		"insert":     compileInsert,
		"delete":     compileDelete,
		"case":       compileCase,
		"serialize":  compileSerialize,
		"user_input": compileUserInput,
	}
	r := &Registry{compilers: make(map[string]ruleCompiler, len(implementations))}
	if err := json.Unmarshal(builtin, &r.definitions); err != nil {
		return nil, err
	}
	for _, d := range r.definitions {
		compile, ok := implementations[d.Type]
		if !ok {
			return nil, fmt.Errorf("missing or duplicate rule implementation for %q", d.Type)
		}
		r.compilers[d.Type] = compile
		delete(implementations, d.Type)
	}
	if len(implementations) != 0 {
		return nil, fmt.Errorf("missing rule definitions for %d implementations", len(implementations))
	}
	return r, nil
}

func (r *Registry) Definitions() []Definition {
	definitions := slices.Clone(r.definitions)
	for i := range definitions {
		definitions[i].ConfigSchema = bytes.Clone(definitions[i].ConfigSchema)
	}
	return definitions
}

// Prepare validates enabled rules once. The resulting chain can be reused.
func (r *Registry) Prepare(specs []Spec) (Chain, error) {
	var chain Chain
	for _, spec := range specs {
		if !spec.enabled {
			continue
		}
		compile, ok := r.compilers[spec.kind]
		if !ok {
			return Chain{}, &fault.Error{Code: fault.RuleConfiguration, Message: "Unknown rename rule", Details: map[string]any{"rule_type": spec.kind}}
		}
		act, issues := compile(spec.config)
		if len(issues) != 0 {
			return Chain{}, &fault.Error{Code: fault.RuleConfiguration, Message: "Invalid rule configuration",
				Details: map[string]any{"rule_type": spec.kind, "errors": issues}}
		}
		chain.actions = append(chain.actions, act)
	}
	return chain, nil
}

type Item struct {
	Name        string
	IsDirectory bool
}

type itemContext struct {
	index     int
	directory bool
}

type action func(string, itemContext) (string, error)

type Chain struct{ actions []action }

// Apply calculates names in the input order. A failed rule aborts the batch.
func (c Chain) Apply(items []Item) ([]string, error) {
	names := make([]string, len(items))
	for i, item := range items {
		name := item.Name
		context := itemContext{index: i, directory: item.IsDirectory}
		for _, apply := range c.actions {
			var err error
			name, err = apply(name, context)
			if err != nil {
				return nil, err
			}
		}
		names[i] = name
	}
	return names, nil
}
