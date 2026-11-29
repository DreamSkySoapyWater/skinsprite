[简体中文](README.md) | English

# tools/ - probe and acceptance tooling

Two Go programs that exist **only for development and acceptance**, plus the bash
script that drives them. None of it is part of the service binary, and
`cmd/skinsprite` does not import any of it.

| File | Purpose | Sends traffic off-box |
|------|---------|-----------------------|
| `probe/main.go` | capture reference output from sss.1m3.jp (black-box oracle probing) | **yes** (synthetic skins only, rate-limited) |
| `loadgen/main.go` | load / cold-start / bomb / idle-connection measurement client | **no**, loopback only |
| `acceptance.sh` | measures and asserts the acceptance table in `docs/design-notes.md` | **no**, loopback only |

Standard library only: `go list -m all` still prints exactly one line.

---

## 1. `acceptance.sh` - the acceptance script

### What it does

In order, it measures and asserts every row of the acceptance table
section in `docs/parity.md`:

1. cross-compiles with
   `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w"`
   and asserts **raw <= 7.2 MiB** and **gzip -9 <= 3.0 MiB**;
2. additionally verifies the binary is **really static** (no dynamic section, no
   `PT_INTERP`) when `readelf` is available;
3. launches the server N times from a local filesystem and times
   **exec -> first `/healthz` 200** (the documented cold-start definition);
4. reads **VmRSS** from `/proc/<pid>/status` (idle footprint) and prints
   **VmSize** next to it;
5. sends the **decompression bomb** (68 bytes whose IHDR claims 65535x65535) and
   asserts **HTTP 400** with a **VmHWM delta < 512 kB**;
6. runs concurrent load: **c=1** rps / p50 / p99, **c=4** rps, **c=8** VmHWM;
7. holds **400 idle keep-alive connections** and asserts the RSS delta is
   <= **4.8 MiB**;
8. when permitted, re-runs c=16 inside a **cgroup v2 `memory.max=32MiB`** and
   asserts **zero failed requests and zero OOM kills**;
9. prints a **PASS / FAIL / SKIP** table and exits 1 if anything failed.

### Running it

```sh
# from the repository root
bash tools/acceptance.sh

# more detail: raw loadgen output for every phase
bash tools/acceptance.sh --verbose

# quick smoke run (does not change the pass criteria, only shortens phases)
bash tools/acceptance.sh --duration 1s --warmup 200ms --latency-runs 1 --runs 3

# no root, or do not want to touch cgroups: skip that row (reported as SKIP)
bash tools/acceptance.sh --skip-cgroup
```

Exit status: `0` everything asserted passed (SKIPs are allowed), `1` at least
one FAIL, `2` the environment cannot support the run (no toolchain, not Linux,
no measurements). `--help` lists every budget flag.

### What happens on Windows (important)

Under Git Bash the script **re-executes itself inside WSL**, because the
acceptance numbers are Linux `/proc` numbers.

The reason is recorded in `docs/design-notes.md` and [docs/runtime-choice.md](runtime-choice.md): for the same
Go service, Windows `tasklist` reports a 14 MB WorkingSet while Linux
`/proc/<pid>/status` reports **2.9-6.5 MB** of idle RSS - the Windows figure
overstates Linux RSS by roughly **4x**. Reporting the Windows number as an
acceptance result would put a number that is wrong by a factor of four into the
acceptance table. So this script **refuses to measure rather than report the
wrong number**: without WSL it exits 2 with an explanation and tells you to run
it on the Linux host.

For the same reason, **never size a machine from VmSize**: a Go process reserves
about **1.26 GB** of address space (the arena mapping) while staying at 6-12 MB
resident, a difference of two orders of magnitude. The script prints VmSize
precisely to make that visible; nothing asserts on it.

### Measured on the reference host

WSL2 Debian on a shared 20-core box (kernel 6.18), server pinned with
`taskset -c 0`:

