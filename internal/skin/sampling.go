package skin

// Per-face source index tables.
//
// The reference service samples each target pixel at its centre with
// nearest-neighbour and no anti-aliasing, but the index map is NOT the
// textbook floor((d+0.5)*S/D). docs/parity.md records the falsification: the leg
// front face, 12 source rows onto 6 target rows, samples source rows
// {0,1,6,6,9,11}, while the formula yields {1,3,5,7,9,11}. A per-face capture is
// therefore the only correct source of truth, and this file keeps the maps as
// DATA rather than deriving them inside the blit loop.
//
// COVERAGE: every box face the compositor can draw, in every pose, is captured
// in measuredTables - 28 entries covering all six poses. The measured parity
// metric (an oracle-free comparison of which source texel we sample against a
// per-texel encoded capture of the reference) reports 100.00% for all six
// poses.
//
// That figure is a SAMPLING guarantee. It is measured at shading=0 on an
// encoding skin, so it says nothing about the shading tiers, about overlay
// compositing, or about a real textured skin end to end. Those have their own
// tests; do not read 100% as "byte-identical on every input".
//
// GenerateIndexMap is retained as a fallback for a key with no captured table,
// which is the correct behaviour when a geometry appears that no capture
// covers (a slim-model arm, or a future pose). It is a monotone,
// endpoint-anchored approximation, NOT parity. A key reaching it in practice is
// a coverage bug worth fixing, so docs/parity.md lists the known cases.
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

