package skin

import (
	"bytes"
	"fmt"
	"image"
	"math/rand"
	"testing"
)

// outlineRef is a deliberately naive 2-D implementation of the
// contract AddOutline must satisfy. It copies src onto the larger canvas at
// offset (n, n) byte for byte, then for every still-transparent canvas pixel
// scans the full (2n+1)×(2n+1) Chebyshev neighbourhood of src's alpha mask and
// paints the outline colour on a hit. Its cost is O(W·H·n²) — the "naive 2-D
// scan" AddOutline must match exactly while running at roughly a fifth of the
// cost. It exists only as an oracle for the tests and is intentionally dumb: no
// separable passes, no mask reused between passes, no early exits.
func outlineRef(src *image.NRGBA, n int) *image.NRGBA {
	return outlineRefColor(src, n, outlineRed, outlineGreen, outlineBlue)
}

// outlineRefColor is outlineRef with an explicit paint colour, so the oracle
// covers AddOutlineColor as well as the default AddOutline.
func outlineRefColor(src *image.NRGBA, n int, r, g, b uint8) *image.NRGBA {
	if n < 0 {
		n = 0
	}
	w, h := 0, 0
	if src != nil {
		if b := src.Bounds(); !b.Empty() {
			w, h = b.Dx(), b.Dy()
		}
	}
	cw, ch := w+2*n, h+2*n
	dst := image.NewNRGBA(image.Rect(0, 0, cw, ch))
	if w == 0 || h == 0 {
		return dst
	}

	// Phase 1: draw src at (n, n), all four channels, unchanged.
	for sy := 0; sy < h; sy++ {
		for sx := 0; sx < w; sx++ {
			si := sy*src.Stride + sx*4
			di := (sy+n)*dst.Stride + (sx+n)*4
			dst.Pix[di+0] = src.Pix[si+0]
			dst.Pix[di+1] = src.Pix[si+1]
			dst.Pix[di+2] = src.Pix[si+2]
			dst.Pix[di+3] = src.Pix[si+3]
		}
	}

	// solid reports whether src is solid at canvas coordinates (x, y).
	solid := func(x, y int) bool {
		sx, sy := x-n, y-n
		if sx < 0 || sy < 0 || sx >= w || sy >= h {
			return false
		}
		// Pix is indexed relative to Bounds().Min, so (sx, sy) in src
		// coordinates is byte sx*4 offset from the start of its row.
		return src.Pix[sy*src.Stride+sx*4+3] != 0
	}

	// Phase 2: naive full-neighbourhood outline on every transparent pixel.
	// Because only alpha-0 pixels are painted, no source pixel is overwritten.
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			di := y*dst.Stride + x*4
			if dst.Pix[di+3] != 0 {
				continue // source pixel: never repaint
			}
			hit := false
			for dy := -n; dy <= n; dy++ {
				for dx := -n; dx <= n; dx++ {
					if solid(x+dx, y+dy) {
						hit = true
					}
				}
			}
			if hit {
				dst.Pix[di+0] = r
				dst.Pix[di+1] = g
				dst.Pix[di+2] = b
				dst.Pix[di+3] = outlineAlpha
			}
		}
	}
	return dst
}

// outlineRandomImage builds an NRGBA of the given size with a seeded pseudo-random mix
// of opaque, fully transparent and near-transparent pixels. Fixtures are
// generated here, never taken from a real skin.
func outlineRandomImage(rnd *rand.Rand, w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		switch rnd.Intn(3) {
		case 0: // fully transparent
			img.Pix[i+3] = 0
		case 1: // opaque random colour
			img.Pix[i+0] = uint8(rnd.Intn(256))
			img.Pix[i+1] = uint8(rnd.Intn(256))
			img.Pix[i+2] = uint8(rnd.Intn(256))
			img.Pix[i+3] = 255
		case 2: // semi-transparent: alpha 1..254 still counts as solid
			img.Pix[i+0] = uint8(rnd.Intn(256))
			img.Pix[i+1] = uint8(rnd.Intn(256))
			img.Pix[i+2] = uint8(rnd.Intn(256))
			img.Pix[i+3] = uint8(1 + rnd.Intn(254))
		}
	}
	return img
}

