// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// An untagged track copied into MKV has no language tag, and the plan's "und" is the same thing (L-AUD-17): the
// language check must not refuse a result over the difference. Red-first: before sameTag, this verdict was no.
func TestUntaggedAudioMatchesThePlannedUnd(t *testing.T) {
	out := media.Info{
		Video: []media.VideoTrack{{Codec: "h264"}},
		Audio: []media.AudioTrack{{Codec: "aac", Language: "", Channels: 2}},
	}
	want := Want{Audio: []WantedAudio{{Language: "und", Channels: 2}}}
	if v := checkStreams(out, want); v != nil {
		t.Errorf("untagged output against planned und: %+v, want no verdict", v)
	}
}

// An explicit und on the output and no tag on the plan are the same too, and case or spacing does not make a difference.
func TestLanguageTagsCompareAsTheyAreMeant(t *testing.T) {
	out := media.Info{
		Video: []media.VideoTrack{{Codec: "h264"}},
		Audio: []media.AudioTrack{{Codec: "aac", Language: "und", Channels: 2}},
	}
	want := Want{Audio: []WantedAudio{{Language: "", Channels: 2}}}
	if v := checkStreams(out, want); v != nil {
		t.Errorf("und against planned no tag: %+v, want no verdict", v)
	}
	out.Audio[0].Language = " ENG "
	want.Audio[0].Language = "eng"
	if v := checkStreams(out, want); v != nil {
		t.Errorf("' ENG ' against planned eng: %+v, want no verdict", v)
	}
}

// A real difference is still refused: an untagged track where German was planned.
func TestUntaggedAudioStillRefusesAPlannedLanguage(t *testing.T) {
	out := media.Info{
		Video: []media.VideoTrack{{Codec: "h264"}},
		Audio: []media.AudioTrack{{Codec: "aac", Language: "", Channels: 2}},
	}
	want := Want{Audio: []WantedAudio{{Language: "ger", Channels: 2}}}
	v := checkStreams(out, want)
	if v == nil || v.Code != CodeAudioLanguage {
		t.Errorf("untagged output against planned ger = %+v, want the audio language refusal", v)
	}
}

// Channels pair per language: the eng track must have the eng channel count, whatever the track order.
// The output's tracks are in the opposite order to the plan, so only pairing by language passes (a) and fails (b):
// pairing by position would refuse (a) and accept (b).
// (a) the output matches the plan per language: accepted.
func TestChannelsPairPerLanguageAccepted(t *testing.T) {
	out := media.Info{
		Video: []media.VideoTrack{{Codec: "h264"}},
		Audio: []media.AudioTrack{{Codec: "aac", Language: "jpn", Channels: 2}, {Codec: "aac", Language: "eng", Channels: 6}},
	}
	want := Want{Audio: []WantedAudio{{Language: "eng", Channels: 6}, {Language: "jpn", Channels: 2}}}
	if v := checkStreams(out, want); v != nil {
		t.Errorf("matching output: %+v, want no verdict", v)
	}
}

// (b) the same plan with the channel counts swapped between the languages: refused as a channel error.
func TestChannelsPairPerLanguageRefusesASwap(t *testing.T) {
	out := media.Info{
		Video: []media.VideoTrack{{Codec: "h264"}},
		Audio: []media.AudioTrack{{Codec: "aac", Language: "jpn", Channels: 6}, {Codec: "aac", Language: "eng", Channels: 2}},
	}
	want := Want{Audio: []WantedAudio{{Language: "eng", Channels: 6}, {Language: "jpn", Channels: 2}}}
	v := checkStreams(out, want)
	if v == nil || v.Code != CodeAudioChannels {
		t.Errorf("swapped channels = %+v, want the audio channels refusal", v)
	}
}

// The refusal prints an untagged language as "und" (the message only; the comparison keeps the empty tag).
func TestLanguageRefusalPrintsUnd(t *testing.T) {
	out := media.Info{
		Video: []media.VideoTrack{{Codec: "h264"}},
		Audio: []media.AudioTrack{{Codec: "aac", Language: "", Channels: 2}},
	}
	want := Want{Audio: []WantedAudio{{Language: "ger", Channels: 2}}}
	v := checkStreams(out, want)
	if v == nil || v.Code != CodeAudioLanguage {
		t.Fatalf("verdict = %+v, want the audio language refusal", v)
	}
	if !strings.Contains(v.Message, "[und]") {
		t.Errorf("message %q does not print the untagged track as und", v.Message)
	}
}

// The pairing keys use the same tag rule as the language check: a planned "und" 6-channel track and an untagged
// 2-channel output are the same language, so the channel count is checked and refused (with raw tags as keys, the
// untagged track would find no bucket and skip the channel check).
func TestChannelsPairAcrossUndAndUntagged(t *testing.T) {
	out := media.Info{
		Video: []media.VideoTrack{{Codec: "h264"}},
		Audio: []media.AudioTrack{{Codec: "aac", Language: "", Channels: 2}},
	}
	want := Want{Audio: []WantedAudio{{Language: "und", Channels: 6}}}
	v := checkStreams(out, want)
	if v == nil || v.Code != CodeAudioChannels {
		t.Errorf("und 6ch planned, untagged 2ch out = %+v, want the audio channels refusal", v)
	}
}
