// Package httpapi is the HTTP surface of the service: one conversion endpoint,
// one health probe, and the embedded browser UI.
//
// Everything the request envelope implies lives here - multipart parsing, the
// upload caps, cache headers and the shape of both JSON responses - while the
// image work stays in internal/skin. The handler is deliberately a plain
// http.Handler so it can be exercised with httptest, without a listening socket.
//
// Two things in this file are load-bearing and easy to "clean up" wrongly:
//
//   - The JSON response body is assembled with fmt.Sprintf, not by marshalling
//     a map. The envelope is tiny and fixed; a map would allocate more, sort its
//     keys on every request, and still need the base64 string concatenated.
//   - The JSON response is never gzipped. The payload is base64 of a PNG, i.e.
//     already-compressed data: measured, gzip turns it into 0.96-1.16x the
//     original (break-even to a slight loss) while burning CPU at both ends.
//     There is no compression middleware here on purpose; do not add one.
//
// The server is same-origin only: the UI is served by this same handler, so no
// CORS headers are emitted and no preflight can occur.
package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/png"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/DreamSkySoapyWater/skinsprite/internal/skin"
	"github.com/DreamSkySoapyWater/skinsprite/web"
)

// DefaultMaxUpload is the default cap on the `skin` part, and the limit the
// bundled UI advertises (see web/index.html). It is a DoS guard, not a format
// limit: a real skin is 1-4 KiB.
const DefaultMaxUpload int64 = 1 << 20

const (
	// maxFormOverhead is the slack the whole-body cap leaves on top of the
	// skin cap for part headers, multipart boundaries and the options field.
	// Without it a legitimate skin of exactly MaxUpload bytes could not be sent.
	maxFormOverhead int64 = 64 << 10

	// maxOptionsBytes caps the `options` part. The documented document is a
	// short JSON object; anything approaching this is abuse, not a setting.
	maxOptionsBytes int64 = 8 << 10

	// etagVersion is mixed into every conversion ETag. Bump it whenever a
	// change to the decoder or the compositor can change the output pixels for
	// unchanged input, otherwise clients will revalidate to a stale 304.
	etagVersion = "skinsprite/1"

	// cacheControlConvert allows a private cache to keep the sprite but forces
	// revalidation before every reuse. The response is a pure function of the
	// REQUEST BODY, which is not part of an HTTP cache key, so a shared cache
	// must never store it; the ETag is what makes revalidation cheap.
	cacheControlConvert = "private, no-cache"

	// Static assets are compiled into the binary, so they can only change when
	// the binary does. embed.FS has no modification times, which means Go emits
	// neither Last-Modified nor ETag on its own: the Cache-Control header and
	// the hashes below are the only thing standing between the user and a
	// fully refetched 10 KiB page on every load.
	cacheControlHTML  = "no-cache"
	cacheControlAsset = "public, max-age=3600"

	contentTypeJSON = "application/json; charset=utf-8"
)

// Rejection messages. These are the only strings that may reach a client, and
// they are compile-time constants: no err.Error(), and therefore no file path,
// no Go type name and no package prefix, can ever leak through this path.
//
// The wording is Japanese because the bundled UI is Japanese-first and the
// reference service answered in Japanese. msgBadOptions is the one string
// copied verbatim from the measured upstream behaviour; the others are ours.
const (
	msgNotMultipart = "multipart/form-data でスキンを送信してください。"
	msgNoSkin       = "スキン画像（PNG）が指定されていません。"
	msgDuplicate    = "同じ名前のフィールドが複数あります。"
	msgBadSkin      = "PNG形式のスキンを選んでください（64×64 または 128×128）。"
	msgBadOptions   = "変換設定が正しくありません。"
	msgBadBody      = "リクエストを読み取れませんでした。"
	msgInternal     = "変換に失敗しました。"
	msgMethod       = "このメソッドには対応していません。"
)

// Config configures a Server. The zero value is valid.
type Config struct {
	// MaxUpload is the largest accepted size of the `skin` part, in bytes.
	// Values <= 0 select DefaultMaxUpload.
	MaxUpload int64
}

