// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// emitProbe writes what the engine writes for a file probe: the summary media.Summarize makes, on one side of one
// attempt.
func emitProbe(t *testing.T, f *jobsFixture, jobID int64, attempt int, side string, info media.Info) {
	t.Helper()
	ev := events.Event{Kind: events.KindProbe, Level: events.LevelInfo, JobID: jobID, Attempt: attempt,
		Data: map[string]any{"side": side, "tracks": media.Summarize(info)}}
	if err := f.e.bus.Emit(ev); err != nil {
		t.Fatal(err)
	}
	if err := f.e.bus.WaitJob(context.Background(), jobID); err != nil {
		t.Fatal(err)
	}
}

// mediaDetail reads the job page's detail.
func mediaDetail(t *testing.T, f *jobsFixture, id int64) jobDetailJSON {
	t.Helper()
	rec := f.get(fmt.Sprintf("/api/v2/jobs/%d", id))
	if rec.Code != 200 {
		t.Fatalf("job detail: %d %s", rec.Code, rec.Body.String())
	}
	var d jobDetailJSON
	decodeInto(t, rec, &d)
	return d
}

// beforeMediaProbe is the original in the mock's table: H.264 1920×1080, two AC-3 tracks and one SRT.
func beforeMediaProbe() media.Info {
	return media.Info{
		Format: media.Format{Names: []string{"matroska,webm"}, Duration: 7092 * time.Second, Size: 1000},
		Video:  []media.VideoTrack{{Codec: "h264", Width: 1920, Height: 1080}},
		Audio: []media.AudioTrack{
			{Codec: "ac3", Channels: 6, Language: "eng", Title: "English"},
			{Codec: "ac3", Channels: 2, Language: "ger", Title: "German"},
		},
		Subtitles: []media.SubtitleTrack{{Codec: "subrip", Language: "eng", Title: "English"}},
	}
}

// afterMediaProbe is its result: HEVC at the same size, the German track removed and a stereo AAC track added.
func afterMediaProbe() media.Info {
	return media.Info{
		Format: media.Format{Names: []string{"matroska,webm"}, Duration: 7092 * time.Second, Size: 400},
		Video:  []media.VideoTrack{{Codec: "hevc", Width: 1920, Height: 1080}},
		Audio: []media.AudioTrack{
			{Codec: "ac3", Channels: 6, Language: "eng", Title: "English"},
			{Codec: "aac", Channels: 2, Title: "Stereo"},
		},
		Subtitles: []media.SubtitleTrack{{Codec: "subrip", Language: "eng", Title: "English"}},
	}
}

// withBitRate is a probe with the container's overall bitrate in bits per second.
func withBitRate(info media.Info, bps int64) media.Info {
	info.Format.BitRate = bps
	return info
}

// TestJobDetailShowsBeforeAndAfterMedia: page 05's Before and after table, from the real probe summaries of the
// job's own attempt. The rows and their order are the mock's (ui/src/api/fixtures/jobDetail.ts).
func TestJobDetailShowsBeforeAndAfterMedia(t *testing.T) {
	f := newJobsFixture(t)
	emitProbe(t, f, f.done, 1, "before", beforeMediaProbe())
	emitProbe(t, f, f.done, 1, "after", afterMediaProbe())
	// An earlier attempt's probes are not this job's result: a re-run's summary must not win.
	emitProbe(t, f, f.done, 2, "before", afterMediaProbe())
	emitProbe(t, f, f.done, 2, "after", beforeMediaProbe())

	d := mediaDetail(t, f, f.done)
	want := []mediaRowJSON{
		{Group: "General", Field: "Duration", Kind: "duration", Before: float64(7_092_000), After: float64(7_092_000), Changed: false},
		{Group: "General", Field: "Size", Kind: "bytes", Before: float64(1000), After: float64(400), Changed: true},
		{Group: "Video", Field: "Codec", Before: "H.264", After: "HEVC", Changed: true},
		{Group: "Video", Field: "Resolution", Before: "1920×1080", After: "1920×1080", Changed: false},
		{Group: "Audio", Field: "Track 1 · English · AC-3 5.1", Before: "AC-3 5.1", After: "AC-3 5.1", Changed: false},
		{Group: "Audio", Field: "Track 2 · German · AC-3 2.0", Before: "AC-3 2.0", After: "removed", Changed: true},
		{Group: "Audio", Field: "Stereo · AAC 2.0", Before: "—", After: "new", Changed: true},
		{Group: "Subtitles", Field: "Track 1 · English · SRT", Before: "SRT", After: "SRT", Changed: false},
	}
	if !reflect.DeepEqual(d.Media, want) {
		t.Fatalf("media =\n%#v\nwant\n%#v", d.Media, want)
	}
}

