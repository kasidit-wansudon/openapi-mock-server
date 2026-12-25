// Package spec reads an OpenAPI 3.0 or 3.1 document and prepares what a server
// needs from it: operations, and schemas that can check a value.
package spec

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

type Spec struct {
	Title        string
	Operations   []*Operation
	BasePaths    []string // paths of the servers entries, for example /v1
	SecretParams []string // query parameters that carry an API key
	Warnings     []string

	document map[string]any // the response view, for looking up references
}

type Operation struct {
	Method    string // upper case
	Path      string // as written, /orders/{id}
	Params    []Param
	Body      *Body
	Responses []Response
	Static    *Static // x-mock-response
}

type Param struct {
	Name, In string
	Required bool
	Style    string
	Explode  bool
	JSON     bool // described by content instead of schema
	Schema   *Schema
}

type Body struct {
	Required bool
	Media    []Media
}

type Response struct {
	Status string // 200, 4XX or default
	Media  []Media
}

type Media struct {
	Type    string
	Example any
	Given   bool // Example is set, possibly to null
	Schema  *Schema
}

type Static struct {
	Status  int
	Headers map[string]string
	Body    any
	HasBody bool
}

// Schema is one schema, both as text to generate from and compiled to check with.
type Schema struct {
	Raw      any
	compiled *jsonschema.Schema
}

// Check returns nil if value is valid. The error is a *jsonschema.ValidationError.
func (s *Schema) Check(value any) error {
	if s == nil {
		return nil
	}
	return s.compiled.Validate(value)
}

// Load reads a YAML or JSON file.
func Load(file string) (*Spec, error) {
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	s, err := Parse(text)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return s, nil
}

var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// Parse reads the text of a document.
func Parse(text []byte) (*Spec, error) {
	doc, err := decode(text)
	if err != nil {
		return nil, err
	}
	version := fmt.Sprint(doc["openapi"]) // unquoted 3.0 is a number
	if !strings.HasPrefix(version, "3.0") && !strings.HasPrefix(version, "3.1") {
		return nil, fmt.Errorf("needs openapi: 3.0.x or 3.1.x, found %q", strings.Replace(version, "<nil>", "none", 1))
	}
	r, err := newReader(doc, strings.HasPrefix(version, "3.0"))
	if err != nil {
		return nil, err
	}
	s := &Spec{document: r.views[response]}
	root := cursor{doc: r.views[response], node: any(r.views[response])}
	info, err := root.child("info")
	if err != nil {
		return nil, err
	}
	s.Title = info.text("title")
	s.BasePaths = basePaths(root)
	s.SecretParams = secretParams(root)
	paths, err := root.child("paths")
	if err != nil {
		return nil, err
	}
	var problems []error
	for _, path := range paths.keys() {
		if !strings.HasPrefix(path, "/") {
			continue // an x- extension
		}
		item, err := paths.child(path)
		if err != nil {
			return nil, err
		}
		for _, method := range methods {
			if !item.has(method) {
				continue
			}
			op, err := r.operation(item, path, method)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s %s: %w", strings.ToUpper(method), path, err))
				continue
			}
			s.Operations = append(s.Operations, op)
		}
	}
	if len(problems) == 0 && len(s.Operations) == 0 {
		problems = append(problems, errors.New("has no operations under paths"))
	}
	s.Warnings = r.warnings
	return s, errors.Join(problems...)
}

// Resolve follows a $ref inside a schema.
func (s *Spec) Resolve(ref string) (any, error) { return lookup(s.document, ref) }

// reader builds operations and compiles their schemas.
type reader struct {
	views    map[direction]map[string]any
	compiler *jsonschema.Compiler
	warnings []string
}

type noFiles struct{}

func (noFiles) Load(url string) (any, error) {
	return nil, fmt.Errorf("$ref to %s points outside this file; bundle the spec into one file first", url)
}

