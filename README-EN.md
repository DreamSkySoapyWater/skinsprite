[简体中文](README.md) | English

# SkinSprite Studio (self-hosted reimplementation)

A self-hosted HTTP service that converts a Minecraft skin PNG into a small 2D pixel-art sprite — a clean-room reimplementation of the closed-source sss.1m3.jp (SkinSprite Studio).

> ⚠️ **This is a tool built by a student with AI assistance (vibe coding), and it is in early development.**
> Questions and suggestions are welcome in [Issues](https://github.com/DreamSkySoapyWater/skinsprite/issues);
> if you like the project, a Star would be appreciated.

> **Status: v1 is implemented and usable.** `go build ./...`, `go vet ./...` and
> `go test ./... -count=1` all pass, and both the UI and `/api/convert` run as-is.
> Known differences from upstream remain (`model=auto` is approximate, and the side-face
> sampling under `view=left` has not been measured); see [docs/parity-EN.md](docs/parity-EN.md).

## Quick start

Requires **Go 1.27 or newer** (`go.mod` declares `go 1.27`).

```sh
go build ./...                 # build every package
go run ./cmd/skinsprite        # start the server, defaults to 127.0.0.1:8080
```

Then open <http://localhost:8080/>, upload a skin.

The default binds loopback only (`127.0.0.1:8080`), because the endpoint is
**unauthenticated**. Behind a reverse proxy, have the server listen on an address the proxy
can reach, e.g. `go run ./cmd/skinsprite -addr 127.0.0.1:9000` with nginx forwarding to that
port. Do not set `-addr` to `0.0.0.0:8080` and expose it to the internet.

The body is `multipart/form-data` with two parts: `skin` (a PNG file) and `options`
(a JSON string).

```sh
curl -F 'skin=@skin.png;type=image/png' \
     -F 'options={"model":"auto","pose":"standing","view":"right","hatLayer":"outer",\
"background":{"mode":"transparent","color":"#F8F7F2"},"outline":0,"shading":100}' \
     http://localhost:8080/api/convert
```

The `skin` part's declared `Content-Type` is **not checked** (`application/octet-stream`
is accepted): the bytes decide — signature, IHDR, CRC and the 64×64/128×128 envelope are
all validated. This is a deliberate deviation from upstream, which requires an explicit
`Content-Type: image/png` and answers 400 otherwise; that check would reject a valid PNG
sent the way Go's own `multipart.CreateFormFile` labels parts.

`options` has nine fields: `model`, `pose`, `view`, `hatLayer`, `background.mode`,
`background.color`, `outline`, `shading`, `outlineColor`. Everything except `background`
drives the render (the background is composited in the browser with Canvas).
`outlineColor` is the outline colour as `"#rrggbb"` (either case), defaulting to the
measured `#121114` (rgb(18,17,20)); it only affects pixels when `outline` > 0.
**Upstream requires its eight fields to be present** and returns 400 if any is missing;
this server fills in defaults, so it is the more lenient of the two.

Response: `{"ok":true,"value":{"skin":{"width":64,"height":64,"detectedModel":"wide"},
"character":{"width":22,"height":32,"base64":"<bare PNG base64, no data: prefix>"}}}`.
Failures are HTTP 400 with `{"ok":false,"code":"<stable>","error":"<localised prose>"}`.
`code` (e.g. `tooLarge`, `badSkin`) is the field programs should switch on: `error`
follows the request's `Accept-Language` and an operator can override it wholesale.

## Features

| Status | Item |
|--------|------|
| done | Decode 64×64 / 128×128 skins (IHDR dimension allowlist before decode, as a decompression-bomb defence) |
| done | 2D table-driven sprite compositing (front + one side face per box, nearest-neighbour sampling, no anti-aliasing) |
| done | 12% Rec.601 desaturation + per-face ambient-occlusion multiplier |
| done | 8-neighbour Chebyshev outline (outline 0/1/2) |
| done | Poses: standing / both-up / both-legs-up / one-up / crouching / head-only. All six sampling tables are measured per-texel against upstream ([docs/parity-EN.md](docs/parity-EN.md)) |
| done | `hatLayer`: off / flat / outer |
| done | `POST /api/convert`, multipart in, JSON + base64 PNG out |
| done | Browser-side preview and background rendering (wire values are `circle` / `solid` / `transparent`; there is no `square`) |
| done | UI in four languages: Simplified Chinese / Traditional Chinese / English / Japanese; an administrator can replace every string and the branding with `-i18n-dir` ([docs/i18n-EN.md](docs/i18n-EN.md)) |
| — | 64×32 legacy skins: **not supported in v1** — upstream rejects them too; see [docs/parity-EN.md](docs/parity-EN.md) |

`model=auto` (slim/wide detection) is an **approximation**: alpha tests over the slim-only
empty regions plus an all-transparent-means-slim fallback. The thresholds do not fully match
upstream.

Dependencies: **Go standard library only**, no third-party modules.

## Licence

[MIT](LICENSE) © 2026 DreamSkySoapyWater

This is an independent implementation. It contains no Mojang assets and no code from any
existing skin renderer.
