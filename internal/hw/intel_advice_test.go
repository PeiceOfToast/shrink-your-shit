// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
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

// useCPUInfo points the chip read at a fixture /proc/cpuinfo whose model name is name.
func useCPUInfo(t *testing.T, name string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cpuinfo")
	if err := os.WriteFile(p, []byte("processor\t: 0\nmodel name\t: "+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := cpuinfoFile
	cpuinfoFile = p
	t.Cleanup(func() { cpuinfoFile = old })
}

// useDpkgStatus points the installed-package read at a fixture status file listing the packages as installed.
func useDpkgStatus(t *testing.T, installed ...string) {
	t.Helper()
	var b strings.Builder
	for _, pkg := range installed {
		b.WriteString("Package: " + pkg + "\nStatus: install ok installed\nVersion: 1\n\n")
	}
	p := filepath.Join(t.TempDir(), "status")
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	old := dpkgStatusFile
	dpkgStatusFile = p
	t.Cleanup(func() { dpkgStatusFile = old })
}

const (
	osDebian13 = "PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nID=debian\nVERSION_ID=\"13\"\n"
	osDebian12 = "ID=debian\nVERSION_ID=\"12\"\n"
	osUbuntu   = "ID=ubuntu\nVERSION_ID=\"24.04\"\n"
	osArch     = "ID=arch\n"
)

// Each distro names the package its Intel media driver comes in. Debian 12 and 13 have the free driver in main;
// Ubuntu 24.04 has the iHD driver in multiverse, which its default sources enable.
func TestIntelDriverAdviceByDistro(t *testing.T) {
	cases := []struct {
		name, osrel, want string
	}{
		{"Debian 13 takes the main-section driver",
			osDebian13, "Intel media driver not installed: apt install intel-media-va-driver vainfo, then run the encoder test again."},
		{"Debian 12 takes the main-section driver too",
			osDebian12, "Intel media driver not installed: apt install intel-media-va-driver vainfo, then run the encoder test again."},
		{"Ubuntu takes the multiverse driver",
			osUbuntu, "Intel media driver not installed: apt install intel-media-va-driver-non-free, then run the encoder test again."},
		{"an unknown distro names both",
			osArch, "Intel media driver not installed: apt install intel-media-va-driver vainfo on Debian 12 and 13; intel-media-va-driver-non-free on Ubuntu 24.04, then run the encoder test again."},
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

// Once the driver is removed, ffmpeg's VA-API device setup fails with "Error parsing global options: Input/output
// error" (the live check on Debian 13, guest 503). That is the missing driver, and the reason names its package. With
// the driver installed the same text is not read as a missing driver.
func TestVAAPIWithTheDriverRemovedNamesThePackage(t *testing.T) {
	useOSRelease(t, osDebian13)
	const removed = "run ffmpeg: ffmpeg exited with code 251: Error parsing global options: Input/output error"
	c := Candidate{Encoder: "h264_vaapi", Family: encode.FamilyVAAPI, Codec: "h264", Device: "/dev/dri/renderD128", Vendor: vendorIntel}

	useDriverFolder(t, false)
	if got := plainReasonOn(c, errString(removed), false); got != intelDriverAdvice() {
		t.Errorf("driver removed: reason = %q; want the install advice %q", got, intelDriverAdvice())
	}
	if got := plainReasonOn(c, errString("run ffmpeg: ffmpeg exited with code 1: Failed to initialise VAAPI connection: -1 (unknown libva error)"), false); got != intelDriverAdvice() {
		t.Errorf("init failure with the driver removed: reason = %q; want the install advice", got)
	}

	useDriverFolder(t, true)
	if got := plainReasonOn(c, errString(removed), false); strings.HasPrefix(got, "Intel media driver not installed") {
		t.Errorf("driver installed: reason = %q; the install advice would be wrong", got)
	}
}

// The QSV line names the packages each distro needs. Every line says the card still converts through VA-API, and
// the Debian 13 line is for a chip that can use Quick Sync with the runtime absent (see the next test).
func TestQSVRuntimeAdviceByDistro(t *testing.T) {
	const tail = " This card still converts through VA-API."
	cases := []struct {
		name, osrel, want string
	}{
		{"Debian 13 names the runtime for a Tiger Lake chip with none installed",
			osDebian13, "QSV not available: on Debian 13, Tiger Lake (11th gen) and newer need apt install libvpl2 libmfx-gen1.2; older chips have no Quick Sync there." + tail},
		{"Ubuntu 24.04 names the packages it has",
			osUbuntu, "QSV not available: apt install libvpl2 libmfx-gen1.2 (Ubuntu 24.04)." + tail},
		{"Debian 12 names the main-section runtime packages",
			osDebian12, "QSV not available: apt install libvpl2 libmfx-gen1.2 (Debian 12 main)." + tail},
		{"an unknown distro names the packages with their releases",
			osArch, "QSV not available: Debian 12, Debian 13 and Ubuntu 24.04 name libvpl2 and libmfx-gen1.2 (Debian 13: Tiger Lake and newer)." + tail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useOSRelease(t, tc.osrel)
			useCPUInfo(t, "11th Gen Intel(R) Core(TM) i5-1135G7 @ 2.40GHz")
			useDpkgStatus(t)
			if got := qsvRuntimeAdvice(""); got != tc.want {
				t.Errorf("advice = %q\nwant   %q", got, tc.want)
			}
		})
	}
}

// On Debian 13 the install line is only for a chip that can use Quick Sync with the runtime absent. A chip older than
// Tiger Lake, or one whose runtime is already installed, is told only that it has no Quick Sync here and converts
// through VA-API: naming packages it already has, or that will not help it, is the wrong advice.
func TestDebian13QSVLineForOldChipsOrAPresentRuntime(t *testing.T) {
	useOSRelease(t, osDebian13)
	const noQS = "QSV not available: this chip has no Quick Sync on Debian 13. This card still converts through VA-API."
	const install = "QSV not available: on Debian 13, Tiger Lake (11th gen) and newer need apt install libvpl2 libmfx-gen1.2; older chips have no Quick Sync there. This card still converts through VA-API."
	const raw = "run ffmpeg: ffmpeg exited with code 187: Error parsing global options: Generic error in an external library"
	const present = "the Quick Sync runtime is installed but its test failed: " + raw + ". This card still converts through VA-API."
	cases := []struct {
		name, cpu string
		runtime   []string
		want      string
	}{
		{"Tiger Lake with no runtime gets the install line", "11th Gen Intel(R) Core(TM) i5-1135G7", nil, install},
		{"Tiger Lake with the runtime installed says its test failed", "11th Gen Intel(R) Core(TM) i5-1135G7", []string{"libvpl2", "libmfx-gen1.2"}, present},
		{"Gen12 with the runtime installed never says no Quick Sync", "12th Gen Intel(R) Core(TM) i5-1235U", []string{"libvpl2", "libmfx-gen1.2"}, present},
		{"a gen9 chip with no runtime gets the chip line", "Intel(R) Core(TM) i7-8550U CPU @ 1.80GHz", nil, noQS},
		{"a gen10 chip with no runtime gets the chip line", "Intel(R) Core(TM) i3-10100 CPU @ 3.60GHz", nil, noQS},
		{"a gen9 chip with the runtime installed gets the chip line", "Intel(R) Core(TM) i7-8550U CPU @ 1.80GHz", []string{"libvpl2", "libmfx-gen1.2"}, noQS},
		{"an unknown chip with no runtime gets the install line", "Intel(R) Xeon(R) CPU E3-1270 v6", nil, install},
		{"one of the two runtime packages is not enough", "11th Gen Intel(R) Core(TM) i5-1135G7", []string{"libvpl2"}, install},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useCPUInfo(t, tc.cpu)
			useDpkgStatus(t, tc.runtime...)
			if got := qsvRuntimeAdvice(raw); got != tc.want {
				t.Errorf("advice = %q\nwant   %q", got, tc.want)
			}
		})
	}
}

// The chip generation reads as the installer's intel_generation does: the first two digits of an i3/i5/i7/i9 number
// starting with 1, otherwise the first digit. A name with no such number is unknown.
func TestIntelGenerationMirrorsTheInstaller(t *testing.T) {
	cases := []struct {
		name string
		want int
		ok   bool
	}{
		{"11th Gen Intel(R) Core(TM) i5-1135G7 @ 2.40GHz", 11, true},
		{"Intel(R) Core(TM) i5-1235U", 12, true},
		{"Intel(R) Core(TM) i3-10100 CPU @ 3.60GHz", 10, true},
		{"Intel(R) Core(TM) i7-8550U CPU @ 1.80GHz", 8, true},
		{"Intel(R) Core(TM) i5-7200U", 7, true},
		{"Intel(R) Xeon(R) CPU E3-1270 v6", 0, false},
		{"AMD Ryzen 7 5800X", 0, false},
	}
	for _, tc := range cases {
		got, ok := intelGeneration(tc.name)
		if got != tc.want || ok != tc.ok {
			t.Errorf("intelGeneration(%q) = %d, %v; want %d, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

// A QSV card whose runtime is missing converts through VA-API when a VA-API card proved on the same machine, and the
// QSV line says what the distro needs. With no VA-API card to fall back to, the line stays the plain runtime sentence.
func TestQSVRuntimeMissingNamesThePackagesWhenVAAPIProves(t *testing.T) {
	useOSRelease(t, osDebian13)
	useCPUInfo(t, "11th Gen Intel(R) Core(TM) i5-1135G7 @ 2.40GHz")
	useDpkgStatus(t)
	qsv := Verdict{Candidate: Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"}, Reason: qsvNoRuntime, raw: "run ffmpeg: ffmpeg exited with code 187: Error parsing global options"}
	vaapi := Verdict{Candidate: Candidate{Encoder: "hevc_vaapi", Family: encode.FamilyVAAPI, Codec: "hevc"}, Available: true}

	withVAAPI := Inventory{Verdicts: []Verdict{qsv, vaapi}}
	settleQSVRuntime(&withVAAPI)
	if got := withVAAPI.Verdicts[0].Reason; got != qsvRuntimeAdvice(qsv.raw) {
		t.Errorf("with VA-API proved: QSV reason = %q; want %q", got, qsvRuntimeAdvice(qsv.raw))
	}

	alone := Inventory{Verdicts: []Verdict{qsv}}
	settleQSVRuntime(&alone)
	if got := alone.Verdicts[0].Reason; got != qsvNoRuntime {
		t.Errorf("with no VA-API card: QSV reason = %q; want %q", got, qsvNoRuntime)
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

// The raw line is the first line of ffmpeg's message, trimmed, so a multi-line message quotes one line.
func TestFirstLineOfTheTestMessage(t *testing.T) {
	if got := firstLine("  run ffmpeg: ffmpeg exited with code 187: Error parsing global options  \nmore detail"); got != "run ffmpeg: ffmpeg exited with code 187: Error parsing global options" {
		t.Errorf("firstLine = %q", got)
	}
}

// Debian 12 and Ubuntu 24.04 gate the same way Debian 13 does. A chip below gen 11 has the Media SDK runtime (libmfx1),
// which both releases ship; gen 11 and newer take libmfx-gen1.2. A machine whose packages are installed is told its
// test failed, not told to install them again.
func TestDebian12AndUbuntuQSVLineGatesOnThePackages(t *testing.T) {
	const raw = "run ffmpeg: ffmpeg exited with code 187: Error creating a MFX session: -9"
	const tail = " This card still converts through VA-API."
	present := "the Quick Sync runtime is installed but its test failed: " + raw + ". " + tail[1:]
	cases := []struct {
		osrel, where string
		cpu          string
		runtime      []string
		want         string
	}{
		{osDebian12, "Debian 12 main", "11th Gen Intel(R) Core(TM) i5-1135G7", nil,
			"QSV not available: apt install libvpl2 libmfx-gen1.2 (Debian 12 main)." + tail},
		{osDebian12, "Debian 12 main", "Intel(R) Core(TM) i3-10100 CPU @ 3.60GHz", nil,
			"QSV not available: apt install libvpl2 libmfx1 (Debian 12 main)." + tail},
		{osDebian12, "Debian 12 main", "Intel(R) Core(TM) i7-8550U CPU @ 1.80GHz", []string{"libvpl2", "libmfx1"}, present},
		{osDebian12, "Debian 12 main", "Intel(R) Core(TM) i3-10100 CPU @ 3.60GHz", []string{"libvpl2", "libmfx1"}, present},
		{osDebian12, "Debian 12 main", "11th Gen Intel(R) Core(TM) i5-1135G7", []string{"libvpl2", "libmfx-gen1.2"}, present},
		{osDebian12, "Debian 12 main", "11th Gen Intel(R) Core(TM) i5-1135G7", []string{"libvpl2"},
			"QSV not available: apt install libvpl2 libmfx-gen1.2 (Debian 12 main)." + tail},
		{osUbuntu, "Ubuntu 24.04", "Intel(R) Core(TM) i7-8550U CPU @ 1.80GHz", nil,
			"QSV not available: apt install libvpl2 libmfx1 (Ubuntu 24.04)." + tail},
		{osUbuntu, "Ubuntu 24.04", "Intel(R) Core(TM) i7-8550U CPU @ 1.80GHz", []string{"libvpl2", "libmfx1"}, present},
		{osUbuntu, "Ubuntu 24.04", "11th Gen Intel(R) Core(TM) i5-1135G7", []string{"libvpl2", "libmfx-gen1.2"}, present},
	}
	for _, tc := range cases {
		t.Run(tc.where+" "+tc.cpu+" "+strings.Join(tc.runtime, "+"), func(t *testing.T) {
			useOSRelease(t, tc.osrel)
			useCPUInfo(t, tc.cpu)
			useDpkgStatus(t, tc.runtime...)
			if got := qsvRuntimeAdvice(raw); got != tc.want {
				t.Errorf("advice = %q\nwant   %q", got, tc.want)
			}
		})
	}
}

// The quoted line is not given a second full stop: ffmpeg's own "!" or "." ends the sentence.
func TestRawLineKeepsItsOwnPunctuation(t *testing.T) {
	useOSRelease(t, osDebian13)
	useCPUInfo(t, "11th Gen Intel(R) Core(TM) i5-1135G7")
	useDpkgStatus(t, "libvpl2", "libmfx-gen1.2")
	const head = "the Quick Sync runtime is installed but its test failed: "
	const tail = " This card still converts through VA-API."
	cases := []struct{ raw, want string }{
		{"run ffmpeg: ffmpeg exited with code 255: Conversion failed!", head + "run ffmpeg: ffmpeg exited with code 255: Conversion failed!" + tail},
		{"run ffmpeg: what happened?", head + "run ffmpeg: what happened?" + tail},
		{"run ffmpeg: ffmpeg exited with code 187.", head + "run ffmpeg: ffmpeg exited with code 187." + tail},
		{"run ffmpeg: ffmpeg exited with code 187", head + "run ffmpeg: ffmpeg exited with code 187." + tail},
		{"", "the Quick Sync runtime is installed but its test failed." + tail},
	}
	for _, tc := range cases {
		if got := qsvRuntimeAdvice(tc.raw); got != tc.want {
			t.Errorf("raw %q: advice = %q\nwant   %q", tc.raw, got, tc.want)
		}
	}
}

// The verdict a real failed test produces carries that test's first line to the advice: the path from ProveOn, not a
// hand-built verdict.
func TestProveOnPassesTheTestLineToTheAdvice(t *testing.T) {
	useOSRelease(t, osDebian13)
	useCPUInfo(t, "12th Gen Intel(R) Core(TM) i5-1235U")
	useDpkgStatus(t, "libvpl2", "libmfx-gen1.2")
	const line = "run ffmpeg: ffmpeg exited with code 187: Error creating a MFX session: -9"
	c := Candidate{Encoder: "h264_qsv", Family: encode.FamilyQSV, Codec: "h264", Device: "/dev/dri/renderD128"}
	m := &fake.Media{Runs: []fake.RunScript{{Err: errString(line + "\nsecond line of ffmpeg output")}}}
	v := ProveOn(context.Background(), m, t.TempDir(), c, false)
	if v.Available {
		t.Fatalf("the failed test reads as available: %+v", v)
	}
	if v.Reason != qsvNoRuntime {
		t.Errorf("reason = %q; want %q", v.Reason, qsvNoRuntime)
	}
	if v.raw != line {
		t.Errorf("raw = %q; want the first line %q", v.raw, line)
	}
	if got := qsvRuntimeAdvice(v.raw); !strings.Contains(got, "installed but its test failed: "+line+".") {
		t.Errorf("advice = %q; want the test line quoted", got)
	}
}
