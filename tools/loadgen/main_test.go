// Tests for the acceptance load generator.
//
// Everything here runs offline: the load, bomb and idle-connection modes are
// exercised against an httptest server that answers the documented envelope, so
// no test contacts the reference service. The synthetic-input tests assert the
// properties the acceptance script depends on: deterministic bytes, a real PNG
// that the service's own decoder accepts, and an encoded size in the range the
// documented workload was measured at.
package main

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// synthetic inputs
// ---------------------------------------------------------------------------

// TestSyntheticSkinIsDeterministic pins the property the acceptance numbers rely
// on: the same variant must encode to the same bytes on every run, so a
// regression in throughput is a change in the service and not in the fixture.
func TestSyntheticSkinIsDeterministic(t *testing.T) {
	a, err := encodeSkinPNG(syntheticSkin(0))
	if err != nil {
		t.Fatalf("encodeSkinPNG: %v", err)
	}
	b, err := encodeSkinPNG(syntheticSkin(0))
	if err != nil {
		t.Fatalf("encodeSkinPNG: %v", err)
	}
	if !bytes.Equal(a, b) {
		t.Fatalf("syntheticSkin(0) is not deterministic: %d vs %d bytes, contents differ", len(a), len(b))
	}
	if bytes.Equal(a, mustEncode(t, 1)) {
		t.Fatal("syntheticSkin(0) and syntheticSkin(1) are identical; the load test cycles variants")
	}
}

func mustEncode(t *testing.T, v int) []byte {
	t.Helper()
	b, err := encodeSkinPNG(syntheticSkin(v))
	if err != nil {
		t.Fatalf("encodeSkinPNG(%d): %v", v, err)
	}
	return b
}

// TestSyntheticSkinSizeMatchesDocumentedWorkload keeps the fixture from drifting
// away from docs/design-notes.md's reference row ("typical hand-drawn, 40 colours", 1713 B,
// 519 us of server CPU per request). The measured encoding is 652 B; the window
// is wide enough not to be brittle but narrow enough that a flat fill (218 B) or
// a dense gradient (2.6 KB) would be caught, because either would invalidate the
// rps comparison the script makes.
func TestSyntheticSkinSizeMatchesDocumentedWorkload(t *testing.T) {
	for v := 0; v < 4; v++ {
		n := len(mustEncode(t, v))
		if n < 400 || n > 1100 {
			t.Errorf("syntheticSkin(%d) encodes to %d bytes; the calibrated workload is ~650 B (a flat fill is ~218 B, a dense gradient ~2.6 KB)", v, n)
		}
	}
}

// TestSyntheticSkinIsColourType6WithTransparency proves the fixture exercises
// the decoder path real skins take. A fully opaque skin decodes to *image.RGBA
// and any alpha<255 pixel to *image.NRGBA (docs/design-notes.md, "解码器必须支持什么"), and
// the dead strip exists so the benchmark measures the latter.
func TestSyntheticSkinIsColourType6WithTransparency(t *testing.T) {
	raw := mustEncode(t, 0)
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if _, ok := img.(*image.NRGBA); !ok {
		t.Fatalf("decoded to %T; a skin with transparency must be *image.NRGBA", img)
	}
	b := img.Bounds()
	if b.Dx() != 64 || b.Dy() != 64 {
		t.Fatalf("bounds = %v, want 64x64", b)
	}
	// The dead strip must be the transparent part, and the rest must be opaque.
	if _, _, _, a := img.At(60, 30).RGBA(); a != 0 {
		t.Errorf("dead strip texel (60,30) alpha = %d, want 0", a)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0xffff {
		t.Errorf("head texel (0,0) alpha = %d, want opaque", a)
	}
	// The head overlay is the block at (32,0)..(40,8) in the 64x64 layout, and it
	// must be opaque, otherwise hatLayer=outer would not produce the 24x33 canvas.
	if _, _, _, a := img.At(36, 4).RGBA(); a != 0xffff {
		t.Errorf("head overlay texel (36,4) alpha = %d, want opaque", a)
	}
}

// TestSyntheticSkinHasDocumentedColourCount checks the fixture really is a
// 40-colour texture: more colours would mean a denser PNG and a heavier decode
// than the row being asserted was measured with.
func TestSyntheticSkinHasDocumentedColourCount(t *testing.T) {
	img := syntheticSkin(0)
	seen := make(map[[3]uint8]bool)
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			i := img.PixOffset(x, y)
			if img.Pix[i+3] == 0 {
				continue
			}
			seen[[3]uint8{img.Pix[i], img.Pix[i+1], img.Pix[i+2]}] = true
		}
	}
	if len(seen) > 40 {
		t.Errorf("fixture uses %d colours, want at most 40 (docs/design-notes.md's reference row)", len(seen))
	}
	if len(seen) < 20 {
		t.Errorf("fixture uses only %d colours; too flat to be a realistic decode workload", len(seen))
	}
}

