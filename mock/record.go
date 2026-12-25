package mock

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/kasidit-wansudon/openapi-mock-server/spec"
)

// recording is one answer of the real API, as a file people can read, edit and
// commit. Nothing that identifies a caller is in it.
type recording struct {
	Method  string          `json:"method"`
	URL     string          `json:"url"`
	Status  int             `json:"status"`
	Headers http.Header     `json:"headers"`
	JSON    json.RawMessage `json:"json,omitempty"`
	Body    []byte          `json:"body_base64,omitempty"`

	file string
}

var unsafe = regexp.MustCompile(`[^A-Za-z0-9]+`)

// key describes a request: method, path, query and body. API keys in the query
// are left out, so they reach no file and a replay works with any key.
func (h *Handler) key(r *http.Request, body []byte) recording {
	query := r.URL.Query()
	for _, name := range h.spec.SecretParams {
		query.Del(name)
	}
	rec := recording{Method: r.Method, URL: r.URL.EscapedPath()}
	if len(query) > 0 {
		rec.URL += "?" + query.Encode() // sorted by name
	}
	sum := sha256.New()
	fmt.Fprintf(sum, "%s %s\n", rec.Method, rec.URL)
	sum.Write(body)
	slug := strings.Trim(unsafe.ReplaceAllString(r.URL.Path, "_"), "_")
	rec.file = rec.Method + "_" + slug[:min(len(slug), 60)] + "_" + hex.EncodeToString(sum.Sum(nil))[:12] + ".json"
	rec.file = strings.ReplaceAll(rec.file, "__", "_")
	return rec
}

// notRecorded are headers that belong to one connection or one caller, or that
// this server sets itself.
var notRecorded = []string{
	"Connection", "Content-Length", "Date", "Keep-Alive", "Set-Cookie", "Trailer", "Transfer-Encoding", "Upgrade", "Vary", "Alt-Svc",
	"Strict-Transport-Security", sourceHeader,
}

func (h *Handler) save(rec recording, res *http.Response, body []byte) error {
	rec.Status, rec.Headers = res.StatusCode, res.Header.Clone()
	for _, name := range notRecorded {
		rec.Headers.Del(name)
	}
	if spec.IsJSON(res.Header.Get("Content-Type")) && json.Valid(body) {
		rec.JSON = body
	} else {
		rec.Body = body
	}
	var text bytes.Buffer
	enc := json.NewEncoder(&text)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rec); err != nil {
		return err
	}
	if err := os.MkdirAll(h.opts.Record, 0o755); err != nil {
		return err
	}
	// Two equal requests at the same time must not mix their files.
	f, err := os.CreateTemp(h.opts.Record, ".recording-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // fails after the rename, as it should
	_, err = f.Write(text.Bytes())
	if err = errors.Join(err, f.Chmod(0o644), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(h.opts.Record, rec.file))
}

// replay answers from a recording and returns false if there is none.
func (h *Handler) replay(w http.ResponseWriter, rec recording) bool {
	text, err := os.ReadFile(filepath.Join(h.opts.Replay, rec.file))
	if errors.Is(err, fs.ErrNotExist) {
		h.opts.Log.Printf("no recording of %s %s, making up an answer", rec.Method, rec.URL)
		return false
	}
	if err == nil {
		err = json.Unmarshal(text, &rec)
	}
	if err == nil && (rec.Status < 200 || rec.Status > 999) {
		err = fmt.Errorf("status %d", rec.Status)
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "the recording "+rec.file+" cannot be used: "+err.Error())
		return true
	}
	for name, values := range rec.Headers {
		w.Header()[http.CanonicalHeaderKey(name)] = values
	}
	w.Header().Set(sourceHeader, "recording")
	w.WriteHeader(rec.Status)
	_, _ = w.Write(append(rec.JSON, rec.Body...))
	return true
}

// exchange travels with a proxied request, for when the answer arrives.
type exchange struct {
	op  *spec.Operation // nil if the spec does not know the request
	rec recording
}

type exchangeKey struct{}

func withExchange(r *http.Request, op *spec.Operation, rec recording) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), exchangeKey{}, exchange{op, rec}))
}

func (h *Handler) newProxy() http.Handler {
	return &httputil.ReverseProxy{
		ErrorLog: h.opts.Log,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(h.opts.Proxy)
			p.Out.Host = h.opts.Proxy.Host
			p.Out.Header.Del("Accept-Encoding") // the transport then unpacks gzip itself
		},
		ModifyResponse: h.received,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			h.opts.Log.Printf("proxy: %v", err)
			fail(w, http.StatusBadGateway, "the real API did not answer")
		},
	}
}

// received looks at an answer of the real API on its way to the client: it is
// compared with the spec and recorded.
func (h *Handler) received(res *http.Response) error {
	res.Header.Set(sourceHeader, "proxy")
	if h.opts.CORS && res.Request.Header.Get("Origin") != "" {
		for name := range res.Header { // two sets of CORS headers make browsers refuse
			if strings.HasPrefix(name, "Access-Control-") {
				res.Header.Del(name)
			}
		}
	}
	ex, _ := res.Request.Context().Value(exchangeKey{}).(exchange)
	kind := res.Header.Get("Content-Type")
	if strings.HasPrefix(kind, "text/event-stream") || res.StatusCode == http.StatusSwitchingProtocols || h.opts.Record == "" && !spec.IsJSON(kind) {
		return nil // endless, or nothing to do
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return err
	}
	rest := res.Body
	res.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), rest), rest}
	if len(body) > maxBody {
		h.opts.Log.Printf("%s %s: too large to check or record", ex.rec.Method, ex.rec.URL)
		return nil
	}
	h.compare(ex, res.StatusCode, kind, body)
	if h.opts.Record != "" {
		if err := h.save(ex.rec, res, body); err != nil {
			h.opts.Log.Printf("record: %v", err) // the client gets its answer all the same
		}
	}
	return nil
}

// compare logs where the real API does something the spec does not say.
func (h *Handler) compare(ex exchange, status int, kind string, body []byte) {
	if ex.op == nil || !spec.IsJSON(kind) || len(body) == 0 {
		return
	}
	name := fmt.Sprintf("%s %s → %d", ex.op.Method, ex.op.Path, status)
	response, _ := pickResponse(ex.op.Responses, fmt.Sprint(status))
	if response == nil {
		h.opts.Log.Printf("%s: this status is not in the spec", name)
		return
	}
	i := slices.IndexFunc(response.Media, func(m spec.Media) bool { return spec.IsJSON(m.Type) })
	if i < 0 {
		return
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		h.opts.Log.Printf("%s: the body is not valid JSON", name)
		return
	}
	for _, p := range problems("body", "", response.Media[i].Schema.Check(value)) {
		h.opts.Log.Printf("%s differs from the spec: %s %s", name, p.Path, p.Message)
	}
}
