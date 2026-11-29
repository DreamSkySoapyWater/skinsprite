package skin

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"sync"
	"testing"
)

// Every fixture in this file is generated here, from scratch, by image/png.
// No Mojang asset is stored or redistributed (see docs/parity.md on licensing).

// -----------------------------------------------------------------------------
// Fixture helpers
// -----------------------------------------------------------------------------

// encodePNG encodes img and fails the test on error.
func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode(%T): %v", img, err)
	}
	return buf.Bytes()
}

// fillSolid returns an n x n NRGBA image of one colour.
func fillSolid(n int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

// decodeBytes runs DecodeSkin over b and fails the test on error. It also
// asserts the invariant every caller depends on: the pixel buffer is always
// 64x64, whatever the upload's dimensions were, while the returned width and
// height describe the upload.
func decodeBytes(t *testing.T, b []byte) *image.NRGBA {
	t.Helper()
	px, w, h, err := DecodeSkin(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("DecodeSkin: unexpected error: %v", err)
	}
	if got := px.Bounds(); got.Dx() != 64 || got.Dy() != 64 {
		t.Fatalf("DecodeSkin returned a %v buffer, want 64x64", got)
	}
	if w != h || (w != 64 && w != 128) {
		t.Fatalf("DecodeSkin reported an upload of %dx%d, want 64x64 or 128x128", w, h)
	}
	return px
}

// expectedDesaturated applies the specified integer formula to one channel
// triple. It is written independently of the implementation (the test must not
// borrow the code under test's arithmetic) and is used to derive expected
// values rather than hardcoding a guess.
func expectedDesaturated(r, g, b uint32) (uint32, uint32, uint32) {
	luma := (299*r + 587*g + 114*b + 500) / 1000
	mix := func(c uint32) uint32 { return (88*c + 12*luma + 50) / 100 }
	return mix(r), mix(g), mix(b)
}

// -----------------------------------------------------------------------------
// 1. The decompression bomb
// -----------------------------------------------------------------------------

// pngChunk appends one PNG chunk (length, type, data, CRC) to dst. The CRC is
// over the type and data only, never over the length.
func pngChunk(dst []byte, typ string, data []byte) []byte {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(data)))
	dst = append(dst, length[:]...)
	start := len(dst)
	dst = append(dst, typ...)
	dst = append(dst, data...)
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc32.Checksum(dst[start:], crc32.IEEETable))
	return append(dst, sum[:]...)
}

// bombPNG builds a PNG that legitimately declares w x h in its IHDR and carries
// a truncated IDAT. It is the shape that makes a bare png.Decode allocate
// w*h*4 bytes before noticing there is no pixel data - at 65535x65535 that is
// about 17 GB. The IDAT payload here is deliberately not a valid zlib stream
// and is truncated: everything about this file is a lie except the header.
func bombPNG(w, h uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8  // bit depth
	ihdr[9] = 6  // colour type RGBA
	ihdr[10] = 0 // compression
	ihdr[11] = 0 // filter
	ihdr[12] = 0 // interlace

	out := make([]byte, 0, 64)
	out = append(out, pngSignature[:]...)
	out = pngChunk(out, "IHDR", ihdr)
	// A short, non-zlib IDAT: enough to keep the file structurally plausible,
	// not enough to describe one pixel row of a 65535-wide image.
	out = pngChunk(out, "IDAT", []byte{0x78, 0x9c, 0x00})
	return pngChunk(out, "IEND", nil)
}

// TestDecodeSkinRejectsDecompressionBomb is the regression test for the one
// gate that stops a 100-byte upload from allocating 17 GB. It asserts three
// things: no panic, an error, and that the error is a rejection (so the HTTP
// layer can answer 400 rather than 500).
func TestDecodeSkinRejectsDecompressionBomb(t *testing.T) {
	for _, dim := range [][2]uint32{
		{65535, 65535}, // the documented worst case
		{5000, 5000},   // the measured 95 MB case
		{64, 32},       // the legacy envelope the real service also rejects
		{32, 32},       // valid PNG, too small to be a skin
		{128, 64},      // right area, wrong aspect
		{256, 256},     // right aspect, too large
	} {
		bomb := bombPNG(dim[0], dim[1])
		px, w, h, err := DecodeSkin(bytes.NewReader(bomb))

		if err == nil {
			t.Errorf("%dx%d bomb: DecodeSkin returned %dx%d and no error", dim[0], dim[1], w, h)
			continue
		}
		if !errors.Is(err, ErrRejectedSkin) {
			t.Errorf("%dx%d bomb: error %v is not ErrRejectedSkin", dim[0], dim[1], err)
		}
		if px != nil || w != 0 || h != 0 {
			t.Errorf("%dx%d bomb: got (%v, %d, %d) alongside the error, want all zero", dim[0], dim[1], px, w, h)
		}
		if len(bomb) > 512 {
			t.Errorf("%dx%d bomb fixture is %d bytes; it is supposed to be tiny", dim[0], dim[1], len(bomb))
		}
	}
}

