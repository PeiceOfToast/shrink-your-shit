package steps

import (
	"math"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// A 1080p to 720p shrink of a Matroska file whose overall rate is 1.10 Mb/s, with a 5.1 EAC3 track, must aim the
// picture below what the file carries after its audio. The reported job aimed at the whole 1.10 Mb/s and copied the
// audio on top, so the output came out bigger than the source.
func TestShrinkTo720AimsThePictureBelowTheSourceAfterItsAudio(t *testing.T) {
	cases := []struct {
		name     string
		audioBps int64
		want     float64 // Mb/s the picture may use: the overall rate less the audio, times the 720p share of the pixels and the 0.9 margin
	}{
		{"audio rate known (640 kb/s)", 640_000, 0.1856},               // 0.464 × (1280×720 ÷ 1920×1080) × 0.9
		{"audio rate unknown (the codec's usual 576 kb/s)", 0, 0.2112}, // 0.528 × 0.4444 × 0.9
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			set := videoSettings("hevc", 3)
			set.RateControl = ptr("vbr")
			set.BitrateLevel = "high"
			info := probeInfo("h264", 1920, 1080)
			info.Format.BitRate = 1_104_000
			info.Video[0].BitRate = 0
			info.Audio = []media.AudioTrack{{Index: 1, Codec: "eac3", Channels: 6, BitRate: c.audioBps}}
			info.Subtitles = nil

			rate := ladderPlan(t, set, info, encode.Scale{Width: 1280, Height: 720})
			if !almost(rate.AvgMbps, c.want) {
				t.Fatalf("picture rate = %v Mb/s, want %v", rate.AvgMbps, c.want)
			}
			// The picture and the track it leaves room for add up to the source's overall rate at most: the picture never
			// takes the audio's share, and the 720p picture takes less than its share. The audio conversion then writes it
			// smaller still, so the output is not bigger.
			audio := 0.640
			if c.audioBps == 0 {
				audio = 0.576
			}
			if rate.AvgMbps+audio > 1.104+1e-9 {
				t.Errorf("picture %v + audio %v = %v Mb/s, more than the source's 1.104", rate.AvgMbps, audio, rate.AvgMbps+audio)
			}
		})
	}
}

// A surround track whose rate the probe does not give is converted, not copied: a copy would keep a track nobody can
// show is small. This is the default case (channels "source"), which copied the reported job's 5.1 EAC3 track.
func TestSurroundOfUnknownRateIsConvertedNotCopied(t *testing.T) {
	track := media.AudioTrack{Index: 1, Codec: "eac3", Channels: 6, BitRate: 0}
	entry, note, convert := trackPlan(AudioSettings{Format: "aac", Channels: "source"}, "aac", track)
	if !convert || entry.Action != encode.StreamConvert || note != "" {
		t.Fatalf("plan = %+v (note %q, convert %v); want a conversion to AAC", entry, note, convert)
	}
}

// A small track with a known rate, the same codec as the target and no change still copies: the rule is only the
// unknown-rate case.
func TestSmallKnownRateTrackStillCopies(t *testing.T) {
	track := media.AudioTrack{Index: 2, Codec: "aac", Channels: 2, BitRate: 128_000}
	if _, _, convert := trackPlan(AudioSettings{Format: "aac", Channels: "source"}, "aac", track); convert {
		t.Fatal("a stereo AAC track of 128 kb/s was converted; want it copied as before")
	}
}

// A source whose rate is well above the ladder's number for the output leaves that number alone: the ceiling only
// lowers a rate that would otherwise be above what the source carries.
func TestLadderBelowTheCeilingIsUntouched(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.RateControl = ptr("vbr")
	set.BitrateLevel = "high"
	box := encode.Scale{Width: 1280, Height: 720}
	unknown := probeInfo("h264", 1920, 1080)
	unknown.Video[0].BitRate = 0
	unknown.Format.BitRate = 0
	want := ladderPlan(t, set, unknown, box).AvgMbps

	fast := probeInfo("h264", 1920, 1080)
	fast.Video[0].BitRate = 40_000_000 // 40 Mb/s: the ceiling is far above the ladder's number
	if got := ladderPlan(t, set, fast, box).AvgMbps; !almost(got, want) {
		t.Errorf("720p of a 40 Mb/s source = %v, want the ladder's own %v", got, want)
	}
}

