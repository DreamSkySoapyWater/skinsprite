package skin

import "testing"

// TestMeasuredTablesMatchEncodedCapture pins the tables this package ships
// against a per-texel encoded capture of the reference.
//
// The capture painted every source texel with its own two-channel code
// (R=8+u*16, G=8+v*16, B=0), sent one request per pose at shading=0, and read
// back which texel each destination pixel sampled. That is a direct measurement
// of the maps below, not an inference, so these values must not drift.
//
// The entries that differ from what an even-spread formula produces are the
// interesting ones: the near arm's side face reads columns 1..3 (not 0..2), and
// the far arm shows only three columns in the standing layout.
func TestMeasuredTablesMatchEncodedCapture(t *testing.T) {
	cases := []struct {
		name string
		key  SampleKey
		cols []int
		rows []int
	}{
		{
			"near arm side reads columns 1..3",
			SampleKey{Part: "right_arm", Face: FaceSideA, SrcW: 4, SrcH: 12, DstW: 3, DstH: 10},
			[]int{1, 2, 3},
			[]int{0, 0, 3, 3, 4, 4, 8, 9, 10, 11},
		},
		{
			"head side is 8->6 non-integer",
			SampleKey{Part: "head", Face: FaceSideA, SrcW: 8, SrcH: 8, DstW: 6, DstH: 16},
			[]int{1, 2, 3, 5, 6, 7},
			[]int{0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7},
		},
		{
			"leg front 12->6 skips source rows",
			SampleKey{Part: "right_leg", Face: FaceFront, SrcW: 4, SrcH: 12, DstW: 5, DstH: 6},
			[]int{0, 1, 2, 2, 3},
			[]int{0, 1, 6, 6, 9, 11},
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
