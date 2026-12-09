[简体中文](parity.md) | English

# Parity with upstream

> This document is kept in step with the implementation. It records only what is **already
> established** - no promises. v1 is implemented; `go build ./...`, `go vet ./...` and
> `go test ./... -count=1` all pass.

The black-box reference is `https://sss.1m3.jp/api/convert` (SkinSprite Studio, closed source).

## Deliberately out of scope for v1

### 64×32 legacy skins: not supported

v1 does **not** accept 64×32 (1.7 and earlier) skins. In testing the reference rejects that
size outright with HTTP 400 and the message `64×64または128×128のスキンに対応しています。`.
v1 matches it and accepts only **64×64** and **128×128**. Supporting legacy would mean
expanding the 12 regions into 64×64 by per-texel horizontal mirror copies and then running the
single modern path; that is an explicit superset extension requiring its own decision, not v1.

### `model=auto`: approximate

slim/wide auto-detection is an **approximation**:

- The rule is an alpha test over the slim-only empty regions
  (`(50,16,2,4)`, `(54,20,2,12)`, `(42,48,2,4)`, `(46,52,2,12)`) plus an
  all-transparent-means-slim fallback.
- It does **not** fully match upstream: with all four regions cleared, the reference still
  reported wide; its threshold behaviour is not fully reverse-engineered.
- For a deterministic result, pass `model=wide` or `model=slim` explicitly; do not rely on `auto`.

### Sampling tables: all six poses measured per-texel

Every per-face source index table for all six poses is decoded directly from a
**per-texel encoded probe** and recorded in `measuredTables` in
`internal/skin/sampling.go`, 28 entries in all. The criterion is oracle-free: render
our implementation on the same encoding skin, decode which source texel each output
pixel sampled, and compare against the capture.

| Pose | Agreement |
|------|-----------|
| standing | 646/646 (100.00%) |
| both-up | 624/624 (100.00%) |
| both-legs-up | 656/656 (100.00%) |
| one-up | 642/642 (100.00%) |
| crouching | 612/612 (100.00%) |
| head-only | 352/352 (100.00%) |

**That 100% is a SAMPLING guarantee, not a "byte-identical on any input" guarantee.** It
is measured at `shading=0`, `hatLayer=off`, `view=right`, `model=wide`, so it covers
neither the AO tiers, nor overlay compositing, nor `view=left`, nor the slim model. Each
of those has its own test.

#### Two earlier failures, both fixed

1. **The first capture was broken end to end.** It encoded source coordinates as
   `R = 8 + u*16`. A PNG channel is one byte, so `u >= 16` overflowed and wrapped:
   `u=20` wrote `R=328`, stored as 72, and decoded back as 4. Every table outside the
   head (the only block with `u,v < 16`) was aliased to `u mod 16`. Worse, the
   acceptance script of the time compared our output against that same broken capture,
   so both sides were wrong in exactly the same way and it reported a meaningless
   "94.9%". The encoding is now `R = 4u+2, G = 4v+2, B = 0`, still injective over all
   4096 texels after the reference's desaturation (nearest-neighbour margin 3.0).

2. **`transposed` was declared but never assigned.** A transposed face (lying legs,
   raised arms) has destination columns advancing along source ROWS, but the flag hung
   off `partGeom` and no pose ever set it, so every transposed table was silently dead.
   It is now set per FACE (`faceGeom.transposed`). One part can mix both: the near arm
   in both-up is a transposed side face (8x6) plus a non-transposed bottom face (4x6).

#### What a flat-colour probe cannot prove

**A flat-colour probe can prove which destination pixels are opaque, but not which
face was sampled.** A part has exactly one colour on a flat skin, so sampling its front
or its side is invisible. The per-texel encoded probe can tell, and it overturned three
earlier conclusions:

- **The far arm is four columns of FRONT face (x18..21), with no side face at all.**
  The old code, by analogy with the torso, gave it three front columns plus a one-column
  side sliver. All four columns actually sample `left_arm`'s front face at source
  columns `[0,0,1,3]`. The AO capture does read x18 as 780, but that is the front
  face's top-row tier, not a side face.
