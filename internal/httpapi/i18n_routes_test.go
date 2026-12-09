// Tests pinning the /api/i18n routes and the error envelope.
//
// There was a period when the i18n routes had no tests at all: the first-visit
// negotiation (GET /api/i18n, no segment) was dead in production - the page
// fetched the bare path, nothing answered, and the header rendered the literal
// key "ui.title". These tests pin routing, negotiation, header honesty and the
// 304 branch so that cannot silently regress again.

package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/DreamSkySoapyWater/skinsprite/internal/i18n"
)

// /api/i18n routes

// getI18n issues one GET against the i18n routes and returns the recorder.
func getI18n(t *testing.T, s *Server, path, acceptLanguage string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if acceptLanguage != "" {
		req.Header.Set("Accept-Language", acceptLanguage)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

type i18nPayload struct {
	Lang      string            `json:"lang"`
	Messages  map[string]string `json:"messages"`
	Languages []string          `json:"languages"`
	Brand     struct {
		Title string `json:"title"`
	} `json:"brand"`
}

func decodeI18n(t *testing.T, rec *httptest.ResponseRecorder) i18nPayload {
	t.Helper()
	var p i18nPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("i18n response is not JSON: %v; body = %s", err, rec.Body.String())
	}
	return p
}

// TestI18nNegotiatedRoute pins the first-visit path: GET /api/i18n (no
// segment), and its trailing-slash spelling, must resolve Accept-Language.
// This is the request the bundled page makes when neither ?lang nor
// localStorage names a language.
func TestI18nNegotiatedRoute(t *testing.T) {
	s := New(Config{})
	for _, path := range []string{"/api/i18n", "/api/i18n/"} {
		rec := getI18n(t, s, path, "zh-CN,zh;q=0.9,ja;q=0.8")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200; body = %s", path, rec.Code, rec.Body.String())
		}
		p := decodeI18n(t, rec)
		if p.Lang != string(i18n.LangZH) {
			t.Errorf("GET %s negotiated %q, want %q", path, p.Lang, i18n.LangZH)
		}
		if rec.Header().Get("Content-Language") != string(i18n.LangZH) {
			t.Errorf("GET %s Content-Language = %q, want %q", path, rec.Header().Get("Content-Language"), i18n.LangZH)
		}
	}
	// An empty Accept-Language falls back to the default language.
	rec := getI18n(t, s, "/api/i18n", "")
	if p := decodeI18n(t, rec); p.Lang != string(i18n.DefaultLang) {
		t.Errorf("no Accept-Language negotiated %q, want %q", p.Lang, i18n.DefaultLang)
	}
}

// TestI18nContentLanguageIsResolved pins header honesty: the Content-Language
// must name the language the body is actually in. An unknown tag falls back to
// the default language, so echoing the raw path segment advertised a language
// that does not exist.
func TestI18nContentLanguageIsResolved(t *testing.T) {
	s := New(Config{})
	rec := getI18n(t, s, "/api/i18n/fr", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/i18n/fr = %d, want 200", rec.Code)
	}
	p := decodeI18n(t, rec)
	if rec.Header().Get("Content-Language") != p.Lang {
		t.Errorf("Content-Language = %q but body lang = %q; the header must name the body language",
			rec.Header().Get("Content-Language"), p.Lang)
	}
	// The path value is never echoed raw: a hostile segment must not become a
	// response header.
	rec = getI18n(t, s, "/api/i18n/%3C%2Fscript%3E", "")
	if got := rec.Header().Get("Content-Language"); got == "</script>" {
		t.Error("Content-Language echoes the raw path segment")
	}
	if p := decodeI18n(t, rec); p.Lang != rec.Header().Get("Content-Language") {
		t.Errorf("Content-Language = %q but body lang = %q", rec.Header().Get("Content-Language"), p.Lang)
	}
}

