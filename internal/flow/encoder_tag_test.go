// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import "testing"

// TestEncoderFromTagReadsTheEncoderName: an ENCODER tag is the encoder's name, with any library version before it
// dropped and the name in lower case (K4).
func TestEncoderFromTagReadsTheEncoderName(t *testing.T) {
	cases := map[string]string{
		"hevc_qsv":              "hevc_qsv",
		"Lavc60.3.100 HEVC_QSV": "hevc_qsv",
		"Lavc libx265":          "libx265",
		"  libsvtav1  ":         "libsvtav1",
		"":                      "",
	}
	for tag, want := range cases {
		if got := encoderFromTag(tag); got != want {
			t.Errorf("encoderFromTag(%q) = %q, want %q", tag, got, want)
		}
	}
}
