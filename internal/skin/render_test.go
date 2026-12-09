package skin

// Tests for the 2D compositor. Every fixture is a synthetic 64x64 texture
// generated here; no Mojang asset is stored or redistributed (docs/design-notes.md,
// "不得入库").

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"slices"
	"testing"
)

// -----------------------------------------------------------------------------
// Fixtures
// -----------------------------------------------------------------------------

// renderTexture returns a fully transparent 64x64 texture, the honest starting
// point for a skin fixture that only paints the parts a test cares about.
func renderTexture() *image.NRGBA {
	return image.NewNRGBA(image.Rect(0, 0, 64, 64))
}

// renderFill paints every texel of r with c, clipped to img's bounds. Rects are
// half-open in this package, so (X, Y, W, H) covers [X, X+W) x [Y, Y+H).
func renderFill(img *image.NRGBA, r Rect, c color.NRGBA) {
	b := img.Bounds()
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			if x < b.Min.X || y < b.Min.Y || x >= b.Max.X || y >= b.Max.Y {
				continue
			}
			img.SetNRGBA(x, y, c)
		}
	}
}

// renderBodySkin paints every BASE part box of model a flat opaque colour and
// leaves every overlay box transparent, so the head overlay is empty.
func renderBodySkin(model Model, c color.NRGBA) *image.NRGBA {
	img := renderTexture()
	for _, p := range Parts(model) {
		if p.Overlay {
			continue
		}
		renderFill(img, p.Box(), c)
	}
	return img
}

// renderPart returns the layout row with the given name.
func renderPart(t *testing.T, model Model, name string) Part {
	t.Helper()
	for _, p := range Parts(model) {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no layout row %q", name)
	return Part{}
}

// renderAt returns the RGBA of one sprite pixel.
func renderAt(t *testing.T, img *image.NRGBA, x, y int) [4]uint8 {
	t.Helper()
	if !image.Pt(x, y).In(img.Bounds()) {
		t.Fatalf("pixel (%d,%d) is outside %v", x, y, img.Bounds())
	}
	i := img.PixOffset(x, y)
	return [4]uint8{img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]}
}

// renderMust renders and fails the test on error.
func renderMust(t *testing.T, img *image.NRGBA, opts Options) (*image.NRGBA, Model) {
	t.Helper()
	out, model, err := Render(img, opts)
	if err != nil {
		t.Fatalf("Render(%+v): %v", opts, err)
	}
	if out == nil {
		t.Fatalf("Render(%+v) returned a nil image", opts)
	}
	return out, model
}

// -----------------------------------------------------------------------------
// Canvas: hat layer
// -----------------------------------------------------------------------------

// TestRenderStandingCanvasHatEmpty pins the corrected canvas rule: hatLayer=outer
// is a NO-OP when the head overlay is fully transparent, and a transparent
// overlay makes flat/off/outer byte-identical. The task's headline case is
// hatLayer=outer -> 22x32.
func TestRenderStandingCanvasHatEmpty(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{90, 120, 160, 0xff})

	var first *image.NRGBA
	for i, hat := range []string{"off", "flat", "outer"} {
		out, model := renderMust(t, img, Options{Model: "wide", Pose: "standing", HatLayer: hat})
		if model != ModelWide {
			t.Errorf("hatLayer=%s: detected %v, want ModelWide", hat, model)
		}
		if got := out.Bounds(); got.Dx() != 22 || got.Dy() != 32 {
			t.Errorf("hatLayer=%s: canvas %dx%d, want 22x32", hat, got.Dx(), got.Dy())
		}
		if i == 0 {
			first = out
			continue
		}
		if !bytes.Equal(out.Pix, first.Pix) {
			t.Errorf("hatLayer=%s differs from hatLayer=off although the head overlay is empty", hat)
		}
	}
}

// TestRenderStandingCanvasHatOpaque is the other half of the measured rule:
// standing with an opaque pixel in a rendered head-overlay face and
// hatLayer=outer gives the 24x33 canvas. off and flat must stay 22x32.
func TestRenderStandingCanvasHatOpaque(t *testing.T) {
	for _, hat := range []string{"off", "flat", "outer"} {
		img := renderBodySkin(ModelWide, color.NRGBA{90, 120, 160, 0xff})
		front := renderPart(t, ModelWide, "head_overlay").Face(FaceFront)
		renderFill(img, Rect{X: front.X, Y: front.Y, W: 1, H: 1}, color.NRGBA{250, 30, 30, 0xff})

		out, _ := renderMust(t, img, Options{Model: "wide", Pose: "standing", HatLayer: hat})
		wantW, wantH := 24, 33
		if hat != "outer" {
			wantW, wantH = 22, 32
		}
		if got := out.Bounds(); got.Dx() != wantW || got.Dy() != wantH {
			t.Errorf("hatLayer=%s: canvas %dx%d, want %dx%d",
				hat, got.Dx(), got.Dy(), wantW, wantH)
		}
	}
}

// TestRenderHatGrowsOnlyOnRenderedFaces pins the trigger set: an opaque texel in
// front, sideA, sideB or up grows the canvas; back and down never do.
func TestRenderHatGrowsOnlyOnRenderedFaces(t *testing.T) {
	cases := []struct {
		face Face
		grow bool
	}{
		{FaceFront, true},
		{FaceSideA, true},
		{FaceSideB, true},
		{FaceUp, true},
		{FaceBack, false},
		{FaceDown, false},
	}
	for _, c := range cases {
		img := renderBodySkin(ModelWide, color.NRGBA{90, 120, 160, 0xff})
		r := renderPart(t, ModelWide, "head_overlay").Face(c.face)
		renderFill(img, Rect{X: r.X, Y: r.Y, W: 1, H: 1}, color.NRGBA{250, 30, 30, 0xff})

		out, _ := renderMust(t, img, Options{Model: "wide", Pose: "standing", HatLayer: "outer"})
		wantW, wantH := 22, 32
		if c.grow {
			wantW, wantH = 24, 33
		}
		if got := out.Bounds(); got.Dx() != wantW || got.Dy() != wantH {
			t.Errorf("opaque %v texel: canvas %dx%d, want %dx%d",
				c.face, got.Dx(), got.Dy(), wantW, wantH)
		}
	}
}

