// Command renderfmt renders a Minecraft skin to a sprite PNG with the same
// options the parity capture used, so the result can be diffed against the
// reference's output.
//
// It runs the FULL production decode -> render path. That matters: DecodeSkin
// applies the reference's 12% Rec.601 desaturation to the skin before the
// compositor samples it, so a harness that decodes with image.Decode instead
// returns undessaturated colours and every textured comparison is wrong by a
// small per-channel amount. That mistake made an earlier textured run report
// 82% agreement on a renderer that was in fact correct.
package main

import (
	"flag"
	"fmt"
	"image/png"
	"os"

	"github.com/DreamSkySoapyWater/skinsprite/internal/skin"
)

func main() {
	in := flag.String("in", "", "input skin PNG (64x64)")
	pose := flag.String("pose", "standing", "pose: standing|both-up|both-legs-up|one-up|crouching|head-only")
	out := flag.String("out", "", "output sprite PNG")
	view := flag.String("view", "right", "view: right|left")
	hat := flag.String("hat", "off", "hatLayer: off|flat|outer")
	shading := flag.Int("shading", 0, "shading 0..100 (capture uses 0, where every AO tier is exactly 1.0)")
	flag.Parse()

	if *in == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: renderfmt -in skin.png -pose standing -out sprite.png")
		os.Exit(2)
	}

	f, err := os.Open(*in)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()

	// DecodeSkin is the production path: it validates the header, normalises to
	// NRGBA, decimates 128x128 inputs, and applies the measured desaturation.
	px, _, _, err := skin.DecodeSkin(f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "decode: %v\n", err)
		os.Exit(1)
	}

	opts, err := skin.ParseOptions([]byte(fmt.Sprintf(
		`{"model":"wide","pose":%q,"view":%q,"hatLayer":%q,"background":{"mode":"transparent"},"outline":0,"shading":%d}`,
		*pose, *view, *hat, *shading)))
	if err != nil {
		fmt.Fprintf(os.Stderr, "options: %v\n", err)
		os.Exit(1)
	}

	dst, _, err := skin.Render(px, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "render: %v\n", err)
		os.Exit(1)
	}

	o, err := os.Create(*out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create: %v\n", err)
		os.Exit(1)
	}
	defer o.Close()
	if err := png.Encode(o, dst); err != nil {
		fmt.Fprintf(os.Stderr, "encode: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("%s %dx%d -> %s\n", *pose, dst.Bounds().Dx(), dst.Bounds().Dy(), *out)
}