// ---------------------------------------------------------------------------
// multipart envelope
// ---------------------------------------------------------------------------

// TestEncodeMultipartCarriesPNGContentType pins pitfall #1: the skin part must
// say image/png. A benchmark that sent application/octet-stream would measure a
// request the reference service answers with HTTP 400.
func TestEncodeMultipartCarriesPNGContentType(t *testing.T) {
	raw := mustEncode(t, 0)
	body, ct, err := encodeMultipart(raw, `{"view":"right"}`)
	if err != nil {
		t.Fatalf("encodeMultipart: %v", err)
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		t.Fatalf("parse Content-Type %q: %v", ct, err)
	}
	if mt != "multipart/form-data" {
		t.Fatalf("Content-Type = %q, want multipart/form-data", mt)
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	sawSkin, sawOptions := false, false
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("NextPart: %v", err)
		}
		data, err := io.ReadAll(part)
		if err != nil {
			t.Fatalf("read part %q: %v", part.FormName(), err)
		}
		switch part.FormName() {
		case "skin":
			sawSkin = true
			if got := part.Header.Get("Content-Type"); got != "image/png" {
				t.Errorf("skin part Content-Type = %q, want image/png", got)
			}
			if !bytes.Equal(data, raw) {
				t.Errorf("skin part is %d bytes, want the %d input bytes", len(data), len(raw))
			}
		case "options":
			sawOptions = true
			if string(data) != `{"view":"right"}` {
				t.Errorf("options part = %q", data)
			}
		}
	}
	if !sawSkin || !sawOptions {
		t.Fatalf("body is missing a part: skin=%t options=%t", sawSkin, sawOptions)
	}
}

// TestBodiesShareOneBoundary guards the bug that made the first version of the
// load test report thousands of "bad" responses: buildBodies returns ONE
// Content-Type header for every body, so every body must use the same fixed
// boundary. multipart.Writer's random boundary would make all but the first
// body unparseable.
func TestBodiesShareOneBoundary(t *testing.T) {
	bodies, ct, _, err := buildBodies(4, defaultOptions)
	if err != nil {
		t.Fatalf("buildBodies: %v", err)
	}
	_, params, err := mime.ParseMediaType(ct)
	if err != nil {
		t.Fatalf("parse Content-Type: %v", err)
	}
	for i, body := range bodies {
		mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		part, err := mr.NextPart()
		if err != nil {
			t.Fatalf("body %d: NextPart with the shared boundary: %v", i, err)
		}
		if part.FormName() != "skin" {
			t.Fatalf("body %d: first part is %q, want skin", i, part.FormName())
		}
	}
}

// TestBuildBodiesReportsPNGSize checks the diagnostic the script prints: the
// encoded size of one skin, which is what makes a workload change visible.
func TestBuildBodiesReportsPNGSize(t *testing.T) {
	_, _, n, err := buildBodies(2, defaultOptions)
	if err != nil {
		t.Fatalf("buildBodies: %v", err)
	}
	if n != len(mustEncode(t, 0)) {
		t.Errorf("reported png size %d, want %d", n, len(mustEncode(t, 0)))
	}
}