// TestDecodeSkinRejectsBadHeaders covers the other IHDR-level refusals:
// signature, chunk order, bit depth, colour type, interlace and CRC. Each of
// these must be rejected before the decoder sees a single pixel.
func TestDecodeSkinRejectsBadHeaders(t *testing.T) {
	good := encodePNG(t, fillSolid(64, color.NRGBA{1, 2, 3, 0xff}))

	// A valid IHDR-only prefix with one field replaced, so each subtest differs
	// from a good file in exactly one respect.
	mutate := func(field int, value byte) []byte {
		b := append([]byte(nil), good[:prefixLen]...)
		b[prefixOffData+field] = value
		// The CRC covers the mutated data, so recompute it: we want to test the
		// field validation, not the checksum.
		binary.BigEndian.PutUint32(b[ihdrChunkLen:], crc32.Checksum(b[prefixOffType:ihdrChunkLen], pngCRCTable))
		return append(b, good[prefixLen:]...)
	}

	cases := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"not a png", []byte("this is not a PNG at all, not even close......")},
		{"signature only", good[:8]},
		{"truncated IHDR", good[:20]},
		{"bad signature", append([]byte("\x89PNG_XX"), good[8:]...)},
		{"bit depth 16", mutate(8, 16)},
		{"bit depth 4", mutate(8, 4)},
		{"colour type 4", mutate(9, 4)},
		{"colour type 5", mutate(9, 5)},
		{"interlace 1", mutate(12, 1)},
		{"compression 1", mutate(10, 1)},
		{"filter 1", mutate(11, 1)},
		{"bad IHDR crc", func() []byte {
			b := append([]byte(nil), good...)
			b[prefixLen-1] ^= 0xff // flip the last CRC byte
			return b
		}()},
		{"flipped pixel byte", func() []byte {
			b := append([]byte(nil), good...)
			b[len(b)-12] ^= 0xff // inside IDAT, breaks the zlib stream or its CRC
			return b
		}()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			px, w, h, err := DecodeSkin(bytes.NewReader(tc.data))
			if err == nil {
				t.Fatalf("DecodeSkin accepted %s (%dx%d)", tc.name, w, h)
			}
			if !errors.Is(err, ErrRejectedSkin) {
				t.Errorf("error %v is not ErrRejectedSkin", err)
			}
			if px != nil {
				t.Errorf("DecodeSkin returned a buffer alongside the rejection")
			}
		})
	}
}

// TestDecodeSkinRejectsNilReader checks the documented nil-reader behaviour
// without relying on a panic being caught.
func TestDecodeSkinRejectsNilReader(t *testing.T) {
	if _, _, _, err := DecodeSkin(nil); !errors.Is(err, ErrRejectedSkin) {
		t.Errorf("DecodeSkin(nil) error = %v, want ErrRejectedSkin", err)
	}
}

// -----------------------------------------------------------------------------
// 2. All four accepted colour types decode to equivalent pixels
// -----------------------------------------------------------------------------

// TestDecodeSkinColourTypes builds the same 64x64 picture four times, one per
// accepted PNG colour type, and asserts that DecodeSkin returns identical
// pixels for all of them.
//
// This is the regression test for the panic documented in docs/design-notes.md: a bare
// *image.NRGBA assertion is wrong because ct=0 decodes to *image.Gray, ct=2 to
// *image.RGBA and ct=3 to *image.Paletted. The picture is chosen so that every
// representation is lossless: 40 opaque, fully-distinct RGB colours, which fit
// an 8-bit palette (need 17+ entries) and are untouched by RGB->gray->RGB only
// if grey, so the grey leg uses its own greyscale picture below.
func TestDecodeSkinColourTypes(t *testing.T) {
	const n = 64

	// A deterministic, opaque, 40-colour picture. Solid (no alpha), so ct=2 is
	// what image/png picks for the RGB source and nothing is lost to
	// premultiplication anywhere.
	colour := func(x, y int) color.NRGBA {
		i := (y*n + x) % 40
		return color.NRGBA{
			R: uint8(6 + i*6),
			G: uint8(250 - i*6),
			B: uint8(3 + (i*37)%250),
			A: 0xff,
		}
	}

	rgb := image.NewRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			rgb.SetRGBA(x, y, color.RGBAModel.Convert(colour(x, y)).(color.RGBA))
		}
	}

	// ct=3: a paletted image with 40 palette entries. With 17 or more entries
	// image/png writes bit depth 8 (fewer entries would give bd 1/2/4, which we
	// reject); the palette is padded to 64 so the bit depth cannot drift.
	pal := make(color.Palette, 64)
	for i := range pal {
		c := colour(i, 0)
		pal[i] = c
	}
	paletted := image.NewPaletted(image.Rect(0, 0, n, n), pal)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			paletted.SetColorIndex(x, y, uint8((y*n+x)%40))
		}
	}

	// ct=0 is greyscale, which cannot carry the colour picture, so it gets its
	// own greyscale picture: greys are the fixed points of the desaturation, so
	// the expected result equals the input.
	gray := image.NewGray(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			gray.SetGray(x, y, color.Gray{Y: uint8((x*4 + y*2) % 256)})
		}
	}

	// Sanity-check the fixtures really are the colour types this test claims;
	// otherwise the test would pass while covering the wrong decoder paths.
	for _, tc := range []struct {
		name string
		img  image.Image
		want byte
	}{
		{"RGB", rgb, colorTypeRGB},
		{"paletted", paletted, colorTypePaletted},
		{"grey", gray, colorTypeGray},
	} {
		b := encodePNG(t, tc.img)
		if got := b[prefixOffData+9]; got != tc.want {
			t.Fatalf("%s fixture: colour type byte = %d, want %d", tc.name, got, tc.want)
		}
		if got := b[prefixOffData+8]; got != allowedBitDepth {
			t.Fatalf("%s fixture: bit depth byte = %d, want %d", tc.name, got, allowedBitDepth)
		}
	}

	// ct=0 (grey).
	gotGray := decodeBytes(t, encodePNG(t, gray))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			want, _, _ := expectedDesaturated(
				uint32(gray.GrayAt(x, y).Y), uint32(gray.GrayAt(x, y).Y), uint32(gray.GrayAt(x, y).Y))
			g := gotGray.NRGBAAt(x, y)
			if uint32(g.R) != want || g.R != g.G || g.G != g.B {
				t.Fatalf("grey at (%d,%d) = %v, want grey %d", x, y, g, want)
			}
			if g.A != 0xff {
				t.Fatalf("grey at (%d,%d) alpha = %d, want 255", x, y, g.A)
			}
		}
	}

	// ct=2 (RGB) and ct=3 (paletted) carry the same picture, so they must
	// produce byte-identical NRGBA buffers.
	gotRGB := decodeBytes(t, encodePNG(t, rgb))
	gotPaletted := decodeBytes(t, encodePNG(t, paletted))

	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			wantR, wantG, wantB := expectedDesaturated(uint32(colour(x, y).R), uint32(colour(x, y).G), uint32(colour(x, y).B))
			for _, tc := range []struct {
				name string
				img  *image.NRGBA
			}{{"RGB", gotRGB}, {"paletted", gotPaletted}} {
				got := tc.img.NRGBAAt(x, y)
				if uint32(got.R) != wantR || uint32(got.G) != wantG || uint32(got.B) != wantB || got.A != 0xff {
					t.Fatalf("%s at (%d,%d) = %v, want (%d,%d,%d,255)", tc.name, x, y, got, wantR, wantG, wantB)
				}
			}
		}
	}

	if !bytes.Equal(gotRGB.Pix, gotPaletted.Pix) {
		t.Errorf("ct=2 and ct=3 produced different pixels for the same picture")
	}
}

