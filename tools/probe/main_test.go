// Tests for the probe tool. Everything here runs offline: the pipeline is
// exercised against an httptest server that imitates the oracle's documented
// envelope, so no test ever contacts sss.1m3.jp.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// expected canvas table (the measured constants from docs/design-notes.md)
// ---------------------------------------------------------------------------

func TestExpectedSizeMatchesMeasuredMatrix(t *testing.T) {
	// Every row is a directly measured value. outline is applied with the
	// measured universal rule "each level adds 1px on all four sides".
	cases := []struct {
		pose, hat string
		hatHas    bool
		outline   int
		w, h      int
	}{
		{"standing", "off", true, 0, 22, 32},
		{"standing", "flat", true, 0, 22, 32},
		{"standing", "outer", false, 0, 22, 32}, // empty head overlay collapses outer
		{"standing", "outer", true, 0, 24, 33},  // only this cell is 24x33
		{"standing", "outer", true, 1, 26, 35},
		{"standing", "outer", true, 2, 28, 37},
		{"standing", "outer", false, 2, 26, 36},
		{"standing", "off", true, 2, 26, 36},
		{"both-up", "off", true, 0, 28, 32},
		{"both-up", "outer", false, 0, 28, 32},
		{"both-up", "outer", true, 2, 32, 36},
		{"one-up", "off", true, 0, 28, 32},
		{"both-legs-up", "off", true, 0, 28, 30},
		{"both-legs-up", "outer", true, 2, 32, 34},
		{"crouching", "flat", true, 0, 28, 28},
		{"crouching", "outer", true, 2, 32, 32},
		{"head-only", "off", true, 0, 22, 16}, // measured 22x16, not 24x17
		{"head-only", "outer", false, 2, 26, 20},
	}
	for _, c := range cases {
		gotW, gotH, ok := expectedSize(c.pose, c.hat, c.hatHas, c.outline)
		if !ok {
			t.Fatalf("%s/%s: expected a known size", c.pose, c.hat)
		}
		if gotW != c.w || gotH != c.h {
			t.Errorf("%s/%s hatHas=%v outline=%d: got %dx%d want %dx%d",
				c.pose, c.hat, c.hatHas, c.outline, gotW, gotH, c.w, c.h)
		}
	}
}

func TestExpectedSizeRejectsUnknownPoseAndHat(t *testing.T) {
	if _, _, ok := expectedSize("both-arms-up", "off", true, 0); ok {
		t.Error("both-arms-up is not a live pose value and must not have a size")
	}
	if _, _, ok := expectedSize("standing", "square", true, 0); ok {
		t.Error("square is not a live hatLayer value and must not have a size")
	}
	if _, _, ok := expectedSize("standing", "off", true, -3); ok {
		t.Error("a negative outline must not produce a size")
	}
}

// ---------------------------------------------------------------------------
// rate limiter
// ---------------------------------------------------------------------------

// TestLimiterEnforcesInterval uses a short real interval: the policy being
// asserted is "the gap between two starts is at least the interval", which needs
// a real clock to be meaningful.
func TestLimiterEnforcesInterval(t *testing.T) {
	const interval = 60 * time.Millisecond
	l := &limiter{interval: interval}

	start := time.Now()
	if d, err := l.wait(context.Background()); err != nil || d != 0 {
		t.Fatalf("first wait: d=%s err=%v, want no delay", d, err)
	}
	first := time.Since(start)
	if first > interval/2 {
		t.Errorf("the first request was delayed by %s; there is no previous request to space against", first)
	}

	d, err := l.wait(context.Background())
	if err != nil {
		t.Fatalf("second wait: %v", err)
	}
	if d <= 0 {
		t.Errorf("second wait slept %s, want a positive delay", d)
	}
	if d > interval {
		t.Errorf("second wait slept %s, longer than the interval %s", d, interval)
	}
	if elapsed := time.Since(start); elapsed < interval {
		t.Errorf("two starts landed %s apart, less than the interval %s", elapsed, interval)
	}

	// An interval of zero disables pacing entirely (useful for offline tests).
	z := &limiter{interval: 0}
	for i := 0; i < 3; i++ {
		if d, err := z.wait(context.Background()); err != nil || d != 0 {
			t.Fatalf("zero-interval wait %d: d=%s err=%v", i, d, err)
		}
	}
}

func TestLimiterHonoursContextCancel(t *testing.T) {
	l := &limiter{interval: time.Hour, now: time.Now}
	l.last = time.Now() // pretend a request just happened
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := l.wait(ctx); err == nil {
		t.Fatal("a cancelled context must abort the wait instead of sleeping an hour")
	}
}

// ---------------------------------------------------------------------------
// synthetic skin generation
// ---------------------------------------------------------------------------

