package skin

// The 2D sprite compositor: one skin texture in, one small RGBA sprite out.
//
// This is not a 3D renderer. The reference service projects every body box with
// a fixed right-front camera and draws exactly two of its six faces: the front
// face and the one side face the camera can see. There is no z-buffer and no
// lighting model; the "shading" slider is a per-face ambient-occlusion
// multiplier looked up from the face's role, and the sprite is a table of
// destination rectangles painted back to front.
//
// The pipeline, in order (see docs/parity.md, "2D compositing"):
//
//  1. resolve the model, auto-detecting with DetectModel when asked;
//  2. build the ordered face list for (pose, model, view, hatLayer), with every
//     destination rectangle pre-clipped (see buildFrame);
//  3. composite the base layer, then the body/arm/leg overlays, then the head
//     overlay, sampling each face with its own index table from sampling.go and
//     blending straight-alpha over;
//  4. grow the canvas by +2x+1 when an outer hat is actually visible, and by
//     2*outline per axis when an outline is requested;
//  5. outline last, with AddOutline in the measured default colour or with
//     AddOutlineColor when Options.OutlineColor is set.
//
// The 12% Rec.601 desaturation is NOT here: DecodeSkin already applies it, and
// applying it twice would be wrong.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
)

// Wire enum values. These are the exact strings the service accepts; anything
// else is rejected before it reaches the compositor.
const (
	wireModelAuto = "auto"
	wireModelWide = "wide"
	wireModelSlim = "slim"

	wireViewRight = "right"
	wireViewLeft  = "left"

	wirePoseStanding   = "standing"
	wirePoseBothUp     = "both-up"
	wirePoseBothLegsUp = "both-legs-up"
	wirePoseOneUp      = "one-up"
	wirePoseCrouching  = "crouching"
	wirePoseHeadOnly   = "head-only"

	wireHatOuter = "outer"
	wireHatFlat  = "flat"
	wireHatOff   = "off"

	// Background modes. The server ignores the background entirely (all three
	// modes return byte-identical PNGs), but the wire enum is still validated:
	// "square" is not a legal value and the reference service answers 400.
	wireBackgroundCircle      = "circle"
	wireBackgroundSolid       = "solid"
	wireBackgroundTransparent = "transparent"

	// maxOutline and maxShading are the top of the measured range of their
	// sliders. Outline is integral (0, 1 or 2 levels of dilation).
	maxOutline = 2
	maxShading = 100
)

// Exported wire spellings for cross-package tests (the HTTP layer pins the
// bundled page's enums to these); production code uses the unexported names.
const (
	WireModelAuto = wireModelAuto
	WireModelWide = wireModelWide
	WireModelSlim = wireModelSlim

	WireViewRight = wireViewRight
	WireViewLeft  = wireViewLeft

	WirePoseStanding   = wirePoseStanding
	WirePoseBothUp     = wirePoseBothUp
	WirePoseBothLegsUp = wirePoseBothLegsUp
	WirePoseOneUp      = wirePoseOneUp
	WirePoseCrouching  = wirePoseCrouching
	WirePoseHeadOnly   = wirePoseHeadOnly

	WireHatOuter = wireHatOuter
	WireHatFlat  = wireHatFlat
	WireHatOff   = wireHatOff

	WireBackgroundCircle      = wireBackgroundCircle
	WireBackgroundSolid       = wireBackgroundSolid
	WireBackgroundTransparent = wireBackgroundTransparent
)

// ErrInvalidOptions reports that an options JSON document (or an Options value
// handed straight to Render) contains a value outside the wire enums. The HTTP
// layer maps it to HTTP 400, like any other rejected conversion request.
var ErrInvalidOptions = errors.New("skin: invalid options")

// Options are the compositor settings. Render accepts exactly the wire form.
//
// The zero string is accepted everywhere and means "not supplied": Model
// defaults to auto, View to right, Pose to standing and HatLayer to outer, the
// first entry of each wire enum (and the default the bundled web UI starts
// with). OutlineColor's zero value means the measured outline colour
// rgb(18,17,20). Outline and Shading are validated, not defaulted, so an
// out-of-range number is an error rather than a silent clamp.
type Options struct {
	Model    string // auto|wide|slim
	View     string // right|left
	Pose     string // standing|both-up|both-legs-up|one-up|crouching|head-only
	HatLayer string // outer|flat|off
	Outline  int    // 0|1|2
	Shading  int    // 0..100
	// OutlineColor is the silhouette outline colour as "#rrggbb" (exactly
	// seven characters, six hex digits, case-insensitive). The empty string is
	// the measured default rgb(18,17,20). It is accepted regardless of Outline
	// and only affects pixels when Outline > 0.
	OutlineColor string
}

// parseWireOptions is the on-the-wire shape of the options document. Every
// field is a pointer so a missing field is distinguishable from a legal zero,
// and unknown fields are ignored on purpose: the wire document also carries a
// "background" object the server is documented to ignore, and future clients
// may add more.
type parseWireOptions struct {
	Model        *string `json:"model"`
	View         *string `json:"view"`
	Pose         *string `json:"pose"`
	HatLayer     *string `json:"hatLayer"`
	Outline      *int    `json:"outline"`
	Shading      *int    `json:"shading"`
	OutlineColor *string `json:"outlineColor"`
	Background   *struct {
		Mode  *string `json:"mode"`
		Color *string `json:"color"`
	} `json:"background"`
}

