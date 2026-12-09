[简体中文](i18n.md) | English

# Custom text and branding

> The UI ships in Simplified Chinese, Traditional Chinese, English and Japanese.
> An administrator can replace **every** interface string, plus the title,
> subtitle, accent colour, logo and favicon.

---

## Quick start

```bash
# 1. Create a config directory
mkdir -p ./config

# 2. Write only the keys you want to change (partial override, not a full copy)
cat > ./config/zh.json <<'EOF'
{
  "ui.subtitle": "Some server - skin workshop",
  "btn.convert": "Generate"
}
EOF

# 3. Point the server at it
./skinsprite -i18n-dir ./config
```

Omit `-i18n-dir` and the built-in text is used - byte-for-byte identical to not
having the feature.

---

## Directory layout

```
config/
├── zh.json        # Simplified Chinese overrides (optional)
├── zh-TW.json     # Traditional Chinese overrides (optional)
├── en.json        # English overrides (optional)
├── ja.json        # Japanese overrides (optional)
├── brand.json     # title / subtitle / accent / URLs (optional)
├── logo.svg       # beats brand.json's logoUrl (optional)
└── favicon.ico    # beats brand.json's faviconUrl (optional)
```

**Every file is optional.** Anything missing falls back to the built-in value.

---

## Language files: `{lang}.json`

A flat `"key": "text"` object.

### Rules

| Rule | Detail |
|---|---|
| **Partial** | Write only the keys you want changed. The rest keep their shipped values. |
| **Keys must exist** | A key that is not in the catalogue makes start-up **fail** and names the key. That is almost always a typo, and ignoring it would leave you staring at a UI that never changed. |
| **Placeholders** | `{n}` `{w}` `{h}` `{dw}` `{dh}` `{s}` `{m}` are substituted at runtime. If a string has one, the replacement must keep it or the information is lost. |
| **No need to supply all four** | Overriding Chinese alone leaves the other three untouched. |

### Start-up validation

The server validates every override file **before it opens the listening
socket**. An error looks like:

```
skinsprite: i18n: ./config/en.json: unknown keys: btn.typoo
```

Fix it and restart.

---

## Every key

### Interface

| Key | Default (English) |
|---|---|
| `ui.title` | SkinSprite Studio |
| `ui.subtitle` | Minecraft skin PNG → 2D pixel sprite |
| `ui.langSwitch` | Language |
| `sec.skin` | Skin image |
| `sec.pose` | Pose |
| `sec.options` | Options |
| `sec.preview` | Preview |
| `drop.pick` | Pick a PNG or drop it here (1 MB max) |
| `opt.model` | Model |
| `opt.modelAuto` | auto (detect) |
| `opt.view` | View |
| `opt.hatLayer` | Hat layer |
| `opt.background` | Background |
| `opt.bgColor` | Background colour |
| `opt.outline` | Outline |
| `opt.outlineColor` | Outline colour |
| `opt.shading` | Shading (AO) |
| `opt.modelWide` | wide |
| `opt.modelSlim` | slim |
| `opt.viewRight` | Right |
| `opt.viewLeft` | Left |
| `opt.hatOuter` | Outer |
| `opt.hatFlat` | Flush |
| `opt.hatOff` | Off |
| `opt.bgTransparent` | Transparent |
| `opt.bgCircle` | Circle |
| `opt.bgSolid` | Solid |
| `btn.retry` | Retry (shown only after a failed conversion) |
| `btn.busy` | Converting… |
| `btn.save` | Save PNG |
| `hint.background` | Background is composited in your browser. |
| `err.serverTitle` | Server error |

### Front-end errors (produced in the browser)

| Key | Placeholders |
|---|---|
| `err.notPng` | - |
| `err.readFailed` | - |
| `err.network` | - |
| `err.badResponse` | - |
| `err.drawFailed` | - |
| `err.gridFailed` | - (aria suffix for one failed pose thumbnail) |
| `err.tooLarge` | `{n}` = file size in MB; `{max}` = the cap (rendered from the server value) |
| `meta.size` | `{w}` `{h}` `{dw}` `{dh}` `{s}` |
| `meta.detected` | `{m}` = model name |
| `pose.*` | the six pose names (`pose.standing` …, one per wire enum) |
| `opt.pickSystem` / `opt.hex` | aria labels of the colour popover |
| `drop.pick` | `{max}` = the cap |

### Server errors (the `error` field of `POST /api/convert`)