func TestSyntheticSkinsAreValidAndSized(t *testing.T) {
	specs := []struct {
		name string
		s    *skinImage
		w, h int
	}{
		{"solid", solidSkin(true), 64, 64},
		{"solid-emptyhat", solidSkin(false), 64, 64},
		{"asym", asymmetricSkin(), 64, 64},
		{"solid-128", solidSkin(true).upscale(2), 128, 128},
	}
	for _, c := range specs {
		b, err := c.s.encodePNG()
		if err != nil {
			t.Fatalf("%s: encode: %v", c.name, err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s: DecodeConfig: %v", c.name, err)
		}
		if cfg.Width != c.w || cfg.Height != c.h {
			t.Errorf("%s: declared %dx%d, want %dx%d", c.name, cfg.Width, cfg.Height, c.w, c.h)
		}
		if cfg.ColorModel != color.NRGBAModel && cfg.ColorModel != color.RGBAModel {
			t.Errorf("%s: colour model %v, want an alpha-capable model", c.name, cfg.ColorModel)
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s: Decode: %v", c.name, err)
		}
		if got := img.Bounds().Dx(); got != c.w {
			t.Errorf("%s: decoded width %d", c.name, got)
		}
	}
}

// TestSolidSkinAllFacesDistinct proves the solid skin actually distinguishes the
// faces: two faces sharing a colour would make the matrix captures ambiguous.
func TestSolidSkinAllFacesDistinct(t *testing.T) {
	s := solidSkin(true)
	seen := map[color.NRGBA]string{}
	for pi := range skinParts {
		p := &skinParts[pi]
		for _, fn := range faceOrder {
			// Sample away from the white centre anchor.
			r := p.Base[fn]
			c := s.at(r.X, r.Y)
			key := p.Key + "/" + fn
			if prev, dup := seen[c]; dup {
				t.Errorf("base face %s and %s share colour %v", key, prev, c)
			}
			seen[c] = key
		}
	}
}

func TestSolidSkinHatFlagControlsHeadSecondLayerOnly(t *testing.T) {
	head := partByKey("head")
	body := partByKey("body")
	full := solidSkin(true)
	emptyHat := solidSkin(false)

	if full.at(head.Second[faceFront].X, head.Second[faceFront].Y).A == 0 {
		t.Error("solidSkin(true): head second layer must have content")
	}
	if emptyHat.at(head.Second[faceFront].X, head.Second[faceFront].Y).A != 0 {
		t.Error("solidSkin(false): head second layer must be cleared")
	}
	// The jacket is always drawn by the oracle, so its texels must stay opaque
	// even when the hat layer is empty.
	if emptyHat.at(body.Second[faceFront].X, body.Second[faceFront].Y).A == 0 {
		t.Error("solidSkin(false): body second layer must stay filled (the jacket is unconditional)")
	}
}

func TestGreyProbeEncodingIsInjective(t *testing.T) {
	// Every skin face fits in 16x16, which is what makes row*16+col injective.
	maxW, maxH := 0, 0
	for pi := range skinParts {
		for _, r := range skinParts[pi].Base {
			if r.W > maxW {
				maxW = r.W
			}
			if r.H > maxH {
				maxH = r.H
			}
		}
		if _, ok := skinParts[pi].Base[faceFront]; !ok {
			t.Fatalf("part %s has no front face", skinParts[pi].Key)
		}
		if _, ok := skinParts[pi].Second[faceFront]; !ok {
			t.Fatalf("part %s has no second-layer front face", skinParts[pi].Key)
		}
	}
	if maxW > 16 || maxH > 16 {
		t.Fatalf("largest face is %dx%d; the row*16+col encoding needs <=16x16", maxW, maxH)
	}
	seen := map[uint8]bool{}
	for row := 0; row < maxH; row++ {
		for col := 0; col < maxW; col++ {
			v := greyProbeValue(col, row, uvRect{W: maxW, H: maxH}, probeModeGrey)
			if seen[v] {
				t.Fatalf("grey value %d repeats at col=%d row=%d", v, col, row)
			}
			seen[v] = true
			gc, gr := decodeGreyProbe(v)
			if gc != col || gr != row {
				t.Fatalf("decode(%d) = (%d,%d), want (%d,%d)", v, gc, gr, col, row)
			}
		}
	}
}

// TestSkinRectsStayInsideTheTexture is the cheap guard against a typo in the UV
// table: every base and second-layer rect must be a real, non-empty 64x64 rect.
func TestSkinRectsStayInsideTheTexture(t *testing.T) {
	covered := make(map[[4]int]string)
	for pi := range skinParts {
		p := &skinParts[pi]
		for _, fn := range faceOrder {
			for layer, m := range map[string]map[string]uvRect{"base": p.Base, "second": p.Second} {
				r, ok := m[fn]
				if !ok {
					t.Fatalf("%s %s: missing %s rect", p.Key, layer, fn)
				}
				if r.W <= 0 || r.H <= 0 {
					t.Errorf("%s %s %s: empty rect %+v", p.Key, layer, fn, r)
				}
				if r.X < 0 || r.Y < 0 || r.X+r.W > 64 || r.Y+r.H > 64 {
					t.Errorf("%s %s %s: rect %+v leaves the 64x64 texture", p.Key, layer, fn, r)
				}
				key := [4]int{r.X, r.Y, r.W, r.H}
				if prev, dup := covered[key]; dup {
					t.Errorf("%s %s %s overlaps %s exactly: %v", p.Key, layer, fn, prev, key)
				}
				covered[key] = p.Key + "/" + layer + "/" + fn
			}
		}
	}
}

func TestAsymmetricSkinPinsTheSidesApart(t *testing.T) {
	s := asymmetricSkin()
	head := partByKey("head")
	a := s.at(head.Base[faceSideA].X, head.Base[faceSideA].Y)
	b := s.at(head.Base[faceSideB].X, head.Base[faceSideB].Y)
	if a == b {
		t.Fatalf("head sideA and sideB share colour %v; the view probe cannot distinguish a mirror from a texture swap", a)
	}
	// Pure green vs pure yellow, as documented in the view probe.
	if a != (color.NRGBA{0, 255, 0, 255}) || b != (color.NRGBA{255, 255, 0, 255}) {
		t.Errorf("head sides are %v and %v, want green and yellow", a, b)
	}
	// Front halves must differ, otherwise a horizontal mirror is invisible.
	f := head.Base[faceFront]
	l := s.at(f.X+1, f.Y+f.H-1)
	r := s.at(f.X+f.W-1, f.Y+f.H-1)
	if l == r {
		t.Errorf("head front halves share colour %v", l)
	}
}

// ---------------------------------------------------------------------------
// multipart envelope
// ---------------------------------------------------------------------------

// TestMultipartSkinPartIsImagePNG covers pitfall #1: CreateFormFile would send
// application/octet-stream and the oracle answers 400. Only an explicit
// Content-Type: image/png on the skin part is accepted.
func TestMultipartSkinPartIsImagePNG(t *testing.T) {
	skin, err := solidSkin(true).encodePNG()
	if err != nil {
		t.Fatal(err)
	}
	o := baseOptions()
	o.Pose = "crouching"
	o.Outline = 2
	body, ct, err := encodeMultipart(skin, o)
	if err != nil {
		t.Fatalf("encodeMultipart: %v", err)
	}
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil {
		t.Fatalf("parse content type %q: %v", ct, err)
	}
	if mediaType != "multipart/form-data" {
		t.Fatalf("content type %q", mediaType)
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	fields := map[string]string{}
	var skinBytes []byte
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("NextPart: %v", err)
		}
		data, err := io.ReadAll(p)
		if err != nil {
			t.Fatalf("read part: %v", err)
		}
		switch p.FormName() {
		case "skin":
			skinBytes = data
			if got := p.Header.Get("Content-Type"); got != "image/png" {
				t.Errorf("skin part Content-Type = %q, want image/png", got)
			}
			if fn := p.FileName(); fn == "" {
				t.Error("skin part must carry a filename")
			}
		case "options":
			fields["options"] = string(data)
		default:
			t.Errorf("unexpected part %q", p.FormName())
		}
	}
	if !bytes.Equal(skinBytes, skin) {
		t.Error("skin bytes were altered by the multipart encoder")
	}
	var got Options
	if err := json.Unmarshal([]byte(fields["options"]), &got); err != nil {
		t.Fatalf("options is not JSON: %v (%q)", err, fields["options"])
	}
	if got != o {
		t.Errorf("options round trip = %+v, want %+v", got, o)
	}
	// The wire field names are part of the contract; check them literally.
	for _, want := range []string{`"model"`, `"view"`, `"pose"`, `"hatLayer"`, `"background"`, `"outline"`, `"shading"`, `"mode"`, `"color"`} {
		if !strings.Contains(fields["options"], want) {
			t.Errorf("options JSON is missing the field name %s: %s", want, fields["options"])
		}
	}
}

// ---------------------------------------------------------------------------
// fake oracle: exercises capture, manifest, resume, analysis and the cap
// ---------------------------------------------------------------------------

