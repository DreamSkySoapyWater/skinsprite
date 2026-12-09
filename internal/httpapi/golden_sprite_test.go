// Tests pinning the compositor's pixels behind the etagVersion discipline.
//
// etagVersion in handler.go is a comment-only rule, and git history shows it
// was already missed by published pixel-changing commits: clients of those
// builds could revalidate to stale 304s forever. These tests are the
// enforcement that comment asked for - they fail whenever the default render
// changes, forcing the version bump at review time.

package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"testing"

	"github.com/DreamSkySoapyWater/skinsprite/internal/skin"
)

// goldenSpriteSHA is the sha256 of the PIXELS (not the PNG bytes) of
// syntheticSkin(64, false) rendered with the shipped defaults: every option
// unset, so all enums take their first value and no outline is drawn.
//
// When this test fails after a legitimate renderer change: take the hash
// printed in the failure message, paste it here, AND bump etagVersion in
// handler.go in the same commit. A pixel change without the bump leaves old
// clients on stale 304s forever.
// Recorded 2026-12-10, when the enforcement test was introduced. It pins the
// compositor as of etagVersion "skinsprite/2".
const goldenSpriteSHA = "4aadab688b80a0bc4bd4dbc691601a502b703842433efa988280be690e3a3b1f"

func TestGoldenSpritePixels(t *testing.T) {
	px, _, _, err := skin.DecodeSkin(bytes.NewReader(encodePNGBytes(t, syntheticSkin(64, false))))
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	defer skin.Release(px)
	sprite, _, err := skin.Render(px, skin.Options{})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	sum := spritePixelSHA(sprite)
	if goldenSpriteSHA == "SHA-PENDING-FIRST-RUN" {
		t.Fatalf("goldenSpriteSHA has not been recorded yet; the current value is %q - "+
			"paste it into golden_sprite_test.go, bumping etagVersion if pixels changed deliberately", sum)
	}
	if sum != goldenSpriteSHA {
		t.Fatalf("compositor pixels changed: got sha256 %q, want %q. "+
			"If this change is deliberate, update goldenSpriteSHA AND bump etagVersion in handler.go, "+
			"otherwise clients holding the old tag revalidate to stale 304s forever", sum, goldenSpriteSHA)
	}
}

// spritePixelSHA hashes an NRGBA image's pixels row by row.
func spritePixelSHA(img *image.NRGBA) string {
	b := img.Bounds()
	buf := make([]byte, 0, b.Dx()*b.Dy()*4)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			buf = append(buf, c.R, c.G, c.B, c.A)
		}
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:])
}