// TestDecodeSkinColourType6 checks the alpha-bearing path separately, because
// alpha is the one field that must survive decode untouched (desaturation
// deliberately leaves it alone, and premultiplication must not creep in).
func TestDecodeSkinColourType6(t *testing.T) {
	const n = 64
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			// A translucent pixel anywhere makes image/png choose ct=6.
			img.SetNRGBA(x, y, color.NRGBA{uint8(x * 3), uint8(y * 5), uint8(200 - x), uint8((x*7 + y*11) % 256)})
		}
	}
	b := encodePNG(t, img)
	if got := b[prefixOffData+9]; got != colorTypeRGBAlpha {
		t.Fatalf("fixture colour type = %d, want %d (ct=6)", got, colorTypeRGBAlpha)
	}

	got := decodeBytes(t, b)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			in := img.NRGBAAt(x, y)
			wantR, wantG, wantB := expectedDesaturated(uint32(in.R), uint32(in.G), uint32(in.B))
			out := got.NRGBAAt(x, y)
			if uint32(out.R) != wantR || uint32(out.G) != wantG || uint32(out.B) != wantB {
				t.Fatalf("ct=6 at (%d,%d) = %v, want (%d,%d,%d,_)", x, y, out, wantR, wantG, wantB)
			}
			if out.A != in.A {
				t.Fatalf("ct=6 at (%d,%d) alpha = %d, want %d (alpha must be untouched)", x, y, out.A, in.A)
			}
		}
	}
}

// -----------------------------------------------------------------------------
// 3. 128x128 decimation is nearest neighbour, not a box average
// -----------------------------------------------------------------------------

// TestDownscale128NearestNeighbour feeds a 1-pixel checkerboard through the
// 128x128 path. Nearest-neighbour decimation (take every other pixel starting
// at (0,0)) reproduces the checkerboard exactly, so every output channel is
// either 0 or 255. A 2x2 box average would produce a uniform mid-grey - this
// test fails loudly in that case, which is the whole point.
func TestDownscale128NearestNeighbour(t *testing.T) {
	const n = 128
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if (x+y)%2 == 0 {
				img.SetNRGBA(x, y, color.NRGBA{0xff, 0xff, 0xff, 0xff})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0xff})
			}
		}
	}

	px, w, h, err := DecodeSkin(bytes.NewReader(encodePNG(t, img)))
	if err != nil {
		t.Fatalf("DecodeSkin(128x128): %v", err)
	}
	if w != 128 || h != 128 {
		t.Fatalf("DecodeSkin returned %dx%d, want 128x128", w, h)
	}

	small := Downscale(px)
	b := small.Bounds()
	if b.Dx() != 64 || b.Dy() != 64 {
		t.Fatalf("Downscale gave %v, want 64x64", b)
	}
	// DecodeSkin already decimated; Downscale on the result must be an identity,
	// so this also proves the two agree rather than double-shrinking.
	if !bytes.Equal(small.Pix, px.Pix) {
		t.Errorf("Downscale changed an already-64x64 buffer")
	}

	// Source pixel (2x, 2y) is white exactly when 2x+2y is even, i.e. always.
	// So the decimated result must be uniformly white - and an average would
	// have been mid-grey, not white, which makes the assertions non-vacuous.
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			c := small.NRGBAAt(x, y)
			if c.R != 0xff || c.G != 0xff || c.B != 0xff || c.A != 0xff {
				t.Fatalf("decimated (%d,%d) = %v, want pure white; a box average would be grey", x, y, c)
			}
		}
	}

	// Now flip the parity so the sampled lattice is black, proving the phase is
	// "start at (0,0)" and not "start at (1,1)".
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if (x+y)%2 == 0 {
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0xff})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{0xff, 0xff, 0xff, 0xff})
			}
		}
	}
	px2 := decodeBytes(t, encodePNG(t, img))
	small2 := Downscale(px2)
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			c := small2.NRGBAAt(x, y)
			if c.R != 0 || c.G != 0 || c.B != 0 {
				t.Fatalf("phase-flipped decimated (%d,%d) = %v, want pure black", x, y, c)
			}
		}
	}
}

