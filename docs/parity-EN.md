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

### Sampling tables: derived from fixtures where possible, approximate elsewhere

The per-face source index tables are calibrated by reverse-engineering program-generated
fixtures, **not** produced by a formula such as `floor((d+0.5)*S/D)`. That formula was falsified:
`rLeg.front` (12→6) actually samples source rows `{0,1,6,6,9,11}`, while the formula yields
`{1,3,5,7,9,11}`. The source is the greyscale-gradient probe in
a per-face greyscale-gradient probe (greys are fixed points of the desaturation); the leg and
body-front row maps are independently cross-checked by
an independent overdraw probe, which uses a different method.

Calibrated faces (see `measuredTables` in `internal/skin/sampling.go`): head front/side, body front
rows / side, arm front/side rows, leg front/side. **Uncalibrated** faces - chiefly those that only
appear in other poses, and the destination columns that read two source columns at once and so
cannot be expressed as a 1-D table - still fall back to `GenerateIndexMap`. Those are
**approximate**, not parity.

### Non-standing poses: geometry exact, sampling still approximate

For all four non-standing poses the visible face set and the destination rectangle of every face are
measured from a per-face probe of the reference and written into `poseLayout`, pinned by
`TestRenderPoseFaceLayout` and `TestRenderPoseCanvasSizes`. The differences from standing are
structural, not translations:

| Pose | Canvas | How it differs from standing |
|------|--------|------------------------------|
| `both-up` | 28x32 | The near arm has **no front face** - it shows a side and a bottom face. The far arm shows a single left face, six columns wide. |
| `both-legs-up` | 28x30 | The legs lie flat: one shows its top face, the other its bottom. The torso compresses to eight rows. |
| `one-up` | 28x32 | Only the character's left arm rises, showing a left face; everything else matches standing. |
| `crouching` | 28x28 | The legs fold in **front of** the torso (paint order reverses), and the near leg compresses into two bottom rows plus a crease row. |

The ambient-occlusion tiers are measured the same way. Across all six poses only five values occur
(1000 / 980 / 920 / 780 / 740). The counter-intuitive one is a raised arm: its side face drops to 740
while the bottom face it exposes reads 980. That was measured, not inferred from a light direction.

**What is still approximate is the sampling index tables, not the geometry.** With a flat-colour probe
skin all five poses match pixel for pixel. With a textured skin the gap shows up:

| Pose | Flat probe | Textured skin |
|------|-----------|---------------|
| standing | 704/704 | about 80% |
| both-up | 896/896 | about 76% |
| both-legs-up | 840/840 | about 66% |
| one-up | 896/896 | about 82% |
| crouching | 784/784 | about 75% |

The cause: `measuredTables` in `sampling.go` covers the row axis and part of the column axis; the
rest falls back to `GenerateIndexMap`. The measured column maps are genuinely uneven (the torso front
8->10 is `[0,1,2,3,3,4,5,6,7,7]`, the left arm front is `[0,0,1,3]`), so the fallback samples the wrong
columns. The head side face is the worst case: the reference shifts it cyclically per row, which a
single column map cannot express.

Closing this needs more per-face gradient probes against the reference, which rate-limits hard (about
one request per 20 seconds). It is follow-up work, not a v1 promise.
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

Three fixes, each driven by a per-pixel AO capture of the reference
(.probe-dim2/ao.log, flat-white skin at shading=0 vs 100), not guessed:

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
