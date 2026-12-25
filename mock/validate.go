package mock

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/kasidit-wansudon/openapi-mock-server/spec"
)

// Problem is one thing that is wrong with a request.
type Problem struct {
	Location string `json:"location"` // path, query, header, cookie or body
	Path     string `json:"path"`     // customer.email or items[0].sku
	Message  string `json:"message"`
}

// validate compares a request with its operation.
func (h *Handler) validate(op *spec.Operation, r *http.Request, pathParams map[string]string, body []byte) []Problem {
	var out []Problem
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		out = append(out, Problem{"query", "", "cannot be decoded: " + err.Error()})
	}
	for _, p := range op.Params {
		raw, present := rawParam(p, r, query, pathParams)
		if !present {
			if p.Required {
				out = append(out, Problem{p.In, p.Name, "required parameter missing"})
			}
			continue
		}
		if p.Schema == nil || len(raw) == 0 {
			continue
		}
		value, err := h.decodeParam(p, raw)
		if errors.Is(err, errNotRead) {
			continue
		}
		if err != nil {
			out = append(out, Problem{p.In, p.Name, err.Error()})
			continue
		}
		out = append(out, problems(p.In, p.Name, p.Schema.Check(value))...)
	}
	return append(out, h.validateBody(op, r, body)...)
}

// rawParam collects the text of a parameter. For a deepObject that is one
// name=value pair per property, otherwise it is every occurrence.
func rawParam(p spec.Param, r *http.Request, query url.Values, pathParams map[string]string) ([]string, bool) {
	switch p.In {
	case "path":
		v, ok := pathParams[p.Name]
		return []string{v}, ok
	case "header":
		if slices.Contains([]string{"accept", "content-type", "authorization"}, strings.ToLower(p.Name)) {
			return nil, true // OpenAPI: these are described elsewhere
		}
		v := r.Header.Values(p.Name)
		return []string{strings.Join(v, ",")}, len(v) > 0
	case "cookie":
		c, err := r.Cookie(p.Name)
		if err != nil {
			return nil, false
		}
		return []string{c.Value}, true
	}
	if p.Style != "deepObject" {
		v, ok := query[p.Name]
		return v, ok
	}
	var pairs []string
	for key, values := range query {
		if property, ok := strings.CutPrefix(key, p.Name+"["); ok && strings.HasSuffix(property, "]") {
			pairs = append(pairs, strings.TrimSuffix(property, "]")+"="+values[0])
		}
	}
	return pairs, len(pairs) > 0
}

// errNotRead marks objects that are not written in the deepObject style.
var errNotRead = errors.New("not read")

// decodeParam turns text into the kind of value the schema asks for. Text that
// does not fit stays a string, and the schema then says what is wrong.
func (h *Handler) decodeParam(p spec.Param, raw []string) (any, error) {
	if p.JSON {
		v, err := spec.ParseJSON([]byte(raw[0]))
		if err != nil {
			return nil, errors.New("is not valid JSON")
		}
		return v, nil
	}
	types := h.types(p.Schema.Raw)
	if p.Style == "deepObject" {
		object := map[string]any{}
		for _, pair := range raw {
			name, value, _ := strings.Cut(pair, "=")
			object[name] = scalar(value, h.types(h.property(p.Schema.Raw, name)))
		}
		return object, nil
	}
	if !slices.Contains(types, "array") {
		if len(raw) > 1 {
			return nil, errors.New("is given more than once")
		}
		if slices.Contains(types, "object") {
			return nil, errNotRead
		}
		return scalar(raw[0], types), nil
	}
	items := raw
	if !p.Explode || p.In != "query" {
		separator := map[string]string{"spaceDelimited": " ", "pipeDelimited": "|"}[p.Style]
		if separator == "" {
			separator = ","
		}
		items = strings.Split(raw[0], separator)
	}
	list := make([]any, len(items))
	itemTypes := h.types(h.items(p.Schema.Raw))
	for i, text := range items {
		if p.In == "header" {
			text = strings.TrimSpace(text)
		}
		list[i] = scalar(text, itemTypes)
	}
	return list, nil
}

