[简体中文](runtime-choice.md) | English

# Tech stack decision: why the Go standard library

> Written: 2026-11-28 (same-day review corrections: encoder lever, RSS, cold start, binary size breakdown, view=left, canvas conditions)
> Project: the `skin` workspace; the git repository is `skin-sprite`
> Rules basis: `PROJECT-RULES.md` (two-layer directory, permanent public repository, third-party dependency audit, bilingual documentation)

---

## 1. Settled: the Go standard library (stdlib only)

**Rationale (all measured on this machine, not quoted from blog posts)**

On real Linux (WSL2 Debian, kernel 6.18), same machine, same 64×64
composite skin, same full pipeline (decode → normalize → 10-face compositing + post-processing → encode → base64 → JSON):

| Runtime | Idle RSS | Loaded RSS | Cold start | Single-core throughput | CPU per request |
|--------|---------|---------|--------|---------|-----------|
| **Go stdlib png (pooled BestSpeed + BufferPool)** | **2.9–6.5 MB** | **9.2–11.7 MB** | **14–21 ms** | **≈2,325 rps** (including per-request decoding) | **≈430 µs** |
| Go + hand-written encoder (pooled zlib, filter=Up) | 3.0–6.6 MB | 9.3–11.8 MB | — | **≈2,380 rps** | ≈420 µs |
| Node 24, zero dependencies | 77.0 MB | 160.5 MB | 67–82 ms | 947 rps | ~1035 µs |
| Bun 1.4.2 (via the node compatibility layer) | 35–37 MB | 42 MB | 98–107 ms | 838 rps | ~1202 µs |

> 2026-11-28 review: the RSS and throughput figures for the Go rows were re-measured **pinned to a single core with taskset on this machine's WSL2 (20 cores shared)**,
> which is closer to real single-core behaviour than the previous revision (11 MB / 1737 rps).
> After pooled initialization VmRSS sits steady at 2.9–6.5 MB; after it has served requests it reaches 9–12 MB.
> Every request genuinely does "PNG decode → normalize to NRGBA → 10-face nearest-neighbour compositing + 12% desaturation + per-face AO + 2-level 8-neighbour outline → encode → base64 → JSON".
> If the skin is kept resident in memory (compositing + encoding only), single core ≈5,200 rps / p50 ≈0.5 ms — that is the **cache-hit** ceiling.
> Converted through cgroup shares: 1/1 core 1979 rps, 1/2 core 932, 1/4 core 439, 1/8 core 218, **throughput is almost linear in the CPU quota**.

**Key conclusions**
- Idle RSS: Go 3–6.5 MB vs Node 77 MB vs Bun 35 MB → Go is 5–20× lower.
- Cold start: Go 14–21 ms vs Node 67–82 ms → Go is about 4–5× faster (exec→first 200 includes process creation; in-process listen alone is only ~150 µs).
- Single-core throughput: Go ≈2,300 rps (including decoding); going beyond that needs more cores or caching, not a different encoder.
- Binary: `CGO_ENABLED=0 GOOS=linux` static binary **6.58 MiB** (amd64) / 6.06 MiB (arm64),
  **2.75 MiB** after gzip, `FROM scratch` image about **6.6 MiB** (2.8 MB gzip layer).
  `readelf -d` shows no dynamic section, `ldd` = not a dynamic executable (truly static, not "almost static").
- Dependency count: `go list -m all` shows only the module itself on one line; `GOPROXY=off` builds offline.
  The license audit section can be left empty (Go stdlib is BSD-3, confirmed by the local `$GOROOT/LICENSE`).

**What Go gives you for free (Node would have to hand-write)**
- `image/png` decode + encode: Node needs hand-written PNG chunk parsing, a CRC32 table, 5 kinds of scanline
  unfiltering, RGBA normalization, chunk assembly — measured at about 111 lines (the codec part of `_bench/node/server.js`).
- `hash/crc32`, `encoding/base64`, `encoding/json`, `net/http` are all stdlib.
- Measured binary size breakdown (2026-11-28 review, `-trimpath -ldflags="-s -w"`): empty main **1.16 MiB**, +net/http **5.52 MiB**,
  +png+base64 **5.61 MiB**, +png+json+base64+pooled encoder **5.72 MiB** (minimal service ~5.95 MiB).
  **net/http is the big contributor (+4.36 MiB); PNG encode/decode is only ~0.09 MiB.** This is the counter-example to "pull in a big dependency for one small feature":
  if 4 MiB really mattered you could switch to a hand-written `bufio` HTTP loop (measured **2.41 MiB** for the whole binary), but that loses timeouts, HTTP/2, TLS and keep-alive correctness — not recommended.