- **The torso's front face samples different columns on its top row** than on the rows
  below (`[0,0,1,1,2,2,5,5,6,6]` vs `[0,1,2,3,3,4,5,6,7,7]`). No single column map
  expresses that, so `SampleTable` carries `FirstRowCols`.
- **The crouching near leg is two horizontal transposed bands**, not the four arbitrary
  rectangles it was previously assembled from.

#### The tables are triple-checked

The encoded capture is not the only source. Two further, independent lines of evidence agree:

1. **A second full-frame encoded request** (same per-texel two-channel encoding, but one
   request covering the whole 64x64). Compared pixel by pixel against the first capture,
   all six poses agree exactly: 646/646, 624/624, 656/656, 642/642, 612/612, 352/352.
2. **Grey ladder probes.** Greys are fixed points of the desaturation, so decoding is
   unambiguous. One of them paints the head side as `16+u*32` and the front as a
   constant 200, so it DISCRIMINATES between the side and front faces rather than
   inferring from colour similarity. It gives the same source columns,
   `[1,2,3,5,6,7]`.

#### `view=left` is not yet verified

All six 100% captures are `view=right`. `view=left` switches the visible side face to
`FaceSideB` (`sideFaceFor`), and `measuredTables` contains only 2 `FaceSideB` entries -
both transposed faces of lying arms/legs, **none of them a standing-style side face**.
So a `view=left` side face still falls back to `GenerateIndexMap`.

This is not introduced by the recent changes, but it was not written down before.
Running our renderer with `-view left` on the encoding skin and comparing against the
`view=right` capture gives 0/636 - but that number only says **there is no `view=left`
capture to compare against**; it does not say `view=left` is wrong. Closing it needs a
separate `view=left` encoded capture.

#### One known upstream inconsistency (not our bug)

For the same pose and options, a **gradient-textured** skin makes the reference return
source columns `[1,2,3,4,5,6]` on the head side, differing from the `[1,2,3,5,6,7]`
that all three measurements above agree on; both requests reproduce. Until that is
explained, **textured byte-for-byte agreement is not an acceptance criterion**; the
encoding probe above is. This is recorded so it is not forgotten, not because it is
settled.

## Upstream behaviour we match (implemented in v1, each pinned by a test)

v1 implements and pins the following measured behaviours (test files in brackets):

- Only 64×64 / 128×128 accepted; 64×32 rejected
  (`TestDecodeSkinRejectsDecompressionBomb` in `internal/skin/decode_test.go`, plus
  `internal/httpapi/handler_test.go`).
- The server **ignores** the background (`circle` / `solid` / `transparent` return byte-identical
  PNGs); background and preview are drawn client-side on a canvas (the option-parsing tests in
  `internal/skin/render_test.go`).
- `background.mode="square"` is an invalid value and returns 400; the online enum is only
  `circle` / `solid` / `transparent` (`TestParseOptionsRejects`).
- `pose` enum: `standing` / `both-up` / `both-legs-up` / `one-up` / `crouching` / `head-only`.
  `both-arms-up` and `one-arm-up` return 400 (`TestParseOptionsRejects`).
- `view=left` is **not** a horizontal mirror of the finished sprite; it samples the opposite
  side texture (`TestRenderViewSamplesTheOppositeSide`, reproducing the upstream green/yellow probe).
- Canvas: `standing` is 22×32 by default; 24×33 only when `hatLayer=outer` **and** the head
  overlay has pixels with alpha>0 (`TestRenderStandingCanvasHatEmpty`,
  `TestRenderStandingCanvasHatOpaque`, `TestRenderPoseCanvasMatrix`).
- The `skin` part must carry an explicit `Content-Type: image/png`, otherwise 400.
  **This one is a deliberate deviation**: this implementation sniffs the bytes instead of reading
  the part's Content-Type (see the `readUpload` comment in `internal/httpapi/handler.go`), because
  Go's own `multipart.CreateFormFile` sends `application/octet-stream`. `DecodeSkin` validates the
  bytes strictly.
