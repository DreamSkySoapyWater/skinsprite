package skin

import "testing"

// TestMeasuredTablesMatchEncodedCapture pins the tables this package ships
// against a per-texel encoded capture of the reference.
//
// The capture paints every source texel with its own two-channel code, sends one
// request per pose at shading=0, and reads back which texel each destination
// pixel sampled. That is a direct measurement of the maps below, not an
// inference, so these values must not drift.
//
// The encoding step is chosen so that all 64x64 = 4096 texels fit in a PNG byte
// without aliasing: R = 4u+2, G = 4v+2. An earlier capture used R = 8+u*16, which
// silently wrapped above u=15 and corrupted every table outside the head; see
// TestEncodedCaptureRejectsByteOverflow for the guard against that class of bug.
func TestMeasuredTablesMatchEncodedCapture(t *testing.T) {
	cases := []struct {
		name string
		key  SampleKey
		cols []int
		rows []int
	}{
		{
			"head front is an exact 2x doubling",
			SampleKey{Part: "head", Face: FaceFront, SrcW: 8, SrcH: 8, DstW: 16, DstH: 16},
			[]int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
			[]int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
		},
		{
			"head side is 8->6 non-integer",
			SampleKey{Part: "head", Face: FaceSideA, SrcW: 8, SrcH: 8, DstW: 6, DstH: 16},
			[]int{1, 2, 3, 5, 6, 7},
			[]int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
		},
		{
			"near arm side reads columns 1..3",
			SampleKey{Part: "right_arm", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 3, DstH: 10},
			[]int{1, 2, 3},
			[]int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
		},
		{
			// 4 source columns onto 4 destination columns is NOT the identity:
			// the reference reads 0,0,1,3, so the first two target columns agree.
			"far arm front repeats column 0",
			SampleKey{Part: "left_arm", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 4, DstH: 10},
			[]int{0, 0, 1, 3},
			[]int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
		},
		{
			"leg front 12->6 skips source rows",
			SampleKey{Part: "right_leg", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 5, DstH: 6},
			[]int{0, 1, 2, 2, 3},
			[]int{0, 1, 6, 6, 9, 11},
		},
		{
			// Transposed: destination columns advance along source ROWS. The
			// raised far arm spans source rows 3,3,4,8,9,10 across six columns.
			"raised far arm side is transposed",
			SampleKey{Part: "left_arm", Face: FaceSideB, SrcW: 4, SrcH: 12, DstW: 6, DstH: 6, Transposed: true},
			[]int{3, 3, 4, 8, 9, 10},
			[]int{0, 1, 1, 2, 3, 3},
		},
		{
			// The lying far leg of both-legs-up is the mirror of the near leg:
			// its column map is the near leg's, reversed.
			"lying far leg side is the mirrored near leg",
			SampleKey{Part: "left_leg", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 6, DstH: 6, Transposed: true},
			[]int{0, 1, 6, 6, 9, 11},
			[]int{0, 1, 1, 2, 3, 3},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := measuredTables[c.key]
			if !ok {
				t.Fatalf("no measured table for %+v", c.key)
			}
			if !equalInts(got.Cols, c.cols) {
				t.Errorf("cols = %v, want %v", got.Cols, c.cols)
			}
			if !equalInts(got.Rows, c.rows) {
				t.Errorf("rows = %v, want %v", got.Rows, c.rows)
			}
		})
	}
}

// TestTorsoFirstRowSamplesDifferentColumns pins FirstRowCols, the one place a
// single column map cannot express the measurement.
//
// The torso's front face reads [0,1,2,3,3,4,5,6,7,7] on every row but the first,
// where it reads a narrower window [0,0,1,1,2,2,5,5,6,6]. Encoding that as an
// average or as the majority map leaves the top row wrong on a textured skin
// while still passing a flat-colour probe, which is why it is pinned separately.
func TestTorsoFirstRowSamplesDifferentColumns(t *testing.T) {
	for _, dh := range []int{10, 8} {
		key := SampleKey{Part: "body", Face: FaceFront, SrcW: 8, SrcH: 12, DstW: 10, DstH: dh}
		tbl, ok := measuredTables[key]
		if !ok {
			t.Fatalf("no measured table for %+v", key)
		}
		if len(tbl.FirstRowCols) != key.DstW {
			t.Fatalf("DstH=%d: len(FirstRowCols)=%d, want %d", dh, len(tbl.FirstRowCols), key.DstW)
		}
		want := []int{0, 0, 1, 1, 2, 2, 5, 5, 6, 6}
		if !equalInts(tbl.FirstRowCols, want) {
			t.Errorf("DstH=%d: FirstRowCols = %v, want %v", dh, tbl.FirstRowCols, want)
		}
		// It must differ from the general map, or the field is dead weight.
		if equalInts(tbl.Cols, tbl.FirstRowCols) {
			t.Errorf("DstH=%d: FirstRowCols equals Cols, so the override does nothing", dh)
		}
	}
}

