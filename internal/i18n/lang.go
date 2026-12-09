// Language matching and the JSON documents the browser consumes.

package i18n

import (
	"strings"
)

// Match implements the Accept-Language rules this service needs: a best-effort
// match on the primary subtag, with zh-TW / zh-HK / zh-MO / zh-Hant resolved to
// Traditional and every other Chinese tag to Simplified.
//
// It is deliberately NOT a full RFC 4647 implementation: quality values are
// ignored and the first recognised tag wins. The header comes from a browser
// choosing among four languages, so treating it as a preference list rather
// than a ranked negotiation is sufficient and far easier to reason about.
func Match(acceptLanguage string) Lang {
	if acceptLanguage == "" {
		return DefaultLang
	}
	for _, part := range strings.Split(acceptLanguage, ",") {
		tag := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if tag == "" {
			continue
		}
		lower := strings.ToLower(tag)
		switch {
		case lower == "zh-tw", lower == "zh-hk", lower == "zh-mo",
			lower == "zh", strings.HasPrefix(lower, "zh-hant"):
			// Bare "zh" is Simplified: the overwhelmingly common case is a
			// mainland client that did not send a region subtag.
			if lower == "zh" {
				return LangZH
			}
			return LangZHTW
		case strings.HasPrefix(lower, "zh-hans"), strings.HasPrefix(lower, "zh-cn"),
			strings.HasPrefix(lower, "zh-sg"):
			return LangZH
		case strings.HasPrefix(lower, "zh"):
			return LangZHTW
		case strings.HasPrefix(lower, "ja"):
			return LangJA
		case strings.HasPrefix(lower, "en"):
			return LangEN
		}
	}
	return DefaultLang
}

// Payload is what GET /api/i18n/{lang} returns: the merged catalogue plus the
// brand the operator configured.
//
// The browser needs both in one round trip. Splitting them would either add a
// request or let the page render with the title set but the labels missing.
type Payload struct {
	Lang     string            `json:"lang"`
	Messages map[string]string `json:"messages"`
	Brand    PayloadBrand      `json:"brand"`
	// Languages lists the tags the switcher should offer, in display order.
	Languages []string `json:"languages"`
	// MaxUpload is the effective skin-size cap in bytes. The page's own
	// pre-check and its error copy follow THIS value: the numbers used to be
	// hardcoded in the HTML, so raising -max-upload server-side changed
	// nothing for a bundled-UI visitor. 0 means "unknown" and lets the page
	// keep its fallback.
	MaxUpload int64 `json:"maxUpload,omitempty"`
}

// PayloadBrand is the wire shape of the brand overrides. Empty fields are
// omitted so the browser's own defaults apply.
type PayloadBrand struct {
	Title      string `json:"title,omitempty"`
	Subtitle   string `json:"subtitle,omitempty"`
	Accent     string `json:"accent,omitempty"`
	Logo       string `json:"logo,omitempty"`
	Favicon    string `json:"favicon,omitempty"`
	LogoURL    string `json:"logoUrl,omitempty"`
	FaviconURL string `json:"faviconUrl,omitempty"`
}

// PayloadFor assembles the document for one language. An unsupported lang
// resolves to the default rather than erroring: a stale bookmark to /zh-Hant/
// should show the UI, not a 404.
//
// maxUpload feeds the page's own size gate; 0 omits the field and the page
// keeps its built-in fallback.
func PayloadFor(lang Lang, brand Brand, maxUpload int64) Payload {
	if !Valid(string(lang)) {
		lang = DefaultLang
	}
	msgs := Current()[lang]
	if msgs == nil {
		msgs = Current()[DefaultLang]
	}
	langs := make([]string, len(All))
	for i, l := range All {
		langs[i] = string(l)
	}
	return Payload{
		Lang:      string(lang),
		Messages:  msgs,
		Languages: langs,
		MaxUpload: maxUpload,
		Brand: PayloadBrand{
			Title:      brand.Title,
			Subtitle:   brand.Subtitle,
			Accent:     sanitizeAccent(brand.Accent),
			Logo:       brand.Logo,
			Favicon:    brand.Favicon,
			LogoURL:    sanitizeURL(brand.LogoURL),
			FaviconURL: sanitizeURL(brand.FaviconURL),
		},
	}
}

// sanitizeAccent allows only the characters a CSS colour needs. The value is
// written into a <style> block, so anything that could close the tag or start a
// declaration must not survive.
func sanitizeAccent(s string) string {
	if s == "" || len(s) > 32 {
		return ""
	}
	for _, r := range s {
		ok := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') || r == '#' || r == '(' || r == ')' ||
			r == ',' || r == '.' || r == ' ' || r == '%'
		if !ok {
			return ""
		}
	}
	return s
}

// sanitizeURL allows an absolute http(s) URL or a root-relative path, and
// nothing else. A javascript: URL assigned to an <img src> is harmless today but
// becomes a problem the moment the same value reaches an href.
func sanitizeURL(s string) string {
	if s == "" || len(s) > 2048 {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return s
	}
	if strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") {
		return s
	}
	return ""
}
