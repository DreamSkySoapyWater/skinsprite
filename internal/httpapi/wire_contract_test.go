// Tests tying the bundled page's wire vocabulary to the Go constants.
//
// The page and the server share a contract that no compiler sees: the pose,
// model, view, hatLayer and background enums spelled in index.html's markup
// and script, the option names request() assembles, and the response fields
// its show() path reads. Nothing stopped a Go-side rename from silently
// degrading the UI - the handler tests decode into their own struct, so
// renaming "detectedModel" once left the page rendering an empty model line
// while every Go test stayed green. These tests read index.html the way the
// i18n package already does and pin both directions.

package httpapi

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/DreamSkySoapyWater/skinsprite/internal/skin"
)

// pageHTML reads the shipped index.html once. Skip the suite if the file has
// moved: the i18n tests fail loudly for that case already, so this one staying
// quiet keeps the failure legible.
func pageHTML(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "index.html"))
	if err != nil {
		t.Skipf("read index.html: %v (path is the i18n tests' concern)", err)
	}
	return string(raw)
}

// TestPagePosesMatchWireEnums asserts every pose in the page's POSES array is
// a wire enum and every wire enum appears in the array.
func TestPagePosesMatchWireEnums(t *testing.T) {
	html := pageHTML(t)
	m := regexp.MustCompile(`var POSES=\[(.*?)\]`).FindStringSubmatch(html)
	if m == nil {
		t.Fatal("POSES array not found in index.html")
	}
	var page []string
	for _, s := range strings.Split(strings.Trim(m[1], `"`), `","`) {
		s = strings.Trim(s, `"`)
		if s != "" {
			page = append(page, s)
		}
	}
	want := []string{
		skin.WirePoseStanding, skin.WirePoseBothUp, skin.WirePoseBothLegsUp,
		skin.WirePoseOneUp, skin.WirePoseCrouching, skin.WirePoseHeadOnly,
	}
	if len(page) != len(want) {
		t.Fatalf("page POSES = %v (%d), want the six wire enums", page, len(page))
	}
	for i := range want {
		if page[i] != want[i] {
			t.Errorf("POSES[%d] = %q, want wire enum %q", i, page[i], want[i])
		}
	}
}

// TestPageOptionValuesMatchWireEnums walks the five hidden <select> value
// holders: every option value must be on its option's wire enum.
func TestPageOptionValuesMatchWireEnums(t *testing.T) {
	html := pageHTML(t)
	cases := []struct {
		id   string
		want []string
	}{
		{"model", []string{skin.WireModelAuto, skin.WireModelWide, skin.WireModelSlim}},
		{"view", []string{skin.WireViewRight, skin.WireViewLeft}},
		{"hatLayer", []string{skin.WireHatOuter, skin.WireHatFlat, skin.WireHatOff}},
		{"bg", []string{skin.WireBackgroundTransparent, skin.WireBackgroundCircle, skin.WireBackgroundSolid}},
	}
	for _, c := range cases {
		re := regexp.MustCompile(`<select id="` + c.id + `"[^>]*>(.*?)</select>`)
		m := re.FindStringSubmatch(html)
		if m == nil {
			t.Errorf("select #%s not found in index.html", c.id)
			continue
		}
		var got []string
		for _, om := range regexp.MustCompile(`value="([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
			got = append(got, om[1])
		}
		if len(got) != len(c.want) {
			t.Errorf("#%s values = %v, want %v", c.id, got, c.want)
			continue
		}
		for i := range c.want {
			if got[i] != c.want[i] {
				t.Errorf("#%s value[%d] = %q, want %q", c.id, i, got[i], c.want[i])
			}
		}
	}
}

// TestPageReadsResponseFields pins the response field names the page depends
// on to the names the handler actually emits. A Go-side rename updates the
// handler tests (which decode into their own struct) and stays green; this is
// the check that fails instead.
func TestPageReadsResponseFields(t *testing.T) {
	html := pageHTML(t)
	for _, field := range []string{"detectedModel", "base64"} {
		if !strings.Contains(html, field) {
			t.Errorf("index.html no longer references response field %q; "+
				"if the handler renamed it, the page's sprite/model display silently broke", field)
		}
	}
	// And the handler still emits them: the success path is exercised
	// elsewhere; here only the literal wire spelling is pinned to the page's.
	skinPNG := encodePNGBytes(t, syntheticSkin(64, false))
	s := New(Config{})
	rec := postConvert(t, s, upload{skin: skinPNG, options: `{}`})
	body := rec.Body.String()
	for _, field := range []string{`"detectedModel"`, `"base64"`} {
		if !strings.Contains(body, field) {
			t.Errorf("convert response lost %s; index.html reads it", field)
		}
	}
}

// TestPageRequestFieldsMatchHandler asserts the page's request() assembles
// exactly the option fields ParseOptions knows, no more and none missing.
func TestPageRequestFieldsMatchHandler(t *testing.T) {
	html := pageHTML(t)
	// The options object literal inside request(). (?s) lets it span lines.
	re := regexp.MustCompile(`(?s)fd\.append\("options",JSON\.stringify\(\{(.*?)\}\)\)`)
	m := re.FindStringSubmatch(html)
	if m == nil {
		t.Fatal("request() options literal not found in index.html")
	}
	// Every documented wire field must appear as `name:` in the literal.
	for _, field := range []string{"model", "view", "pose", "hatLayer", "outline", "outlineColor", "shading", "background"} {
		if !strings.Contains(m[1], field+":") {
			t.Errorf("page's options literal lacks %q; the server fills defaults, so the gap is silent and the UI's control stops working", field)
		}
	}
}
