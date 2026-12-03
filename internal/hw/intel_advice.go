// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
)

// Where the advice reads the machine from. Variables so a test can point them at fixtures.
var (
	osReleaseFile  = "/etc/os-release"
	cpuinfoFile    = "/proc/cpuinfo"
	dpkgStatusFile = "/var/lib/dpkg/status"
	// driDirs are the folders libva loads its drivers from. Intel's media driver is iHD_drv_video.so in one of them.
	driDirs = []string{"/usr/lib/x86_64-linux-gnu/dri", "/usr/lib/aarch64-linux-gnu/dri", "/usr/lib/dri", "/usr/lib64/dri"}
)

// qsvNoRuntime is a QSV card's sentence when no VA-API card proved either: nothing on the machine converts.
const qsvNoRuntime = "no QSV runtime for this chip on this system"

// distro reads ID and the major part of VERSION_ID from osReleaseFile. Both are empty or zero when it cannot be read.
func distro() (string, int) {
	b, err := os.ReadFile(osReleaseFile)
	if err != nil {
		return "", 0
	}
	id, version := "", ""
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			id = v
		case "VERSION_ID":
			version = v
		}
	}
	major, _ := strconv.Atoi(strings.SplitN(version, ".", 2)[0])
	return id, major
}

// intelDriverAdvice names the package this distro's Intel media driver comes in. Debian 12 and 13 have the free driver
// in main, which is enough for the VA-API encoders; Ubuntu 24.04 has the iHD driver in multiverse, which its default
// sources enable.
func intelDriverAdvice() string {
	const tail = ", then run the encoder test again."
	id, major := distro()
	switch {
	case id == "debian" && major >= 12:
		return "Intel media driver not installed: apt install intel-media-va-driver vainfo" + tail
	case id == "ubuntu":
		return "Intel media driver not installed: apt install intel-media-va-driver-non-free" + tail
	}
	return "Intel media driver not installed: apt install intel-media-va-driver vainfo on Debian 12 and 13; intel-media-va-driver-non-free on Ubuntu 24.04" + tail
}

// intelDriverInstalled says whether the Intel iHD driver file is in one of the driver folders.
func intelDriverInstalled() bool {
	for _, dir := range driDirs {
		if matches, _ := filepath.Glob(filepath.Join(dir, "iHD_drv_video.so")); len(matches) > 0 {
			return true
		}
	}
	return false
}

// cpuModelName is the first model name in cpuinfoFile, or "" when it cannot be read.
func cpuModelName() string {
	b, err := os.ReadFile(cpuinfoFile)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "model name" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// intelNumber matches the number in an i3/i5/i7/i9 name, as the installer's intel_generation does.
var intelNumber = regexp.MustCompile(`i[3579]-([0-9]+)`)

// intelGeneration is the chip's generation from its model name: the first two digits of a number that starts with 1
// (i5-1135G7 is 11), otherwise the first digit (i7-8550U is 8). A name with no such number is unknown.
func intelGeneration(name string) (int, bool) {
	m := intelNumber.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	num := m[1]
	digits := num[:1]
	if len(num) >= 2 && num[0] == '1' {
		digits = num[:2]
	}
	gen, err := strconv.Atoi(digits)
	return gen, err == nil
}

// debInstalled says whether dpkg lists pkg as installed in dpkgStatusFile.
func debInstalled(pkg string) bool {
	b, err := os.ReadFile(dpkgStatusFile)
	if err != nil {
		return false
	}
	for _, block := range strings.Split(string(b), "\n\n") {
		hasName, installed := false, false
		for _, line := range strings.Split(block, "\n") {
			switch strings.TrimSpace(line) {
			case "Package: " + pkg:
				hasName = true
			case "Status: install ok installed":
				installed = true
			}
		}
		if hasName && installed {
			return true
		}
	}
	return false
}

// qsvRuntimeAdvice is the QSV line once a VA-API card has proved on the machine: what the distro needs for the oneVPL
// runtime, and that the card still converts through VA-API. raw is the first line of the failed QSV test. Each distro
// gates on the packages dpkg lists as installed: when they are all there, the line says the runtime is installed and
// its test failed, quoting the test's line; otherwise it names what to install. On Debian 13 a chip older than Tiger
// Lake is told it has no Quick Sync, since that release has no runtime for it.
func qsvRuntimeAdvice(raw string) string {
	const tail = " This card still converts through VA-API."
	id, major := distro()
	gen, known := intelGeneration(cpuModelName())
	old := known && gen < 11
	switch {
	case id == "debian" && major >= 13:
		if old {
			return "QSV not available: this chip has no Quick Sync on Debian 13." + tail
		}
		if debInstalled("libvpl2") && debInstalled("libmfx-gen1.2") {
			return runtimePresentLine(raw)
		}
		return "QSV not available: on Debian 13, Tiger Lake (11th gen) and newer need apt install libvpl2 libmfx-gen1.2; older chips have no Quick Sync there." + tail
	case id == "debian" && major == 12:
		return qsvPackagesLine(raw, old, "Debian 12 main")
	case id == "ubuntu":
		return qsvPackagesLine(raw, old, "Ubuntu 24.04")
	}
	return "QSV not available: Debian 12, Debian 13 and Ubuntu 24.04 name libvpl2 and libmfx-gen1.2 (Debian 13: Tiger Lake and newer)." + tail
}

// qsvPackagesLine is the QSV line for a release whose runtime is in its own sections (Debian 12 main, Ubuntu 24.04
// universe). A chip below gen 11 has the Media SDK runtime, libmfx1; gen 11 and newer take libmfx-gen1.2.
func qsvPackagesLine(raw string, old bool, where string) string {
	const tail = " This card still converts through VA-API."
	mfx := "libmfx-gen1.2"
	if old {
		mfx = "libmfx1"
	}
	if debInstalled("libvpl2") && debInstalled(mfx) {
		return runtimePresentLine(raw)
	}
	return "QSV not available: apt install libvpl2 " + mfx + " (" + where + ")." + tail
}

// runtimePresentLine is the QSV line when the runtime is installed and its test still failed. raw is the test's first
// line; the sentence gets a full stop only when that line does not already end one.
func runtimePresentLine(raw string) string {
	const tail = " This card still converts through VA-API."
	if raw == "" {
		return "the Quick Sync runtime is installed but its test failed." + tail
	}
	end := "."
	if strings.HasSuffix(raw, ".") || strings.HasSuffix(raw, "!") || strings.HasSuffix(raw, "?") {
		end = ""
	}
	return "the Quick Sync runtime is installed but its test failed: " + raw + end + tail
}

// settleQSVRuntime rewrites a QSV card's runtime sentence once the pass is done: when a VA-API card proved on this
// machine, the QSV line says what the runtime needs and that the card still converts. Without a VA-API card it stays.
func settleQSVRuntime(inv *Inventory) {
	vaapi := false
	for _, v := range inv.Verdicts {
		if v.Available && v.Family == encode.FamilyVAAPI {
			vaapi = true
		}
	}
	if !vaapi {
		return
	}
	for i := range inv.Verdicts {
		v := &inv.Verdicts[i]
		if v.Family == encode.FamilyQSV && !v.Available && !v.NoDevice && v.Reason == qsvNoRuntime {
			v.Reason = qsvRuntimeAdvice(v.raw)
		}
	}
}

// firstLine is the first line of a test's message, trimmed: the line a person can search for.
func firstLine(msg string) string {
	return strings.TrimSpace(strings.SplitN(msg, "\n", 2)[0])
}