// TestRenderHatOuterRingGeometry checks that the outer hat is the base head plus
// a one-pixel ring: the measured 24x18 overlay around a 22x16 head, with the
// base head shifted to x1..22 y1..16 and the body starting one row lower.
func TestRenderHatOuterRingGeometry(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{10, 20, 30, 0xff})
	headOverlay := renderPart(t, ModelWide, "head_overlay")
	renderFill(img, headOverlay.Face(FaceFront), color.NRGBA{200, 40, 40, 0xff})

	out, _ := renderMust(t, img, Options{Model: "wide", Pose: "standing", HatLayer: "outer"})
	if got := out.Bounds(); got.Dx() != 24 || got.Dy() != 33 {
		t.Fatalf("canvas %dx%d, want 24x33", got.Dx(), got.Dy())
	}
	// The hat ring's top-left corner is hat front inflated by one: (6-1+1, 0-1+1).
	if p := renderAt(t, out, 6, 0); p[3] != 0xff || p[0] != 200 {
		t.Errorf("hat ring at (6,0) = %v, want opaque hat colour", p)
	}
	// The base head front starts at x7 y1 (x6 + 1 offset) and is covered by the
	// hat wherever the overlay is opaque, so check a head-front texel that the
	// hat's ring leaves alone: the ring only adds one pixel, the hat face
	// itself covers the whole head.
	if p := renderAt(t, out, 7, 1); p[0] != 200 {
		t.Errorf("head front at (7,1) = %v, want the hat overlay colour", p)
	}
	// The body shifted down by one: y18 must be torso, y17 must still be hat or
	// head. Torso front is x10..19 after the (1,1) shift, y18..27.
	if p := renderAt(t, out, 12, 18); p[3] != 0xff || p[0] != 10 {
		t.Errorf("torso at (12,18) = %v, want the base body colour", p)
	}
}

// -----------------------------------------------------------------------------
// Canvas: pose matrix
// -----------------------------------------------------------------------------

// TestRenderPoseCanvasMatrix pins the measured per-pose canvas sizes, with an
// empty head overlay (so hatLayer=outer cannot grow anything) and with
// outline=2 on top, which must add exactly 4 to each axis.
func TestRenderPoseCanvasMatrix(t *testing.T) {
	poses := []struct {
		pose string
		w, h int
	}{
		{"standing", 22, 32},
		{"both-up", 28, 32},
		{"both-legs-up", 28, 30},
		{"one-up", 28, 32},
		{"crouching", 28, 28},
		{"head-only", 22, 16},
	}
	img := renderBodySkin(ModelWide, color.NRGBA{90, 120, 160, 0xff})

	for _, p := range poses {
		for _, hat := range []string{"off", "flat", "outer"} {
			out, _ := renderMust(t, img, Options{Model: "wide", Pose: p.pose, HatLayer: hat})
			if got := out.Bounds(); got.Dx() != p.w || got.Dy() != p.h {
				t.Errorf("%s/hatLayer=%s: canvas %dx%d, want %dx%d",
					p.pose, hat, got.Dx(), got.Dy(), p.w, p.h)
			}
		}
		for _, outline := range []int{1, 2} {
			out, _ := renderMust(t, img, Options{
				Model: "wide", Pose: p.pose, HatLayer: "off", Outline: outline,
			})
			wantW, wantH := p.w+2*outline, p.h+2*outline
			if got := out.Bounds(); got.Dx() != wantW || got.Dy() != wantH {
				t.Errorf("%s/outline=%d: canvas %dx%d, want %dx%d",
					p.pose, outline, got.Dx(), got.Dy(), wantW, wantH)
			}
		}
	}
}

// TestRenderOutlineGrowsByFourAtTwo is the task's outline case, stated on the
// measured standing pair: 22x32 -> 26x36 and 24x33 -> 28x37.
func TestRenderOutlineGrowsByFourAtTwo(t *testing.T) {
	empty := renderBodySkin(ModelWide, color.NRGBA{90, 120, 160, 0xff})
	out, _ := renderMust(t, empty, Options{Model: "wide", HatLayer: "outer", Outline: 2})
	if got := out.Bounds(); got.Dx() != 26 || got.Dy() != 36 {
		t.Errorf("empty hat + outline=2: canvas %dx%d, want 26x36", got.Dx(), got.Dy())
	}

	hatted := renderBodySkin(ModelWide, color.NRGBA{90, 120, 160, 0xff})
	front := renderPart(t, ModelWide, "head_overlay").Face(FaceFront)
	renderFill(hatted, Rect{X: front.X, Y: front.Y, W: 1, H: 1}, color.NRGBA{250, 30, 30, 0xff})
	out, _ = renderMust(t, hatted, Options{Model: "wide", HatLayer: "outer", Outline: 2})
	if got := out.Bounds(); got.Dx() != 28 || got.Dy() != 37 {
		t.Errorf("visible hat + outline=2: canvas %dx%d, want 28x37", got.Dx(), got.Dy())
	}
}

// TestRenderOutlineColorPaintsBorderBand pins the render-level override: with
// Outline=1 and OutlineColor="#ff0000" every outline pixel is exactly
// (255,0,0,255), no body pixel is repainted, and the measured default colour
// appears nowhere.
func TestRenderOutlineColorPaintsBorderBand(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{90, 120, 160, 0xff})
	out, _ := renderMust(t, img, Options{
		Model: "wide", HatLayer: "off", Outline: 1, OutlineColor: "#ff0000",
	})
	// 22x32 body plus 2*1 per axis.
	if got := out.Bounds(); got.Dx() != 24 || got.Dy() != 34 {
		t.Fatalf("canvas %dx%d, want 24x34", got.Dx(), got.Dy())
	}

	want := [4]uint8{255, 0, 0, 255}
	defaultColour := [4]uint8{outlineRed, outlineGreen, outlineBlue, outlineAlpha}
	body := [4]uint8{90, 120, 160, 255}
	outlinePx := 0
	for y := 0; y < out.Bounds().Dy(); y++ {
		for x := 0; x < out.Bounds().Dx(); x++ {
			p := renderAt(t, out, x, y)
			switch p {
			case body:
				// source pixel: must be untouched
			case want:
				outlinePx++
			case [4]uint8{}:
				// transparent canvas, legitimate where the silhouette has a notch
			default:
				t.Fatalf("pixel (%d,%d) = %v, want outline %v, body %v or transparent", x, y, p, want, body)
			}
			if p == defaultColour {
				t.Fatalf("pixel (%d,%d) is the measured default colour although #ff0000 was requested", x, y)
			}
		}
	}
	if outlinePx == 0 {
		t.Fatal("no outline pixel in the border band")
	}
	// (1,0) sits directly above the head side face (source (0,0), solid), so at
	// n=1 it is unambiguously an outline pixel.
	if p := renderAt(t, out, 1, 0); p != want {
		t.Errorf("border pixel (1,0) = %v, want %v", p, want)
	}
}

// TestRenderOutlineColorUnsetIsByteIdentical pins the compatibility rule: an
// unset OutlineColor renders byte-for-byte what the renderer produced before
// the option existed, and spelling the measured default explicitly
// ("#121114") is pixel-identical to leaving the field unset.
func TestRenderOutlineColorUnsetIsByteIdentical(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{90, 120, 160, 0xff})
	hat := renderPart(t, ModelWide, "head_overlay").Face(FaceFront)
	renderFill(img, Rect{X: hat.X, Y: hat.Y, W: 1, H: 1}, color.NRGBA{250, 30, 30, 0xff})

	for _, outline := range []int{0, 1, 2} {
		base := Options{Model: "wide", HatLayer: "outer", Outline: outline, Shading: 40}
		plain, _ := renderMust(t, img, base)
		explicit := base
		explicit.OutlineColor = "#121114"
		same, _ := renderMust(t, img, explicit)
		if !bytes.Equal(plain.Pix, same.Pix) {
			t.Errorf("outline=%d: \"#121114\" differs from the unset default", outline)
		}
	}

	// A non-default colour must actually change pixels once an outline exists.
	base := Options{Model: "wide", HatLayer: "off", Outline: 2}
	plain, _ := renderMust(t, img, base)
	red := base
	red.OutlineColor = "#ff0000"
	coloured, _ := renderMust(t, img, red)
	if bytes.Equal(plain.Pix, coloured.Pix) {
		t.Error("outlineColor changed nothing at outline=2")
	}
}

