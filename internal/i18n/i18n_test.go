package i18n

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestCatalogueKeyParity is the guard that keeps four translations from drifting.
//
// Every language must define exactly the same keys as the reference set. A
// missing key falls back to the default language at runtime, which is a
// reasonable end-user experience but hides the omission during development;
// this test turns it into a build failure instead.
func TestCatalogueKeyParity(t *testing.T) {
	set, err := build("")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	ref := keysOf(set[DefaultLang])
	if len(ref) == 0 {
		t.Fatal("default catalogue is empty")
	}
	refSet := make(map[string]bool, len(ref))
	for _, k := range ref {
		refSet[k] = true
	}

	for _, lang := range All {
		got := keysOf(set[lang])
		if len(got) == 0 {
			t.Errorf("%s: catalogue is empty", lang)
			continue
		}
		for _, k := range got {
			if !refSet[k] {
				t.Errorf("%s has key %q that %s does not", lang, k, DefaultLang)
			}
		}
		have := make(map[string]bool, len(got))
		for _, k := range got {
			have[k] = true
		}
		for _, k := range ref {
			if !have[k] {
				t.Errorf("%s is missing key %q", lang, k)
			}
		}
	}
}

// TestCatalogueValuesAreNonEmpty rejects a translation that exists but is blank,
// which would render as an invisible label rather than a visible mistake.
func TestCatalogueValuesAreNonEmpty(t *testing.T) {
	set, err := build("")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	for _, lang := range All {
		for k, v := range set[lang] {
			if v == "" {
				t.Errorf("%s: key %q is empty", lang, k)
			}
		}
	}
}

// TestMatch pins the Accept-Language behaviour, including the Chinese split,
// because "zh" defaulting to Simplified while "zh-TW" gets Traditional is the
// one place a wrong guess is immediately visible to a reader.
func TestMatch(t *testing.T) {
	cases := []struct {
		header string
		want   Lang
	}{
		{"", DefaultLang},
		{"ja", LangJA},
		{"ja-JP,ja;q=0.9", LangJA},
		{"en-US,en;q=0.9", LangEN},
		{"zh", LangZH},
		{"zh-CN", LangZH},
		{"zh-Hans", LangZH},
		{"zh-SG", LangZH},
		{"zh-TW", LangZHTW},
		{"zh-HK", LangZHTW},
		{"zh-Hant", LangZHTW},
		{"fr-FR,de;q=0.8", DefaultLang},
		{"fr, zh-TW;q=0.9", LangZHTW},
		{"de-DE,zh;q=0.9", LangZH},
	}
	for _, c := range cases {
		if got := Match(c.header); got != c.want {
			t.Errorf("Match(%q) = %q, want %q", c.header, got, c.want)
		}
	}
}

// TestLookupFallsBackToDefault covers the case an operator creates by
// overriding only one language: the others must keep working.
func TestLookupFallsBackToDefault(t *testing.T) {
	if err := Load(""); err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Lookup(DefaultLang, "srv.badSkin")
	if want == "" || want == "srv.badSkin" {
		t.Fatalf("default lookup returned %q", want)
	}
	// An unknown key returns the key itself, so a missing translation is
	// visible in the UI instead of rendering as nothing.
	if got := Lookup(LangEN, "no.such.key"); got != "no.such.key" {
		t.Errorf("unknown key = %q, want the key back", got)
	}
}

