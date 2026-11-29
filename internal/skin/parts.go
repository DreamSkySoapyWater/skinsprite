package skin

// UV geometry table for the Minecraft skin layout, expressed as data.
//
// A skin texture is partitioned into 12 region blocks: six body parts, each
// with a base layer and a second ("overlay") layer. Every block is the unfolded
// surface of one box with dimensions width x height x depth, and the six faces
// of that box sit at fixed offsets inside the block. So the whole layout is 12
// rows of (name, u, v, w, h, d) plus the six sub-rectangle equations in
// Part.Face -- the ~150 individual face rectangles are always derived, never
// typed out by hand.
//
// Coordinates are texels of the 64x64 skin texture (a 128x128 skin is reduced
// to 64x64 before this table is consulted). The origin is the top-left texel:
// u grows to the right, v grows down. Rect.X/Rect.Y are the inclusive top-left
// texel; Rect.W/Rect.H are extents, so a rect covers x in [X, X+W) and
// y in [Y, Y+H).
//
// The two side faces are named sideA and sideB, never right/left. Which of the
// two a camera sees is a property of the view option, not of the texture: the
// measured behaviour of the reference service is "sample the other side
// texture", not "mirror the finished sprite". Baking a handedness into the
// table would make that option impossible to express.

// Rect is an axis-aligned rectangle in skin-texture UV space, in texels.
type Rect struct {
	X, Y, W, H int
}

// Face identifies one of the six faces of a body-part box.
type Face int

// The six faces of a part box, in the order the layout places them: the top
// pair (up, down) on the first row of the block, then the four side faces
// left-to-right on the second row.
const (
	FaceUp    Face = iota // first row of the block
	FaceDown              // first row of the block, right of FaceUp
	FaceSideA             // second row, leftmost
	FaceFront             // second row, the face the camera looks at head-on
	FaceSideB             // second row, right of FaceFront
	FaceBack              // second row, rightmost
)

// Model selects the body type of a skin. The UV layout it selects is defined in
// this file, so the type lives here; decode.go's DetectModel produces one and
// ModelName renders it to the wire form.
//
// ModelWide is the zero value on purpose: an unset model means the classic
// layout, which is the default everywhere in the format (and the only one whose
// blocks account for the full 64x64 texture).
type Model int

const (
	ModelWide Model = iota // classic (Steve) proportions: 4-texel-wide arms
	ModelSlim              // slim (Alex) proportions: 3-texel-wide arms
)

// SlimArmWidth is the arm width of the slim model. Only the four arm rows take
// this width; the head, torso and legs are identical in both models.
const SlimArmWidth = 3

// Part is one UV region block: a box of W x H x D texels whose top-left corner
// in the skin texture is (U, V).
//
// Overlay reports whether this block is the second ("overlay") layer -- hat,
// jacket, sleeves, trousers. An overlay block has the same dimensions as the
// part it covers; only its texture and its draw order differ.
type Part struct {
	Name    string
	U, V    int
	W, H, D int
	Overlay bool
}

// numLayoutRows is the number of region blocks in the layout: six parts, two
// layers each.
const numLayoutRows = 12

// defaultLayout is the single source of truth for the table: 12 rows of
// (name, u, v, w, h, d). The widths recorded here are the wide-model ones;
// Parts applies the slim arm override on top.
//
// The rows sit in the texture the way the format defines them, which is why the
// blocks neither tile the texture nor form a simple grid: the top band holds
// head and head overlay side by side; two bands hold
// (right leg | body | right arm) and (right leg overlay | body overlay |
// right arm overlay); and the bottom band holds
// (left leg overlay | left leg | left arm | left arm overlay). The 8-wide strip
// at x=56..63, y=16..47 belongs to no block.
func defaultLayout() [numLayoutRows]Part {
	return [numLayoutRows]Part{
		{Name: "head", U: 0, V: 0, W: 8, H: 8, D: 8},
		{Name: "head_overlay", U: 32, V: 0, W: 8, H: 8, D: 8, Overlay: true},

		{Name: "body", U: 16, V: 16, W: 8, H: 12, D: 4},
		{Name: "body_overlay", U: 16, V: 32, W: 8, H: 12, D: 4, Overlay: true},

		{Name: "right_arm", U: 40, V: 16, W: 4, H: 12, D: 4},
		{Name: "right_arm_overlay", U: 40, V: 32, W: 4, H: 12, D: 4, Overlay: true},

		{Name: "left_arm", U: 32, V: 48, W: 4, H: 12, D: 4},
		{Name: "left_arm_overlay", U: 48, V: 48, W: 4, H: 12, D: 4, Overlay: true},

		{Name: "right_leg", U: 0, V: 16, W: 4, H: 12, D: 4},
		{Name: "right_leg_overlay", U: 0, V: 32, W: 4, H: 12, D: 4, Overlay: true},

		{Name: "left_leg", U: 16, V: 48, W: 4, H: 12, D: 4},
		{Name: "left_leg_overlay", U: 0, V: 48, W: 4, H: 12, D: 4, Overlay: true},
	}
}