// TestDecimateDirect exercises decimate/Downscale on a hand-built 128x128 buffer,
// independently of the PNG decode path, so the nearest-neighbour rule is pinned
// even if decoding changes.
func TestDecimateDirect(t *testing.T) {
	big := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			// Encode the source coordinate in the pixel so any wrong index shows.
			big.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), uint8(x + y), 0xff})
		}
	}

	small := Downscale(big)
	if b := small.Bounds(); b.Dx() != 64 || b.Dy() != 64 {
		t.Fatalf("Downscale gave %v, want 64x64", b)
	}
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			c := small.NRGBAAt(x, y)
			if c.R != uint8(2*x) || c.G != uint8(2*y) || c.B != uint8(2*x+2*y) {
				t.Fatalf("decimated (%d,%d) = %v, want source (2x,2y) = (%d,%d,%d)",
					x, y, c, 2*x, 2*y, 2*x+2*y)
			}
		}
	}

	// The source must be untouched: Downscale writes to a new buffer.
	for y := 0; y < 128; y += 17 {
		for x := 0; x < 128; x += 13 {
			if c := big.NRGBAAt(x, y); c.R != uint8(x) || c.G != uint8(y) {
				t.Fatalf("Downscale mutated its input at (%d,%d): %v", x, y, c)
			}
		}
	}
}

// TestDownscale128CheckerboardColumnPhase pins the column phase independently
// of the row phase. The source is vertical stripes with a 4-texel period, so
// decimating by 2 leaves alternating 2-texel bands: output columns 0,1 come
// from source 0,2 (red) and columns 2,3 from source 4,6 (blue). Sampling the
// odd lattice instead would shift every band by one output column, and a box
// average would collapse both colours into one mid value - both are visible
// here. (A 2-texel period would not work: every output column would sample the
// same source parity and the fixture would be unable to tell the phases apart.)
func TestDownscale128CheckerboardColumnPhase(t *testing.T) {
	const n = 128
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if (x/4)%2 == 0 {
				img.SetNRGBA(x, y, color.NRGBA{0xff, 0, 0, 0xff})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 0xff, 0xff})
			}
		}
	}

	small := Downscale(decodeBytes(t, encodePNG(t, img)))
	// Desaturated pure red and pure blue are not the primaries any more (the
	// luma mix lifts the other channels off zero), so compare against the
	// formula rather than a guess.
	wantRed := expectedDesat(0xff, 0, 0)
	wantBlue := expectedDesat(0, 0, 0xff)

	check := func(x int, want [3]uint32) {
		t.Helper()
		c := small.NRGBAAt(x, 0)
		if uint32(c.R) != want[0] || uint32(c.G) != want[1] || uint32(c.B) != want[2] {
			t.Fatalf("column %d = %v, want %v", x, c, want)
		}
	}
	// Output column x samples source column 2x, whose stripe index is
	// (2x)/4 = x/2, so the decimated image is RRBB RRBB ... .
	for x := 0; x < 64; x++ {
		want := wantRed
		if (x/2)%2 == 1 {
			want = wantBlue
		}
		check(x, want)
	}

	// The bands must differ, i.e. the stripes were not averaged into one colour.
	if small.NRGBAAt(0, 0) == small.NRGBAAt(2, 0) {
		t.Errorf("columns 0 and 2 are equal (%v); red and blue were averaged",
			small.NRGBAAt(0, 0))
	}
	// And the row phase must be "start at row 0", so every row is identical.
	for y := 1; y < 64; y++ {
		for x := 0; x < 64; x++ {
			if small.NRGBAAt(x, y) != small.NRGBAAt(x, 0) {
				t.Fatalf("row %d column %d = %v differs from row 0 = %v; "+
					"horizontal stripes are uniform down the image", y, x,
					small.NRGBAAt(x, y), small.NRGBAAt(x, 0))
			}
		}
	}
}

// TestDownscale64IsIdentity checks that Downscale is safe to call
// unconditionally: on an already-64x64 buffer it returns the same pixels.
func TestDownscale64IsIdentity(t *testing.T) {
	img := fillSolid(64, color.NRGBA{200, 100, 50, 0xff})
	px := decodeBytes(t, encodePNG(t, img))
	got := Downscale(px)
	if got.Bounds().Dx() != 64 || got.Bounds().Dy() != 64 {
		t.Fatalf("Downscale(64x64) gave %v", got.Bounds())
	}
	if !bytes.Equal(got.Pix, px.Pix) {
		t.Errorf("Downscale altered a 64x64 buffer")
	}
	if Downscale(nil) != nil {
		t.Errorf("Downscale(nil) returned a non-nil image")
	}
}

// -----------------------------------------------------------------------------
// 4. Desaturation
// -----------------------------------------------------------------------------

// expectedDesat is a small convenience wrapper so tests can index the triple.
func expectedDesat(r, g, b uint32) [3]uint32 {
	r2, g2, b2 := expectedDesaturated(r, g, b)
	return [3]uint32{r2, g2, b2}
}