func outlineSolidImage(w, h int, r, g, b, a uint8) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i+0] = r
		img.Pix[i+1] = g
		img.Pix[i+2] = b
		img.Pix[i+3] = a
	}
	return img
}

func outlinePixelAt(img *image.NRGBA, x, y int) [4]uint8 {
	i := y*img.Stride + x*4
	return [4]uint8{img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]}
}

// --- 1. separable implementation is byte-identical to the naive 2-D oracle ---

func TestAddOutlineMatchesNaiveReference(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261128))

	cases := []struct {
		name string
		w, h int
		n    int
	}{
		{"tiny-1x1-n1", 1, 1, 1},
		{"tiny-1x1-n2", 1, 1, 2},
		{"single-pixel-wide-n1", 1, 9, 1},
		{"single-row-n3", 13, 1, 3},
		{"square-n1", 8, 8, 1},
		{"square-n2", 8, 8, 2},
		{"rect-n2", 22, 32, 2},
		{"rect-n5", 24, 33, 5},
		{"sprite-n3", 22, 32, 3},
		{"n-larger-than-image", 4, 5, 9},
		{"n-way-larger-than-image", 2, 3, 40},
		{"canvas-24x33-n0", 24, 33, 0},
		{"big-n8", 17, 11, 8},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			for trial := 0; trial < 4; trial++ {
				src := outlineRandomImage(rnd, tc.w, tc.h)
				got := AddOutline(src, tc.n)
				want := outlineRef(src, tc.n)

				if got.Rect != want.Rect {
					t.Fatalf("trial %d: bounds = %v, want %v", trial, got.Rect, want.Rect)
				}
				if got.Stride != want.Stride {
					t.Fatalf("trial %d: stride = %d, want %d", trial, got.Stride, want.Stride)
				}
				if len(got.Pix) != len(want.Pix) {
					t.Fatalf("trial %d: len(Pix) = %d, want %d", trial, len(got.Pix), len(want.Pix))
				}
				for i := range want.Pix {
					if got.Pix[i] != want.Pix[i] {
						x, y := (i%got.Stride)/4, i/got.Stride
						t.Fatalf("trial %d: pixel (%d,%d) channel %d = %d, want %d (first of %d bytes differing)",
							trial, x, y, i%4, got.Pix[i], want.Pix[i], len(want.Pix))
					}
				}
			}
		})
	}
}

// TestAddOutlineMatchesNaiveReferenceDense sweeps every n from 0..12 over a
// dense random image so every radius branch (including r >= count clamping) is
// exercised against the oracle.
func TestAddOutlineMatchesNaiveReferenceDense(t *testing.T) {
	rnd := rand.New(rand.NewSource(7))
	src := outlineRandomImage(rnd, 9, 6)
	// Force a few fully-transparent columns/rows so the mask has holes.
	for y := 0; y < 6; y++ {
		for x := 0; x < 9; x++ {
			if x == 4 || y == 2 {
				src.Pix[y*src.Stride+x*4+3] = 0
			}
		}
	}
	for n := 0; n <= 12; n++ {
		got := AddOutline(src, n)
		want := outlineRef(src, n)
		if got.Rect != want.Rect {
			t.Fatalf("n=%d: bounds = %v, want %v", n, got.Rect, want.Rect)
		}
		for i := range want.Pix {
			if got.Pix[i] != want.Pix[i] {
				t.Fatalf("n=%d: byte %d = %d, want %d", n, i, got.Pix[i], want.Pix[i])
			}
		}
	}
}

// --- 2. dimensions grow by exactly 2n in each axis ---

