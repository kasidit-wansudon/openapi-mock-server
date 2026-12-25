// Package fake makes up values that fit a JSON Schema. The same seed always
// gives the same value.
package fake

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
)

// budget is the number of values after which optional parts are left out. It
// keeps schemas that refer to each other in many ways from exploding.
const budget = 3000

// errEndless means that a schema needs itself. Whoever can do without the value
// (an optional property, an array that may be empty) stops the error.
var errEndless = errors.New("the schema requires itself without end")

// Generator makes values. It is meant for one value and one goroutine.
type Generator struct {
	rnd     *rand.Rand
	resolve func(ref string) (any, error)
	open    map[string]int // references being expanded right now
	made    int
}

// New returns a generator. resolve looks up a $ref.
func New(seed uint64, resolve func(ref string) (any, error)) *Generator {
	return &Generator{rnd: rand.New(rand.NewPCG(seed, 0)), resolve: resolve, open: map[string]int{}}
}

// Value makes a value for the schema.
func (g *Generator) Value(schema any) (any, error) {
	return g.value(schema, "", true)
}

// value makes one value. name is the property it is for and guides what a
// string or number should look like. Examples in the schema are used only when
// examples is set: in a list that is the first item, so that items differ.
//
// If one alternative of a oneOf never ends, the next one is tried: an expression
// is either an operation on two expressions or, in the end, a number.
func (g *Generator) value(node any, name string, examples bool) (any, error) {
	for pick := 0; ; pick++ {
		v, alternatives, err := g.attempt(node, name, examples, pick)
		if !errors.Is(err, errEndless) || pick+1 >= alternatives {
			return v, err
		}
	}
}

func (g *Generator) attempt(node any, name string, examples bool, pick int) (any, int, error) {
	if g.made++; g.made > 50*budget {
		return nil, 0, errors.New("the schema needs too large a value")
	}
	s, alternatives, done, err := g.flatten(node, pick)
	defer done()
	if err != nil {
		return nil, alternatives, err
	}
	v, err := g.plain(s, name, examples)
	return v, alternatives, err
}

// plain makes a value for a schema without references and alternatives at the top.
func (g *Generator) plain(s map[string]any, name string, examples bool) (any, error) {
	if examples {
		if v, ok := s["example"]; ok {
			return v, nil
		}
		if list, _ := s["examples"].([]any); len(list) > 0 {
			return list[0], nil
		}
	}
	if v, ok := s["const"]; ok {
		return v, nil
	}
	if list, _ := s["enum"].([]any); len(list) > 0 {
		return list[g.rnd.IntN(len(list))], nil
	}
	switch kind(s) {
	case "object":
		return g.object(s, examples)
	case "array":
		return g.array(s, name, examples)
	case "string":
		return g.text(s, name)
	case "integer":
		return g.number(s, name, true)
	case "number":
		return g.number(s, name, false)
	case "boolean":
		return g.rnd.IntN(2) == 0, nil
	case "null":
		return nil, nil
	}
	return map[string]any{}, nil // no type: anything is valid
}

// kind is the type of a schema, guessed from its keywords if it is not given.
func kind(s map[string]any) string {
	switch t := s["type"].(type) {
	case string:
		return t
	case []any:
		for _, one := range t {
			if one != "null" {
				return fmt.Sprint(one)
			}
		}
		return "null"
	}
	for _, guess := range []struct{ kind, keywords string }{
		{"object", "properties required additionalProperties minProperties"},
		{"array", "items prefixItems minItems maxItems"},
		{"string", "format pattern minLength maxLength"},
		{"number", "minimum maximum exclusiveMinimum exclusiveMaximum multipleOf"},
	} {
		for _, keyword := range strings.Fields(guess.keywords) {
			if _, ok := s[keyword]; ok {
				return guess.kind
			}
		}
	}
	return ""
}