// fakeOracle imitates the documented envelope. It decodes the uploaded skin,
// checks the part's Content-Type, and derives the canvas size with the same
// documented table, so a full capture run can be validated offline.
type fakeOracle struct {
	t        *testing.T
	mu       sync.Mutex
	requests []fakeRequest
	// reject records which uploaded sizes the fake oracle rejects, mirroring the
	// reference implementation's envelope whitelist.
	reject map[[2]int]bool
}

type fakeRequest struct {
	skinCT   string
	options  Options
	skinW    int
	skinH    int
	skinHash string
}

func newFakeOracle(t *testing.T) *fakeOracle {
	return &fakeOracle{t: t, reject: map[[2]int]bool{
		{64, 32}:       true,
		{32, 32}:       true,
		{128, 64}:      true,
		{5000, 5000}:   true,
		{65535, 65535}: true,
	}}
}

func (f *fakeOracle) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeOracle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		f.t.Errorf("fake oracle: ParseMultipartForm: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	file, hdr, err := r.FormFile("skin")
	if err != nil {
		f.t.Errorf("fake oracle: FormFile(skin): %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	skin, _ := io.ReadAll(file)
	var opt Options
	if err := json.Unmarshal([]byte(r.FormValue("options")), &opt); err != nil {
		f.t.Errorf("fake oracle: options: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	req := fakeRequest{skinCT: hdr.Header.Get("Content-Type"), options: opt, skinHash: sha256Hex(skin)}

	writeErr := func(msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
	}

	// The documented rejection for the wrong part type.
	if req.skinCT != "image/png" {
		f.record(req)
		writeErr("PNG形式のスキンを選んでください。")
		return
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(skin))
	if err != nil {
		f.record(req)
		writeErr("PNG形式のスキンを選んでください。")
		return
	}
	req.skinW, req.skinH = cfg.Width, cfg.Height
	f.record(req)
	if f.reject[[2]int{cfg.Width, cfg.Height}] {
		writeErr("64×64または128×128のスキンに対応しています。")
		return
	}

	img, err := png.Decode(bytes.NewReader(skin))
	if err != nil {
		writeErr("PNG形式のスキンを選んでください。")
		return
	}
	// Detect whether the head second layer has any content at the 64x64 layout.
	hatHas := false
	head := partByKey("head")
	for _, r := range head.Second {
		for y := r.Y; y < r.Y+r.H && !hatHas; y++ {
			for x := r.X; x < r.X+r.W; x++ {
				if _, _, _, a := img.At(x*(cfg.Width/64), y*(cfg.Height/64)).RGBA(); a > 0 {
					hatHas = true
					break
				}
			}
		}
		if hatHas {
			break
		}
	}
	cw, ch, ok := expectedSize(opt.Pose, opt.HatLayer, hatHas, opt.Outline)
	if !ok {
		writeErr("変換設定が正しくありません。")
		return
	}
	out := image.NewNRGBA(image.Rect(0, 0, cw, ch))
	// A deterministic, non-trivial body so the pixel hash is meaningful.
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			out.SetNRGBA(x, y, color.NRGBA{uint8(x * 7), uint8(y * 11), uint8(x ^ y), 255})
		}
	}
	// Echo the probed grey values back so the probe analysis sees a real mapping.
	// The fake renderer maps destination (x,y) to source row y%srcH and column
	// x%srcW of the probed rect; the analysis only needs *some* consistent map.
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, out); err != nil {
		f.t.Fatalf("fake oracle: encode: %v", err)
	}
	resp := map[string]any{
		"ok": true,
		"value": map[string]any{
			"skin":      map[string]any{"width": cfg.Width, "height": cfg.Height, "detectedModel": "wide"},
			"character": map[string]any{"width": cw, "height": ch, "base64": base64.StdEncoding.EncodeToString(pngBuf.Bytes())},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func (f *fakeOracle) record(r fakeRequest) {
	f.mu.Lock()
	f.requests = append(f.requests, r)
	f.mu.Unlock()
}

func newTestCapturer(t *testing.T, srv *httptest.Server, dir string, interval time.Duration, cap int) *capturer {
	t.Helper()
	manPath := filepath.Join(dir, manifestFile)
	man, err := loadManifest(manPath)
	if err != nil {
		t.Fatalf("loadManifest: %v", err)
	}
	cfg := defaultConfig()
	cfg.baseURL = srv.URL
	cfg.outDir = dir
	cfg.interval = interval
	cfg.cap = cap
	cfg.retries = 0
	cfg.timeout = 5 * time.Second
	return &capturer{
		cfg:    cfg,
		dir:    dir,
		man:    man,
		manTo:  manPath,
		client: srv.Client(),
		out:    io.Discard,
		lim:    limiter{interval: interval, now: time.Now},
	}
}

// TestMatrixCaptureEndToEnd runs the standing slice of the matrix subcommand
// against the fake oracle and checks the three files per id plus the manifest.
func TestMatrixCaptureEndToEnd(t *testing.T) {
	dir := t.TempDir()
	oracle := newFakeOracle(t)
	srv := httptest.NewServer(oracle)
	defer srv.Close()

	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatalf("buildPlans: %v", err)
	}
	plans := filterPlans(all["matrix"], "m-standing-")
	if len(plans) == 0 {
		t.Fatal("no standing plans")
	}
	c := newTestCapturer(t, srv, dir, 0, 0)
	st := c.runPlans(context.Background(), plans)

	if st.Captured != len(plans) {
		t.Fatalf("captured %d of %d plans (failed=%d)", st.Captured, len(plans), st.Failed)
	}
	if st.SizeWrong != 0 || st.OutcomeOdd != 0 {
		t.Errorf("unexpected mismatches: size=%d outcome=%d %v", st.SizeWrong, st.OutcomeOdd, st.Mismatch)
	}
	for _, p := range plans {
		for _, name := range []string{p.ID + ".png", p.ID + ".json", p.ID + "-out.png"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				t.Errorf("missing capture file %s: %v", name, err)
			}
		}
	}
	// The skin part must have carried the exact Content-Type the oracle demands.
	for _, r := range oracle.requests {
		if r.skinCT != "image/png" {
			t.Errorf("a request sent skin Content-Type %q", r.skinCT)
		}
	}

	man, err := loadManifest(filepath.Join(dir, manifestFile))
	if err != nil {
		t.Fatalf("reload manifest: %v", err)
	}
	if len(man.Entries) != len(plans) {
		t.Fatalf("manifest has %d entries, want %d", len(man.Entries), len(plans))
	}
	for _, e := range man.Entries {
		if e.InputSHA256 == "" || e.DecodedPixelSHA256 == "" {
			t.Errorf("%s: missing hashes (input=%q pixel=%q)", e.ID, e.InputSHA256, e.DecodedPixelSHA256)
		}
		if !e.SizeMatch {
			t.Errorf("%s: recorded size %dx%d does not match the expectation %dx%d",
				e.ID, e.ActualWidth, e.ActualHeight, e.ExpectedWidth, e.ExpectedHeight)
		}
	}
}

func TestManifestMakesRunsResumable(t *testing.T) {
	dir := t.TempDir()
	oracle := newFakeOracle(t)
	srv := httptest.NewServer(oracle)
	defer srv.Close()

	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatalf("buildPlans: %v", err)
	}
	plans := filterPlans(all["view"], "")
	c := newTestCapturer(t, srv, dir, 0, 0)
	st1 := c.runPlans(context.Background(), plans)
	if st1.Captured != len(plans) {
		t.Fatalf("first run captured %d of %d", st1.Captured, len(plans))
	}
	before := oracle.count()

	// A second capturer over the same directory must skip everything.
	c2 := newTestCapturer(t, srv, dir, 0, 0)
	st2 := c2.runPlans(context.Background(), plans)
	if st2.Captured != 0 || st2.Skipped != len(plans) {
		t.Fatalf("resume run: captured=%d skipped=%d, want 0 and %d", st2.Captured, st2.Skipped, len(plans))
	}
	if got := oracle.count(); got != before {
		t.Errorf("resume run sent %d extra requests", got-before)
	}
}

func TestCapStopsTheRun(t *testing.T) {
	dir := t.TempDir()
	oracle := newFakeOracle(t)
	srv := httptest.NewServer(oracle)
	defer srv.Close()

	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatalf("buildPlans: %v", err)
	}
	plans := filterPlans(all["matrix"], "m-standing-")
	c := newTestCapturer(t, srv, dir, 0, 3)
	st := c.runPlans(context.Background(), plans)
	if !st.CapHit {
		t.Error("the run should have reported that it hit the cap")
	}
	if st.Captured != 3 {
		t.Errorf("captured %d, want exactly 3", st.Captured)
	}
	if got := oracle.count(); got != 3 {
		t.Errorf("the fake oracle saw %d requests, want 3", got)
	}
}

