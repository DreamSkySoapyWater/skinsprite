package skin

import "testing"

// The tests in this file check the invariants that are actually true of a
// Minecraft skin layout. Several of the obvious-sounding claims are false and
// are deliberately not asserted:
//
//   - the 12 blocks do NOT cover the 64x64 texture: their areas sum to 3840,
//     not 4096 (asserted below, together with the exact dead strip);
//   - the six faces of a block do NOT fill the block: they leave two d x d
//     corner squares unused;
//   - slim is NOT wide with the arms shifted: the arm blocks only get narrower,
//     so slim additionally strands columns of texels that wide uses.

// texel is a texture coordinate, used as a map key.
type texel struct{ x, y int }

// mustParts returns the layout for model, failing the test unless it has the
// 12 rows the format requires.
func mustParts(t *testing.T, model Model) []Part {
	t.Helper()
	parts := Parts(model)
	if len(parts) != numLayoutRows {
		t.Fatalf("Parts(%v) returned %d parts, want %d", model, len(parts), numLayoutRows)
	}
	return parts
}

// inRect reports whether texel (x, y) lies in r. Rects are half-open:
// x in [r.X, r.X+r.W), y in [r.Y, r.Y+r.H).
func inRect(r Rect, x, y int) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// rasterize calls fn for every texel of r.
func rasterize(r Rect, fn func(x, y int)) {
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			fn(x, y)
		}
	}
}

// ownerMap returns, for every texel of the 64x64 texture, the index of the block
// covering it, or -1. It fails the test if any block leaves the texture or if
// two blocks share a texel.
func ownerMap(t *testing.T, model Model, parts []Part) [64][64]int {
	t.Helper()
	var owner [64][64]int
	for y := range owner {
		for x := range owner[y] {
			owner[y][x] = -1
		}
	}
	for i, p := range parts {
		box := p.Box()
		if box.W != 2*p.W+2*p.D || box.H != p.H+p.D {
			t.Fatalf("%v %s: Box() = %dx%d, want %dx%d",
				model, p.Name, box.W, box.H, 2*p.W+2*p.D, p.H+p.D)
		}
		rasterize(box, func(x, y int) {
			if x < 0 || x >= 64 || y < 0 || y >= 64 {
				t.Fatalf("%v %s: box texel (%d,%d) leaves the 64x64 texture",
					model, p.Name, x, y)
			}
			if prev := owner[y][x]; prev >= 0 {
				t.Fatalf("%v: texel (%d,%d) is shared by %s and %s",
					model, x, y, parts[prev].Name, p.Name)
			}
			owner[y][x] = i
		})
	}
	return owner
}

// surfaceArea is the skin-texture surface of a part box: 2wd + 2dh + 2wh.
func surfaceArea(p Part) int {
	return 2*p.W*p.D + 2*p.D*p.H + 2*p.W*p.H
}

// TestPartsRowTable pins the 12 rows to the documented (u, v, w, h, d). This is
// the only test that repeats the table literally; everything else derives its
// expectations from geometry or from the independently measured face table in
// docs/sprite-compositing-math.md.
func TestPartsRowTable(t *testing.T) {
	type row struct {
		name          string
		u, v, w, h, d int
		overlay       bool
	}
	want := []row{
		{"head", 0, 0, 8, 8, 8, false},
		{"head_overlay", 32, 0, 8, 8, 8, true},
		{"body", 16, 16, 8, 12, 4, false},
		{"body_overlay", 16, 32, 8, 12, 4, true},
		{"right_arm", 40, 16, 4, 12, 4, false},
		{"right_arm_overlay", 40, 32, 4, 12, 4, true},
		{"left_arm", 32, 48, 4, 12, 4, false},
		{"left_arm_overlay", 48, 48, 4, 12, 4, true},
		{"right_leg", 0, 16, 4, 12, 4, false},
		{"right_leg_overlay", 0, 32, 4, 12, 4, true},
		{"left_leg", 16, 48, 4, 12, 4, false},
		{"left_leg_overlay", 0, 48, 4, 12, 4, true},
	}

	parts := mustParts(t, ModelWide)
	if len(parts) != len(want) {
		t.Fatalf("got %d parts, want %d", len(parts), len(want))
	}
	for i, w := range want {
		got := parts[i]
		if got.Name != w.name || got.U != w.u || got.V != w.v ||
			got.W != w.w || got.H != w.h || got.D != w.d || got.Overlay != w.overlay {
			t.Errorf("row %d = %+v, want %s (%d,%d,%d,%d,%d) overlay=%v",
				i, got, w.name, w.u, w.v, w.w, w.h, w.d, w.overlay)
		}
	}

	// Every base part must be immediately followed by a matching overlay part,
	// agreeing with it on H and D (only W can differ, and only for slim arms).
	for i := 0; i < len(parts); i += 2 {
		base, ov := parts[i], parts[i+1]
		if base.Overlay || !ov.Overlay {
			t.Errorf("rows %d,%d = %q,%q: want a base part followed by its overlay",
				i, i+1, base.Name, ov.Name)
		}
		if ov.Name != base.Name+"_overlay" {
			t.Errorf("row %d is %q, want %q", i+1, ov.Name, base.Name+"_overlay")
		}
		if ov.H != base.H || ov.D != base.D {
			t.Errorf("%s: overlay H,D = %d,%d, want %d,%d (same box as its base)",
				base.Name, ov.H, ov.D, base.H, base.D)
		}
	}
}

