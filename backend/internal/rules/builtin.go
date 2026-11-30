package rules

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed builtin.json
var builtin []byte

var builtinCompilers = map[string]ruleCompiler{
	"padding":    compilePadding,
	"replace":    compileReplace,
	"remove":     compileRemove,
	"insert":     compileInsert,
	"delete":     compileDelete,
	"case":       compileCase,
	"serialize":  compileSerialize,
	"user_input": compileUserInput,
}

// NewRegistry loads built-in rule definitions and binds their compilers.
func NewRegistry() (*Registry, error) {
	var defs []Definition
	if err := json.Unmarshal(builtin, &defs); err != nil {
		return nil, err
	}
	descriptors := make([]descriptor, 0, len(defs))
	for _, d := range defs {
		compile, ok := builtinCompilers[d.Type]
		if !ok {
			return nil, fmt.Errorf("missing rule implementation for %q", d.Type)
		}
		descriptors = append(descriptors, descriptor{
			Definition: d,
			compile:    compile,
		})
	}
	r, err := newRegistryWith(descriptors)
	if err != nil {
		return nil, err
	}
	if len(r.compilers) != len(builtinCompilers) {
		return nil, fmt.Errorf("missing rule definitions for %d implementations", len(builtinCompilers)-len(r.compilers))
	}
	return r, nil
}