func scalar(text string, types []string) any {
	for _, t := range types {
		switch t {
		case "integer", "number":
			if v, err := spec.ParseJSON([]byte(text)); err == nil {
				if n, ok := v.(json.Number); ok {
					return n
				}
			}
		case "boolean":
			if text == "true" || text == "false" {
				return text == "true"
			}
		}
	}
	return text
}

// types lists the types a schema mentions, through references and combinations.
func (h *Handler) types(schema any) []string {
	var out []string
	h.visit(schema, 0, func(s map[string]any) {
		switch t := s["type"].(type) {
		case string:
			out = append(out, t)
		case []any:
			for _, one := range t {
				out = append(out, fmt.Sprint(one))
			}
		}
	})
	return out
}

func (h *Handler) items(schema any) (found any) {
	h.visit(schema, 0, func(s map[string]any) {
		if s["items"] != nil {
			found = s["items"]
		}
	})
	return found
}

func (h *Handler) property(schema any, name string) (found any) {
	h.visit(schema, 0, func(s map[string]any) {
		if properties, _ := s["properties"].(map[string]any); properties[name] != nil {
			found = properties[name]
		} else if found == nil {
			found = s["additionalProperties"]
		}
	})
	return found
}

func (h *Handler) visit(schema any, depth int, see func(map[string]any)) {
	s, ok := schema.(map[string]any)
	if !ok || depth > 20 {
		return
	}
	see(s)
	if ref, ok := s["$ref"].(string); ok {
		if target, err := h.spec.Resolve(ref); err == nil {
			h.visit(target, depth+1, see)
		}
	}
	for _, keyword := range []string{"allOf", "anyOf", "oneOf"} {
		parts, _ := s[keyword].([]any)
		for _, part := range parts {
			h.visit(part, depth+1, see)
		}
	}
}

