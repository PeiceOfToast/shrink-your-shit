package encode

import "testing"

// An encoder's name is shown on the dashboard in the encoders API's words. VA-API names its card's maker from the
// PCI vendor the probe read; a vendor it does not know is "VA-API" alone.
func TestEncoderWordsAreTheEncodersAPIWords(t *testing.T) {
	for _, tc := range []struct{ name, vendor, want string }{
		{"hevc_qsv", "", "Intel Quick Sync"},
		{"h264_qsv", "0x8086", "Intel Quick Sync"},
		{"hevc_nvenc", "", "NVIDIA NVENC"},
		{"h264_vaapi", "0x8086", "Intel VA-API"},
		{"hevc_vaapi", "0x1002", "AMD VA-API"},
		{"hevc_vaapi", "", "VA-API"},
		{"hevc_amf", "0x1002", "AMD AMF"},
		{"libx265", "", "CPU (x265)"},
		{"libx264", "", "CPU (x264)"},
		{"libsvtav1", "", "CPU (SVT-AV1)"},
		{"copy", "", ""},
		{"", "", ""},
		{"mystery_enc", "", "mystery_enc"},
	} {
		if got := EncoderWords(tc.name, tc.vendor); got != tc.want {
			t.Errorf("EncoderWords(%q, %q) = %q; want %q", tc.name, tc.vendor, got, tc.want)
		}
	}
}
