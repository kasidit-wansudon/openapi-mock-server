package mock

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kasidit-wansudon/openapi-mock-server/spec"
)

func load(t *testing.T, text string) *spec.Spec {
	t.Helper()
	if text == "" {
		s, err := spec.Load("../examples/orders-api.yaml")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s, err := spec.Parse([]byte("openapi: 3.0.3\n" + text))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func handler(t *testing.T, text string, opts Options) *Handler {
	t.Helper()
	h, err := New(load(t, text), opts)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// send makes a request. A body is sent as JSON unless a header says otherwise.
func send(h http.Handler, method, target, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestRouting(t *testing.T) {
	op := func(id string) string { return "{get: {x-mock-response: {body: " + id + "}}}" }
	h := handler(t, "servers: [{url: 'https://api.example.com/v1'}]\npaths:\n"+
		"  /users/{id}: "+op("one")+"\n  /users/me: "+op("me")+"\n  /{any}/me: "+op("any")+"\n"+
		"  /files/{name}.json: "+op("json")+"\n  /files/{name}: "+op("file")+"\n  /a.b: "+op("dot")+"\n  /r/{from}...{to}: "+op("range")+"\n", Options{})
	for target, want := range map[string]string{
		"/users/7": "one", "/users/me": "me", "/teams/me": "any", "/v1/users/me": "me",
		"/files/a%2Fb": "file", "/files/x.json": "json", "/a.b": "dot", "/r/1...5": "range",
		"/aXb": "", "/users": "", "/users/7/x": "", "/v2/users/7": "", "/v1x/users/7": "",
	} {
		w := send(h, "GET", target, "")
		var got string
		if w.Code == 200 {
			_ = json.Unmarshal(w.Body.Bytes(), &got)
		} else if w.Code != 404 {
			t.Errorf("%s: status %d", target, w.Code)
		}
		if got != want {
			t.Errorf("%s went to %q, want %q", target, got, want)
		}
	}
	if w := send(h, "POST", "/users/7", ""); w.Code != 405 || w.Header().Get("Allow") != "GET" {
		t.Errorf("wrong method: %d, Allow %q", w.Code, w.Header().Get("Allow"))
	}
}

func TestAnswers(t *testing.T) {
	h := handler(t, "", Options{})
	first := send(h, "GET", "/orders/42", "")
	var order map[string]any
	if err := json.Unmarshal(first.Body.Bytes(), &order); err != nil || order["id"] != 42.0 {
		t.Errorf("GET /orders/42: %v %s", err, first.Body)
	}
	if again := send(h, "GET", "/orders/42", ""); again.Body.String() != first.Body.String() {
		t.Error("the same request got another answer")
	}
	if w := send(h, "GET", "/orders/abc", ""); w.Code != 200 || w.Header().Get("X-Mock-Warning") != "" || strings.Contains(w.Body.String(), "abc") {
		t.Errorf("an id of the wrong type got into the answer: %v %s", w.Header(), w.Body)
	}
	if other := send(h, "GET", "/orders?page=2", ""); other.Body.String() == send(h, "GET", "/orders?page=3", "").Body.String() {
		t.Error("two pages of a list are the same")
	}
	if other := send(handler(t, "", Options{Seed: 5}), "GET", "/orders/42", ""); other.Body.String() == first.Body.String() {
		t.Error("another seed changed nothing")
	}
	for _, tc := range []struct {
		method, target, prefer string
		status                 int
		source                 string
	}{
		{"POST", "/orders", "", 201, "generated"},
		{"DELETE", "/orders/1", "", 204, "generated"},
		{"GET", "/orders/1", "code=404", 404, "example"},
		{"GET", "/orders/1", "return=minimal, code=404", 404, "example"},
		{"GET", "/orders/1", "code=418", 400, ""},
		{"GET", "/orders/1", "code=abc", 400, ""},
		{"POST", "/auth/login", "", 200, "static"},
		{"HEAD", "/orders/1", "", 200, "generated"},
	} {
		w := send(h, tc.method, tc.target, "", "Prefer", tc.prefer)
		if w.Code != tc.status || w.Header().Get(sourceHeader) != tc.source {
			t.Errorf("%s %s, Prefer %q: %d from %q, want %d from %q", tc.method, tc.target, tc.prefer, w.Code, w.Header().Get(sourceHeader), tc.status, tc.source)
		}
	}
}

// The id from the path goes into a copy: the example belongs to the spec, which
// all requests share.
func TestExampleOfASchemaStaysAsItIs(t *testing.T) {
	h := handler(t, `
paths:
  /orders/{id}: {get: {responses: {"200": {content: {application/json: {schema: {$ref: '#/components/schemas/Order'}}}}}}}
  /last: {get: {responses: {"200": {content: {application/json: {schema: {$ref: '#/components/schemas/Order'}}}}}}}
components: {schemas: {Order: {type: object, properties: {id: {type: integer}}, example: {id: 1}}}}
`, Options{})
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if w := send(h, "GET", fmt.Sprintf("/orders/%d", 100+i), ""); !strings.Contains(w.Body.String(), fmt.Sprintf(`"id": %d`, 100+i)) {
				t.Errorf("order %d: %s", 100+i, w.Body)
			}
		}()
	}
	wg.Wait()
	if w := send(h, "GET", "/last", ""); !strings.Contains(w.Body.String(), `"id": 1`+"\n") {
		t.Errorf("the example has changed: %s", w.Body)
	}
}

func TestStatusRanges(t *testing.T) {
	h := handler(t, "paths: {/x: {get: {responses: {4XX: {content: {application/json: {example: range}}}, default: {content: {application/json: {example: rest}}}}}}}", Options{})
	for code, want := range map[string]string{"404": "range", "503": "rest"} {
		if w := send(h, "GET", "/x", "", "Prefer", "code="+code); fmt.Sprint(w.Code) != code || strings.TrimSpace(w.Body.String()) != `"`+want+`"` {
			t.Errorf("code=%s: %d %s", code, w.Code, w.Body)
		}
	}
}

func TestMediaTypes(t *testing.T) {
	h := handler(t, `
paths:
  /x:
    get:
      responses:
        default:
          content:
            text/csv: {example: "a,b"}
            application/problem+json: {schema: {type: object, properties: {title: {type: string}}}}
            application/xml: {schema: {type: object}}
  /wrong:
    get: {responses: {2XX: {content: {application/json: {example: {n: text}, schema: {type: object, properties: {n: {type: integer}}}}}}}}
`, Options{})
	for accept, want := range map[string]string{"": "application/problem+json", "*/*": "application/problem+json", "text/*;q=0.5": "text/csv", "image/png, application/xml": "application/xml"} {
		if got := send(h, "GET", "/x", "", "Accept", accept).Header().Get("Content-Type"); got != want {
			t.Errorf("Accept %q gave %q, want %q", accept, got, want)
		}
	}
	if w := send(h, "GET", "/x", "", "Accept", "text/csv"); w.Body.String() != "a,b" {
		t.Errorf("csv: %q", w.Body)
	}
	if send(h, "GET", "/x", "", "Accept", "application/xml").Header().Get("X-Mock-Warning") == "" {
		t.Error("an empty XML answer without a warning")
	}
	if send(h, "GET", "/wrong", "").Header().Get("X-Mock-Warning") == "" {
		t.Error("an example that contradicts its schema without a warning")
	}
}

const everything = `
components: {schemas: {Number: {type: integer}}}
paths:
  /p/{id}:
    post:
      parameters:
        - {name: id, in: path, required: true, schema: {type: integer}}
        - {name: tags, in: query, schema: {type: array, maxItems: 2, items: {type: integer}}}
        - {name: csv, in: query, explode: false, schema: {type: array, items: {type: boolean}}}
        - {name: pipe, in: query, style: pipeDelimited, explode: false, schema: {type: array, items: {type: integer}}}
        - {name: filter, in: query, style: deepObject, schema: {type: object, additionalProperties: false, properties: {min: {type: integer}}}}
        - {name: json, in: query, content: {application/json: {schema: {type: object, required: [a]}}}}
        - {name: either, in: query, schema: {oneOf: [{type: integer}, {type: string, format: date}]}}
        - {name: all, in: query, schema: {allOf: [{$ref: '#/components/schemas/Number'}, {minimum: 3}]}}
        - {name: ref, in: query, schema: {$ref: '#/components/schemas/Number', maximum: 1}}
        - {name: need, in: query, required: true, schema: {type: string}}
        - {name: X-Trace, in: header, schema: {type: array, items: {type: integer}}}
        - {name: X-Kind, in: header, schema: {type: array, items: {enum: [a, b]}}}
        - {name: Authorization, in: header, required: true, schema: {type: string}}
        - {name: sid, in: cookie, schema: {type: string, minLength: 3}}
      requestBody:
        content:
          application/json:
            schema:
              type: object
              required: [name]
              additionalProperties: false
              properties:
                name: {type: string, nullable: true, maxLength: 3}
                items: {type: array, items: {type: object, required: [sku], properties: {n: {type: integer, minimum: 1}}}}
                kind: {oneOf: [{type: integer}, {type: boolean}]}
                not_a: {not: {const: a}}
          application/x-www-form-urlencoded:
            schema: {type: object, properties: {n: {type: integer}, many: {type: array, items: {type: integer}}}}
      responses: {"200": {description: ok}}
`

func TestValidation(t *testing.T) {
	h := handler(t, everything, Options{Validate: true})
	for _, tc := range []struct{ query, header, body, want string }{
		{"", "", "", ""},
		{"tags=1&tags=2&csv=true,false&pipe=1|2&filter[min]=3&json={\"a\":1}&either=2026-01-02", "", "", ""},
		{"all=3&ref=2", "", "", ""}, // 3.0 ignores what stands next to a $ref
		{"all=2", "", "", "query all must be at least 3"},
		{"tags=1&tags=x", "", "", "query tags[1] must be an integer, got string"},
		{"tags=1&tags=2&tags=3", "", "", "query tags must have at most 2 items, has 3"},
		{"csv=true,maybe", "", "", "query csv[1] must be a boolean, got string"},
		{"filter[min]=x&filter[max]=1", "", "", "query filter.max unknown field; query filter.min must be an integer, got string"},
		{"json={", "", "", "query json is not valid JSON"},
		{"either=never", "", "", "query either matches none of the alternatives"},
		{"need=again", "", "", "query need is given more than once"},
		{"", "X-Trace: 1, 2", "", ""},
		{"", "X-Kind: a, b", "", ""},
		{"", "", `{"name":"a","not_a":"a"}`, "body not_a is ruled out by the schema"},
		{"", "X-Trace: 1, b", "", "header X-Trace[1] must be an integer, got string"},
		{"", "Cookie: sid=ab", "", "cookie sid must have at least 3 characters, has 2"},
		{"", "", `{"name":null}`, ""},
		{"", "", `{"name":"long","x":1}`, "body name must have at most 3 characters, has 4; body x unknown field"},
		{"", "", `{"items":[{"sku":1},{"n":0}]}`, "body items[1].n must be at least 1; body items[1].sku required field missing; body name required field missing"},
		{"", "", `{"name":"a","kind":"x"}`, "body kind matches none of the alternatives"},
		{"tags=1e1000001", "", "", "query tags[0] must be an integer, got string"}, // makes the schema library panic
		{"json={\"a\":1e1000001}", "", "", "query json is not valid JSON"},
		{"", "", `{"name":"a","kind":[{"n":-1E-1000001}]}`, "body  is not valid JSON: the number -1E-1000001 is out of range"},
		{"", "", `{"name":"a","kind":1` + strings.Repeat("0", 2000) + `}`, "body  is not valid JSON: the number 10000000000000000000 is out of range"},
		{"", "", `{"name":`, "body  is not valid JSON"},
		{"", "", `{"name":"a"} {}`, "body  is not valid JSON"},
		{"", "Content-Type: text/plain", "hello", `header Content-Type must be application/json or application/x-www-form-urlencoded, got "text/plain"`},
		{"", "Content-Type: application/x-www-form-urlencoded", "n=1&many=1&many=2", ""},
		{"", "Content-Type: application/x-www-form-urlencoded", "n=x&many=1", "body n must be an integer, got string"},
	} {
		headers := []string{"X-Unused", ""}
		if name, value, ok := strings.Cut(tc.header, ": "); ok {
			headers = []string{name, value}
		}
		target := "/p/1?need=x&" + strings.NewReplacer("{", "%7B", "}", "%7D", `"`, "%22", "|", "%7C").Replace(tc.query)
		w := send(h, "POST", target, tc.body, headers...)
		var answer struct{ Details []Problem }
		_ = json.Unmarshal(w.Body.Bytes(), &answer)
		var got []string
		for _, p := range answer.Details {
			got = append(got, p.Location+" "+p.Path+" "+p.Message)
		}
		text := strings.Join(got, "; ")
		if (w.Code == 422) != (tc.want != "") || !strings.HasPrefix(text, tc.want) {
			t.Errorf("%s %s %s\n got %d %s\nwant %s", tc.query, tc.header, tc.body, w.Code, text, tc.want)
		}
	}
	if w := send(h, "POST", "/p/x", ""); w.Code != 422 || strings.Count(w.Body.String(), "location") != 2 {
		t.Errorf("a wrong and a missing parameter: %s", w.Body)
	}
	if w := send(handler(t, "", Options{Validate: true}), "POST", "/orders", ""); w.Code != 422 || !strings.Contains(w.Body.String(), "required body missing") {
		t.Errorf("no body: %d %s", w.Code, w.Body)
	}
	if w := send(handler(t, everything, Options{}), "POST", "/p/x", "{"); w.Code != 200 {
		t.Errorf("validation is off by default: %d", w.Code)
	}
}

func TestBodyLimit(t *testing.T) {
	if w := send(handler(t, "", Options{}), "POST", "/orders", strings.Repeat(" ", maxBody+1)); w.Code != 413 {
		t.Errorf("status %d", w.Code)
	}
}

func TestCORS(t *testing.T) {
	h := handler(t, "", Options{CORS: true, Validate: true})
	w := send(h, "OPTIONS", "/orders", "", "Origin", "http://localhost:5173", "Access-Control-Request-Method", "POST", "Access-Control-Request-Headers", "content-type, x-a")
	if w.Code != 204 || w.Header().Get("Access-Control-Allow-Methods") != "POST" || w.Header().Get("Access-Control-Allow-Headers") != "content-type, x-a" {
		t.Errorf("preflight: %d %v", w.Code, w.Header())
	}
	for origin, credentials := range map[string]bool{
		"http://localhost:5173": true, "http://127.0.0.1": true, "http://[::1]:3000": true, "http://app.localhost:3000": true,
		"https://evil.example": false, "https://localhost.evil.example": false, "null": false,
	} {
		w := send(h, "GET", "/orders?page=0", "", "Origin", origin) // errors must be readable too
		want := "*"
		if credentials {
			want = origin
		}
		if w.Code != 422 || w.Header().Get("Access-Control-Allow-Origin") != want || (w.Header().Get("Access-Control-Allow-Credentials") == "true") != credentials {
			t.Errorf("%s: %d %v", origin, w.Code, w.Header())
		}
	}
	if w := send(handler(t, "", Options{}), "GET", "/orders", "", "Origin", "http://localhost"); w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("CORS is off, the header is there")
	}
}

// Any page the developer visits can send requests to this server. What it proxies
// may be reachable from this machine only, so the real API decides who reads it.
func TestProxyDoesNotOpenTheAPIToStrangers(t *testing.T) {
	h := handler(t, keyed, Options{CORS: true, Validate: true, Proxy: api(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "127.0.0.1:") { // most servers choose the site by this name
			t.Errorf("the real API was called %q", r.Host)
		}
		if r.Header.Get("Origin") == "https://partner.example" {
			w.Header().Set("Access-Control-Allow-Origin", "https://partner.example")
		}
		w.WriteHeader(299)
	})})
	for origin, allowed := range map[string]string{
		"https://evil.example": "", "https://partner.example": "https://partner.example", "http://localhost:3000": "http://localhost:3000",
	} {
		w := send(h, "GET", "/things/1", "", "Origin", origin)
		if got := w.Header().Get("Access-Control-Allow-Origin"); w.Code != 299 || got != allowed {
			t.Errorf("%s: %d, allowed for %q, want %q", origin, w.Code, got, allowed)
		}
	}
	if w := send(h, "OPTIONS", "/things/1", "", "Origin", "https://evil.example", "Access-Control-Request-Method", "PUT"); w.Code != 299 {
		t.Errorf("the preflight did not reach the real API: %d", w.Code)
	}
	if w := send(h, "GET", "/not/in/the/spec", ""); w.Code != 299 { // there is nothing to validate it with
		t.Errorf("a path the spec does not know: %d", w.Code)
	}
}