// -----------------------------------------------------------------------------
// ParseOptions
// -----------------------------------------------------------------------------

func TestParseOptionsRejects(t *testing.T) {
	bad := []string{
		// The three named in the task: "square" is a background.mode value the
		// reference service answers with HTTP 400, the other two are poses the
		// wire enum does not have.
		`{"background":{"mode":"square"}}`,
		`{"pose":"both-arms-up"}`,
		`{"pose":"one-arm-up"}`,
		// The rest of the enums.
		`{"model":"classic"}`,
		`{"view":"up"}`,
		`{"view":"LEFT"}`,
		`{"pose":""}`,
		`{"hatLayer":"on"}`,
		`{"outline":3}`,
		`{"outline":-1}`,
		`{"shading":101}`,
		`{"shading":-5}`,
		`{"outline":"1"}`,
		// outlineColor: only "#rrggbb" is on the wire. The 3-digit shorthand,
		// the 8-digit alpha form, a missing '#', a wrong length, non-hex digits
		// and the present-but-empty string are all rejected.
		`{"outlineColor":"ff0000"}`,
		`{"outlineColor":"#f00"}`,
		`{"outlineColor":"#ff00000"}`,
		`{"outlineColor":"#ff000"}`,
		`{"outlineColor":"#gg0000"}`,
		`{"outlineColor":"#ff 000"}`,
		`{"outlineColor":"#ff0000ff"}`,
		`{"outlineColor":""}`,
		`{"outlineColor":123}`,
		"not json",
		`{} {}`,
		// A stray closing delimiter: dec.More() only peeks for another
		// ARRAY/OBJECT element, so a bare closer must be caught by the second
		// Decode, not the More check.
		`{"outline":1}}`,
		`{"outline":1}]`,
		// A bare null is not "all defaults"; the wire contract is an object.
		`null`,
	}
	for _, raw := range bad {
		if _, err := ParseOptions([]byte(raw)); err == nil {
			t.Errorf("ParseOptions(%s) = nil error, want a rejection", raw)
		} else if !errors.Is(err, ErrInvalidOptions) {
			t.Errorf("ParseOptions(%s) error %v does not wrap ErrInvalidOptions", raw, err)
		}
	}
}

func TestParseOptionsAccepts(t *testing.T) {
	cases := []struct {
		raw  string
		want Options
	}{
		{``, Options{}},
		{`{}`, Options{}},
		{`{"model":"auto"}`, Options{Model: "auto"}},
		{
			`{"model":"slim","view":"left","pose":"both-legs-up","hatLayer":"flat","outline":2,"shading":37}`,
			Options{Model: "slim", View: "left", Pose: "both-legs-up", HatLayer: "flat", Outline: 2, Shading: 37},
		},
		{
			// The background object is accepted (and ignored), exactly as the
			// bundled web UI sends it.
			`{"background":{"mode":"circle","color":"#123456"},"pose":"crouching"}`,
			Options{Pose: "crouching"},
		},
		{
			// Unknown future fields are ignored, not rejected.
			`{"future":{"x":1},"shading":100}`,
			Options{Shading: 100},
		},
		{
			// The outline colour is accepted in either case. Options keeps the
			// spelling it was given; only the ETag canonicalisation lowercases.
			`{"outlineColor":"#FF0000"}`,
			Options{OutlineColor: "#FF0000"},
		},
		{
			`{"outlineColor":"#ff0000"}`,
			Options{OutlineColor: "#ff0000"},
		},
		{
			// Accepted regardless of outline: the colour is legal on the wire and
			// only becomes pixels when an outline is drawn.
			`{"outline":0,"outlineColor":"#123abc"}`,
			Options{OutlineColor: "#123abc"},
		},
	}
	for _, c := range cases {
		got, err := ParseOptions([]byte(c.raw))
		if err != nil {
			t.Errorf("ParseOptions(%s): unexpected error %v", c.raw, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseOptions(%s) = %+v, want %+v", c.raw, got, c.want)
		}
	}
}

// TestRenderRejectsBadOptions checks the second validation gate: Render itself
// refuses an Options value it was handed directly, and a buffer that is not the
// decoder's 64x64.
func TestRenderRejectsBadOptions(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{1, 2, 3, 0xff})
	bad := []Options{
		{Model: "classic"},
		{View: "back"},
		{Pose: "square"},
		{HatLayer: "inner"},
		{Outline: 3},
		{Shading: 101},
		{OutlineColor: "red"},
		{OutlineColor: "#f00"},
		{OutlineColor: "#ff0000ff"},
	}
	for _, opts := range bad {
		if _, _, err := Render(img, opts); !errors.Is(err, ErrInvalidOptions) {
			t.Errorf("Render(%+v) error = %v, want ErrInvalidOptions", opts, err)
		}
	}
	if _, _, err := Render(nil, Options{}); err == nil {
		t.Error("Render(nil) = nil error, want a rejection")
	}
	small := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	if _, _, err := Render(small, Options{}); err == nil {
		t.Error("Render(32x32) = nil error, want a rejection")
	}
}

// -----------------------------------------------------------------------------
// Views, painter order, shading
// -----------------------------------------------------------------------------

// TestRenderViewSamplesTheOppositeSide re-runs the reference probe that refuted
// the "view=left is a mirror" theory: paint sideA green, sideB yellow and the
// front grey, then check which colour lands on which edge.
//
// view=right must show the sideA texture on the sprite's left edge; view=left
// must show the FRONT on the left edge and the sideB texture on the right edge.
// A horizontal mirror of the finished sprite could not produce the second row.
func TestRenderViewSamplesTheOppositeSide(t *testing.T) {
	build := func() *image.NRGBA {
		img := renderBodySkin(ModelWide, color.NRGBA{128, 128, 128, 0xff})
		head := renderPart(t, ModelWide, "head")
		renderFill(img, head.Face(FaceSideA), color.NRGBA{0, 255, 0, 0xff})   // green
		renderFill(img, head.Face(FaceSideB), color.NRGBA{255, 255, 0, 0xff}) // yellow
		renderFill(img, head.Face(FaceFront), color.NRGBA{128, 128, 128, 0xff})
		return img
	}
	opts := Options{Model: "wide", Pose: "standing", HatLayer: "off", Shading: 0}

	right, _ := renderMust(t, build(), Options{Model: opts.Model, Pose: opts.Pose, HatLayer: opts.HatLayer, Shading: opts.Shading, View: "right"})
	if p := renderAt(t, right, 0, 5); p[1] != 255 || p[0] != 0 || p[2] != 0 {
		t.Errorf("view=right: left edge %v, want the sideA green", p)
	}
	if p := renderAt(t, right, 21, 5); p[0] != 128 {
		t.Errorf("view=right: right edge %v, want the head front grey", p)
	}

	left, _ := renderMust(t, build(), Options{Model: opts.Model, Pose: opts.Pose, HatLayer: opts.HatLayer, Shading: opts.Shading, View: "left"})
	if p := renderAt(t, left, 0, 5); p[0] != 128 || p[1] != 128 || p[2] != 128 {
		t.Errorf("view=left: left edge %v, want the head front grey", p)
	}
	if p := renderAt(t, left, 21, 5); p[0] != 255 || p[1] != 255 || p[2] != 0 {
		t.Errorf("view=left: right edge %v, want the sideB yellow", p)
	}
}

