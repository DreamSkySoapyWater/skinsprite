package skin

import "image"

// Silhouette outline colour, measured from the reference service as
// rgb(18,17,20) at alpha 255 (docs/sprite-compositing-math.md §4; the older
// "18,17,17" note was a typo in the blue channel). This is the DEFAULT only:
// callers that need another colour use AddOutlineColor.
const (
	outlineRed   uint8 = 18
	outlineGreen uint8 = 17
	outlineBlue  uint8 = 20
	outlineAlpha uint8 = 255
)

// AddOutline draws a silhouette outline of thickness n around src in the
// measured default colour rgb(18,17,20) at alpha 255. It is exactly
// AddOutlineColor(src, n, outlineRed, outlineGreen, outlineBlue); the algorithm
// and every other guarantee are documented there.
func AddOutline(src *image.NRGBA, n int) *image.NRGBA {
	return AddOutlineColor(src, n, outlineRed, outlineGreen, outlineBlue)
}

// AddOutlineColor draws a silhouette outline of thickness n around src in the
// colour (r, g, b) and returns the result on a new canvas that is 2n pixels
// wider and 2n pixels taller, with src copied in at offset (n, n).
//
// The outline is an n-iteration 8-connected (Chebyshev) dilation of src's alpha
// mask, painted at alpha 255. r, g and b replace the measured default
// rgb(18,17,20) channel for channel; the alpha of every outline pixel is always
// 255, whatever the source. Only the alpha mask is dilated, so adjacent body
// parts that touch merge into one solid region and their shared seam is never
// outlined; interior colour boundaries are likewise untouched. "Solid" means
// alpha > 0, matching the measured threshold, so a nearly transparent pixel is
// treated as solid and is never repainted.
//
// Outline pixels never overwrite a pixel of src: the outline is conceptually
// drawn beneath the character, so every pixel with non-zero source alpha keeps
// its exact RGBA. Transparent source pixels that fall inside the n-pixel
// dilation band do get the outline colour.
//
// The larger canvas is allocated before anything is dilated. Dilating in place
// clips the dilation at the image edge and cannot reproduce the measured +2n
// growth (24×33 -> 28×37 at n=2, docs/sprite-compositing-math.md §2).
//
// n is the number of dilation iterations: n <= 0 returns a plain copy of src.
// A nil or empty src yields a fully transparent 2n×2n image rather than a panic.
//
// The dilation is computed as two separable 1-D max passes (horizontal, then
// vertical) instead of a 2-D scan. That is exact rather than an approximation:
// the 8-connected (box) structuring element is the Minkowski sum of a
// horizontal and a vertical segment, so n iterations equal one pass with radius
// n per axis, and max filters compose. Output is byte-identical to the naive
// 2-D implementation (outlineRef in outline_test.go); on a 28x37 mask at n=2
// the dilation core measures ~17.9 us versus ~96.8 us naive, i.e. about a
// fifth of the cost.
func AddOutlineColor(src *image.NRGBA, n int, r, g, b uint8) *image.NRGBA {
	if n < 0 {
		n = 0
	}
	w, h := 0, 0
	if src != nil {
		if b := src.Bounds(); !b.Empty() {
			w, h = b.Dx(), b.Dy()
		}
	}

	dst := image.NewNRGBA(image.Rect(0, 0, w+2*n, h+2*n))
	if w == 0 || h == 0 {
		return dst
	}

	// Draw src at (n, n). This is also the whole of the n == 0 case: the mask
	// below can never paint over a non-transparent pixel, so the result is an
	// exact copy.
	outlineBlit(dst, src, n)
	if n == 0 {
		return dst
	}

	cw, ch := dst.Rect.Dx(), dst.Rect.Dy()

	// Alpha mask over the whole canvas, at offset (n, n). The canvas has
	// exactly n pixels of padding on each side, so an n-step dilation of the
	// mask cannot reach past the edge and nothing is clipped.
	mask := make([]uint8, cw*ch)
	for ry := 0; ry < h; ry++ {
		sp := src.Pix[ry*src.Stride:]
		row := mask[(ry+n)*cw+n:]
		for rx := 0; rx < w; rx++ {
			if sp[rx*4+3] != 0 {
				row[rx] = 1
			}
		}
	}

	// Two separable 1-D max passes: mask -> buf horizontally, buf -> mask
	// vertically. buf is the second of two mask-sized buffers, never a write
	// into the buffer being read, so no in-place dilation.
	buf := make([]uint8, len(mask))
	deque := make([]int, max(cw, ch)+1)
	for y := 0; y < ch; y++ {
		base := y * cw
		outlineMax1D(mask[base:base+cw], 1, buf[base:base+cw], 1, cw, n, deque)
	}
	for x := 0; x < cw; x++ {
		outlineMax1D(buf[x:], cw, mask[x:], cw, ch, n, deque)
	}

	// Paint the dilation band that src does not already cover.
	for y := 0; y < ch; y++ {
		mrow := mask[y*cw:]
		prow := dst.Pix[y*dst.Stride:]
		for x := 0; x < cw; x++ {
			if mrow[x] == 0 {
				continue
			}
			p := prow[x*4 : x*4+4 : x*4+4]
			if p[3] != 0 {
				continue // never overwrite a source pixel
			}
			p[0] = r
			p[1] = g
			p[2] = b
			p[3] = outlineAlpha
		}
	}
	return dst
}

// outlineBlit copies all of src into dst with its top-left corner at
// (off, off), row by row, so a sub-image (non-zero Bounds().Min, Stride wider
// than the row) is copied correctly.
func outlineBlit(dst, src *image.NRGBA, off int) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	for ry := 0; ry < h; ry++ {
		si := ry * src.Stride
		di := (ry+off)*dst.Stride + off*4
		copy(dst.Pix[di:di+w*4], src.Pix[si:si+w*4:si+w*4])
	}
}

// outlineMax1D writes the sliding-window maximum of count samples of src
// (sample i at src[i*srcStride]) into dst (sample i at dst[i*dstStride]). The
// window is the 2r+1 samples centred on each output, clamped at the ends, which
// is exactly r iterations of a 1-D max.
//
// A monotonic deque of indices keeps it O(count) time and O(r) space: indices
// leave the back when a sample at least as large arrives, and leave the front
// when they fall out of the window. deque must hold at least count entries.
func outlineMax1D(src []uint8, srcStride int, dst []uint8, dstStride, count, r int, deque []int) {
	if count <= 0 {
		return
	}
	if r <= 0 {
		for i := 0; i < count; i++ {
			dst[i*dstStride] = src[i*srcStride]
		}
		return
	}
	if r >= count {
		r = count - 1
	}
	head, tail := 0, 0
	// Pre-load samples [0, r-1] so that output 0 sees the window [0, r].
	for j := 0; j < r; j++ {
		v := src[j*srcStride]
		for tail > head && src[deque[tail-1]*srcStride] <= v {
			tail--
		}
		deque[tail] = j
		tail++
	}
	for i := 0; i < count; i++ {
		if j := i + r; j < count {
			v := src[j*srcStride]
			for tail > head && src[deque[tail-1]*srcStride] <= v {
				tail--
			}
			deque[tail] = j
			tail++
		}
		lo := i - r
		for head < tail && deque[head] < lo {
			head++
		}
		dst[i*dstStride] = src[deque[head]*srcStride]
	}
}
