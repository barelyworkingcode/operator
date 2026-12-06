package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	stdpath "path"
	"slices"
	"strings"
)

// The reasons Check gives. Each names the layer that refused.
const (
	ReasonNotGranted        = "the MCP is not granted to this project"
	ReasonNotInRule         = "the tool is not in this project's rule"
	ReasonNotReadOnly       = "the rule is read-only and the tool is not marked read-only"
	ReasonUndeclaredContext = "the rule sets undeclared context keys"
	ReasonMissingScope      = "missing required scope"
)

// ContextField is one field declared in an MCP's serverInfo.contextSchema.
type ContextField struct {
	Restrict  bool     `json:"restrict,omitempty"`
	AppliesTo []string `json:"applies_to,omitempty"`
}

// Governs reports whether the field applies to tool. Absent, empty, "" or malformed globs govern every tool.
func (f ContextField) Governs(tool string) bool {
	if len(f.AppliesTo) == 0 {
		return true
	}
	for _, pattern := range f.AppliesTo {
		if pattern == "" {
			return true
		}
		ok, err := stdpath.Match(pattern, tool)
		if err != nil || ok {
			return true
		}
	}
	return false
}

// ContextSchema is the parsed serverInfo.contextSchema an MCP published during initialize.
type ContextSchema struct {
	Fields map[string]ContextField `json:"fields"`
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// ParseContextSchema reads serverInfo.contextSchema from an initialize result. Absent or null returns nil, nil.
// Any malformed schema returns an error so the caller fails closed.
func ParseContextSchema(initResult json.RawMessage) (*ContextSchema, error) {
	if len(bytes.TrimSpace(initResult)) == 0 || isJSONNull(initResult) {
		return nil, nil
	}
	decodeObj := func(raw json.RawMessage, errMsg string) (map[string]json.RawMessage, error) {
		var m map[string]json.RawMessage
		if isJSONNull(raw) || json.Unmarshal(raw, &m) != nil {
			return nil, errors.New(errMsg)
		}
		return m, nil
	}
	decodeStringList := func(raw json.RawMessage, errMsg string) ([]string, error) {
		var rawElems []json.RawMessage
		if isJSONNull(raw) || json.Unmarshal(raw, &rawElems) != nil {
			return nil, errors.New(errMsg)
		}
		out := make([]string, len(rawElems))
		for i, rawElem := range rawElems {
			if isJSONNull(rawElem) || json.Unmarshal(rawElem, &out[i]) != nil {
				return nil, errors.New(errMsg)
			}
		}
		return out, nil
	}
	root, err := decodeObj(initResult, "contextSchema: initialize result is not an object")
	if err != nil {
		return nil, err
	}
	rawInfo, ok := root["serverInfo"]
	if !ok || isJSONNull(rawInfo) {
		return nil, nil
	}
	info, err := decodeObj(rawInfo, "contextSchema: serverInfo is not an object")
	if err != nil {
		return nil, err
	}
	rawSchema, ok := info["contextSchema"]
	if !ok || isJSONNull(rawSchema) {
		return nil, nil
	}
	rawFields, err := decodeObj(rawSchema, "contextSchema: must be an object")
	if err != nil {
		return nil, err
	}
	fields := make(map[string]ContextField, len(rawFields))
	for key, rawField := range rawFields {
		fieldObj, err := decodeObj(rawField, fmt.Sprintf("contextSchema.%s: must be an object", key))
		if err != nil {
			return nil, err
		}
		var cf ContextField
		if rawScope, ok := fieldObj["scope"]; ok {
			var scope string
			if isJSONNull(rawScope) || json.Unmarshal(rawScope, &scope) != nil {
				return nil, fmt.Errorf("contextSchema.%s.scope: must be a string", key)
			}
			cf.Restrict = scope == "restrict"
		}
		if rawApplies, ok := fieldObj["applies_to"]; ok {
			applies, err := decodeStringList(rawApplies, fmt.Sprintf("contextSchema.%s.applies_to: must be a list of strings", key))
			if err != nil {
				return nil, err
			}
			cf.AppliesTo = applies
		}
		fields[key] = cf
	}
	return &ContextSchema{Fields: fields}, nil
}

func (cs *ContextSchema) undeclaredKeys(ctx map[string][]string) []string {
	var undeclared []string
	for _, key := range slices.Sorted(maps.Keys(ctx)) {
		if cs == nil {
			undeclared = append(undeclared, key)
		} else if _, ok := cs.Fields[key]; !ok {
			undeclared = append(undeclared, key)
		}
	}
	return undeclared
}

// ValidateGrant checks a grant's context keys against the MCP's declared schema.
func (cs *ContextSchema) ValidateGrant(mcpName string, ctx map[string][]string) error {
	if len(ctx) == 0 {
		return nil
	}
	if cs == nil || len(cs.Fields) == 0 {
		return fmt.Errorf("mcp %q declares no context schema", mcpName)
	}
	if unknown := cs.undeclaredKeys(ctx); len(unknown) > 0 {
		return fmt.Errorf("mcp %q does not declare context keys: %s", mcpName, strings.Join(unknown, ", "))
	}
	return nil
}

// Check is the one check order: the MCP is granted, then the tool is in the rule, then the access allows
// it, then the live contextSchema allows the rule's context and required scope. Each layer only subtracts.
// tool is the object the MCP published for the tool, nil when it publishes none under that name.
// It returns "" when the call may go on, else the reason.
func Check(rules []Rule, mcp, name string, tool json.RawMessage, schema *ContextSchema) string {
	i := slices.IndexFunc(rules, func(r Rule) bool { return r.MCP == mcp })
	if i < 0 {
		return ReasonNotGranted
	}
	r := rules[i]
	if !slices.Contains(r.Tools, name) {
		return ReasonNotInRule
	}
	if r.Access == AccessRead && !ReadOnly(tool) {
		return ReasonNotReadOnly
	}
	if len(r.Context) > 0 {
		if undeclared := schema.undeclaredKeys(r.Context); len(undeclared) > 0 {
			return ReasonUndeclaredContext + ": " + strings.Join(undeclared, ", ")
		}
	}
	if schema != nil {
		var missing []string
		for _, key := range slices.Sorted(maps.Keys(schema.Fields)) {
			f := schema.Fields[key]
			if f.Restrict && f.Governs(name) && len(r.Context[key]) == 0 {
				missing = append(missing, key)
			}
		}
		if len(missing) > 0 {
			return ReasonMissingScope + ": " + strings.Join(missing, ", ")
		}
	}
	return ""
}

// ReadOnly reads a tool object's annotations. A tool is read-only only when the key "readOnlyHint" of
// "annotations" is exactly the JSON literal true: absent, null, a string, a number or another spelling
// of the key all count as not read-only. Both levels decode into maps, never structs, because a struct
// field would also match a key spelled in another case.
func ReadOnly(tool json.RawMessage) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(tool, &obj) != nil {
		return false
	}
	var ann map[string]json.RawMessage
	if json.Unmarshal(obj["annotations"], &ann) != nil {
		return false
	}
	return bytes.Equal(ann["readOnlyHint"], []byte("true"))
}

// toolName is the "name" of a tool object, "" when it has none.
func toolName(tool json.RawMessage) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(tool, &obj) != nil {
		return ""
	}
	var n string
	if json.Unmarshal(obj["name"], &n) != nil {
		return ""
	}
	return n
}

// ToolNames are the names of the tool objects, in order, without duplicates or empty names.
func ToolNames(tools []json.RawMessage) []string {
	names := []string{}
	for _, t := range tools {
		if n := toolName(t); n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}

// findTool returns the object published under name.
func findTool(tools []json.RawMessage, name string) json.RawMessage {
	for _, t := range tools {
		if toolName(t) == name {
			return t
		}
	}
	return nil
}