// ParseOptions parses and validates the `options` form field of a convert
// request. It is the only place wire strings are interpreted.
//
// An empty document means "all defaults". A field that is present must carry a
// value from its enum: model, view, pose, hatLayer, outline and shading are all
// checked, outlineColor must be "#rrggbb" when present, and an unknown value is
// an error wrapping ErrInvalidOptions. The background object, if present, is
// ignored: the reference service is measured to return byte-identical PNGs for
// all three background modes (docs/design-notes.md, "背景服务端忽略").
//
// The document must be a JSON object: a bare `null` is not "all defaults" but a
// malformed request, and any bytes after the object ("{} }", "{}x") are
// rejected. Both checks exist because a client bug that appends junk to the
// options would otherwise be silently widened into a legal request that shares
// a clean request's ETag, and nobody would ever see the bug.
func ParseOptions(raw []byte) (Options, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return Options{}, nil
	}
	var w parseWireOptions
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&w); err != nil {
		return Options{}, fmt.Errorf("%w: %v", ErrInvalidOptions, err)
	}
	// A bare "null" decodes into the zero struct without error; the wire
	// contract is an object, so reject it before it reads as "all defaults".
	if w == (parseWireOptions{}) && !bytes.Contains(bytes.TrimSpace(raw), []byte("{")) {
		return Options{}, fmt.Errorf("%w: options must be a JSON object", ErrInvalidOptions)
	}
	// Trailing bytes: dec.More() only peeks for another ARRAY/OBJECT element, so
	// a stray closing delimiter ("{} }") slips past it. Decoding once more and
	// requiring io.EOF rejects any trailing byte, of any shape.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Options{}, fmt.Errorf("%w: trailing data after the options object", ErrInvalidOptions)
	}
	var opts Options
	if w.Model != nil {
		opts.Model = *w.Model
	}
	if w.View != nil {
		opts.View = *w.View
	}
	if w.Pose != nil {
		opts.Pose = *w.Pose
	}
	if w.HatLayer != nil {
		opts.HatLayer = *w.HatLayer
	}
	if w.Outline != nil {
		opts.Outline = *w.Outline
	}
	if w.Shading != nil {
		opts.Shading = *w.Shading
	}
	if w.OutlineColor != nil {
		opts.OutlineColor = *w.OutlineColor
	}
	// A field that is PRESENT must carry a real enum value. resolve treats ""
	// as "not supplied", which is right for a hand-built Options value but
	// wrong for the wire: an explicit empty string is not on any enum.
	present := []struct {
		name string
		v    *string
	}{
		{"model", w.Model},
		{"view", w.View},
		{"pose", w.Pose},
		{"hatLayer", w.HatLayer},
		{"outlineColor", w.OutlineColor},
	}
	if w.Background != nil {
		present = append(present, struct {
			name string
			v    *string
		}{"background.mode", w.Background.Mode})
	}
	for _, f := range present {
		if f.v != nil && *f.v == "" {
			return Options{}, fmt.Errorf("%w: %s is present but empty", ErrInvalidOptions, f.name)
		}
	}
	// Background: validated and then discarded. The reference service ignores
	// it (all three modes return byte-identical PNGs), but "square" is not on
	// the wire enum and is answered with HTTP 400, so it must still be caught
	// here rather than silently accepted.
	if w.Background != nil && w.Background.Mode != nil {
		switch *w.Background.Mode {
		case "", wireBackgroundCircle, wireBackgroundSolid, wireBackgroundTransparent:
		default:
			return Options{}, fmt.Errorf("%w: background.mode %q", ErrInvalidOptions, *w.Background.Mode)
		}
	}
	if _, err := opts.resolve(); err != nil {
		return Options{}, err
	}
	return opts, nil
}

// viewMode, poseMode and hatMode are the resolved enums. Resolving once at the
// API boundary keeps the compositor free of string comparisons.
type viewMode int

const (
	viewRight viewMode = iota // camera at the character's right front
	viewLeft
)

type poseMode int

const (
	poseStanding poseMode = iota
	poseBothUp
	poseBothLegsUp
	poseOneUp
	poseCrouching
	poseHeadOnly
)

type hatMode int

const (
	hatOuter hatMode = iota
	hatFlat
	hatOff
)

// resolved holds a validated option set.
type resolved struct {
	model      Model
	autoDetect bool
	view       viewMode
	pose       poseMode
	hat        hatMode
	outline    int
	shading    int
	// outlineColor is the parsed Options.OutlineColor, valid only when
	// hasOutlineColor is true. A supplied colour equal to the measured default
	// is still "supplied": it renders identically through AddOutlineColor.
	outlineColor    [3]uint8
	hasOutlineColor bool
}

// resolve validates the option strings against the wire enums and maps them to
// the internal enums. It is called by ParseOptions and again by Render, so a
// hand-built Options value cannot smuggle a bad value into the compositor.
func (o Options) resolve() (resolved, error) {
	r := resolved{outline: o.Outline, shading: o.Shading}
	switch o.Model {
	case "", wireModelAuto:
		r.autoDetect = true
	case wireModelWide:
		r.model = ModelWide
	case wireModelSlim:
		r.model = ModelSlim
	default:
		return r, fmt.Errorf("%w: model %q", ErrInvalidOptions, o.Model)
	}
	switch o.View {
	case "", wireViewRight:
		r.view = viewRight
	case wireViewLeft:
		r.view = viewLeft
	default:
		return r, fmt.Errorf("%w: view %q", ErrInvalidOptions, o.View)
	}
	switch o.Pose {
	case "", wirePoseStanding:
		r.pose = poseStanding
	case wirePoseBothUp:
		r.pose = poseBothUp
	case wirePoseBothLegsUp:
		r.pose = poseBothLegsUp
	case wirePoseOneUp:
		r.pose = poseOneUp
	case wirePoseCrouching:
		r.pose = poseCrouching
	case wirePoseHeadOnly:
		r.pose = poseHeadOnly
	default:
		return r, fmt.Errorf("%w: pose %q", ErrInvalidOptions, o.Pose)
	}
	switch o.HatLayer {
	case "", wireHatOuter:
		r.hat = hatOuter
	case wireHatFlat:
		r.hat = hatFlat
	case wireHatOff:
		r.hat = hatOff
	default:
		return r, fmt.Errorf("%w: hatLayer %q", ErrInvalidOptions, o.HatLayer)
	}
	if o.Outline < 0 || o.Outline > maxOutline {
		return r, fmt.Errorf("%w: outline %d is outside 0..%d", ErrInvalidOptions, o.Outline, maxOutline)
	}
	if o.Shading < 0 || o.Shading > maxShading {
		return r, fmt.Errorf("%w: shading %d is outside 0..%d", ErrInvalidOptions, o.Shading, maxShading)
	}
	// The outline colour is accepted whatever Outline is: the value is legal on
	// the wire and only becomes pixels when an outline is drawn.
	if o.OutlineColor != "" {
		rgb, ok := parseOutlineColor(o.OutlineColor)
		if !ok {
			return r, fmt.Errorf("%w: outlineColor %q is not #rrggbb", ErrInvalidOptions, o.OutlineColor)
		}
		r.outlineColor, r.hasOutlineColor = rgb, true
	}
	return r, nil
}