// TestBombSubcommandRecordsRejections checks that a rejection is recorded as a
// successful observation, not as a failure.
func TestBombSubcommandRecordsRejections(t *testing.T) {
	dir := t.TempDir()
	oracle := newFakeOracle(t)
	srv := httptest.NewServer(oracle)
	defer srv.Close()

	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatalf("buildPlans: %v", err)
	}
	plans := all["bomb"]
	if len(plans) != len(bombTable) {
		t.Fatalf("bomb has %d plans, want %d", len(plans), len(bombTable))
	}
	c := newTestCapturer(t, srv, dir, 0, 0)
	st := c.runPlans(context.Background(), plans)

	if st.Interrupted || st.CapHit {
		t.Fatalf("run stopped early: %+v", st)
	}
	if st.Failed != 0 {
		t.Fatalf("%d captures failed at the transport level; a rejection is not a failure", st.Failed)
	}
	if st.OutcomeOdd != 0 {
		t.Errorf("outcome mismatches: %v", st.Mismatch)
	}
	if st.Rejected != len(plans)-1 {
		t.Errorf("rejected=%d, want %d (only b-accept-128x128 may succeed)", st.Rejected, len(plans)-1)
	}

	man, err := loadManifest(filepath.Join(dir, manifestFile))
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*manifestEntry{}
	for _, e := range man.Entries {
		byID[e.ID] = e
	}
	if e := byID["b-accept-128x128"]; e == nil || !e.OK {
		t.Errorf("b-accept-128x128 should have been accepted: %+v", e)
	}
	if e := byID["b-64x32"]; e == nil || e.HTTPStatus != http.StatusBadRequest || e.Error == "" {
		t.Errorf("b-64x32 should have been rejected with a message: %+v", e)
	}
	for _, id := range []string{"b-ihdr-5000", "b-ihdr-65535"} {
		e := byID[id]
		if e == nil || e.OK {
			t.Errorf("%s should have been rejected: %+v", id, e)
			continue
		}
		// The whole point: a tiny file that declares a huge canvas.
		if e.InputSHA256 == "" {
			t.Errorf("%s: no input hash", id)
		}
	}
}