// TestPartsBoxesDisjoint is the real structural claim about the layout: the 12
// bounding boxes of size (2w+2d) x (h+d) at (u,v) are pairwise disjoint, sharing
// zero texels, in both models.
func TestPartsBoxesDisjoint(t *testing.T) {
	for _, model := range []Model{ModelWide, ModelSlim} {
		parts := mustParts(t, model)
		owner := ownerMap(t, model, parts)
		seen := make(map[int]bool, len(parts))
		for y := range owner {
			for x := range owner[y] {
				if i := owner[y][x]; i >= 0 {
					seen[i] = true
				}
			}
		}
		if len(seen) != len(parts) {
			t.Errorf("%v: only %d of %d blocks own any texel", model, len(seen), len(parts))
		}
	}
}

// TestPartsAreaSumAndDeadStrip asserts the arithmetic that is actually true: the
// 12 block areas sum to 3840, not 4096. In the wide model the 256 uncovered
// texels are exactly one rectangle, x=[56,63], y=[16,47] -- an 8x32 strip that
// belongs to no part. Full coverage is false and is not asserted.
func TestPartsAreaSumAndDeadStrip(t *testing.T) {
	const wantArea = 3840

	deadStrip := Rect{X: 56, Y: 16, W: 8, H: 32}

	for _, model := range []Model{ModelWide, ModelSlim} {
		parts := mustParts(t, model)

		area := 0
		for _, p := range parts {
			area += p.Box().W * p.Box().H
		}
		if area >= 64*64 {
			t.Errorf("%v: block area sum = %d, must be below full coverage 4096", model, area)
		}
		if model == ModelWide && area != wantArea {
			t.Errorf("wide: block area sum = %d, want %d (a 64x64 texture is 4096; the layout does not cover it)",
				area, wantArea)
		}

		// The strip must be dead in both models: slim only removes texels, it
		// never covers a texel wide leaves dead.
		rasterize(deadStrip, func(x, y int) {
			for _, p := range parts {
				if inRect(p.Box(), x, y) {
					t.Fatalf("%v: dead-strip texel (%d,%d) is covered by %s", model, x, y, p.Name)
				}
			}
		})

		if model != ModelWide {
			continue
		}

		// In wide, the strip is the *entire* complement of the layout.
		uncovered := 0
		for y := 0; y < 64; y++ {
			for x := 0; x < 64; x++ {
				covered := false
				for _, p := range parts {
					if inRect(p.Box(), x, y) {
						covered = true
						break
					}
				}
				if covered {
					continue
				}
				uncovered++
				if !inRect(deadStrip, x, y) {
					t.Errorf("wide: uncovered texel (%d,%d) is outside the dead strip x=[56,63], y=[16,47]", x, y)
				}
			}
		}
		if want := deadStrip.W * deadStrip.H; uncovered != want {
			t.Errorf("wide: %d uncovered texels, want exactly %d (the strip x=[56,63], y=[16,47])",
				uncovered, want)
		}
		if got := 64*64 - uncovered; got != area {
			t.Errorf("wide: block area %d does not equal texture minus dead strip %d", area, got)
		}
	}
}