func TestAddOutlineGrowsByTwiceN(t *testing.T) {
	for _, size := range []struct{ w, h int }{{22, 32}, {24, 33}, {22, 16}, {1, 1}, {64, 64}} {
		for _, n := range []int{0, 1, 2, 3, 5} {
			src := outlineSolidImage(size.w, size.h, 200, 100, 50, 255)
			got := AddOutline(src, n)
			if wantW, wantH := size.w+2*n, size.h+2*n; got.Rect.Dx() != wantW || got.Rect.Dy() != wantH {
				t.Errorf("src %dx%d n=%d: got %dx%d, want %dx%d",
					size.w, size.h, n, got.Rect.Dx(), got.Rect.Dy(), wantW, wantH)
			}
			// src must be drawn at (n, n): its top-left pixel and the
			// bottom-right pixel must match src exactly.
			if p := outlinePixelAt(got, n, n); p != [4]uint8{200, 100, 50, 255} {
				t.Errorf("src %dx%d n=%d: pixel at offset (%d,%d) = %v, want src colour", size.w, size.h, n, n, n, p)
			}
			if p := outlinePixelAt(got, n+size.w-1, n+size.h-1); p != [4]uint8{200, 100, 50, 255} {
				t.Errorf("src %dx%d n=%d: pixel at far corner = %v, want src colour", size.w, size.h, n, p)
			}
			// Everything in the n-pixel padding band must be outline.
			if n > 0 {
				for y := 0; y < n; y++ {
					for x := 0; x < got.Rect.Dx(); x++ {
						if x < n || x >= got.Rect.Dx()-n || y < n {
							if p := outlinePixelAt(got, x, y); p != [4]uint8{outlineRed, outlineGreen, outlineBlue, outlineAlpha} {
								t.Fatalf("src %dx%d n=%d: padding pixel (%d,%d) = %v, want outline", size.w, size.h, n, x, y, p)
							}
						}
					}
				}
			}
		}
	}
}

// --- 3. a single opaque pixel at n=1 outlines all 8 neighbours, not 4 ---

func TestAddOutlineSinglePixelIsEightConnected(t *testing.T) {
	const w, h = 5, 5
	src := image.NewNRGBA(image.Rect(0, 0, w, h))
	const cx, cy = 2, 2
	paint := func(img *image.NRGBA, x, y int, p [4]uint8) {
		i := y*img.Stride + x*4
		img.Pix[i+0], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = p[0], p[1], p[2], p[3]
	}
	centre := [4]uint8{255, 0, 255, 255}
	paint(src, cx, cy, centre)

	got := AddOutline(src, 1)

	// The centre at (3,3) keeps the source pixel untouched.
	if p := outlinePixelAt(got, cx+1, cy+1); p != centre {
		t.Errorf("centre = %v, want source colour %v", p, centre)
	}

	// All 8 (dx,dy) in {-1,0,1}² \ {(0,0)} must be outlined. A 4-connected
	// implementation would leave the four corners transparent.
	outline := [4]uint8{outlineRed, outlineGreen, outlineBlue, outlineAlpha}
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			if dx == 0 && dy == 0 {
				continue
			}
			x, y := cx+1+dx, cy+1+dy
			if p := outlinePixelAt(got, x, y); p != outline {
				t.Errorf("neighbour (dx=%d,dy=%d) at (%d,%d) = %v, want outline %v (8-connectivity requires corners)",
					dx, dy, x, y, p, outline)
			}
		}
	}

	// Nothing outside Chebyshev distance 1 is touched.
	for y := 0; y < got.Rect.Dy(); y++ {
		for x := 0; x < got.Rect.Dx(); x++ {
			dx, dy := x-(cx+1), y-(cy+1)
			outside := dx < -1 || dx > 1 || dy < -1 || dy > 1
			if !outside {
				continue
			}
			if p := outlinePixelAt(got, x, y); p[3] != 0 {
				t.Errorf("pixel (%d,%d) at Chebyshev distance >1 is %v, want transparent", x, y, p)
			}
		}
	}
}

// --- 4. n=2 grows the canvas by 4 total and the outline is 2px thick ---

