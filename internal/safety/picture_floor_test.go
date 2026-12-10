// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import "testing"

// TestEachFamilyReadsItsOwnFloor: every encoder family reads its own table entry; a name the check does not know,
// and no name at all, get the unknown floor (K4).
func TestEachFamilyReadsItsOwnFloor(t *testing.T) {
	cases := []struct {
		encoder string
		mean    float64
	}{
		{"libx265", 0.93},
		{"libx264", 0.93},
		{"libsvtav1", 0.93},
		{"hevc_nvenc", 0.93},
		{"av1_nvenc", 0.93},
		{"hevc_qsv", 0.93},
		{"h264_qsv", 0.93},
		{"hevc_vaapi", 0.93},
		{"h264_vaapi", 0.93},
		{"hevc_amf", 0.93},
		{"", 0.93},
		{"mystery", 0.93},
	}
	for _, c := range cases {
		if got := FloorFor(c.encoder); got.Mean != c.mean || got.Frame != 0.80 {
			t.Errorf("FloorFor(%q) = %+v, want mean %v frame 0.80", c.encoder, got, c.mean)
		}
	}
}

// TestChangingOneFloorChangesOnlyItsFamily: an entry is read from its own table, so a change to one family's entry
// moves that family alone (K4).
func TestChangingOneFloorChangesOnlyItsFamily(t *testing.T) {
	oldSoftware, oldQSV := softwareFloors["libx265"], cardFloors["_qsv"]
	t.Cleanup(func() { softwareFloors["libx265"], cardFloors["_qsv"] = oldSoftware, oldQSV })
	softwareFloors["libx265"] = Floor{Mean: 0.90, Frame: 0.80}
	cardFloors["_qsv"] = Floor{Mean: 0.91, Frame: 0.80}

	if got := FloorFor("libx265").Mean; got != 0.90 {
		t.Errorf("libx265 after its entry changed = %v, want 0.90", got)
	}
	if got := FloorFor("hevc_qsv").Mean; got != 0.91 {
		t.Errorf("hevc_qsv after its entry changed = %v, want 0.91", got)
	}
	untouched := map[string]float64{
		"libx264": 0.93, "libsvtav1": 0.93, "hevc_nvenc": 0.93, "h264_vaapi": 0.93, "mystery": 0.93,
	}
	for other, want := range untouched {
		if got := FloorFor(other).Mean; got != want {
			t.Errorf("%s moved to %v when another family's entry changed; want %v", other, got, want)
		}
	}
}