// flatten follows $ref, joins allOf and picks a branch of oneOf and anyOf, so
// that the caller sees a single plain schema. It returns how many branches there
// were to pick from. done must be called when the value is complete: until then
// the references count as open.
func (g *Generator) flatten(node any, pick int) (s map[string]any, alternatives int, done func(), err error) {
	var opened []string
	done = func() {
		for _, ref := range opened {
			g.open[ref]--
		}
	}
	s = map[string]any{}
	var add func(node any) error
	add = func(node any) error {
		in, ok := node.(map[string]any)
		if !ok {
			if node == false {
				return errors.New("the schema allows no value")
			}
			return nil
		}
		if ref, ok := in["$ref"].(string); ok {
			if g.open[ref] >= 2 { // the second time round is enough to show the shape of a tree
				return errEndless
			}
			g.open[ref]++
			opened = append(opened, ref)
			target, err := g.resolve(ref)
			if err != nil {
				return err
			}
			if err := add(target); err != nil {
				return err
			}
		}
		merge(s, in)
		all, _ := in["allOf"].([]any)
		for _, part := range all {
			if err := add(part); err != nil {
				return err
			}
		}
		for _, keyword := range []string{"oneOf", "anyOf"} {
			branches, _ := in[keyword].([]any)
			if len(branches) == 0 {
				continue
			}
			// null comes last, because a mock full of nulls helps nobody.
			branches = slices.Clone(branches)
			slices.SortStableFunc(branches, func(a, b any) int { return isNull(a) - isNull(b) })
			alternatives = max(alternatives, len(branches))
			choice := branches[pick%len(branches)]
			if err := add(choice); err != nil {
				return err
			}
			tag(s, in, choice)
		}
		return nil
	}
	err = add(node)
	return s, alternatives, done, err
}

func isNull(node any) int {
	if s, _ := node.(map[string]any); s["type"] == "null" {
		return 1
	}
	return 0
}

// tag fixes the discriminator property to the name of the chosen branch.
func tag(s, parent map[string]any, choice any) {
	discriminator, _ := parent["discriminator"].(map[string]any)
	property, _ := discriminator["propertyName"].(string)
	chosen, _ := choice.(map[string]any)
	ref, _ := chosen["$ref"].(string)
	if property == "" || ref == "" {
		return
	}
	value := ref[strings.LastIndexByte(ref, '/')+1:]
	mapping, _ := discriminator["mapping"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(mapping)) {
		if target := mapping[name]; target == ref || target == value {
			value = name
			break
		}
	}
	merge(s, map[string]any{"type": "object", "required": []any{property}})
	properties := maps.Clone(asMap(s["properties"]))
	properties[property] = map[string]any{"const": value}
	s["properties"] = properties
}

// merge adds the keywords of from to s. Both have to hold, so limits get
// tighter, required and properties add up, and types and enums intersect.
func merge(s, from map[string]any) {
	for key, value := range from {
		old, exists := s[key]
		switch key {
		case "$ref", "allOf", "oneOf", "anyOf", "discriminator":
			continue
		case "properties":
			incoming, _ := value.(map[string]any)
			joined := maps.Clone(asMap(old))
			for name, property := range incoming {
				if other, both := joined[name]; both {
					property = map[string]any{"allOf": []any{other, property}}
				}
				joined[name] = property
			}
			value = joined
		case "required":
			a, _ := old.([]any)
			b, _ := value.([]any)
			value = slices.Concat(a, b)
		case "enum":
			if exists {
				value = common(asList(old), asList(value))
			}
		case "type":
			if exists {
				a, b := asList(old), asList(value)
				types := common(a, b)
				if len(types) == 0 && len(common(slices.Concat(a, b), []any{"integer"})) > 0 {
					types = []any{"integer"} // integer and number
				}
				value = types
			}
		case "minimum", "exclusiveMinimum", "minLength", "minItems", "minProperties":
			if exists && rat(old).Cmp(rat(value)) > 0 {
				value = old
			}
		case "maximum", "exclusiveMaximum", "maxLength", "maxItems", "maxProperties":
			if exists && rat(old).Cmp(rat(value)) < 0 {
				value = old
			}
		case "example", "examples":
			if exists {
				value = old // the outer example is the more specific one
			}
		}
		s[key] = value
	}
}

func asMap(v any) map[string]any {
	if m, _ := v.(map[string]any); m != nil {
		return m
	}
	return map[string]any{}
}

func asList(v any) []any {
	if list, ok := v.([]any); ok {
		return list
	}
	return []any{v}
}