// TestPartsFaceTexelDimensionGate checks the per-layer total of usable face
// texels: 1632 for wide and 1568 for slim, summed over the six base-layer parts
// (the overlay shells are not sampled as body surface).
//
// This check is an order-independent sum of box surface areas, therefore it is
// blind to all 72 x/y coordinates, to w<->h swaps and to permutations of the six
// faces. It is a dimension gate, not proof of correctness. The coordinatesensitive
// claims live in TestPartsBoxesDisjoint, TestPartsAreaSumAndDeadStrip,
// TestPartsDocumentedFaces and TestPartsFaceEquations.
func TestPartsFaceTexelDimensionGate(t *testing.T) {
	const (
		wantWide = 1632
		wantSlim = 1568
	)

	faceTexels := func(parts []Part) int {
		total := 0
		for _, p := range parts {
			if p.Overlay {
				continue
			}
			total += surfaceArea(p)
		}
		return total
	}

	for _, tc := range []struct {
		model Model
		want  int
	}{
		{ModelWide, wantWide},
		{ModelSlim, wantSlim},
	} {
		if got := faceTexels(mustParts(t, tc.model)); got != tc.want {
			t.Errorf("%v: base-layer face texels = %d, want %d", tc.model, got, tc.want)
		}
	}

	// The slim reduction is exactly the two base-layer arms losing one texel of
	// width each: per arm 2wd + 2dh + 2wh loses 2d (front/back) + 2h (up/down).
	if diff, want := wantWide-wantSlim, 2*(2*4+2*12); diff != want {
		t.Errorf("wide-slim face texel difference = %d, want %d", diff, want)
	}
}

// TestPartsSlimDeadColumns checks the texels slim strands beyond the shared dead
// strip. Narrowing an arm block from w=4 to w=3 shrinks its box by 2 texels at
// the block's right edge, because U and D do not move. There are three such
// columns, not the two a casual reading of the table suggests:
//
//   - right_arm and right_arm_overlay both start at u=40, so both end at x=54
//     instead of 56: x=54 and x=55 go dead over v=16..47;
//   - left_arm starts at u=32, so it ends at x=46 instead of 48: x=46 and x=47
//     go dead over v=48..63;
//   - left_arm_overlay starts at u=48, so it ends at x=62 instead of 64: x=62
//     and x=63 go dead over v=48..63 (they were already dead at v=16..47, being
//     inside the shared strip).
func TestPartsSlimDeadColumns(t *testing.T) {
	wide := mustParts(t, ModelWide)
	slim := mustParts(t, ModelSlim)

	// covered reports whether parts covers texel (x, y).
	covered := func(parts []Part, x, y int) bool {
		for _, p := range parts {
			if inRect(p.Box(), x, y) {
				return true
			}
		}
		return false
	}

	// A "transitioned" column is live in wide and dead in slim over [yFrom,yTo).
	checkColumns := func(t *testing.T, cols []int, yFrom, yTo int) {
		t.Helper()
		for _, x := range cols {
			for y := yFrom; y < yTo; y++ {
				if !covered(wide, x, y) {
					t.Errorf("wide: x=%d y=%d is dead, expected it to be inside an arm block", x, y)
				}
				if covered(slim, x, y) {
					t.Errorf("slim: x=%d y=%d is live, expected slim to strand it", x, y)
				}
			}
		}
	}

	// right arm base (v=16..31) + overlay (v=32..47): box height h+d = 16 each.
	checkColumns(t, []int{54, 55}, 16, 32+12+4)
	// left arm base sits at v=48, h+d=16.
	checkColumns(t, []int{46, 47}, 48, 64)
	// left arm overlay also sits at v=48.
	checkColumns(t, []int{62, 63}, 48, 64)

	// The slim arm boxes must end exactly where claimed, so the assertions above
	// are statements about the geometry and not accidents of the y ranges.
	for _, p := range slim {
		if !isArmPart(p.Name) {
			continue
		}
		if box := p.Box(); box.W != 2*SlimArmWidth+2*p.D {
			t.Errorf("slim %s: box width %d, want %d", p.Name, box.W, 2*SlimArmWidth+2*p.D)
		}
		if p.H != 12 || p.D != 4 {
			t.Errorf("slim %s: H,D = %d,%d, want 12,4 (only W changes for slim)", p.Name, p.H, p.D)
		}
	}

	// Legs must be identical in both models: slim never moves them.
	legs := func(parts []Part) map[string]Part {
		m := make(map[string]Part, 4)
		for _, p := range parts {
			if !isArmPart(p.Name) && p.Name != "head" && p.Name != "head_overlay" &&
				p.Name != "body" && p.Name != "body_overlay" {
				m[p.Name] = p
			}
		}
		return m
	}
	wideLegs, slimLegs := legs(wide), legs(slim)
	if len(wideLegs) != 4 || len(slimLegs) != 4 {
		t.Fatalf("expected 4 leg rows, got wide=%d slim=%d", len(wideLegs), len(slimLegs))
	}
	for name, w := range wideLegs {
		if s, ok := slimLegs[name]; !ok || s != w {
			t.Errorf("leg %s differs between models: wide %+v, slim %+v", name, w, s)
		}
	}
}