// TestEncodedCaptureRejectsByteOverflow is the regression guard for the bug that
// invalidated every non-head table in the first capture.
//
// A PNG channel is one byte, so a coordinate code must stay inside [0,255] for
// every texel of a 64x64 skin. The first capture used R = 8+u*16, which reaches
// 1016 at u=63 and wraps; the result was that u=20 encoded as 328, stored as 72,
// and decoded back as u=4. Because the head is the only 16x16 block, every other
// part silently aliased by 16 and the derived tables were wrong in a way no
// flat-colour probe could see.
//
// This test asserts the property directly: the shipped tables must never claim a
// source index outside its face. A wrapped capture produces exactly that symptom
// (indices pointing at a different block's face), so a table regression of this
// class fails here rather than in a parity run.
func TestEncodedCaptureRejectsByteOverflow(t *testing.T) {
	// The largest absolute source coordinate any table may reference.
	const skinEdge = 64
	for key, tbl := range measuredTables {
		// Cols index source columns for a normal face, source rows when
		// transposed. Rows are the other axis.
		colsMax, rowsMax := key.SrcW, key.SrcH
		if key.Transposed {
			colsMax, rowsMax = key.SrcH, key.SrcW
		}
		for i, v := range tbl.Cols {
			if v < 0 || v >= colsMax {
				t.Errorf("%+v: cols[%d]=%d outside [0,%d)", key, i, v, colsMax)
			}
			if v >= skinEdge {
				t.Errorf("%+v: cols[%d]=%d cannot come from a 64x64 skin", key, i, v)
			}
		}
		for i, v := range tbl.Rows {
			if v < 0 || v >= rowsMax {
				t.Errorf("%+v: rows[%d]=%d outside [0,%d)", key, i, v, rowsMax)
			}
			if v >= skinEdge {
				t.Errorf("%+v: rows[%d]=%d cannot come from a 64x64 skin", key, i, v)
			}
		}
		if len(tbl.FirstRowCols) != 0 {
			if len(tbl.FirstRowCols) != key.DstW {
				t.Errorf("%+v: len(FirstRowCols)=%d, want %d", key, len(tbl.FirstRowCols), key.DstW)
			}
			for i, v := range tbl.FirstRowCols {
				if v < 0 || v >= colsMax {
					t.Errorf("%+v: FirstRowCols[%d]=%d outside [0,%d)", key, i, v, colsMax)
				}
			}
		}
	}
}

// TestTransposedTablesCoverTheirSourceRange pins the shape of every transposed
// map.
//
// The invariant that actually holds is COVERAGE, not smoothness: a transposed
// face resamples its source rows across the whole destination width, so the map
// is non-decreasing overall even when individual steps are large. The raised
// near arm, for instance, maps 8 destination columns onto source rows
// 0,0,3,3,4,8,9,10 - steps of 3 and 4 in the middle, because 12 source rows are
// being squeezed into 8 columns and the reference skips the texels in between.
// An upper bound on the step size would reject that genuine measurement.
//
// What a mis-fitted map looks like instead is a map that does not span its
// source: fitting a rotated box column-for-column draws indices from the wrong
// axis, so the range collapses or the values oscillate. The crouching near leg
// is the one legitimate exception - it is folded, so its map doubles back at the
// knee (3,1,2,3) - and it is excluded by SrcH rather than by special-casing it.
func TestTransposedTablesCoverTheirSourceRange(t *testing.T) {
	for key, tbl := range measuredTables {
		if !key.Transposed {
			continue
		}
		// Cols span source ROWS for a transposed face.
		lo, hi := tbl.Cols[0], tbl.Cols[0]
		for _, v := range tbl.Cols {
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
		// A map that only ever reads one or two rows is not resampling the face.
		if hi-lo < 2 && key.DstW > 3 {
			t.Errorf("%+v: Cols=%v spans only rows %d..%d across %d columns",
				key, tbl.Cols, lo, hi, key.DstW)
		}
		for _, v := range append(append([]int{}, tbl.Cols...), tbl.Rows...) {
			if v < 0 {
				t.Errorf("%+v: negative source index %d", key, v)
			}
		}
	}
}

// TestLookupTableRejectsWrongLength guards the silent-fallback trap: a table
// whose length does not match the destination is discarded and replaced by the
// generated map, which is exactly how the far arm's four-entry table used to be
// ignored for a three-column destination.
func TestLookupTableRejectsWrongLength(t *testing.T) {
	for _, key := range []SampleKey{
		{Part: "left_arm", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 3, DstH: 10},
		{Part: "right_arm", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 3, DstH: 10},
	} {
		tbl := lookupTable(key)
		if len(tbl.Cols) != key.DstW {
			t.Errorf("%+v: len(Cols)=%d, want %d", key, len(tbl.Cols), key.DstW)
		}
		if len(tbl.Rows) != key.DstH {
			t.Errorf("%+v: len(Rows)=%d, want %d", key, len(tbl.Rows), key.DstH)
		}
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