```
PASS   binary size (raw)          7344288 B       <= 7549747 B
PASS   binary size (gzip -9)      3095416 B       <= 3145728 B
PASS   cold start (median)        11-15 ms        <= 60 ms
PASS   idle RSS                   6748 kB         <= 7680 kB
PASS   bomb: status               400, ok:false   == 400
PASS   bomb: VmHWM delta          12-16 kB        <= 512 kB
PASS   load c=1 rps (best of 3)   1384 rps        >= 1200 rps
PASS   p50 @ c=1 (median)         665 us          <= 900 us
PASS   p99 @ c=1 (median)         1217 us         <= 1500 us
PASS   load c=4 rps (best of 3)   2401 rps        >= 1900 rps
PASS   VmHWM @ c=8                12244 kB        <= 13312 kB
PASS   400 idle conns             4612 kB         <= 4915 kB
PASS   cgroup 32MiB @ c=16        0 failures, 0 OOM
```

### Two measurement conventions that are easy to misread

- **Throughput asserts the best of N runs; latency asserts the median.**
  docs/design-notes.md's own encoder table says "min of 7x300": this host (and any shared
  VPS) has neighbours, and one unlucky 3-second window can halve throughput with
  no code change. Latency is the opposite - a best-case p99 says nothing about
  the tail, so it takes the median. Every individual run is printed, no samples
  are hidden.
- **The load skin is calibrated against the documentation, not arbitrary.**
  `loadgen` generates a 64x64, 40-colour, 652-byte synthetic skin that measures
  **about 520 us of server CPU per request**, matching the 519 us recorded in
  docs/design-notes.md. This is not cosmetic: the same server measures 403 us/request on a
  218-byte flat skin and 728 us/request on a 2.6 KB dense gradient - a different
  skin can make the c=4 row pass or fail. The script prints the measured
  `cpu/req`, so a drift away from 519 us means the rps rows are comparing a
  different amount of work.

### Where the budgets come from, and whether to change them

Every default comes from the acceptance table in docs/design-notes.md, measured on a
**single vCPU with the server pinned to one core**. The script reproduces that
protocol: server under `taskset -c 0`, load generator pinned to the other cores.

There is exactly one reason to change a budget: the target machine provably
cannot meet the recorded value (a weaker VPS, or a binary on 9p/NFS). Even then
the change belongs in **docs/design-notes.md with the reason written down**, not quietly
relaxed in CI - a green run with weakened budgets is not an acceptance run.
Every budget has a matching flag; `--help` shows the defaults.

`--no-pin` turns the CPU pinning off, but then the two throughput rows are **not
comparable**: spreading a Go process over many cores pays scheduling and
cross-core cache-migration costs, and those are the same order as the ~200 us of
work per request (docs/design-notes.md, "并发"); measured, it is slower, not faster.

---

## 2. `probe/` - reference capture (oracle probing)

### What it does

It posts **program-generated** skins to the reference service at
`https://sss.1m3.jp/api/convert` and captures the answers, so the sampling index
tables and canvas sizes are **reverse-derived from fixtures** rather than
guessed. The original service is closed source and can only be used as a
black-box oracle.

### Three hard rules

1. **It must be rate-limited.** Defaults are `-interval 12s` (one request every
   12 seconds) and `-cap 120` (at most 120 requests per invocation). This is a
   precondition, not a suggestion: that is someone else's production server, not
   our load target. **Do not** shrink `-interval` or raise `-cap` to finish in
   one go; run it again instead - capture is **resumable** (ids already in the
   manifest are skipped).
2. **It may only send synthetic skins.** The probe paints its inputs with
   `image/png` inside this file (solid fills, grey ladders, uniquely coded
   texels, asymmetric side markers). It **never reads a PNG from disk** and
   **never sends a real user skin**. That is both a PROJECT-RULES requirement
   (3.2/4.1) and the straightforward rule of not touching anyone else's data.
3. **It is read-only.** One public endpoint (`POST /api/convert`), no cookies, no
   auth, no concurrency, no path scanning.

### Running it

