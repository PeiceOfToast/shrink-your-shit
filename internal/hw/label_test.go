// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
)

// The hardware report's family label and the encoders API's encoder name are one set of words: a family and the encoder
// that runs on it give the same name for the same card.
func TestTheFamilyLabelAndTheEncoderNameAreTheSameWords(t *testing.T) {
	cases := []struct {
		family  encode.Family
		encoder string
		vendor  string
	}{
		{encode.FamilyNVENC, "hevc_nvenc", ""},
		{encode.FamilyQSV, "hevc_qsv", ""},
		{encode.FamilyVAAPI, "hevc_vaapi", vendorIntel},
		{encode.FamilyVAAPI, "hevc_vaapi", vendorAMD},
		{encode.FamilyVAAPI, "hevc_vaapi", "0x10de"},
		{encode.FamilyAMF, "hevc_amf", ""},
		{encode.FamilyCPU, "libx265", ""},
	}
	for _, tc := range cases {
		label := FamilyLabel(string(tc.family), tc.vendor)
		name := encode.EncoderWords(tc.encoder, tc.vendor)
		if label != name {
			t.Errorf("%s on vendor %s: the family says %q and the encoder %s says %q; want one set of words",
				tc.family, tc.vendor, label, tc.encoder, name)
		}
	}
}