// TestDecodeSkinDesaturatesSolidRed decodes a solid #C83C3C skin and asserts the
// exact channel values, computed here from the documented formula rather than
// copied from a run. #C83C3C = (200, 60, 60).
func TestDecodeSkinDesaturatesSolidRed(t *testing.T) {
	const (
		inR, inG, inB = 200, 60, 60
	)
	px := decodeBytes(t, encodePNG(t, fillSolid(64, color.NRGBA{inR, inG, inB, 0xff})))

	wantR, wantG, wantB := expectedDesaturated(inR, inG, inB)
	if wantR == inR && wantG == inG && wantB == inB {
		t.Fatalf("the formula leaves #C83C3C unchanged; the test would prove nothing")
	}

	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			got := px.NRGBAAt(x, y)
			if uint32(got.R) != wantR || uint32(got.G) != wantG || uint32(got.B) != wantB {
				t.Fatalf("(%d,%d) = (%d,%d,%d,%d), want (%d,%d,%d,255)",
					x, y, got.R, got.G, got.B, got.A, wantR, wantG, wantB)
			}
			if got.A != 0xff {
				t.Fatalf("(%d,%d) alpha = %d, want 255", x, y, got.A)
			}
		}
	}
}

// TestDecodeSkinDesaturationSweep checks the formula against a spread of colours
// including the greys (which must be fixed points) and the saturated primaries
// (which move most). Every expected value is recomputed from the formula.
func TestDecodeSkinDesaturationSweep(t *testing.T) {
	colours := []color.NRGBA{
		{0, 0, 0, 0xff},
		{255, 255, 255, 0xff},
		{128, 128, 128, 0xff},
		{255, 0, 0, 0xff},
		{0, 255, 0, 0xff},
		{0, 0, 255, 0xff},
		{255, 255, 0, 0xff},
		{0, 255, 255, 0xff},
		{255, 0, 255, 0xff},
		{200, 60, 60, 0xff}, // #C83C3C, the task's probe colour
		{17, 200, 240, 0xff},
		{1, 2, 3, 0xff},
		{254, 253, 252, 0xff},
	}

	for _, in := range colours {
		px := decodeBytes(t, encodePNG(t, fillSolid(64, in)))
		wantR, wantG, wantB := expectedDesaturated(uint32(in.R), uint32(in.G), uint32(in.B))
		got := px.NRGBAAt(0, 0)
		if uint32(got.R) != wantR || uint32(got.G) != wantG || uint32(got.B) != wantB || got.A != 0xff {
			t.Errorf("%v desaturated to %v, want (%d,%d,%d,255)", in, got, wantR, wantG, wantB)
		}
	}
}

// TestDesaturationKeepsGreys is the property that made this step invisible to
// early greyscale-only probes: R=G=B implies Y=R implies C'=C.
func TestDesaturationKeepsGreys(t *testing.T) {
	for v := 0; v < 256; v++ {
		img := fillSolid(64, color.NRGBA{uint8(v), uint8(v), uint8(v), 0xff})
		px := decodeBytes(t, encodePNG(t, img))
		if got := px.NRGBAAt(0, 0); got.R != uint8(v) || got.G != uint8(v) || got.B != uint8(v) {
			t.Fatalf("grey %d became %v", v, got)
		}
	}
}

// TestDesaturationLeavesAlphaAlone feeds a translucent image and confirms the
// desaturation pass rewrites colour only.
func TestDesaturationLeavesAlphaAlone(t *testing.T) {
	const n = 64
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			img.SetNRGBA(x, y, color.NRGBA{250, 10, 90, uint8(x * 4)})
		}
	}
	px := decodeBytes(t, encodePNG(t, img))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if got, want := px.NRGBAAt(x, y).A, img.NRGBAAt(x, y).A; got != want {
				t.Fatalf("(%d,%d) alpha = %d, want %d", x, y, got, want)
			}
		}
	}
}

// -----------------------------------------------------------------------------
// 5. Model detection
// -----------------------------------------------------------------------------

// slimSkin returns a 64x64 opaque skin whose four slim-only regions are
// transparent, which is what an Alex-model skin looks like.
func slimSkin() *image.NRGBA {
	img := fillSolid(64, color.NRGBA{60, 120, 200, 0xff})
	for _, r := range slimProbeRects {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0})
			}
		}
	}
	return img
}

// wideSkin returns a 64x64 opaque skin with real colours everywhere, i.e. the
// slim-only regions are fully used - what a Steve-model skin looks like.
func wideSkin() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(40 + x), uint8(80 + y), 150, 0xff})
		}
	}
	return img
}

// TestDetectModelSlimAndWide is the synthetic pair from the task: a slim skin
// with transparent arm regions and a wide skin with none.
func TestDetectModelSlimAndWide(t *testing.T) {
	if got := DetectModel(slimSkin()); got != ModelSlim {
		t.Errorf("DetectModel(slim skin) = %v, want ModelSlim", got)
	}
	if got := DetectModel(wideSkin()); got != ModelWide {
		t.Errorf("DetectModel(wide skin) = %v, want ModelWide", got)
	}
	if got, want := ModelName(DetectModel(slimSkin())), "slim"; got != want {
		t.Errorf("ModelName(slim) = %q, want %q", got, want)
	}
	if got, want := ModelName(DetectModel(wideSkin())), "wide"; got != want {
		t.Errorf("ModelName(wide) = %q, want %q", got, want)
	}
}

