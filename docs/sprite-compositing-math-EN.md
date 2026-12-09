[简体中文](sprite-compositing-math.md) | English

# 2D sprite compositing math (measured)

> Written: 2026-11-28
> Framing: treats "skin texture → 24×33 sprite" as a 2D sampling problem (not a 3D renderer)
> Method: black-box differential probing of `https://sss.1m3.jp/api/convert` (synthetic skins, per-face tagging, bit-plane decoding)
> Every number here is measured, not inferred. The probe tool ships with the repository (tools/probe); captures land outside version control, and the AO tiers can be regenerated with `go run ./tools/probe ao`.

---

## 0. One-line conclusion

**This is a fixed orthographic compositor with "big-head chibi" proportions — not a 1:1 pixel copy, and not a shallow isometric view.**

- Each box draws only **two faces: the front plus one visible side** (4 of its 6 faces are never visible);
- The head is magnified **2.0×**; torso/limbs are compressed to **1.25× (horizontal) / 0.833× (vertical)**; side depth is **0.75×**;
- Everything is **nearest-neighbour** sampling, no anti-aliasing (measured: a 1px black-and-white stripe pattern in the source still comes out as pure 0/255, intermediate values always 0);
- Three post-processing passes: **12% desaturation** → **per-face lightness multiplier (shading)** → **8-neighbour outline**.

So the implementation is "one rectangle table + a nearest-neighbour blit loop + three per-pixel post-processing passes"; it needs no normals and no z-buffer.

---

## 1. Camera and visible faces

The side view is fixed at front-right. **`view=left` is not a mirrored finished image (re-checked and corrected 2026-11-28)**: with head.right (UV 0,8) painted green and head.left (UV 16,8) painted yellow, measurement showed — `view=right` outputs green in the left column (the right face), while `view=left` outputs grey in the left column (front) and yellow in the right column (the left face). That is, the camera moves to the other side and **samples the other side texture**. Skins that are left/right asymmetric must go through "sample the other side"; flipping the whole image horizontally gives the wrong result. The earlier document's wording, "view=left is a horizontal mirror of the finished image", is void.

Faces visible in the standing pose (the other 26 faces never appear):

| Part | Visible face | Source UV rect (x,y,w,h) | Target rect | Sample rate horizontal × vertical |
|------|--------|----------------------|----------|----------------|
| head | front | (8,8,8,8)   | x6..21, y0..15  | **2.00× × 2.00×** |
| head | right | (0,8,8,8)   | x0..5,  y0..15  | 0.75× × 2.00× |
| body | front | (20,20,8,12)| x8..17, y16..25 | 1.25× × 0.833× |
| body | right | (16,20,4,12)| x8..8,  y17..25 | 0.25× × 0.75× |
| right arm | front | (44,20,4,12) | x4..7, y16..25 | 1.00× × 0.833× |
| right arm | right | (40,20,4,12) | x1..3, y16..25 | 0.75× × 0.833× |
| left arm | front | (36,52,4,12) | x18..21, y16..25 | 1.00× × 0.833× |
| right leg | front | (4,20,4,12)  | x8..12, y26..31 | 1.25× × 0.50× |
| right leg | right | (0,20,4,12)  | x4..7,  y26..31 | 1.00× × 0.50× |
| left leg | front | (20,52,4,12) | x13..17, y26..31 | 1.25× × 0.50× |

**Key corollary**: head 8 texture pixels → 16 output pixels, torso 8 → 10, legs 12 → 6.
So the canvas being 22 wide is not caused by 3D side faces; it falls out naturally from the chibi proportion of "16px head + the body's centre axis".

### 1.0 The sampling index table cannot be derived from a formula (re-checked and corrected 2026-11-28)

The `floor((d+0.5)*S/D)` written in the earlier document does **not** match measurement. After painting each source row with a different grey level, `rLeg.front` (4×12 → 5×6) measured as follows:
target rows y26..31 sample source grey levels **20/40/140/140/200/240**, i.e. source rows **0,1,6,6,9,11**;
the formula gives 1,3,5,7,9,11. The two differ. Therefore:

- **Do not** generate tables with `floor((d+0.5)*S/D)` and treat that as a correct implementation;
- every face with a non-integer ratio must be **calibrated face by face** (paint grey levels → read back → invert for the indices), or inverted directly from a golden fixture;
- the rule that sampling is one point sample at each target pixel's centre with no anti-aliasing still holds (the stripe test outputs pure 0/255).

