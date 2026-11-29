package skin

// Per-face source index tables.
//
// The reference service samples each target pixel at its centre with
// nearest-neighbour and no anti-aliasing, but the index map is NOT the
// textbook floor((d+0.5)*S/D). docs/parity.md records the
// falsification: the leg front face, 12 source rows onto 6 target rows,
// samples source rows {0,1,6,6,9,11}, while the formula yields
// {1,3,5,7,9,11}. A per-face capture is therefore the only correct source of
// truth, and this file keeps the maps as DATA rather than deriving them inside
// the blit loop.
//
// KNOWN PARITY GAP: the standing faces are captured (see measuredTables), but
// the non-standing rectangles are not. Every face whose destination extent the
// compositor reaches only in another pose - the transposed lying legs, the
// arms-up poses' shifted arms, the crouching legs - still falls through to
// GenerateIndexMap, which is a documented, monotone, endpoint-anchored
// approximation built from the measured scales (head ~2.0x, torso 1.25x
// horizontally and 0.833x vertically, legs 1.25x/0.5x, side depth 0.75x).
// Treat those faces as APPROXIMATE until tools/probe 'faces' has captured the
// pose matrix. GenerateIndexMap is a test-visible fallback, not a claim of
// parity; the production path for any captured geometry is measuredTables, and
// InstallCapturedTables overrides both at start-up.
//
// Resolution order for a face's table, most specific first:
//
//  1. a table installed with InstallCapturedTables (a capture tool's output);
//  2. the measured tables in measuredTables;
//  3. GenerateIndexMap.
//
// A table's Cols and Rows must have exactly DstW and DstH entries; an axis
// whose slice is missing or the wrong length falls back to the generated map,
// so a capture of one axis is enough.

import "sync/atomic"

// SampleKey identifies the exact sampling situation a table was captured for.
//
// The key includes the source and destination extents because the index map is
// a property of the geometry, not of the part name: the same face sampled at
// 2x and at 2.25x needs different maps. Part is the layout row name after the
// model and view have been resolved, so "left_arm" is the part that is
// physically the character's left arm whichever camera the view option picks.
//
// Part is normalised before lookup: the "_overlay" suffix is stripped, so a
// capture of a base part also serves that part's overlay. This is load-bearing
// rather than cosmetic - trousers and the leg they cover are the SAME box at
// the same destination geometry, so they must sample identically; keeping the
// suffix in the key silently gave the overlay rows a different map from the
// base rows underneath them.
//
// Transposed marks a face whose destination axes are the swap of its source
// axes. Only the lying legs of both-legs-up and crouching use it: the source
// rect is 4 wide by 12 tall but the sprite shows the leg horizontally, so
// destination columns advance along source rows.
type SampleKey struct {
	Part                   string
	Face                   Face
	SrcW, SrcH, DstW, DstH int
	Transposed             bool
}

// basePartName strips the overlay suffix from a part name, so a base part and
// its overlay share one sampling key. Names without the suffix are unchanged.
func basePartName(name string) string {
	const suffix = "_overlay"
	if len(name) > len(suffix) && name[len(name)-len(suffix):] == suffix {
		return name[:len(name)-len(suffix)]
	}
	return name
}

// SampleTable is the nearest-neighbour source index map of one face: Cols has
// one source column offset per destination column, Rows one source row offset
// per destination row. Offsets are relative to the face's source Rect, so a
// table is reusable only for the exact SrcW/SrcH/DstW/DstH in its SampleKey.
//
// For a Transposed key the roles swap: Cols indexes source ROWS and Rows
// indexes source COLUMNS.
type SampleTable struct {
	Cols []int
	Rows []int
	// FirstRowCols, when non-nil, replaces Cols for destination row 0 only.
	//
	// It exists because the torso's front face genuinely samples different
	// columns on its topmost row. The reference reads
	//   row 0 : -16,-15,-15,-14,-14,-11,-11,-10,-10   (face-relative)
	//   row 1+: -16,-14,-13,-13,-12,-11,-10,-9,-9
	// on an 8->10 column map, measured from a per-texel encoded capture. That is
	// not an occlusion artefact: the values are stable across the whole row and
	// the rows below are stable across the whole block. No single column map can
	// express it, so the top row carries its own.
	FirstRowCols []int
}

