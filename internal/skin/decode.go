// Package skin decodes Minecraft skin textures into a normalised 64x64 NRGBA
// buffer for the sprite compositor.
//
// The PNG gate in this file is security-critical, not cosmetic: a 552-byte
// PNG whose IHDR declares 65535x65535 makes a bare png.Decode allocate about
// 17 GB before it discovers there is no pixel data. image/png has no
// equivalent of libpng's png_set_user_limits, so the only defence is to parse
// and validate IHDR ourselves before handing the stream to the decoder.
// See docs/parity.md for the measured constants behind this.
package skin

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/draw"
	"image/png"
	"io"
	"sync"
)

// Accepted input edge lengths. The upstream service (sss.1m3.jp) accepts
// exactly these two and rejects the 64x32 legacy envelope, so we do too.
const (
	skinEdge      = 64 // working size of the normalised buffer
	skinEdgeSmall = 64
	skinEdgeLarge = 128
)

// Accepted IHDR field values. Only 8-bit, non-interlaced, standard-filter
// images pass. ct=1 and ct=5 are not valid PNG colour types; ct=4 (grey with
// alpha) is valid PNG but no skin editor emits it and the upstream service
// does not accept it, so it is rejected with the rest.
const (
	colorTypeGray     = 0
	colorTypeRGB      = 2
	colorTypePaletted = 3
	colorTypeRGBAlpha = 6

	allowedBitDepth  = 8
	allowedInterlace = 0
)

// ErrRejectedSkin reports that the uploaded bytes are not a skin this service
// will process: not a PNG, a PNG whose header we refuse, an interrupted or
// corrupt stream, or a decode failure. The HTTP layer maps it to HTTP 400.
//
// A transport-level io error (the client went away mid-upload) is NOT wrapped
// in it: that is a broken connection, not a rejected image.
var ErrRejectedSkin = errors.New("skin: rejected")

// pngSignature is the 8-byte PNG file signature (RFC 2083 section 3.1).
var pngSignature = [8]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// Chunk layout constants. IHDR is 4-byte length + 4-byte type + 13 data bytes
// + 4-byte CRC, so signature + IHDR is 33 bytes: exactly the prefix that
// decides whether an upload is worth decoding.
const (
	chunkHeaderLen = 8
	ihdrDataLen    = 13
	ihdrChunkLen   = len(pngSignature) + chunkHeaderLen + ihdrDataLen // 29, through the data
	prefixLen      = ihdrChunkLen + 4                                 // 33, CRC included
	prefixOffType  = len(pngSignature) + 4                            // 12
	prefixOffData  = len(pngSignature) + chunkHeaderLen               // 16
)

// chunkTypeIHDR is the four ASCII bytes of the mandatory first chunk.
var chunkTypeIHDR = [4]byte{'I', 'H', 'D', 'R'}

// chunkTypeIDAT marks the compressed pixel payload, which the guard caps in
// aggregate so a body cannot smuggle an unbounded zlib stream past the size
// gate.
var chunkTypeIDAT = [4]byte{'I', 'D', 'A', 'T'}

// Chunk-structure limits. The IHDR whitelist bounds the decoded geometry but
// not how much work the decoder does walking chunk headers: a legal 1 MiB body
// can carry ~80,000 one-byte tEXt chunks, each costing a CRC check and a
// re-scan inside image/png (measured ~115 ms against ~0.4 ms for a real
// skin). A real skin has fewer than ten chunks, so the caps below are generous
// while still turning that 296x CPU amplification into a prompt rejection.
const (
	maxChunks     = 64       // includes IHDR and IEND
	maxIDATBytes  = 16 << 20 // cumulative compressed payload
	maxChunkBytes = 16 << 20 // one chunk's declared length
)

// pngCRCTable is the reflected IEEE CRC-32 table PNG uses; every chunk CRC is
// over the chunk type and data (4 + 13 bytes for IHDR), never the length.
var pngCRCTable = crc32.MakeTable(crc32.IEEE)