// TestJobMediaWithoutAnAfterSide: a failed or running job has probed its source only, so every row shows its before
// value and no change. A job that never probed has no table at all.
func TestJobMediaWithoutAnAfterSide(t *testing.T) {
	t.Run("failed: before only", func(t *testing.T) {
		f := newJobsFixture(t)
		emitProbe(t, f, f.failed, 1, "before", beforeMediaProbe())
		d := mediaDetail(t, f, f.failed)
		want := []mediaRowJSON{
			{Group: "General", Field: "Duration", Kind: "duration", Before: float64(7_092_000), After: nil, Changed: false},
			{Group: "General", Field: "Size", Kind: "bytes", Before: float64(1000), After: nil, Changed: false},
			{Group: "Video", Field: "Codec", Before: "H.264", After: nil, Changed: false},
			{Group: "Video", Field: "Resolution", Before: "1920×1080", After: nil, Changed: false},
			{Group: "Audio", Field: "Track 1 · English · AC-3 5.1", Before: "AC-3 5.1", After: nil, Changed: false},
			{Group: "Audio", Field: "Track 2 · German · AC-3 2.0", Before: "AC-3 2.0", After: nil, Changed: false},
			{Group: "Subtitles", Field: "Track 1 · English · SRT", Before: "SRT", After: nil, Changed: false},
		}
		if !reflect.DeepEqual(d.Media, want) {
			t.Fatalf("media =\n%#v\nwant\n%#v", d.Media, want)
		}
	})

	t.Run("running: before only", func(t *testing.T) {
		f := newJobsFixture(t)
		j, err := f.q.Claim(context.Background(), "local", jobs.ClaimOptions{})
		if err != nil || j == nil {
			t.Fatalf("claim the waiting job: %+v, %v", j, err)
		}
		emitProbe(t, f, j.ID, j.Attempt, "before", beforeMediaProbe())
		d := mediaDetail(t, f, j.ID)
		if len(d.Media) == 0 {
			t.Fatal("media = []; want the source's rows")
		}
		for _, r := range d.Media {
			if r.After != nil || r.Changed {
				t.Fatalf("row %+v; want no after side and no change on a running job", r)
			}
		}
	})

	t.Run("never probed: no table", func(t *testing.T) {
		f := newJobsFixture(t)
		d := mediaDetail(t, f, f.done)
		if len(d.Media) != 0 {
			t.Fatalf("media = %#v; want []", d.Media)
		}
	})
}

// bitrateRowOf is the job page's Bitrate row, and whether the table has one.
func bitrateRowOf(rows []mediaRowJSON) (mediaRowJSON, bool) {
	for _, r := range rows {
		if r.Group == "General" && r.Field == "Bitrate" {
			return r, true
		}
	}
	return mediaRowJSON{}, false
}

// TestJobMediaBitrateRow: the file's bitrate sits in General after Size, as a text row formatted by the server. It is
// left out when the original has no bitrate, and is changed only when the shown values differ.
func TestJobMediaBitrateRow(t *testing.T) {
	t.Run("both known and different", func(t *testing.T) {
		f := newJobsFixture(t)
		emitProbe(t, f, f.done, 1, "before", withBitRate(beforeMediaProbe(), 8_200_000))
		emitProbe(t, f, f.done, 1, "after", withBitRate(afterMediaProbe(), 950_000))
		d := mediaDetail(t, f, f.done)
		if len(d.Media) < 3 || d.Media[2].Field != "Bitrate" {
			t.Fatalf("media = %#v; want the Bitrate row third, after Size", d.Media)
		}
		want := mediaRowJSON{Group: "General", Field: "Bitrate", Before: "8.2 Mb/s", After: "950 kb/s", Changed: true}
		if d.Media[2] != want {
			t.Fatalf("bitrate row = %#v, want %#v", d.Media[2], want)
		}
	})
	t.Run("both known, same shown value", func(t *testing.T) {
		f := newJobsFixture(t)
		emitProbe(t, f, f.done, 1, "before", withBitRate(beforeMediaProbe(), 8_200_000))
		emitProbe(t, f, f.done, 1, "after", withBitRate(afterMediaProbe(), 8_249_000))
		r, ok := bitrateRowOf(mediaDetail(t, f, f.done).Media)
		if !ok || r.Before != "8.2 Mb/s" || r.After != "8.2 Mb/s" || r.Changed {
			t.Fatalf("bitrate row = %#v (present %v); want 8.2 Mb/s on both sides, unchanged", r, ok)
		}
	})
	t.Run("no after yet", func(t *testing.T) {
		f := newJobsFixture(t)
		emitProbe(t, f, f.failed, 1, "before", withBitRate(beforeMediaProbe(), 8_200_000))
		r, ok := bitrateRowOf(mediaDetail(t, f, f.failed).Media)
		if !ok || r.Before != "8.2 Mb/s" || r.After != nil || r.Changed {
			t.Fatalf("bitrate row = %#v (present %v); want before only", r, ok)
		}
	})
	t.Run("unknown before: no row", func(t *testing.T) {
		f := newJobsFixture(t)
		emitProbe(t, f, f.done, 1, "before", beforeMediaProbe())
		emitProbe(t, f, f.done, 1, "after", withBitRate(afterMediaProbe(), 950_000))
		if r, ok := bitrateRowOf(mediaDetail(t, f, f.done).Media); ok {
			t.Fatalf("bitrate row = %#v; want none when the original has no bitrate", r)
		}
	})
}