func TestAddOutlineN2ThicknessAndGrowth(t *testing.T) {
	const w, h = 6, 6
	const cx, cy = 3, 3
	src := image.NewNRGBA(image.Rect(0, 0, w, h))
	i := cy*src.Stride + cx*4
	src.Pix[i+0], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3] = 10, 200, 30, 255
	centre := [4]uint8{10, 200, 30, 255}

	got := AddOutline(src, 2)

	// Canvas growth: 2n = 4 total per axis, i.e. +4 width and +4 height.
	if got.Rect.Dx() != w+4 || got.Rect.Dy() != h+4 {
		t.Fatalf("n=2 bounds = %dx%d, want %dx%d (+4 total per axis)", got.Rect.Dx(), got.Rect.Dy(), w+4, h+4)
	}

	ocx, ocy := cx+2, cy+2 // source pixel sits at offset (n,n)
	if p := outlinePixelAt(got, ocx, ocy); p != centre {
		t.Fatalf("centre = %v, want source %v", p, centre)
	}

	// The dilation is a 5×5 solid block; the outline is its 2px thick ring
	// (Chebyshev distance 1 and 2 from the centre).
	outline := [4]uint8{outlineRed, outlineGreen, outlineBlue, outlineAlpha}
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			x, y := ocx+dx, ocy+dy
			p := outlinePixelAt(got, x, y)
			if dx == 0 && dy == 0 {
				if p != centre {
					t.Errorf("centre = %v, want source %v", p, centre)
				}
				continue
			}
			if p != outline {
				t.Errorf("ring pixel (dx=%d,dy=%d) = %v, want outline %v (2px thick, 8-connected)", dx, dy, p, outline)
			}
		}
	}
	// Distance 3 must be untouched -> proves thickness is exactly 2, not 3.
	for dy := -3; dy <= 3; dy++ {
		for dx := -3; dx <= 3; dx++ {
			if outlineAbs(dx) <= 2 && outlineAbs(dy) <= 2 {
				continue
			}
			if p := outlinePixelAt(got, ocx+dx, ocy+dy); p[3] != 0 {
				t.Errorf("pixel at Chebyshev distance 3 (%d,%d) = %v, want transparent", dx, dy, p)
			}
		}
	}
}

// --- 5. outline colour is exactly (18,17,20,255) ---

func TestAddOutlineColour(t *testing.T) {
	src := outlineSolidImage(4, 4, 0, 0, 0, 255) // pure black body: outline must not be black
	got := AddOutline(src, 2)

	want := [4]uint8{18, 17, 20, 255}
	seen := 0
	for y := 0; y < got.Rect.Dy(); y++ {
		for x := 0; x < got.Rect.Dx(); x++ {
			p := outlinePixelAt(got, x, y)
			if p == [4]uint8{0, 0, 0, 255} {
				continue // body
			}
			if p != want {
				t.Fatalf("pixel (%d,%d) = %v, want outline colour %v", x, y, p, want)
			}
			seen++
		}
	}
	// 8×8 canvas minus the 4×4 body = 48 outline pixels.
	if seen != 48 {
		t.Errorf("outline pixel count = %d, want 48", seen)
	}
	if outlineRed != 18 || outlineGreen != 17 || outlineBlue != 20 || outlineAlpha != 255 {
		t.Errorf("outline constants = (%d,%d,%d,%d), want (18,17,20,255)",
			outlineRed, outlineGreen, outlineBlue, outlineAlpha)
	}
	// Guards against the historical "18,17,17" typo.
	if outlineBlue == 17 {
		t.Error("outline blue channel is 17; the measured value is 20")
	}
}