// Server is the HTTP handler for the whole service.
type Server struct {
	maxUpload   int64
	bodyLimit   int64
	tooLargeMsg string

	mux        *http.ServeMux
	files      http.Handler
	staticTags map[string]string
}

// New returns a Server ready to be handed to an http.Server.
func New(cfg Config) *Server {
	maxUpload := cfg.MaxUpload
	if maxUpload <= 0 {
		maxUpload = DefaultMaxUpload
	}
	s := &Server{
		maxUpload:   maxUpload,
		bodyLimit:   maxUpload + maxFormOverhead,
		tooLargeMsg: fmt.Sprintf("スキン画像が大きすぎます（上限 %d バイト）。", maxUpload),
		files:       http.FileServerFS(web.FS),
		staticTags:  buildStaticTags(web.FS),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/convert", s.handleConvert)
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	// One catch-all rather than extra method-specific patterns: net/http's
	// ServeMux refuses to register a method-less "/api/convert" next to
	// "GET /" ("matches fewer methods but has a more general path"), and a
	// single dispatcher makes the method rules explicit anyway.
	mux.HandleFunc("/", s.handleFallback)
	s.mux = mux
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// handleFallback routes everything the method-specific patterns above did not
// take. On the two API paths that means the method was wrong, which is a 405
// with an Allow header - falling through to the static file server would answer
// 404 and hide the real problem. Every other path is the embedded UI.
func (s *Server) handleFallback(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/convert":
		w.Header().Set("Allow", http.MethodPost)
		s.writeError(w, http.StatusMethodNotAllowed, msgMethod)
	case "/healthz":
		w.Header().Set("Allow", http.MethodGet)
		s.writeError(w, http.StatusMethodNotAllowed, msgMethod)
	default:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			s.writeError(w, http.StatusMethodNotAllowed, msgMethod)
			return
		}
		s.serveStatic(w, r)
	}
}

// handleHealthz answers the liveness probe. It deliberately touches nothing:
// a probe that decodes an image or takes a lock reports on the wrong thing.
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", contentTypeJSON)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	io.WriteString(w, `{"ok":true}`)
}

// serveStatic serves the embedded UI.
//
// http.FileServer would answer 304 on its own if there were a modification time
// or an ETag to compare, but embed.FS provides neither. So the ETag is computed
// once from the file bytes and set here; ServeContent (which FileServer uses
// underneath) then honours If-None-Match against that header.
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	p := path.Clean("/" + r.URL.Path)
	if p == "/" {
		p = "/index.html"
	}
	if tag, ok := s.staticTags[p]; ok {
		w.Header().Set("ETag", tag)
	}
	w.Header().Set("Cache-Control", staticCacheControl(p))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	s.files.ServeHTTP(w, r)
}

// staticCacheControl picks the cache policy for one embedded asset. HTML is the
// application entry point and names nothing versioned, so it must be
// revalidated on every load; everything else may be cached for an hour.
func staticCacheControl(p string) string {
	if strings.HasSuffix(p, ".html") {
		return cacheControlHTML
	}
	return cacheControlAsset
}

// buildStaticTags hashes every embedded file once, at start-up. Walking a
// handful of compile-time files is free, and doing it here keeps the request
// path free of file reads for cache validation. Errors are not fatal: an empty
// map simply means "no ETag", which is exactly the behaviour without this code.
func buildStaticTags(fsys fs.FS) map[string]string {
	tags := make(map[string]string)
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // a partial tag map is still useful
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil
		}
		h := fnv.New64a()
		h.Write(data)
		tags["/"+p] = quoteETag(h.Sum64())
		return nil
	})
	return tags
}

