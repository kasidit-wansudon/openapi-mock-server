package spec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func doc(version, rest string) []byte {
	return []byte("openapi: " + version + "\ninfo: {title: T}\n" + rest)
}

func parse(t *testing.T, version, rest string) *Spec {
	t.Helper()
	s, err := Parse(doc(version, rest))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const oneResponse = "paths:\n  /x:\n    get:\n      responses:\n        200:\n          content:\n            application/json:\n              "

func TestWhatIsRefused(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret.json")
	if err := os.WriteFile(secret, []byte(`{"type":"string"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bomb := "a0: &a0 [x, x, x, x, x, x, x, x, x, x]\n"
	for i := range 9 {
		n := string(rune('0' + i))
		next := string(rune('1' + i))
		bomb += "a" + next + ": &a" + next + " [" + strings.Repeat("*a"+n+", ", 9) + "*a" + n + "]\n"
	}
	for name, tc := range map[string]struct{ text, want string }{
		"nothing":               {"", "not an object"},
		"swagger 2":             {"swagger: '2.0'\npaths: {}", `found "none"`},
		"no operations":         {string(doc("3.0.3", "paths: {}")), "no operations"},
		"reference to nothing":  {string(doc("3.0.3", oneResponse+"schema: {$ref: '#/components/schemas/Lost'}")), "Lost"},
		"reference to a file":   {string(doc("3.0.3", oneResponse+"schema: {$ref: 'file://"+secret+"'}")), "bundle the spec"},
		"reference to the web":  {string(doc("3.0.3", oneResponse+"schema: {type: object, properties: {a: {$ref: 'http://127.0.0.1:1/a.json'}}}")), "bundle the spec"},
		"reference in a circle": {string(doc("3.0.3", "paths:\n  /x: {$ref: '#/paths/~1x'}")), "circle"},
		"broken schema":         {string(doc("3.0.3", oneResponse+"schema: {type: text}")), "GET /x"},
		"parameter in nowhere":  {string(doc("3.0.3", "paths:\n  /x:\n    get: {parameters: [{name: a, in: body}]}")), "body"},
		"mock status":           {string(doc("3.0.3", "paths:\n  /x:\n    get: {x-mock-response: {status: 42}}")), "42"},
		"alias bomb":            {bomb, "aliases"},
		"alias inside itself":   {"a: &a [*a]\n", "inside itself"},
	} {
		if _, err := Parse([]byte(tc.text)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %.300v, want something with %q", name, err, tc.want)
		}
	}
}

func TestYAMLKeepsItsMeaning(t *testing.T) {
	s := parse(t, "3.0", oneResponse+`example: {day: 2026-01-02, big: 12345678901234567890, hex: 0x10, answer: no, "null": null, half: .5}`)
	got := s.Operations[0].Responses[0].Media[0].Example.(map[string]any)
	merged := parse(t, "3.0", "x-a: &a {p: a, q: a}\nx-b: &b {q: b, r: b}\n"+oneResponse+`example: {p: own, <<: [*a, *b]}`)
	if v := merged.Operations[0].Responses[0].Media[0].Example.(map[string]any); v["p"] != "own" || v["q"] != "a" || v["r"] != "b" {
		t.Errorf("merge keys: %v", v)
	}
	for key, want := range map[string]string{"day": "2026-01-02", "big": "12345678901234567890", "hex": "16", "answer": "no", "half": "0.5"} {
		if text := toText(got[key]); text != want {
			t.Errorf("%s = %q (%T), want %q", key, text, got[key], want)
		}
	}
	if v, ok := got["null"]; !ok || v != nil {
		t.Errorf("null = %v", v)
	}
	if s.Operations[0].Responses[0].Status != "200" {
		t.Error("an integer as key of the response was lost")
	}
}

func toText(v any) string {
	if s, ok := v.(interface{ String() string }); ok {
		return s.String()
	}
	s, _ := v.(string)
	return s
}

func schemaOf(t *testing.T, version, schema string) *Schema {
	t.Helper()
	return parse(t, version, oneResponse+"schema: "+schema).Operations[0].Responses[0].Media[0].Schema
}

// The two versions of OpenAPI give some keywords a different meaning.
func TestDialects(t *testing.T) {
	for _, tc := range []struct {
		version, schema string
		value           any
		valid           bool
	}{
		{"3.0.3", "{type: string, nullable: true}", nil, true},
		{"3.0.3", "{type: string}", nil, false},
		{"3.0.3", "{type: string, nullable: true, enum: [a]}", nil, true},
		{"3.0.3", "{type: string, nullable: true, enum: [a]}", "b", false},
		{"3.0.3", "{type: number, minimum: 1, exclusiveMinimum: true}", 1, false},
		{"3.0.3", "{type: number, minimum: 1, exclusiveMinimum: false}", 1, true},
		{"3.1.0", "{type: number, exclusiveMinimum: 1}", 1, false},
		{"3.1.0", `{type: [string, "null"]}`, nil, true},
		{"3.0.3", "{type: array, items: {type: integer, nullable: true}}", []any{1, nil}, true},
		{"3.0.3", "{type: string, format: date}", "2026-02-30", false},
		{"3.0.3", `{type: string, pattern: '^(?=a)b'}`, "x", true}, // Go cannot check it, so it does not judge
	} {
		err := schemaOf(t, tc.version, tc.schema).Check(tc.value)
		if (err == nil) != tc.valid {
			t.Errorf("%s %s with %v: %v", tc.version, tc.schema, tc.value, err)
		}
	}
	if s := parse(t, "3.0.3", oneResponse+`schema: {type: string, pattern: '^(?=a)b'}`); len(s.Warnings) != 1 {
		t.Errorf("warnings: %q", s.Warnings)
	}
}

func TestReadOnlyIsRequiredOnlyInResponses(t *testing.T) {
	s := parse(t, "3.0.3", `
paths:
  /x:
    post:
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/User'}}}}
      responses: {"200": {content: {application/json: {schema: {$ref: '#/components/schemas/User'}}}}}
components:
  schemas:
    User:
      type: object
      required: [id, name, password]
      properties: {id: {$ref: '#/components/schemas/ID'}, name: {type: string}, password: {type: string, writeOnly: true}}
    ID: {type: integer, readOnly: true}
`)
	op := s.Operations[0]
	in, out := op.Body.Media[0].Schema, op.Responses[0].Media[0].Schema
	sent := map[string]any{"name": "a", "password": "b"}
	returned := map[string]any{"name": "a", "id": 1}
	if in.Check(sent) != nil || out.Check(returned) != nil {
		t.Errorf("rejected: %v, %v", in.Check(sent), out.Check(returned))
	}
	if in.Check(returned) == nil || out.Check(sent) == nil {
		t.Error("the other required properties do not count any more")
	}
}

func TestParametersOfThePathAreInherited(t *testing.T) {
	s := parse(t, "3.0.3", `
servers: [{url: 'https://{host}/{v}/', variables: {host: {default: a.example.com}, v: {default: v2}}}, {url: /}]
paths:
  /x/{a}:
    parameters: [{$ref: '#/components/parameters/A'}, {name: q, in: query, schema: {type: integer}}]
    get: {parameters: [{name: q, in: query, required: true, schema: {type: string}}]}
components:
  parameters: {A: {name: a, in: path, required: true, schema: {type: integer}}}
  securitySchemes: {k: {type: apiKey, in: query, name: api_key}, h: {type: apiKey, in: header, name: X-Key}}
`)
	params := s.Operations[0].Params
	if len(params) != 2 || params[0].Name != "a" || !params[1].Required || params[1].Schema.Check("text") != nil {
		t.Errorf("%+v", params)
	}
	if strings.Join(s.BasePaths, " ") != "/v2" || strings.Join(s.SecretParams, " ") != "api_key" {
		t.Errorf("base paths %q, secret parameters %q", s.BasePaths, s.SecretParams)
	}
}