// DecodeSkin reads a PNG skin from r, validates it, and returns its pixels
// together with width and height.
//
// The result is always *image.NRGBA, so callers never need the type switch a
// bare png.Decode forces (ct=0 yields *image.Gray, ct=2 *image.RGBA, ct=3
// *image.Paletted - an unchecked *image.NRGBA assertion panics on all three).
// Every pixel has already been through the 12% Rec.601 desaturation the
// upstream service applies before compositing.
//
// DecodeSkin reads a PNG skin from r, validates it, and returns a normalised
// 64x64 pixel buffer together with the source width and height.
//
// The returned buffer is ALWAYS 64x64 *image.NRGBA, no matter which of the two
// accepted envelopes was uploaded: a 128x128 skin is decimated here, by
// nearest neighbour (see Downscale), so every downstream stage sees exactly one
// geometry. The returned width and height describe the *upload*, not the
// buffer, because the API response reports skin.width/skin.height as the
// dimensions the client sent.
//
// The buffer is always *image.NRGBA, so callers never need the type switch a
// bare png.Decode forces (ct=0 yields *image.Gray, ct=2 *image.RGBA, ct=3
// *image.Paletted - an unchecked *image.NRGBA assertion panics on all three).
// Every pixel has already been through the 12% Rec.601 desaturation the
// upstream service applies before compositing.
//
// The buffer may come from a pool; Release hands it back and is optional
// (skipping it costs an allocation, never correctness).
//
// Anything we refuse comes back wrapped in ErrRejectedSkin.
func DecodeSkin(r io.Reader) (*image.NRGBA, int, int, error) {
	if r == nil {
		return nil, 0, 0, fmt.Errorf("%w: nil reader", ErrRejectedSkin)
	}

	head := make([]byte, prefixLen)
	if _, err := io.ReadFull(r, head); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, 0, 0, fmt.Errorf("%w: shorter than %d bytes, cannot hold a PNG header", ErrRejectedSkin, prefixLen)
		}
		return nil, 0, 0, fmt.Errorf("skin: reading PNG header: %w", err)
	}

	w, h, err := parseIHDR(head)
	if err != nil {
		return nil, 0, 0, err
	}

	// Replay the consumed prefix and let image/png decode the rest. Only now,
	// with the geometry whitelisted, can the decoder allocate safely. The
	// chunk guard sits between the two: it forwards the byte stream unchanged
	// but refuses to let the decoder walk an unbounded number of chunks.
	img, err := png.Decode(io.MultiReader(bytes.NewReader(head), newChunkGuard(r)))
	if err != nil {
		// The chunk guard already wraps its refusals in ErrRejectedSkin; do not
		// wrap them a second time.
		if errors.Is(err, ErrRejectedSkin) {
			return nil, 0, 0, err
		}
		return nil, 0, 0, fmt.Errorf("%w: %v", ErrRejectedSkin, err)
	}

	// Belt and braces: png.Decode re-reads IHDR itself, but a future decoder
	// change must never let a larger image reach the pooled allocation below.
	if b := img.Bounds(); b.Dx() != w || b.Dy() != h {
		return nil, 0, 0, fmt.Errorf("%w: IHDR declared %dx%d, decoder produced %dx%d",
			ErrRejectedSkin, w, h, b.Dx(), b.Dy())
	}
	if img.Bounds().Min != (image.Point{}) {
		return nil, 0, 0, fmt.Errorf("%w: decoded image does not start at the origin", ErrRejectedSkin)
	}

	// Normalise into NRGBA whatever concrete type the decoder chose; draw.Draw
	// is the supported conversion path for Gray, RGBA, Paletted and NRGBA. The
	// scratch buffer carries the upload's own geometry.
	scratch := takeBuffer(w, h)
	draw.Draw(scratch, scratch.Bounds(), img, image.Point{}, draw.Src)

	out := scratch
	if w == skinEdgeLarge {
		// Decimate first, then desaturate, so the desaturation pass runs over
		// exactly the 64x64 pixels that get composited and the discarded three
		// quarters never cost a per-pixel visit.
		out = decimate(scratch)
		Release(scratch)
	} else if w != skinEdgeSmall {
		// Unreachable: parseIHDR already enforced the envelope.
		Release(scratch)
		return nil, 0, 0, fmt.Errorf("%w: unexpected width %d after validation", ErrRejectedSkin, w)
	}

	desaturate(out)

	return out, w, h, nil
}

// newChunkGuard wraps r in a reader that forwards it unchanged while counting
// PNG chunks. Its only job is to stop the decoder walking an unbounded number
// of chunks; every byte still reaches image/png, so the guard cannot change
// what a legal skin decodes to.
func newChunkGuard(r io.Reader) io.Reader { return &chunkGuard{src: r, chunks: 1} }