// TestAddOutlineColorPaintsGivenRGB pins the override's pixel contract: every
// dilation-band pixel is exactly (r,g,b,255), whatever the requested colour,
// and the source pixels are still untouched. Pure black and pure white source
// bodies make a channel mix-up (or a leftover hardcoded default) visible; the
// colour-equals-body combinations are skipped because an outline pixel that
// matches the body is indistinguishable from it by construction.
func TestAddOutlineColorPaintsGivenRGB(t *testing.T) {
	cases := []struct {
		r, g, b uint8
	}{
		{255, 0, 0},     // red: the wire test's colour
		{0, 0, 0},       // black: distinct from the default in every channel
		{255, 255, 255}, // white: alpha must stay 255, not become part of the colour
		{18, 17, 20},    // the measured default, spelled out
		{1, 254, 127},   // arbitrary, catches channel swaps
	}
	for _, c := range cases {
		for _, body := range [][4]uint8{{0, 0, 0, 255}, {255, 255, 255, 255}} {
			if c.r == body[0] && c.g == body[1] && c.b == body[2] {
				continue // outline and body would be identical pixels
			}
			src := outlineSolidImage(4, 4, body[0], body[1], body[2], body[3])
			got := AddOutlineColor(src, 2, c.r, c.g, c.b)

			wantOutline := [4]uint8{c.r, c.g, c.b, 255}
			seen := 0
			for y := 0; y < got.Rect.Dy(); y++ {
				for x := 0; x < got.Rect.Dx(); x++ {
					p := outlinePixelAt(got, x, y)
					if p == body {
						continue // source pixel
					}
					if p != wantOutline {
						t.Fatalf("colour %v body %v: pixel (%d,%d) = %v, want outline %v",
							c, body, x, y, p, wantOutline)
					}
					seen++
				}
			}
			if seen != 48 {
				t.Errorf("colour %v body %v: outline pixel count = %d, want 48", c, body, seen)
			}
		}
	}
}

// TestAddOutlineColorMatchesNaiveReference runs the coloured path against the
// same naive oracle the default path is held to, across several colours, so the
// override cannot change anything but the painted RGB.
func TestAddOutlineColorMatchesNaiveReference(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261208))
	colours := [][3]uint8{{255, 0, 0}, {0, 0, 0}, {18, 17, 20}, {3, 200, 99}}
	for _, c := range colours {
		for _, dims := range [][3]int{{8, 8, 1}, {22, 32, 2}, {1, 7, 1}, {5, 3, 4}} {
			src := outlineRandomImage(rnd, dims[0], dims[1])
			got := AddOutlineColor(src, dims[2], c[0], c[1], c[2])
			want := outlineRefColor(src, dims[2], c[0], c[1], c[2])
			if got.Rect != want.Rect {
				t.Fatalf("colour %v %dx%d n=%d: bounds = %v, want %v", c, dims[0], dims[1], dims[2], got.Rect, want.Rect)
			}
			if !bytes.Equal(got.Pix, want.Pix) {
				for i := range want.Pix {
					if got.Pix[i] != want.Pix[i] {
						t.Fatalf("colour %v %dx%d n=%d: byte %d = %d, want %d",
							c, dims[0], dims[1], dims[2], i, got.Pix[i], want.Pix[i])
					}
				}
			}
		}
	}
}

// TestAddOutlineDefaultEqualsMeasuredColour pins the wrapper: AddOutline must
// stay byte-identical to AddOutlineColor with the measured constants, for every
// shape of input, so the default path's goldens cannot drift when the override
// is exercised.
func TestAddOutlineDefaultEqualsMeasuredColour(t *testing.T) {
	rnd := rand.New(rand.NewSource(4242))
	fixtures := []*image.NRGBA{
		outlineRandomImage(rnd, 9, 6),
		outlineRandomImage(rnd, 22, 32),
		outlineSolidImage(4, 4, 200, 100, 50, 255),
		image.NewNRGBA(image.Rect(0, 0, 5, 4)), // fully transparent
		nil,
	}
	for fi, src := range fixtures {
		for n := 0; n <= 4; n++ {
			def := AddOutline(src, n)
			explicit := AddOutlineColor(src, n, outlineRed, outlineGreen, outlineBlue)
			if def.Rect != explicit.Rect || def.Stride != explicit.Stride {
				t.Fatalf("fixture %d n=%d: geometry differs: %v/%d vs %v/%d",
					fi, n, def.Rect, def.Stride, explicit.Rect, explicit.Stride)
			}
			if !bytes.Equal(def.Pix, explicit.Pix) {
				t.Fatalf("fixture %d n=%d: default wrapper is not byte-identical to the measured-colour call", fi, n)
			}
		}
	}
}

