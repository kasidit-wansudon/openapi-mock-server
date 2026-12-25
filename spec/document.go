package spec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

// maxNodes bounds the size of a document after its YAML aliases are expanded.
const maxNodes = 2_000_000

// decode turns YAML or JSON into the types encoding/json would give, with
// numbers kept as json.Number. YAML needs care: status codes are integer keys,
// and an unquoted date is a string in OpenAPI, not a time.
func decode(text []byte) (map[string]any, error) {
	var tree any
	if bytes.HasPrefix(bytes.TrimSpace(text), []byte("{")) {
		var err error
		if tree, err = ParseJSON(text); err != nil {
			return nil, err
		}
	} else {
		var node yaml.Node
		if err := yaml.Unmarshal(text, &node); err != nil {
			return nil, err
		}
		var err error
		if tree, err = (&expander{left: maxNodes, open: map[*yaml.Node]bool{}}).value(&node); err != nil {
			return nil, err
		}
	}
	doc, ok := tree.(map[string]any)
	if !ok {
		return nil, errors.New("the document is not an object")
	}
	return doc, nil
}

// expander turns YAML nodes into plain values and copies what aliases point to.
type expander struct {
	left int                 // nodes until it gives up
	open map[*yaml.Node]bool // targets of the aliases it is inside of
}

func (e *expander) value(n *yaml.Node) (any, error) {
	if e.left--; e.left < 0 {
		return nil, errors.New("too many nodes, or YAML aliases that multiply")
	}
	switch n.Kind {
	case 0:
		return nil, nil
	case yaml.DocumentNode:
		return e.value(n.Content[0])
	case yaml.AliasNode:
		if e.open[n.Alias] {
			return nil, fmt.Errorf("line %d: the YAML alias *%s stands inside itself", n.Line, n.Value)
		}
		e.open[n.Alias] = true
		defer delete(e.open, n.Alias)
		return e.value(n.Alias)
	case yaml.SequenceNode:
		list := make([]any, len(n.Content))
		for i, item := range n.Content {
			var err error
			if list[i], err = e.value(item); err != nil {
				return nil, err
			}
		}
		return list, nil
	case yaml.MappingNode:
		object := make(map[string]any, len(n.Content)/2)
		for i := 0; i < len(n.Content); i += 2 {
			key := n.Content[i]
			value, err := e.value(n.Content[i+1])
			if err != nil {
				return nil, err
			}
			if key.ShortTag() == "!!merge" {
				parents, several := value.([]any)
				if !several {
					parents = []any{value}
				}
				for _, parent := range parents {
					merged, _ := parent.(map[string]any)
					for k, v := range merged {
						if _, own := object[k]; !own {
							object[k] = v
						}
					}
				}
				continue
			}
			object[key.Value] = value
		}
		return object, nil
	}
	switch n.ShortTag() {
	case "!!null":
		return nil, nil
	case "!!bool":
		var b bool
		err := n.Decode(&b)
		return b, err
	case "!!int", "!!float":
		if v, err := ParseJSON([]byte(n.Value)); err == nil {
			return v, nil
		}
		var f float64 // 0x1F, 1_000, .5
		if err := n.Decode(&f); err != nil {
			return nil, err
		}
		return ParseJSON([]byte(strconv.FormatFloat(f, 'f', -1, 64)))
	}
	return n.Value, nil
}

// ParseJSON decodes one JSON value and keeps numbers exact. The schema library
// calculates with fractions: 1e999999 would cost it a tenth of a second and
// 1e1000001 makes it panic. Such numbers are errors here.
func ParseJSON(text []byte) (any, error) {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(text))
	if err != nil {
		return nil, err
	}
	return v, checkNumbers(v)
}

func checkNumbers(v any) error {
	switch v := v.(type) {
	case map[string]any:
		for _, child := range v {
			if err := checkNumbers(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range v {
			if err := checkNumbers(child); err != nil {
				return err
			}
		}
	case json.Number:
		_, exponent, found := strings.Cut(strings.ToLower(v.String()), "e")
		if n, err := strconv.Atoi(exponent); len(v) > 1000 || found && (err != nil || n < -400 || n > 400) {
			return fmt.Errorf("the number %.20s is out of range", v)
		}
	}
	return nil
}

// cursor is a place in the document together with its JSON pointer, which is
// what the schema compiler wants to know.
type cursor struct {
	doc  map[string]any
	ptr  string
	node any
}

func (c cursor) object() map[string]any {
	m, _ := c.node.(map[string]any)
	return m
}

func (c cursor) has(key string) bool { _, ok := c.object()[key]; return ok }

func (c cursor) text(key string) string { s, _ := c.object()[key].(string); return s }

func (c cursor) flag(key string) bool { b, _ := c.object()[key].(bool); return b }

func (c cursor) keys() []string { return slices.Sorted(maps.Keys(c.object())) }

// child goes one step down and follows a $ref found there.
func (c cursor) child(key string) (cursor, error) {
	next := cursor{c.doc, c.ptr + "/" + escape(key), c.object()[key]}
	return next.follow()
}

func (c cursor) list() []cursor {
	items, _ := c.node.([]any)
	out := make([]cursor, len(items))
	for i := range items {
		out[i] = cursor{c.doc, fmt.Sprintf("%s/%d", c.ptr, i), items[i]}
	}
	return out
}

func (c cursor) follow() (cursor, error) {
	for range 100 {
		ref, ok := c.object()["$ref"].(string)
		if !ok {
			return c, nil
		}
		node, err := lookup(c.doc, ref)
		if err != nil {
			return c, err
		}
		c = cursor{c.doc, strings.TrimPrefix(ref, "#"), node}
	}
	return c, fmt.Errorf("%s: $ref goes in a circle", c.ptr)
}

func lookup(doc map[string]any, ref string) (any, error) {
	path, local := strings.CutPrefix(ref, "#/")
	if !local {
		return nil, fmt.Errorf("$ref %q points outside this file; bundle the spec into one file first", ref)
	}
	var node any = doc
	for step := range strings.SplitSeq(path, "/") {
		step = unescape(step)
		switch parent := node.(type) {
		case map[string]any:
			next, ok := parent[step]
			if !ok {
				return nil, fmt.Errorf("$ref %q points to nothing", ref)
			}
			node = next
		case []any:
			i, err := strconv.Atoi(step)
			if err != nil || i < 0 || i >= len(parent) {
				return nil, fmt.Errorf("$ref %q points to nothing", ref)
			}
			node = parent[i]
		default:
			return nil, fmt.Errorf("$ref %q points to nothing", ref)
		}
	}
	return node, nil
}

var (
	escaper   = strings.NewReplacer("~", "~0", "/", "~1", "%", "%25")
	unescaper = strings.NewReplacer("~1", "/", "~0", "~", "%25", "%", "%7B", "{", "%7D", "}", "%7b", "{", "%7d", "}")
)

func escape(s string) string   { return escaper.Replace(s) }
func unescape(s string) string { return unescaper.Replace(s) }