// TestOverrideMerges checks the operator path: a partial file replaces the keys
// it names and leaves the rest alone.
func TestOverrideMerges(t *testing.T) {
	dir := t.TempDir()
	override := map[string]string{"btn.convert": "Go!"}
	raw, _ := json.Marshal(override)
	if err := os.WriteFile(filepath.Join(dir, "en.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	set, err := build(dir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if got := set[LangEN]["btn.convert"]; got != "Go!" {
		t.Errorf("override not applied: btn.convert = %q", got)
	}
	// A key the override did not mention must keep its shipped value.
	if got := set[LangEN]["btn.save"]; got != "Save PNG" {
		t.Errorf("untouched key changed: btn.save = %q", got)
	}
	// Other languages must be unaffected by an en.json override.
	if got := set[LangJA]["btn.convert"]; got != "変換" {
		t.Errorf("other language changed: ja btn.convert = %q", got)
	}
}

// TestOverrideRejectsUnknownKey turns a typo into a start-up error. Silently
// ignoring it would leave the operator staring at a UI that never changed.
func TestOverrideRejectsUnknownKey(t *testing.T) {
	dir := t.TempDir()
	raw, _ := json.Marshal(map[string]string{"btn.convert": "Go!", "btn.typoo": "x"})
	if err := os.WriteFile(filepath.Join(dir, "en.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := build(dir); err == nil {
		t.Fatal("build accepted an unknown key")
	}
}

// TestSanitizeAccentAndURL keeps the two values that reach the DOM from
// carrying anything but what they are for.
func TestSanitizeAccentAndURL(t *testing.T) {
	ok := []string{"#2f6fed", "rgb(47,111,237)", "hsl(215, 83%, 56%)", "#fff"}
	for _, s := range ok {
		if got := sanitizeAccent(s); got != s {
			t.Errorf("sanitizeAccent(%q) = %q, want it kept", s, got)
		}
	}
	bad := []string{
		"red}</style><script>alert(1)</script>",
		"#fff\" onload=\"x",
		"url(javascript:alert(1))",
	}
	for _, s := range bad {
		if got := sanitizeAccent(s); got != "" {
			t.Errorf("sanitizeAccent(%q) = %q, want it rejected", s, got)
		}
	}

	urls := map[string]string{
		"https://example.com/a.png": "https://example.com/a.png",
		"http://example.com/a.png":  "http://example.com/a.png",
		"/static/logo.svg":          "/static/logo.svg",
		"javascript:alert(1)":       "",
		"//evil.example/x.png":      "",
		"data:image/png;base64,AAA": "",
	}
	for in, want := range urls {
		if got := sanitizeURL(in); got != want {
			t.Errorf("sanitizeURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestLoadBrandFileBeatsURL pins the resolution order documented on LoadBrand.
func TestLoadBrandFileBeatsURL(t *testing.T) {
	dir := t.TempDir()
	bf, _ := json.Marshal(brandFile{Name: "Acme", LogoURL: "https://example.com/l.png"})
	if err := os.WriteFile(filepath.Join(dir, "brand.json"), bf, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logo.svg"), []byte("<svg/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := LoadBrand(dir)
	if err != nil {
		t.Fatalf("LoadBrand: %v", err)
	}
	if b.Title != "Acme" {
		t.Errorf("title = %q", b.Title)
	}
	if b.Logo == "" {
		t.Error("logo file was not turned into a data URL")
	}
	// The URL is still recorded, but the payload prefers the file.
	if b.LogoURL == "" {
		t.Error("logoUrl lost")
	}
}

// TestLoadBrandMissingDirIsNotAnError: -i18n-dir unset and -i18n-dir pointing at
// a directory that does not exist yet must both mean "no overrides".
func TestLoadBrandMissingDirIsNotAnError(t *testing.T) {
	if _, err := LoadBrand(""); err != nil {
		t.Errorf("empty dir: %v", err)
	}
	if _, err := LoadBrand(filepath.Join(t.TempDir(), "nope")); err != nil {
		t.Errorf("missing dir: %v", err)
	}
}

// TestPayloadForUnknownLangFallsBack keeps a stale URL rendering instead of 404.
func TestPayloadForUnknownLangFallsBack(t *testing.T) {
	if err := Load(""); err != nil {
		t.Fatal(err)
	}
	p := PayloadFor(Lang("zh-Hant"), Brand{})
	if p.Lang != string(DefaultLang) {
		t.Errorf("lang = %q, want %q", p.Lang, DefaultLang)
	}
	if len(p.Messages) == 0 {
		t.Error("no messages")
	}
	if len(p.Languages) != LangCount {
		t.Errorf("languages = %v", p.Languages)
	}
}