| Key | Placeholders | Stable code |
|---|---|---|
| `srv.notMultipart` | - | `notMultipart` |
| `srv.noSkin` | - | `noSkin` |
| `srv.duplicate` | - | `duplicate` |
| `srv.badSkin` | - | `badSkin` |
| `srv.badOptions` | - | `badOptions` |
| `srv.badBody` | - | `badBody` |
| `srv.internal` | - | `internal` |
| `srv.method` | - | `method` |
| `srv.tooLarge` | `{n}` = byte limit | `tooLarge` |

Server errors pick their language from the request's `Accept-Language`. **No
extra parameter is needed.** The envelope also carries a **stable code**:
`{"ok":false,"code":"tooLarge","error":"…"}`. The code is derived from the key
(the `srv.` prefix stripped) and survives language changes and operator
overrides - programs switch on `code`; `error` is display text.

---

## Branding: `brand.json`

```json
{
  "name": "Some server skin workshop",
  "subtitle": "Provided by Some Server",
  "accent": "#e0533d",
  "logoUrl": "https://example.com/logo.png",
  "faviconUrl": "/static/favicon.ico"
}
```

| Field | Effect |
|---|---|
| `name` | Overrides `ui.title`, shown top-left |
| `subtitle` | Overrides `ui.subtitle` |
| `accent` | Theme accent colour. **Only CSS colour characters are accepted** (`#`, alphanumerics, `( ) , . %` and space); anything else is dropped |
| `logoUrl` | Logo address. **Only `http(s)://` or a `/`-rooted relative path** |
| `faviconUrl` | Same as `logoUrl` |

### Logo resolution order

1. `config/logo.svg` (then `logo.png`) - a file wins
2. `brand.json`'s `logoUrl`
3. neither → no logo, just the wordmark

**Why a file wins**: dropping a file into the config directory is a stronger
statement of intent than a URL, and on an air-gapped host a URL does not load at
all. The favicon follows the same rule (`favicon.ico` → `favicon.svg` →
`favicon.png`).

Files are inlined as `data:` URLs, so no extra static route is required.

---

## Language negotiation

On first visit the page requests the bare `GET /api/i18n` (no language segment)
and the server picks the best match from `Accept-Language`:

| Header | Result |
|---|---|
| `zh-CN` / `zh-Hans` / `zh-SG` | Simplified Chinese |
| `zh-TW` / `zh-HK` / `zh-MO` / `zh-Hant` | Traditional Chinese |
| `en-*` | English |
| `ja-*` | Japanese |
| anything else / absent | Japanese (the reference service is a Japanese site) |

Once a visitor switches manually the choice is stored in `localStorage` and
takes priority next time - from then on the page requests
`GET /api/i18n/{lang}`.

`?lang=zh` forces a language.

> Historical note: an earlier version requested `GET /api/i18n/` (empty
> segment), which matched no route - negotiation never ran, every new visitor
> landed on Japanese, and the header once rendered the literal key
> `ui.title`. Fixed with the bare-path route (`handleI18nNegotiated`) and
> route-level tests.

---

## HTTP endpoint

```
GET /api/i18n          ← negotiated from Accept-Language (first visit)
GET /api/i18n/{lang}   ← explicit language (after a switch)
```

`{lang}` is one of `zh`, `zh-TW`, `en`, `ja`. An unknown value is **not** a 404:
it falls back to the default language. A stale bookmark should show the UI, not
a blank page.

```json
{
  "lang": "zh",
  "messages": { "btn.convert": "转换", "...": "..." },
  "brand": { "title": "...", "logo": "data:image/svg+xml;base64,..." },
  "languages": ["zh", "zh-TW", "en", "ja"],
  "maxUpload": 1048576
}
```

`maxUpload` is the **effective** skin-size cap in bytes. The bundled page drives
its own size gate and the `{max}` placeholder from this value - whatever
`-max-upload` says, the page says the same. (It used to be hardcoded to 1 MB,
so raising the flag changed nothing for a bundled-UI visitor.)

The response carries an `ETag` and `Cache-Control: public, max-age=300`.
`Content-Language` names the language the body is **actually in** (an unknown
segment falls back, and the header follows the fallback rather than echoing the
raw request segment).

---

## FAQ

**I changed a string and nothing happened.**
Restart the process. This version reads the files once at start-up; there is no
hot reload.

**I set `accent` and nothing changed.**
Check it for characters outside the allowed set. They are dropped silently rather
than written into a stylesheet.

**Can I reorder the language switcher?**
No. The order `zh` / `zh-TW` / `en` / `ja` lives in the code because it is a
layout decision, not configuration.

**Why not YAML?**
Go's standard library does not parse it. This project has zero third-party
dependencies, and adding a YAML library purely for a config file is not a good
trade. JSON cannot carry comments, which is why this document exists.