// TestPartsDocumentedFaces pins Face() against the independently measured
// visible-face table in docs/sprite-compositing-math.md section 1. Those UV
// rectangles came from probing the reference service, not from evaluating this
// table, so they corroborate the six sub-rectangle equations with outside
// evidence instead of restating them. The doc's "right"/"left" face wording maps
// onto sideA/sideB; see TestPartsFaceOrdering for which is which.
func TestPartsDocumentedFaces(t *testing.T) {
	byName := make(map[string]Part, numLayoutRows)
	for _, p := range mustParts(t, ModelWide) {
		byName[p.Name] = p
	}

	want := []struct {
		part string
		face Face
		rect Rect
	}{
		{"head", FaceFront, Rect{X: 8, Y: 8, W: 8, H: 8}},
		{"head", FaceUp, Rect{X: 8, Y: 0, W: 8, H: 8}},
		{"body", FaceFront, Rect{X: 20, Y: 20, W: 8, H: 12}},
		{"body", FaceSideA, Rect{X: 16, Y: 20, W: 4, H: 12}},
		{"right_arm", FaceFront, Rect{X: 44, Y: 20, W: 4, H: 12}},
		{"right_arm", FaceSideA, Rect{X: 40, Y: 20, W: 4, H: 12}},
		{"left_arm", FaceFront, Rect{X: 36, Y: 52, W: 4, H: 12}},
		{"right_leg", FaceFront, Rect{X: 4, Y: 20, W: 4, H: 12}},
		{"right_leg", FaceSideA, Rect{X: 0, Y: 20, W: 4, H: 12}},
		{"left_leg", FaceFront, Rect{X: 20, Y: 52, W: 4, H: 12}},
	}

	for _, w := range want {
		p, ok := byName[w.part]
		if !ok {
			t.Fatalf("part %q not found in layout", w.part)
		}
		if got := p.Face(w.face); got != w.rect {
			t.Errorf("%s.Face(%v) = %+v, want %+v", w.part, w.face, got, w.rect)
		}
	}
}

