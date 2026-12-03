package encode

import "testing"

// An encoder's name is shown on the dashboard in plain words: the card or processor it runs on.
func TestEncoderWordsAreThePlainName(t *testing.T) {
	for name, want := range map[string]string{
		"hevc_qsv": "Intel Quick Sync", "h264_qsv": "Intel Quick Sync",
		"hevc_nvenc": "NVIDIA NVENC", "h264_vaapi": "VA-API",
		"libx265": "CPU x265", "libx264": "CPU x264", "libsvtav1": "CPU SVT-AV1",
		"copy": "", "": "", "mystery_enc": "mystery_enc",
	} {
		if got := EncoderWords(name); got != want {
			t.Errorf("EncoderWords(%q) = %q; want %q", name, got, want)
		}
	}
}
