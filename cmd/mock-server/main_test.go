package main

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type output struct {
	mu   sync.Mutex
	text strings.Builder
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

// Stopping the server lets a request that is under way finish.
func TestServeAndStop(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var out output
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"--spec", "../../examples/orders-api.yaml", "--port", "0", "--delay", "300"}, &out)
	}()
	var address string
	for range 500 {
		if address = regexp.MustCompile(`http://127\.0\.0\.1:\d+`).FindString(out.String()); address != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if address == "" {
		t.Fatalf("no address in %q", out.String())
	}
	time.AfterFunc(100*time.Millisecond, stop)
	res, err := http.Get(address + "/orders/7")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if body, _ := io.ReadAll(res.Body); res.StatusCode != 200 || !strings.Contains(string(body), `"id": 7`) {
		t.Errorf("%d %s", res.StatusCode, body)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestWrongFlags(t *testing.T) {
	example := "--spec ../../examples/orders-api.yaml "
	for args, want := range map[string]string{
		"":                              "--spec is missing",
		"--spec missing.yaml":           "missing.yaml",
		example + "--proxy example.com": "--proxy must be a URL",
		example + "--record x":          "record needs a proxy",
		example + "--replay missing":    "not a directory",
		example + "--delay -1":          "negative",
		example + "more":                "unexpected argument",
	} {
		if err := run(t.Context(), strings.Fields(args), io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", args, err, want)
		}
	}
}