### 1.1 Draw order (painter's algorithm)

Back to front: **left leg → left arm → torso → right leg → right arm → head**.
Measured evidence: when left-arm front at x18..21 is squeezed by the right edge of right-arm front, the left arm yields; the head always covers the top of the torso
(in the `both-up` pose, torso front from y16 upward is completely buried by the head at y0..15). Within one part **front is drawn after right**
(body.right is left with only the single column x8, the rest covered by body.front).

---

## 2. Canvas size formulas (measured, not inferred)

| pose | hatLayer | outline=0 | outline=1 | outline=2 |
|------|----------|-----------|-----------|-----------|
| standing | off/flat | **22×32** | 24×34 | 26×36 |
| standing | **outer, and the head overlay has content** | **24×33** | 26×35 | **28×37** |
| standing | outer, head overlay fully transparent | **22×32** (exactly equivalent to off) | 24×34 | 26×36 |
| both-up / one-up | off/flat/outer | 28×32 | — | 32×36 |
| both-legs-up | off/flat/outer | 28×30 | — | 32×34 |
| crouching | off/flat/outer | 28×28 | — | 32×32 |
| head-only | off/flat/outer | 22×16 | 24×18 | 26×20 |

- **`outer` is conditional** (re-checked and corrected 2026-11-28): the canvas is 24×33 only when `hatLayer=outer` **and** the head overlay region contains pixels with alpha>0.
  A skin whose head overlay is fully transparent (as many real skins are) outputs 22×32 with outer, and that output is **byte-for-byte identical** to off/flat.
  The implementation must inspect the overlay pixels, not just look at the `hatLayer` flag.
- **Each outline level adds 1px on each of the four sides** → `W+2n, H+2n`. That is where 24×33 → 28×37 (+4 / +4) comes from;
  it is not "+2px per side".
- Under standing, `hatLayer=outer` is **+2 wide / +1 tall** relative to `off/flat` (24×33 vs 22×32).
- Except for both-* / crouching, the canvas has a **constant 4px margin on the right** (measured padding R=4); head-only has no margin.
  This shows the canvas is a fixed frame reserved for «maximum possible width = both arms raised», not a crop of the content.