// handleConvert is the whole request lifecycle for POST /api/convert.
func (s *Server) handleConvert(w http.ResponseWriter, r *http.Request) {
	// Cheap rejection before a single byte of the body is read. MaxBytesReader
	// below covers the same ground for chunked bodies, where Content-Length is
	// absent or a lie.
	if r.ContentLength > s.bodyLimit {
		s.writeError(w, http.StatusBadRequest, s.tooLargeMsg)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.bodyLimit)

	skinPNG, optionsJSON, rejection := s.readUpload(r)
	if rejection != "" {
		s.writeError(w, http.StatusBadRequest, rejection)
		return
	}

	opts, err := skin.ParseOptions(optionsJSON)
	if err != nil {
		// ParseOptions wraps every failure in skin.ErrInvalidOptions and its
		// text can contain the offending enum value; the client gets our fixed
		// message, never that text.
		s.writeError(w, http.StatusBadRequest, msgBadOptions)
		return
	}

	// The ETag is computed from the raw upload and the canonical option tuple.
	// The renderer version is part of the hash: an upgrade that changes pixels
	// must invalidate every stored sprite.
	//
	// It is computed here, before decoding, but the 304 SHORT-CIRCUIT waits
	// until the body has been proven convertible. `If-None-Match: *` matches any
	// representation, including one this request has not yet shown it could
	// produce; answering 304 before DecodeSkin made the endpoint report "the
	// representation you hold is current" for garbage bytes and for a 64x32 body
	// that it answers 400 to without the header. Decoding still happens on a
	// revalidation, but the composite and the encode - the expensive parts - do
	// not, so the cheap 304 remains cheap.
	etag := conversionETag(skinPNG, opts)

	px, skinW, skinH, err := skin.DecodeSkin(bytes.NewReader(skinPNG))
	if err != nil {
		if errors.Is(err, skin.ErrRejectedSkin) {
			s.writeError(w, http.StatusBadRequest, msgBadSkin)
			return
		}
		// Not a rejected image but a failure to read it: a broken connection.
		s.writeError(w, http.StatusBadRequest, msgBadBody)
		return
	}
	defer skin.Release(px)

	// A matching If-None-Match is answered 304 even though this is a POST.
	// RFC 9110 would have a false precondition on a non-GET method answered
	// with 412; that is wrong here in both directions. This endpoint is a pure
	// function of the body, so "the representation you already have is current"
	// is exactly what a 304 says, the browser can skip decoding a fresh base64
	// sprite, and the alternative - an error status - would make a legitimate
	// cache hit look like a failed conversion to fetch().
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		h := w.Header()
		h.Set("ETag", etag)
		h.Set("Cache-Control", cacheControlConvert)
		w.WriteHeader(http.StatusNotModified)
		return
	}

	sprite, detected, err := skin.Render(px, opts)
	if err != nil {
		if errors.Is(err, skin.ErrInvalidOptions) {
			s.writeError(w, http.StatusBadRequest, msgBadOptions)
			return
		}
		// Unreachable by construction: DecodeSkin guarantees a 64x64 buffer and
		// ParseOptions validated the option set. A 500 here is honest - it is
		// our bug, not the client's.
		s.writeError(w, http.StatusInternalServerError, msgInternal)
		return
	}

	b64, err := encodeSpriteBase64(sprite)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, msgInternal)
		return
	}

	b := sprite.Bounds()
	// Assembled by hand rather than by marshalling a map: the field order is
	// the documented wire order, and the only interpolated strings are the
	// base64 alphabet and "wide"/"slim", none of which needs JSON escaping.
	body := fmt.Sprintf(
		`{"ok":true,"value":{"skin":{"width":%d,"height":%d,"detectedModel":"%s"},`+
			`"character":{"width":%d,"height":%d,"base64":"%s"}}}`,
		skinW, skinH, skin.ModelName(detected), b.Dx(), b.Dy(), b64,
	)

	h := w.Header()
	h.Set("Content-Type", contentTypeJSON)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Cache-Control", cacheControlConvert)
	h.Set("ETag", etag)
	h.Set("X-Content-Type-Options", "nosniff")
	// No Content-Encoding, and deliberately so: `body` is base64 of a PNG, so
	// it is already compressed. Measured, gzip on this payload yields 0.96-1.16x
	// the bytes - break-even at best - while costing CPU on every request and
	// every response. Do not wrap this handler in a compression middleware.
	w.WriteHeader(http.StatusOK)
	io.WriteString(w, body)
}

