[简体中文](design-notes.md) | English

# Design notes and measured data

> This file records the constants measured during implementation and the pitfalls hit along the way.
> The numbers were all measured in real runs, not estimated.

## Verified hard facts (measured 2026-11-28)
> **2026-11-28 review correction**: the following three points were previously written wrong; they have now been overturned by retesting directly against the oracle, and this section is authoritative.
> 1. The canvas size is **not** determined by `hatLayer` alone; it also depends on **whether the head overlay has any opaque pixels** (see below).
> 2. `view=left` is **not** a horizontal mirror of the finished image; it **samples the other side texture** (see below).
> 3. The `auto` detection rule is confirmed to be "an alpha test over the four slim-only empty regions", but the server's threshold behaviour does not fully match the standard implementation (see below).

- Endpoint: `POST /api/convert`, `multipart/form-data`, fields `skin` (file) + `options` (JSON string).
  **The `skin` part must carry `Content-Type: image/png`**, otherwise the server reports `PNG形式のスキンを選んでください。`
  (Go's `CreateFormFile` only sends `application/octet-stream`, so you hit this pitfall; use `CreatePart` to set the header by hand.)
- Response: `{ok:true,value:{skin:{width,height,detectedModel},character:{width,height,base64}}}`; on error `{ok:false,error:"日文"}` with HTTP 400.
- **Only 64×64 and 128×128 are accepted**; 64×32 legacy is rejected (message `64×64または128×128のスキンに対応しています。`). 128×128 measured working.
- **Canvas rule (corrected)**: under `standing` the base is 22×32; it is 24×33 only when `hatLayer=outer` **and the head overlay has pixels with alpha>0**.
  When the head overlay is fully transparent, `outer` and `off`/`flat` produce **exactly equivalent** output (22×32). Each outline level adds +1px on all four sides.
  - Measured matrix (standing): off/flat/outer-empty = 22×32; outer-with-hat = 24×33; outer-empty+outline2 = 26×36; outer-with-hat+outline2 = 28×37.
  - Other poses (outline=0, hat empty/full same size): both-up 28×32, both-legs-up 28×30, one-up 28×32, crouching 28×28, head-only 22×16.
    Note `head-only` measures 22×16 (not 24×17).
- **The server ignores the background**: transparent / circle / solid return **byte-identical** PNGs (retested with sha256).
  `background.mode="square"` is an **invalid value** and returns `変換設定が正しくありません。` — the online enum is only circle/solid/transparent.
- **Online pose enum**: standing / both-up / both-legs-up / one-up / crouching / head-only.
  `both-arms-up` and `one-arm-up` return `変換設定が正しくありません。` (HTTP 400).
- The head is scaled 2× (big-head chibi), the torso/limbs about 1.25×, the side depth about 0.75× — it is not 1 texture pixel = 1 output pixel.
- **`view=left` semantics (corrected)**: it is not a mirror of the finished image. Measured, with head.right (UV 0,8) painted green and head.left (UV 16,8) painted yellow:
  with `view=right` the output's left column is green (the right face); with `view=left` the output's left column is grey (front) and the right column is yellow (the left face).
  That is, the camera moves to the other side and **samples the other side texture**. For any skin with an asymmetric left/right side texture, mirror compositing gives the wrong result.
- **`auto` detection**: confirmed to be an alpha test over the four slim-only empty regions, but **the server's threshold does not fully match skinview-utils**
  (after clearing all four empty regions it still returned wide). Measured on real skins: Alex→slim, Steve→wide, direction correct.
  Conclusion: implement per skinview-utils' four-region rule + all-transparent→slim fallback, and note in the README that auto is an approximation.

## 2D compositing math (measured 2026-11-28; details in [sprite-compositing-math.md](sprite-compositing-math.md))
> **Review correction**: the sampling formula `floor((d+0.5)*S/D)` does not match measurement; see "Known errors" below.
- **Each box draws only two faces, "front + one side"**; the other 4 faces never appear; there is no z-buffer and no normals.
- **Sampling is nearest-neighbour at the centre point of each destination pixel**, with **no anti-aliasing** (measured: 1px stripes still output pure 0/255).
  **But the concrete index tables must be measured face by face; they cannot be derived from `floor((d+0.5)*S/D)`**: measured, rLeg.front (12→6)
  destination y26..31 samples source greys 20/40/140/140/200/240 (that is, source rows 0,1,6,6,9,11),
  while the formula gives 1,3,5,7,9,11 — **it does not match**. Either capture fixtures and reverse-solve, or calibrate per face.
- Before colouring there is a **12% desaturation** step (Rec.601 luma, `0.88*C + 0.12*Y`) — the error was 0 across 11 measured colours. Greys are unchanged.
- **shading = a per-face AO multiplier**, not a global darkening: front is always 1.000, each right side face 0.780, the left leg face 0.922;
  the curve is `mult(s) = 1 - 0.0022*s` (measured s=0/25/50/75/100 → 1.00/0.95/0.89/0.84/0.78).
  Note: lLeg's 0.922 is measured to be the **far leg role** (it switches left/right with view), not bound to the "left leg" part.
- **outline = 8-neighbour (Chebyshev) dilation**, drawing only the outer contour, not internal seams.
  The colour defaults to the measured **rgb(18,17,20)** (an older version of this document said 18,17,17; the blue channel differs by 3, and review reproduced 20)
  and can be overridden with `options.outlineColor` (`"#rrggbb"`, either case); omitting it keeps that default. Each level adds +1px on all four sides.
- `hatLayer` **controls only the head's second layer**; the torso/arm/leg second layers (jacket/sleeves/trousers) are **always drawn**.
  `outer` expands the canvas only when the head overlay has content (see the canvas rule above).
- `auto` detection is not fully cracked: only **all-transparent → slim** is confirmed; the column heuristic was not reproduced, so it must be noted in the implementation.

## Upstream read-only references (licences verified)
- `mineatar-io/skin-render` — MIT, Go, the library itself uses only the standard library. Its style is isometric, not this project's front-facing sprite.
- `bs-community/skinview3d` — MIT, a three.js 3D viewer.
- Must not copy: `tr7zw/3d-Skin-Layers` (non-commercial restrictive licence), `supermamie/php-Minecraft-3D-skin` and `daidr/minecraft-skin-renderer` (no licence).
- The original site `sss.1m3.jp` is closed source, has no robots.txt and no terms page, and its footer declares ALL RIGHTS RESERVED — it can only be used as a black-box oracle.
## Deployment footprint (re-verified on this machine 2026-11-28, Go 1.27.4 → linux/amd64, WSL2 Debian kernel 6.18)
> The local WSL2 is 20 shared cores; the table below is measured with **taskset pinned to a single core**; on a VPS scale conservatively by 1.5-2.5×.

| Item | Measured value |
|----|--------|
| Binary (incl. net/http + image/png + json + base64 + pooled encoder) | **6.58 MiB** (6,897,824 B); arm64 6.06 MiB |
| gzip -9 | **2.75 MiB** (2,882,387 B) |
| Static linking | `readelf -d` shows no dynamic section; `ldd` = not a dynamic executable |
| Idle RSS | **2.9-6.5 MB** (depends on whether a request has been processed) |
| Loaded RSS (c=8, single core) | **9.2-11.7 MB** |
| Cold start (exec → first 200) | **14-21 ms** (binary on local ext4; on /mnt 9p it reaches 90-300 ms) |
| Single-core throughput (every request really decodes + composites + encodes) | **≈2.3-2.4k rps**, p50 ≈ 0.79 ms |
| Single-core throughput (skin resident, only composites + encodes) | **≈5.2k rps**, p50 ≈ 0.5 ms |
| cgroup share scaling | 1/1 core 1979 rps, 1/2 core 932, 1/4 core 439, 1/8 core 218 — **throughput is almost linear with CPU share** |

**Conclusion**: ~2.3k rps on a single core is the real upper bound (including decoding). A 1 GB VPS is extremely comfortable; 256 MB is enough too. On a shared VPS the CPU quota is the constraint, not memory.

## The four pitfalls that must be avoided (reviewed 2026-11-28)
1. **The `skin` part must be `Content-Type: image/png`**, otherwise the server returns 400 `PNG形式のスキンを選んでください。`.
2. **`png.Decode` allocates first, according to the size declared in IHDR**: a 71-byte PNG declaring 5000×5000 measured an allocation of 95.5 MB; 65535×65535 reaches 16 GB.
   You must reject before `png.Decode` using `png.DecodeConfig` + your own {64,64}/{128,128} whitelist.
3. **The return type of `png.Decode` varies with colour type**: ct=3 → `*image.Paletted` (measured). A bare assertion to `*image.NRGBA` panics.
4. **`GOMEMLIMIT` is not a hard limit**: it is only a GC target and cannot stop a single large allocation from overshooting MemoryMax. The real defence is the size whitelist above.

## PNG hot-path engineering (additional measurements; Xeon E5-2690 v2, shared/loaded, absolute values on the conservative side, ratios trustworthy)

### (a) What the decoder must support
- **A real skin upload can only be ct=6 (RGBA) or ct=2 (RGB), bit depth 8, no interlace**. Go's encoder automatically picks ct=2 for a fully opaque image, and ct=6 if any pixel has alpha<255.
- Go `image/png` supports them all: bd 1/2/4/8/16 × ct 0/2/3/4/6 + tRNS (including colour-key for ct=0/2) + Adam7 interlacing + 16-bit. All measured: `Decode` returns a nil error.
- The decoded type varies with content: **ct=2 and fully opaque → `*image.RGBA`; any transparency → `*image.NRGBA`**; ct=3 → `*image.Paletted`; ct=0 → `*image.Gray`. A type assertion must switch over all of them, never a hard cast to `*image.NRGBA` (my first version panicked right here).
- The least-effort correct approach: **read `Pix` directly** (for both RGBA and NRGBA, Pix is 4 B/px, in row order), and use the returned value's `Stride`. For ct=3, expand through `Palette`.
- For interlaced input, **reject outright** (`il != 0` is an error): real skin tools do not produce Adam7, and supporting it needs 7 passes + an extra `image.NewRGBA` + per-pixel merge — pure loss.

### (b) Garbage input must be rejected before allocation (reproduced by measurement)
- **A 68-byte PNG can make Go's decoder allocate 16 GB**: IHDR declaring 65535×65535 + one 11-byte IDAT → `png.Decode` first allocates `65535*65535*4 = 16 GB` before reading pixels, then reports `not enough pixel data`. 5000×5000 is 95 MB / 43 ms.
- `png.DecodeConfig` reads only IHDR, **~500 ns, does no pixel allocation at all**, and performs no dimension-limit check (it returns 65535×65535 without error).
- Correct order: `len(body)` upper bound → parse IHDR yourself (or DecodeConfig) → **check `w,h ∈ {64,64}/{64,32}/{128,128}` and `bd==8 && il==0` yourself** → only then allocate. Go's `png.Decode` has no equivalent of `png_set_user_limits`.
- Parsing the chunks yourself takes only ~120 ns (faster than DecodeConfig), and you can return at the IHDR without scanning every chunk.
- Other rejection candidates: a single chunk length > remaining bytes (guard against integer overflow at `off+12+l`), cumulative IDAT > 16 MB, chunk CRC mismatch.
- **CRC verification costs 1.1 µs** (for a 2682 B skin) vs 0.13 µs without. For untrusted input that 1 µs is worth paying; you can also verify only IHDR+IDAT.

### (c) Encoding: the biggest performance account (the core conclusion of this dimension)
> **2026-11-28 review correction**: attributing the 8-12× speed-up to a "fixed filter" was wrong. 2×2 measurement (24×33 RGBA, zlib lvl1):
> no pooling + fixed up 197.7 µs / no pooling + none 197.7 µs / stdlib BestSpeed 259.6 µs;
> **pooling + fixed up 35.2 µs** / pooling + none 39.1 µs / **stdlib BestSpeed+BufferPool 71.6 µs**.
> **The lever is pooling the zlib state, not the filter choice**; filter=Up only saves size on top (527 B vs none 1438 B, 10% faster).
> Going straight to `png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: <EncryptorBufferPool>}` already gives 3.6×,
> hand-writing the chunks gives another 2×, but you take on the premultiplied alpha risk yourself (be sure to use `*image.NRGBA` or flat RGBA bytes, do not read `*image.RGBA.Pix`).
- By default Go's `png.Encode` **tries all 5 filters on every row** and then takes the one with the smallest sum-of-abs (see `filter()` in `writer.go`); this is one of the main sources of the ~250-400 µs for a 24×33 sprite.
- **Fixed filter=Up(2) + `zlib.BestSpeed` measures 35 µs (pooled) / 198 µs (unpooled), and gives the smallest size**.
- Measured filter sizes (24×33 RGBA, zlib lvl1): **none 1438 B / up 527 B**; up is the correct default.
- zlib level: lvl1 28 µs / 384 B; lvl6 55 µs / 407 B; lvl9 172 µs / 332 B. **lvl1 is the sweet spot**.
- **A palette (ct=3) is not worth it**: 24×33 is only 792 pixels, the colour count is naturally small, and up+RGB is already small enough.
- For an opaque sprite use **ct=2 (RGB) rather than ct=6 (RGBA)**: measured only 3% smaller, a very small gain.
- **Zero-allocation encoding is feasible**: with a flat `[]byte` + a self-implemented `io.Writer`, measured 3 allocs/req.

### (d) Allocation strategy
- A fully provisioned single-request working set: scan 16448 B + rgba 16384 B + dst 3168 B + idat 8192 B + enc 4096 B ≈ **48 KB of flat buffers**, plus the flate reader's ~32 KB window and the zlib writer's ~300 KB of internal state.
- **Reusing `*flate.Reader` (`flate.Resetter`) and `*zlib.Writer` (`Reset`) via `sync.Pool` is key**: `zlib.NewReader` costs 9.7 µs each time, reusing via `Reset` only 0.33 µs. `png.Decode` creates a new one every time, which is one reason it is slow.
- After full pooling, measured **7 allocs/req / 1458 B**; after also removing encode's `bytes.Buffer`, **0 allocs / 8 B**.
- One pooled worker holds ~380 KB resident; linear in concurrency. 8 concurrent ≈ 3 MB, acceptable.

### (e) Caching
- Hit-path cost: `fnv64a(skin+params)` key 983 ns + `map[[16]byte]` lookup 28 ns + `base64.AppendEncode` 1074 ns ≈ **2.1 µs**. **Uncached it is ~60-170 µs**, so a cache hit is 30-80× faster.
- **Using sha256 as the key is wrong**: 2700 B costs 20 µs, 20× more expensive than fnv's 1 µs, and the whole point of a cache hit is to save that 20 µs.
- Memory: each LRU entry is about **1407 B** (1200 B payload + ~207 B map/node overhead). 4096 entries ≈ 5.8 MB, far beyond the "very low footprint" target of a 256 MB VPS. **Suggested cap 512-1024 entries (0.7-1.4 MB)**, or budget by bytes.
- **Conclusion: caching is worth doing, but it must be optional, bounded, and small by default**. A single user tweaking parameters repeatedly (change pose/shading and go back) has a very high hit rate, and there the gain is 30×; pure API traffic has a low hit rate, and then you should not pay memory for it. Cache key = hash(skin bytes) + all 7 parameters (use a fixed-length encoding of `view/pose/hat/bg/outline/shading/model`, do not concatenate strings).
- The HTTP layer can also rely on `Cache-Control: immutable` + ETag (= the same key) alone and push caching to the browser/CDN, with zero server memory. **This is the answer that better fits "very low footprint"**.

### (f) Concurrency
- A single request at ~170 µs (typical skin) / ~60 µs (low-entropy skin) is 5900 / 16000 req/s on 1 core. **At this scale in-process parallelism is a net loss**: Go's goroutine scheduling + cross-core cache migration cost is the same order as 170 µs of work.
- Measured, 4 workers give 3.45x on a ~170 µs job (affected by this machine's 20 shared cores; on a real VPS with 1-2 vCPU it will be lower). **Conclusion: do not build your own worker pool / sharding / split one frame across cores**. One goroutine per request, with the Go runtime scheduling it, is optimal.
- **What should really be parallel is "between requests"**, not "inside one request". The bottleneck is the zlib state machine (single-threaded, serial) and cannot be split apart.
- For a 1 vCPU VPS: a single process, single thread, saturates it; for multiple vCPUs: `GOMAXPROCS` at its default is optimal.
- When pooled objects are reused across goroutines, `sync.Pool` is cleared at GC — raising `GOGC` (100→200) reduces GC frequency and makes the pool more effective, at the cost of memory. `GOMAXPROCS` does not need touching.

### Reference numbers (Xeon E5-2690 v2 @3.0GHz, shared/loaded; expect 1.5-2.5× slower on a 1 vCPU VPS)
| Skin entropy | png size | inflate | unfilter | composite | encode | total |
|---|---|---|---|---|---|---|
| Flat 16 colours | 208 B | 8 µs | 27 µs | 4 µs | 18 µs | **~60 µs** |
| Typical hand-drawn 40 colours | 1713 B | 49 µs | 58 µs | 4 µs | 42 µs | **~168 µs** |
| Photo-grade | 3251 B | 103 µs | 71 µs | 4 µs | 47 µs | **~215 µs** |

Comparison: stdlib `png.Decode` is 150-280 µs per call, stdlib `png.Encode(BestSpeed)` 140-310 µs per call. Our decode is the same order as stdlib (**the hand-written decoder is not faster than stdlib** — stdlib is already fast, and `filterPaeth` even does a channel-split ILP optimisation); the real wins are all in **encode's 8-12×** and in **zero allocation**.

Deployment measurement (Windows, Go 1.27.4, stdlib only): idle WorkingSet **7.0 MB** / **25 MB** after 3000 requests (20 MB with `GOGC=50`, `GOMEMLIMIT` in effect); cold start to first response **~1.1 ms**; the linux/amd64 binary with `-ldflags="-s -w"` is **7.3 MB** (a bare net/http minimum is 6.6 MB, image/png contributes 1.66 MB).

### The three easiest pitfalls when writing the code (I hit them in measurement)
1. **Paeth reconstruction must treat the first row of `prev` as an all-zero row**, not skip it with `if y > 0` — otherwise the left-neighbour chain for row 0 of filter 3/4 breaks and the whole row is wrong. It silently destroys the first row of every skin.
2. **In channel-split Paeth, `a` holds the "reconstructed current value"** (`a += cur[j]; a &= 0xff`), not the predictor itself. Copying the spec pseudocode and writing it as "the predictor" goes completely wrong. Go stdlib's `filterPaeth` is the correct reference implementation.
3. The Go decoder's return type varies with content (RGBA/NRGBA/Paletted/Gray); do not assume there is only one.

### Licence conclusion
- Go standard library = BSD-3-Clause (`/usr/local/go/LICENSE`, Copyright 2009 The Go Authors). `compress/flate`, `compress/zlib` and `image/png` are all inside the standard library, so **zero third-party dependencies, zero licence-review burden** — this is the decisive reason for choosing Go (PROJECT-RULES 4.3).
- `github.com/klauspost/compress` = a BSD-3-Clause + Apache-2.0 mix (in `LICENSE`, subdirectories such as `gzhttp/*` and `snappy/*` carry separate Apache terms); measured, its flate is only **1.19x** faster than stdlib and decode overall only 1.13x. **Not worth introducing a dependency that needs licence review and maintenance tracking for 13%**.

## Tech stack review conclusion (2026-11-28)
- **Stack is settled: Go 1.27.4, standard library only** (net/http + image/png + encoding/json + encoding/base64).
  Cross-compile with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w"`,
  the artefact is 6.58 MiB (arm64 6.06 MiB), gzip 2.75 MiB, truly static (no dynamic section).
- **Footprint measured**: idle RSS 2.9–6.5 MB, loaded 9.2–11.7 MB, cold start 14–21 ms,
  single core ≈2,300 rps (every request really decodes + composites + encodes), p50 ≈0.79 ms. A 1 GB VPS is extremely comfortable.
- **Performance levers in order**: ① pooling zlib state (5.6×) ② filter=Up saving size (2.7×, only 10% faster)
  ③ cache hits (30–80×). **Do not attribute the 8-12× to the filter choice** (the old document's wrong attribution has been corrected).
- **Rendering is still a 2D table-driven compositor**, not 3D. But the tables must encode: per-part scaling, one visible side face,
  12% desaturation, per-face AO multiplier, 8-neighbour outline; compositing + post-processing is about 12–18% of total CPU, not 0.4%.
- **Do not omit the IHDR whitelist before `png.Decode`**: 71 bytes can trigger a 16 GB allocation (reproduced).

## Final-review measurement recheck (2026-11-28)
> Below are the figures re-measured on the same machine and the same pinned core. Where they conflict with the above, this section is authoritative.

### Final tech stack ruling: **Go 1.27 standard library, single static binary**
The C stack looks better on paper (149 KB vs 6.87 MB), but **measurement found that the C prototype never read the uploaded body at all**:
the same C service returned **byte-identical** base64 for `red.png` and `blue.png` (matching md5, and the skin field reported 64×64 both times).
It was just re-rendering one skin preloaded at startup, over and over. So its 4,410 rps / 226 µs/req **does not include decoding**
and cannot be compared with Go's 1,926 rps / 519 µs/req (every request really decodes) — this is the most important correction of this round.
The C stack is kept as a "fallback"; see the conditions below.

### Measured data (Go, 1 core, taskset)
| Item | Value |
|---|---|
| Binary / gzip | 6,865,020 B / 2,891,693 B |
| Idle RSS | 5,332–6,880 kB |
| VmHWM @ c=8 | 11,548 kB |
| Throughput c=1 / c=4 / c=8 | 1,288–1,519 / 2,103 / 1,926–2,092 rps |
| p50 c=1 / p99 c=8 | 640–740 µs / 7.3 ms |
| CPU/request | 519 µs |
| Cold start exec→first 200 | 18–43 ms (5 runs) |
| 400 idle keep-alives | +4,248 kB → **10.6 kB/connection** |

### Encoder: **pooling is the primary lever, filter is the secondary lever** (A/B'd myself, min of 7×300)
| Image | BestSpeed unpooled | +BufferPool | fixed-Up lvl1 pooled |
|---|---|---|---|
| Sprite (28×37) | 246 µs / 445 B | **56 µs / 445 B** | 32 µs / 410 B |
| Solid colour | 195 µs / 106 B | 20 µs / 106 B | 18.6 µs / 109 B |
| Noise | 241 µs / 3215 B | 127 µs / 3215 B | 32 µs / **4251 B** |
Conclusion: **you must use `png.Encoder{BestSpeed, BufferPool}`** (5–8×); a hand-written fixed-Up adds only another 1.7×,
and on noise/gradients it makes the **output 30% larger**, so v1 does not do it. The reviewer's point that "filter=none/fixed comes back to bite you on bandwidth" holds.

### Bomb defence: the IHDR whitelist is the only real defence, verified end to end
- A bare `png.Decode` on a 552 B 65535×65535 (with 1 row of real pixels) → **17,180 MB allocation** (reproduced).
- My Go service does the IHDR whitelist first → the same file returns **HTTP 400, VmHWM only +342 kB (→7.2 MB)**.
- `MaxBytesReader` does not stop it (it governs compressed bytes, not the decode surface); `GOMEMLIMIT` does not stop it either (soft target).
- Whitelist: `w==64&&(h==64||h==32) || w==128&&h==128`, depth==8, interlace==0, ct∈{0,2,3,6}.

### Remaining rulings (a conclusion for each conflict)
- **Render model**: 2D table-driven compositor, **settled**. 3D/normals/z-buffer were rejected unanimously, and measurement supports that too.
- **Sampling formula**: `floor((d+0.5)*S/D)` **falsified → abandoned**. rLeg.front (12→6) measures source rows {0,1,6,6,9,11}.
  **You must capture fixtures and reverse-solve the index table per face**; the formula must not be used to generate it.
- **shading**: not a single curve. At s=100 there are **5 tiers** (1.000 front / 0.980 / 0.922 far-leg / 0.780 side / 0.741).
  0.922 is bound to the **far/near role, not to lLeg UV**. The side-tier 0.0022 is byte-exact at only 253/288 points; the rest are ±1 LSB.
- **Canvas**: `24×33` appears **only when hatLayer=outer and the head overlay has pixels with alpha>0**; the default is 22×32.
- **view=left**: **samples the other side**, it is not a mirror of the finished image (proven by the red/green asymmetry probe).
- **outline colour**: defaults to `rgb(18,17,20)` (not 18,17,17); overridable with `options.outlineColor` (`"#rrggbb"`).
- **Enums**: pose = standing|both-up|both-legs-up|one-up|crouching|head-only;
  background = circle|solid|transparent (**`square` is invalid and returns 400**).
- **Input envelope**: only 64×64 and 128×128 accepted; **64×32 is rejected upstream** → supporting it as a "superset extension" needs an explicit user decision.
- **Background/preview**: done client-side on Canvas; the server returns identical bytes for the three modes → the server only outputs a transparent character PNG.
- **auto detection**: four-region alpha test ((50,16,2,4),(54,20,2,12),(42,48,2,4),(46,52,2,12)),
  all-transparent→slim fallback; the server's threshold does not fully match skinview-utils → the README notes it as an approximation.

### Licences (checked against the source files)
- Go standard library BSD-3-Clause; `go list -m all` lists only this module; `GOPROXY=off` builds offline → the 4.3 audit is empty.
- **Must not copy**: tr7zw/3d-Skin-Layers (non-commercial), daidr/minecraft-skin-renderer and supermamie/php-* (no licence),
  InventivetalentDev/minecraft-assets (unlicensed 3.2 GB of Mojang assets).
- **Must not be committed**: Mojang's `assets.mojang.com/SkinTemplates/*.png` (the EULA reserves the skin textures;
  and `1.8_Skin_Template.png` has been removed with a 404, so any conclusion relying on it must cite ModelPlayer.java or skinview3d instead).
- **Usable as fixtures**: `skin_example.png` from the `github.com/microsoft/minecraft-samples` skinpack (MIT, notice retained),
  or synthetic skins generated by our own program (preferred).
- minecraft.wiki body text is CC BY-NC-SA 3.0 → you may rewrite it yourself, but must not paste it.
- Repository licence: MIT, **it must exist before the first public commit** (7.3).