// chunkGuard is the counting passthrough described above. It reads one chunk
// header at a time from the source, validates the length and the running
// totals, and then forwards the header followed by the declared data and CRC
// without inspecting them.
//
// DecodeSkin has already consumed and validated the 33-byte prefix, so the
// stream here starts at the chunk after IHDR; the count therefore starts at 1
// to account for the IHDR the caller saw.
type chunkGuard struct {
	src io.Reader

	// hdr is the chunk header currently being forwarded; hdrOff..hdrLen is the
	// part of it the consumer has not read yet.
	hdr            [chunkHeaderLen]byte
	hdrOff, hdrLen int

	// remaining counts the bytes of the current chunk's data and CRC that have
	// not been forwarded yet.
	remaining int64

	chunks int
	idat   int64
	err    error
}

func (g *chunkGuard) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if g.hdrOff < g.hdrLen {
			n := copy(p, g.hdr[g.hdrOff:g.hdrLen])
			g.hdrOff += n
			return n, nil
		}
		if g.remaining > 0 {
			if int64(len(p)) > g.remaining {
				p = p[:g.remaining]
			}
			n, err := g.src.Read(p)
			g.remaining -= int64(n)
			if err != nil {
				// A truncated chunk is the decoder's to report; forward what we
				// have and let it fail on its own terms.
				return n, err
			}
			return n, nil
		}
		if g.err != nil {
			return 0, g.err
		}
		if err := g.next(); err != nil {
			return 0, err
		}
	}
}

// next reads and validates one chunk header and arms the passthrough.
func (g *chunkGuard) next() error {
	g.hdrOff, g.hdrLen = 0, 0
	n, err := io.ReadFull(g.src, g.hdr[:])
	if n == 0 && err != nil {
		// A clean end of stream: the previous chunk was the last one.
		g.err = err
		return err
	}
	if err != nil {
		// A partial header is still forwarded, then the error surfaces.
		g.hdrLen = n
		g.err = io.ErrUnexpectedEOF
		return nil
	}

	length := binary.BigEndian.Uint32(g.hdr[0:4])
	g.chunks++
	if g.chunks > maxChunks {
		g.err = fmt.Errorf("%w: more than %d PNG chunks", ErrRejectedSkin, maxChunks)
		return g.err
	}
	if length > maxChunkBytes {
		g.err = fmt.Errorf("%w: PNG chunk of %d bytes", ErrRejectedSkin, length)
		return g.err
	}
	if [4]byte(g.hdr[4:8]) == chunkTypeIDAT {
		g.idat += int64(length)
		if g.idat > maxIDATBytes {
			g.err = fmt.Errorf("%w: more than %d bytes of IDAT", ErrRejectedSkin, maxIDATBytes)
			return g.err
		}
	}

	g.hdrLen = chunkHeaderLen
	g.remaining = int64(length) + 4 // data plus CRC
	return nil
}

// parseIHDR validates the 33-byte PNG prefix and returns the declared
// dimensions. It never allocates more than an error, and it runs before any
// pixel buffer exists - that ordering is the whole point of the function.
func parseIHDR(head []byte) (w, h int, err error) {
	if len(head) < prefixLen {
		return 0, 0, fmt.Errorf("%w: header truncated at %d of %d bytes", ErrRejectedSkin, len(head), prefixLen)
	}
	if !bytes.Equal(head[:len(pngSignature)], pngSignature[:]) {
		return 0, 0, fmt.Errorf("%w: not a PNG (bad signature)", ErrRejectedSkin)
	}
	if !bytes.Equal(head[prefixOffType:prefixOffType+4], chunkTypeIHDR[:]) {
		return 0, 0, fmt.Errorf("%w: first chunk is %q, want IHDR", ErrRejectedSkin, head[prefixOffType:prefixOffType+4])
	}
	if l := binary.BigEndian.Uint32(head[len(pngSignature):prefixOffType]); l != ihdrDataLen {
		return 0, 0, fmt.Errorf("%w: IHDR length %d, want %d", ErrRejectedSkin, l, ihdrDataLen)
	}
	if want, got := binary.BigEndian.Uint32(head[ihdrChunkLen:prefixLen]), crc32.Checksum(head[prefixOffType:ihdrChunkLen], pngCRCTable); want != got {
		return 0, 0, fmt.Errorf("%w: IHDR CRC %#08x, computed %#08x", ErrRejectedSkin, want, got)
	}

	d := head[prefixOffData:ihdrChunkLen]
	// The dimensions are uint32 on the wire; the whitelist below is the only
	// place they are allowed to become int.
	dw := binary.BigEndian.Uint32(d[0:4])
	dh := binary.BigEndian.Uint32(d[4:8])
	bitDepth := d[8]
	colorType := d[9]
	compression := d[10]
	filter := d[11]
	interlace := d[12]

	switch {
	case !((dw == skinEdgeSmall && dh == skinEdgeSmall) || (dw == skinEdgeLarge && dh == skinEdgeLarge)):
		return 0, 0, fmt.Errorf("%w: %dx%d is neither 64x64 nor 128x128", ErrRejectedSkin, dw, dh)
	case bitDepth != allowedBitDepth:
		return 0, 0, fmt.Errorf("%w: bit depth %d, want %d", ErrRejectedSkin, bitDepth, allowedBitDepth)
	case interlace != allowedInterlace:
		return 0, 0, fmt.Errorf("%w: interlace method %d, want 0", ErrRejectedSkin, interlace)
	case compression != 0:
		return 0, 0, fmt.Errorf("%w: compression method %d, want 0", ErrRejectedSkin, compression)
	case filter != 0:
		return 0, 0, fmt.Errorf("%w: filter method %d, want 0", ErrRejectedSkin, filter)
	}
	switch colorType {
	case colorTypeGray, colorTypeRGB, colorTypePaletted, colorTypeRGBAlpha:
	default:
		return 0, 0, fmt.Errorf("%w: colour type %d", ErrRejectedSkin, colorType)
	}

	return int(dw), int(dh), nil
}