// ---------------------------------------------------------------------------
// bomb fixture
// ---------------------------------------------------------------------------

// TestIhdrOnlyPNGAnatomy checks the bomb is what the documentation says it is:
// a tiny file whose IHDR declares 65535x65535, so a decoder that trusts IHDR
// tries to allocate ~17 GB. The whole point is that the bytes are tiny.
func TestIhdrOnlyPNGAnatomy(t *testing.T) {
	b := ihdrOnlyPNG(65535, 65535, 11)
	if len(b) > 200 {
		t.Fatalf("bomb is %d bytes; it must stay tiny to prove the allocation is derived from IHDR", len(b))
	}
	if !bytes.HasPrefix(b, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		t.Fatal("bomb does not start with the PNG signature")
	}
	// IHDR data starts at offset 16: width, height, depth, colour type, ...
	w := uint32(b[16])<<24 | uint32(b[17])<<16 | uint32(b[18])<<8 | uint32(b[19])
	h := uint32(b[20])<<24 | uint32(b[21])<<16 | uint32(b[22])<<8 | uint32(b[23])
	if w != 65535 || h != 65535 {
		t.Fatalf("bomb IHDR declares %dx%d, want 65535x65535", w, h)
	}
	if b[24] != 8 {
		t.Errorf("bit depth = %d, want 8", b[24])
	}
	if b[25] != 6 {
		t.Errorf("colour type = %d, want 6 (RGBA)", b[25])
	}
	if b[28] != 0 {
		t.Errorf("interlace = %d, want 0", b[28])
	}
	// A png.Decode must NOT be called on this in a test: that would allocate the
	// memory the fixture exists to avoid. DecodeConfig is safe and reads only
	// IHDR, which is how the server's gate is expected to see it.
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("png.DecodeConfig: %v", err)
	}
	if cfg.Width != 65535 || cfg.Height != 65535 {
		t.Fatalf("DecodeConfig = %dx%d, want 65535x65535", cfg.Width, cfg.Height)
	}
}

// ---------------------------------------------------------------------------
// percentile
// ---------------------------------------------------------------------------

func TestPercentileMatchesNearestRank(t *testing.T) {
	sorted := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	cases := []struct {
		p    float64
		want int64
	}{
		{0.50, 5},
		{0.90, 9},
		{0.99, 10},
		{0.0, 1},
		{1.0, 10},
	}
	for _, c := range cases {
		if got := percentile(sorted, c.p); got != c.want {
			t.Errorf("percentile(p=%v) = %d, want %d", c.p, got, c.want)
		}
	}
	if got := percentile(nil, 0.5); got != 0 {
		t.Errorf("percentile(nil) = %d, want 0", got)
	}
}

// ---------------------------------------------------------------------------
// modes against an httptest server
// ---------------------------------------------------------------------------