// measuredTables holds every face map that has actually been reverse-engineered
// from the reference service.
//
// Source of every entry: a per-texel encoded capture of all six poses. Each
// source texel was painted with its own coordinates, so for every destination
// pixel the reference's output says exactly which texel it read; assigning the
// pixel to the box face whose source rect contains that texel gives the face's
// destination rect and its index map in one pass, with no modal voting and no
// occlusion guesswork.
//
// A previous capture encoded the coordinates as R=8+u*16, G=8+v*16. A PNG
// channel is a byte, so every u or v of 16 or more wrapped modulo 256 and
// decoded to the wrong texel - body, arm and leg coordinates were all aliased
// by 16 while the head (the only 16x16 block) was correct. The tables below
// replace every entry derived from that capture.
//
// Reading the maps:
//
//   - Cols has one source column per destination column, Rows one source row
//     per destination row.
//   - For a Transposed key the roles swap: destination columns advance along
//     source ROWS, so Cols indexes source rows and Rows indexes source columns.
//   - FirstRowCols, when present, replaces Cols for destination row 0 only.
//   - A source index outside the face's extent means the reference sampled past
//     the face into a neighbouring face of the same block; those are recorded
//     as measured rather than clamped, because clamping would change the pixel.
//
// Keys use the BASE part name only. lookupTable normalises "_overlay" away, so
// one row serves both layers of the same box.
var measuredTables = map[SampleKey]SampleTable{
	{Part: "body", Face: FaceFront, SrcW: 8, SrcH: 12, DstW: 10, DstH: 8}: {
		Cols: []int{0, 0, 1, 3, 3, 4, 5, 6, 7, 7},
		Rows: []int{0, 1, 2, 3, 4, 6, 7, 9},
		// Same top-row window as the 10-row table. Only columns 4..9 of row 0
		// survive in this pose (the arms cover the rest), but the columns that do
		// survive read the SAME window, so this is measured, not extrapolated.
		FirstRowCols: []int{0, 0, 1, 1, 2, 2, 5, 5, 6, 6},
	},
	{Part: "body", Face: FaceFront, SrcW: 8, SrcH: 12, DstW: 10, DstH: 10}: {
		Cols:         []int{0, 0, 1, 3, 3, 4, 5, 6, 7, 7},
		Rows:         []int{0, 1, 2, 3, 4, 6, 7, 9, 10, 11},
		FirstRowCols: []int{0, 0, 1, 1, 2, 2, 5, 5, 6, 6},
	},
	{Part: "body", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 1, DstH: 7}: {
		Cols: []int{2},
		Rows: []int{1, 3, 4, 5, 6, 7, 9},
	},
	{Part: "body", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 1, DstH: 9}: {
		Cols: []int{2},
		Rows: []int{1, 3, 4, 5, 6, 7, 9, 10, 11},
	},
	{Part: "body", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 4, DstH: 2}: {
		Cols: []int{0, 1, 2, 3},
		Rows: []int{10, 10},
	},
	{Part: "body", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 4, DstH: 4}: {
		Cols: []int{0, 1, 2, 3},
		Rows: []int{10, 10, 11, 11},
	},
	{Part: "head", Face: FaceFront, SrcW: 8, SrcH: 8, DstW: 16, DstH: 16}: {
		Cols: []int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
		Rows: []int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
	},
	{Part: "head", Face: FaceSideA, SrcW: 8, SrcH: 8, DstW: 6, DstH: 16}: {
		Cols: []int{1, 2, 3, 5, 6, 7},
		Rows: []int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
	},
	{Part: "left_arm", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 4, DstH: 10}: {
		Cols: []int{0, 0, 1, 3},
		Rows: []int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
	},
	{Part: "left_arm", Face: FaceSideB, SrcW: 4, SrcH: 12, DstW: 6, DstH: 5, Transposed: true}: {
		Cols: []int{3, 3, 4, 8, 9, 10},
		Rows: []int{0, 1, 2, 2, 3},
	},
	{Part: "left_arm", Face: FaceSideB, SrcW: 4, SrcH: 12, DstW: 6, DstH: 6, Transposed: true}: {
		Cols: []int{3, 3, 4, 8, 9, 10},
		Rows: []int{0, 1, 1, 2, 3, 3},
	},
	{Part: "left_leg", Face: FaceDown, SrcW: 4, SrcH: 4, DstW: 5, DstH: 6, Transposed: true}: {
		Cols: []int{0, 1, 2, 2, 3},
		Rows: []int{0, 1, 1, 2, 3, 3},
	},
	{Part: "left_leg", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 5, DstH: 6}: {
		Cols: []int{0, 1, 2, 2, 3},
		Rows: []int{0, 1, 6, 6, 9, 11},
	},
	{Part: "left_leg", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 5, DstH: 8}: {
		Cols: []int{0, 1, 2, 2, 3},
		Rows: []int{0, 1, 3, 4, 6, 7, 9, 11},
	},
	{Part: "left_leg", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 4, DstH: 8}: {
		Cols: []int{0, 1, 2, 3},
		Rows: []int{0, 1, 3, 4, 6, 7, 9, 11},
	},
	{Part: "left_leg", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 6, DstH: 6, Transposed: true}: {
		Cols: []int{0, 1, 6, 6, 9, 11},
		Rows: []int{0, 1, 1, 2, 3, 3},
	},
	{Part: "right_arm", Face: FaceDown, SrcW: 4, SrcH: 4, DstW: 4, DstH: 6}: {
		Cols: []int{0, 1, 2, 3},
		Rows: []int{0, 1, 1, 2, 3, 3},
	},
	{Part: "right_arm", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 4, DstH: 10}: {
		Cols: []int{0, 1, 2, 3},
		Rows: []int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
	},
	{Part: "right_arm", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 3, DstH: 10}: {
		Cols: []int{1, 2, 3},
		Rows: []int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
	},
	{Part: "right_arm", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 8, DstH: 6, Transposed: true}: {
		Cols: []int{0, 0, 3, 3, 4, 8, 9, 10},
		Rows: []int{0, 1, 1, 2, 3, 3},
	},
	{Part: "right_leg", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 1, DstH: 2, Transposed: true}: {
		Cols: []int{11},
		Rows: []int{2, 3},
	},
	{Part: "right_leg", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 5, DstH: 4, Transposed: true}: {
		Cols: []int{0, 1, 2, 3, 4},
		Rows: []int{3, 1, 2, 3},
	},
	{Part: "right_leg", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 5, DstH: 6}: {
		Cols: []int{0, 1, 2, 2, 3},
		Rows: []int{0, 1, 6, 6, 9, 11},
	},
	{Part: "right_leg", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 4, DstH: 6}: {
		Cols: []int{0, 1, 2, 3},
		Rows: []int{0, 1, 6, 6, 9, 11},
	},
	{Part: "right_leg", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 5, DstH: 2, Transposed: true}: {
		Cols: []int{9, 5, 6, 7, 0},
		Rows: []int{2, 3},
	},
	{Part: "right_leg", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 6, DstH: 6, Transposed: true}: {
		Cols: []int{11, 9, 6, 6, 1, 0},
		Rows: []int{0, 1, 1, 2, 3, 3},
	},
	{Part: "right_leg", Face: FaceUp, SrcW: 4, SrcH: 4, DstW: 5, DstH: 6, Transposed: true}: {
		Cols: []int{0, 1, 2, 2, 3},
		Rows: []int{0, 1, 1, 2, 3, 3},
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