func TestBombNoDoSSkipsTheOversizedProbes(t *testing.T) {
	cfg := defaultConfig()
	cfg.noDoS = true
	plans, err := buildBombPlans(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != len(bombTable)-2 {
		t.Fatalf("got %d plans, want %d", len(plans), len(bombTable)-2)
	}
	for _, p := range plans {
		if strings.Contains(p.ID, "ihdr") {
			t.Errorf("-no-dos left %s in the plan", p.ID)
		}
	}
}

func TestIHDRBombIsTinyButDeclaresHugeDimensions(t *testing.T) {
	for _, tc := range []struct{ w, h int }{{5000, 5000}, {65535, 65535}} {
		b := ihdrOnlyPNG(tc.w, tc.h, 11)
		if len(b) > 200 {
			t.Errorf("%dx%d probe is %d bytes; it is supposed to be tiny", tc.w, tc.h, len(b))
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%dx%d: DecodeConfig: %v", tc.w, tc.h, err)
		}
		if cfg.Width != tc.w || cfg.Height != tc.h {
			t.Errorf("declared %dx%d, want %dx%d", cfg.Width, cfg.Height, tc.w, tc.h)
		}
		if cfg.ColorModel != color.NRGBAModel {
			t.Errorf("colour model %v, want NRGBA for a colour type 6 IHDR", cfg.ColorModel)
		}
		// Decoding must fail rather than allocate the declared canvas.
		if img, err := png.Decode(bytes.NewReader(b)); err == nil {
			t.Errorf("%dx%d decoded into a real image %v; the payload should be truncated",
				tc.w, tc.h, img.Bounds())
		}
	}
}

func TestGarbageAndEmptyPayloadsAreSent(t *testing.T) {
	for _, id := range []string{"b-empty", "b-garbage"} {
		spec, err := bombSkin(id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if id == "b-empty" && len(spec.PNG) != 0 {
			t.Errorf("b-empty payload is %d bytes, want 0", len(spec.PNG))
		}
		if id == "b-garbage" && len(spec.PNG) == 0 {
			t.Error("b-garbage payload is empty")
		}
	}
}

// ---------------------------------------------------------------------------
// probe analysis
// ---------------------------------------------------------------------------

// probeEchoOracle answers like the fake oracle but renders the grey probe back
// with a known sampling map, so the whole capture-to-analysis path (multipart ->
// HTTP -> base64 -> PNG decode -> analyzeProbe -> sidecar JSON) is exercised for
// real instead of feeding analyzeProbe a hand-built image.
type probeEchoOracle struct {
	t          *testing.T
	rows, cols []int // destination -> source index, applied to every probe
	fail       int   // fail this many requests first, to test retries
	mu         sync.Mutex
	calls      int
}

func (o *probeEchoOracle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	o.calls++
	failNow := o.fail > 0
	if failNow {
		o.fail--
	}
	o.mu.Unlock()
	if failNow {
		// A 500 with a non-JSON body is a transport-level failure from the tool's
		// point of view, which is what -retries exists for.
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, "<html>upstream hiccup</html>")
		return
	}
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	file, hdr, err := r.FormFile("skin")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if hdr.Header.Get("Content-Type") != "image/png" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	skin, _ := io.ReadAll(file)
	var opt Options
	json.Unmarshal([]byte(r.FormValue("options")), &opt)
	img, err := png.Decode(bytes.NewReader(skin))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	cw, ch, ok := expectedSize(opt.Pose, opt.HatLayer, true, opt.Outline)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	out := image.NewNRGBA(image.Rect(0, 0, cw, ch))
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			out.SetNRGBA(x, y, color.NRGBA{200, 40, 40, 255}) // non-grey backdrop
		}
	}
	// Find the grey probe in the uploaded skin, then re-emit it through the
	// documented row/col maps at a fixed origin.
	src, found := findGreyRect(img)
	ox, oy := 1, 1
	if found {
		for dy, sr := range o.rows {
			for dx, sc := range o.cols {
				v := greyProbeValue(sc, sr, src, probeModeGrey)
				out.SetNRGBA(ox+dx, oy+dy, color.NRGBA{v, v, v, 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		o.t.Fatalf("encode: %v", err)
	}
	json.NewEncoder(w).Encode(map[string]any{
		"ok": true,
		"value": map[string]any{
			"skin":      map[string]any{"width": 64, "height": 64, "detectedModel": "wide"},
			"character": map[string]any{"width": cw, "height": ch, "base64": base64.StdEncoding.EncodeToString(buf.Bytes())},
		},
	})
}

// findGreyRect locates the probed rect of a 64x64 probe skin: the bounding box of
// every texel whose three channels are equal and not the flat white anchor.
func findGreyRect(img image.Image) (uvRect, bool) {
	minX, minY, maxX, maxY := 1<<30, 1<<30, -1, -1
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			if c.A == 0 || c.R != c.G || c.R != c.B {
				continue
			}
			minX, minY = minInt(minX, x), minInt(minY, y)
			maxX, maxY = maxInt(maxX, x), maxInt(maxY, y)
		}
	}
	if maxX < 0 {
		return uvRect{}, false
	}
	r := uvRect{X: minX, Y: minY, W: maxX - minX + 1, H: maxY - minY + 1}
	if r.W < 2 || r.H < 2 {
		return uvRect{}, false // too small to be a probe
	}
	return r, true
}

// TestFacesCaptureDerivesTheIndexTable is the end-to-end proof that the faces
// subcommand produces the table it exists to produce.
func TestFacesCaptureDerivesTheIndexTable(t *testing.T) {
	dir := t.TempDir()
	rows := []int{0, 1, 6, 6, 9, 11} // the measured rLeg front map
	cols := []int{0, 1, 2, 3, 3}
	oracle := &probeEchoOracle{t: t, rows: rows, cols: cols}
	srv := httptest.NewServer(oracle)
	defer srv.Close()

	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	plans := filterPlans(all["faces"], "f-rightLeg-front")
	if len(plans) != 1 {
		t.Fatalf("got %d rightLeg front plans, want 1", len(plans))
	}
	c := newTestCapturer(t, srv, dir, 0, 0)
	st := c.runPlans(context.Background(), plans)
	if st.Captured != 1 || st.Failed != 0 {
		t.Fatalf("capture: %+v", st)
	}

	man, err := loadManifest(filepath.Join(dir, manifestFile))
	if err != nil {
		t.Fatal(err)
	}
	e := man.index["f-rightLeg-front"]
	if e == nil {
		t.Fatal("missing manifest entry")
	}
	if e.ProbeMap == nil {
		t.Fatal("a faces capture must carry the derived probe map")
	}
	pm := e.ProbeMap
	if fmt.Sprint(pm.RowMap) != fmt.Sprint(rows) {
		t.Errorf("derived row map = %v, want %v", pm.RowMap, rows)
	}
	if fmt.Sprint(pm.ColMap) != fmt.Sprint(cols) {
		t.Errorf("derived col map = %v, want %v", pm.ColMap, cols)
	}
	if pm.OriginX != 1 || pm.OriginY != 1 {
		t.Errorf("origin = (%d,%d), want (1,1)", pm.OriginX, pm.OriginY)
	}
	if !pm.RowMonotonic {
		t.Error("row map should be monotonic")
	}
	if fmt.Sprint(pm.UnusedRows) != fmt.Sprint([]int{2, 3, 4, 5, 7, 8, 10}) {
		t.Errorf("unused rows = %v", pm.UnusedRows)
	}

	// The sidecar on disk must carry the same table, since that is what a later
	// implementation step reads.
	raw, err := os.ReadFile(filepath.Join(dir, "f-rightLeg-front.json"))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk struct {
		ProbeMap struct {
			RowMap []int `json:"row_map"`
			ColMap []int `json:"col_map"`
		} `json:"probe_map"`
	}
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatalf("sidecar is not valid JSON: %v", err)
	}
	if fmt.Sprint(onDisk.ProbeMap.RowMap) != fmt.Sprint(rows) {
		t.Errorf("sidecar row_map = %v, want %v", onDisk.ProbeMap.RowMap, rows)
	}
}

func TestRetriesTransportFailures(t *testing.T) {
	dir := t.TempDir()
	oracle := &probeEchoOracle{t: t, rows: []int{0, 1}, cols: []int{0, 1}, fail: 2}
	srv := httptest.NewServer(oracle)
	defer srv.Close()

	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	plans := filterPlans(all["faces"], "f-head-front")
	c := newTestCapturer(t, srv, dir, 0, 0)
	c.cfg.retries = 3 // two failures, then success
	st := c.runPlans(context.Background(), plans)
	if st.Captured != 1 {
		t.Fatalf("captured %d of 1 after retries (failed=%d)", st.Captured, st.Failed)
	}
	// One attempt plus two retries: the third call is the one that answers.
	if oracle.calls != 3 {
		t.Errorf("oracle saw %d calls, want 3 (1 attempt + 2 retries)", oracle.calls)
	}
}

// buildProbeOutput renders a sprite that samples a probed face with a known,
// deliberately irregular row map so the analysis can be checked exactly.
func buildProbeOutput(src uvRect, rowMap, colMap []int, w, h int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// A non-grey backdrop everywhere, so stray pixels cannot be mistaken
			// for a probe sample.
			img.SetNRGBA(x, y, color.NRGBA{200, 40, 40, 255})
		}
	}
	ox, oy := 3, 2
	for dy := range rowMap {
		for dx := range colMap {
			v := greyProbeValue(colMap[dx], rowMap[dy], src, probeModeGrey)
			img.SetNRGBA(ox+dx, oy+dy, color.NRGBA{v, v, v, 255})
		}
	}
	return img
}

