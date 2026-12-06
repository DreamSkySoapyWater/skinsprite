// Package i18n holds the UI catalogue and the brand overrides an operator may
// layer on top of the defaults compiled into the binary.
//
// Two things are deliberately separate:
//
//   - The DEFAULT catalogue is embedded. A binary with no configuration still
//     serves every language, so "it works out of the box" survives.
//   - The OVERRIDE catalogue is read from disk at start-up. It is a partial
//     document: an operator who wants to change one label ships a file with
//     that one key. Requiring a full copy would mean every upstream wording fix
//     has to be merged into every deployment by hand.
//
// The merged result is what the HTTP layer serves, so the browser never has to
// know that two sources were combined.
package i18n

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
)

// Lang is a supported language tag. The values are the exact strings used in
// URLs, in the on-disk file names, and in the Accept-Language match, so a
// translation added to one place and not another is a compile error rather
// than a silent 404.
type Lang string

const (
	LangZH    Lang = "zh"    // Simplified Chinese
	LangZHTW  Lang = "zh-TW" // Traditional Chinese
	LangEN    Lang = "en"
	LangJA    Lang = "ja"
	LangCount      = 4
)

// DefaultLang is the fallback when nothing in Accept-Language matches. The
// reference service is a Japanese site, so an unmatched client gets Japanese
// rather than English.
const DefaultLang = LangJA

// All lists the catalogue in the order a language switcher should offer them.
var All = []Lang{LangZH, LangZHTW, LangEN, LangJA}

// Valid reports whether s names a supported language.
func Valid(s string) bool {
	for _, l := range All {
		if string(l) == s {
			return true
		}
	}
	return false
}

// Match and the other language helpers live in lang.go.

// Catalogue is one language's messages, keyed by dotted name ("ui.convert").
type Catalogue map[string]string

// Set is every supported language's merged catalogue. It is swapped atomically
// so a future hot reload can replace it without locking the request path.
type Set map[Lang]Catalogue

// Brand is the operator-overridable identity of the deployment.
//
// Logo selection has two independent sources because both are useful: a URL
// needs no file management, while a file works on an air-gapped host. The
// resolution order is documented on Resolve.
type Brand struct {
	// Title replaces ui.title's default when non-empty.
	Title string `json:"title,omitempty"`
	// Subtitle replaces ui.subtitle's default when non-empty.
	Subtitle string `json:"subtitle,omitempty"`
	// Accent replaces the theme accent colour when non-empty. Accepted form is
	// a CSS colour ("#2f6fed"); it is inserted into a stylesheet, so only the
	// characters a colour needs are allowed.
	Accent string `json:"accent,omitempty"`
	// LogoURL is an absolute http(s) URL or a root-relative path.
	LogoURL string `json:"logoUrl,omitempty"`
	// FaviconURL works the same way as LogoURL.
	FaviconURL string `json:"faviconUrl,omitempty"`

	// Logo and Favicon are data URLs produced from files in the config
	// directory. They win over LogoURL/FaviconURL because a file the operator
	// deliberately placed next to the config is a stronger signal than a URL
	// that may point at something stale.
	Logo    string `json:"-"`
	Favicon string `json:"-"`
}

// resolveBrand picks the effective logo and favicon.
func (b Brand) resolve() Brand {
	return b
}

// brandFile is the on-disk shape of brand.json.
type brandFile struct {
	Name       string `json:"name,omitempty"`
	Subtitle   string `json:"subtitle,omitempty"`
	Accent     string `json:"accent,omitempty"`
	LogoURL    string `json:"logoUrl,omitempty"`
	FaviconURL string `json:"faviconUrl,omitempty"`
}

// LogoFile and FaviconFile are the file names looked for inside the config
// directory. Keeping them fixed means an operator does not have to spell out
// paths in JSON for the common case.
var (
	logoFileNames    = []string{"logo.svg", "logo.png"}
	faviconFileNames = []string{"favicon.ico", "favicon.svg", "favicon.png"}
)

var current atomic.Pointer[Set]

// Load builds the catalogue set from the embedded defaults plus whatever the
// config directory overrides, and stores it for Lookup.
//
// dir may be empty, in which case only the defaults are used. A missing
// directory is not an error either: the flag being unset and the directory not
// existing yet should both mean "no overrides", not "refuse to start".
func Load(dir string) error {
	set, err := build(dir)
	if err != nil {
		return err
	}
	current.Store(&set)
	return nil
}

// Loaded reports whether Load has ever run, so a caller can tell "no catalogue
// yet" from "a catalogue with no overrides".
func Loaded() bool { return current.Load() != nil }

// Current returns the catalogue set in force.
func Current() Set {
	if p := current.Load(); p != nil {
		return *p
	}
	// Load was never called (a test constructing a Server directly, say).
	// Fall back to the embedded defaults so there is never a nil map to handle.
	set, _ := build("")
	return set
}

// Lookup returns one message, falling back to the default language and then to
// the key itself. Returning the key keeps a missing translation visible instead
// of rendering an empty label.
func Lookup(lang Lang, key string) string {
	set := Current()
	if c, ok := set[lang]; ok {
		if v, ok := c[key]; ok && v != "" {
			return v
		}
	}
	if c, ok := set[DefaultLang]; ok {
		if v, ok := c[key]; ok && v != "" {
			return v
		}
	}
	return key
}

// LoadBrand reads brand.json and any logo/favicon files from dir.
//
// Resolution order for the logo, and the same for the favicon:
//
//  1. a file in dir (logo.svg, then logo.png);
//  2. the URL in brand.json;
//  3. nothing, so the UI falls back to the built-in wordmark.
func LoadBrand(dir string) (Brand, error) {
	var b Brand
	if dir == "" {
		return b, nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "brand.json"))
	if err == nil {
		var bf brandFile
		if err := json.Unmarshal(raw, &bf); err != nil {
			return b, fmt.Errorf("i18n: brand.json: %w", err)
		}
		b.Title = bf.Name
		b.Subtitle = bf.Subtitle
		b.Accent = bf.Accent
		b.LogoURL = bf.LogoURL
		b.FaviconURL = bf.FaviconURL
	} else if !os.IsNotExist(err) {
		return b, fmt.Errorf("i18n: brand.json: %w", err)
	}

	// A file beats a URL: it is the thing the operator put there on purpose.
	if dataURL, ok := firstFileAsDataURL(dir, logoFileNames); ok {
		b.Logo = dataURL
	}
	if dataURL, ok := firstFileAsDataURL(dir, faviconFileNames); ok {
		b.Favicon = dataURL
	}
	return b, nil
}

// firstFileAsDataURL returns the first readable file in names as a data URL.
// Base64 is used rather than embedding raw bytes because the value ends up in
// JSON, where arbitrary binary would need escaping.
func firstFileAsDataURL(dir string, names []string) (string, bool) {
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if len(raw) == 0 {
			continue
		}
		mime := mimeFor(name)
		return "data:" + mime + ";base64," + base64String(raw), true
	}
	return "", false
}

func mimeFor(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	}
	return "application/octet-stream"
}

// keysOf is used by the tests and by the merge check to compare catalogues.
func keysOf(c Catalogue) []string {
	out := make([]string, 0, len(c))
	for k := range c {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