func (h *Handler) validateBody(op *spec.Operation, r *http.Request, body []byte) []Problem {
	if op.Body == nil {
		return nil
	}
	if len(body) == 0 {
		if op.Body.Required {
			return []Problem{{"body", "", "required body missing"}}
		}
		return nil
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	media := pickMedia(op.Body.Media, kind)
	if err != nil || media == nil && len(op.Body.Media) > 0 {
		var known []string
		for _, m := range op.Body.Media {
			known = append(known, m.Type)
		}
		return []Problem{{"header", "Content-Type", fmt.Sprintf("must be %s, got %s", strings.Join(known, " or "), strconv.Quote(kind))}}
	}
	if media == nil || media.Schema == nil {
		return nil
	}
	switch {
	case spec.IsJSON(kind):
		value, err := spec.ParseJSON(body)
		if err != nil {
			return []Problem{{"body", "", "is not valid JSON: " + err.Error()}}
		}
		return problems("body", "", media.Schema.Check(value))
	case kind == "application/x-www-form-urlencoded":
		form, err := url.ParseQuery(string(body))
		if err != nil {
			return []Problem{{"body", "", "is not a valid form: " + err.Error()}}
		}
		object := map[string]any{}
		for name, values := range form {
			property := h.property(media.Schema.Raw, name)
			types := h.types(property)
			if slices.Contains(types, "array") {
				list := make([]any, len(values))
				for i, v := range values {
					list[i] = scalar(v, h.types(h.items(property)))
				}
				object[name] = list
			} else {
				object[name] = scalar(values[0], types)
			}
		}
		return problems("body", "", media.Schema.Check(object))
	}
	return nil // multipart, XML and the rest are not looked into
}

// pickMedia finds the entry for a content type; exact ones win over ranges.
func pickMedia(list []spec.Media, kind string) *spec.Media {
	major, _, _ := strings.Cut(kind, "/")
	for _, want := range []string{kind, major + "/*", "*/*"} {
		for i := range list {
			if name, _, _ := strings.Cut(list[i].Type, ";"); name == want {
				return &list[i]
			}
		}
	}
	return nil
}

// problems flattens the error tree of the schema library into one line each.
func problems(location, root string, err error) []Problem {
	var invalid *jsonschema.ValidationError
	if err == nil {
		return nil
	}
	if !errors.As(err, &invalid) {
		return []Problem{{location, root, err.Error()}}
	}
	var out []Problem
	add := func(at []string, message string) {
		p := Problem{location, join(root, at), message}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		at := e.InstanceLocation
		switch k := e.ErrorKind.(type) {
		case *kind.Required:
			for _, name := range k.Missing {
				add(append(slices.Clone(at), name), "required field missing")
			}
		case *kind.AdditionalProperties:
			for _, name := range k.Properties {
				add(append(slices.Clone(at), name), "unknown field")
			}
		case *kind.Type:
			add(at, "must be "+article(k.Want)+", got "+k.Got)
		case *kind.Enum:
			var values []string
			for _, v := range k.Want {
				text, _ := json.Marshal(v)
				values = append(values, string(text))
			}
			add(at, "must be one of "+strings.Join(values, ", "))
		case *kind.Format:
			add(at, "must be a valid "+k.Want)
		case *kind.Pattern:
			add(at, "must match "+k.Want)
		case *kind.Minimum:
			add(at, "must be at least "+number(k.Want))
		case *kind.Maximum:
			add(at, "must be at most "+number(k.Want))
		case *kind.ExclusiveMinimum:
			add(at, "must be more than "+number(k.Want))
		case *kind.ExclusiveMaximum:
			add(at, "must be less than "+number(k.Want))
		case *kind.MultipleOf:
			add(at, "must be a multiple of "+number(k.Want))
		case *kind.MinLength:
			add(at, fmt.Sprintf("must have at least %d characters, has %d", k.Want, k.Got))
		case *kind.MaxLength:
			add(at, fmt.Sprintf("must have at most %d characters, has %d", k.Want, k.Got))
		case *kind.MinItems:
			add(at, fmt.Sprintf("must have at least %d items, has %d", k.Want, k.Got))
		case *kind.MaxItems:
			add(at, fmt.Sprintf("must have at most %d items, has %d", k.Want, k.Got))
		case *kind.UniqueItems:
			add(at, "must not repeat an item")
		case *kind.OneOf:
			if len(k.Subschemas) > 0 {
				add(at, "matches more than one of the alternatives")
				return
			}
			alternatives(e, at, add, walk)
		case *kind.AnyOf:
			alternatives(e, at, add, walk)
		default:
			if keyword := strings.Join(e.ErrorKind.KeywordPath(), "/"); len(e.Causes) == 0 && keyword != "" {
				add(at, "does not satisfy "+keyword)
			} else if len(e.Causes) == 0 {
				add(at, "is ruled out by the schema") // by "not" or by a schema that is just false
			}
			for _, cause := range e.Causes {
				walk(cause)
			}
		}
	}
	walk(invalid)
	slices.SortStableFunc(out, func(a, b Problem) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// alternatives explains why no branch of anyOf or oneOf fits. "nullable" becomes
// such a choice too: there the branch for null is of no interest.
func alternatives(e *jsonschema.ValidationError, at []string, add func([]string, string), walk func(*jsonschema.ValidationError)) {
	var real []*jsonschema.ValidationError
	for _, cause := range e.Causes {
		for len(cause.Causes) == 1 {
			if _, wrapper := cause.ErrorKind.(*kind.Reference); !wrapper {
				break
			}
			cause = cause.Causes[0]
		}
		if t, ok := cause.ErrorKind.(*kind.Type); ok && slices.Equal(t.Want, []string{"null"}) {
			continue
		}
		real = append(real, cause)
	}
	if len(real) == 1 {
		walk(real[0])
		return
	}
	add(at, "matches none of the alternatives")
}

func article(types []string) string {
	named := make([]string, len(types))
	for i, t := range types {
		named[i] = map[string]string{"null": "null", "integer": "an integer", "array": "an array", "object": "an object"}[t]
		if named[i] == "" {
			named[i] = "a " + t
		}
	}
	return strings.Join(named, " or ")
}

func number(r *big.Rat) string {
	f, _ := r.Float64()
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func join(root string, at []string) string {
	out := root
	for _, step := range at {
		if _, err := strconv.Atoi(step); err == nil {
			out += "[" + step + "]"
		} else if out == "" {
			out = step
		} else {
			out += "." + step
		}
	}
	return out
}