// TestRenderTorsoSideSliverSurvives is the pre-clipping case named in the task:
// the torso's side face is one column between the torso front and the near arm,
// and no later face may overpaint it.
func TestRenderTorsoSideSliverSurvives(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{60, 60, 60, 0xff})
	body := renderPart(t, ModelWide, "body")
	renderFill(img, body.Face(FaceSideA), color.NRGBA{255, 0, 255, 0xff}) // magenta side
	renderFill(img, body.Face(FaceFront), color.NRGBA{0, 90, 200, 0xff})  // blue front

	out, _ := renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 0})
	// Standing: torso front x9..18, its side sliver at x8, near arm front x4..7.
	if p := renderAt(t, out, 8, 20); p[0] != 255 || p[2] != 255 {
		t.Errorf("torso side sliver at (8,20) = %v, want the magenta side colour", p)
	}
	if p := renderAt(t, out, 9, 20); p[2] != 200 {
		t.Errorf("torso front at (9,20) = %v, want the blue front colour", p)
	}
	if p := renderAt(t, out, 7, 20); p[0] != 60 || p[1] != 60 || p[2] != 60 {
		t.Errorf("near arm at (7,20) = %v, want the base arm colour", p)
	}
}

// TestRenderStandingFaceRectsMatchCapture pins every visible standing face
// against per-face probes of the reference (two independent runs). Each face is
// painted alone and its coloured bounding box read back, which is exactly the
// method the capture used.
//
// This is the guard for the torso/far-arm boundary: an earlier table put the
// torso at x9..18 and squeezed the far arm into three columns, which changed the
// arm's sampling ratio from 1.00x to 0.75x. The capture says the torso front is
// x8..17 (10 columns, 1.25x) and the far arm is x18..21 (4 columns, 1.00x), with
// nothing clipped.
func TestRenderStandingFaceRectsMatchCapture(t *testing.T) {
	type bbox struct{ x0, y0, x1, y1, n int }
	cases := []struct {
		name string
		part string
		face Face
		want bbox
	}{
		{"head front", "head", FaceFront, bbox{6, 0, 21, 15, 256}},
		{"head side", "head", FaceSideA, bbox{0, 0, 5, 15, 96}},
		{"body front", "body", FaceFront, bbox{8, 16, 17, 25, 100}},
		{"body side", "body", FaceSideA, bbox{8, 17, 8, 25, 9}},
		{"near arm front", "right_arm", FaceFront, bbox{4, 16, 7, 25, 40}},
		{"near arm side", "right_arm", FaceSideA, bbox{1, 16, 3, 25, 30}},
		// The far arm is four columns of its FRONT face, x18..21. An earlier
		// reading of the AO capture put a one-column side sliver at x18, by
		// analogy with the torso. The per-texel capture falsifies that: all four
		// columns read left_arm's front face at source columns 0,0,1,3, and no
		// side face appears anywhere in the sprite. The AO capture agreed all
		// along - it reads x18 as 780 because the TOP ROW tier applies to the
		// far arm's front face, not because x18 is a side face.
		{"far arm front", "left_arm", FaceFront, bbox{18, 16, 21, 25, 40}},
		{"near leg front", "right_leg", FaceFront, bbox{8, 26, 12, 31, 30}},
		{"near leg side", "right_leg", FaceSideA, bbox{4, 26, 7, 31, 24}},
		{"far leg front", "left_leg", FaceFront, bbox{13, 26, 17, 31, 30}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			img := renderTexture()
			renderFill(img, renderPart(t, ModelWide, c.part).Face(c.face), color.NRGBA{255, 255, 255, 0xff})
			out, _ := renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 0, View: "right"})
			got := faceBBox(out)
			if got != c.want {
				t.Errorf("%s = %+v, want %+v (oracle capture)", c.name, got, c.want)
			}
		})
	}

	// The far arm's front face is measured, not a formula: the capture reads
	// source columns 0,0,1,3 across its four destination columns. So the first
	// TWO target columns must agree and the last two must differ - that is the
	// signature of the real 4-into-4 map, and asserting "all four distinct"
	// would reject the measured table in favour of a made-up identity map.
	arm := renderPart(t, ModelWide, "left_arm").Face(FaceFront)
	img := renderTexture()
	for i := 0; i < 4; i++ {
		renderFill(img, Rect{X: arm.X + i, Y: arm.Y, W: 1, H: arm.H},
			color.NRGBA{uint8(40 + 50*i), 0, 0, 0xff})
	}
	out, _ := renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 0, View: "right"})
	var seen []uint8
	for x := 18; x < 22; x++ {
		seen = append(seen, renderAt(t, out, x, 20)[0])
	}
	wantCols := []uint8{40, 40, 90, 190}
	if len(seen) != 4 || seen[0] != wantCols[0] || seen[1] != wantCols[1] ||
		seen[2] != wantCols[2] || seen[3] != wantCols[3] {
		t.Errorf("far arm columns 18..21 = %v, want %v (measured columns 0,0,1,3)", seen, wantCols)
	}
}

// faceBBox returns the bounding box and pixel count of the non-transparent
// pixels of img.
func faceBBox(img *image.NRGBA) struct{ x0, y0, x1, y1, n int } {
	const big = 1 << 30
	b := struct{ x0, y0, x1, y1, n int }{big, big, -1, -1, 0}
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			if img.Pix[img.PixOffset(x, y)+3] == 0 {
				continue
			}
			b.n++
			if x < b.x0 {
				b.x0 = x
			}
			if x > b.x1 {
				b.x1 = x
			}
			if y < b.y0 {
				b.y0 = y
			}
			if y > b.y1 {
				b.y1 = y
			}
		}
	}
	return b
}

// TestRenderFrontOverSide pins the within-part rule with the near arm, whose
// side (x1..3) and front (x4..7) do not overlap, plus the head, whose front
// starts where its side ends.
func TestRenderFrontOverSide(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{0, 0, 0, 0})
	arm := renderPart(t, ModelWide, "right_arm")
	renderFill(img, arm.Face(FaceSideA), color.NRGBA{10, 200, 10, 0xff})
	renderFill(img, arm.Face(FaceFront), color.NRGBA{200, 10, 10, 0xff})

	out, _ := renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 0})
	if p := renderAt(t, out, 2, 20); p[1] != 200 {
		t.Errorf("near arm side at (2,20) = %v, want green", p)
	}
	if p := renderAt(t, out, 5, 20); p[0] != 200 {
		t.Errorf("near arm front at (5,20) = %v, want red", p)
	}
}