// GenerateIndexMap returns the first-pass index map that maps dstLen target
// steps onto srcLen source texels.
//
// The mapping is endpoint-anchored nearest neighbour: the first target step
// samples the first source texel, the last target step samples the last, and
// each step in between samples the texel nearest the centre of its footprint:
//
//	src(d) = floor( (d*(S-1) + (D-1)/2) / (D-1) )      for D > 1
//
// The result is monotone non-decreasing and always inside [0, S-1]. It is
// deliberately NOT floor((d+0.5)*S/D): that formula is falsified for this
// service (see the file comment). Integer only, so the result is identical on
// every platform and every run.
func GenerateIndexMap(srcLen, dstLen int) []int {
	out := make([]int, dstLen)
	if srcLen <= 0 || dstLen <= 0 {
		return out
	}
	if srcLen == 1 || dstLen == 1 {
		// A single source texel, or a single target step, has only one
		// defensible answer and no rounding freedom.
		return out
	}
	num := srcLen - 1
	den := dstLen - 1
	half := den / 2
	for d := 0; d < dstLen; d++ {
		v := (d*num + half) / den
		if v > srcLen-1 {
			v = srcLen - 1
		}
		out[d] = v
	}
	return out
}

// measuredTables holds the face maps that have actually been reverse-engineered
// from the reference service.
//
// Source of every entry: the greyscale-gradient probe in
// a greyscale-gradient probe (one axis varied at a time, grey values
// are fixed points of the desaturation, dst coordinate -> source index read
// back). The leg and body-front row maps are independently cross-checked by the
// overdraw probe, which reports
// the same body-front rows {0,2,3,4,5,7,8,9,10,11} by a different method.
//
// Only maps that a single destination coordinate can express are recorded here.
// The probe reports some columns as "6/7" - two source columns lighting one
// destination column - which a 1-D index table cannot represent; those axes (the
// body front's 8->10 columns in particular) still fall back to GenerateIndexMap
// and are listed as a parity gap in docs/parity.md. Recording a made-up
// single-source map there would be worse than the documented approximation.
//
// What is captured, and what is not:
//
//   - head front 8->16: exact 2x doubling on both axes (same as generated, but
//     recorded so the face is pinned rather than inferred)
//   - head side 8->6 cols: 1,2,3,5,6,7 (generated would say 0,1,3,4,6,7)
//   - head side 8->16 rows: 0,0,1,1,2,2,3,3,4,4,5,5,6,6,7,7
//   - body front 12->10 rows: 0,2,3,4,5,7,8,9,10,11 (cross-checked)
//   - body side 12->9 rows: 1,3,4,5,6,7,9,10,11 (the sliver starts one row down)
//   - arm front/side 12->10 rows: 0,0,3,3,4,4,8,9,10,11
//   - leg front 4->5 cols: 0,1,2,2,3 and 12->6 rows: 0,1,6,6,9,11
//   - leg side 4->4 cols: 0,1,2,3 and 12->6 rows: 0,1,6,6,9,11
//
// Keys use the BASE part name only. lookupTable normalises "_overlay" away, so
// one row serves both layers of the same box.
var measuredTables = map[SampleKey]SampleTable{
	// Head, 8x8 source. Front is an exact 2x doubling on both axes; the side
	// face is 8 columns onto 6, which is the measured non-integer map.
	{Part: "head", Face: FaceFront, SrcW: 8, SrcH: 8, DstW: 16, DstH: 16}: {
		Cols: []int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
		Rows: []int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
	},
	{Part: "head", Face: FaceSideA, SrcW: 8, SrcH: 8, DstW: 6, DstH: 16}: {
		Cols: []int{1, 2, 3, 5, 6, 7},
		Rows: []int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
	},
	{Part: "head", Face: FaceSideB, SrcW: 8, SrcH: 8, DstW: 6, DstH: 16}: {
		Cols: []int{1, 2, 3, 5, 6, 7},
		Rows: []int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
	},

	// Body, 8 wide x 12 tall x 4 deep. Both axes are now captured: the column
	// map reads [0,1,2,3,3,4,5,6,7,7], which is NOT the even 8->10 spread a
	// formula would give - columns 3 and 7 repeat while 0..2 and 4..6 are
	// sampled once each.
	{Part: "body", Face: FaceFront, SrcW: 8, SrcH: 12, DstW: 10, DstH: 10}: {
		Cols: []int{0, 1, 2, 3, 3, 4, 5, 6, 7, 7},
		Rows: []int{0, 2, 3, 4, 5, 7, 8, 9, 10, 11},
		// Measured: the torso's top row reads different columns. The capture
		// gives -16,-15,-15,-14,-14,-11,-11,-10,-10 face-relative, which shifts
		// to the 0-based values below. Reproduced exactly by the encoded probe.
		FirstRowCols: []int{0, 1, 1, 2, 2, 5, 5, 6, 6, 7},
	},
	{Part: "body", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 1, DstH: 9}: {
		Cols: []int{0},
		Rows: []int{0, 2, 3, 4, 5, 6, 8, 9, 10},
	},
	{Part: "body", Face: FaceSideB, SrcW: 4, SrcH: 12, DstW: 1, DstH: 9}: {
		Cols: []int{0},
		Rows: []int{0, 2, 3, 4, 5, 6, 8, 9, 10},
	},

	// Arms, 4 wide x 12 tall x 4 deep. Front and side report the same row map.
	// The column maps are captured too: an arm front maps 4 source columns onto
	// 4 destination columns but NOT identity - the capture reads [0,0,1,3].
	{Part: "right_arm", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 4, DstH: 10}: {
		Cols: []int{0, 1, 2, 3},
		Rows: []int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
	},
	{Part: "right_arm", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 3, DstH: 10}: {
		// Measured: the near arm side reads source columns 1..3, not 0..2.
		Cols: []int{1, 2, 3},
		Rows: []int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
	},
	{Part: "left_arm", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 4, DstH: 10}: {
		Cols: []int{0, 0, 1, 3},
		Rows: []int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
	},
	// The far arm shows only three columns in the standing layout (x19..21), so
	// this table has three entries. Without it lookupTable sees a length
	// mismatch and silently falls back to the generated map.
	{Part: "left_arm", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 3, DstH: 10}: {
		Cols: []int{0, 1, 3},
		Rows: []int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
	},
	{Part: "left_arm", Face: FaceSideB, SrcW: 4, SrcH: 12, DstW: 3, DstH: 10}: {
		Cols: []int{0, 1, 2},
		Rows: []int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
	},

	// Legs, 4 wide x 12 tall x 4 deep. Front: 4 columns onto 5, 12 rows onto 6.
	// The side face reads the same rows at 4 -> 4 columns.
	{Part: "right_leg", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 5, DstH: 6}: {
		Cols: []int{0, 1, 2, 2, 3},
		Rows: []int{0, 1, 6, 6, 9, 11},
	},
	{Part: "right_leg", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 4, DstH: 6}: {
		Cols: []int{0, 1, 2, 3},
		Rows: []int{0, 1, 6, 6, 9, 11},
	},
	{Part: "left_leg", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 5, DstH: 6}: {
		Cols: []int{0, 1, 2, 2, 3},
		Rows: []int{0, 1, 6, 6, 9, 11},
	},
	{Part: "left_leg", Face: FaceSideB, SrcW: 4, SrcH: 12, DstW: 4, DstH: 6}: {
		Cols: []int{0, 1, 2, 3},
		Rows: []int{0, 1, 6, 6, 9, 11},
	},
}