// TestDetectModelOnlyChecksSlimRegions confirms the decision really is driven by
// the four documented rectangles and not by something incidental: punching a
// hole anywhere else must not change the verdict, while a single transparent
// pixel inside any one of the four regions must.
func TestDetectModelOnlyChecksSlimRegions(t *testing.T) {
	outside := wideSkin()
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			outside.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0})
		}
	}
	if got := DetectModel(outside); got != ModelWide {
		t.Errorf("a transparent hole at (0,0)-(7,7) changed the verdict to %v; "+
			"only the four slim regions may matter", got)
	}

	for i, r := range slimProbeRects {
		img := wideSkin()
		img.SetNRGBA(r.Min.X, r.Min.Y, color.NRGBA{1, 2, 3, 254})
		if got := DetectModel(img); got != ModelSlim {
			t.Errorf("one alpha-254 pixel in slim region %d %v gave %v, want ModelSlim", i, r, got)
		}
	}
}

// TestDetectModelFillerIsSlim covers the second half of the rule: if all four
// regions are entirely black or entirely white (the opaque filler some editors
// leave in the unused slim texels), the skin is slim too.
func TestDetectModelFillerIsSlim(t *testing.T) {
	for _, filler := range []color.NRGBA{
		{0, 0, 0, 0xff},
		{255, 255, 255, 0xff},
	} {
		img := wideSkin()
		for _, r := range slimProbeRects {
			for y := r.Min.Y; y < r.Max.Y; y++ {
				for x := r.Min.X; x < r.Max.X; x++ {
					img.SetNRGBA(x, y, filler)
				}
			}
		}
		if got := DetectModel(img); got != ModelSlim {
			t.Errorf("all-%v filler in the slim regions gave %v, want ModelSlim", filler, got)
		}
	}

	// A mix of black in one region and white in another still counts: the rule
	// is "each region is uniform black or uniform white".
	img := wideSkin()
	for i, r := range slimProbeRects {
		filler := color.NRGBA{0, 0, 0, 0xff}
		if i%2 == 1 {
			filler = color.NRGBA{255, 255, 255, 0xff}
		}
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				img.SetNRGBA(x, y, filler)
			}
		}
	}
	if got := DetectModel(img); got != ModelSlim {
		t.Errorf("alternating black/white regions gave %v, want ModelSlim", got)
	}

	// One non-black, non-white pixel in one region breaks the filler rule, and
	// with no transparency the answer must fall back to wide.
	img = wideSkin()
	for _, r := range slimProbeRects {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0xff})
			}
		}
	}
	first := slimProbeRects[0]
	img.SetNRGBA(first.Min.X, first.Min.Y, color.NRGBA{0, 0, 1, 0xff})
	if got := DetectModel(img); got != ModelWide {
		t.Errorf("a near-black (0,0,1) pixel inside a region gave %v, want ModelWide", got)
	}
}

// TestDownscaleSubImage checks that Downscale and desaturate honour a non-zero
// Bounds().Min. Callers hand *image.NRGBA around and may well pass a sub-image;
// indexing Pix from zero rather than from Min would read the wrong pixels.
func TestDownscaleSubImage(t *testing.T) {
	// A 128x128 canvas whose top-left 128x128 is our picture, but embedded at
	// an offset inside a larger canvas so Min is non-zero after SubImage.
	full := image.NewNRGBA(image.Rect(0, 0, 160, 160))
	for y := 0; y < 160; y++ {
		for x := 0; x < 160; x++ {
			full.SetNRGBA(x, y, color.NRGBA{0xEE, 0xEE, 0xEE, 0xff}) // poison
		}
	}
	sub := full.SubImage(image.Rect(16, 16, 16+128, 16+128)).(*image.NRGBA)
	if sub.Bounds().Min.X != 16 || sub.Bounds().Min.Y != 16 {
		t.Fatalf("fixture sub-image has Min %v, want (16,16)", sub.Bounds().Min)
	}
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			sub.SetNRGBA(16+x, 16+y, color.NRGBA{uint8(x), uint8(y), 7, 0xff})
		}
	}

	got := Downscale(sub)
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			c := got.NRGBAAt(x, y)
			if c.R != uint8(2*x) || c.G != uint8(2*y) || c.B != 7 {
				t.Fatalf("sub-image decimated (%d,%d) = %v, want (%d,%d,7); "+
					"a zero-based Pix index would have picked up the 0xEE poison",
					x, y, c, 2*x, 2*y)
			}
		}
	}

	// desaturate on a sub-image must not touch the poison outside it.
	desaturate(sub)
	if c := full.NRGBAAt(0, 0); c.R != 0xEE {
		t.Errorf("desaturate wrote outside the sub-image: (0,0) = %v", c)
	}
}

// TestDetectModelNilIsWide documents the nil behaviour: a missing image cannot
// be proven slim, and wide is the safe default.
func TestDetectModelNilIsWide(t *testing.T) {
	if got := DetectModel(nil); got != ModelWide {
		t.Errorf("DetectModel(nil) = %v, want ModelWide", got)
	}
}

// TestDetectModelOnDecodedSkin runs detection on a skin that went through the
// real decode path, so the coordinates in slimProbeRects are exercised against
// the buffer DecodeSkin actually produces (with its stride and its
// desaturation) rather than a hand-built one.
func TestDetectModelOnDecodedSkin(t *testing.T) {
	slim := decodeBytes(t, encodePNG(t, slimSkin()))
	if got := DetectModel(Downscale(slim)); got != ModelSlim {
		t.Errorf("detection on decoded slim skin = %v, want ModelSlim", got)
	}

	wide := decodeBytes(t, encodePNG(t, wideSkin()))
	if got := DetectModel(Downscale(wide)); got != ModelWide {
		t.Errorf("detection on decoded wide skin = %v, want ModelWide", got)
	}

	// A 128x128 slim skin must be decimated before detection; the same UV
	// rectangles then still apply because decimation halves the coordinates of
	// the 64x64 layout's double-resolution copy.
	big := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			big.SetNRGBA(x, y, color.NRGBA{60, 120, 200, 0xff})
		}
	}
	for _, r := range slimProbeRects {
		for y := r.Min.Y * 2; y < r.Max.Y*2; y++ {
			for x := r.Min.X * 2; x < r.Max.X*2; x++ {
				big.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0})
			}
		}
	}
	decoded := decodeBytes(t, encodePNG(t, big))
	if got := DetectModel(Downscale(decoded)); got != ModelSlim {
		t.Errorf("detection on decimated 128x128 slim skin = %v, want ModelSlim", got)
	}
}