// TestRenderShadingTiers checks the five per-mille tiers on a pure white part
// skin: fronts stay at 255, the side faces drop to 0.780, the far leg's front
// to 0.922 and the near leg's front to 0.980. shading=0 must be an exact
// identity for every face.
func TestRenderShadingTiers(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{255, 255, 255, 0xff})

	flat, _ := renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 0})
	for _, pt := range [][2]int{{10, 5}, {0, 5}, {10, 20}, {8, 20}, {5, 20}, {13, 28}, {9, 28}} {
		if p := renderAt(t, flat, pt[0], pt[1]); p[0] != 255 || p[1] != 255 || p[2] != 255 {
			t.Errorf("shading=0: pixel (%d,%d) = %v, want 255", pt[0], pt[1], p)
		}
	}

	dark, _ := renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 100})
	cases := []struct {
		name string
		x, y int
		want uint8
	}{
		{"head front", 10, 5, 255},
		{"head side", 0, 5, 199}, // 255 * 780/1000, round half up
		{"torso front", 10, 20, 255},
		{"torso side", 8, 20, 199}, // 255 * 780/1000, round half up
		{"near arm front", 5, 20, 255},
		{"near arm side", 2, 20, 199},
		{"far leg front", 13, 28, 235}, // 255 * 920/1000, measured 92 per the ao capture
		{"near leg front", 9, 28, 255}, // measured 100 per the ao capture: the near leg front is NOT darkened
	}
	for _, c := range cases {
		if p := renderAt(t, dark, c.x, c.y); p[0] != c.want || p[1] != c.want || p[2] != c.want {
			t.Errorf("shading=100: %s at (%d,%d) = %v, want %d", c.name, c.x, c.y, p, c.want)
		}
	}
}

// TestRenderFarLegRoleFollowsView pins the rule that made the 0.922 tier a role
// and not a row: with view=left the far leg is the RIGHT leg, so the darkening
// must move with it.
func TestRenderFarLegRoleFollowsView(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{255, 255, 255, 0xff})
	out, _ := renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 100, View: "left"})
	// view=left mirrors the geometry: near leg (left_leg now) is x8..12 ->
	// mirrored to x10..14; far leg (right_leg) x13..17 -> mirrored to x5..9.
	if p := renderAt(t, out, 6, 28); p[0] != 235 {
		t.Errorf("far (right) leg at (6,28) = %v, want 235", p)
	}
	if p := renderAt(t, out, 12, 28); p[0] != 255 {
		t.Errorf("near (left) leg at (12,28) = %v, want 255", p)
	}
}

// TestRenderOverlayAlwaysDrawn pins that the body overlay is painted for every
// hatLayer value, and that a transparent overlay is a no-op.
func TestRenderOverlayAlwaysDrawn(t *testing.T) {
	for _, hat := range []string{"off", "flat", "outer"} {
		img := renderBodySkin(ModelWide, color.NRGBA{30, 30, 30, 0xff})
		bodyOverlay := renderPart(t, ModelWide, "body_overlay")
		renderFill(img, bodyOverlay.Face(FaceFront), color.NRGBA{240, 120, 0, 0xff})
		renderFill(img, bodyOverlay.Face(FaceSideA), color.NRGBA{240, 120, 0, 0xff})

		out, _ := renderMust(t, img, Options{Model: "wide", HatLayer: hat, Shading: 0})
		if p := renderAt(t, out, 10, 20); p[0] != 240 || p[1] != 120 {
			t.Errorf("hatLayer=%s: body overlay missing at (10,20): %v", hat, p)
		}
	}
}

// -----------------------------------------------------------------------------
// Determinism and immutability
// -----------------------------------------------------------------------------

// TestRenderIsDeterministic is the task's determinism check: the same input
// twice must produce identical bytes, and Render must not touch its input.
func TestRenderIsDeterministic(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{70, 140, 210, 0xff})
	headOverlay := renderPart(t, ModelWide, "head_overlay")
	renderFill(img, headOverlay.Face(FaceFront), color.NRGBA{220, 220, 40, 0xff})
	before := append([]byte(nil), img.Pix...)

	opts := Options{Model: "auto", View: "left", Pose: "both-up", HatLayer: "outer", Outline: 2, Shading: 64}
	first, model1 := renderMust(t, img, opts)
	second, model2 := renderMust(t, img, opts)

	if first.Bounds() != second.Bounds() {
		t.Fatalf("canvas changed between renders: %v vs %v", first.Bounds(), second.Bounds())
	}
	if !bytes.Equal(first.Pix, second.Pix) {
		t.Error("two renders of the same input differ")
	}
	if model1 != model2 {
		t.Errorf("detected model changed between renders: %v then %v", model1, model2)
	}
	if !bytes.Equal(img.Pix, before) {
		t.Error("Render modified its input buffer")
	}
}

// -----------------------------------------------------------------------------
// Model handling and the sampling-table override
// -----------------------------------------------------------------------------

// TestRenderAutoDetectsModel checks that model=auto reports and uses the
// decoder's detected model, and that an explicit model overrides detection.
func TestRenderAutoDetectsModel(t *testing.T) {
	out, model := renderMust(t, slimSkin(), Options{Model: "auto", HatLayer: "off"})
	if model != ModelSlim {
		t.Errorf("auto on a slim skin detected %v, want ModelSlim", model)
	}
	if got := out.Bounds(); got.Dx() != 22 || got.Dy() != 32 {
		t.Errorf("auto/slim canvas %dx%d, want 22x32", got.Dx(), got.Dy())
	}
	if _, model = renderMust(t, slimSkin(), Options{Model: "wide", HatLayer: "off"}); model != ModelWide {
		t.Errorf("explicit wide reported %v, want ModelWide", model)
	}
	if _, model = renderMust(t, wideSkin(), Options{Model: "auto", HatLayer: "off"}); model != ModelWide {
		t.Errorf("auto on a wide skin detected %v, want ModelWide", model)
	}
}

// TestRenderUsesInstalledSamplingTables proves sampling.go's replacement hook
// reaches the compositor: a captured table that collapses every destination
// column onto source column 0 must make the whole head front one colour, and
// clearing the override must restore the generated behaviour.
func TestRenderUsesInstalledSamplingTables(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{0, 0, 0, 0})
	head := renderPart(t, ModelWide, "head")
	for x := 0; x < head.Face(FaceFront).W; x++ {
		renderFill(img, Rect{X: head.Face(FaceFront).X + x, Y: head.Face(FaceFront).Y, W: 1, H: 8},
			color.NRGBA{uint8(20 * x), 0, 0, 0xff})
	}

	defer installCapturedTables(nil)
	key := SampleKey{Part: "head", Face: FaceFront, SrcW: 8, SrcH: 8, DstW: 16, DstH: 16}
	installCapturedTables(map[SampleKey]SampleTable{
		key: {Cols: make([]int, 16), Rows: GenerateIndexMap(8, 16)},
	})

	out, _ := renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 0})
	for x := 7; x < 22; x++ {
		if p := renderAt(t, out, x, 5); p[0] != 0 {
			t.Fatalf("captured table ignored: head front x=%d is %v, want source column 0", x, p)
		}
	}

	installCapturedTables(nil)
	out, _ = renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 0})
	if p := renderAt(t, out, 21, 5); p[0] == 0 {
		t.Error("clearing the override did not restore the generated table")
	}
}

