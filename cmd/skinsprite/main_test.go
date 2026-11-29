package main

// Tests for the process lifecycle: flag parsing, the single start-up line, and
// the fact that cancelling the context performs a graceful shutdown. Fixtures
// are generated here; nothing captured or downloaded is involved.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a bytes.Buffer safe for concurrent use, because the server's
// goroutine writes the start-up line while the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startServer runs the command on an ephemeral port and waits until its health
// endpoint answers, then returns the address and a cancel function.
func startServer(t *testing.T) (addr string, log *syncBuffer, stop func()) {
	t.Helper()
	log = &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"-addr", "127.0.0.1:0"}, log) }()

	// The listen address is only known after the process logs it; with ":0" the
	// kernel picks the port, so the line is the only way to learn it.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if a := addressFromLog(t, log.String()); a != "" {
			addr = a
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if addr == "" {
		cancel()
		t.Fatalf("server did not log a listen address; log = %q", log.String())
	}

	resp, err := http.Get("http://" + addr + "/healthz")
	if err != nil {
		cancel()
		t.Fatalf("health check: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("health check status = %d", resp.StatusCode)
	}

	return addr, log, cancel
}

// addressFromLog extracts the addr field of the start-up line, or "" if it is
// not there yet.
func addressFromLog(t *testing.T, log string) string {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(log), "\n") {
		if line == "" {
			continue
		}
		var entry struct {
			Msg  string `json:"msg"`
			Addr string `json:"addr"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if entry.Msg == "listening" {
			return entry.Addr
		}
	}
	return ""
}

func TestRunLogsOneStructuredStartupLine(t *testing.T) {
	addr, log, stop := startServer(t)
	defer stop()

	if addr == "" {
		t.Fatal("empty listen address")
	}
	var listening int
	for _, line := range strings.Split(strings.TrimSpace(log.String()), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Errorf("log line is not JSON: %q", line)
			continue
		}
		if entry["msg"] == "listening" {
			listening++
			if entry["service"] != "skinsprite" {
				t.Errorf("start-up line lacks the service field: %v", entry)
			}
			if _, ok := entry["max_upload_bytes"]; !ok {
				t.Errorf("start-up line does not report the upload cap: %v", entry)
			}
		}
	}
	if listening != 1 {
		t.Errorf("saw %d start-up lines, want exactly 1", listening)
	}
}

func TestRunShutsDownOnContextCancel(t *testing.T) {
	addr, log, stop := startServer(t)

	stop()
	// Shutdown is asynchronous; poll the listener rather than sleeping a fixed
	// amount, so the test is neither flaky nor slow.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		client := &http.Client{Timeout: 200 * time.Millisecond}
		resp, err := client.Get("http://" + addr + "/healthz")
		if err != nil {
			// The listener is gone. The shutdown line must be there too.
			if !strings.Contains(log.String(), `"msg":"shutting down"`) {
				t.Errorf("listener closed without a shutdown log line; log = %q", log.String())
			}
			return
		}
		resp.Body.Close()
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("server still answering after the context was cancelled")
}

// TestDefaultListenAddressIsLoopback pins the pair the READMEs document: the
// binary must bind 127.0.0.1:8080 by default, not every interface. The endpoint
// is unauthenticated, so ":8080" would expose it on the network; this is a
// security-relevant default and the docs and code must not drift.
func TestDefaultListenAddressIsLoopback(t *testing.T) {
	opts, err := parseFlags(nil, io.Discard)
	if err != nil {
		t.Fatalf("parseFlags(nil): %v", err)
	}
	if got, want := opts.addr, "127.0.0.1:8080"; got != want {
		t.Errorf("default -addr = %q, want %q (README.md and README-EN.md document the loopback address)", got, want)
	}
	// An explicit -addr must still win.
	opts, err = parseFlags([]string{"-addr", ":9000"}, io.Discard)
	if err != nil {
		t.Fatalf("parseFlags(-addr :9000): %v", err)
	}
	if got, want := opts.addr, ":9000"; got != want {
		t.Errorf("-addr = %q, want %q", got, want)
	}
}

// TestServerHeaderCapIsBounded checks the one net/http setting that is not
// covered by starting the server: MaxHeaderBytes. The handler scans
// If-None-Match in place, so a large header is not amplification, but the
// service has no reason to accept megabyte headers and the cap should be well
// below net/http's 1 MiB default.
func TestServerHeaderCapIsBounded(t *testing.T) {
	if maxHeaderBytes <= 0 || maxHeaderBytes > 1<<20 {
		t.Errorf("maxHeaderBytes = %d, want a positive value no larger than 1 MiB", maxHeaderBytes)
	}
}

func TestRunRejectsBadFlags(t *testing.T) {
	cases := map[string][]string{
		"unknown flag":    {"-nope"},
		"zero upload cap": {"-max-upload", "0"},
		"negative cap":    {"-max-upload", "-1"},
		"non-numeric cap": {"-max-upload", "lots"},
		"stray argument":  {"extra"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			err := run(context.Background(), args, io.Discard)
			if err == nil {
				t.Fatalf("run(%q) returned no error", args)
			}
		})
	}
}

func TestRunHelpIsNotAnError(t *testing.T) {
	for _, args := range [][]string{{"-h"}, {"-help"}, {"--help"}} {
		err := run(context.Background(), args, io.Discard)
		if !errors.Is(err, flag.ErrHelp) {
			t.Errorf("run(%q) = %v, want flag.ErrHelp", args, err)
		}
	}
}

func TestByteSizeSet(t *testing.T) {
	cases := map[string]int64{
		"0":       0,
		"1":       1,
		"1048576": 1048576,
		"1KiB":    1 << 10,
		"512kib":  512 << 10,
		"1MiB":    1 << 20,
		"2MiB":    2 << 20,
		" 3 MiB ": 3 << 20,
		"1B":      1,
		"1KB":     1000,
		"1MB":     1000 * 1000,
		"1024":    1024,
		"2g":      2 << 30,
	}
	for in, want := range cases {
		var b byteSize
		if err := b.Set(in); err != nil {
			t.Errorf("Set(%q) returned %v", in, err)
			continue
		}
		if int64(b) != want {
			t.Errorf("Set(%q) = %d, want %d", in, int64(b), want)
		}
	}
}

func TestByteSizeSetRejects(t *testing.T) {
	for _, in := range []string{"", "  ", "abc", "1.5MiB", "-1", "1XiB", "12x"} {
		var b byteSize
		if err := b.Set(in); err == nil {
			t.Errorf("Set(%q) was accepted as %d, want an error", in, int64(b))
		}
	}
}

func TestByteSizeStringIsTheRawByteCount(t *testing.T) {
	// The flag package prints the default through String; a human-readable form
	// there would suggest the flag does not take a plain number.
	b := byteSize(1 << 20)
	if got := b.String(); got != "1048576" {
		t.Errorf("String() = %q, want %q", got, "1048576")
	}
}
