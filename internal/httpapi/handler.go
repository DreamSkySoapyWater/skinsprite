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
	"encoding/json"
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

	"github.com/DreamSkySoapyWater/skinsprite/internal/i18n"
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
	//
	// Adding a field to canonicalOptions is the narrow exception: it changes the
	// hashed string itself, so every request gets a fresh ETag without a bump -
	// but ONLY when the new field is appended unconditionally for every request
	// AND requests that omit it render the same pixels as before. That is how
	// outlineColor was introduced (every canonical string gained a trailing
	// field). Neither holds for a compositor change: a commit that alters
	// sampling tables or geometry for unchanged input MUST bump this version,
	// and the golden-sprite test in internal/skin (TestGoldenSpritePixels)
	// fails on exactly that event to force the bump at review time.
	//
	// Skinsprite/2 closes a historical gap: published commits changed the
	// sampling tables while the version stayed /1, so clients of those builds
	// could revalidate to stale pixels forever.
	etagVersion = "skinsprite/2"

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

// Rejection messages. These are i18n keys, not prose: the text is resolved from
// the catalogue at response time using the request's Accept-Language, and an
// operator can replace any of it in the config directory. The envelope adds a
// stable code derived from the key (see errorCode), so clients never have to
// match prose.
//
// The invariant this guarantees is that no err.Error(), file path, Go type name
// or package prefix can reach a client: only catalogue values are ever looked
// up, and passing raw error text to writeError remains forbidden.
const (
	keyNotMultipart = "srv.notMultipart"
	keyNoSkin       = "srv.noSkin"
	keyDuplicate    = "srv.duplicate"
	keyBadSkin      = "srv.badSkin"
	keyBadOptions   = "srv.badOptions"
	keyBadBody      = "srv.badBody"
	keyInternal     = "srv.internal"
	keyMethod       = "srv.method"
	// keyTooLarge is formatted with the byte limit at start-up, so it carries a
	// placeholder rather than a fixed string.
	keyTooLarge = "srv.tooLarge"
)

// Config configures a Server. The zero value is valid.
type Config struct {
	// MaxUpload is the largest accepted size of the `skin` part, in bytes.
	// Values <= 0 select DefaultMaxUpload.
	MaxUpload int64
	// Brand is the operator's identity overrides. The zero value means the
	// built-in wordmark and colours are used.
	Brand i18n.Brand
}