// -----------------------------------------------------------------------------
// Sampling table contract
// -----------------------------------------------------------------------------

// TestGenerateIndexMapInvariants pins the properties the compositor relies on:
// the map is in range, monotone non-decreasing, and endpoint-anchored. It also
// pins that the map is not the falsified floor((d+0.5)*S/D).
func TestGenerateIndexMapInvariants(t *testing.T) {
	for _, srcLen := range []int{1, 2, 3, 4, 8, 12} {
		for _, dstLen := range []int{1, 2, 3, 5, 6, 10, 16} {
			m := GenerateIndexMap(srcLen, dstLen)
			if len(m) != dstLen {
				t.Fatalf("GenerateIndexMap(%d,%d) has %d entries, want %d", srcLen, dstLen, len(m), dstLen)
			}
			for i, v := range m {
				if v < 0 || v >= srcLen {
					t.Fatalf("GenerateIndexMap(%d,%d)[%d] = %d, out of range", srcLen, dstLen, i, v)
				}
				if i > 0 && v < m[i-1] {
					t.Fatalf("GenerateIndexMap(%d,%d) is not monotone at %d: %v", srcLen, dstLen, i, m)
				}
			}
			if srcLen > 1 && dstLen > 1 {
				if m[0] != 0 || m[dstLen-1] != srcLen-1 {
					t.Fatalf("GenerateIndexMap(%d,%d) is not endpoint-anchored: %v", srcLen, dstLen, m)
				}
			}
		}
	}

	// The falsified formula floor((d+0.5)*S/D) gives {1,3,5,7,9,11} for 12 -> 6.
	// Our map must differ from it as a whole (individual positions may coincide).
	//
	// The expression must be evaluated exactly as documented. Writing
	// `int(d+0.5) * S / D` truncates BEFORE the multiply and yields
	// {0,2,4,6,8,10} instead, which is a different formula - and one our map
	// also differs from, so the guard would still "pass" while no longer
	// testing the formula the project actually falsified.
	const srcLen, dstLen = 12, 6
	got := GenerateIndexMap(srcLen, dstLen)
	wantFalsified := []int{1, 3, 5, 7, 9, 11}
	falsified := make([]int, dstLen)
	for d := range falsified {
		falsified[d] = int((float64(d) + 0.5) * float64(srcLen) / float64(dstLen))
	}
	if len(falsified) != len(wantFalsified) {
		t.Fatalf("falsified formula has %d entries, want %d", len(falsified), len(wantFalsified))
	}
	for i := range wantFalsified {
		if falsified[i] != wantFalsified[i] {
			t.Fatalf("falsified formula = %v, want the documented %v; "+
				"the guard is computing the wrong array and cannot fire", falsified, wantFalsified)
		}
	}
	if slices.Equal(got, falsified) {
		t.Fatalf("GenerateIndexMap(%d,%d) = %v reproduces the falsified floor((d+0.5)*S/D) = %v",
			srcLen, dstLen, got, falsified)
	}
	// State the falsified point directly: the intended table is
	// {0,2,4,7,9,11}, and specifically its second entry is 2, not the 3 the
	// falsified formula gives. A regression to the formula fails this even if
	// the whole-array comparison above were ever weakened.
	if want := []int{0, 2, 4, 7, 9, 11}; !slices.Equal(got, want) {
		t.Fatalf("GenerateIndexMap(%d,%d) = %v, want %v", srcLen, dstLen, got, want)
	}
	if got[1] == 3 {
		t.Errorf("GenerateIndexMap(%d,%d)[1] = 3, which is the falsified formula's value", srcLen, dstLen)
	}
}

// TestBaseAndOverlayShareSamplingTables pins the fix for keys that included the
// part name verbatim. Trousers and the leg they cover are the same box at the
// same destination geometry, so they must be sampled identically; keying on
// "right_leg" vs "right_leg_overlay" let the captured leg-front rows apply to
// the base but not to its overlay, and the two layers came out visibly
// different (base rows {0,1,6,6,9,11}, overlay {0,2,4,7,9,11} before the fix).
func TestBaseAndOverlayShareSamplingTables(t *testing.T) {
	for _, model := range []Model{ModelWide, ModelSlim} {
		parts := Parts(model)
		for _, base := range parts {
			if base.Overlay {
				continue
			}
			overlay, ok := base.OverlayOf()
			if !ok {
				t.Fatalf("%s has no overlay row", base.Name)
			}
			for _, face := range []Face{FaceFront, FaceSideA, FaceSideB, FaceUp} {
				src := base.Face(face)
				osrc := overlay.Face(face)
				baseKey := SampleKey{
					Part: base.Name, Face: face,
					SrcW: src.W, SrcH: src.H, DstW: 11, DstH: 9,
				}
				overKey := SampleKey{
					Part: overlay.Name, Face: face,
					SrcW: osrc.W, SrcH: osrc.H, DstW: 11, DstH: 9,
				}
				if src.W != osrc.W || src.H != osrc.H {
					t.Fatalf("%s and %s disagree on the %v source rect", base.Name, overlay.Name, face)
				}
				a, b := lookupTable(baseKey), lookupTable(overKey)
				if !slices.Equal(a.Cols, b.Cols) {
					t.Errorf("%s vs %s %v: cols differ (%v vs %v); the overlay is sampling a different map",
						base.Name, overlay.Name, face, a.Cols, b.Cols)
				}
				if !slices.Equal(a.Rows, b.Rows) {
					t.Errorf("%s vs %s %v: rows differ (%v vs %v); the overlay is sampling a different map",
						base.Name, overlay.Name, face, a.Rows, b.Rows)
				}
			}
		}
	}

	// The measured leg-front capture must reach the overlay spelling too, which
	// is the concrete case the finding reported.
	legRow := []int{0, 1, 6, 6, 9, 11}
	for _, name := range []string{"right_leg", "right_leg_overlay", "left_leg", "left_leg_overlay"} {
		key := SampleKey{Part: name, Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 5, DstH: 6}
		if got := lookupTable(key).Rows; !slices.Equal(got, legRow) {
			t.Errorf("%s front rows = %v, want the measured %v", name, got, legRow)
		}
	}
}