// -----------------------------------------------------------------------------
// 6. Buffer pooling
// -----------------------------------------------------------------------------

// TestTakeBufferClears is the safety property of the pool: a buffer handed out
// must never contain the previous request's pixels, even if Release was called
// twice or a caller mutated what it was given.
func TestTakeBufferClears(t *testing.T) {
	a := takeBuffer(64, 64)
	for i := range a.Pix {
		a.Pix[i] = 0xff
	}
	Release(a)

	b := takeBuffer(64, 64)
	for i, v := range b.Pix {
		if v != 0 {
			t.Fatalf("buffer from the pool has stale byte %d = %#x at offset %d", i, v, i)
		}
	}
	Release(b)

	// An odd geometry must not be pooled and must still be zeroed.
	c := takeBuffer(64, 128)
	if len(c.Pix) != 64*128*4 {
		t.Fatalf("takeBuffer(64,128) returned %d bytes, want %d", len(c.Pix), 64*128*4)
	}
	for i, v := range c.Pix {
		if v != 0 {
			t.Fatalf("unpooled buffer byte %d = %#x", i, v)
		}
	}

	// Release must tolerate nil and foreign images rather than panic.
	Release(nil)
	Release(image.NewNRGBA(image.Rect(0, 0, 3, 3)))
}

// TestReleaseTwiceNeverAliases is the regression test for the double-Release
// bug. Releasing one buffer twice used to put the same pointer into the pool
// twice, so two later takeBuffer calls handed the SAME buffer to two live
// callers - each then cleared and rewrote the other's pixels. Release is now
// idempotent by construction, so this asserts the property directly: after a
// double Release, every buffer handed out is distinct.
func TestReleaseTwiceNeverAliases(t *testing.T) {
	victim := takeBuffer(64, 64)
	Release(victim)
	Release(victim) // the double Release that used to duplicate the pointer

	const n = 64
	seen := make(map[*image.NRGBA]int, n)
	bufs := make([]*image.NRGBA, n)
	for i := 0; i < n; i++ {
		img := takeBuffer(64, 64)
		if prev, dup := seen[img]; dup {
			t.Fatalf("buffer handed out twice: take #%d aliases take #%d (%p)", i, prev, img)
		}
		seen[img] = i
		bufs[i] = img
	}
	for _, b := range bufs {
		Release(b)
	}
}

