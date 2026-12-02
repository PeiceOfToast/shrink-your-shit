// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
)

// useOSRelease points the distro read at a fixture file for the rest of the test.
func useOSRelease(t *testing.T, content string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "os-release")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	old := osReleaseFile
	osReleaseFile = p
	t.Cleanup(func() { osReleaseFile = old })
}

// useDriverFolder points the libva driver folders at an empty folder, or one holding the Intel iHD driver.
func useDriverFolder(t *testing.T, withIHD bool) {
	t.Helper()
	dir := t.TempDir()
	if withIHD {
		if err := os.WriteFile(filepath.Join(dir, "iHD_drv_video.so"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := driDirs
	driDirs = []string{dir}
	t.Cleanup(func() { driDirs = old })
}

const (
	osDebian13 = "PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nID=debian\nVERSION_ID=\"13\"\n"
	osDebian12 = "ID=debian\nVERSION_ID=\"12\"\n"
	osUbuntu   = "ID=ubuntu\nVERSION_ID=\"24.04\"\n"
	osArch     = "ID=arch\n"
)

// Each distro names the package its Intel media driver comes in: Debian 13 in main, the others in their non-free
// or multiverse section.
func TestIntelDriverAdviceByDistro(t *testing.T) {
	cases := []struct {
		name, osrel, want string
	}{
		{"Debian 13 takes the main-section driver",
			osDebian13, "Intel media driver not installed: apt install intel-media-va-driver vainfo, then run the encoder test again."},
		{"Debian 12 takes the non-free driver",
			osDebian12, "Intel media driver not installed: apt install intel-media-va-driver-non-free (enable non-free in your apt sources first), then run the encoder test again."},
		{"Ubuntu takes the multiverse driver",
			osUbuntu, "Intel media driver not installed: apt install intel-media-va-driver-non-free (enable multiverse first), then run the encoder test again."},
		{"an unknown distro names both",
			osArch, "Intel media driver not installed: on Debian 13 apt install intel-media-va-driver vainfo; on Debian 12 or Ubuntu apt install intel-media-va-driver-non-free (enable non-free or multiverse first), then run the encoder test again."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useOSRelease(t, tc.osrel)
			useDriverFolder(t, false)
			c := Candidate{Encoder: "hevc_vaapi", Family: encode.FamilyVAAPI, Codec: "hevc", Device: "/dev/dri/renderD128", Vendor: vendorIntel}
			if got := plainReasonOn(c, errString("run ffmpeg: ffmpeg exited with code 218: [hevc_vaapi @ 0x1] No usable encoding entrypoint found for profile VAProfileHEVCMain (17)."), false); got != tc.want {
				t.Errorf("reason = %q\nwant      %q", got, tc.want)
			}
		})
	}
}

// With the iHD driver installed, a missing encode entrypoint is the chip's own limit, not a missing driver: the
// advice to install a driver would be wrong. Without it, the install advice stands.
func TestIntelEntrypointNamesTheChipWhenTheDriverIsThere(t *testing.T) {
	useOSRelease(t, osDebian13)
	c := Candidate{Encoder: "av1_vaapi", Family: encode.FamilyVAAPI, Codec: "av1", Device: "/dev/dri/renderD128", Vendor: vendorIntel}
	msg := "run ffmpeg: ffmpeg exited with code 218: [av1_vaapi @ 0x1] No usable encoding entrypoint found for profile VAProfileAV1Profile0 (21)."

	useDriverFolder(t, true)
	if got := plainReasonOn(c, errString(msg), false); got != "this card's VA-API driver has no AV1 encoder" {
		t.Errorf("driver installed: reason = %q; want the chip's own limit", got)
	}

	useDriverFolder(t, false)
	if got := plainReasonOn(c, errString(msg), false); !strings.HasPrefix(got, "Intel media driver not installed") {
		t.Errorf("driver missing: reason = %q; want the install advice", got)
	}
}

// A QSV card whose runtime is missing converts through VA-API when a VA-API card proved on the same machine, and the
// QSV line says what the distro needs. With no VA-API card to fall back to, the line stays the plain runtime sentence.
func TestQSVRuntimeMissingNamesThePackagesWhenVAAPIProves(t *testing.T) {
	useOSRelease(t, osDebian13)
	qsv := Verdict{Candidate: Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"}, Reason: qsvNoRuntime}
	vaapi := Verdict{Candidate: Candidate{Encoder: "hevc_vaapi", Family: encode.FamilyVAAPI, Codec: "hevc"}, Available: true}

	withVAAPI := Inventory{Verdicts: []Verdict{qsv, vaapi}}
	settleQSVRuntime(&withVAAPI)
	if got := withVAAPI.Verdicts[0].Reason; got != qsvRuntimeAdvice() {
		t.Errorf("with VA-API proved: QSV reason = %q; want %q", got, qsvRuntimeAdvice())
	}

	alone := Inventory{Verdicts: []Verdict{qsv}}
	settleQSVRuntime(&alone)
	if got := alone.Verdicts[0].Reason; got != qsvNoRuntime {
		t.Errorf("with no VA-API card: QSV reason = %q; want %q", got, qsvNoRuntime)
	}
}

// The QSV line names the packages each distro needs. Debian 13 says which chips the runtime is for, since older chips
// have no Quick Sync there (the installer's own note). Every line says the card still converts through VA-API, and the
// text is true on any chip, so no chip check is needed.
func TestQSVRuntimeAdviceByDistro(t *testing.T) {
	const tail = " This card still converts through VA-API."
	cases := []struct {
		name, osrel, want string
	}{
		{"Debian 13 names the runtime and the chips it is for",
			osDebian13, "QSV not available: on Debian 13, Tiger Lake (11th gen) and newer need apt install libvpl2 libmfx-gen1.2; older chips have no Quick Sync there." + tail},
		{"Ubuntu 24.04 names the packages for both releases",
			osUbuntu, "QSV not available: apt install libvpl2 libmfx-gen1.2 (Debian 13, Ubuntu 24.04)." + tail},
		{"Debian 12 needs the non-free Intel runtime",
			osDebian12, "QSV not available: Quick Sync on Debian 12 needs the non-free Intel runtime (enable non-free in your apt sources first)." + tail},
		{"an unknown distro names the packages with their releases",
			osArch, "QSV not available: Debian 13 and Ubuntu 24.04 need apt install libvpl2 libmfx-gen1.2 (Debian 13: Tiger Lake and newer); Debian 12 needs the non-free Intel runtime." + tail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useOSRelease(t, tc.osrel)
			if got := qsvRuntimeAdvice(); got != tc.want {
				t.Errorf("advice = %q\nwant   %q", got, tc.want)
			}
		})
	}
}

// A render-node complaint from the QSV path is the same missing-runtime reading as the MFX session error, and it is
// never read as a driver fault. Another family's render text keeps its own words.
func TestQSVRenderTextReadsAsTheRuntime(t *testing.T) {
	qsv := Candidate{Encoder: "h264_qsv", Family: encode.FamilyQSV, Codec: "h264", Device: "/dev/dri/renderD128"}
	if got := plainReasonOn(qsv, errString("run ffmpeg: ffmpeg exited with code 1: No renders available"), false); got != qsvNoRuntime {
		t.Errorf("QSV render text = %q; want %q", got, qsvNoRuntime)
	}
	vaapi := Candidate{Encoder: "h264_vaapi", Family: encode.FamilyVAAPI, Codec: "h264", Device: "/dev/dri/renderD128"}
	if got := plainReasonOn(vaapi, errString("run ffmpeg: ffmpeg exited with code 1: No renders available"), false); got == qsvNoRuntime {
		t.Errorf("a VA-API card got the QSV runtime sentence: %q", got)
	}
}
