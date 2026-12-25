package fake_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kasidit-wansudon/openapi-mock-server/fake"
	"github.com/kasidit-wansudon/openapi-mock-server/spec"
)

// schemas puts named schemas into a document and returns the one called Main.
func schemas(t *testing.T, version, text string) (*spec.Spec, *spec.Schema) {
	t.Helper()
	doc := "openapi: " + version + "\npaths:\n  /x:\n    get:\n      responses:\n        '200':\n          content:\n            application/json:\n" +
		"              schema: {$ref: '#/components/schemas/Main'}\ncomponents:\n  schemas:\n    " + strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n    ") + "\n"
	s, err := spec.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("%v\n%s", err, doc)
	}
	return s, s.Operations[0].Responses[0].Media[0].Schema
}

func generate(t *testing.T, s *spec.Spec, schema *spec.Schema, seed uint64) any {
	t.Helper()
	v, err := fake.New(seed, s.Resolve).Value(schema.Raw)
	if err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	text, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Check(v); err != nil {
		t.Fatalf("seed %d: %s\n%v", seed, text, err)
	}
	return v
}

// Whatever comes out has to pass the validator, which is a different piece of code.
func TestValuesFitTheirSchema(t *testing.T) {
	for name, text := range map[string]string{
		"integers":              "Main: {type: array, minItems: 9, items: {type: integer, minimum: -5, maximum: 7}}",
		"exclusive limits":      "Main: {type: integer, minimum: 3, exclusiveMinimum: true, maximum: 5, exclusiveMaximum: true}",
		"narrow number":         "Main: {type: number, minimum: 0.001, maximum: 0.002}",
		"narrow and exclusive":  "Main: {type: number, minimum: 1, exclusiveMinimum: true, maximum: 1.01, exclusiveMaximum: true}",
		"cents":                 "Main: {type: array, minItems: 30, items: {type: number, multipleOf: 0.01, maximum: 2}}",
		"steps of 0.1 and 7":    "Main: {type: object, properties: {a: {type: number, multipleOf: 0.1}, b: {type: integer, multipleOf: 7, minimum: 50, maximum: 60}}}",
		"a step out of range":   "Main: {type: integer, multipleOf: 100000, maximum: 5000000}",
		"far away":              "Main: {type: object, properties: {page: {type: integer, minimum: 900}, age: {type: integer, maximum: 3}, id: {type: integer, minimum: 9007199254740993}}}",
		"lengths":               "Main: {type: object, properties: {name: {type: string, maxLength: 3}, city: {type: string, minLength: 60, maxLength: 61}, code: {type: string, minLength: 8}}}",
		"formats":               "Main: {type: array, minItems: 1, items: {type: object, properties: {a: {type: string, format: uuid}, b: {type: string, format: email}, c: {type: string, format: date-time}, d: {type: string, format: date}, e: {type: string, format: uri}, f: {type: string, format: ipv4}, g: {type: string, format: ipv6}, h: {type: string, format: hostname}, i: {type: string, format: time}, j: {type: string, format: duration}}}}",
		"patterns":              `Main: {type: object, properties: {a: {type: string, pattern: '^[A-Z]{3}-\d{4}(-[a-f0-9]+)?$'}, b: {type: string, pattern: '^(?:red|green)\b.+[^\w\s]$'}, c: {type: string, pattern: 'x+y*', minLength: 12, maxLength: 14}, d: {type: string, pattern: '^[ก-ฮ]{2}$'}}}`,
		"unique":                "Main: {type: array, minItems: 4, uniqueItems: true, items: {type: string, enum: [a, b, c, d]}}",
		"fewer than usual":      "Main: {type: array, uniqueItems: true, items: {type: boolean}}",
		"map":                   "Main: {type: object, minProperties: 30, additionalProperties: {type: integer}}",
		"required, undescribed": "Main: {type: object, required: [a, b], maxProperties: 2, properties: {c: {type: string}}}",
		"allOf adds up": `
Main:
  allOf:
    - $ref: '#/components/schemas/Base'
    - {type: object, required: [name], properties: {name: {type: string, minLength: 5}, id: {maximum: 20}}}
Base: {type: object, required: [id], properties: {id: {type: integer, minimum: 18}, name: {type: string, maxLength: 6}}}`,
		"whole multiples of 1.5":        "Main: {type: array, minItems: 9, items: {type: integer, multipleOf: 1.5}}",
		"allOf keeps the tighter limit": "Main: {allOf: [{type: integer, minimum: 5, maximum: 6}, {minimum: 1, maximum: 9}, {type: number, minimum: 6}, {minimum: 2, maximum: 7}]}",
		"integer and number":            "Main: {allOf: [{type: number, minimum: 1, maximum: 2}, {type: integer}]}",
		"lists in lists":                "Main: " + strings.Repeat("{type: array, items: ", 14) + "{type: integer}" + strings.Repeat("}", 14),
		"allOf narrows":                 "Main: {allOf: [{type: number, enum: [1, 2, 3]}, {type: integer, enum: [3, 4]}]}",
		"nullable":                      "Main: {type: object, required: [a, b], properties: {a: {type: string, nullable: true, enum: [x]}, b: {nullable: true, allOf: [{type: integer}]}}}",
		"oneOf": `
Main: {type: array, items: {oneOf: [{$ref: '#/components/schemas/Cat'}, {$ref: '#/components/schemas/Dog'}], discriminator: {propertyName: kind, mapping: {feline: '#/components/schemas/Cat'}}}}
Cat: {type: object, required: [kind, lives], properties: {kind: {type: string}, lives: {type: integer, maximum: 9}}}
Dog: {type: object, required: [kind, tricks], properties: {kind: {type: string}, tricks: {type: integer}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, schema := schemas(t, "3.0.3", text)
			for seed := range uint64(50) {
				generate(t, s, schema, seed)
			}
		})
	}
}

func TestSchemasOf31(t *testing.T) {
	s, schema := schemas(t, "3.1.0", `
Main:
  type: object
  required: [a, b, c, d]
  properties:
    a: {type: [string, "null"], examples: [first, second]}
    b: {const: 7}
    c: {type: array, prefixItems: [{type: integer}, {type: boolean}], items: false}
    d: {$ref: '#/components/schemas/Size', maximum: 3}
Size: {type: integer, exclusiveMinimum: 1}`)
	for seed := range uint64(20) {
		v := generate(t, s, schema, seed).(map[string]any)
		if v["a"] != "first" || len(v["c"].([]any)) != 2 {
			t.Errorf("%v", v)
		}
	}
}

func TestRecursionEnds(t *testing.T) {
	s, schema := schemas(t, "3.0.3", `
Main: {type: object, required: [name, children], properties: {name: {type: string}, children: {type: array, items: {$ref: '#/components/schemas/Main'}}, parent: {$ref: '#/components/schemas/Main'}, next: {oneOf: [{$ref: '#/components/schemas/Main'}, {type: integer}]}}}`)
	tree := generate(t, s, schema, 1).(map[string]any)
	if children := tree["children"].([]any); len(children) == 0 || len(children[0].(map[string]any)["children"].([]any)) != 0 {
		t.Errorf("want one level of children: %v", tree)
	}

	// Ten schemas that all refer to each other: the number of paths explodes.
	var all strings.Builder
	names := strings.Fields("Main B C D E F G H I J")
	for _, name := range names {
		all.WriteString(name + ": {type: object, properties: {")
		for _, other := range names {
			all.WriteString(strings.ToLower(other) + ": {$ref: '#/components/schemas/" + other + "'}, ")
		}
		all.WriteString("n: {type: integer}}}\n")
	}
	s, schema = schemas(t, "3.0.3", all.String())
	if text, _ := json.Marshal(generate(t, s, schema, 1)); len(text) > 1<<20 {
		t.Errorf("%d bytes", len(text))
	}

	s, schema = schemas(t, "3.0.3", "Main: {type: object, required: [self], properties: {self: {$ref: '#/components/schemas/Main'}}}")
	if _, err := fake.New(1, s.Resolve).Value(schema.Raw); err == nil || !strings.Contains(err.Error(), "without end") {
		t.Errorf("a schema nothing can satisfy: %v", err)
	}
}

// The first alternative always needs two more expressions, so it cannot be taken
// for ever.
func TestAlternativesOfARecursion(t *testing.T) {
	s, schema := schemas(t, "3.0.3", `
Main: {oneOf: [{$ref: '#/components/schemas/Sum'}, {$ref: '#/components/schemas/Leaf'}], discriminator: {propertyName: kind, mapping: {plus: '#/components/schemas/Sum'}}}
Sum: {type: object, additionalProperties: false, required: [kind, left, right], properties: {kind: {type: string}, left: {$ref: '#/components/schemas/Main'}, right: {$ref: '#/components/schemas/Main'}}}
Leaf: {type: object, additionalProperties: false, required: [kind, n], properties: {kind: {type: string}, n: {type: integer}}}`)
	sum := generate(t, s, schema, 1).(map[string]any)
	leaf := sum
	for leaf["left"] != nil {
		leaf = leaf["left"].(map[string]any)
	}
	if sum["kind"] != "plus" || leaf["kind"] != "Leaf" {
		t.Errorf("discriminators: %v", sum)
	}
}

func TestImpossibleSchemas(t *testing.T) {
	for name, text := range map[string]string{
		"limits":      "Main: {type: integer, minimum: 5, maximum: 4}",
		"no integer":  "Main: {type: integer, minimum: 1.2, maximum: 1.8}",
		"no step":     "Main: {type: integer, multipleOf: 50, minimum: 51, maximum: 99}",
		"length":      "Main: {type: string, minLength: 4, maxLength: 3}",
		"unique":      "Main: {type: array, minItems: 3, uniqueItems: true, items: {type: boolean}}",
		"pattern":     "Main: {type: string, pattern: '^a$', minLength: 2}",
		"huge":        "Main: {type: array, minItems: 100000000, items: {type: integer}}",
		"huge in all": "Main: {type: array, minItems: 900, items: {type: array, minItems: 900, items: {type: array, minItems: 900, items: {type: boolean}}}}",
	} {
		s, schema := schemas(t, "3.0.3", text)
		if v, err := fake.New(1, s.Resolve).Value(schema.Raw); err == nil {
			t.Errorf("%s: made %.100v", name, v)
		}
	}
}

func TestExamplesAndSeeds(t *testing.T) {
	s, schema := schemas(t, "3.0.3", "Main: {type: array, items: {type: object, properties: {id: {type: integer, example: 1}, total: {type: number, example: 99.99}, secret: {type: string, writeOnly: true}}}}")
	text := func(seed uint64) string {
		b, _ := json.Marshal(generate(t, s, schema, seed))
		return string(b)
	}
	if got := text(1); !strings.HasPrefix(got, `[{"id":1,"total":99.99},`) || strings.Count(got, `"id":1,`) != 1 {
		t.Errorf("the first item shows the examples, the others vary: %s", got)
	}
	if strings.Contains(text(1), "secret") {
		t.Error("a writeOnly property was returned")
	}
	if first, again := text(1), text(1); first != again || first == text(2) {
		t.Error("the seed decides the value")
	}
}