// parseOutlineColor parses the outlineColor wire value: exactly seven
// characters, '#' followed by six hex digits, case-insensitive. The 3-digit
// shorthand and the 8-digit alpha form are deliberately rejected: the wire
// contract has one spelling, so there is one spelling to validate.
func parseOutlineColor(s string) ([3]uint8, bool) {
	var rgb [3]uint8
	if len(s) != 7 || s[0] != '#' {
		return rgb, false
	}
	for i := 0; i < 3; i++ {
		hi, ok1 := hexDigit(s[1+i*2])
		lo, ok2 := hexDigit(s[2+i*2])
		if !ok1 || !ok2 {
			return rgb, false
		}
		rgb[i] = hi<<4 | lo
	}
	return rgb, true
}

// hexDigit decodes one hexadecimal digit, accepting both cases.
func hexDigit(c byte) (uint8, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// Render composes the sprite for one 64x64 normalised skin buffer. The buffer
// is the one DecodeSkin returns: always 64x64 *image.NRGBA, already desaturated
// and already decimated if the upload was 128x128. Any other geometry is a
// programming error and is rejected rather than resampled silently.
//
// The returned image is a fresh allocation. The canvas size is the measured
// per-pose matrix, grown by +2x+1 when an outer head overlay actually has an
// opaque pixel and by 2*outline per axis when outlining. detected is the model
// the sprite was drawn with: the auto-detected one when Options.Model is auto,
// otherwise the explicit one.
func Render(px *image.NRGBA, opts Options) (out *image.NRGBA, detected Model, err error) {
	r, err := opts.resolve()
	if err != nil {
		return nil, ModelWide, err
	}
	if px == nil {
		return nil, ModelWide, fmt.Errorf("skin: render: nil pixel buffer")
	}
	if b := px.Bounds(); b.Dx() != skinEdge || b.Dy() != skinEdge {
		return nil, ModelWide, fmt.Errorf("skin: render: need a %dx%d buffer, got %v",
			skinEdge, skinEdge, b)
	}

	model := r.model
	if r.autoDetect {
		model = DetectModel(px)
	}

	w, h, faces := buildFrame(r, model, px)
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for _, f := range faces {
		blitFace(px, dst, f)
	}
	if r.outline > 0 {
		if r.hasOutlineColor {
			dst = AddOutlineColor(dst, r.outline, r.outlineColor[0], r.outlineColor[1], r.outlineColor[2])
		} else {
			dst = AddOutline(dst, r.outline)
		}
	}
	return dst, model, nil
}

// partRole is a body part's slot in the sprite. The declaration order is the
// painter order, back to front: far leg, far arm, torso, near leg, near arm,
// head (docs/sprite-compositing-math.md §1.1). Within one part the side face is
// painted before the front face, so the front always wins where they touch.
type partRole int

const (
	roleFarLeg partRole = iota
	roleFarArm
	roleTorso
	roleNearLeg
	roleNearArm
	roleHead
	numRoles
)

// rolePartName maps a slot to the layout row it samples for the given camera.
//
// "Near" is the side facing the camera and "far" the side behind the body. With
// view=right the camera sits on the character's right, so the right arm and leg
// are near; view=left swaps both. This mapping is what makes the 0.922 far-leg
// shading follow the ROLE rather than a fixed row: the reference service
// darkens whichever leg is far, and the rows swap with the view.
func rolePartName(role partRole, v viewMode) string {
	near := v == viewRight
	switch role {
	case roleFarLeg:
		if near {
			return "left_leg"
		}
		return "right_leg"
	case roleFarArm:
		if near {
			return "left_arm"
		}
		return "right_arm"
	case roleTorso:
		return "body"
	case roleNearLeg:
		if near {
			return "right_leg"
		}
		return "left_leg"
	case roleNearArm:
		if near {
			return "right_arm"
		}
		return "left_arm"
	case roleHead:
		return "head"
	}
	panic("skin: undefined part role")
}

// sideFace resolves which side face the camera sees for a given view. The two
// side faces are never called right/left (parts.go): view=right samples sideA
// and view=left samples sideB, which is the whole of the documented view=left
// semantics. Mirroring the finished sprite instead would be wrong, because the
// left and right side textures of a skin are not mirrored copies of each other.
func sideFace(v viewMode) Face {
	if v == viewLeft {
		return FaceSideB
	}
	return FaceSideA
}

// Measured ambient-occlusion tiers, in per-mille at shading=100.
//
// The complete per-pixel map was captured from the reference by painting the
// whole skin flat white and sending shading=0 and shading=100 - the `ao`
// subcommand of tools/probe regenerates this evidence against the live
// reference (docs/parity.md describes the method). Across all six poses
// exactly five values ever appear: 740, 780, 920, 980 and 1000. Reading the
// standing map (22x32, view=right) column by column:
//
//	head front  x6..21 y0..15   flat 1000, all sixteen rows
//	head side   x0..5  y0..15   flat 780
//	near arm    front x4..7  side x1..3    front 1000, side 780
//	torso       front x9..17 (x8 is its own side sliver)   front 1000, sliver 780
//	far arm     front x18..21  1000
//	near leg    front x8..12 side x4..7    front 1000, side 780
//	far leg     front x13..17  920
//
// The rule that is not a per-face constant: the single row directly below the
// head (row 16 in standing) is painted at the tier of the face that is turned
// UPWARD in that pose, not at the part's normal front tier. In standing and
// crouching that resolves to 780 for the whole row; in the arms-up poses the
// raised limbs expose their bottom faces and that row splits into 740 (the
// raised arms) and 980 (the torso), per the pose_both-up capture.
//
// It is NOT a box top face being sampled: a per-face probe that paints only the
// up rectangle yields an empty bounding box for all twelve parts
// (per-face probe of the reference, described in docs/parity.md), and a greyscale-gradient
// probe run at shading=0 shows row 16 reading source row 0 of the FRONT
// rectangle (both probes use the same harness as tools/probe). The darkened row is the front face's first row.
const (
	tierFront  = 1000
	tierSide   = 780
	tierFarLeg = 920
	// tierTopRow is the front face's first-row tier in the upright poses where
	// nothing is raised. Measured as exactly 199/255, the same band as the side
	// faces, and back-solved independently from two whole-face averages: the near
	// arm (249.4/255 over 40 px -> 199 on its top 4 px) and the body (248.846/255
	// over 91 px -> 199 on its top 9 px).
	tierTopRow     = 780
	tierTopRowUp   = 740
	tierTopRowBody = 980
	// tierDown and tierUp are the bands for box faces turned away from the
	// camera by a pose: a raised arm's side face reads 740, and a raised leg's
	// underside reads 920 (the same band as the far-leg front).
	tierDown     = 740
	tierUp       = 1000
	tierLegUnder = 920
)

// frontTier returns the shading base of a part's front face.
func frontTier(role partRole) int {
	if role == roleFarLeg {
		return tierFarLeg
	}
	return tierFront
}

// faceTier returns the shading base for one face of one part in one pose.
//
// Every value here is read off a per-pixel AO capture of the reference (flat
// white skin at shading=0 vs 100). Ownership of each pixel was resolved by
// replaying the measured per-face bounding boxes in painter order, so the tier
// attached to a face is the tier the reference actually paints there, not an
// inference about which way the light falls.
//
// Across all six poses only five values occur: 1000, 980, 920, 780, 740.
//
//	side faces, wherever they appear                 780
//	front faces                                      1000  (far leg front 920)
//	an arm raised overhead, its side face            740   <- darker than 780
//	an arm raised overhead, its bottom face          980   <- the lit underside
//	a leg raised, its top face                       1000
//	a leg raised, its bottom face                    920
//
// The 740/980 split on a raised arm is the counter-intuitive one and was
// measured rather than assumed: the arm's SIDE goes to 740 while the DOWNWARD
// face it exposes reads 980.
func faceTier(role partRole, f Face, pose poseMode) int {
	switch f {
	case FaceSideA, FaceSideB:
		// A raised arm's side face drops to 740; every other side stays 780.
		if role == roleNearArm && (pose == poseBothUp || pose == poseBothLegsUp) {
			return tierDown
		}
		return tierSide
	case FaceDown:
		// Only raised arms expose a bottom face, at 980 for an arm and 920 when
		// it is a raised leg's underside.
		if role == roleNearLeg || role == roleFarLeg {
			return tierLegUnder
		}
		return tierTopRowBody
	case FaceUp:
		// A raised leg's top face is at full brightness.
		return tierFront
	case FaceFront:
		return frontTier(role)
	}
	return tierFront
}

// topRowTier reports the tier that overrides a front face's FIRST ROW only, and
// whether such an override applies. This is the head contact shadow: the row
// directly under the head is darkened across the whole width. Measured to apply
// to the torso and the arms, never to the legs (their first row reads their own
// tier) and never to the head.
func topRowTier(role partRole, pose poseMode) (int, bool) {
	switch role {
	case roleTorso, roleNearArm, roleFarArm:
		return tierTopRow, true
	}
	return 0, false
}

// sideTier returns the shading base of a part's visible side face. The capture
// shows every side face at the same 780 band regardless of which part it is -
// including the far leg, whose front is 920 while its side is 780, so the side
// tier is not "front minus a penalty" and must stay a flat constant.
func sideTier(role partRole) int {
	return tierSide
}

// shadeGain maps a shading slider position onto a per-mille gain:
//
//	gain = 1000 - (1000-base)*shading/100
//
// Integer arithmetic only, as measured. shading=0 is a no-op for every tier and
// shading=100 applies the tier exactly.
func shadeGain(base, shading int) int {
	return 1000 - (1000-base)*shading/100
}

// faceGeom is one box face of one part, placed in sprite coordinates.
//
// dst is in the pose's own canvas space, before the outer-hat offset and the
// view mirror; a zero rectangle means the face is not visible in that pose.
// The rectangles are already pre-clipped: the torso's side face, for example,
// is the one-column sliver between the torso front and the near arm, not the
// full three-column side. Keeping the clip in the table rather than clipping at
// draw time is what keeps the sliver alive regardless of paint order.
//
// A part is NOT "front plus one side" in every pose. Standing is, but the
// non-standing poses expose different faces: both-up shows the near arm's
// BOTTOM face and drops its front entirely, both-legs-up shows a leg's TOP and
// the other's BOTTOM, crouching splits a leg into two segments. A per-face probe
// of the reference gives the visible set for each pose, so the layout carries an
// explicit list rather than a fixed front/side pair.
type faceGeom struct {
	face Face
	dst  Rect
	// tier, when non-zero, overrides the value faceTier would return. Crouching
	// needs it: a folded leg reads different bands on different rows, and
	// expressing that as several one-row faces is clearer than a special case
	// inside the shading function.
	tier int
	// transposed marks a face whose destination axes are the swap of its source
	// axes: destination columns advance along source ROWS.
	//
	// It belongs to the FACE, not to the part. The raised arm in both-up draws
	// its side face transposed (8 columns spanning 12 source rows) alongside its
	// bottom face, which is NOT transposed (4 columns spanning 4 source columns).
	// A part-level flag cannot express that, and it silently disabled every
	// transposed table because no pose ever set it.
	transposed bool
	// firstRowTier, when non-zero, overrides the gain of the face's topmost
	// destination row only, leaving the rest of the face at tier.
	//
	// Crouching needs it: the near leg's front band is one 5x4 transposed face
	// whose top row is a darker band than the three below it. Splitting the rect
	// would change the sampling key (5x4 -> 5x1 + 5x3) and lose the measured
	// table, so the difference has to live in the shading, not the geometry.
	firstRowTier int
}

// partGeom is one part's placement in a pose: the faces it draws, in paint
// order for that part.
type partGeom struct {
	faces []faceGeom
}

// frontRect returns the destination rect of the part's front face, or the zero
// Rect when the part does not draw a front in this pose.
func (g partGeom) frontRect() Rect {
	for _, f := range g.faces {
		if f.face == FaceFront {
			return f.dst
		}
	}
	return Rect{}
}

// sideRect returns the destination rect of whichever side face the part draws.
func (g partGeom) sideRect() Rect {
	for _, f := range g.faces {
		if f.face == FaceSideA || f.face == FaceSideB {
			return f.dst
		}
	}
	return Rect{}
}

// poseSpec is a whole pose layout: the canvas and one partGeom per role.
type poseSpec struct {
	w, h  int
	parts [numRoles]partGeom
}

// baseParts is the standing layout in sprite coordinates.
//
// Every rectangle here is pinned by an oracle capture, not reconstructed from
// the prose: painting one face at a time and reading back the bounding box of
// its colour (per-face probes of the reference, both standing/wide) gives
//
//	head   front x6..21 y0..15   side x0..5 y0..15
//	body   front x8..17 y16..25  side x8 y17..25  (a one-column sliver)
//	near   arm front x4..7 y16..25, side x1..3 y16..25
//	far    arm front x18..21 y16..25
//	near   leg front x8..12 y26..31, side x4..7 y26..31
//	far    leg front x13..17 y26..31
//
// The canvas is 22x32 and the content tiles it exactly: 1+3+10+4 = 18 body
// columns starting at x1, then the four head columns.
//
// The torso's front really is ten columns wide and the far arm really is four,
// which is what keeps both at their documented scales (8 source columns -> 10
// target columns, and 4 -> 4). Earlier versions of this table shrank the far
// arm to three columns to dodge a one-column overlap with the torso, which
// silently changed its sampling ratio from 1.00x to 0.75x - a clip must never
// be expressed by shrinking a destination width. There is no clip at all once
// the boundary is right: the torso ends at x17 and the arm starts at x18.
//
// The one genuine overlap is the torso's own side sliver, which sits at x8 -
// inside the front's x8..17. The capture shows the sliver winning at
// x8 y17..25, so within a part the side face is painted AFTER the front, not
// before (buildFrame). That is also why the sliver is pre-clipped to a single
// column here: its full depth would paint over the front.
func baseParts(v viewMode) [numRoles]partGeom {
	side := sideFace(v)
	mk := func(front, sideRect Rect) partGeom {
		g := partGeom{faces: make([]faceGeom, 0, 2)}
		if !front.empty() {
			g.faces = append(g.faces, faceGeom{face: FaceFront, dst: front})
		}
		if !sideRect.empty() {
			g.faces = append(g.faces, faceGeom{face: side, dst: sideRect})
		}
		return g
	}
	return [numRoles]partGeom{
		roleFarLeg: mk(Rect{X: 13, Y: 26, W: 5, H: 6}, Rect{}),
		// The far arm shows four columns, ALL of them its front face. It used to
		// be three front columns plus a one-column side sliver, which the flat
		// probe could not falsify: every texel of the arm is one colour there, so
		// sampling front or side is invisible. The per-texel capture shows the
		// four columns read left_arm's front face at source columns 0,0,1,3, with
		// no side face anywhere in the sprite.
		roleFarArm:  mk(Rect{X: 18, Y: 16, W: 4, H: 10}, Rect{}),
		roleTorso:   mk(Rect{X: 8, Y: 16, W: 10, H: 10}, Rect{X: 8, Y: 17, W: 1, H: 9}),
		roleNearLeg: mk(Rect{X: 8, Y: 26, W: 5, H: 6}, Rect{X: 4, Y: 26, W: 4, H: 6}),
		roleNearArm: mk(Rect{X: 4, Y: 16, W: 4, H: 10}, Rect{X: 1, Y: 16, W: 3, H: 10}),
		roleHead:    mk(Rect{X: 6, Y: 0, W: 16, H: 16}, Rect{X: 0, Y: 0, W: 6, H: 16}),
	}
}

// paintOrder returns the order in which parts are composited for a pose.
//
// Depth order (far to near) is the standing default and holds for both-up,
// both-legs-up and one-up. Crouching breaks it: the legs fold up in front of the
// torso, so they must be painted after it. Measured: in crouching the torso
// front is visible only at x9..12, because the legs cover x13..21.
func paintOrder(p poseMode) []partRole {
	if p == poseCrouching {
		return []partRole{roleFarArm, roleTorso, roleNearArm, roleFarLeg, roleNearLeg, roleHead}
	}
	return []partRole{roleFarLeg, roleFarArm, roleTorso, roleNearLeg, roleNearArm, roleHead}
}

// placeFace rewrites one face of a part: same face, new destination rect.
func placeFace(g partGeom, f Face, dst Rect) partGeom {
	out := g
	out.faces = make([]faceGeom, len(g.faces))
	copy(out.faces, g.faces)
	for i := range out.faces {
		if out.faces[i].face == f {
			out.faces[i].dst = dst
		}
	}
	return out
}

// poseLayout returns the sprite layout for a pose and view.
//
// The CANVAS SIZES here are measured and exact (the pose matrix in docs/design-notes.md, and
// the tests pin them). The per-part rectangles of the non-standing poses are
// APPROXIMATE, and a per-face probe of the reference shows
// exactly where: the reference switches which box faces are visible in those
// poses (arms-up shows the arm's side and down faces; both-up widens the torso
// front to x4..17; crouching splits each leg into a front segment and a side
// segment), and this compositor only draws a front and one side face per box.
// The deltas below are translations/squashes that keep the canvas right, not a
// pixel-exact reconstruction. docs/parity.md §"非 standing 姿态：近似" tabulates
// the measured differences. Two inconsistencies in
// docs/sprite-compositing-math.md §3 are resolved here as follows and should be
// re-checked against a capture:
//
//   - both-up lists rArm x2..13 (12 wide) but lArm x18..23 (6 wide). A symmetric
//     pose cannot have arms of different widths, so both are modelled the same
//     way: translated four rows up and one column outwards, then clipped by the
//     head that is painted over them. That clipping alone reproduces the
//     documented visible height of 6 (arms at y12..21, head covering y0..15).
//   - the doc says the arms-up poses have 24 columns of content in a 28-column
//     canvas, i.e. 4 columns of right padding. Spreading each arm outwards by
//     the documented 1px gives 23 columns, one short. The 1px spread is what
//     this layout follows, so those poses carry 5 columns of right padding.
func poseLayout(p poseMode, v viewMode) poseSpec {
	spec := poseSpec{w: 22, h: 32, parts: baseParts(v)}
	if p == poseHeadOnly {
		spec.h = 16
		for role := roleFarLeg; role < roleHead; role++ {
			spec.parts[role] = partGeom{}
		}
		return spec
	}
	if p == poseStanding {
		return spec
	}

	// The three remaining poses are transcribed from a per-face probe of the
	// reference (see docs/design-notes.md). Each line below is a measured
	// destination rectangle for ONE box face in that pose, so the table is the
	// data rather than a set of deltas from standing.
	//
	// The probe also says which faces DISAPPEAR: both-up draws no arm front at
	// all (the raised near arm shows a bottom face, the raised far arm shows its
	// left face), which is why the arms are rebuilt rather than nudged.
	side := sideFace(v)

	switch p {
	case poseBothUp:
		spec.w = 28
		// Torso keeps its full ten rows; only its side sliver moves.
		spec.parts[roleTorso] = placeFace(
			placeFace(spec.parts[roleTorso], FaceFront, Rect{X: 8, Y: 16, W: 10, H: 10}),
			FaceSideA, Rect{X: 4, Y: 22, W: 4, H: 4})
		spec.parts[roleTorso] = placeFace(spec.parts[roleTorso], FaceSideB, Rect{X: 4, Y: 22, W: 4, H: 4})
		// Near arm: a side face plus a bottom face, no front.
		spec.parts[roleNearArm] = partGeom{faces: []faceGeom{
			{face: side, dst: Rect{X: 2, Y: 16, W: 8, H: 6}, transposed: true},
			{face: FaceDown, dst: Rect{X: 10, Y: 16, W: 4, H: 6}},
		}}
		// Far arm: a single left face, six columns wide.
		spec.parts[roleFarArm] = partGeom{faces: []faceGeom{
			{face: FaceSideB, dst: Rect{X: 18, Y: 16, W: 6, H: 6}, transposed: true},
		}}
		spec.parts[roleNearLeg] = partGeom{faces: []faceGeom{
			{face: FaceFront, dst: Rect{X: 8, Y: 26, W: 5, H: 6}},
			{face: side, dst: Rect{X: 4, Y: 26, W: 4, H: 6}},
		}}
		spec.parts[roleFarLeg] = partGeom{faces: []faceGeom{
			{face: FaceFront, dst: Rect{X: 13, Y: 26, W: 5, H: 6}},
		}}

	case poseBothLegsUp:
		spec.w, spec.h = 28, 30
		spec.parts[roleTorso] = partGeom{faces: []faceGeom{
			{face: FaceFront, dst: Rect{X: 8, Y: 16, W: 10, H: 8}},
			{face: side, dst: Rect{X: 4, Y: 22, W: 4, H: 2}},
		}}
		spec.parts[roleNearArm] = partGeom{faces: []faceGeom{
			{face: side, dst: Rect{X: 0, Y: 16, W: 8, H: 6}, transposed: true},
			{face: FaceDown, dst: Rect{X: 8, Y: 16, W: 4, H: 6}},
		}}
		spec.parts[roleFarArm] = partGeom{faces: []faceGeom{
			{face: FaceSideB, dst: Rect{X: 18, Y: 16, W: 6, H: 6}, transposed: true},
		}}
		// Legs laid flat: each shows a side face plus a top or bottom face.
		spec.parts[roleNearLeg] = partGeom{faces: []faceGeom{
			{face: side, dst: Rect{X: 2, Y: 24, W: 6, H: 6}, transposed: true},
			{face: FaceUp, dst: Rect{X: 8, Y: 24, W: 5, H: 6}, transposed: true},
		}}
		spec.parts[roleFarLeg] = partGeom{faces: []faceGeom{
			{face: side, dst: Rect{X: 13, Y: 24, W: 6, H: 6}, transposed: true},
			{face: FaceDown, dst: Rect{X: 19, Y: 24, W: 5, H: 6}, transposed: true},
		}}

	case poseOneUp:
		spec.w = 28
		// Only the character's LEFT arm rises; its slot depends on the view.
		for role := roleFarLeg; role <= roleHead; role++ {
			if rolePartName(role, v) != "left_arm" {
				continue
			}
			spec.parts[role] = partGeom{faces: []faceGeom{
				{face: FaceSideB, dst: Rect{X: 18, Y: 16, W: 6, H: 6}, transposed: true},
			}}
		}

	case poseCrouching:
		spec.w, spec.h = 28, 28
		spec.parts[roleTorso] = partGeom{faces: []faceGeom{
			{face: FaceFront, dst: Rect{X: 8, Y: 16, W: 10, H: 8}},
			{face: side, dst: Rect{X: 8, Y: 17, W: 1, H: 7}},
		}}
		spec.parts[roleNearArm] = partGeom{faces: []faceGeom{
			{face: FaceFront, dst: Rect{X: 4, Y: 16, W: 4, H: 10}},
			{face: side, dst: Rect{X: 1, Y: 16, W: 3, H: 10}},
		}}
		spec.parts[roleFarArm] = partGeom{faces: []faceGeom{
			{face: FaceSideB, dst: Rect{X: 18, Y: 16, W: 6, H: 5}, transposed: true},
		}}
		// The near leg folds UNDER the body, and the capture shows it as two
		// transposed bands rather than the vertical strips a standing leg has:
		//
		//	x8..x12, y24..y27   front face, 4 destination columns spanning source
		//	                    rows 0..4, so the leg is seen side-on
		//	x3..x7,  y26..y27   its side face, 5 destination columns spanning
		//	                    source rows 0,5,6,7,9
		//	x2,      y26..y27   the folded front edge, a single column at
		//	                    source row 11
		//
		// All three are transposed: destination columns advance along source
		// ROWS. The front band's top row is one shading tier darker than the
		// rest, which the ordinary front-face row override cannot express (it
		// would apply the torso's tier), so the band is split after all - but
		// only in Y, giving a 5x1 and a 5x3 face whose column maps are the same
		// five source rows.
		spec.parts[roleNearLeg] = partGeom{faces: []faceGeom{
			{face: FaceFront, dst: Rect{X: 8, Y: 24, W: 5, H: 4}, firstRowTier: tierSide, transposed: true},
			{face: side, dst: Rect{X: 3, Y: 26, W: 5, H: 2}, transposed: true},
			{face: FaceFront, dst: Rect{X: 2, Y: 26, W: 1, H: 2}, tier: tierDown, transposed: true},
		}}
		spec.parts[roleFarLeg] = partGeom{faces: []faceGeom{
			{face: FaceFront, dst: Rect{X: 17, Y: 20, W: 5, H: 8}},
			{face: side, dst: Rect{X: 13, Y: 20, W: 4, H: 8}},
		}}
	}
	return spec
}

// drawFace is one face of one box ready to sample: which layout row it comes
// from, which of the six box faces, the source UV rectangle, the destination
// rectangle in final canvas coordinates, and the shading base.
//
// firstRowGain, when >= 0, overrides gain for the face's topmost destination
// row only. The reference darkens exactly one row at the top of every front
// face below the head, at the side-face tier; see the note on tierTopRow.
type drawFace struct {
	part         string
	face         Face
	src          Rect
	dst          Rect
	gain         int
	firstRowGain int
	// overrideFirstRow says whether firstRowGain applies. It is a separate flag
	// rather than a sentinel value because every gain in [740,1000] is legal and
	// a zero default must not be mistaken for "override to black".
	overrideFirstRow bool
	transposed       bool
}

// empty reports whether r has no area and therefore draws nothing.
func (r Rect) empty() bool { return r.W <= 0 || r.H <= 0 }

// shifted returns r moved by (dx, dy).
func (r Rect) shifted(dx, dy int) Rect {
	r.X += dx
	r.Y += dy
	return r
}

// inflated returns r grown by n on every side.
func (r Rect) inflated(n int) Rect {
	return Rect{X: r.X - n, Y: r.Y - n, W: r.W + 2*n, H: r.H + 2*n}
}

// buildFrame lays out the sprite and returns its canvas size and the ordered
// face list.
//
// Order is: every base face in painter order, then every body/arm/leg overlay
// face in the same order, then the head overlay. Body overlays (jacket,
// sleeves, trousers) are unconditional - hatLayer only ever controls the head
// layer. The head overlay is skipped for hatLayer=off, drawn at the base head's
// size for flat, and grown by one pixel on each side for outer.
//
// The outer hat grows the canvas by two columns and one row in standing, which
// is measured (22x32 -> 24x33). The whole character shifts by (1,1) to make
// room, so the base head lands at x1..22 y1..16, the hat ring around it covers
// x0..23 y0..17 (the measured 24x18 overlay around a 22x16 head), and the body
// starts one row lower. Other poses keep their measured canvas, per docs/design-notes.md's
// note that their outline=0 size does not depend on hat emptiness.
func buildFrame(r resolved, model Model, px *image.NRGBA) (int, int, []drawFace) {
	spec := poseLayout(r.pose, r.view)
	w, h := spec.w, spec.h
	ox, oy := 0, 0
	// An outer hat only has anything to draw when a rendered head-overlay face
	// is non-empty; when it is empty, hatLayer=outer must be byte-identical to
	// off (docs/design-notes.md's correction to the canvas rule).
	hatVisible := r.hat == hatOuter && headOverlayVisible(px, model)
	// The +2x+1 canvas is measured for standing only; the fixed-size poses keep
	// their measured size, so there the ring is simply clipped by the canvas.
	outer := hatVisible && r.pose == poseStanding
	if outer {
		w += 2
		h += 1
		ox, oy = 1, 1
	}
	inflate := 0
	if hatVisible {
		inflate = 1
	}

	side := sideFace(r.view)
	rows := Parts(model)
	byName := make(map[string]Part, len(rows))
	for _, p := range rows {
		byName[p.Name] = p
	}

	base := make([]drawFace, 0, 2*int(numRoles))
	var over, hat []drawFace

	// Paint order is a property of the POSE, not a fixed far-to-near sweep.
	// Standing orders the boxes back to front by depth. Crouching is different:
	// the legs fold up IN FRONT of the torso, so painting them first would let
	// the torso's wide front cover them. The capture confirms it - the body
	// front is visible only at x9..12 in crouching because the legs sit on
	// x13..21.
	for _, role := range paintOrder(r.pose) {
		name := rolePartName(role, r.view)
		part := byName[name]
		g := spec.parts[role]

		// Paint the part's faces in the order the layout gives them. The
		// measured capture shows the torso's one-column side sliver painting
		// OVER its own front at x8 y17..25, which is why the side face comes
		// later in that part's list; for the poses that expose a bottom or top
		// face, the list order is the occlusion order measured for that pose.
		for _, fg := range g.faces {
			if fg.dst.empty() {
				continue
			}
			gain := faceTier(role, fg.face, r.pose)
			if fg.tier != 0 {
				gain = fg.tier
			}
			rowGain, ovr := -1, false
			if fg.firstRowTier != 0 {
				rowGain, ovr = shadeGain(fg.firstRowTier, r.shading), true
			} else if fg.face == FaceFront {
				if t, ok := topRowTier(role, r.pose); ok {
					rowGain, ovr = shadeGain(t, r.shading), true
				}
			}
			base = append(base, drawFace{
				part:             name,
				face:             fg.face,
				src:              part.Face(fg.face),
				dst:              fg.dst.shifted(ox, oy),
				gain:             shadeGain(gain, r.shading),
				firstRowGain:     rowGain,
				overrideFirstRow: ovr,
				transposed:       fg.transposed,
			})
		}

		ov, ok := part.OverlayOf()
		if !ok {
			continue
		}
		if role == roleHead {
			if r.hat == hatOff {
				continue
			}
			if !g.sideRect().empty() {
				hat = append(hat, drawFace{
					part: ov.Name,
					face: side,
					src:  ov.Face(side),
					dst:  g.sideRect().inflated(inflate).shifted(ox, oy),
					gain: shadeGain(tierSide, r.shading),
				})
			}
			if !g.frontRect().empty() {
				hat = append(hat, drawFace{
					part: ov.Name,
					face: FaceFront,
					src:  ov.Face(FaceFront),
					dst:  g.frontRect().inflated(inflate).shifted(ox, oy),
					gain: shadeGain(tierFront, r.shading),
				})
			}
			continue
		}
		// Jacket, sleeves and trousers: always drawn, regardless of hatLayer.
		// Same face list and order as the base layer.
		for _, fg := range g.faces {
			if fg.dst.empty() {
				continue
			}
			gain := faceTier(role, fg.face, r.pose)
			if fg.tier != 0 {
				gain = fg.tier
			}
			rowGain, ovr := -1, false
			if fg.firstRowTier != 0 {
				rowGain, ovr = shadeGain(fg.firstRowTier, r.shading), true
			} else if fg.face == FaceFront {
				if t, ok := topRowTier(role, r.pose); ok {
					rowGain, ovr = shadeGain(t, r.shading), true
				}
			}
			over = append(over, drawFace{
				part:             ov.Name,
				face:             fg.face,
				src:              ov.Face(fg.face),
				dst:              fg.dst.shifted(ox, oy),
				gain:             shadeGain(gain, r.shading),
				firstRowGain:     rowGain,
				overrideFirstRow: ovr,
				transposed:       fg.transposed,
			})
		}
	}

	faces := make([]drawFace, 0, len(base)+len(over)+len(hat))
	faces = append(faces, base...)
	faces = append(faces, over...)
	faces = append(faces, hat...)

	// view=left mirrors the GEOMETRY, not the finished image: the camera moved
	// to the other side, so the visible side face changes side of the sprite
	// and the rows swap near/far. The side texture itself was already swapped
	// to sideB above, so an asymmetric skin comes out right while a mirror of
	// the view=right sprite would not.
	if r.view == viewLeft {
		for i := range faces {
			faces[i].dst.X = w - faces[i].dst.X - faces[i].dst.W
		}
	}
	return w, h, faces
}

// headOverlayVisible reports whether any of the head overlay's rendered faces
// has a pixel with alpha > 0. Only front, sideA, sideB and up count; back and
// down never trigger the outer-hat canvas growth.
//
// This is checked in SOURCE space on purpose: the growth decision must not
// depend on where or how large the overlay is drawn, only on whether there is
// anything to draw. A fully transparent head overlay makes hatLayer=outer a
// no-op, which is the correction recorded in docs/design-notes.md.
func headOverlayVisible(px *image.NRGBA, model Model) bool {
	parts := Parts(model)
	for _, p := range parts {
		if p.Name != "head_overlay" {
			continue
		}
		for _, f := range [...]Face{FaceFront, FaceSideA, FaceSideB, FaceUp} {
			if rectHasAlpha(px, p.Face(f)) {
				return true
			}
		}
	}
	return false
}

// rectHasAlpha reports whether any pixel of r has non-zero alpha. The rectangle
// is intersected with the image bounds first, so a table entry that runs past
// the texture cannot panic.
func rectHasAlpha(px *image.NRGBA, r Rect) bool {
	b := px.Bounds()
	x0, y0 := r.X, r.Y
	x1, y1 := r.X+r.W, r.Y+r.H
	if x0 < b.Min.X {
		x0 = b.Min.X
	}
	if y0 < b.Min.Y {
		y0 = b.Min.Y
	}
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if px.Pix[px.PixOffset(x, y)+3] != 0 {
				return true
			}
		}
	}
	return false
}