---

## 2. Hot-path measurements: the codec dominates, but compositing is not negligible either

> **2026-11-28 review correction**: the old "compositing costs only 3.4 µs, just 0.4%" was measured by treating "6 1:1 copies" as the renderer,
> which has none of the real renderer's elements (non-integer-ratio nearest-neighbour, 12% desaturation, per-face AO, 8-neighbour outline). Measured on the real pipeline:

| Operation (24×33 output, Go 1.27.4, single core) | Time |
|------|------|
| `png.Decode` (64×64 skin, ~1 KB) | **139 µs** |
| Compositing + post-processing (10 faces, 28×37 canvas, desaturation + AO + 2-level outline) | **38 µs** |
| `png.Encode` (24×33) stdlib Default | 397 µs |
| `png.Encode` (24×33) stdlib BestSpeed | 260 µs |
| `png.Encode` (24×33) BestSpeed + BufferPool | **71.6 µs** |
| Hand-written chunk + pooled zlib + filter=Up | **35.2 µs** / 527 B |
| base64 | ~1 µs (900 B) |

**Conclusion**: the codec is still the largest share, but compositing + post-processing is about **12–18%** of total CPU (with outline=2), not 0.4%.
"2D table-driven compositing is so cheap it can be ignored" should read "an order of magnitude cheaper than the codec, but outline and per-pixel post-processing are not negligible".
Whether to move to 3D rasterization should be **decided by fidelity, not by performance** — that original conclusion still holds.

**Two verified optimizations (both keep pixels identical)**
> **2026-11-28 review correction**: the "4.9×" below was attributed to the wrong thing. A 2×2 measurement (24×33 RGBA, zlib lvl1):
> unpooled fixed-up 197.7 µs / unpooled none 197.7 µs / stdlib BestSpeed 259.6 µs;
> **pooled fixed-up 35.2 µs** / pooled none 39.1 µs / **stdlib BestSpeed+BufferPool 71.6 µs**.
> **The speed lever is pooling the zlib state (~5.6×); the filter choice only affects size (up 527 B vs none 1438 B) and is another 10% faster.**
> The correct minimal change is `png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: <your own EncoderBufferPool>}`,
> measured 259.6 → 71.6 µs, **3.6×, zero hand-written code**. The hand-written chunk is another 2× faster, but you must handle alpha yourself.
1. **Pool the zlib.Writer**: `zlib.NewWriterLevel` allocates ~162 µs every time, 6.2 µs once pooled, **~26×** (this is the main lever).
2. **Hand-written PNG encoder** (pooled zlib + hand-written chunk/CRC + **filter=Up**, not none):
   pooled up = **35.2 µs / 527 B**, stdlib BestSpeed+Pool = 71.6 µs / 716 B.
   Decoding the output back gives **0 pixel difference**, alpha fully preserved.
   Note: an older revision had filter=none here; measured, none is 1438 B (2.7× the size of up), so **do not use none**.

> Note: the optimized version's loaded RSS (40 MB) is higher than the stdlib version's (24 MB), because the pooled buffers stay resident.
> Both are well within budget; pick whichever matches your deployment memory limit.

---

## 3. Pitfalls to remember (these crash outright or fail silently)

1. **The `img.(*image.NRGBA)` type assertion is not safe.** Go's `image/png` returns different concrete types
   depending on the PNG color type:
   - type 0 (greyscale) → `*image.Gray`
   - type 2 (RGB, no alpha) → `*image.RGBA`
   - type 3 (palette) → `*image.Paletted`
   - type 4 (greyscale+alpha) → `*image.NRGBA`
   - type 6 (RGBA) → `*image.NRGBA`

   Only type 4/6 assert successfully. Real skins that have been optimized by pngquant / optipng / TinyPNG
   are quite likely type 3 (palette), and a direct assertion will **panic**.
   The correct approach: always normalize into your own `*image.NRGBA` buffer with `draw.Draw` or per-pixel
   `dst.Set(x,y,src.At(x,y))`, then composite.

2. **Windows' "memory usage" is not Linux RSS.** Same Go service:
   Windows tasklist reports 14 MB, Linux `/proc/pid/status` reports **2.9–6.5 MB idle**.
   Footprint judgements must be made on Linux (this machine has WSL2 Debian, ready to use).
   **Do not use VmSize to judge footprint**: a Go process's VmSize measured **1.26 GB** (address-space reservation), while VmRSS is only a few MB — a 200× difference.