- **Measured size corrections**: `both-up` is 28×32 (not the old document's guesses other than 28×32), `one-up` is also 28×32,
  `head-only` is **22×16**, `both-legs-up` 28×30, `crouching` 28×28.

---

## 3. Deformation in the six poses (measured target rects, part by part)

`standing` (baseline, see the table above)
```
head   x0..21  y0..15      rArm x1..7  y16..25   body x8..17 y16..25
lArm   x18..21 y16..25     rLeg x4..12 y26..31   lLeg x13..17 y26..31
```
`both-up` (both arms raised: the arms **translate only, they do not rotate**; the whole moves up 4px and spreads 1px outward)
```
rArm x2..13 y16..21 (height 6, i.e. 12×0.5)   lArm x18..23 y16..21
body x4..17 y16..25 (front: only 8px of height visible)
```
`both-legs-up` (both legs raised: the legs lie horizontally, exposing the **top faces**)
```
rLeg x2..12 y24..29 (width 6, height 6)  lLeg x13..23 y24..29
body x4..17 y16..23 (8 shorter)     rArm/lArm top faces appear
```
`one-up` (**only the left arm** is raised)
```
rArm x1..7 y16..25 (unchanged)  lArm x18..23 y16..21 (raised)
body x8..17 y16..25 (unchanged)
```
`crouching` (torso squashed by 8px, legs laid horizontally)
```
body x8..17 y16..23   rLeg x2..12 y24..27 (width 11, height 4)  lLeg x13..21 y20..27
```
`head-only`: only the head's two faces; the canvas is 22×16.

**Note**: `both-up` / `both-legs-up` / `one-up` all make the canvas 28 wide, but the content is only 24 wide — those 4px are the fixed margin.
A pose is not "rotating bones"; it is **an independent dx/dy per part, plus an optional switch of which faces are visible** — pure table lookup.

---

## 4. Outline algorithm — exact parameters

- **8-neighbour (Chebyshev) dilation**: measured, a single source pixel (1 2×2 output block) becomes a 4×4 square at outline=1
  and a 6×6 square at outline=2 — 4-neighbour dilation would give a cross/diamond, and the result is a square ⇒ 8-neighbour.
- **Only the outer silhouette is outlined, not the internal seams between parts** (measured: with the head front's left and right halves
  in different colours, at outline=1 there is no outline pixel at all between x12/x13).
- **The colour defaults to `rgb(18,17,20)` and can be overridden with `outlineColor`** (default re-checked 2026-11-28: decoding measured 18,17,20; the old document's 18,17,17 was a typo in the blue channel, off by 3; it is not black `0,0,0`, and neighbourhood colours are not sampled). `outlineColor` takes `"#rrggbb"` (either case) and alpha is always 255; omitting it keeps the measured default.
- The outline sits **above the background and below the character** (outline pixels have alpha=255 and do not overlap the character).
- Threshold: alpha > 0 counts as solid (measured: even a 1px semi-transparent pixel is outlined).

---

## 5. Colour transform (the easiest step to miss)

Every pixel passes through **12% desaturation** before entering compositing:

```
Y  = 0.299R + 0.587G + 0.114B        // Rec.601 luma
R' = round(0.88*R + 0.12*Y)
G' = round(0.88*G + 0.12*Y)
B' = round(0.88*B + 0.12*Y)
```

Across the 11 measured colours the **error is 0 in every case** (including pure red/green/blue/yellow/magenta/cyan, orange, purple, and three intermediate colours).
Greys are inherently unchanged (when R=G=B, Y=R ⇒ R'=R), which is why testing only greys early on failed to reveal this step.

---

## 6. shading / shadow = per-face lightness multiplier (not a global darkening)

The `shading 0..100` slider means **ambient occlusion strength**, and it acts only on **side faces**:

| Face | Multiplier (shading=100) | Note |
|----|--------------------|------|
| all `front` faces | **1.000** | completely unaffected |
| `head.right` / `body.right` / `rArm.right` / `rLeg.right` | **0.780** | uniform |
| `lLeg.front` / `lLeg.left` | **0.922** | the left leg is on the right side and is occluded by the torso ⇒ darkened further |
| `head.top` / `body.top` (visible in both-legs-up) | 0.780 | same as the side faces |

Intermediate levels are linear: `mult(s) = 1 - 0.0022 * s`
Measured s=0→1.00, 25→0.95, 50→0.89, 75→0.84, 100→0.78 (measured on 255 grey: 255/242/227/214/199, linear error ≤1).

**Implementation cost**: one 12-entry "face → multiplier" lookup table, one integer multiply + shift per pixel. No normals needed.

---

## 7. Model detection, input validation, what the server ignores

- **Only 64×64 and 128×128 are accepted**. 64×32 legacy is **rejected** (HTTP 400, error text
  `64×64または128×128のスキンに対応しています。`). 32×32 and 128×64 are rejected as well.
- 128×128 is downsampled by 2× and then goes through the same set of 64×64 tables (measured: the output is equivalent to 64×64).
- `auto` detection: the standard heuristic (alpha in column x=54) **did not reproduce** in this project's probes — I cleared column x=54 and it still returned wide.
  Measured: **fully transparent skin → slim**; everything else in this probe batch was wide without exception. **Recommend marking this as not fully reverse-engineered**;
  implement it as "alpha in column x=54 > threshold → wide, otherwise slim, fully transparent → slim" and note that in the documentation.
- **`background.mode` (circle/solid/transparent) and `background.color` are completely ignored by the server**:
  the base64 returned by all three modes has an **identical SHA**. The background, the 800×800 preview, and the 792/660 scaling
  inside `i()` are all done in the browser's Canvas (the `_()` and `i()` functions in the source `SkinSpriteStudio-9K_nGsze.js`).
  If a self-hosted implementation is to reproduce the UI, **the background must be drawn on the front end**; the server only needs to return a transparent PNG.

---

## 8. The real semantics of the three `hatLayer` modes

| Value | Behaviour | Canvas |
|----|------|------|
| `off` | the head's second layer is not drawn at all | 22×32 |
| `flat` | the head's second layer **covers the base at the same size** (no thickening) | 22×32 |
| `outer` | the head's second layer **expands 1px outward** (on each side), and the whole body moves down 1px | **24×33** |

Measured: outer head = the inner head rect with +1px on each of its four sides (the overlay's 24×18 covers the base's 22×16 area),
and the body's y goes from 16..31 to 18..32.

**Important**: `hatLayer` controls only the **head's** second layer. The second layer of the torso/arms/legs (jacket, sleeves, trousers)
is **always drawn**, independent of `hatLayer` (measured: in the jacket_off case the torso's second layer appears as usual).

---

## 9. Implementation skeleton (Go, stdlib only)

```go
type Face struct {
    SrcX, SrcY, SrcW, SrcH int  // skin UV
    DstX, DstY, DstW, DstH int  // canvas rect
    AO   uint8                  // lightness multiplier (0..255), front=255
    Layer uint8                 // 0=base, 1=overlay
}
// one []Face per (pose, model), already ordered by the painter's algorithm
```

### 9.1 Sampling rule: sample at the target pixel's centre (not a forward blit)

Measurement (lighting up one source row at a time and observing which target row lit up) proves it is **one nearest-neighbour point sample per target pixel**,
not "stretch the source rect to fill the target rect". This decides how the integer arithmetic must be written to be pixel-exact:

- `head.front` 8→16 (integer 2×): `srcRow 0 → dst[0,1], 1→[2,3], ... , 7→[14,15]` — clean.
- `body.front` 12→10, `rLeg.front` 12→6 (non-integer ratio): the **mapping is irregular**; some source rows hit 2 target rows,
  and some source rows **are not sampled even once** (for example rLeg.front's srcRow 2,3,4,5,7,8,10 never appear).
  This is exactly the inevitable result of "target centre `floor((d+0.5)*S/D)`" at a non-integer ratio, not a bug.

Conclusion: **do not write it as a forward `dst = src * scale` loop**; write it as
```go
for dy := 0; dy < DstH; dy++ {
    sy := SrcY + int(floor((float64(dy)+0.5)*float64(SrcH)/float64(DstH)))
    ...
}
```
or precompute a `[]int` source index table for each face (closer to the "zero floating point" goal, and easier to align with golden tests).

Main loop (per Face):

```go
for dy := 0; dy < f.DstH; dy++ {
    sy := f.SrcY + f.rowMap[dy]              // precomputed source index table, integers
    for dx := 0; dx < f.DstW; dx++ {
        sx := f.SrcX + f.colMap[dx]
        s  := src.At(sx, sy)                  // already 12% desaturated
        if s.A == 0 { continue }               // skip if the overlay is transparent
        d := dst.At(f.DstX+dx, f.DstY+dy)
        blendOver(d, s, f.AO)                  // AO is an integer multiply + shift
    }
}
```

Post-processing order (measured):
1. composite all base faces (including the 12% desaturation)
2. composite the overlay faces (same as above)
3. **outline**: 8-neighbour dilate the composited alpha n times, writing `outlineColor` (default `rgb(18,17,20)`)
4. expand the canvas: `+2n` width and height, with all content offset by `(n,n)`

**Performance scale**: 22×32 = 704 pixels, 10 faces, about 7000 pixel writes per request + one 64×64 PNG decode
+ one ~700-pixel PNG encode. On this CPU that should be **tens of microseconds**, so even with no caching it comfortably exceeds 10k rps.

---

## 10. Known gaps when compared with the original site

| Item | Status |
|----|------|
| Visible faces / target rects / sample rates | **fully measured** |
| Full canvas-size matrix | **fully measured** |
| Outline algorithm and colour | **fully measured** |
| 12% desaturation | **fully measured (error 0)** |
| shading curve and per-face multipliers | **fully measured (linear)** |
| Background / preview | **confirmed to be client-side**; the server can ignore it |
| `auto`'s slim decision | **partial**: fully transparent → slim is confirmed, the column heuristic did not reproduce |
| The `right` faces of the left arm / left leg | not visible when standing; under `crouching` `lLeg.right` is visible (measured x13..16, y20..27) |
| The **exact** per-face dx/dy of each pose | measured at part level; the face level needs pixel-by-pixel alignment against golden fixtures during implementation |
| The per-pixel index tables for non-integer-ratio faces | the sampling rule is confirmed as "nearest neighbour to the target centre", but the row-by-row indices for 12→10 / 12→6 must be generated by formula during implementation and checked against fixtures |
