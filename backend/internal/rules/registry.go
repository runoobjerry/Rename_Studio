// Package rules validates and applies filename rules without accessing storage.
package rules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

// Definition describes a rename rule and its JSON Schema.
type Definition struct {
	Type         string          `json:"type"`
	ConfigSchema json.RawMessage `json:"config_schema"`
}

type ruleCompiler func(json.RawMessage) (action, []fault.ValidationIssue)

// descriptor binds a rule Definition to its compiler implementation.
type descriptor struct {
	Definition Definition
	compile    ruleCompiler
}

// Registry is assembled before serving requests and is immutable afterwards.
type Registry struct {
	definitions []Definition
	compilers   map[string]ruleCompiler
}

// newRegistryWith validates and registers rule descriptors in registration order.
func newRegistryWith(descriptors []descriptor) (*Registry, error) {
	r := &Registry{
		definitions: make([]Definition, 0, len(descriptors)),
		compilers:   make(map[string]ruleCompiler, len(descriptors)),
	}
	for _, d := range descriptors {
		if d.Definition.Type == "" {
			return nil, errors.New("missing rule type")
		}
		if _, exists := r.compilers[d.Definition.Type]; exists {
			return nil, fmt.Errorf("duplicate rule type %q", d.Definition.Type)
		}
		if d.compile == nil {
			return nil, fmt.Errorf("rule %q missing compiler", d.Definition.Type)
		}
		r.definitions = append(r.definitions, d.Definition)
		r.compilers[d.Definition.Type] = d.compile
	}
	return r, nil
}

// Definitions returns a deep copy of all registered rule definitions.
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

// Apply validates enabled rules once and applies them to items in order.
func (r *Registry) Apply(specs []Spec, items []Item) ([]string, error) {
	chain, err := r.Prepare(specs)
	if err != nil {
		return nil, err
	}
	return chain.Apply(items)
}

// Item identifies a file or directory name passed to Chain.Apply.
type Item struct {
	Name        string
	IsDirectory bool
}

type itemContext struct {
	index     int
	directory bool
}

type action func(string, itemContext) (string, error)

// Chain is a validated sequence of rename actions ready to apply to items.
type Chain struct{ actions []action }

func (c Chain) applyAt(index int, item Item) (string, error) {
	name := item.Name
	context := itemContext{index: index, directory: item.IsDirectory}
	for _, apply := range c.actions {
		var err error
		name, err = apply(name, context)
		if err != nil {
			return "", err
		}
	}
	return name, nil
}

// Apply calculates names in the input order. A failed rule aborts the batch.
func (c Chain) Apply(items []Item) ([]string, error) {
	names := make([]string, len(items))
	for i, item := range items {
		name, err := c.applyAt(i, item)
		if err != nil {
			return nil, err
		}
		names[i] = name
	}
	return names, nil
}