// Server is the HTTP handler for the whole service.
type Server struct {
	maxUpload int64
	bodyLimit int64
	brand     i18n.Brand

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
		maxUpload: maxUpload,
		bodyLimit: maxUpload + maxFormOverhead,
		brand:     cfg.Brand,

		files:      http.FileServerFS(web.FS),
		staticTags: buildStaticTags(web.FS),
	}

	// The catalogue is process-global state. main loads it (with any operator
	// overrides) before constructing the server, so this only fills in a default
	// when nothing has loaded yet - a test constructing a Server directly, say.
	// Loading unconditionally here would silently discard the overrides main
	// just applied; that bug shipped for one test run.
	if i18n.Loaded() == false {
		_ = i18n.Load("")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/convert", s.handleConvert)
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /api/i18n/{lang}", s.handleI18n)
	// The bare path is the first-visit case: no ?lang, no localStorage. The
	// browser cannot know which tag to ask for - that is the server's job, and
	// i18n.Match is the resolver the error paths already use. Registering the
	// route (rather than having the client send a guessed tag) is what makes
	// the documented Accept-Language negotiation real. An empty or absent
	// {lang} segment lands here because "{lang}" does not match an empty
	// segment.
	mux.HandleFunc("GET /api/i18n", s.handleI18nNegotiated)
	mux.HandleFunc("GET /api/i18n/{$}", s.handleI18nNegotiated)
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
		s.writeError(w, r, http.StatusMethodNotAllowed, keyMethod)
	case "/healthz":
		w.Header().Set("Allow", http.MethodGet)
		s.writeError(w, r, http.StatusMethodNotAllowed, keyMethod)
	default:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			s.writeError(w, r, http.StatusMethodNotAllowed, keyMethod)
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

// handleI18n serves one language's merged catalogue plus the brand overrides.
//
// The path segment is the language tag. An unknown tag is not a 404: a stale
// bookmark or a hand-typed URL should render the UI in the default language
// rather than show nothing.
//
// Caching: the response is a few KiB and changes only when the process
// restarts (or, later, when an override reload happens), so it is revalidated
// with the same content tag the static assets use rather than served
// no-store.
func (s *Server) handleI18n(w http.ResponseWriter, r *http.Request) {
	s.writeI18n(w, r, i18n.Lang(r.PathValue("lang")))
}

// handleI18nNegotiated serves the catalogue for the request's Accept-Language.
// It is the GET /api/i18n (no segment) route: a first visit has no stored
// choice, so the server resolves the browser's preference here - the same
// resolver the error paths use, so both cannot disagree about what a
// "zh-CN,ja;q=0.8" browser gets.
func (s *Server) handleI18nNegotiated(w http.ResponseWriter, r *http.Request) {
	s.writeI18n(w, r, i18n.Match(r.Header.Get("Accept-Language")))
}

// writeI18n renders the payload for one language.
//
// Content-Language is set from the RESOLVED language, not the raw request: for
// an unknown tag the body is the default language's text, and a header naming
// a language the body is not in is wrong metadata for caches and assistive
// tech.
func (s *Server) writeI18n(w http.ResponseWriter, r *http.Request, lang i18n.Lang) {
	payload := i18n.PayloadFor(lang, s.brand, s.maxUpload)

	body, err := json.Marshal(payload)
	if err != nil {
		s.writeError(w, r, http.StatusInternalServerError, keyInternal)
		return
	}

	tag := fmt.Sprintf(`"%08x"`, fnv32a(body))
	h := w.Header()
	h.Set("Content-Type", contentTypeJSON)
	h.Set("Content-Language", string(payload.Lang))
	h.Set("Cache-Control", "public, max-age=300")
	h.Set("ETag", tag)
	h.Set("X-Content-Type-Options", "nosniff")
	if match := r.Header.Get("If-None-Match"); match == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeBody(w, body)
}

func writeBody(w http.ResponseWriter, body []byte) {
	h := w.Header()
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.Write(body)
}

// fnv32a is used only for a content tag; collision resistance is not needed.
func fnv32a(b []byte) uint32 {
	h := uint32(2166136261)
	for _, c := range b {
		h ^= uint32(c)
		h *= 16777619
	}
	return h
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
		s.writeError(w, r, http.StatusBadRequest, keyTooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.bodyLimit)

	skinPNG, optionsJSON, rejection := s.readUpload(r)
	if rejection != "" {
		s.writeError(w, r, http.StatusBadRequest, rejection)
		return
	}

	opts, err := skin.ParseOptions(optionsJSON)
	if err != nil {
		// ParseOptions wraps every failure in skin.ErrInvalidOptions and its
		// text can contain the offending enum value; the client gets our fixed
		// message, never that text.
		s.writeError(w, r, http.StatusBadRequest, keyBadOptions)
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
			s.writeError(w, r, http.StatusBadRequest, keyBadSkin)
			return
		}
		// Not a rejected image but a failure to read it: a broken connection.
		s.writeError(w, r, http.StatusBadRequest, keyBadBody)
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
	//
	// Only literal tags match. "*" is refused by design (etagMatches): on a
	// body-keyed endpoint it would certify a representation this request never
	// produced, and it would bypass every etagVersion bump.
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
			s.writeError(w, r, http.StatusBadRequest, keyBadOptions)
			return
		}
		// Unreachable by construction: DecodeSkin guarantees a 64x64 buffer and
		// ParseOptions validated the option set. A 500 here is honest - it is
		// our bug, not the client's.
		s.writeError(w, r, http.StatusInternalServerError, keyInternal)
		return
	}

	b64, err := encodeSpriteBase64(sprite)
	if err != nil {
		s.writeError(w, r, http.StatusInternalServerError, keyInternal)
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
		return nil, nil, keyNotMultipart
	}

	// The skin part's declared Content-Type is deliberately NOT checked.
	// Measured upstream behaviour is a 400 unless the part says image/png
	// (docs/design-notes.md, pitfall #1), and the READMEs of this project
	// described the same rule before it was removed - but that check rejects a
	// perfectly good PNG sent by a client that labels it
	// application/octet-stream, which is exactly what Go's own
	// multipart.CreateFormFile does. The bytes are what matter, and DecodeSkin
	// validates them strictly (signature, IHDR, CRC, envelope), so accepting
	// any part Content-Type is a deliberate deviation from upstream: the
	// decoder is the validator, not the label.
	var sawSkin, sawOptions bool
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if isTooLarge(err) {
				return nil, nil, keyTooLarge
			}
			return nil, nil, keyBadBody
		}

		switch part.FormName() {
		case "skin":
			if sawSkin {
				part.Close()
				return nil, nil, keyDuplicate
			}
			data, err := readCapped(part, s.maxUpload)
			part.Close()
			if err != nil {
				if isTooLarge(err) {
					return nil, nil, keyTooLarge
				}
				return nil, nil, keyBadBody
			}
			if int64(len(data)) > s.maxUpload {
				return nil, nil, keyTooLarge
			}
			skinPNG, sawSkin = data, true

		case "options":
			if sawOptions {
				part.Close()
				return nil, nil, keyDuplicate
			}
			data, err := readCapped(part, maxOptionsBytes)
			part.Close()
			if err != nil {
				if isTooLarge(err) {
					return nil, nil, keyTooLarge
				}
				return nil, nil, keyBadBody
			}
			if int64(len(data)) > maxOptionsBytes {
				return nil, nil, keyBadOptions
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
		return nil, nil, keyNoSkin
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
//
// msg is an i18n key ("srv.badSkin"), resolved against the request's
// Accept-Language here rather than at the call site, so a new error path gets
// translation for free. The resolved string is JSON-escaped instead of
// interpolated raw, because catalogue text is operator-editable and may contain
// quotes.
//
// The envelope also carries a stable `code` derived from the key
// ("srv.tooLarge" -> "tooLarge"). Prose varies with Accept-Language and with
// operator overrides, so a client that matches text breaks on deploy; the code
// is the machine-readable discriminator and the documented thing to switch on.
func (s *Server) writeError(w http.ResponseWriter, r *http.Request, status int, key string) {
	if key == "" {
		key = keyInternal
	}
	lang := i18n.Match(r.Header.Get("Accept-Language"))
	msg := s.resolveErrorText(lang, key)
	h := w.Header()
	h.Set("Content-Type", contentTypeJSON)
	h.Set("Content-Language", string(lang))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	// Still never err.Error(): only a catalogue value can reach this point.
	body, err := json.Marshal(errorEnvelope{Ok: false, Code: errorCode(key), Error: msg})
	if err != nil {
		// json.Marshal on strings cannot fail; keep the shape correct anyway.
		body = []byte(`{"ok":false,"code":"internal","error":""}`)
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	w.Write(body)
}

// resolveErrorText looks up one key and substitutes its placeholders. Place-
// holders exist because the value they name is per-deployment (the upload
// cap); substituting here rather than at start-up is what keeps a runtime
// -max-upload change (or an override file edit) from going stale in a cached
// formatted string.
func (s *Server) resolveErrorText(lang i18n.Lang, key string) string {
	msg := i18n.Lookup(lang, key)
	if strings.Contains(msg, "{n}") {
		msg = strings.ReplaceAll(msg, "{n}", strconv.FormatInt(s.maxUpload, 10))
	}
	return msg
}

// errorCode derives the stable machine-readable code from an i18n key:
// "srv.tooLarge" -> "tooLarge". The srv. prefix is the keys' namespace, so the
// suffix is the identity.
func errorCode(key string) string {
	return strings.TrimPrefix(key, "srv.")
}

// errorEnvelope is the failure document. Code is stable across languages and
// operator edits; error is display text only.
type errorEnvelope struct {
	Ok    bool   `json:"ok"`
	Code  string `json:"code"`
	Error string `json:"error"`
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
// validated by ParseOptions and the outline colour is "#rrggbb" (hex digits and
// '#'); a future option that can contain "|" must switch to a length-prefixed
// encoding instead.
//
// The outline colour is appended ALWAYS, lowercased and empty when unset. It
// has no orDefault fold: an unset colour renders as the measured default
// rgb(18,17,20), but a request that names a colour explicitly is a different
// request and gets its own tag. Adding this field rehashed every existing ETag
// once; that is fine because convert responses are private,no-cache and simply
// revalidate.
func canonicalOptions(o skin.Options) string {
	return strings.Join([]string{
		orDefault(o.Model, "auto"),
		orDefault(o.View, "right"),
		orDefault(o.Pose, "standing"),
		orDefault(o.HatLayer, "outer"),
		strconv.Itoa(o.Outline),
		strconv.Itoa(o.Shading),
		strings.ToLower(o.OutlineColor),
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
// prefix is stripped before comparing. "*" deliberately does NOT match: on this
// endpoint the representation is keyed by the request body, which is not part
// of an HTTP cache key, so "any current representation" is not a claim a client
// can meaningfully make - it has no way of knowing what this request would
// produce. Honouring "*" would answer 304 for a (skin, options) pair the
// client never requested, and it is also the one header value that would
// survive an etagVersion bump: a client that always sends "*" would keep stale
// pixels across a renderer upgrade. Only literal tags match.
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