func TestDelayEndsWithTheClient(t *testing.T) {
	h := handler(t, "", Options{Delay: time.Hour})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/orders", nil).WithContext(ctx))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting although the client has left")
	}
	started := time.Now()
	send(handler(t, "", Options{Delay: 30 * time.Millisecond}), "GET", "/orders", "")
	if waited := time.Since(started); waited < 30*time.Millisecond {
		t.Errorf("waited only %s", waited)
	}
}

// api is the real API of these tests.
func api(t *testing.T, answer http.HandlerFunc) *url.URL {
	t.Helper()
	server := httptest.NewServer(answer)
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL + "/v1")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

const keyed = `
paths:
  /things/{id}: {get: {responses: {"200": {content: {application/json: {schema: {type: object, required: [n], properties: {n: {type: integer}}}}}}}}}
  /things: {post: {responses: {"200": {description: ok}}}}
components: {securitySchemes: {k: {type: apiKey, in: query, name: api_key}}}
`

func TestRecordThenReplay(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "recordings")
	var logged bytes.Buffer
	real := api(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/logo" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte{0, 1, 2, 0xff})
			return
		}
		if r.URL.Query().Get("api_key") != "k-secret" || r.Header.Get("Authorization") != "Bearer b-secret" {
			t.Errorf("the API did not get the credentials: %s %v", r.URL, r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Set-Cookie", "session=c-secret")
		w.Header().Set("Access-Control-Allow-Origin", "https://app.example.com")
		w.Header().Set("X-Total", "7")
		zip := gzip.NewWriter(w)
		body, _ := io.ReadAll(r.Body)
		_, _ = fmt.Fprintf(zip, `{"path":%q,"sent":%q,"big":12345678901234567890,"html":"<b>"}`, r.URL.Path, body)
		_ = zip.Close()
	})
	server := httptest.NewServer(handler(t, keyed, Options{Proxy: real, Record: dir, CORS: true, Log: log.New(&logged, "", 0)}))
	defer server.Close()
	ask := func(method, target, body string) (*http.Response, string) {
		req, _ := http.NewRequest(method, server.URL+target, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer b-secret")
		req.Header.Set("Origin", "http://localhost:3000")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		text, _ := io.ReadAll(res.Body)
		return res, string(text)
	}
	res, live := ask("GET", "/things/a%2Fb?z=1&a=2&api_key=k-secret", "")
	if origins := res.Header.Values("Access-Control-Allow-Origin"); len(origins) != 1 || origins[0] != "http://localhost:3000" {
		t.Errorf("CORS headers of two servers: %q", origins)
	}
	if res.Header.Get(sourceHeader) != "proxy" || !strings.Contains(live, `"/v1/things/a/b"`) {
		t.Errorf("proxied: %v %s", res.Header, live)
	}
	ask("POST", "/things?api_key=k-secret", "one")
	ask("POST", "/things?api_key=k-secret", "two")
	ask("GET", "/logo", "")

	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(files) != 4 {
		t.Errorf("recordings: %q", files)
	}
	for _, file := range files {
		if text, _ := os.ReadFile(file); strings.Contains(string(text)+file, "secret") {
			t.Errorf("%s holds a secret:\n%s", file, text)
		}
	}
	if !strings.Contains(logged.String(), "GET /things/{id} → 200 differs from the spec: n required field missing") {
		t.Errorf("log: %s", logged.String())
	}

	h := handler(t, keyed, Options{Replay: dir})
	w := send(h, "GET", "/things/a%2Fb?a=2&api_key=another&z=1", "") // other order, other key
	var a, b bytes.Buffer
	if json.Compact(&a, []byte(live)) != nil || json.Compact(&b, w.Body.Bytes()) != nil || a.String() != b.String() {
		t.Errorf("replayed %s\nwant %s", w.Body, live)
	}
	if w.Header().Get(sourceHeader) != "recording" || w.Header().Get("X-Total") != "7" || w.Header().Get("Content-Encoding") != "" {
		t.Errorf("replayed headers: %v", w.Header())
	}
	if w := send(h, "POST", "/things", "two"); !strings.Contains(w.Body.String(), `"two"`) {
		t.Errorf("the body decides which recording is used: %s", w.Body)
	}
	if w := send(h, "GET", "/things/other", ""); w.Code != 200 || w.Header().Get(sourceHeader) != "generated" {
		t.Errorf("without a recording: %d %v", w.Code, w.Header())
	}
	for _, damaged := range []string{"{", `{"status": 20}`} {
		for _, file := range files {
			if err := os.WriteFile(file, []byte(damaged), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if w := send(h, "POST", "/things", "two"); w.Code != 500 || !strings.Contains(w.Body.String(), "POST_things_") {
			t.Errorf("a damaged recording: %d %s", w.Code, w.Body)
		}
	}
}

func TestBinaryRecording(t *testing.T) {
	dir := t.TempDir()
	want := []byte{0, 1, 2, 0xff}
	h := handler(t, "paths: {/logo: {get: {responses: {}}}}", Options{Record: dir, Proxy: api(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(203)
		_, _ = w.Write(want)
	})})
	send(h, "GET", "/logo", "")
	w := send(handler(t, "paths: {/logo: {get: {responses: {}}}}", Options{Replay: dir}), "GET", "/logo", "")
	if w.Code != 203 || !bytes.Equal(w.Body.Bytes(), want) || w.Header().Get("Content-Type") != "image/png" {
		t.Errorf("%d %v %v", w.Code, w.Header(), w.Body.Bytes())
	}
}

// Neither may be recorded: one is too large to keep whole, the other never ends.
func TestLargeAndEndlessAnswersPassThrough(t *testing.T) {
	dir := t.TempDir()
	server := httptest.NewServer(handler(t, keyed, Options{Record: dir, Proxy: api(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/large") {
			_, _ = w.Write(make([]byte, maxBody+10))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: 1\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})}))
	defer server.Close()
	res, err := http.Get(server.URL + "/large")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := io.Copy(io.Discard, res.Body); n != maxBody+10 || err != nil {
		t.Errorf("%d bytes arrived, %v", n, err)
	}
	_ = res.Body.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/events", nil)
	if res, err = http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	}
	event := make([]byte, 7)
	if _, err := io.ReadFull(res.Body, event); err != nil || string(event) != "data: 1" {
		t.Errorf("event %q, %v", event, err)
	}
	cancel()
	_ = res.Body.Close()
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Errorf("recorded: %v", files)
	}
}

