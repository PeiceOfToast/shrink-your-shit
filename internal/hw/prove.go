// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

// Package hw finds the graphics encoders this machine can really use. An encoder counts as available only when a
// real test encode through it writes a file whose ENCODER tag names that encoder (L-HW-1). Detection runs in the
// background, and the last answer is served while a new pass runs (L-HW-3).
package hw

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// TestTimeout bounds one test encode (L-HW-1). A variable so a test can shorten it.
var TestTimeout = 15 * time.Second

// deviceNodeCheck is whether a missing device node means there is no such card (NVIDIA, or Intel for QSV). Only Linux exposes a card as
// /dev/nvidiaN; Windows and macOS find the driver without a node. A variable so a test can stand in for another
// system.
var deviceNodeCheck = runtime.GOOS == "linux"

// Candidate is one encoder to prove: its ffmpeg name, its family, its codec, and the device the family needs — the
// render node for VAAPI, the card device for NVENC. A family whose device is missing is answered without a test.
type Candidate struct {
	Encoder string
	Family  encode.Family
	Codec   string
	Device  string
	// Vendor is the PCI vendor id of the card behind a VA-API node, like "0x8086" (Intel); empty for the others.
	Vendor string
	// LowPower is set for a QSV HEVC encoder that only encodes in low-power mode (Gen12, EncSliceLP): its test and
	// its encodes pass -low_power 1. It is set only after the default mode failed and low-power passed.
	LowPower bool
}

// Verdict is the answer for one candidate. Reason is plain words, set only when the encoder is not available.
type Verdict struct {
	Candidate
	Available bool
	Reason    string
	// NoDevice is set when the family's device is missing, so nothing was tested: the machine has no such card.
	NoDevice bool
	// raw is the first line of the test's own message, for the advice that quotes it. It is not shown on its own.
	raw string
}

// Inventory is one pass's answer: every candidate, in the order they were tested.
type Inventory struct {
	At       time.Time
	Verdicts []Verdict
}

// CardFound is whether the pass met a real card: a candidate whose device was there, whatever its test said. A
// machine with no card at all answers every candidate with NoDevice, and that is not a failed card.
func (inv Inventory) CardFound() bool {
	for _, v := range inv.Verdicts {
		if !v.NoDevice {
			return true
		}
	}
	return false
}

// Prove runs one real test encode through c and reports whether the result counts. The output is the test's own
// file: it is removed whatever the answer, since a test keeps nothing (L-HW-1).
func Prove(ctx context.Context, m media.Media, dir string, c Candidate) Verdict {
	return ProveOn(ctx, m, dir, c, false)
}

// ProveOn is Prove for a candidate whose family already proved another encoder (familyWorks). That is what tells a
// driver's "Conversion failed!" on AV1 apart from the rest: on a card that works for something else it means the card
// has no AV1 encoder, and on a card that proved nothing it does not.
func ProveOn(ctx context.Context, m media.Media, dir string, c Candidate, familyWorks bool) Verdict {
	v := proveOne(ctx, m, dir, c, familyWorks)
	if v.Available || v.NoDevice || ctx.Err() != nil || c.Family != encode.FamilyQSV || c.Codec != string(encode.CodecHEVC) || c.LowPower {
		return v
	}
	// A HEVC QSV encoder that failed in its default mode may be one that only encodes in low-power mode (Gen12).
	// The same encoder in low-power mode decides; a card that fails both keeps the default mode's answer.
	lp := c
	lp.LowPower = true
	if w := proveOne(ctx, m, dir, lp, familyWorks); w.Available {
		return w
	}
	return v
}