// blitFace samples one face into dst with nearest-neighbour and composites it
// straight-alpha over whatever is already there.
//
// For every destination pixel the table supplies the source texel; its colour
// is multiplied by the face's shading gain and the alpha is left alone. Fully
// transparent source texels are skipped, which is what lets an overlay sit on
// top of its base layer without punching holes in it.
func blitFace(src, dst *image.NRGBA, f drawFace) {
	if src == nil || dst == nil || f.dst.empty() {
		return
	}
	b := src.Bounds()
	if f.src.X < b.Min.X || f.src.Y < b.Min.Y ||
		f.src.X+f.src.W > b.Max.X || f.src.Y+f.src.H > b.Max.Y {
		return
	}
	t := lookupTable(SampleKey{
		Part:       f.part,
		Face:       f.face,
		SrcW:       f.src.W,
		SrcH:       f.src.H,
		DstW:       f.dst.W,
		DstH:       f.dst.H,
		Transposed: f.transposed,
	})

	dw, dh := dst.Rect.Dx(), dst.Rect.Dy()
	if f.dst.X >= dw || f.dst.Y >= dh {
		return
	}
	// Clip the destination rectangle to the canvas. The tables are indexed by
	// the unclipped coordinates, so the loop starts at the first visible one.
	firstX, firstY := 0, 0
	if f.dst.X < 0 {
		firstX = -f.dst.X
	}
	if f.dst.Y < 0 {
		firstY = -f.dst.Y
	}
	lastX, lastY := f.dst.W, f.dst.H
	if f.dst.X+lastX > dw {
		lastX = dw - f.dst.X
	}
	if f.dst.Y+lastY > dh {
		lastY = dh - f.dst.Y
	}

	srcBase := src.PixOffset(f.src.X, f.src.Y)
	for dy := firstY; dy < lastY; dy++ {
		row := t.Rows[dy]
		if row < 0 {
			continue
		}
		// The first destination row of a front face carries its own measured
		// tier; every other row uses the face's. This is a property of the row,
		// not of the source texel, so it must not disturb the sampling tables.
		gain := f.gain
		if dy == 0 && f.overrideFirstRow {
			gain = f.firstRowGain
		}
		// The torso's front face samples different columns on its top row; see
		// SampleTable.FirstRowCols.
		colMap := t.Cols
		if dy == 0 && t.FirstRowCols != nil {
			colMap = t.FirstRowCols
		}
		for dx := firstX; dx < lastX; dx++ {
			col := colMap[dx]
			if col < 0 {
				continue
			}
			sx, sy := col, row
			if f.transposed {
				sx, sy = row, col
			}
			if sx >= f.src.W || sy >= f.src.H {
				continue
			}
			si := srcBase + sy*src.Stride + sx*4
			s := src.Pix[si : si+4 : si+4]
			if s[3] == 0 {
				continue
			}
			di := dst.PixOffset(f.dst.X+dx, f.dst.Y+dy)
			blendOver(dst.Pix[di:di+4:di+4], s, gain)
		}
	}
}