func TestParallelRecordingsStayWhole(t *testing.T) {
	dir := t.TempDir()
	h := handler(t, keyed, Options{Record: dir, Proxy: api(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"n":1,"fill":%q}`, strings.Repeat("x", 50_000))
	})})
	replay := handler(t, keyed, Options{Replay: dir})
	send(h, "GET", "/things/1", "")
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(2)
		go func() { defer wg.Done(); send(h, "GET", "/things/1", "") }()
		go func() {
			defer wg.Done()
			if w := send(replay, "GET", "/things/1", ""); w.Code != 200 || w.Header().Get(sourceHeader) != "recording" {
				t.Errorf("read half a recording: %d", w.Code)
			}
		}()
	}
	wg.Wait()
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("%d files, want one", len(files))
	}
}

func TestProxyFailure(t *testing.T) {
	gone := httptest.NewServer(nil)
	target, _ := url.Parse(gone.URL)
	gone.Close()
	w := send(handler(t, keyed, Options{Proxy: target}), "GET", "/things/1", "")
	if w.Code != 502 || strings.Contains(w.Body.String(), target.Host) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if _, err := New(load(t, keyed), Options{Record: "x"}); err == nil {
		t.Error("record without proxy")
	}
	if _, err := New(load(t, keyed), Options{Proxy: target, Replay: "x"}); err == nil {
		t.Error("proxy and replay at once")
	}
}

// A line break in a path must not start a new line in the log.
func TestLogStaysOnOneLine(t *testing.T) {
	var logged bytes.Buffer
	send(handler(t, "", Options{Verbose: true, Log: log.New(&logged, "", 0)}), "GET", "/x%0Afake%20entry", "")
	if strings.Count(logged.String(), "\n") != 1 {
		t.Errorf("%q", logged.String())
	}
}