// proveOne is one test encode of a candidate in the mode it names.
func proveOne(ctx context.Context, m media.Media, dir string, c Candidate, familyWorks bool) Verdict {
	switch c.Family {
	case encode.FamilyVAAPI:
		if _, err := os.Stat(c.Device); err != nil {
			return noDevice(c, "no render node "+c.Device)
		}
	case encode.FamilyQSV:
		// Linux shows an Intel card as a render node; with none, QSV cannot run and the answer needs no test. Windows
		// and macOS have no such node, so there the test encode decides.
		if deviceNodeCheck && c.Device == "" {
			return noDevice(c, "no Intel card")
		}
	case encode.FamilyNVENC:
		// Linux exposes a card as /dev/nvidiaN, so a machine with no such node (a basic display adapter, or the
		// driver not loaded) cannot run NVENC at all: asked anyway, ffmpeg answers "driver refused ... exit 255",
		// which says nothing a person can act on. Windows and macOS find the driver without a device node, so
		// there the missing node says nothing and the test encode decides (#944).
		if deviceNodeCheck {
			if _, err := os.Stat(c.Device); err != nil {
				return noDevice(c, "no NVIDIA card")
			}
		}
	}
	out := filepath.Join(dir, c.Encoder+".test.mkv")
	defer os.Remove(out)

	tctx, cancel := context.WithTimeout(ctx, TestTimeout)
	defer cancel()
	_, err := m.Run(tctx, append([]string{"ffmpeg"}, testArgs(c, out)...), nil)
	if err != nil {
		if ctx.Err() != nil {
			// The whole pass was cancelled: this is not the encode's own limit, and the caller drops the answer.
			return no(c, "the test was cancelled")
		}
		if errors.Is(tctx.Err(), context.DeadlineExceeded) {
			return no(c, fmt.Sprintf("the test encode did not finish in %d s", int(TestTimeout.Seconds())))
		}
		v := no(c, plainReasonOn(c, err, familyWorks))
		v.raw = firstLine(err.Error())
		return v
	}
	info, err := m.Probe(ctx, out)
	if err != nil {
		if errors.Is(err, media.ErrFFprobeMissing) {
			return no(c, "ffprobe was not found; check the folder it is in")
		}
		return no(c, "the test output could not be read")
	}
	movie, ok := movieTrack(info)
	if !ok {
		return no(c, "the test output has no video stream")
	}
	if !namedBy(movie.Encoder, c.Encoder) {
		got := movie.Encoder
		if got == "" {
			got = "nothing"
		}
		return no(c, fmt.Sprintf("the test output was written by %s, not %s", got, c.Encoder))
	}
	return Verdict{Candidate: c, Available: true}
}

func no(c Candidate, reason string) Verdict {
	return Verdict{Candidate: c, Reason: reason}
}

// noDevice is the answer for a candidate whose device is missing: no card of that family, not a card that failed.
func noDevice(c Candidate, reason string) Verdict {
	return Verdict{Candidate: c, Reason: reason, NoDevice: true}
}

// movieTrack is the first video stream that is not cover art.
func movieTrack(info media.Info) (media.VideoTrack, bool) {
	for _, v := range info.Video {
		if !v.AttachedPicture {
			return v, true
		}
	}
	return media.VideoTrack{}, false
}

// testArgs is the 0.1 s black 256×256 clip through one encoder, with the device setup its family needs (L-HW-1).
func testArgs(c Candidate, out string) []string {
	src := []string{"-f", "lavfi", "-i", "color=c=black:s=256x256:d=0.1"}
	switch c.Family {
	case encode.FamilyQSV:
		return append([]string{"-y", "-init_hw_device", "qsv=qsv:hw", "-filter_hw_device", "qsv"},
			append(append(src, "-vf", "format=nv12,hwupload=extra_hw_frames=64", "-c:v", c.Encoder), append(lowPowerArgs(c), out)...)...)
	case encode.FamilyVAAPI:
		return append([]string{"-y", "-vaapi_device", c.Device}, append(src, "-vf", "format=nv12,hwupload", "-c:v", c.Encoder, out)...)
	}
	return append([]string{"-y"}, append(src, "-c:v", c.Encoder, out)...)
}