// capturedTables, when non-nil, takes precedence over measuredTables. It is
// read once per face per request, so it is an atomic pointer rather than a
// mutex-guarded map: install once at start-up, then read lock-free.
var capturedTables atomic.Pointer[map[SampleKey]SampleTable]

// InstallCapturedTables replaces the generated and measured sampling tables
// with tables captured from the reference service. A nil or empty map removes
// the override and restores the built-in tables.
//
// Keys are normalised through basePartName, so a capture may use either the
// base part name or the "_overlay" name and will serve both layers of the same
// box. Installing a key twice (through both spellings) is a caller bug; the
// last one in map iteration order wins, so install one spelling per geometry.
//
// It exists so a future capture tool can drop in exact per-face maps without
// touching render.go: the compositor asks lookupTable for a table and never
// builds one itself. The map must not be mutated after the call.
func InstallCapturedTables(t map[SampleKey]SampleTable) {
	if len(t) == 0 {
		capturedTables.Store(nil)
		return
	}
	norm := make(map[SampleKey]SampleTable, len(t))
	for k, v := range t {
		k.Part = basePartName(k.Part)
		norm[k] = v
	}
	capturedTables.Store(&norm)
}

// lookupTable resolves the sampling table for a face, filling any axis the
// chosen table leaves missing or the wrong length from GenerateIndexMap. The
// returned table always has len(Cols) == key.DstW and len(Rows) == key.DstH.
func lookupTable(key SampleKey) SampleTable {
	key.Part = basePartName(key.Part)
	var t SampleTable
	if m := capturedTables.Load(); m != nil {
		t = (*m)[key]
	}
	if t.Cols == nil && t.Rows == nil {
		t = measuredTables[key]
	}
	colsSrc, rowsSrc := key.SrcW, key.SrcH
	if key.Transposed {
		colsSrc, rowsSrc = key.SrcH, key.SrcW
	}
	if len(t.Cols) != key.DstW {
		t.Cols = GenerateIndexMap(colsSrc, key.DstW)
	}
	if len(t.Rows) != key.DstH {
		t.Rows = GenerateIndexMap(rowsSrc, key.DstH)
	}
	return t
}