func newReader(doc map[string]any, old bool) (*reader, error) {
	r := &reader{views: map[direction]map[string]any{}, compiler: jsonschema.NewCompiler()}
	r.compiler.DefaultDraft(jsonschema.Draft2020)
	r.compiler.AssertFormat()
	r.compiler.UseLoader(noFiles{}) // never read files or URLs a document asks for
	r.compiler.UseRegexpEngine(func(pattern string) (jsonschema.Regexp, error) {
		re, err := regexp.Compile(pattern)
		if err != nil { // lookahead and other things Go leaves out
			r.warn("pattern %q is not checked: Go cannot run it", pattern)
			return anyText(pattern), nil
		}
		return re, nil
	})
	for _, dir := range []direction{request, response} {
		r.views[dir] = view(doc, dir, old)
		if err := r.compiler.AddResource(resource(dir), r.views[dir]); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func resource(dir direction) string { return "mem:///" + string(dir) }

type anyText string

func (anyText) MatchString(string) bool { return true }
func (p anyText) String() string        { return string(p) }

func (r *reader) warn(format string, args ...any) {
	if text := fmt.Sprintf(format, args...); !slices.Contains(r.warnings, text) {
		r.warnings = append(r.warnings, text)
	}
}

// schema compiles the child "schema" of a parameter or media type, if it has one.
func (r *reader) schema(at cursor, dir direction) (*Schema, error) {
	if !at.has("schema") {
		return nil, nil
	}
	compiled, err := r.compiler.Compile(resource(dir) + "#" + at.ptr + "/schema")
	if err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	// Pointers are equal in both views; only the content differs.
	place, err := lookup(r.views[dir], "#"+at.ptr+"/schema")
	if err != nil {
		return nil, err
	}
	return &Schema{Raw: place, compiled: compiled}, nil
}

func (r *reader) operation(item cursor, path, method string) (*Operation, error) {
	op := &Operation{Method: strings.ToUpper(method), Path: path}
	at, err := item.child(method)
	if err != nil {
		return nil, err
	}
	for _, level := range []cursor{item, at} { // the operation overrides the path item
		list, err := level.child("parameters")
		if err != nil {
			return nil, err
		}
		for _, p := range list.list() {
			if p, err = p.follow(); err != nil {
				return nil, err
			}
			param, err := r.param(p)
			if err != nil {
				return nil, fmt.Errorf("parameter %s: %w", p.text("name"), err)
			}
			op.Params = slices.DeleteFunc(op.Params, func(o Param) bool { return o.Name == param.Name && o.In == param.In })
			op.Params = append(op.Params, param)
		}
	}
	if at.has("requestBody") {
		body, err := at.child("requestBody")
		if err != nil {
			return nil, err
		}
		op.Body = &Body{Required: body.flag("required")}
		if op.Body.Media, err = r.media(body, request); err != nil {
			return nil, fmt.Errorf("requestBody: %w", err)
		}
	}
	responses, err := at.child("responses")
	if err != nil {
		return nil, err
	}
	for _, status := range responses.keys() {
		if strings.HasPrefix(status, "x-") {
			continue
		}
		place, err := responses.child(status)
		if err != nil {
			return nil, err
		}
		media, err := r.media(place, response)
		if err != nil {
			return nil, fmt.Errorf("response %s: %w", status, err)
		}
		op.Responses = append(op.Responses, Response{Status: strings.ToUpper(status), Media: media})
	}
	if at.has("x-mock-response") {
		if op.Static, err = static(cursor{node: at.object()["x-mock-response"]}); err != nil {
			return nil, fmt.Errorf("x-mock-response: %w", err)
		}
	}
	return op, nil
}

func (r *reader) param(at cursor) (Param, error) {
	p := Param{Name: at.text("name"), In: at.text("in"), Style: at.text("style"), Required: at.flag("required")}
	switch p.In {
	case "query", "cookie":
		p.Style = orDefault(p.Style, "form")
	case "path", "header":
		p.Style = orDefault(p.Style, "simple")
	default:
		return p, fmt.Errorf("in must be query, path, header or cookie, not %q", p.In)
	}
	p.Required = p.Required || p.In == "path"
	p.Explode = p.Style == "form"
	if at.has("explode") {
		p.Explode = at.flag("explode")
	}
	var err error
	if at.has("content") {
		media, err := r.media(at, request)
		if err != nil {
			return p, err
		}
		if len(media) == 1 && IsJSON(media[0].Type) {
			p.JSON, p.Schema = true, media[0].Schema
		}
		return p, nil
	}
	p.Schema, err = r.schema(at, request)
	return p, err
}

func orDefault(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

func (r *reader) media(at cursor, dir direction) ([]Media, error) {
	content, err := at.child("content")
	if err != nil {
		return nil, err
	}
	var out []Media
	for _, kind := range content.keys() {
		place, err := content.child(kind)
		if err != nil {
			return nil, err
		}
		m := Media{Type: strings.ToLower(kind)}
		if m.Schema, err = r.schema(place, dir); err != nil {
			return nil, fmt.Errorf("%s: %w", kind, err)
		}
		if m.Example, m.Given = place.object()["example"]; !m.Given {
			examples, err := place.child("examples")
			if err != nil {
				return nil, err
			}
			for _, name := range examples.keys() {
				example, err := examples.child(name)
				if err != nil {
					return nil, err
				}
				if m.Example, m.Given = example.object()["value"]; m.Given {
					break
				}
			}
		}
		out = append(out, m)
	}
	slices.SortStableFunc(out, func(a, b Media) int { // JSON first
		switch {
		case IsJSON(a.Type) == IsJSON(b.Type):
			return 0
		case IsJSON(a.Type):
			return -1
		}
		return 1
	})
	return out, nil
}

// IsJSON reports whether a media type holds JSON, such as application/problem+json.
func IsJSON(mediaType string) bool {
	mediaType, _, _ = strings.Cut(mediaType, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func static(at cursor) (*Static, error) {
	if at.object() == nil {
		return nil, errors.New("must be an object with status, headers and body")
	}
	s := &Static{Status: 200, Headers: map[string]string{}}
	if status, ok := at.object()["status"]; ok {
		if _, err := fmt.Sscan(fmt.Sprint(status), &s.Status); err != nil || s.Status < 200 || s.Status > 599 {
			return nil, fmt.Errorf("status %v is not between 200 and 599", status)
		}
	}
	headers, _ := at.object()["headers"].(map[string]any)
	for name, value := range headers {
		s.Headers[name] = fmt.Sprint(value)
	}
	s.Body, s.HasBody = at.object()["body"]
	return s, nil
}

func basePaths(root cursor) []string {
	servers, err := root.child("servers")
	if err != nil {
		return nil
	}
	var out []string
	for _, server := range servers.list() {
		text := server.text("url")
		variables, _ := server.child("variables")
		for _, name := range variables.keys() {
			variable, _ := variables.child(name)
			text = strings.ReplaceAll(text, "{"+name+"}", variable.text("default"))
		}
		u, err := url.Parse(text)
		if err != nil {
			continue
		}
		if p := strings.TrimRight(u.Path, "/"); strings.HasPrefix(p, "/") && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func secretParams(root cursor) []string {
	components, err := root.child("components")
	if err != nil {
		return nil
	}
	schemes, err := components.child("securitySchemes")
	if err != nil {
		return nil
	}
	var out []string
	for _, name := range schemes.keys() {
		if s, err := schemes.child(name); err == nil && s.text("type") == "apiKey" && s.text("in") == "query" {
			out = append(out, s.text("name"))
		}
	}
	return out
}