// blendOver composites one straight-alpha source texel over one destination
// texel, applying the shading gain to the source colour first:
//
//	out = v*gain/1000          (integer)
//	a   = sa + da*(255-sa)/255
//	c   = (sc*sa + dc*da*(255-sa)/255) / a
//
// The gain is a per-mille multiplier (1000 = unchanged), so shading=0 is an
// exact identity for every face and every pixel.
func blendOver(d, s []uint8, gain int) {
	if gain <= 0 {
		return
	}
	sa := uint32(s[3])
	if sa == 0 {
		return
	}
	var sr, sg, sb uint8
	if gain >= 1000 {
		sr, sg, sb = s[0], s[1], s[2]
	} else {
		// Round half up, not truncate. The reference's own 0.920 and 0.780 bands
		// prove it: 255*920/1000 truncates to 234 but the capture reads 235, and
		// 255*780/1000 truncates to 198 while the capture reads 199. Truncating
		// here is what produced the bulk of the 1-2 LSB spread across the sprite
		// in the first same-input comparison.
		g := uint32(gain)
		sr = uint8((uint32(s[0])*g + 500) / 1000)
		sg = uint8((uint32(s[1])*g + 500) / 1000)
		sb = uint8((uint32(s[2])*g + 500) / 1000)
	}
	da := uint32(d[3])
	if sa == 255 || da == 0 {
		d[0], d[1], d[2], d[3] = sr, sg, sb, uint8(sa)
		return
	}
	inv := 255 - sa
	back := da * inv / 255
	outA := sa + back
	if outA == 0 {
		return
	}
	half := outA / 2
	d[0] = uint8((uint32(sr)*sa + uint32(d[0])*back + half) / outA)
	d[1] = uint8((uint32(sg)*sa + uint32(d[1])*back + half) / outA)
	d[2] = uint8((uint32(sb)*sa + uint32(d[2])*back + half) / outA)
	d[3] = uint8(outA)
}