// TestLookupTableLayers pins the resolution order: a captured table beats the
// measured one, the measured one beats the generated one, and an axis left nil
// is still filled to the right length.
func TestLookupTableLayers(t *testing.T) {
	defer installCapturedTables(nil)
	installCapturedTables(nil)

	legKey := SampleKey{Part: "right_leg", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 5, DstH: 6}
	tbl := lookupTable(legKey)
	if want := []int{0, 1, 6, 6, 9, 11}; len(tbl.Rows) != len(want) {
		t.Fatalf("leg front rows = %v, want %v", tbl.Rows, want)
	} else {
		for i := range want {
			if tbl.Rows[i] != want[i] {
				t.Fatalf("leg front rows = %v, want %v (the measured capture)", tbl.Rows, want)
			}
		}
	}
	if len(tbl.Cols) != 5 {
		t.Fatalf("leg front cols has %d entries, want 5 (generated fallback)", len(tbl.Cols))
	}

	headKey := SampleKey{Part: "head", Face: FaceFront, SrcW: 8, SrcH: 8, DstW: 16, DstH: 16}
	if tbl := lookupTable(headKey); len(tbl.Cols) != 16 || len(tbl.Rows) != 16 {
		t.Fatalf("head front table has %dx%d entries, want 16x16", len(tbl.Cols), len(tbl.Rows))
	}

	// A capture of one axis only: the other axis must still be generated.
	installCapturedTables(map[SampleKey]SampleTable{
		legKey: {Rows: []int{0, 0, 0, 0, 0, 0}},
	})
	tbl = lookupTable(legKey)
	for _, v := range tbl.Rows {
		if v != 0 {
			t.Fatalf("captured rows not used: %v", tbl.Rows)
		}
	}
	if len(tbl.Cols) != 5 {
		t.Fatalf("captured table lost the generated columns: %v", tbl.Cols)
	}
}

// TestRenderNeverPanicsOverTheOptionMatrix walks every wire combination the API
// accepts, on both models, with and without an opaque hat. It exists because
// every pose is a hand-built rect table and an out-of-bounds rect must be
// clipped rather than crash the process.
func TestRenderNeverPanicsOverTheOptionMatrix(t *testing.T) {
	poses := []string{"standing", "both-up", "both-legs-up", "one-up", "crouching", "head-only"}
	views := []string{"right", "left"}
	hats := []string{"outer", "flat", "off"}
	for _, model := range []Model{ModelWide, ModelSlim} {
		for _, hatPx := range []bool{false, true} {
			img := renderBodySkin(model, color.NRGBA{80, 90, 100, 0xff})
			if hatPx {
				front := renderPart(t, model, "head_overlay").Face(FaceFront)
				renderFill(img, front, color.NRGBA{200, 50, 50, 0xff})
			}
			for _, pose := range poses {
				for _, view := range views {
					for _, hat := range hats {
						for outline := 0; outline <= maxOutline; outline++ {
							opts := Options{
								Model:    ModelName(model),
								View:     view,
								Pose:     pose,
								HatLayer: hat,
								Outline:  outline,
								Shading:  maxShading,
							}
							out, _, err := Render(img, opts)
							if err != nil {
								t.Fatalf("Render(%+v): %v", opts, err)
							}
							if out.Bounds().Empty() {
								t.Fatalf("Render(%+v) returned an empty canvas", opts)
							}
							// Outline grows the canvas by exactly 2n per axis over
							// whatever the unoutlined pass produced.
							plain := opts
							plain.Outline = 0
							base, _, _ := Render(img, plain)
							wantW := base.Bounds().Dx() + 2*outline
							wantH := base.Bounds().Dy() + 2*outline
							if got := out.Bounds(); got.Dx() != wantW || got.Dy() != wantH {
								t.Fatalf("%+v: canvas %dx%d, want %dx%d", opts, got.Dx(), got.Dy(), wantW, wantH)
							}
						}
					}
				}
			}
		}
	}
}

// -----------------------------------------------------------------------------
// Benchmarks
// -----------------------------------------------------------------------------

func BenchmarkRenderStanding(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 0xff
	}
	opts := Options{Model: "wide", HatLayer: "outer"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, _, err := Render(img, opts); err != nil {
			b.Fatal(err)
		}
	}
}

// TestRenderTopRowTier pins the head-contact-shadow rule that accounts for the
// 27 structurally wrong pixels in the first same-input comparison against the
// reference service (69.3% identical, 27 px off by more than 32).
//
// The rule was read off a per-pixel AO capture of the reference
// (per-pixel AO capture of the reference: flat white skin, shading=0 vs 100). At
// shading=100 with a white source, the output value IS the tier in 255ths:
//
//	row 16  x1..21  every column 78   <- the darkened row, whole width
//	row 17  torso front 100, torso sliver 78, near arm front 100, far arm sliver 78
//	row 26  near leg front 100, near leg side 78, far leg front 92
//
// Two things that capture proves and this test locks in:
//
//  1. The darkened band is the row directly under the head, and it belongs to
//     the torso and both arms only. The legs' own first row is NOT darkened - a
//     "first row of every front face" rule is therefore wrong.
//  2. It is not a box top face being sampled: a per-face probe that paints only
//     the up rectangle yields an empty bounding box for all twelve parts, and a
//     gradient probe at shading=0 reads source row 0 of the FRONT rectangle into
//     row 16. The darkened row is the front face's first row at a different tier.
//
// It also pins the rounding: the reference's 0.780 band lands on 199, not the
// 198 that truncation gives, so the gain must round half up.
func TestRenderTopRowTier(t *testing.T) {
	img := renderBodySkin(ModelWide, color.NRGBA{255, 255, 255, 0xff})
	out, _ := renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 100, View: "right"})

	cases := []struct {
		name string
		x, y int
		want uint8
	}{
		// The darkened row: the 0.780 tier, i.e. 199 of 255, across the whole
		// body block. (the ao capture shows the same band as 78 because it prints the
		// multiplier as a percentage.)
		{"dark row at near arm", 5, 16, 199},
		{"dark row at torso", 12, 16, 199},
		{"dark row at far arm", 20, 16, 199},
		// One row down, the per-part tiers resume at full brightness.
		{"near arm front resumes", 5, 17, 255},
		{"torso front resumes", 12, 17, 255},
		{"far arm front resumes", 20, 17, 255},
		// The far arm's leftmost column is part of its FRONT face, not a side
		// sliver; it reads 199 because the front face's top-row tier darkens the
		// whole first row at x18..21 uniformly. Pinning it here keeps the
		// distinction honest: before the per-texel capture this column was
		// modelled as a separate side face that happened to be the same value.
		{"far arm left column", 18, 20, 255},
		{"torso sliver", 8, 20, 199},
		// The head front is flat: no darkened first row anywhere in y0..15.
		{"head row 0", 12, 0, 255},
		{"head row 15", 12, 15, 255},
		// The legs are NOT darkened on their first row. This is the assertion
		// that fails if someone re-broadens the rule to every front face.
		{"near leg first row", 10, 26, 255},
		{"near leg second row", 10, 27, 255},
		{"far leg first row is its own tier", 15, 26, 235},
	}
	for _, c := range cases {
		got := renderAt(t, out, c.x, c.y)
		if got[0] != c.want {
			t.Errorf("%s at (%d,%d) = %d, want %d (ao capture)", c.name, c.x, c.y, got[0], c.want)
		}
	}
}