// plainReason turns a failed test encode into words a person can act on, for the card it was run on. The raw text
// comes from ffmpeg as it fails on real hardware (the proofs in slices/15-rebuild/s3-1b-hw-proofs.md). Anything not
// recognised keeps its own words, capped at 300 characters.
func plainReason(c Candidate, err error) string {
	return plainReasonOn(c, err, false)
}

// plainReasonOn is plainReason for a card whose family already proved another encoder (familyWorks). The drivers say
// "Conversion failed!" both when the card has no AV1 encoder and for failures of their own, so that reading waits for
// proof that the card works at all.
// intelDriverMissing says whether ffmpeg's VA-API text is the driver-missing family: the driver did not start, or it has
// no encode entrypoint for the codec, and the iHD driver is not installed. With the driver removed, ffmpeg's device
// setup fails as "Error parsing global options: Input/output error" (the live check on Debian 13), so that text counts
// too. With the driver installed, the same text is the chip's own limit or a driver fault, and the install advice would
// be wrong.
func intelDriverMissing(low string) bool {
	failed := strings.Contains(low, "no usable encoding entrypoint") ||
		strings.Contains(low, "vainitialize failed") || strings.Contains(low, "no va display") ||
		strings.Contains(low, "failed to initialise vaapi") || strings.Contains(low, "failed to initialize vaapi") ||
		strings.Contains(low, "error parsing global options")
	return failed && !intelDriverInstalled()
}

func plainReasonOn(c Candidate, err error, familyWorks bool) string {
	msg := err.Error()
	low := strings.ToLower(msg)
	switch {
	case errors.Is(err, media.ErrFFmpegMissing):
		return "ffmpeg was not found; check the folder it is in"
	case strings.Contains(low, "error creating a mfx session"),
		strings.Contains(low, "error parsing global options") && c.Family == encode.FamilyQSV,
		c.Family == encode.FamilyQSV && strings.Contains(low, "render"):
		// A QSV render-node complaint is the runtime's, not the driver's; settleQSVRuntime names the packages
		// once the pass shows a VA-API card that still converts.
		return qsvNoRuntime
	case strings.Contains(low, "conversion failed") && c.Codec == "av1" && familyWorks:
		return "this card has no AV1 encoder"
	case c.Family == encode.FamilyVAAPI && c.Vendor == vendorIntel && intelDriverMissing(low):
		return intelDriverAdvice()
	case strings.Contains(low, "no usable encoding entrypoint"):
		return fmt.Sprintf("this card's VA-API driver has no %s encoder", codecName(c.Codec))
	case strings.Contains(low, "_tramp_resolve"), strings.Contains(low, ".init.c:") && strings.Contains(low, "assertion"):
		return "the VA-API library on this system is too old for this ffmpeg"
	case strings.Contains(low, "vainitialize failed"), strings.Contains(low, "no va display"),
		strings.Contains(low, "failed to initialise vaapi"), strings.Contains(low, "failed to initialize vaapi"):
		return "the driver refused"
	case strings.Contains(low, "unknown encoder"), strings.Contains(low, "encoder not found"):
		return "this ffmpeg has no such encoder"
	}
	first := strings.TrimSpace(strings.SplitN(msg, "\n", 2)[0])
	reason := "the driver refused: " + first
	if len(reason) > 300 {
		reason = reason[:300]
	}
	return reason
}

// codecName is the name a person knows a codec by.
func codecName(codec string) string {
	switch codec {
	case "hevc":
		return "HEVC"
	case "h264":
		return "H.264"
	case "av1":
		return "AV1"
	}
	return strings.ToUpper(codec)
}

// namedBy reports whether an ENCODER tag names encoder. Real encoders write "Lavc<version> <encoder>" (for example
// "Lavc61.3.100 hevc_qsv"); a bare name is also accepted. The name must be the last word, so a longer encoder name
// does not match a shorter one.
func namedBy(tag, encoder string) bool {
	fields := strings.Fields(tag)
	if len(fields) == 0 || fields[len(fields)-1] != encoder {
		return false
	}
	return len(fields) == 1 || strings.HasPrefix(fields[0], "Lavc")
}