// desaturate applies the measured 12% Rec.601 desaturation in place:
//
//	Y  = (299R + 587G + 114B + 500) / 1000
//	C' = (88C + 12Y + 50) / 100          for each of R, G, B
//
// Integer arithmetic only; alpha is untouched. Measured error over 11 probe
// colours is 0, and greys are fixed points (R=G=B implies Y=R implies C'=C),
// which is why early all-grey probes could not see this step at all.
func desaturate(px *image.NRGBA) {
	b := px.Bounds()
	rowLen := b.Dx() * 4
	base := px.PixOffset(b.Min.X, b.Min.Y)
	for y := 0; y < b.Dy(); y++ {
		row := px.Pix[base+y*px.Stride : base+y*px.Stride+rowLen]
		for i := 0; i+3 < len(row); i += 4 {
			r := uint32(row[i+0])
			g := uint32(row[i+1])
			bl := uint32(row[i+2])
			luma := (299*r + 587*g + 114*bl + 500) / 1000
			row[i+0] = desaturatedChannel(r, luma)
			row[i+1] = desaturatedChannel(g, luma)
			row[i+2] = desaturatedChannel(bl, luma)
			// row[i+3] (alpha) deliberately untouched.
		}
	}
}

// desaturatedChannel blends one channel back toward the pixel's luma by 12%.
func desaturatedChannel(c, luma uint32) uint8 {
	// Max is (88*255 + 12*255 + 50) / 100 = 255, so no clamping is needed.
	return uint8((88*c + 12*luma + 50) / 100)
}

// Downscale returns the 64x64 working copy of px.
//
// DecodeSkin already applies this to 128x128 uploads, so most callers never
// need it. It is exported for tests and for callers that obtained pixels some
// other way. The 128x128 case is nearest-neighbour decimation - take every
// other pixel starting at (0,0) - and explicitly NOT a 2x2 box average. The
// upstream service was probed with a checkerboard and returned only the pure
// extreme values; averaging would have produced mid-grey. A 64x64 argument is
// returned unchanged so callers can call this unconditionally.
//
// The result of the 128x128 case is a fresh allocation owned by the caller.
func Downscale(px *image.NRGBA) *image.NRGBA {
	if px == nil {
		return nil
	}
	b := px.Bounds()
	if b.Dx() == skinEdgeSmall && b.Dy() == skinEdgeSmall {
		return px
	}
	if b.Dx() != skinEdgeLarge || b.Dy() != skinEdgeLarge {
		return px // not a geometry we rescale; callers validate dimensions first
	}
	return decimate(px)
}