// TestI18nKnownTagsAndETag covers the explicit-tag route end to end, including
// the revalidation branch the page's repeat visits rely on.
func TestI18nKnownTagsAndETag(t *testing.T) {
	s := New(Config{})
	rec := getI18n(t, s, "/api/i18n/en", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/i18n/en = %d, want 200", rec.Code)
	}
	if p := decodeI18n(t, rec); p.Lang != "en" {
		t.Errorf("body lang = %q, want en", p.Lang)
	}
	tag := rec.Header().Get("ETag")
	if tag == "" {
		t.Fatal("i18n response carries no ETag")
	}
	// Revalidation: same tag, 304, empty body.
	req := httptest.NewRequest(http.MethodGet, "/api/i18n/en", nil)
	req.Header.Set("If-None-Match", tag)
	rec304 := httptest.NewRecorder()
	s.ServeHTTP(rec304, req)
	if rec304.Code != http.StatusNotModified {
		t.Errorf("If-None-Match match = %d, want 304", rec304.Code)
	}
	if rec304.Body.Len() != 0 {
		t.Errorf("304 carried a body of %d bytes", rec304.Body.Len())
	}
	// POST must not be answered by the GET route.
	req = httptest.NewRequest(http.MethodPost, "/api/i18n/en", nil)
	recPost := httptest.NewRecorder()
	s.ServeHTTP(recPost, req)
	if recPost.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /api/i18n/en = %d, want 405", recPost.Code)
	}
}

// Error envelope: stable code + placeholder substitution

// TestErrorEnvelopeCarriesStableCode pins the machine-readable discriminator:
// prose varies with Accept-Language and with operator overrides, so clients
// switch on code, not on error.
func TestErrorEnvelopeCarriesStableCode(t *testing.T) {
	s := New(Config{})
	// A rejected skin (key srv.badSkin) must yield code "badSkin" in the
	// default language AND under an explicit Accept-Language, with different
	// prose in the two.
	rec := postConvert(t, s, upload{skin: []byte("not a png"), options: `{}`})
	assertErrorEnvelope(t, rec, http.StatusBadRequest)
	var def struct {
		OK    bool   `json:"ok"`
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &def); err != nil {
		t.Fatalf("error envelope is not JSON: %v", err)
	}
	if def.Code != "badSkin" {
		t.Errorf("code = %q, want badSkin", def.Code)
	}
	body, ct := buildMultipart(t, upload{skin: []byte("not a png"), options: `{}`})
	req := httptest.NewRequest(http.MethodPost, "/api/convert", bytes.NewReader(body))
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	recEN := httptest.NewRecorder()
	s.ServeHTTP(recEN, req)
	var enUS struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(recEN.Body.Bytes(), &enUS); err != nil {
		t.Fatalf("error envelope is not JSON: %v", err)
	}
	if enUS.Code != "badSkin" {
		t.Errorf("code under Accept-Language: en = %q, want badSkin", enUS.Code)
	}
	if enUS.Error == def.Error {
		t.Errorf("prose did not follow Accept-Language: %q in both", enUS.Error)
	}
}

// TestTooLargeMessageNamesTheConfiguredLimit pins the {n} substitution: the
// catalogue promises "{n} = byte limit", and a literal "{n}" reaching a
// visitor is the defect that shipped once. A server built with a non-default
// cap must report THAT cap, not a constant.
func TestTooLargeMessageNamesTheConfiguredLimit(t *testing.T) {
	const cap = 4096
	s := New(Config{MaxUpload: cap})
	rec := postConvert(t, s, upload{skin: bytes.Repeat([]byte{0x89}, cap+1), options: `{}`})
	assertErrorEnvelope(t, rec, http.StatusBadRequest)
	var env struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("error envelope is not JSON: %v", err)
	}
	if env.Code != "tooLarge" {
		t.Errorf("code = %q, want tooLarge", env.Code)
	}
	if !strings.Contains(env.Error, strconv.Itoa(cap)) {
		t.Errorf("error %q does not name the configured limit %d; {n} was not substituted", env.Error, cap)
	}
	if strings.Contains(env.Error, "{n}") {
		t.Errorf("error %q still carries the literal {n} placeholder", env.Error)
	}
}