func common(a, b []any) []any {
	return slices.DeleteFunc(slices.Clone(a), func(x any) bool {
		return !slices.ContainsFunc(b, func(y any) bool { return same(x, y) })
	})
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func (g *Generator) object(s map[string]any, examples bool) (any, error) {
	out := map[string]any{}
	properties := asMap(s["properties"])
	required := map[string]bool{}
	for _, name := range asList(s["required"]) {
		if name, ok := name.(string); ok {
			required[name] = true
		}
	}
	room, limited := limit(s, "maxProperties")
	names := slices.Sorted(maps.Keys(properties))
	for name := range required {
		if _, described := properties[name]; !described {
			names = append(names, name)
		}
	}
	slices.SortStableFunc(names, func(a, b string) int { // required first, in case there is little room
		switch {
		case required[a] == required[b]:
			return strings.Compare(a, b)
		case required[a]:
			return -1
		}
		return 1
	})
	for _, name := range names {
		if !required[name] && (g.made > budget || limited && len(out) >= room) {
			continue
		}
		property, described := properties[name]
		if !described {
			if property = s["additionalProperties"]; property == nil {
				property = map[string]any{"type": "string"}
			}
		}
		if p, _ := property.(map[string]any); p["writeOnly"] == true && !required[name] {
			continue // a password never comes back
		}
		value, err := g.value(property, name, examples)
		if errors.Is(err, errEndless) && !required[name] {
			continue
		}
		if err != nil {
			return nil, at(name, err)
		}
		out[name] = value
	}
	// A schema that is only a map from names to values.
	extra, open := s["additionalProperties"].(map[string]any)
	least, _ := limit(s, "minProperties")
	if open && len(names) == 0 {
		least = max(least, 2)
	}
	if limited {
		least = min(least, room)
	}
	for i := 0; len(out) < least && i < 1000; i++ {
		if s["additionalProperties"] == false {
			break
		}
		key := words[(g.rnd.IntN(len(words))+i)%len(words)]
		if i >= len(words) {
			key = fmt.Sprintf("%s%d", key, i)
		}
		value, err := g.value(extra, key, examples)
		if errors.Is(err, errEndless) && len(out) == 0 {
			if n, _ := limit(s, "minProperties"); n == 0 {
				break
			}
		}
		if err != nil {
			return nil, at(key, err)
		}
		out[key] = value
	}
	return out, nil
}

func at(name string, err error) error {
	if errors.Is(err, errEndless) {
		return err
	}
	return fmt.Errorf("%s: %w", name, err)
}

func (g *Generator) array(s map[string]any, name string, examples bool) (any, error) {
	least, _ := limit(s, "minItems")
	most, limited := limit(s, "maxItems")
	n := max(3, least)
	if limited {
		n = min(n, most)
	}
	if g.made > budget {
		n = least
	}
	if n > 10_000 {
		return nil, fmt.Errorf("minItems %d is too many", least)
	}
	out := []any{}
	prefix, _ := s["prefixItems"].([]any)
	if s["items"] == false {
		n = min(n, len(prefix))
	}
	seen := map[string]bool{}
	single := strings.TrimSuffix(name, "s")
	for tries := 0; len(out) < n; tries++ {
		item := s["items"]
		if len(out) < len(prefix) {
			item = prefix[len(out)]
		}
		value, err := g.value(item, single, examples && tries == 0)
		if errors.Is(err, errEndless) && len(out) >= least {
			break
		}
		if err != nil {
			return nil, at("[]", err)
		}
		if s["uniqueItems"] == true {
			text, _ := json.Marshal(value)
			if seen[string(text)] {
				if tries < 50*n {
					continue
				}
				if len(out) >= least {
					break
				}
				return nil, fmt.Errorf("cannot find %d different items", least)
			}
			seen[string(text)] = true
		}
		out = append(out, value)
	}
	return out, nil
}

func limit(s map[string]any, key string) (int, bool) {
	if s[key] == nil {
		return 0, false
	}
	r := rat(s[key])
	if !r.IsInt() || !r.Num().IsInt64() {
		return 0, false
	}
	return int(min(r.Num().Int64(), 1<<30)), true
}