// The user's exact case: the stored stereo AAC setting (languages eng, subtitles my languages) on one 5.1 EAC3 track
// tagged eng whose channel count and rate the probe did not report. The track must convert to stereo AAC, not copy.
func TestStoredStereoAACConvertsAnUnmeasuredSurroundTrack(t *testing.T) {
	set := AudioSettings{
		Format: "aac", Channels: "stereo", AllLanguages: false, Languages: []string{"eng"},
		Subtitles: "my_languages",
	}
	info := probeInfo("h264", 1920, 1080)
	info.Audio = []media.AudioTrack{{Index: 1, Codec: "eac3", Channels: 0, BitRate: 0, Language: "eng"}}
	var p encode.Plan
	if _, err := (AudioStep{}).Plan(set, flow.PlanInput{Info: info}, &p); err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(p.Audio) != 1 || p.Audio[0].Action != encode.StreamConvert || p.Audio[0].Codec != "aac" || p.Audio[0].Channels != 2 {
		t.Fatalf("audio = %+v; want one track converted to stereo AAC", p.Audio)
	}
}

// The reviewer's probe: a stereo EAC3 setting on an EAC3 track whose channel count the probe did not report. The
// same-codec shortcut must not keep it, because the output's channel count is not shown to be what was asked.
func TestAskedChannelsUnknownOnTheTrackConverts(t *testing.T) {
	track := media.AudioTrack{Index: 1, Codec: "eac3", Channels: 0, BitRate: 640_000}
	entry, _, convert := trackPlan(AudioSettings{Format: "eac3", Channels: "stereo"}, "eac3", track)
	if !convert || entry.Action != encode.StreamConvert {
		t.Fatalf("plan = %+v (convert %v); want the track converted to stereo", entry, convert)
	}
}

// The sample-rate twin: a 44.1 kHz request on an AAC track whose rate the probe did not report converts, not copies.
func TestAskedSampleRateUnknownOnTheTrackConverts(t *testing.T) {
	rate := 44100
	track := media.AudioTrack{Index: 1, Codec: "aac", Channels: 2, SampleRate: 0, BitRate: 128_000}
	entry, _, convert := trackPlan(AudioSettings{Format: "aac", Channels: "source", SampleRate: &rate}, "aac", track)
	if !convert || entry.Action != encode.StreamConvert {
		t.Fatalf("plan = %+v (convert %v); want the track converted to 44.1 kHz", entry, convert)
	}
}

// A rotated phone clip to a 720 preset: the picture the encoder is given is the upright 1080x1920 fitted to 720 high, not
// the stored 1920x1080 at 720 high (which read as 44 % of the pixels and aimed about three times too high).
func TestOutputShareFollowsTheRotatedPicture(t *testing.T) {
	phone := media.VideoTrack{Width: 1920, Height: 1080, Rotation: 90}
	box := encode.Scale{Height: 720}
	w, h := encode.OutputSize(phone, box)
	want := float64(w*h) / float64(1920*1080)
	if got := outputShare(phone, box); math.Abs(got-want) > 1e-9 || got > 0.2 {
		t.Fatalf("share = %v; want %v for the %dx%d picture the encoder is given", got, want, w, h)
	}
}

// A custom 1280x1000 box on a 1920x1080 landscape source: the picture is 1280x720 (the box fits the width), so its share
// is 0.444, not the 0.857 that the box's height alone would give.
func TestOutputShareOfACustomBoxIsTheRealPicture(t *testing.T) {
	land := media.VideoTrack{Width: 1920, Height: 1080}
	got := outputShare(land, encode.Scale{Width: 1280, Height: 1000})
	if want := 1280.0 * 720 / (1920 * 1080); math.Abs(got-want) > 0.001 {
		t.Fatalf("share = %v; want %v for the 1280x720 picture", got, want)
	}
}