```sh
# see the plan first; sends nothing (do this every time)
go run ./tools/probe all -dry-run

# capture per subcommand; progress lands in ./_captures/
go run ./tools/probe matrix      # pose x hatLayer x outline canvas sweep + empty-hat control
go run ./tools/probe faces       # per-face grey probes: reverse-derive sampling tables
go run ./tools/probe view        # asymmetric probe: view=left re-samples, it is not a mirror
go run ./tools/probe bomb        # 64x32 / wrong-size / IHDR-oversized inputs are rejected

# one id only, or capture every id twice as a stability check
go run ./tools/probe faces -only rLeg
go run ./tools/probe all -repeat 2          # repeats get -rN suffixes

# resume: rerun the same command and finished ids are skipped
go run ./tools/probe all
```

Common flags: `-base` (different endpoint), `-out` (different output directory),
`-timeout`, `-retries`, `-variant grey|ramp` (faces encoding), `-no-dos` (skips
the two IHDR-oversized probes in `bomb`, if you would rather not invite a large
allocation on the other side).

Output is `_captures/<id>.png` (input), `_captures/<id>.json` (options, response
metadata and `probe_map`), `_captures/<id>-out.png` (only when the service
accepted the input), plus `_captures/manifest.json` (input sha256, expected
sizes, decoded-pixel sha256 - which is what makes runs resumable and
comparable). `_captures/` is gitignored and **never committed**.

The `probe_map.row_map` / `col_map` fields from the `faces` subcommand are
**index tables reverse-derived from a fixture**; they are meant to be written
into the renderer directly, not regenerated from a formula. The formula
`floor((d+0.5)*S/D)` has already been falsified by measurement (docs/design-notes.md:
rLeg.front 12->6 samples source rows {0,1,6,6,9,11}).

---

## 3. `loadgen/` - the measurement client

`acceptance.sh` uses it; it also runs standalone. It **only talks to a local
server**, and generates both the skin and the bomb itself.

`load` prints a machine-readable line that the script splits on spaces into
`key=value`:

```
RESULT mode=load c=1 requests=4293 errors=0 bad=0 rps=1464.9 p50_us=650 p90_us=810 p99_us=1080 max_us=2860 bytes=2900000 cpu_us_per_req=493
RESULT mode=coldstart runs=5 ok=5 min_ms=11.20 median_ms=12.30 max_ms=14.00
RESULT mode=health status=200 waited_us=1330
RESULT mode=bomb status=400 ok_body=false bytes=68 elapsed_us=1520
RESULT mode=idleconns n=400 connected=400 failed=0 delta_kb=4612 held_ms=200
```

`cpu_us_per_req` appears only with `-pid`: it is the server's own CPU time
(utime+stime from `/proc/<pid>/stat`) divided by the requests it served, i.e.
how heavy the workload was, independently of how fast the host ran it.

Note the difference between the two failure counters: `errors` is transport
failure (could not connect, could not read), `bad` is **a response that arrived
but was not a valid success** (non-200, or a 200 whose body has no `"ok":true`).
Both must be zero under load, or the run is measuring the error path.

Standalone examples:

```sh
go run ./tools/loadgen -mode load -url http://127.0.0.1:8080 -c 8 -d 5s -pid <pid>
go run ./tools/loadgen -mode coldstart -bin ./skinsprite-linux-amd64 -runs 10
```

---

## 4. Notes for anyone changing these tools

- **Do not add a third-party dependency to `loadgen`.** Part of its value is
  sharing the service's toolchain and standard library.
- **All bodies share one multipart boundary.** `buildBodies` returns a single
  `Content-Type`, so every body uses the fixed `boundary` constant. Switching to
  `multipart.Writer`'s random boundary makes every body after the first
  unparseable - this bug actually happened, and it showed up as thousands of
  `bad` responses in the load results.
- **The skin part must carry `Content-Type: image/png`.** Go's
  `CreateFormFile` sends `application/octet-stream`, which the reference service
  answers with 400 (docs/design-notes.md pitfall #1); use `CreatePart` and set the header.
- **VmHWM, not VmRSS, is the right reading for the bomb row.** A large
  allocation that is freed again can leave VmRSS back at its old value by the
  time you sample.
- **Cold-start timing starts before `exec`** (take `t0` before `cmd.Start()`),
  otherwise fork+exec is hidden and the number flatters itself.