// readUpload pulls the `skin` and `options` parts out of the multipart body.
//
// It streams the parts instead of calling ParseMultipartForm: that method
// buffers up to its maxMemory argument and spills the rest to temporary files,
// and this service has no reason to write an untrusted upload to disk. Parts
// may arrive in either order, so both are collected before anything is parsed.
//
// The returned rejection is "" on success and a client-facing message otherwise.
func (s *Server) readUpload(r *http.Request) (skinPNG, optionsJSON []byte, rejection string) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, nil, msgNotMultipart
	}

	// The skin part's declared Content-Type is deliberately NOT checked.
	// Measured upstream behaviour is a 400 unless the part says image/png
	// (docs/design-notes.md, pitfall #1), but that check rejects a perfectly good PNG sent
	// by a client that labels it application/octet-stream - which is exactly
	// what Go's own multipart.CreateFormFile does. The bytes are what matter,
	// and DecodeSkin validates them strictly (signature, IHDR, CRC, envelope),
	// so this is a documented, deliberate deviation rather than an oversight.
	var sawSkin, sawOptions bool
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if isTooLarge(err) {
				return nil, nil, s.tooLargeMsg
			}
			return nil, nil, msgBadBody
		}

		switch part.FormName() {
		case "skin":
			if sawSkin {
				part.Close()
				return nil, nil, msgDuplicate
			}
			data, err := readCapped(part, s.maxUpload)
			part.Close()
			if err != nil {
				if isTooLarge(err) {
					return nil, nil, s.tooLargeMsg
				}
				return nil, nil, msgBadBody
			}
			if int64(len(data)) > s.maxUpload {
				return nil, nil, s.tooLargeMsg
			}
			skinPNG, sawSkin = data, true

		case "options":
			if sawOptions {
				part.Close()
				return nil, nil, msgDuplicate
			}
			data, err := readCapped(part, maxOptionsBytes)
			part.Close()
			if err != nil {
				if isTooLarge(err) {
					return nil, nil, s.tooLargeMsg
				}
				return nil, nil, msgBadBody
			}
			if int64(len(data)) > maxOptionsBytes {
				return nil, nil, msgBadOptions
			}
			optionsJSON, sawOptions = data, true

		default:
			// Unknown fields are ignored; NextPart discards whatever is left
			// of this part before reading the next one.
			part.Close()
		}
	}

	// A present-but-empty `skin` part is not "missing": it is an upload we
	// cannot decode, so it falls through to the decoder and gets the
	// not-a-PNG message. Only an absent part is "you forgot the file".
	if !sawSkin {
		return nil, nil, msgNoSkin
	}
	return skinPNG, optionsJSON, ""
}

// readCapped reads at most cap+1 bytes, so the caller can tell "exactly at the
// cap" from "over the cap" without a second allocation. The io.LimitReader is
// the second of the two upload caps: MaxBytesReader bounds the whole request
// body, this bounds the individual part, and neither is redundant because a
// request can carry many small parts inside one legal body.
func readCapped(r io.Reader, limit int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, limit+1))
}

// isTooLarge reports whether err came from one of the upload caps.
func isTooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

// writeError emits the failure envelope. status is 400 for every rejection of
// client input and 500 only for failures that cannot be blamed on the request.
func (s *Server) writeError(w http.ResponseWriter, status int, msg string) {
	if msg == "" {
		msg = msgInternal
	}
	h := w.Header()
	h.Set("Content-Type", contentTypeJSON)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	// msg is one of the constants above: no quotes, backslashes or control
	// characters can appear in it, so it is safe to interpolate directly. Never
	// pass err.Error() here.
	body := fmt.Sprintf(`{"ok":false,"error":"%s"}`, msg)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	io.WriteString(w, body)
}

// conversionETag hashes the uploaded bytes together with the canonical option
// tuple. fnv64a rather than a cryptographic hash is deliberate and measured: a
// skin is ~1-3 KiB, where sha256 costs ~20 us against fnv's ~1 us, and the only
// property needed here is "changes when the input changes" for cache
// revalidation - not collision resistance against an attacker who can already
// choose both inputs.
//
// The length prefix keeps the encoding injective: skin bytes are arbitrary, so
// without it a skin ending in a plausible option tuple would hash identically to
// a shorter skin with that tuple as its options.
func conversionETag(skinPNG []byte, opts skin.Options) string {
	h := fnv.New64a()
	io.WriteString(h, etagVersion)
	h.Write([]byte{0})
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(skinPNG)))
	h.Write(length[:])
	h.Write(skinPNG)
	io.WriteString(h, canonicalOptions(opts))
	return quoteETag(h.Sum64())
}