// TestPartsFaceOrdering pins the face enumeration: up/down occupy the block's
// first row, and the four side faces occupy the second row in the order
// sideA, front, sideB, back. This is what makes sideA the left-hand side column
// (the one view=right samples) and sideB its mirror on the far side.
func TestPartsFaceOrdering(t *testing.T) {
	if FaceUp != 0 || FaceDown != 1 || FaceSideA != 2 || FaceFront != 3 ||
		FaceSideB != 4 || FaceBack != 5 {
		t.Fatalf("face constants changed: up=%d down=%d sideA=%d front=%d sideB=%d back=%d",
			FaceUp, FaceDown, FaceSideA, FaceFront, FaceSideB, FaceBack)
	}

	for _, p := range mustParts(t, ModelWide) {
		up, down := p.Face(FaceUp), p.Face(FaceDown)
		if up.Y != p.V || down.Y != p.V {
			t.Errorf("%s: up/down Y = %d,%d, want both on the first row v=%d", p.Name, up.Y, down.Y, p.V)
		}
		sideA, front, sideB, back := p.Face(FaceSideA), p.Face(FaceFront), p.Face(FaceSideB), p.Face(FaceBack)
		wantX := []int{p.U, p.U + p.D, p.U + p.D + p.W, p.U + p.D + p.W + p.D}
		got := []Rect{sideA, front, sideB, back}
		for i := range got {
			if got[i].Y != p.V+p.D {
				t.Errorf("%s: side face %d has Y=%d, want %d", p.Name, i, got[i].Y, p.V+p.D)
			}
			if got[i].X != wantX[i] {
				t.Errorf("%s: side face %d has X=%d, want %d", p.Name, i, got[i].X, wantX[i])
			}
		}
		if sideA.X != p.U {
			t.Errorf("%s: sideA must be the leftmost column of the block", p.Name)
		}
	}
}

// TestPartsFaceEquations checks the six sub-rectangles structurally, without
// restating the formulas:
//
//   - every face lies entirely inside the block's (2w+2d) x (h+d) box;
//   - the six faces never overlap each other;
//   - together they cover the box except for exactly two d x d squares: the
//     top-left and top-right corners of the block;
//   - the face areas add up to the box surface area.
func TestPartsFaceEquations(t *testing.T) {
	for _, model := range []Model{ModelWide, ModelSlim} {
		for _, p := range mustParts(t, model) {
			box := p.Box()
			seen := make(map[texel]Face, box.W*box.H)
			area := 0
			for f := FaceUp; f <= FaceBack; f++ {
				r := p.Face(f)
				if r.W <= 0 || r.H <= 0 {
					t.Fatalf("%v %s: Face(%v) = %+v is empty", model, p.Name, f, r)
				}
				area += r.W * r.H
				rasterize(r, func(x, y int) {
					if !inRect(box, x, y) {
						t.Fatalf("%v %s: Face(%v) texel (%d,%d) escapes box %+v",
							model, p.Name, f, x, y, box)
					}
					k := texel{x, y}
					if prev, dup := seen[k]; dup {
						t.Fatalf("%v %s: texel (%d,%d) is in both Face(%v) and Face(%v)",
							model, p.Name, x, y, prev, f)
					}
					seen[k] = f
				})
			}

			if want := surfaceArea(p); area != want {
				t.Errorf("%v %s: face area sum = %d, want box surface area %d",
					model, p.Name, area, want)
			}

			// up occupies [u+d, u+d+w) and down [u+w+d, u+2w+d) on the first
			// row, so the uncovered texels are the two d x d squares before up
			// and after down.
			corners := [2]Rect{
				{X: p.U, Y: p.V, W: p.D, H: p.D},
				{X: p.U + 2*p.W + p.D, Y: p.V, W: p.D, H: p.D},
			}
			uncovered := 0
			rasterize(box, func(x, y int) {
				if _, ok := seen[texel{x, y}]; ok {
					return
				}
				uncovered++
				if !inRect(corners[0], x, y) && !inRect(corners[1], x, y) {
					t.Errorf("%v %s: box texel (%d,%d) is covered by no face and is not a corner square",
						model, p.Name, x, y)
				}
			})
			if want := 2 * p.D * p.D; uncovered != want {
				t.Errorf("%v %s: %d uncovered box texels, want %d (two %dx%d corners)",
					model, p.Name, uncovered, want, p.D, p.D)
			}
		}
	}
}