// Parts returns the 12 region blocks for model, in table order: each base part
// is immediately followed by its overlay part.
//
// Only ModelSlim moves anything, and it moves the four arm rows only: their W
// becomes SlimArmWidth. U, V, H and D keep their wide-model values, so a slim
// arm block simply ends 2 texels earlier and the texels it no longer covers are
// dead. Legs never move between models. ModelWide (and the zero Model) yields
// the wide layout.
//
// The returned slice is a fresh copy; the caller may reorder or mutate it
// without affecting later calls.
func Parts(model Model) []Part {
	rows := defaultLayout()
	parts := make([]Part, len(rows))
	copy(parts, rows[:])
	if model == ModelSlim {
		for i := range parts {
			if isArmPart(parts[i].Name) {
				parts[i].W = SlimArmWidth
			}
		}
	}
	return parts
}

// isArmPart reports whether name is one of the four arm rows (base or overlay).
func isArmPart(name string) bool {
	switch name {
	case "right_arm", "right_arm_overlay", "left_arm", "left_arm_overlay":
		return true
	}
	return false
}

// Face returns the UV rectangle of face f on p.
//
// The six faces are placed inside the block as
//
//	up    = (u+d,      v,     w, d)
//	down  = (u+w+d,    v,     w, d)
//	sideA = (u,        v+d,   d, h)
//	front = (u+d,      v+d,   w, h)
//	sideB = (u+w+d,    v+d,   d, h)
//	back  = (u+w+2d,   v+d,   w, h)
//
// The two rows of three faces tile the block width 2w+2d exactly and cover h of
// the block's h+d rows, leaving two d x d squares unused: the top-left and
// top-right corners of the block.
//
// Face panics if f is not one of the six defined Face values, since that can
// only be a programming error.
func (p Part) Face(f Face) Rect {
	u, v, w, h, d := p.U, p.V, p.W, p.H, p.D
	switch f {
	case FaceUp:
		return Rect{X: u + d, Y: v, W: w, H: d}
	case FaceDown:
		return Rect{X: u + w + d, Y: v, W: w, H: d}
	case FaceSideA:
		return Rect{X: u, Y: v + d, W: d, H: h}
	case FaceFront:
		return Rect{X: u + d, Y: v + d, W: w, H: h}
	case FaceSideB:
		return Rect{X: u + w + d, Y: v + d, W: d, H: h}
	case FaceBack:
		return Rect{X: u + w + 2*d, Y: v + d, W: w, H: h}
	}
	panic("skin: Part.Face called with an undefined Face value")
}

// Box returns the bounding box of p in the skin texture: the (2w+2d) x (h+d)
// rectangle at (u, v) that contains all six faces.
func (p Part) Box() Rect {
	return Rect{X: p.U, Y: p.V, W: 2*p.W + 2*p.D, H: p.H + p.D}
}

// OverlayOf returns the overlay (second-layer) part belonging to p.
//
// The overlay block always has the same dimensions as the part it covers and
// only sits elsewhere in the texture, so W, H and D are taken from p: a slim
// arm's overlay comes back slim too, without OverlayOf needing to know the
// model. ok is false when p is itself an overlay or has no overlay block.
func (p Part) OverlayOf() (Part, bool) {
	if p.Overlay {
		return Part{}, false
	}
	for _, row := range defaultLayout() {
		if row.Overlay && row.Name == p.Name+"_overlay" {
			row.W, row.H, row.D = p.W, p.H, p.D
			return row, true
		}
	}
	return Part{}, false
}
