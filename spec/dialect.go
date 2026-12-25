package spec

import (
	"maps"
	"slices"
)

// direction says for which side a schema is read. A readOnly property may be
// required, but only in responses; a writeOnly one only in requests.
type direction string

const (
	request  direction = "request"
	response direction = "response"
)

// view returns a copy of the document in which every schema is JSON Schema
// 2020-12 and "required" fits the direction.
func view(doc map[string]any, dir direction, old bool) map[string]any {
	v := viewer{doc, dir, old}
	return v.walk(doc).(map[string]any)
}

type viewer struct {
	doc map[string]any
	dir direction
	old bool // OpenAPI 3.0, whose schemas are a dialect of their own
}

// walk copies everything that is not a schema and hands over where one starts.
func (v viewer) walk(node any) any {
	switch node := node.(type) {
	case []any:
		out := make([]any, len(node))
		for i := range node {
			out[i] = v.walk(node[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(node))
		for key, child := range node {
			switch key {
			case "schema":
				out[key] = v.schema(child)
			case "schemas":
				out[key] = v.each(child)
			case "example", "examples", "x-mock-response":
				out[key] = child
			default:
				out[key] = v.walk(child)
			}
		}
		return out
	}
	return node
}

func (v viewer) each(node any) any {
	switch node := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		for name, child := range node {
			out[name] = v.schema(child)
		}
		return out
	case []any:
		out := make([]any, len(node))
		for i := range node {
			out[i] = v.schema(node[i])
		}
		return out
	}
	return node
}

func (v viewer) schema(node any) any {
	in, ok := node.(map[string]any)
	if !ok {
		return node
	}
	if ref, ok := in["$ref"]; ok && v.old {
		return map[string]any{"$ref": ref} // 3.0 ignores everything next to a $ref
	}
	out := maps.Clone(in)
	for key, child := range in {
		switch key {
		case "properties", "patternProperties", "allOf", "anyOf", "oneOf", "prefixItems", "$defs", "dependentSchemas":
			out[key] = v.each(child)
		case "items", "additionalProperties", "not", "if", "then", "else", "contains", "propertyNames", "unevaluatedProperties", "unevaluatedItems":
			out[key] = v.schema(child)
		}
	}
	v.requireOnly(out, in)
	if v.old {
		return modernise(out)
	}
	return out
}

func (v viewer) requireOnly(out, in map[string]any) {
	required, _ := in["required"].([]any)
	properties, _ := in["properties"].(map[string]any)
	keyword := "readOnly"
	if v.dir == response {
		keyword = "writeOnly"
	}
	kept := slices.DeleteFunc(slices.Clone(required), func(name any) bool {
		key, _ := name.(string)
		property, err := cursor{doc: v.doc, node: properties[key]}.follow()
		if err != nil {
			return false // reported when the schema is compiled
		}
		own, _ := properties[key].(map[string]any)
		return own[keyword] == true && (!v.old || own["$ref"] == nil) || property.flag(keyword)
	})
	if len(kept) < len(required) {
		out["required"] = kept
	}
}

// modernise rewrites the keywords in which 3.0 differs from JSON Schema.
func modernise(s map[string]any) any {
	for _, side := range [][2]string{{"minimum", "exclusiveMinimum"}, {"maximum", "exclusiveMaximum"}} {
		if exclusive, ok := s[side[1]].(bool); ok {
			delete(s, side[1])
			if limit, ok := s[side[0]]; ok && exclusive {
				s[side[1]] = limit
				delete(s, side[0])
			}
		}
	}
	nullable := s["nullable"] == true
	delete(s, "nullable")
	if !nullable {
		return s
	}
	if len(s) == 0 {
		return s // anything goes, null too
	}
	// The wrapper keeps enum, const and allOf working without a special case.
	return map[string]any{"anyOf": []any{s, map[string]any{"type": "null"}}}
}