// TestReleaseSubImageIsNotPooled covers the geometry guard's blind spot: a
// sub-image can have exactly 64x64 bounds and a 64*64*4 Pix slice while
// Bounds().Min is non-zero. Such a buffer must never enter the pool, because
// the next request would receive it unchanged and Render (which skips faces
// outside Bounds().Min) would emit a fully transparent sprite.
func TestReleaseSubImageIsNotPooled(t *testing.T) {
	parent := image.NewNRGBA(image.Rect(0, 0, 64, 128))
	sub := parent.SubImage(image.Rect(0, 64, 64, 128)).(*image.NRGBA)
	if sub.Bounds().Min != (image.Pt(0, 64)) {
		t.Fatalf("fixture sub-image Min = %v, want (0,64)", sub.Bounds().Min)
	}
	Release(sub)

	// Drain the free list and check every buffer handed out is origin-anchored.
	for i := 0; i < 32; i++ {
		img := takeBuffer(64, 64)
		if img.Bounds().Min != (image.Point{}) {
			t.Fatalf("takeBuffer returned a buffer with Min %v; the sub-image was pooled", img.Bounds().Min)
		}
		Release(img)
	}

	// And end to end: a normal skin decoded after the sub-image release must
	// still render opaque pixels.
	px := decodeBytes(t, encodePNG(t, fillSolid(64, color.NRGBA{10, 20, 30, 0xff})))
	out, _, err := Render(px, Options{Model: "wide", HatLayer: "off"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	opaque := false
	for i := 3; i < len(out.Pix); i += 4 {
		if out.Pix[i] != 0 {
			opaque = true
			break
		}
	}
	if !opaque {
		t.Error("Render produced a fully transparent sprite after a sub-image Release")
	}
	Release(px)
}

// TestChunkGuardLimitsChunkCount is the regression test for the chunk-walk CPU
// amplification: a legal 1 MiB body can carry ~80,000 tiny chunks, each costing
// the decoder a CRC check. The guard must refuse such a body, and must refuse
// it as a rejected skin (so the HTTP layer answers 400).
func TestChunkGuardLimitsChunkCount(t *testing.T) {
	good := encodePNG(t, fillSolid(64, color.NRGBA{1, 2, 3, 0xff}))

	// Rebuild the file with the good IHDR + IDAT but a huge number of one-byte
	// tEXt chunks after the IDAT.
	header := good[:prefixLen]
	// Locate the IDAT chunk in the original: scan forward from the prefix.
	off := prefixLen
	var idat []byte
	for off+chunkHeaderLen+4 <= len(good) {
		length := int(binary.BigEndian.Uint32(good[off : off+4]))
		typ := string(good[off+4 : off+8])
		end := off + chunkHeaderLen + length + 4
		if end > len(good) {
			break
		}
		if typ == "IDAT" {
			idat = append(idat, good[off:end]...)
		}
		off = end
	}
	if len(idat) == 0 {
		t.Fatal("fixture has no IDAT chunk")
	}

	out := append([]byte(nil), header...)
	out = append(out, idat...)
	for i := 0; i < 200; i++ { // 200 > maxChunks, and tiny
		out = pngChunk(out, "tEXt", []byte{'k'})
	}
	out = pngChunk(out, "IEND", nil)

	_, _, _, err := DecodeSkin(bytes.NewReader(out))
	if err == nil {
		t.Fatalf("DecodeSkin accepted a %d-chunk body", 200+3)
	}
	if !errors.Is(err, ErrRejectedSkin) {
		t.Errorf("chunk-flood error %v is not ErrRejectedSkin", err)
	}

	// The same file without the flood must still decode, so the guard is not
	// rejecting everything.
	if _, _, _, err := DecodeSkin(bytes.NewReader(good)); err != nil {
		t.Errorf("the clean fixture was rejected: %v", err)
	}
}

// TestPoolNeverAliasesConcurrently is the concurrent form of the aliasing
// guarantee: while every caller obeys the documented contract (one Release per
// takeBuffer), no two goroutines may ever hold the same buffer at once.
//
// It deliberately does NOT double-Release here. A second Release that lands
// after the buffer has been handed to someone else is indistinguishable from
// that new owner's own Release - no bare *image.NRGBA can carry a generation
// counter - so that pattern is documented as a use-after-release bug, not
// defended against. The immediate double Release (two calls with no take in
// between) is covered by TestReleaseTwiceNeverAliases.
func TestPoolNeverAliasesConcurrently(t *testing.T) {
	const (
		workers = 16
		rounds  = 200
	)
	var mu sync.Mutex
	live := make(map[*image.NRGBA]bool)

	var wg sync.WaitGroup
	errs := make(chan string, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				img := takeBuffer(64, 64)
				mu.Lock()
				if live[img] {
					mu.Unlock()
					errs <- "buffer handed to two live callers at once"
					return
				}
				live[img] = true
				mu.Unlock()

				img.Pix[0] = 0xAB // touch it: two owners would corrupt each other

				mu.Lock()
				delete(live, img)
				mu.Unlock()
				Release(img)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
}

func TestDecodeTwiceIsIndependent(t *testing.T) {
	red := encodePNG(t, fillSolid(64, color.NRGBA{255, 0, 0, 0xff}))
	blue := encodePNG(t, fillSolid(64, color.NRGBA{0, 0, 255, 0xff}))

	first := decodeBytes(t, red)
	// Deliberately release before decoding again, so the pool will hand the
	// same buffer back if it is going to.
	Release(first)

	second := decodeBytes(t, blue)
	wantR, wantG, wantB := expectedDesaturated(0, 0, 255)
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			c := second.NRGBAAt(x, y)
			if uint32(c.R) != wantR || uint32(c.G) != wantG || uint32(c.B) != wantB {
				t.Fatalf("(%d,%d) = %v, want desaturated blue (%d,%d,%d); "+
					"the pool leaked the previous image", x, y, c, wantR, wantG, wantB)
			}
		}
	}
}

// -----------------------------------------------------------------------------
// 7. Size envelope
// -----------------------------------------------------------------------------

// TestDecodeSkinAcceptsBothSizes checks the two accepted envelopes: the
// reported dimensions match the upload, and the pixel buffer is 64x64 in both
// cases (128x128 is decimated inside DecodeSkin).
func TestDecodeSkinAcceptsBothSizes(t *testing.T) {
	for _, n := range []int{64, 128} {
		img := fillSolid(n, color.NRGBA{10, 20, 30, 0xff})
		px, w, h, err := DecodeSkin(bytes.NewReader(encodePNG(t, img)))
		if err != nil {
			t.Fatalf("%dx%d: %v", n, n, err)
		}
		if w != n || h != n {
			t.Errorf("%dx%d upload: reported %dx%d", n, n, w, h)
		}
		if b := px.Bounds(); b.Dx() != 64 || b.Dy() != 64 {
			t.Errorf("%dx%d upload: buffer is %v, want 64x64", n, n, b)
		}
		if b := px.Bounds(); b.Min != (image.Point{}) {
			t.Errorf("%dx%d upload: buffer origin is %v, want (0,0)", n, n, b.Min)
		}
		// A solid colour decimates to itself, so both envelopes must agree.
		if got, want := px.NRGBAAt(31, 31), fillSolid(64, color.NRGBA{10, 20, 30, 0xff}).NRGBAAt(31, 31); got.A != want.A {
			t.Errorf("%dx%d upload: alpha %d, want %d", n, n, got.A, want.A)
		}
	}
}

// BenchmarkDecodeSkin measures the real path (gate + decode + normalise +
// desaturate) on a typical 64x64 skin.
func BenchmarkDecodeSkin(b *testing.B) {
	img := wideSkin()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		b.Fatal(err)
	}
	data := buf.Bytes()

	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for i := 0; i < b.N; i++ {
		px, _, _, err := DecodeSkin(bytes.NewReader(data))
		if err != nil {
			b.Fatal(err)
		}
		Release(px)
	}
}