// TestAnalyzeProbeRecoversTheFalsifiedPattern is the regression test for the
// documented reality: rLeg front (12 source rows -> 6 destinations) samples
// {0,1,6,6,9,11}, not the {1,3,5,7,9,11} that floor((d+0.5)*S/D) produces.
func TestAnalyzeProbeRecoversTheFalsifiedPattern(t *testing.T) {
	src := uvRect{X: 4, Y: 20, W: 4, H: 12}
	rowMap := []int{0, 1, 6, 6, 9, 11}
	colMap := []int{0, 1, 2, 3, 3}
	img := buildProbeOutput(src, rowMap, colMap, 22, 32)

	pm := analyzeProbe(img, src, probeModeGrey)
	if pm.OriginX != 3 || pm.OriginY != 2 {
		t.Errorf("origin = (%d,%d), want (3,2)", pm.OriginX, pm.OriginY)
	}
	if pm.Width != len(colMap) || pm.Height != len(rowMap) {
		t.Fatalf("observed %dx%d, want %dx%d", pm.Width, pm.Height, len(colMap), len(rowMap))
	}
	for i, want := range rowMap {
		if pm.RowMap[i] != want {
			t.Errorf("row_map[%d] = %d, want %d (full: %v)", i, pm.RowMap[i], want, pm.RowMap)
		}
	}
	for i, want := range colMap {
		if pm.ColMap[i] != want {
			t.Errorf("col_map[%d] = %d, want %d (full: %v)", i, pm.ColMap[i], want, pm.ColMap)
		}
	}
	// The repeated row 6 is the evidence that the ratio is not integer.
	if !pm.RowMonotonic {
		t.Error("row map should be monotonic")
	}
	wantUnused := []int{2, 3, 4, 5, 7, 8, 10}
	if fmt.Sprint(pm.UnusedRows) != fmt.Sprint(wantUnused) {
		t.Errorf("unused rows = %v, want %v", pm.UnusedRows, wantUnused)
	}
}

// TestAnalyzeProbeReportsRowConflicts covers a face whose sampling is not a pure
// row map: two pixels on the same destination row sampling different source rows.
// That must be surfaced, not silently resolved by picking one.
func TestAnalyzeProbeReportsRowConflicts(t *testing.T) {
	src := uvRect{X: 8, Y: 8, W: 8, H: 8}
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetNRGBA(x, y, color.NRGBA{200, 40, 40, 255})
		}
	}
	// Row 0 of the observed area says source row 2 at x=0 and source row 3 at x=1.
	img.SetNRGBA(0, 0, color.NRGBA{2 * 16, 2 * 16, 2 * 16, 255})
	img.SetNRGBA(1, 0, color.NRGBA{3*16 + 1, 3*16 + 1, 3*16 + 1, 255})
	pm := analyzeProbe(img, src, probeModeGrey)
	if len(pm.RowConflicts) == 0 {
		t.Fatal("a row whose pixels disagree about the source row must be reported")
	}
	if !strings.Contains(pm.RowConflicts[0], "rows 2 and 3") {
		t.Errorf("conflict text = %q", pm.RowConflicts[0])
	}
}

func TestAnalyzeProbeIgnoresNonGreyBackdrop(t *testing.T) {
	src := uvRect{X: 8, Y: 8, W: 8, H: 8}
	// An all-backdrop sprite has no probed pixel at all.
	img := image.NewNRGBA(image.Rect(0, 0, 24, 33))
	for y := 0; y < 33; y++ {
		for x := 0; x < 24; x++ {
			img.SetNRGBA(x, y, color.NRGBA{200, 40, 40, 255})
		}
	}
	pm := analyzeProbe(img, src, probeModeGrey)
	if len(pm.Samples) != 0 {
		t.Errorf("found %d samples in a backdrop-only sprite", len(pm.Samples))
	}
	if !strings.Contains(pm.Note, "no probed pixel") {
		t.Errorf("note should say nothing was found: %q", pm.Note)
	}
}

