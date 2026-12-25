// Command mock-server serves an OpenAPI document as if the API existed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/kasidit-wansudon/openapi-mock-server/mock"
	"github.com/kasidit-wansudon/openapi-mock-server/spec"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "mock-server:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	logger := log.New(out, "", log.Ltime)
	opts := mock.Options{Log: logger}
	fs := flag.NewFlagSet("mock-server", flag.ContinueOnError)
	fs.SetOutput(out)
	file := fs.String("spec", "", "OpenAPI 3.0 or 3.1 `file`, YAML or JSON (required)")
	host := fs.String("host", "127.0.0.1", "`address` to listen on; 0.0.0.0 for other machines")
	port := fs.Int("port", 8080, "`port` to listen on")
	proxy := fs.String("proxy", "", "`URL` of the real API to pass requests to")
	delay := fs.Int("delay", 0, "`milliseconds` to wait before each answer")
	fs.BoolVar(&opts.Validate, "validate-requests", false, "answer 422 if a request does not fit the spec")
	fs.StringVar(&opts.Record, "record", "", "`directory` to save the answers of --proxy in")
	fs.StringVar(&opts.Replay, "replay", "", "`directory` with recorded answers")
	fs.BoolVar(&opts.CORS, "cors", true, "let web pages of other origins read the answers")
	fs.BoolVar(&opts.Verbose, "verbose", false, "log every request")
	fs.Uint64Var(&opts.Seed, "seed", 1, "`number` that changes the made-up data")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch {
	case fs.NArg() > 0:
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	case *file == "":
		return errors.New("--spec is missing")
	case *delay < 0:
		return errors.New("--delay cannot be negative")
	}
	opts.Delay = time.Duration(*delay) * time.Millisecond
	if *proxy != "" {
		u, err := url.Parse(*proxy)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("--proxy must be a URL like https://api.example.com")
		}
		opts.Proxy = u
	}
	if opts.Replay != "" {
		if info, err := os.Stat(opts.Replay); err != nil || !info.IsDir() {
			return fmt.Errorf("--replay: %s is not a directory", opts.Replay)
		}
	}
	s, err := spec.Load(*file)
	if err != nil {
		return err
	}
	handler, err := mock.New(s, opts)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(*host, strconv.Itoa(*port)))
	if err != nil {
		return err
	}
	for _, w := range s.Warnings {
		logger.Println("warning:", w)
	}
	logger.Printf("%s: %d operations on http://%s", s.Title, len(s.Operations), listener.Addr())
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ErrorLog: logger}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	last, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return server.Shutdown(last)
}