// --- 6. no interior seam is outlined; no source pixel is overwritten ---

func TestAddOutlineSkipsInteriorSeams(t *testing.T) {
	// Two horizontally adjacent opaque blocks of different colours inside one
	// 4×2 body. The seam between them is interior, so it must get no outline.
	src := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			i := y*src.Stride + x*4
			if x < 2 {
				src.Pix[i+0], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3] = 255, 0, 0, 255
			} else {
				src.Pix[i+0], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3] = 0, 0, 255, 255
			}
		}
	}

	got := AddOutline(src, 1)

	// The seam column pair (x=1,2) at canvas x=2,3 must be untouched.
	for y := 0; y < 2; y++ {
		for _, x := range []int{2, 3} {
			if p := outlinePixelAt(got, x+1, y+1); p[0] == outlineRed && p[1] == outlineGreen && p[2] == outlineBlue {
				t.Errorf("interior seam pixel (%d,%d) was outlined: %v", x+1, y+1, p)
			}
		}
	}
	// Every source pixel must survive byte-for-byte.
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			want := outlinePixelAt(src, x, y)
			if p := outlinePixelAt(got, x+1, y+1); p != want {
				t.Errorf("source pixel (%d,%d) = %v, want %v", x, y, p, want)
			}
		}
	}
}

// TestAddOutlineNeverOverwritesOpaque is an explicit, exhaustive check of the
// "outline must not overwrite src" rule across many random images and radii.
func TestAddOutlineNeverOverwritesOpaque(t *testing.T) {
	rnd := rand.New(rand.NewSource(99))
	for trial := 0; trial < 8; trial++ {
		w, h := 1+rnd.Intn(12), 1+rnd.Intn(12)
		src := outlineRandomImage(rnd, w, h)
		for n := 0; n <= 4; n++ {
			got := AddOutline(src, n)
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					si := y*src.Stride + x*4
					if src.Pix[si+3] == 0 {
						continue // transparent source pixels may become outline
					}
					gi := (y+n)*got.Stride + (x+n)*4
					for c := 0; c < 4; c++ {
						if got.Pix[gi+c] != src.Pix[si+c] {
							t.Fatalf("trial %d n=%d: opaque source pixel (%d,%d) channel %d changed %d -> %d",
								trial, n, x, y, c, src.Pix[si+c], got.Pix[gi+c])
						}
					}
				}
			}
		}
	}
}

// --- 7. n == 0 returns an unchanged copy (and a fresh image) ---

func TestAddOutlineZeroIsUnchangedCopy(t *testing.T) {
	src := outlineSolidImage(7, 5, 12, 34, 56, 200)
	got := AddOutline(src, 0)
	if got == src {
		t.Fatal("n=0 returned the same image pointer; must allocate a new image")
	}
	if got.Rect != src.Rect {
		t.Fatalf("n=0 bounds = %v, want %v", got.Rect, src.Rect)
	}
	for y := 0; y < src.Rect.Dy(); y++ {
		for x := 0; x < src.Rect.Dx(); x++ {
			if p, q := outlinePixelAt(got, x, y), outlinePixelAt(src, x, y); p != q {
				t.Fatalf("n=0 pixel (%d,%d) = %v, want %v", x, y, p, q)
			}
		}
	}
	// Mutating the result must not mutate the source.
	got.Pix[0] = 0
	if src.Pix[0] == 0 {
		t.Error("n=0 result shares storage with src")
	}
}

// --- 8. degenerate inputs ---

