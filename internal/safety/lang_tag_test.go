// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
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