// decimate copies every other pixel of a 128x128 buffer, starting at its
// origin, into a fresh 64x64 pooled buffer and returns it.
func decimate(px *image.NRGBA) *image.NRGBA {
	out := takeBuffer(skinEdge, skinEdge)
	srcBase := px.PixOffset(px.Bounds().Min.X, px.Bounds().Min.Y)
	for y := 0; y < skinEdge; y++ {
		start := srcBase + y*2*px.Stride
		srcRow := px.Pix[start : start+skinEdge*2*4]
		dstRow := out.Pix[y*out.Stride : y*out.Stride+skinEdge*4]
		for x := 0; x < skinEdge; x++ {
			si, di := x*8, x*4
			dstRow[di+0] = srcRow[si+0]
			dstRow[di+1] = srcRow[si+1]
			dstRow[di+2] = srcRow[si+2]
			dstRow[di+3] = srcRow[si+3]
		}
	}
	return out
}

// The Model type, ModelWide and ModelSlim are declared in parts.go, which owns
// the UV layout they select. This file only produces a Model; it deliberately
// does not redeclare it (two declarations of one name cannot coexist in a
// package, and the layout owner's definition is the one the compositor uses).
//
// ModelName bridges that type to the wire form. The upstream JSON emits
// detectedModel as the lowercase string "wide" or "slim" (the web UI's
// <option value="wide">/<option value="slim">), so anything other than slim
// reports as wide - which is also the documented zero-value behaviour of
// Parts.
func ModelName(m Model) string {
	if m == ModelSlim {
		return "slim"
	}
	return "wide"
}

// slimProbeRects are the four texture regions only a slim skin leaves
// transparent, per the skinview-utils heuristic: the outer columns of both
// arms. They are in 64x64 skin coordinates; a 128x128 skin must be decimated
// first (which keeps the same coordinates).
//
// Each rect is (x, y, w, h) written as an image.Rectangle.
var slimProbeRects = [4]image.Rectangle{
	image.Rect(50, 16, 50+2, 16+4),
	image.Rect(54, 20, 54+2, 20+12),
	image.Rect(42, 48, 42+2, 48+4),
	image.Rect(46, 52, 46+2, 52+12),
}

// DetectModel guesses whether px was authored for the slim or the wide model.
//
// APPROXIMATION, by design: this is the four-region alpha test from
// skinview-utils - if any pixel in any of the four slim-only regions has
// alpha < 255 the skin is slim, and if all four regions are entirely black or
// entirely white (the opaque filler some editors leave there) it is slim too;
// otherwise it is wide.
//
// The upstream service's thresholds do not exactly match skinview-utils: it
// still answered "wide" for a skin whose four regions were all cleared, so
// parity on crafted inputs is not guaranteed. Real skins test correct
// (Alex -> slim, Steve -> wide) and this must be documented as approximate.
//
// px is expected to be 64x64 (pass the result of Downscale). Regions falling
// outside the image count as "not slim", so a truncated image cannot panic.
func DetectModel(px *image.NRGBA) Model {
	if px == nil {
		return ModelWide
	}
	b := px.Bounds()

	transparent := false
	allBlackOrWhite := true

	for _, rect := range slimProbeRects {
		r := rect.Intersect(b)
		if r.Empty() {
			// Missing data cannot prove slimness; treat as ordinary pixels.
			allBlackOrWhite = false
			continue
		}
		black, white := true, true
		for y := r.Min.Y; y < r.Max.Y; y++ {
			row := px.Pix[(y-b.Min.Y)*px.Stride:]
			for x := r.Min.X; x < r.Max.X; x++ {
				i := (x - b.Min.X) * 4
				rr, gg, bb, aa := row[i], row[i+1], row[i+2], row[i+3]
				if aa < 0xff {
					transparent = true
				}
				if rr != 0 || gg != 0 || bb != 0 {
					black = false
				}
				if rr != 0xff || gg != 0xff || bb != 0xff {
					white = false
				}
			}
		}
		if !black && !white {
			allBlackOrWhite = false
		}
	}

	if transparent || allBlackOrWhite {
		return ModelSlim
	}
	return ModelWide
}

// Buffer pooling: one free list per accepted edge length, so a buffer handed
// out is always exactly the geometry requested and anchored at the origin.
// Buffers are cleared on the way out, so a caller that never calls Release
// leaks an allocation instead of seeing the previous request's pixels.
//
// The container is a mutex-guarded free list rather than a sync.Pool because
// sync.Pool cannot detect a pointer being Put twice: a double Release used to
// put one *image.NRGBA in twice, and two later Get calls then handed the SAME
// buffer to two concurrent requests, which each cleared and rewrote the
// other's pixels. A set of the idle pointers makes Release idempotent, so a
// second call is genuinely a no-op and an alias can never be handed out.
var (
	free64  = newBufferPool(skinEdgeSmall)
	free128 = newBufferPool(skinEdgeLarge)
)

