// Package mock answers HTTP requests the way an OpenAPI document says: with
// made-up data, with recorded answers, or by asking the real API.
package mock

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kasidit-wansudon/openapi-mock-server/fake"
	"github.com/kasidit-wansudon/openapi-mock-server/spec"
)

// maxBody is the largest body that is validated, recorded or replayed.
const maxBody = 10 << 20

// sourceHeader tells the reader of a response where it came from: generated,
// example, static, recording or proxy.
const sourceHeader = "X-Mock-Source"

// Options of a Handler. The zero value generates answers and checks nothing.
type Options struct {
	Validate bool          // answer 422 if a request does not fit the spec
	Proxy    *url.URL      // ask this API instead of making up an answer
	Record   string        // directory for the answers of Proxy
	Replay   string        // directory to answer from; what is missing there is made up
	Delay    time.Duration // wait before every answer
	CORS     bool
	Verbose  bool
	Seed     uint64
	Log      *log.Logger
}

type Handler struct {
	spec   *spec.Spec
	opts   Options
	routes []route
	proxy  http.Handler
}

// New returns the handler for a spec.
func New(s *spec.Spec, opts Options) (*Handler, error) {
	switch {
	case opts.Proxy != nil && opts.Replay != "":
		return nil, errors.New("proxy and replay exclude each other")
	case opts.Record != "" && opts.Proxy == nil:
		return nil, errors.New("record needs a proxy to record from")
	}
	if opts.Log == nil {
		opts.Log = log.New(io.Discard, "", 0)
	}
	h := &Handler{spec: s, opts: opts, routes: buildRoutes(s.Operations)}
	if opts.Proxy != nil {
		h.proxy = h.newProxy()
	}
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	out := &statusWriter{ResponseWriter: w}
	h.serve(out, r)
	if h.opts.Verbose {
		h.opts.Log.Printf("%s %s → %d %s (%s)", r.Method, r.URL.EscapedPath(), out.status, out.Header().Get(sourceHeader), time.Since(started).Round(time.Millisecond))
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 || w.status < 200 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) {
	if h.opts.CORS && h.cors(w, r) {
		return
	}
	found, pathParams := h.find(r.URL.EscapedPath())
	var op *spec.Operation
	if found != nil {
		op = found.methods[r.Method]
		if op == nil && r.Method == http.MethodHead {
			op = found.methods[http.MethodGet]
		}
	}
	if op == nil && h.proxy == nil {
		if found == nil {
			fail(w, http.StatusNotFound, "the spec has no path "+r.URL.Path)
			return
		}
		w.Header().Set("Allow", strings.Join(slices.Sorted(maps.Keys(found.methods)), ", "))
		fail(w, http.StatusMethodNotAllowed, "the spec has no "+r.Method+" for this path")
		return
	}
	if op == nil {
		h.opts.Log.Printf("%s %s is not in the spec", r.Method, r.URL.EscapedPath())
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			fail(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the body is larger than %d bytes", maxBody))
		} else {
			fail(w, http.StatusBadRequest, "the body could not be read")
		}
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if h.opts.Validate && op != nil {
		if details := h.validate(op, r, pathParams, body); len(details) > 0 {
			writeJSON(w, http.StatusUnprocessableEntity, struct {
				Error   string    `json:"error"`
				Details []Problem `json:"details"`
			}{"Request validation failed", details})
			return
		}
	}
	if h.opts.Delay > 0 {
		select {
		case <-time.After(h.opts.Delay):
		case <-r.Context().Done():
			return
		}
	}
	switch {
	case h.proxy != nil:
		h.proxy.ServeHTTP(w, withExchange(r, op, h.key(r, body)))
	case h.opts.Replay != "" && h.replay(w, h.key(r, body)):
	case op.Static != nil && preferred(r) == "":
		h.static(w, op.Static)
	default:
		h.generate(w, r, op, pathParams)
	}
}

// cors allows every web page to read the made-up answers. Pages on this machine,
// where front ends are developed, may also send cookies; browsers want the exact
// origin for that. It returns true when the request was only the browser asking
// first.
func (h *Handler) cors(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || !h.opensTo(origin) {
		return false
	}
	w.Header().Add("Vary", "Origin")
	if isLocal(origin) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Credentials", "true")
	} else {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}
	w.Header().Set("Access-Control-Expose-Headers", sourceHeader+", Location, Link, ETag")
	method := r.Header.Get("Access-Control-Request-Method")
	if r.Method != http.MethodOptions || method == "" {
		return false
	}
	w.Header().Set("Access-Control-Allow-Methods", method)
	if headers := r.Header.Get("Access-Control-Request-Headers"); headers != "" {
		w.Header().Set("Access-Control-Allow-Headers", headers)
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}

// opensTo says whether this server decides about CORS for the origin. Behind a
// proxy can be an API of a private network, and any page the developer visits
// could read it through this server: there the real API decides about strangers.
func (h *Handler) opensTo(origin string) bool { return h.proxy == nil || isLocal(origin) }

func isLocal(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || strings.HasSuffix(u.Hostname(), ".localhost") || ip != nil && ip.IsLoopback()
}

func (h *Handler) static(w http.ResponseWriter, s *spec.Static) {
	w.Header().Set(sourceHeader, "static")
	for name, value := range s.Headers {
		w.Header().Set(name, value)
	}
	if !s.HasBody {
		w.WriteHeader(s.Status)
		return
	}
	if text, ok := s.Body.(string); ok && w.Header().Get("Content-Type") != "" && !spec.IsJSON(w.Header().Get("Content-Type")) {
		w.WriteHeader(s.Status)
		_, _ = io.WriteString(w, text)
		return
	}
	writeJSON(w, s.Status, s.Body)
}

// preferred reads the status a client asks for with "Prefer: code=404".
func preferred(r *http.Request) string {
	for _, part := range strings.FieldsFunc(strings.Join(r.Header.Values("Prefer"), ","), func(c rune) bool { return c == ',' || c == ';' }) {
		if code, ok := strings.CutPrefix(strings.TrimSpace(part), "code="); ok {
			return strings.Trim(code, `"`)
		}
	}
	return ""
}

func (h *Handler) generate(w http.ResponseWriter, r *http.Request, op *spec.Operation, pathParams map[string]string) {
	want := preferred(r)
	response, status := pickResponse(op.Responses, want)
	if response == nil {
		fail(w, http.StatusBadRequest, "the spec describes no response "+want+" for this operation")
		return
	}
	media := accepted(response.Media, r.Header.Get("Accept"))
	if media == nil {
		w.Header().Set(sourceHeader, "generated")
		w.WriteHeader(status)
		return
	}
	value, source := media.Example, "example"
	if !media.Given {
		source = "generated"
		if media.Schema == nil {
			w.Header().Set(sourceHeader, source)
			w.Header().Set("Content-Type", media.Type)
			w.WriteHeader(status)
			return
		}
		var err error
		if value, err = fake.New(h.seed(r), h.spec.Resolve).Value(media.Schema.Raw); err != nil {
			h.opts.Log.Printf("%s %s: cannot make a response: %v", op.Method, op.Path, err)
			fail(w, http.StatusInternalServerError, "cannot make a response from the schema: "+err.Error())
			return
		}
		value = echo(value, pathParams, media.Schema)
	}
	if err := media.Schema.Check(value); err != nil {
		// Keywords the generator does not know (not, if, contains), or a wrong example.
		first := problems("body", "", err)[0]
		h.opts.Log.Printf("%s %s: the %s response does not fit the schema: %s %s", op.Method, op.Path, source, first.Path, first.Message)
		w.Header().Set("X-Mock-Warning", "response does not fit the schema")
	}
	w.Header().Set(sourceHeader, source)
	if spec.IsJSON(media.Type) || strings.Contains(media.Type, "*") {
		if spec.IsJSON(media.Type) {
			w.Header().Set("Content-Type", media.Type)
		}
		writeJSON(w, status, value)
		return
	}
	w.Header().Set("Content-Type", media.Type)
	text, ok := value.(string)
	if !ok && strings.HasPrefix(media.Type, "text/") {
		text, ok = fmt.Sprint(value), true
	}
	if !ok {
		w.Header().Set("X-Mock-Warning", "cannot write "+media.Type+" without an example")
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text)
}

// pickResponse chooses the response for a status, or the first success.
func pickResponse(list []spec.Response, want string) (*spec.Response, int) {
	find := func(status string) *spec.Response {
		i := slices.IndexFunc(list, func(r spec.Response) bool { return r.Status == status })
		if i < 0 {
			return nil
		}
		return &list[i]
	}
	if want != "" {
		status, err := strconv.Atoi(want)
		if err != nil || status < 200 || status > 599 {
			return nil, 0
		}
		for _, name := range []string{want, want[:1] + "XX", "DEFAULT"} {
			if r := find(name); r != nil {
				return r, status
			}
		}
		return nil, 0
	}
	for i := range list { // in order of status
		if status, err := strconv.Atoi(list[i].Status); err == nil && status >= 200 && status < 300 {
			return &list[i], status
		}
	}
	for _, name := range []string{"2XX", "DEFAULT"} {
		if r := find(name); r != nil {
			return r, http.StatusOK
		}
	}
	for i := range list {
		if status, err := strconv.Atoi(list[i].Status); err == nil && status >= 200 {
			return &list[i], status
		}
	}
	return &spec.Response{}, http.StatusOK
}

// accepted picks the first media type the client takes, or simply the first.
func accepted(list []spec.Media, accept string) *spec.Media {
	for part := range strings.SplitSeq(accept, ",") {
		kind, _, _ := strings.Cut(part, ";")
		kind = strings.ToLower(strings.TrimSpace(kind))
		for i := range list {
			major, _, _ := strings.Cut(list[i].Type, "/")
			if kind == list[i].Type || kind == major+"/*" || kind == "*/*" {
				return &list[i]
			}
		}
	}
	if len(list) == 0 {
		return nil
	}
	return &list[0]
}

// seed makes equal requests give equal answers, so that a page does not change
// with every reload.
func (h *Handler) seed(r *http.Request) uint64 {
	sum := fnv.New64a()
	fmt.Fprintf(sum, "%d %s %s?%s", h.opts.Seed, r.Method, r.URL.EscapedPath(), r.URL.Query().Encode())
	return sum.Sum64()
}

// echo puts path parameters into the answer: GET /orders/42 returns the order
// with id 42. A property is replaced only if the result still fits the schema.
func echo(value any, pathParams map[string]string, schema *spec.Schema) any {
	object, ok := value.(map[string]any)
	if !ok {
		return value
	}
	object = maps.Clone(object) // it can be an example out of the spec
	for name, text := range pathParams {
		property := name
		if _, ok := object[name]; !ok && len(pathParams) == 1 && strings.HasSuffix(strings.ToLower(name), "id") {
			property = "id" // /orders/{orderId}
		}
		old, ok := object[property]
		if !ok {
			continue
		}
		object[property] = scalar(text, []string{"integer"})
		if schema.Check(object) != nil {
			if object[property] = text; schema.Check(object) != nil {
				object[property] = old
			}
		}
	}
	return object
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_, _ = w.Write(b.Bytes())
}
