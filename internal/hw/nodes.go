// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
)

// PCI vendor ids of the GPUs VAAPI can use. NVIDIA is never picked for VAAPI (L-HW-4).
const (
	vendorIntel  = "0x8086"
	vendorAMD    = "0x1002"
	vendorNVIDIA = "0x10de"
)

// fallbackNode is the render node used when none of the listed nodes is usable (L-HW-4).
const fallbackNode = "/dev/dri/renderD128"

// RenderNode is one /dev/dri/renderD* node and the PCI vendor id of the card behind it, like "0x8086".
type RenderNode struct {
	Path   string
	Vendor string
}

// ChooseRenderNode picks the node VAAPI uses: the first Intel or AMD node; otherwise the first node that is not
// NVIDIA; otherwise /dev/dri/renderD128. NVIDIA is never picked.
func ChooseRenderNode(nodes []RenderNode) string {
	for _, n := range nodes {
		if n.Vendor == vendorIntel || n.Vendor == vendorAMD {
			return n.Path
		}
	}
	for _, n := range nodes {
		if n.Vendor != vendorNVIDIA {
			return n.Path
		}
	}
	return fallbackNode
}

// ReadRenderNodes lists the render nodes that exist on this machine: sysDrm is the sysfs class folder (/sys/class/drm in
// production) and devDri the device folder (/dev/dri). A node in sysfs with no device node here (a card that was not
// passed through) is left out. A node whose vendor cannot be read keeps an empty vendor.
func ReadRenderNodes(sysDrm, devDri string) []RenderNode {
	matches, _ := filepath.Glob(filepath.Join(sysDrm, "renderD*"))
	sort.Strings(matches)
	var out []RenderNode
	for _, m := range matches {
		name := filepath.Base(m)
		if _, err := os.Stat(filepath.Join(devDri, name)); err != nil {
			continue
		}
		vendor, _ := os.ReadFile(filepath.Join(m, "device", "vendor"))
		out = append(out, RenderNode{
			Path:   path.Join("/dev/dri", name), // a Linux device path, whatever OS runs the check
			Vendor: strings.TrimSpace(string(vendor)),
		})
	}
	return out
}

// ReadNVIDIA is the NVIDIA card device on this machine: the first nvidiaN node in devDir (production's /dev), or ""
// when the driver exposes none. The driver's helper nodes (nvidiactl, nvidia-uvm) do not count: a card device is what
// NVENC needs, and a machine with only a basic display adapter has none of them.
func ReadNVIDIA(devDir string) string {
	matches, _ := filepath.Glob(filepath.Join(devDir, "nvidia[0-9]*"))
	sort.Strings(matches)
	if len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// Candidates is the list of encoders to prove on this machine: QSV and NVENC once each, and VAAPI on every node
// that is not NVIDIA. Each is tested for HEVC, H.264 and AV1 on its own. nvidia is the card device ReadNVIDIA found,
// which the NVENC candidates carry: with none, their probe records that the machine has no NVIDIA card instead of
// running ffmpeg to hear the driver refuse.
func Candidates(nodes []RenderNode, nvidia string) []Candidate {
	var out []Candidate
	// QSV runs on an Intel card, which Linux shows as an Intel render node; the candidate carries it so a machine
	// with none is answered without a test. ffmpeg's QSV setup finds the card itself and does not read it.
	intel := ""
	for _, n := range nodes {
		if n.Vendor == vendorIntel {
			intel = n.Path
			break
		}
	}
	for _, codec := range []string{"hevc", "h264", "av1"} {
		out = append(out, Candidate{Encoder: codec + "_qsv", Family: encode.FamilyQSV, Codec: codec, Device: intel})
		out = append(out, Candidate{Encoder: codec + "_nvenc", Family: encode.FamilyNVENC, Codec: codec, Device: nvidia})
		for _, n := range nodes {
			if n.Vendor == vendorNVIDIA {
				continue
			}
			out = append(out, Candidate{Encoder: codec + "_vaapi", Family: encode.FamilyVAAPI, Codec: codec, Device: n.Path, Vendor: n.Vendor})
		}
	}
	return out
}