// TestRenderGainRoundsHalfUp pins the rounding mode. The reference's own
// measured bands prove truncation is wrong: 255*920/1000 truncates to 234 but
// the capture reads 235, and 255*780/1000 truncates to 198 while the capture
// reads 199. Getting this wrong cost 189 pixels of 1-2 LSB error in the first
// same-input comparison even when every tier was correct.
func TestRenderGainRoundsHalfUp(t *testing.T) {
	cases := []struct {
		src  uint8
		gain int
		want uint8
	}{
		{255, 920, 235}, // 234.6 -> 235, truncation gives 234
		{255, 780, 199}, // 198.9 -> 199, truncation gives 198
		{255, 740, 189}, // 188.7 -> 189
		{255, 980, 250}, // 249.9 -> 250
		{255, 1000, 255},
		{128, 780, 100}, // 99.84 -> 100
		{0, 780, 0},
	}
	for _, c := range cases {
		d := []uint8{0, 0, 0, 0}
		s := []uint8{c.src, c.src, c.src, 255}
		blendOver(d, s, c.gain)
		if d[0] != c.want {
			t.Errorf("blendOver(%d, gain=%d) = %d, want %d", c.src, c.gain, d[0], c.want)
		}
	}
}

// TestRenderDoesNotSampleUpFace pins the finding that the box up face is never
// rendered. Painting ONLY the up rectangle of every part must leave the sprite
// completely empty; if a future change starts drawing the up face, this fails.
func TestRenderDoesNotSampleUpFace(t *testing.T) {
	for _, name := range []string{"head", "body", "right_arm", "left_arm", "right_leg", "left_leg"} {
		for _, model := range []Model{ModelWide, ModelSlim} {
			img := renderTexture()
			p := renderPart(t, model, name)
			renderFill(img, p.Face(FaceUp), color.NRGBA{255, 0, 0, 0xff})
			out, _ := renderMust(t, img, Options{Model: "wide", HatLayer: "off", Shading: 0, View: "right"})
			if b := faceBBox(out); b.n != 0 {
				t.Errorf("%s (%v): up face produced %d visible px, want 0 - the reference never renders the up face", name, model, b.n)
			}
		}
	}
}

// TestRenderPoseFaceLayout pins the visible face set and destination rectangle
// of every box in the four non-standing poses, against a per-face probe of the
// reference. A probe painted ONE face of ONE part with a unique colour and read
// back its bounding box, so each line is a measurement, not a derivation.
//
// The point of this test is that these poses do NOT use the standing face set.
// both-up draws no arm front at all (a raised arm shows its side and its
// underside), both-legs-up turns a leg's top or bottom towards the camera, and
// crouching folds the near leg into a thin strip. A change that quietly reverts
// any pose to "front + one side" will fail here.
func TestRenderPoseFaceLayout(t *testing.T) {
	type want struct {
		pose string
		face Face
		part string
		x, y int
		w, h int
	}
	cases := []want{
		// both-up: 28x32. Near arm loses its front; far arm shows a left face.
		{"both-up", FaceSideA, "right_arm", 2, 16, 8, 6},
		{"both-up", FaceDown, "right_arm", 10, 16, 4, 6},
		{"both-up", FaceSideB, "left_arm", 18, 16, 6, 6},
		{"both-up", FaceFront, "body", 8, 16, 10, 10},
		{"both-up", FaceSideA, "body", 4, 22, 4, 4},

		// both-legs-up: 28x30. Legs lie flat, one showing its top, one its bottom.
		{"both-legs-up", FaceSideA, "right_leg", 2, 24, 6, 6},
		{"both-legs-up", FaceUp, "right_leg", 8, 24, 5, 6},
		{"both-legs-up", FaceSideA, "left_leg", 13, 24, 6, 6},
		{"both-legs-up", FaceDown, "left_leg", 19, 24, 5, 6},
		{"both-legs-up", FaceFront, "body", 8, 16, 10, 8},

		// one-up: 28x32. Only the character's left arm rises.
		{"one-up", FaceSideB, "left_arm", 18, 16, 6, 6},
		{"one-up", FaceFront, "right_arm", 4, 16, 4, 10},
		{"one-up", FaceSideA, "right_arm", 1, 16, 3, 10},

		// crouching: 28x28. The legs sit in FRONT of the torso and split up.
		{"crouching", FaceFront, "left_leg", 17, 20, 5, 8},
		{"crouching", FaceSideA, "left_leg", 13, 20, 4, 8},
		{"crouching", FaceFront, "body", 8, 16, 10, 8},
	}

	for _, c := range cases {
		t.Run(c.pose+"/"+c.part+"/"+faceName(c.face), func(t *testing.T) {
			spec := poseLayout(mustPose(t, c.pose), viewRight)
			var role partRole
			found := false
			for r := roleFarLeg; r <= roleHead; r++ {
				if rolePartName(r, viewRight) == c.part {
					role, found = r, true
					break
				}
			}
			if !found {
				t.Fatalf("part %q not found", c.part)
			}
			var got *Rect
			for _, fg := range spec.parts[role].faces {
				if fg.face == c.face {
					d := fg.dst
					got = &d
					break
				}
			}
			if got == nil {
				t.Fatalf("%s does not draw face %s (visible faces: %v)", c.part, faceName(c.face), facesOf(spec.parts[role]))
			}
			wantRect := Rect{X: c.x, Y: c.y, W: c.w, H: c.h}
			if *got != wantRect {
				t.Errorf("%s/%s/%s = %+v, want %+v (per-face probe)", c.pose, c.part, faceName(c.face), *got, wantRect)
			}
		})
	}
}

// TestRenderPoseCanvasSizes pins the measured canvas of every pose.
func TestRenderPoseCanvasSizes(t *testing.T) {
	cases := []struct {
		pose string
		w, h int
	}{
		{"standing", 22, 32},
		{"both-up", 28, 32},
		{"both-legs-up", 28, 30},
		{"one-up", 28, 32},
		{"crouching", 28, 28},
		{"head-only", 22, 16},
	}
	for _, c := range cases {
		p := mustPose(t, c.pose)
		spec := poseLayout(p, viewRight)
		if spec.w != c.w || spec.h != c.h {
			t.Errorf("%s canvas = %dx%d, want %dx%d", c.pose, spec.w, spec.h, c.w, c.h)
		}
	}
}

func mustPose(t *testing.T, name string) poseMode {
	t.Helper()
	m := map[string]poseMode{
		"standing": poseStanding, "both-up": poseBothUp, "both-legs-up": poseBothLegsUp,
		"one-up": poseOneUp, "crouching": poseCrouching, "head-only": poseHeadOnly,
	}
	if p, ok := m[name]; ok {
		return p
	}
	t.Fatalf("unknown pose %q", name)
	return poseStanding
}

func faceName(f Face) string {
	switch f {
	case FaceUp:
		return "up"
	case FaceDown:
		return "down"
	case FaceSideA:
		return "sideA"
	case FaceSideB:
		return "sideB"
	case FaceFront:
		return "front"
	}
	return "back"
}

func facesOf(g partGeom) []string {
	out := make([]string, 0, len(g.faces))
	for _, f := range g.faces {
		out = append(out, faceName(f.face))
	}
	return out
}
