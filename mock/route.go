package mock

import (
	"cmp"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/kasidit-wansudon/openapi-mock-server/spec"
)

// route is one path of the spec with its operations by method.
type route struct {
	pattern *regexp.Regexp
	names   []string // of the parameters, in order
	methods map[string]*spec.Operation
}

var placeholder = regexp.MustCompile(`\{([^{}/]+)\}`)

// buildRoutes orders the paths so that the first match is the right one: OpenAPI
// wants /users/me before /users/{id}, whatever order the file has them in.
func buildRoutes(operations []*spec.Operation) []route {
	byPath := map[string]*route{}
	var paths []string
	for _, op := range operations {
		r := byPath[op.Path]
		if r == nil {
			r = &route{methods: map[string]*spec.Operation{}}
			var expr strings.Builder
			last := 0
			for _, at := range placeholder.FindAllStringSubmatchIndex(op.Path, -1) {
				expr.WriteString(regexp.QuoteMeta(op.Path[last:at[0]]) + "([^/]+?)")
				r.names = append(r.names, op.Path[at[2]:at[3]])
				last = at[1]
			}
			expr.WriteString(regexp.QuoteMeta(op.Path[last:]))
			r.pattern = regexp.MustCompile("^" + expr.String() + "$")
			byPath[op.Path] = r
			paths = append(paths, op.Path)
		}
		r.methods[op.Method] = op
	}
	slices.SortFunc(paths, func(a, b string) int {
		return cmp.Or(slices.Compare(rank(a), rank(b)), strings.Compare(a, b))
	})
	routes := make([]route, len(paths))
	for i, p := range paths {
		routes[i] = *byPath[p]
	}
	return routes
}

// rank gives each segment 0 if it is fixed, 1 if it is partly a parameter and 2
// if it is nothing but one.
func rank(path string) []int {
	var out []int
	for segment := range strings.SplitSeq(path, "/") {
		switch at := placeholder.FindStringIndex(segment); {
		case at == nil:
			out = append(out, 0)
		case at[0] == 0 && at[1] == len(segment):
			out = append(out, 2)
		default:
			out = append(out, 1)
		}
	}
	return out
}

// find matches an escaped path, so that %2F inside a parameter stays inside it.
// The path may start with the path of one of the servers in the spec.
func (h *Handler) find(path string) (*route, map[string]string) {
	candidates := []string{path}
	for _, base := range h.spec.BasePaths {
		if rest, ok := strings.CutPrefix(path, base); ok {
			candidates = append(candidates, rest)
		}
	}
	for _, p := range candidates {
		for i := range h.routes {
			r := &h.routes[i]
			m := r.pattern.FindStringSubmatch(p)
			if m == nil {
				continue
			}
			params := make(map[string]string, len(r.names))
			for j, name := range r.names {
				value, err := url.PathUnescape(m[j+1])
				if err != nil {
					value = m[j+1]
				}
				params[name] = value
			}
			return r, params
		}
	}
	return nil, nil
}