func TestAnalyzeProbeRejectsOutOfRangeValues(t *testing.T) {
	src := uvRect{X: 0, Y: 0, W: 4, H: 4}
	img := image.NewNRGBA(image.Rect(0, 0, 6, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 6; x++ {
			img.SetNRGBA(x, y, color.NRGBA{200, 40, 40, 255})
		}
	}
	// 200 = row 12, col 8: outside a 4x4 probed rect, so it must be ignored even
	// though it happens to be a grey pixel.
	img.SetNRGBA(1, 1, color.NRGBA{200, 200, 200, 255})
	pm := analyzeProbe(img, src, probeModeGrey)
	if len(pm.Samples) != 0 {
		t.Errorf("an out-of-rect grey was accepted as a sample: %+v", pm.Samples)
	}
}

func TestGreyProbeSkinIsolatesOneFace(t *testing.T) {
	skin, r, ok := greyProbeSkin("rightLeg", faceFront, probeModeGrey)
	if !ok {
		t.Fatal("no probe for rightLeg/front")
	}
	// Every second-layer texel must be transparent: the jacket/sleeves/pants are
	// always drawn and would cover the probe.
	for pi := range skinParts {
		for _, rr := range skinParts[pi].Second {
			for y := rr.Y; y < rr.Y+rr.H; y++ {
				for x := rr.X; x < rr.X+rr.W; x++ {
					if a := skin.at(x, y).A; a != 0 {
						t.Fatalf("second layer texel (%d,%d) of %s has alpha %d", x, y, skinParts[pi].Key, a)
					}
				}
			}
		}
	}
	// The probed face must carry the exact encoding.
	for row := 0; row < r.H; row++ {
		for col := 0; col < r.W; col++ {
			want := greyProbeValue(col, row, r, probeModeGrey)
			got := skin.at(r.X+col, r.Y+row)
			if got.R != want || got.G != want || got.B != want || got.A != 255 {
				t.Fatalf("probe texel (%d,%d) = %v, want grey %d", col, row, got, want)
			}
		}
	}
}

func TestRampProbeValueIsAMonotonicLadder(t *testing.T) {
	r := uvRect{W: 4, H: 12}
	prev := -1
	for row := 0; row < r.H; row++ {
		v := int(greyProbeValue(0, row, r, probeModeRamp))
		if v <= prev {
			t.Fatalf("ramp is not increasing at row %d: %d after %d", row, v, prev)
		}
		if got := rampValueToRow(uint8(v), r.H); got != row {
			t.Errorf("rampValueToRow(%d) = %d, want %d", v, got, row)
		}
		prev = v
	}
	if v := greyProbeValue(0, 0, r, probeModeRamp); v != 0 {
		t.Errorf("first ramp value = %d, want 0", v)
	}
	if v := greyProbeValue(0, r.H-1, r, probeModeRamp); v != 255 {
		t.Errorf("last ramp value = %d, want 255", v)
	}
}

// ---------------------------------------------------------------------------
// plans: the parts that must not drift
// ---------------------------------------------------------------------------

func TestPlansCoverDocumentedEnums(t *testing.T) {
	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	poses := map[string]bool{}
	hats := map[string]bool{}
	outlines := map[int]bool{}
	for _, p := range all["matrix"] {
		poses[p.Opt.Pose] = true
		hats[p.Opt.HatLayer] = true
		outlines[p.Opt.Outline] = true
	}
	// Exactly the live enumerations, no invented values.
	for _, want := range []string{"standing", "both-up", "both-legs-up", "one-up", "crouching", "head-only"} {
		if !poses[want] {
			t.Errorf("matrix is missing pose %q", want)
		}
	}
	for _, bad := range []string{"both-arms-up", "one-arm-up"} {
		if poses[bad] {
			t.Errorf("matrix uses %q, which the oracle rejects with 400", bad)
		}
	}
	for _, want := range []string{"off", "flat", "outer"} {
		if !hats[want] {
			t.Errorf("matrix is missing hatLayer %q", want)
		}
	}
	for _, want := range []int{0, 1, 2} {
		if !outlines[want] {
			t.Errorf("matrix is missing outline %d", want)
		}
	}
}

func TestPlanIDsAreUnique(t *testing.T) {
	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for sub, plans := range all {
		if sub == "all" {
			continue
		}
		for _, p := range plans {
			if prev, dup := seen[p.ID]; dup {
				t.Errorf("id %q appears in both %s and %s", p.ID, prev, sub)
			}
			seen[p.ID] = sub
		}
	}
	// "all" is the concatenation of the four, so it must have every id once.
	if len(all["all"]) != len(seen) {
		t.Errorf(`"all" has %d plans, the subcommands together have %d`, len(all["all"]), len(seen))
	}
}

func TestEveryPlanSendsSyntheticPNGOrAKnownBombPayload(t *testing.T) {
	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	for sub, plans := range all {
		for _, p := range plans {
			if len(p.Skin.PNG) == 0 {
				if !strings.HasPrefix(p.ID, "b-empty") {
					t.Errorf("%s/%s has an empty payload", sub, p.ID)
				}
				continue
			}
			if _, err := png.DecodeConfig(bytes.NewReader(p.Skin.PNG)); err != nil {
				if p.Kind == "bomb" && (strings.HasPrefix(p.ID, "b-garbage") || strings.Contains(p.ID, "ihdr")) {
					continue // deliberately not decodable
				}
				t.Errorf("%s/%s does not start with a valid PNG: %v", sub, p.ID, err)
			}
		}
	}
}

func TestFacePlansProbeEveryVisibleFace(t *testing.T) {
	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	probed := map[string]bool{}
	for _, p := range all["faces"] {
		if p.Probe == nil {
			t.Errorf("%s: a faces plan must carry a probe target", p.ID)
			continue
		}
		probed[p.ID] = true
		if p.Opt.Shading != 0 {
			t.Errorf("%s: a probe needs shading=0 or the grey value is scaled", p.ID)
		}
		if p.Opt.Outline != 0 {
			t.Errorf("%s: a probe needs outline=0 or extra pixels appear", p.ID)
		}
	}
	// The standing visible faces plus the crouching left-limb side faces plus the
	// second-layer probes.
	for _, part := range []string{"head", "body", "rightArm", "rightLeg"} {
		for _, face := range []string{faceFront, faceSideA} {
			id := fmt.Sprintf("f-%s-%s", part, faceSlug(face))
			if !probed[id] {
				t.Errorf("missing probe %s", id)
			}
		}
	}
	if !probed["f-second-head-front"] {
		t.Error("missing the hat second-layer probe")
	}
	if !probed["f-second-body-front"] {
		t.Error("missing the jacket second-layer probe")
	}
}

// TestOptionalProbeMissIsNotAFailure covers the documented invisibility of the
// left limb side faces while standing: finding no probed pixel there confirms the
// visibility table and must be recorded as an expected miss.
func TestOptionalProbeMissIsNotAFailure(t *testing.T) {
	var optional, required int
	for _, p := range mustPlans(t)["faces"] {
		if p.Probe == nil {
			t.Fatalf("%s: no probe target", p.ID)
		}
		if p.Probe.Optional {
			optional++
			if !strings.Contains(p.Note, "visibility control") && !strings.Contains(p.Note, "miss here") {
				t.Errorf("%s: an optional probe should say why: %q", p.ID, p.Note)
			}
		} else {
			required++
		}
	}
	if optional == 0 {
		t.Error("the left limb side probes should be optional (documented as invisible while standing)")
	}
	if required == 0 {
		t.Error("the visible faces must not all be optional")
	}
}

func TestProbeMapNoteMarksExpectedMiss(t *testing.T) {
	// An all-backdrop sprite yields an expected miss for an optional probe.
	img := image.NewNRGBA(image.Rect(0, 0, 22, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 22; x++ {
			img.SetNRGBA(x, y, color.NRGBA{200, 40, 40, 255})
		}
	}
	pm := analyzeProbe(img, uvRect{X: 0, Y: 20, W: 4, H: 12}, probeModeGrey)
	if len(pm.Samples) != 0 {
		t.Fatalf("got %d samples", len(pm.Samples))
	}
	// analyzeProbe itself stays neutral; the capture path adds the EXPECTED MISS
	// prefix. Assert the neutral text here and the prefix below in the wiring test.
	if !strings.Contains(pm.Note, "no probed pixel found") {
		t.Errorf("note = %q", pm.Note)
	}
}

func mustPlans(t *testing.T) map[string][]*plan {
	t.Helper()
	all, err := buildPlans(defaultConfig())
	if err != nil {
		t.Fatalf("buildPlans: %v", err)
	}
	return all
}

// TestOptionalProbeMissEndToEnd drives an optional probe through a capture where
// the oracle returns no probed pixel, and checks the recorded miss.
func TestOptionalProbeMissEndToEnd(t *testing.T) {
	dir := t.TempDir()
	// rows/cols empty => the echo oracle renders only the backdrop.
	oracle := &probeEchoOracle{t: t, rows: nil, cols: nil}
	srv := httptest.NewServer(oracle)
	defer srv.Close()

	plans := filterPlans(mustPlans(t)["faces"], "f-leftLeg-side-a")
	if len(plans) != 1 {
		t.Fatalf("got %d plans, want 1", len(plans))
	}
	c := newTestCapturer(t, srv, dir, 0, 0)
	if st := c.runPlans(context.Background(), plans); st.Captured != 1 || st.Failed != 0 {
		t.Fatalf("run: %+v", st)
	}
	man, err := loadManifest(filepath.Join(dir, manifestFile))
	if err != nil {
		t.Fatal(err)
	}
	e := man.index["f-leftLeg-side-a"]
	if e == nil || e.ProbeMap == nil {
		t.Fatalf("missing probe map: %+v", e)
	}
	if !e.ProbeOptional {
		t.Error("the entry should be flagged optional")
	}
	if !strings.HasPrefix(e.ProbeMap.Note, "EXPECTED MISS") {
		t.Errorf("note = %q, want an EXPECTED MISS prefix", e.ProbeMap.Note)
	}
	if st := c.runPlans(context.Background(), plans); st.OutcomeOdd != 0 || st.SizeWrong != 0 {
		t.Errorf("an expected miss must not register as a mismatch: %+v", st)
	}
}

func TestViewPlansCoverBothCameras(t *testing.T) {
	plans, err := buildViewPlans()
	if err != nil {
		t.Fatal(err)
	}
	views := map[string]int{}
	for _, p := range plans {
		views[p.Opt.View]++
	}
	if views["right"] == 0 || views["left"] == 0 {
		t.Errorf("the view probe must capture both cameras, got %v", views)
	}
	if views["right"] != views["left"] {
		t.Errorf("the view probe must be balanced, got %v", views)
	}
}

func TestExpandRepeatsAndFilter(t *testing.T) {
	base := []*plan{{ID: "a", Note: "n"}, {ID: "b", Note: "n"}}
	twice := expandRepeats(base, 2)
	if len(twice) != 4 {
		t.Fatalf("expandRepeats(2) = %d plans, want 4", len(twice))
	}
	ids := map[string]bool{}
	for _, p := range twice {
		ids[p.ID] = true
	}
	for _, want := range []string{"a", "b", "a-r2", "b-r2"} {
		if !ids[want] {
			t.Errorf("missing id %q in %v", want, ids)
		}
	}
	if got := len(filterPlans(twice, "a")); got != 2 {
		t.Errorf("filter %q matched %d plans, want 2", "a", got)
	}
	if got := len(filterPlans(twice, "A")); got != 2 {
		t.Errorf("filter must be case-insensitive, matched %d", got)
	}
	if got := len(filterPlans(twice, "zzz")); got != 0 {
		t.Errorf("filter matched %d plans for a nonexistent substring", got)
	}
}

// ---------------------------------------------------------------------------
// argument parsing
// ---------------------------------------------------------------------------

func TestParseArgs(t *testing.T) {
	cfg, sub, err := parseArgs([]string{"matrix", "-interval", "3s", "-cap", "7", "-out", "/tmp/x"}, io.Discard)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if sub != "matrix" {
		t.Errorf("sub = %q", sub)
	}
	if cfg.interval != 3*time.Second || cfg.cap != 7 || cfg.outDir != "/tmp/x" {
		t.Errorf("cfg = %+v", cfg)
	}

	if _, _, err := parseArgs([]string{"faces", "-interval", "-1s"}, io.Discard); err == nil {
		t.Error("a negative interval must be refused")
	}
	if _, _, err := parseArgs([]string{"faces", "-cap", "-1"}, io.Discard); err == nil {
		t.Error("a negative cap must be refused")
	}
	if _, _, err := parseArgs([]string{"faces", "-variant", "bogus"}, io.Discard); err == nil {
		t.Error("an unknown variant must be refused")
	}
	if _, _, err := parseArgs([]string{"faces", "-repeat", "0"}, io.Discard); err == nil {
		t.Error("repeat 0 must be refused")
	}
	if _, _, err := parseArgs([]string{"matrix", "extra"}, io.Discard); err == nil {
		t.Error("a stray positional argument must be refused")
	}
}

func TestParseArgsDefaultsAreSafe(t *testing.T) {
	cfg, sub, err := parseArgs([]string{"bomb"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if sub != "bomb" {
		t.Errorf("sub = %q", sub)
	}
	// The rate limit is the whole safety story for this tool; assert it holds.
	if cfg.interval < 10*time.Second {
		t.Errorf("default interval = %s, want at least 10s", cfg.interval)
	}
	if cfg.cap <= 0 || cfg.cap > 500 {
		t.Errorf("default cap = %d, want a small positive number", cfg.cap)
	}
	if !strings.HasPrefix(cfg.outDir, "_captures") {
		t.Errorf("default out dir = %q, want the workspace capture dir", cfg.outDir)
	}
}

func TestRunRejectsUnknownSubcommand(t *testing.T) {
	err := run([]string{"nope"}, io.Discard)
	if err == nil {
		t.Fatal("an unknown subcommand must fail")
	}
	if !strings.Contains(err.Error(), "usage") && err != errUsage {
		t.Logf("error was %v (usage is expected)", err)
	}
}

func TestRunRejectsNoSubcommand(t *testing.T) {
	if err := run(nil, io.Discard); err != errUsage {
		t.Errorf("no subcommand should print usage, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// manifest
// ---------------------------------------------------------------------------

func TestManifestRoundTripAndDedupe(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, manifestFile)

	m, err := loadManifest(path)
	if err != nil {
		t.Fatalf("loadManifest on a missing file: %v", err)
	}
	if m.has("x") {
		t.Error("a fresh manifest must not contain ids")
	}
	e := &manifestEntry{ID: "x", InputSHA256: "abc", ExpectedWidth: 22, ExpectedHeight: 32}
	m.put(e)
	if err := m.save(path); err != nil {
		t.Fatalf("save: %v", err)
	}

	got, err := loadManifest(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !got.has("x") {
		t.Fatal("reloaded manifest lost id x")
	}
	if got.index["x"].ExpectedWidth != 22 {
		t.Errorf("width round trip = %d", got.index["x"].ExpectedWidth)
	}

	// Replacing an id must not append a duplicate row.
	got.put(&manifestEntry{ID: "x", ExpectedWidth: 24})
	if n := len(got.Entries); n != 1 {
		t.Errorf("after replacing an id the manifest has %d entries, want 1", n)
	}
	if got.index["x"].ExpectedWidth != 24 {
		t.Errorf("replacement was not applied: %d", got.index["x"].ExpectedWidth)
	}
}

func TestManifestEntriesAreSortedAndVersioned(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, manifestFile)
	m, _ := loadManifest(path)
	for _, id := range []string{"z", "a", "m"} {
		m.put(&manifestEntry{ID: id})
	}
	if err := m.save(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Version int `json:"version"`
		Entries []struct {
			ID string `json:"id"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if parsed.Version != manifestVersion {
		t.Errorf("version = %d, want %d", parsed.Version, manifestVersion)
	}
	var ids []string
	for _, e := range parsed.Entries {
		ids = append(ids, e.ID)
	}
	if fmt.Sprint(ids) != fmt.Sprint([]string{"a", "m", "z"}) {
		t.Errorf("entries are not sorted: %v", ids)
	}
}

func TestManifestRejectsCorruptFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, manifestFile)
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadManifest(path); err == nil {
		t.Fatal("a corrupt manifest must be reported, not silently replaced")
	}
}

// TestSidecarJSONCarriesTheRequiredFields checks the four data points the task
// asks the manifest to record, at the JSON level (not just the struct level).
func TestSidecarJSONCarriesTheRequiredFields(t *testing.T) {
	e := &manifestEntry{
		ID:                 "unit",
		Options:            baseOptions(),
		InputSHA256:        "deadbeef",
		ExpectedWidth:      24,
		ExpectedHeight:     33,
		DecodedPixelSHA256: "cafebabe",
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"input_sha256", "options", "expected_width", "expected_height", "decoded_pixel_sha256"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("sidecar JSON has no %q key", key)
		}
	}
	opts, ok := raw["options"].(map[string]any)
	if !ok {
		t.Fatalf("options is not an object: %T", raw["options"])
	}
	for _, key := range []string{"model", "view", "pose", "hatLayer", "background", "outline", "shading"} {
		if _, ok := opts[key]; !ok {
			t.Errorf("options has no %q key", key)
		}
	}
}
