// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
)

// osReleaseFile is where the distro is read from, for the Intel advice. A variable so a test can point it at a fixture.
var osReleaseFile = "/etc/os-release"

// driDirs are the folders libva loads its drivers from. Intel's media driver is iHD_drv_video.so in one of them.
var driDirs = []string{"/usr/lib/x86_64-linux-gnu/dri", "/usr/lib/aarch64-linux-gnu/dri", "/usr/lib/dri", "/usr/lib64/dri"}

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

// intelDriverAdvice names the package this distro's Intel media driver comes in. Debian 13 has it in its main section;
// Debian 12 and Ubuntu have the iHD driver only in non-free and multiverse.
func intelDriverAdvice() string {
	const tail = ", then run the encoder test again."
	id, major := distro()
	switch {
	case id == "debian" && major >= 13:
		return "Intel media driver not installed: apt install intel-media-va-driver vainfo" + tail
	case id == "debian" && major == 12:
		return "Intel media driver not installed: apt install intel-media-va-driver-non-free (enable non-free in your apt sources first)" + tail
	case id == "ubuntu":
		return "Intel media driver not installed: apt install intel-media-va-driver-non-free (enable multiverse first)" + tail
	}
	return "Intel media driver not installed: on Debian 13 apt install intel-media-va-driver vainfo; on Debian 12 or Ubuntu apt install intel-media-va-driver-non-free (enable non-free or multiverse first)" + tail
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

// qsvRuntimeAdvice is the QSV line once a VA-API card has proved on the machine: the packages each distro needs for the
// oneVPL runtime. It is true on any chip, so it needs no chip check. Debian 13 says which chips the runtime is for,
// since older chips have no Quick Sync there (the installer's own note). The Ubuntu package names are not checked
// against that release yet; the live run will show them.
func qsvRuntimeAdvice() string {
	const tail = " This card still converts through VA-API."
	id, major := distro()
	switch {
	case id == "debian" && major >= 13:
		return "QSV not available: on Debian 13, Tiger Lake (11th gen) and newer need apt install libvpl2 libmfx-gen1.2; older chips have no Quick Sync there." + tail
	case id == "ubuntu":
		return "QSV not available: apt install libvpl2 libmfx-gen1.2 (Debian 13, Ubuntu 24.04)." + tail
	case id == "debian" && major == 12:
		return "QSV not available: Quick Sync on Debian 12 needs the non-free Intel runtime (enable non-free in your apt sources first)." + tail
	}
	return "QSV not available: Debian 13 and Ubuntu 24.04 need apt install libvpl2 libmfx-gen1.2 (Debian 13: Tiger Lake and newer); Debian 12 needs the non-free Intel runtime." + tail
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
			v.Reason = qsvRuntimeAdvice()
		}
	}
}