// TestPartsOverlayOf checks that a base part yields its overlay with the same box
// dimensions at a different location, and that an overlay has no overlay.
func TestPartsOverlayOf(t *testing.T) {
	for _, model := range []Model{ModelWide, ModelSlim} {
		parts := mustParts(t, model)
		byName := make(map[string]Part, len(parts))
		for _, p := range parts {
			byName[p.Name] = p
		}

		for _, p := range parts {
			got, ok := p.OverlayOf()
			if p.Overlay {
				if ok {
					t.Errorf("%v %s: OverlayOf() on an overlay returned %+v, want false",
						model, p.Name, got)
				}
				continue
			}
			if !ok {
				t.Errorf("%v %s: OverlayOf() = false, want its overlay part", model, p.Name)
				continue
			}
			want, ok := byName[p.Name+"_overlay"]
			if !ok {
				t.Fatalf("%v %s: no %s_overlay row", model, p.Name, p.Name)
			}
			if got != want {
				t.Errorf("%v %s: OverlayOf() = %+v, want %+v", model, p.Name, got, want)
			}
			if got.W != p.W || got.H != p.H || got.D != p.D {
				t.Errorf("%v %s: overlay dims %dx%dx%d, want %dx%dx%d (same box as base)",
					model, p.Name, got.W, got.H, got.D, p.W, p.H, p.D)
			}
			if rectsIntersect(got.Box(), p.Box()) {
				t.Errorf("%v %s: overlay box %+v intersects base box %+v",
					model, p.Name, got.Box(), p.Box())
			}
		}
	}
}

// rectsIntersect reports whether two half-open rects share at least one texel.
func rectsIntersect(a, b Rect) bool {
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

// TestPartsFreshCopy checks that every call returns independent data: callers
// reorder and mutate the slice (the painter's algorithm does both), and that must
// not corrupt the table seen by later calls.
func TestPartsFreshCopy(t *testing.T) {
	first := Parts(ModelWide)
	first[0].Name = "tampered"
	first[0].U = 999
	first[4].W = 99

	second := Parts(ModelWide)
	if second[0].Name != "head" || second[0].U != 0 {
		t.Errorf("Parts(ModelWide) is not a fresh copy: it starts with %+v", second[0])
	}
	if second[4].W != 4 {
		t.Errorf("arm width after mutating an earlier result = %d, want 4", second[4].W)
	}
	if got := Parts(ModelSlim)[4].W; got != SlimArmWidth {
		t.Errorf("slim arm width = %d, want %d", got, SlimArmWidth)
	}
}

// TestPartsModelVariants checks the model switch. ModelWide is the zero value,
// so an unset model must give the wide layout rather than a third variant.
func TestPartsModelVariants(t *testing.T) {
	var zero Model
	if zero != ModelWide {
		t.Errorf("zero Model = %v, want ModelWide", zero)
	}
	for _, m := range []Model{ModelWide, zero, Model(7)} {
		got, want := Parts(m), Parts(ModelWide)
		if len(got) != len(want) {
			t.Fatalf("Parts(%v) returned %d parts, want %d", m, len(got), len(want))
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("Parts(%v)[%d] = %+v, want the wide row %+v", m, i, got[i], want[i])
			}
		}
	}

	// Slim must differ from wide in exactly the four arm rows, and only in W.
	wide, slim := Parts(ModelWide), Parts(ModelSlim)
	if len(wide) != len(slim) {
		t.Fatalf("wide has %d rows, slim has %d", len(wide), len(slim))
	}
	changed := 0
	for i := range wide {
		w, s := wide[i], slim[i]
		if w == s {
			continue
		}
		changed++
		if !isArmPart(w.Name) {
			t.Errorf("row %d (%s) differs between models but is not an arm", i, w.Name)
		}
		if s.W != SlimArmWidth || w.W != 4 {
			t.Errorf("%s: W wide=%d slim=%d, want 4 and %d", w.Name, w.W, s.W, SlimArmWidth)
		}
		if s.U != w.U || s.V != w.V || s.H != w.H || s.D != w.D || s.Name != w.Name || s.Overlay != w.Overlay {
			t.Errorf("%s: slim row %+v differs from wide %+v outside W", w.Name, s, w)
		}
	}
	if changed != 4 {
		t.Errorf("%d rows differ between wide and slim, want exactly 4 (the arm rows)", changed)
	}
}

// TestPartsFacePanics checks that an undefined face panics rather than returning
// a silent zero rect, which would render as an invisible or misplaced face.
func TestPartsFacePanics(t *testing.T) {
	p := Parts(ModelWide)[0]
	for _, f := range []Face{-1, Face(6), Face(100)} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Face(%d) did not panic, want a panic for an undefined face", int(f))
				}
			}()
			_ = p.Face(f)
		}()
	}
}