- The standing pose's per-face destination rectangles and sampling tables
  (`TestRenderStandingFaceRectsMatchCapture`, `TestBaseAndOverlayShareSamplingTables`).

## How differences are recorded

Every known difference should state: the symptom, a reproducible input (a program-generated
synthetic skin), expected output, actual output, and whether a fix is planned. Differences
without a fixture are not recorded.## Measured parity gap (2026-11-28)

Same synthetic skin, same options (model=auto pose=standing view=right hatLayer=outer
outline=0 shading=100), local service vs the reference, 22x32 = 704 pixels:

| Stage | identical | 1-2 | 3-8 | 9-32 | >32 |
|---|---|---|---|---|---|
| before | 488 (69.3%) | 159 | 30 | 0 | 27 |
| after | **704 (100.0%)** | 0 | 0 | 0 | **0** |

Three fixes, each driven by a per-pixel AO capture of the reference (flat-white
skin at shading=0 vs 100), not guessed. The evidence is regenerable with
`go run ./tools/probe ao` (24 rate-limited requests to the reference; the
sprite pairs in _captures/ divide pixel by pixel into the per-pixel tiers):

1. **First-row tier.** The row directly under the head (row 16 in standing) is
   darkened to the 0.780 band across its whole width, but it belongs to the torso
   and both arms only - the legs keep their own tier on their first row. The old
   code treated it as the first row of every front face and wrongly darkened the legs.
2. **Far arm side sliver.** The reference has a one-column 0.780 sliver at x=18,
   the mirror of the torso sliver at x=8. The old code drew no such column.
3. **Gain rounding.** The reference rounds half up, it does not truncate:
   255x0.920 gives 235 (truncation gives 234) and 255x0.780 gives 199 (truncation
   gives 198). This fix removed all 189 pixels that were off by 1-8 LSB.

On whether the box top face is sampled: it is not. A per-face probe that paints only
the up rectangle produces an empty bounding box for all twelve parts, and a greyscale
gradient probe at shading=0 shows row 16 reading row 0 of the FRONT rectangle. The
darkening is a different tier on the same row, not a different sampling source.

Reproduce: start the server, send the same skin and options to both the local
/api/convert and https://sss.1m3.jp/api/convert, decode both base64 PNGs and take the
per-pixel max channel delta. The reference requires all eight option fields to be
present - omitting background returns HTTP 400.

## Measured parity (2026-11-28)

Same synthetic skin, same options (model=auto pose=standing view=right hatLayer=outer
outline=0 shading=100), local service vs the reference, 22x32 = 704 pixels:

| Stage | identical | 1-2 | 3-8 | 9-32 | >32 |
|---|---|---|---|---|---|
| before | 488 (69.3%) | 159 | 30 | 0 | 27 |
| after | **704 (100.0%)** | 0 | 0 | 0 | **0** |

Three fixes, each driven by a per-pixel AO capture of the reference (a flat-white skin at
shading=0 vs 100), not guessed:

1. **First-row tier.** The row directly under the head (row 16 in standing) is darkened to
   the 0.780 band across its whole width, but it belongs to the torso and both arms only -
   the legs keep their own tier on their first row. The old code treated it as the first row
   of every front face and wrongly darkened the legs.
2. **Far arm side sliver.** The reference has a one-column 0.780 sliver at x=18, the mirror
   of the torso sliver at x=8. The old code drew no such column.
3. **Gain rounding.** The reference rounds half up rather than truncating: 255x0.920 gives
   235 (truncation gives 234) and 255x0.780 gives 199 (truncation gives 198). This fix
   removed all 189 pixels that were off by 1-8 LSB.

On whether the box top face is sampled: it is not. A per-face probe that paints only the up
rectangle produces an empty bounding box for all twelve parts, and a greyscale gradient probe
at shading=0 shows row 16 reading row 0 of the FRONT rectangle. The darkening is a different
tier on the same row, not a different sampling source.

Reproduce: start the server, send the same skin and options to both the local /api/convert and
the reference, decode both base64 PNGs and take the per-pixel max channel delta. The reference
requires all eight option fields to be present - omitting background returns HTTP 400.
