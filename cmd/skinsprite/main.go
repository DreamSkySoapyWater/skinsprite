// Command skinsprite serves the Minecraft-skin-to-sprite converter: one JSON
// API endpoint, one health probe, and the embedded browser UI.
//
// The whole service is a single static binary with no dependencies outside the
// Go standard library (the project's measured-facts notes). There are three
// knobs: the listen address (-addr), the upload cap (-max-upload) and the
// translation/brand override directory (-i18n-dir).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/DreamSkySoapyWater/skinsprite/internal/httpapi"
	"github.com/DreamSkySoapyWater/skinsprite/internal/i18n"
)

// defaultAddr is the address the server binds when -addr is not given. It is
// loopback-only on purpose: the endpoint is unauthenticated, so a default of
// ":8080" would expose an image-conversion service on every interface of the
// host. A deployment behind nginx (the documented setup) passes -addr anyway.
const defaultAddr = "127.0.0.1:8080"

// Server timeouts. net/http defaults every one of these to zero, i.e. "no
// timeout at all", which lets a single slow or half-open client hold a
// connection (and the goroutine and buffers behind it) for ever. The values are
// deliberately modest: the largest thing this service ever sends is a ~2 KB
// sprite, so 30s of write time is already two orders of magnitude of slack.
const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 15 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 60 * time.Second
	shutdownGrace     = 10 * time.Second

	// maxHeaderBytes bounds the request header. The handler never allocates per
	// If-None-Match candidate, so a large header is not amplification, but this
	// service has no use for one: a real browser sends a few hundred bytes.
	maxHeaderBytes = 64 << 10
)

func main() {
	// The signal context lives here, not in run, so run can be exercised with
	// an explicit cancellation and the shutdown path stays testable.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Restore the default handler as soon as the first signal arrives. Without
	// this the graceful-shutdown window would also swallow a second Ctrl-C, and
	// an operator with a stuck request would have no way to kill the process
	// short of SIGKILL.
	go func() {
		<-ctx.Done()
		stop()
	}()

	if err := run(ctx, os.Args[1:], os.Stderr); err != nil {
		// Asking for help is not a failure: the flag package reports it as an
		// error sentinel, and a non-zero exit would break "-h | grep".
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		// Before the logger exists a start-up problem can only go to stderr.
		fmt.Fprintf(os.Stderr, "skinsprite: %v\n", err)
		os.Exit(1)
	}
}

// options is the parsed command line.
type options struct {
	addr      string
	maxUpload byteSize
	i18nDir   string
}

// parseFlags parses args into options. It is separate from run so tests can
// assert the default listen address without starting a listener: the READMEs
// document a loopback-only default, and that pair must not drift.
func parseFlags(args []string, stderr io.Writer) (options, error) {
	fs := flag.NewFlagSet("skinsprite", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: %s [flags]\n\n", fs.Name())
		fs.PrintDefaults()
	}

	opts := options{maxUpload: byteSize(httpapi.DefaultMaxUpload)}
	fs.StringVar(&opts.addr, "addr", defaultAddr, "TCP listen address (host:port; the port may be 0 to pick a free one)")
	fs.Var(&opts.maxUpload, "max-upload", "largest accepted skin PNG, as bytes or with a B/KiB/MiB suffix")
	fs.StringVar(&opts.i18nDir, "i18n-dir", "", "directory of translation overrides (zh.json, zh-TW.json, en.json, ja.json) and brand files; empty means built-in text only")
	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	if fs.NArg() > 0 {
		return options{}, fmt.Errorf("unexpected argument %q: this command takes flags only", fs.Arg(0))
	}
	if opts.maxUpload <= 0 {
		return options{}, errors.New("-max-upload must be greater than zero")
	}
	return opts, nil
}

// run parses the flags, serves until ctx is cancelled, and shuts down
// gracefully. It returns nil on a clean shutdown.
func run(ctx context.Context, args []string, stderr io.Writer) error {
	opts, err := parseFlags(args, stderr)
	if err != nil {
		return err
	}
	addr, maxUpload := opts.addr, opts.maxUpload

	// Catalogue and brand overrides are read once, before the listener opens:
	// a bad override file is a start-up error, not a surprise on the first
	// request that needs it.
	if err := i18n.Load(opts.i18nDir); err != nil {
		return err
	}
	brand, err := i18n.LoadBrand(opts.i18nDir)
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	logger = logger.With("service", "skinsprite")

	handler := httpapi.New(httpapi.Config{MaxUpload: int64(maxUpload), Brand: brand})
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		// A generous-but-bounded header cap. net/http's default is 1 MiB; the
		// handler scans If-None-Match in place, so a large header is cheap, but
		// there is no reason for this service to accept one at all.
		MaxHeaderBytes: maxHeaderBytes,
		// Malformed-request and panic lines from net/http go through slog too,
		// so every line this process writes has the same shape.
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	// Listen before serving so the start-up line can report the address that
	// was actually bound (with ":0" the kernel chooses the port).
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %q: %w", addr, err)
	}

	// Exactly one structured start-up line. There is no per-request logging:
	// this service is meant to sit behind a reverse proxy that already has an
	// access log, and a line per request would dwarf the work being logged.
	logger.Info("listening",
		"addr", ln.Addr().String(),
		"max_upload_bytes", int64(maxUpload),
		"ui", "embedded",
	)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutting down", "grace", shutdownGrace.String())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// In-flight requests outlived the grace period: drop the connections
		// and report the failure rather than hanging on them.
		_ = srv.Close()
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

// byteSize is a flag.Value for byte counts. It accepts a bare number, or one
// with a binary or decimal suffix, so "-max-upload 2MiB" works as an operator
// would expect. Only integers are accepted: a fractional byte count has no
// meaning here, and refusing it keeps the parse unambiguous.
type byteSize int64

var byteSizeSuffixes = []struct {
	suffix string
	scale  int64
}{
	// Longest first, so "MiB" is not consumed as "M" followed by "iB".
	{"kib", 1 << 10},
	{"mib", 1 << 20},
	{"gib", 1 << 30},
	{"kb", 1000},
	{"mb", 1000 * 1000},
	{"gb", 1000 * 1000 * 1000},
	{"k", 1 << 10},
	{"m", 1 << 20},
	{"g", 1 << 30},
	{"b", 1},
}

func (b *byteSize) String() string {
	if b == nil {
		return "0"
	}
	return strconv.FormatInt(int64(*b), 10)
}

func (b *byteSize) Set(s string) error {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return errors.New("empty size")
	}
	lower := strings.ToLower(raw)
	scale := int64(1)
	digits := lower
	for _, entry := range byteSizeSuffixes {
		if strings.HasSuffix(lower, entry.suffix) {
			scale = entry.scale
			digits = strings.TrimSpace(lower[:len(lower)-len(entry.suffix)])
			break
		}
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid size %q: want a whole number of bytes, optionally with a B/KiB/MiB suffix", s)
	}
	if n < 0 {
		return fmt.Errorf("invalid size %q: must not be negative", s)
	}
	if scale > 1 && n > (1<<62)/scale {
		return fmt.Errorf("invalid size %q: too large", s)
	}
	*b = byteSize(n * scale)
	return nil
}