// poolByteBudget bounds the idle bytes one free list keeps. Buffers that are
// checked out are not counted; they are live working sets, not cache. This is
// the same order as the sync.Pool high-water mark the service had before, and
// it is what stops an idle server from pinning every buffer it ever allocated.
const poolByteBudget = 1 << 20

func newSkinBuffer(edge int) *image.NRGBA {
	return image.NewNRGBA(image.Rect(0, 0, edge, edge))
}

// bufferPool is a bounded, double-Put-safe free list for one edge length.
type bufferPool struct {
	edge    int
	maxIdle int
	mu      sync.Mutex
	idle    []*image.NRGBA
	inIdle  map[*image.NRGBA]struct{}
}

func newBufferPool(edge int) *bufferPool {
	per := edge * edge * 4
	return &bufferPool{
		edge:    edge,
		maxIdle: poolByteBudget / per,
		inIdle:  make(map[*image.NRGBA]struct{}),
	}
}

// get pops one idle buffer, or allocates a fresh one. The returned buffer is
// guaranteed not to be in any other caller's hands and to start at (0,0).
func (p *bufferPool) get() *image.NRGBA {
	p.mu.Lock()
	if n := len(p.idle); n > 0 {
		img := p.idle[n-1]
		p.idle = p.idle[:n-1]
		delete(p.inIdle, img)
		p.mu.Unlock()
		clear(img.Pix)
		return img
	}
	p.mu.Unlock()
	return newSkinBuffer(p.edge)
}

// put returns a buffer to the free list. Putting a buffer that is already
// idle, or a buffer of the wrong geometry or a non-origin one, changes
// nothing: Release is idempotent by construction rather than by promise.
func (p *bufferPool) put(img *image.NRGBA) {
	if img == nil {
		return
	}
	b := img.Bounds()
	if b.Min != (image.Point{}) || b.Dx() != p.edge || b.Dy() != p.edge ||
		len(img.Pix) != p.edge*p.edge*4 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, already := p.inIdle[img]; already {
		return
	}
	if len(p.idle) >= p.maxIdle {
		return
	}
	p.idle = append(p.idle, img)
	p.inIdle[img] = struct{}{}
}

// takeBuffer returns a cleared NRGBA of the requested size from the pool. Any
// other geometry (unreachable from DecodeSkin, which validates first) falls
// back to a plain allocation.
func takeBuffer(w, h int) *image.NRGBA {
	switch {
	case w == skinEdgeSmall && h == skinEdgeSmall:
		return free64.get()
	case w == skinEdgeLarge && h == skinEdgeLarge:
		return free128.get()
	default:
		return image.NewNRGBA(image.Rect(0, 0, w, h))
	}
}

// Release returns a buffer obtained from DecodeSkin to the pool. It is
// optional: skipping it costs an allocation on the next request, never
// correctness.
//
// Releasing the same buffer twice with no takeBuffer in between is harmless:
// the free list tracks which pointers are already idle, so the second call is
// dropped rather than inserting a duplicate. That exact pattern used to make
// two later takeBuffer calls hand the SAME *image.NRGBA to two live callers,
// which each cleared and rewrote the other's pixels.
//
// This is NOT a general double-Release guarantee. A second Release that lands
// after the buffer has already been handed to someone else cannot be told apart
// from that new owner's own Release - the API returns a bare *image.NRGBA, which
// carries no generation counter - so it would evict a live buffer. That remains
// a use-after-release bug, as with any pool; the contract is still one Release
// per buffer that a caller is done with.
//
// Releasing nil, a foreign geometry, or a sub-image (Bounds().Min != (0,0)) is
// a no-op: such a buffer is not origin-anchored, so putting it in a pool would
// hand a later request a surprising Bounds().
func Release(px *image.NRGBA) {
	if px == nil {
		return
	}
	b := px.Bounds()
	if len(px.Pix) != b.Dx()*b.Dy()*4 {
		return
	}
	switch {
	case b.Dx() == skinEdgeSmall && b.Dy() == skinEdgeSmall:
		free64.put(px)
	case b.Dx() == skinEdgeLarge && b.Dy() == skinEdgeLarge:
		free128.put(px)
	}
}