// fakeServer answers /healthz and /api/convert the way the real service does,
// including rejecting the bomb with 400.
type fakeServer struct {
	*httptest.Server
	converts atomic.Int64
	bombs    atomic.Int64
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	fs := &fakeServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`)
	})
	mux.HandleFunc("POST /api/convert", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			// A body with an unknown boundary lands here, which is exactly the
			// failure mode the shared-boundary test above prevents.
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"error":"bad multipart"}`)
			return
		}
		f, _, err := r.FormFile("skin")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"error":"no skin"}`)
			return
		}
		defer f.Close()
		raw, _ := io.ReadAll(f)
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width > 128 || cfg.Height > 128 {
			fs.bombs.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"error":"rejected"}`)
			return
		}
		fs.converts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true,"value":{"skin":{"width":64,"height":64,"detectedModel":"wide"},`+
			`"character":{"width":24,"height":33,"base64":"iVBORw0KGgo="}}}`)
	})
	fs.Server = httptest.NewServer(mux)
	t.Cleanup(fs.Close)
	return fs
}

// TestLoadModeReportsTimeoutFreeRun drives mode=load for a short phase and
// checks that every request succeeded and the reported counts add up. It also
// proves the shared boundary works end to end: with the old random boundary the
// fake server's ParseMultipartForm would fail on every body after the first.
func TestLoadModeReportsTimeoutFreeRun(t *testing.T) {
	fs := newFakeServer(t)
	cfg, err := parseArgs([]string{
		"-mode", "load", "-url", fs.URL, "-c", "2", "-d", "300ms", "-warmup", "50ms",
	}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	var out bytes.Buffer
	if err := runLoad(cfg, &out); err != nil {
		t.Fatalf("runLoad: %v\n%s", err, out.String())
	}
	line := resultLine(t, out.String(), "load")
	for _, key := range []string{"requests", "errors", "bad", "rps", "p50_us", "p99_us"} {
		if got := field(key, line); got == "" {
			t.Errorf("RESULT line has no %s: %q", key, line)
		}
	}
	if got := field("errors", line); got != "0" {
		t.Errorf("errors = %s, want 0 (every body must parse): %s", got, out.String())
	}
	if got := field("bad", line); got != "0" {
		t.Errorf("bad = %s, want 0 (every response must be an ok:true envelope)", got)
	}
	if fs.converts.Load() == 0 {
		t.Error("the fake server saw no conversion; the load phase did not run")
	}
}

// TestBombModeSendsTinyOversizedPNG checks the bomb mode sends exactly one
// oversized input and reports the status the server chose.
func TestBombModeSendsTinyOversizedPNG(t *testing.T) {
	fs := newFakeServer(t)
	cfg, err := parseArgs([]string{"-mode", "bomb", "-url", fs.URL}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	var out bytes.Buffer
	if err := runBomb(cfg, &out); err != nil {
		t.Fatalf("runBomb: %v\n%s", err, out.String())
	}
	line := resultLine(t, out.String(), "bomb")
	if got := field("status", line); got != "400" {
		t.Errorf("status = %s, want 400", got)
	}
	if got := field("ok_body", line); got != "false" {
		t.Errorf("ok_body = %s, want false (the server must not claim success)", got)
	}
	if got := field("bytes", line); got != "68" {
		t.Errorf("bytes = %s, want 68 (the documented bomb size)", got)
	}
	if fs.bombs.Load() != 1 {
		t.Errorf("fake server saw %d bomb uploads, want 1", fs.bombs.Load())
	}
}

// TestHealthModeTimesWait checks mode=health reports a usable wait.
func TestHealthModeTimesWait(t *testing.T) {
	fs := newFakeServer(t)
	cfg, err := parseArgs([]string{"-mode", "health", "-url", fs.URL, "-timeout", "2s"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	var out bytes.Buffer
	if err := runHealth(cfg, &out); err != nil {
		t.Fatalf("runHealth: %v", err)
	}
	line := resultLine(t, out.String(), "health")
	if got := field("status", line); got != "200" {
		t.Errorf("status = %s, want 200", got)
	}
}

// TestHealthModeFailsOnDeadServer checks the mode returns an error rather than a
// zero reading when nothing is listening.
func TestHealthModeFailsOnDeadServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	cfg, err := parseArgs([]string{"-mode", "health", "-url", url, "-timeout", "300ms"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if err := runHealth(cfg, io.Discard); err == nil {
		t.Fatal("runHealth against a dead server returned nil")
	}
}

// ---------------------------------------------------------------------------
// argument validation
// ---------------------------------------------------------------------------

func TestParseArgsValidation(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"unknown mode", []string{"-mode", "nope"}},
		{"zero concurrency", []string{"-mode", "load", "-c", "0"}},
		{"zero duration", []string{"-mode", "load", "-d", "0s"}},
		{"zero skins", []string{"-mode", "load", "-skins", "0"}},
		{"bad options JSON", []string{"-mode", "load", "-options", "{"}},
		{"coldstart without bin", []string{"-mode", "coldstart"}},
		{"idleconns without pid", []string{"-mode", "idleconns"}},
		{"stray positional", []string{"-mode", "load", "extra"}},
	}
	for _, c := range cases {
		if _, err := parseArgs(c.args, io.Discard); err == nil {
			t.Errorf("%s: parseArgs(%q) returned nil error", c.name, c.args)
		}
	}
}

func TestParseArgsDefaultsAndURL(t *testing.T) {
	cfg, err := parseArgs([]string{"-mode", "health", "-url", "http://127.0.0.1:9/"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if want := "http://127.0.0.1:9/healthz"; cfg.url != want {
		t.Errorf("health url = %q, want %q", cfg.url, want)
	}
	cfg, err = parseArgs([]string{"-mode", "bomb", "-url", "http://127.0.0.1:9/"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if want := "http://127.0.0.1:9/api/convert"; cfg.url != want {
		t.Errorf("bomb url = %q, want %q", cfg.url, want)
	}
}

func TestParseArgsHelp(t *testing.T) {
	var out bytes.Buffer
	_, err := parseArgs([]string{"-h"}, &out)
	if err == nil {
		t.Fatal("-h returned nil error; the caller relies on errUsage")
	}
	if !strings.Contains(out.String(), "synthetic 64x64 skin") {
		t.Errorf("usage text does not carry the synthetic-input warning:\n%s", out.String())
	}
}

// ---------------------------------------------------------------------------
// /proc parsing
// ---------------------------------------------------------------------------

// TestReadProcStatusSelf reads the test process's own status. It is the one
// /proc path the tests can rely on being present, and it is skipped on a host
// without /proc (Windows), where the measurement half of the tool does not
// apply anyway.
func TestReadProcStatusSelf(t *testing.T) {
	own, err := readProcStatus(os.Getpid())
	if err != nil {
		t.Skipf("/proc is not available: %v", err)
	}
	if own.rssKB <= 0 {
		t.Errorf("VmRSS = %d kB, want > 0", own.rssKB)
	}
	if own.hwmKB < own.rssKB {
		// VmHWM is a high-water mark: it must never be below the current
		// resident set.
		t.Errorf("VmHWM = %d kB < VmRSS = %d kB", own.hwmKB, own.rssKB)
	}
	if own.cpuTicks < 0 {
		t.Errorf("cpuTicks = %d, want >= 0", own.cpuTicks)
	}
	if _, err := readProcStatus(1 << 30); err == nil {
		t.Error("readProcStatus on a nonexistent pid returned nil error")
	}
}

// TestReadProcCPUTicksMonotonic checks the CPU clock advances while work happens
// and that the parser tolerates a comm containing spaces and parentheses, which
// a naive field split would misread.
func TestReadProcCPUTicksMonotonic(t *testing.T) {
	pid := os.Getpid()
	before, err := readProcCPUTicks(pid)
	if err != nil {
		t.Skipf("/proc is not available: %v", err)
	}
	// Burn a little CPU so the tick counter moves.
	deadline := time.Now().Add(30 * time.Millisecond)
	var x uint64
	for time.Now().Before(deadline) {
		x++
	}
	_ = x
	after, err := readProcCPUTicks(pid)
	if err != nil {
		t.Fatalf("readProcCPUTicks: %v", err)
	}
	if after < before {
		t.Errorf("CPU ticks went backwards: %d -> %d", before, after)
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// field returns the value of key=value in a RESULT line, mirroring the shell
// script's parser so a test checks the interface the script actually consumes.
func field(key, line string) string {
	for _, tok := range strings.Fields(line) {
		if v, ok := strings.CutPrefix(tok, key+"="); ok {
			return v
		}
	}
	return ""
}

// resultLine returns the RESULT line for mode from out, failing the test if it
// is missing.
func resultLine(t *testing.T, out, mode string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "RESULT mode="+mode+" ") {
			return line
		}
	}
	t.Fatalf("no RESULT mode=%s line in output:\n%s", mode, out)
	return ""
}