// canonicalOptions renders the option set as one unambiguous string.
//
// Unset strings are replaced by the value they default to, so "auto" and "" hash
// alike, as do two requests that differ only in field order or JSON spacing.
// The "|" separator is safe because every enum value is a lowercase ASCII word
// validated by ParseOptions; a future option that can contain "|" must switch
// to a length-prefixed encoding instead.
func canonicalOptions(o skin.Options) string {
	return strings.Join([]string{
		orDefault(o.Model, "auto"),
		orDefault(o.View, "right"),
		orDefault(o.Pose, "standing"),
		orDefault(o.HatLayer, "outer"),
		strconv.Itoa(o.Outline),
		strconv.Itoa(o.Shading),
	}, "|")
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// quoteETag renders a hash as a strong entity-tag, quotes included.
func quoteETag(sum uint64) string {
	return `"` + strconv.FormatUint(sum, 16) + `"`
}

// etagMatches reports whether an If-None-Match header names etag.
//
// Matching is the weak comparison RFC 9110 requires for If-None-Match: the W/
// prefix is stripped before comparing. "*" matches any existing representation.
//
// The header is attacker-controlled and may be up to Server.MaxHeaderBytes (1
// MiB by default), so this scans it in place: no strings.Split, no per-candidate
// allocation. Splitting used to amplify ~16x (1 MiB of commas cost ~21 MB of
// allocation per request), which is a cheap asymmetric DoS against the
// documented 32 MiB cgroup budget.
func etagMatches(header, etag string) bool {
	for len(header) > 0 {
		// Skip separators and optional whitespace between candidates.
		for len(header) > 0 && (header[0] == ',' || header[0] == ' ' || header[0] == '\t') {
			header = header[1:]
		}
		if header == "" {
			return false
		}
		candidate := header
		if i := strings.IndexByte(header, ','); i >= 0 {
			candidate, header = header[:i], header[i+1:]
		} else {
			header = ""
		}
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" {
			return true
		}
		if strings.TrimPrefix(candidate, "W/") == etag {
			return true
		}
	}
	return false
}

// Sprite encoding. Reusing the zlib state inside png.Encoder is the single
// largest encoding win measured for this workload (about 5-8x on a 28x37
// sprite); the encoder holds no per-image state outside the pooled buffer, so
// one shared Encoder is safe for concurrent use.
var (
	spriteEncoder = &png.Encoder{
		CompressionLevel: png.BestSpeed,
		BufferPool:       &encoderBufferPool{},
	}
	spriteBuffers = sync.Pool{New: func() any {
		b := new(bytes.Buffer)
		b.Grow(2048)
		return b
	}}
)

// encoderBufferPool hands png.Encoder a reusable buffer. A sync.Pool is the
// right container rather than a single shared buffer: concurrent requests must
// never encode through the same zlib state, and the pool is what makes that
// both safe and cheap.
type encoderBufferPool struct {
	pool sync.Pool
}

func (p *encoderBufferPool) Get() *png.EncoderBuffer {
	if b, ok := p.pool.Get().(*png.EncoderBuffer); ok {
		return b
	}
	return new(png.EncoderBuffer)
}

func (p *encoderBufferPool) Put(b *png.EncoderBuffer) {
	if b != nil {
		p.pool.Put(b)
	}
}

// encodeSpriteBase64 encodes img and base64-encodes the result.
//
// The base64 is bare: the JSON field carries no "data:" URL prefix, matching
// the documented wire format (the web UI adds the prefix itself when it builds
// an <img> source).
func encodeSpriteBase64(img image.Image) (string, error) {
	buf := spriteBuffers.Get().(*bytes.Buffer)
	buf.Reset()
	defer spriteBuffers.Put(buf)

	if err := spriteEncoder.Encode(buf, img); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