func TestAddOutlineDegenerateInputs(t *testing.T) {
	// Fully transparent source: no solid pixels, so no outline at all.
	empty := image.NewNRGBA(image.Rect(0, 0, 5, 4))
	got := AddOutline(empty, 2)
	if got.Rect.Dx() != 9 || got.Rect.Dy() != 8 {
		t.Errorf("transparent src: bounds = %v, want 9x8", got.Rect)
	}
	for i := 3; i < len(got.Pix); i += 4 {
		if got.Pix[i] != 0 {
			t.Fatalf("transparent src produced a non-transparent pixel at byte %d", i)
		}
	}

	// nil source: a valid all-transparent canvas of the right size, no panic.
	ng := AddOutline(nil, 3)
	if ng.Rect.Dx() != 6 || ng.Rect.Dy() != 6 {
		t.Errorf("nil src: bounds = %v, want 6x6", ng.Rect)
	}

	// Negative n must behave like n == 0 rather than panic on a bad Rect.
	neg := AddOutline(outlineSolidImage(3, 3, 1, 2, 3, 255), -4)
	if neg.Rect.Dx() != 3 || neg.Rect.Dy() != 3 {
		t.Errorf("negative n: bounds = %v, want 3x3", neg.Rect)
	}

	// A zero-sized source yields the padding only.
	zero := AddOutline(image.NewNRGBA(image.Rect(0, 0, 0, 0)), 2)
	if zero.Rect.Dx() != 4 || zero.Rect.Dy() != 4 {
		t.Errorf("empty src: bounds = %v, want 4x4", zero.Rect)
	}
}

// TestAddOutlineSubImage checks that a source with a non-zero Bounds().Min and
// a Stride wider than its width is copied correctly, since callers hand us
// sub-images of a larger working buffer.
func TestAddOutlineSubImage(t *testing.T) {
	full := outlineSolidImage(8, 8, 0, 0, 0, 0)
	// Paint an opaque 3×2 block at (3,4) of the full image.
	for y := 4; y < 6; y++ {
		for x := 3; x < 6; x++ {
			i := y*full.Stride + x*4
			full.Pix[i+0], full.Pix[i+1], full.Pix[i+2], full.Pix[i+3] = 90, 180, 30, 255
		}
	}
	sub := full.SubImage(image.Rect(3, 4, 6, 6)).(*image.NRGBA)
	got := AddOutline(sub, 1)

	want := outlineRef(sub, 1)
	if got.Rect != want.Rect {
		t.Fatalf("bounds = %v, want %v", got.Rect, want.Rect)
	}
	for i := range want.Pix {
		if got.Pix[i] != want.Pix[i] {
			t.Fatalf("byte %d = %d, want %d", i, got.Pix[i], want.Pix[i])
		}
	}
	// Sanity check on the visible outcome: opaque block at (1,1)..(3,2),
	// outlined all around, and the source block keeps its colour.
	if p := outlinePixelAt(got, 1, 1); p != [4]uint8{90, 180, 30, 255} {
		t.Errorf("sub-image top-left = %v, want source colour", p)
	}
	if p := outlinePixelAt(got, 0, 0); p != [4]uint8{outlineRed, outlineGreen, outlineBlue, outlineAlpha} {
		t.Errorf("sub-image corner = %v, want outline", p)
	}
}

func outlineAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// outlineSpriteFixture builds a 24×33 sprite-like mask: a 16×16 head over a
// 10×10 body over two 5×6 legs, i.e. roughly the opaque area a real standing
// sprite covers (about 55% of the canvas). A fully solid canvas is a useless
// benchmark input because the naive oracle short-circuits on its first
// neighbour and then does no work at all.
func outlineSpriteFixture() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 24, 33))
	fill := func(x0, y0, w, h int, r, g, b uint8) {
		for y := y0; y < y0+h; y++ {
			for x := x0; x < x0+w; x++ {
				i := y*img.Stride + x*4
				img.Pix[i+0], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = r, g, b, 255
			}
		}
	}
	fill(0, 0, 16, 16, 200, 170, 140) // head
	fill(7, 16, 10, 10, 60, 120, 200) // body
	fill(7, 26, 5, 6, 40, 60, 140)    // one leg
	fill(12, 26, 5, 6, 90, 80, 60)    // other leg
	return img
}

func BenchmarkAddOutline(b *testing.B) {
	src := outlineSpriteFixture()
	for _, n := range []int{1, 2} {
		n := n
		b.Run(fmt.Sprintf("separable-n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_ = AddOutline(src, n)
			}
		})
		b.Run(fmt.Sprintf("naive-n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_ = outlineRef(src, n)
			}
		})
	}
}