3. **WebFetch is blocked by the network policy on this machine (go.dev / github.com / minecraft.wiki all report
   "Unable to verify if domain is safe").** Blog benchmarks also generally do not cover
   the combination "PNG decode + small compositing + PNG encode". So this project's footprint numbers can only be trusted from local measurement.
   (`sss.1m3.jp` and `minotar.net` are directly reachable, so oracle probing is unaffected.)

---

## 4. Deployment decisions

- Artifact: `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -buildid="` single static binary.
- Image: `FROM scratch` + the binary → about 6.6 MiB (2.75 MiB gzip layer). No ca-certificates needed (no outbound network).
- Process: 1 binary + systemd (or a single container), no database, no Redis, no queue.
- Memory limits: `MemoryMax=48M` (cgroup hard limit, OOM inside the unit when exceeded) + `MemoryHigh=24M`;
  on the application side set `GOMEMLIMIT=24MiB GOGC=100`. **Note that GOMEMLIMIT is only a GC target, not a hard limit**;
  what actually prevents large allocations is the "IHDR size whitelist".
- TLS / compression: **do not enable gzip for this JSON response** (base64-of-PNG compresses at ~1.0×, pure loss of CPU).
  Leave TLS to the nginx already on the VPS, or use in-process `crypto/tls` (already linked with net/http, the binary does not grow).
  **Do not install Caddy for this service**: a Caddy binary is ~42 MB / ~44 MB idle RSS, 7× larger than the whole application.
- Key systemd settings: `DynamicUser=yes`, `NoNewPrivileges=yes`, `ProtectSystem=strict`, `ProtectHome=yes`,
  `PrivateTmp=yes`, `MemoryHigh=24M`, `MemoryMax=48M`. `WatchdogSec` must be paired with in-application `sd_notify`, otherwise leave it off.
- The binary must live on the container/host's local filesystem, not on a 9p/NFS mount (measured cold start 14 ms → 90-300 ms).

---

## 5. Why not the alternatives

| Candidate | Why rejected |
|------|---------|
| **Node.js** | Zero dependencies is feasible (Node has zlib), but 77 MB idle / 160 MB loaded, 70+ ms cold start, throughput pinned to ~950 rps by the single thread, install tree 117 MB. You would have to hand-write ~111 lines of PNG codec. |
| **Bun** | 35 MB idle is better than Node, and it has a native `Bun.Image` codec (1.5 µs roundtrip, extremely fast). But **`Bun.Image` cannot accept raw RGBA pixels** — and raw RGBA is exactly what the compositor produces, so you would have to write the result out as PNG and have Bun read it back, a pointless round trip. On top of that there is no WSL / no local Linux build, so verification is costly. |
| **Rust (axum/hyper)** | Theoretically the lowest RSS (about 2–5 MB), but **there is no Rust toolchain on this machine** (no rustc/cargo), and installing a toolchain + auditing 3–5 crates (tokio/hyper/png/…) is a real cost. Go already gets you "zero dependencies + single static binary + 2.9 MB idle"; Rust might only win on **binary size** (<1 MB vs 6.6 MiB), but that 5 MB difference does not pay for installing a toolchain + auditing crates. |
| **C99** | The smallest binary (~150–250 KB), but PNG decoding needs a vendored single-file library or a hand-written inflate, the largest maintenance burden and CVE surface of all, and there is no C compiler on this machine. |
| **WASM / Cloudflare Workers** | Workers only run WASM, not native binaries, and both script size and CPU time are hard-capped (free tier is CPU in the 10 ms range). This project must return base64 PNG and also run a 64×64 decode, so the CPU budget is tight; and the very requirement of "self-hosted" rules out a pure edge solution. Self-hosting `wasmtime` needs an extra process + WASI adaptation, and the footprint ends up larger than a single 6.5 MB static Go binary. |
| **Python + Pillow** | The local `python` / `python3` are Microsoft Store placeholder shims (unusable); and 70–150 MB RSS is expected, an order of magnitude over budget. Rejected. |

---

## 6. Development-speed dimension (develop on Windows + deploy on Linux)

- Go's current state on this machine: `go version go1.27.4 windows/amd64` is already installed, and **cross-compilation is zero-config**:
  `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build` directly produces a Linux static binary,
  with no Docker needed locally, no Go inside WSL2, no C compiler. (arm64 is the same, measured 6.06 MiB.)
- This is decisive: Rust/C both require installing a toolchain or even a cross-compilation chain (musl target) first;
  Node/Bun run locally but their deployment footprint is an order of magnitude worse.
- Go wins on both "footprint" and "development speed", so there is no trade-off to make between them.

---
