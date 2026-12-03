// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// mediaRowJSON is one row of the job page's Before and after table (types.ts MediaRow). before and after are a string
// or a number: duration rows are milliseconds and size rows whole bytes, and the screen formats them. after is null
// until the file has been placed and probed.
type mediaRowJSON struct {
	Group   string `json:"group"`
	Field   string `json:"field"`
	Kind    string `json:"kind,omitempty"`
	Before  any    `json:"before"`
	After   any    `json:"after"`
	Changed bool   `json:"changed"`
}

// mediaRowsOf builds the Before and after table from a job's probe events: the latest "before" and "after" probes of
// the attempt on the row. A job that never probed its source has no table.
func mediaRowsOf(evs []events.Event, attempt int) []mediaRowJSON {
	before, ok := lastProbe(evs, attempt, "before")
	if !ok {
		return []mediaRowJSON{}
	}
	after, hasAfter := lastProbe(evs, attempt, "after")
	if hasAfter {
		return mediaRowList(before, &after)
	}
	return mediaRowList(before, nil)
}

// lastProbe reads the newest probe event for a side of an attempt. The tracks are kept as the event's data, so the
// summary goes back through JSON to the shape media.Summarize wrote.
func lastProbe(evs []events.Event, attempt int, side string) (media.Tracks, bool) {
	for i := len(evs) - 1; i >= 0; i-- {
		ev := evs[i]
		if ev.Kind != events.KindProbe || ev.Attempt != attempt {
			continue
		}
		if s, _ := ev.Data["side"].(string); s != side {
			continue
		}
		raw, err := json.Marshal(ev.Data["tracks"])
		if err != nil {
			continue
		}
		var t media.Tracks
		if err := json.Unmarshal(raw, &t); err != nil {
			continue
		}
		return t, true
	}
	return media.Tracks{}, false
}

// mediaRowList turns the two probe summaries into the page's rows, in the mock's order and groups: the file's own
// facts first, then the picture, then each sound and subtitle track. changed is false for every row while there is
// no after side to compare with.
func mediaRowList(before media.Tracks, after *media.Tracks) []mediaRowJSON {
	out := []mediaRowJSON{}

	var durationAfter, sizeAfter *int64
	if after != nil {
		d, s := after.DurationMS, after.SizeBytes
		durationAfter, sizeAfter = &d, &s
	}
	out = append(out, mediaRowJSON{
		Group: "General", Field: "Duration", Kind: "duration",
		Before: before.DurationMS, After: intOrNil(durationAfter),
		Changed: durationAfter != nil && *durationAfter != before.DurationMS,
	})
	out = append(out, mediaRowJSON{
		Group: "General", Field: "Size", Kind: "bytes",
		Before: before.SizeBytes, After: intOrNil(sizeAfter),
		Changed: sizeAfter != nil && *sizeAfter != before.SizeBytes,
	})
	if row, ok := bitrateRow(before.BitRate, after); ok {
		out = append(out, row)
	}

	out = append(out, videoRows(before, after)...)
	out = append(out, audioRows(before.Audio, audioOf(after), after != nil)...)
	out = append(out, subtitleRows(before.Subtitles, subtitlesOf(after), after != nil)...)
	return out
}

// bitrateRow is the file's overall bitrate, General after Size. It is left out when the original has no
// bitrate to show. A result with no bitrate leaves After empty, and changed only when the shown values differ.
func bitrateRow(before int64, after *media.Tracks) (mediaRowJSON, bool) {
	if before <= 0 {
		return mediaRowJSON{}, false
	}
	row := mediaRowJSON{Group: "General", Field: "Bitrate", Before: bitrateDisplay(before)}
	if after != nil && after.BitRate > 0 {
		shown := bitrateDisplay(after.BitRate)
		row.After = shown
		row.Changed = shown != row.Before
	}
	return row, true
}

// bitrateDisplay is a bitrate in bits per second as the page shows it: Mb/s from a megabit up, one decimal, else kb/s.
func bitrateDisplay(bps int64) string {
	if bps >= 1_000_000 {
		return strconv.FormatFloat(float64(bps)/1_000_000, 'f', 1, 64) + " Mb/s"
	}
	return strconv.FormatInt((bps+500)/1000, 10) + " kb/s"
}

// videoRows is the picture's two rows: the codec and the resolution, from the main video track, which is the first
// that is not cover art.
func videoRows(before media.Tracks, after *media.Tracks) []mediaRowJSON {
	bv := mainVideoOf(&before)
	if bv == nil {
		return nil
	}
	out := []mediaRowJSON{}
	codecBefore, resBefore := codecDisplay(bv.Codec), resolution(bv.Width, bv.Height)
	var codecAfter, resAfter any
	changedCodec, changedRes := false, false
	if after != nil {
		if av := mainVideoOf(after); av != nil {
			ac, ar := codecDisplay(av.Codec), resolution(av.Width, av.Height)
			codecAfter, resAfter = ac, ar
			changedCodec, changedRes = ac != codecBefore, ar != resBefore
		} else {
			codecAfter, resAfter = "removed", "removed"
			changedCodec, changedRes = true, true
		}
	}
	out = append(out,
		mediaRowJSON{Group: "Video", Field: "Codec", Before: codecBefore, After: codecAfter, Changed: changedCodec},
		mediaRowJSON{Group: "Video", Field: "Resolution", Before: resBefore, After: resAfter, Changed: changedRes},
	)
	return out
}

// mainVideoOf is a summary's main video track: the first that is not cover art, or nil.
func mainVideoOf(t *media.Tracks) *media.TrackVideo {
	for i := range t.Video {
		if !t.Video[i].AttachedPicture {
			return &t.Video[i]
		}
	}
	return nil
}

// audioRows names each track the original had with its position, language and sound, and pairs it with the result's
// track of the same language and title. A track the result does not have says "removed"; a track the result added has
// no number and says "new". changed says the sound itself differs.
func audioRows(before []media.TrackAudio, after []media.TrackAudio, hasAfter bool) []mediaRowJSON {
	out := []mediaRowJSON{}
	used := make([]bool, len(after))
	for i, b := range before {
		desc := audioDesc(b)
		field := trackLabel("Track "+strconv.Itoa(i+1), trackName(b.Language, b.Title), desc)
		var afterVal any
		changed := false
		if hasAfter {
			if j := matchAudio(after, used, b); j >= 0 {
				used[j] = true
				afterVal = audioDesc(after[j])
				changed = afterVal != desc
			} else {
				afterVal, changed = "removed", true
			}
		}
		out = append(out, mediaRowJSON{Group: "Audio", Field: field, Before: desc, After: afterVal, Changed: changed})
	}
	if !hasAfter {
		return out
	}
	for j, a := range after {
		if used[j] {
			continue
		}
		desc := audioDesc(a)
		// It was not in the original, so it has no track number: its name and sound are all it has.
		field := trackLabel("", trackName(a.Language, a.Title), desc)
		out = append(out, mediaRowJSON{Group: "Audio", Field: field, Before: "—", After: "new", Changed: true})
	}
	return out
}

// matchAudio pairs an original track with an unused track of the result: the same language and title first, then the
// same title, then the same language, so a re-muxed track that lost its title is still the same track.
func matchAudio(after []media.TrackAudio, used []bool, b media.TrackAudio) int {
	for j, a := range after {
		if !used[j] && a.Language == b.Language && a.Title == b.Title {
			return j
		}
	}
	if b.Title != "" {
		for j, a := range after {
			if !used[j] && a.Title == b.Title {
				return j
			}
		}
	}
	if b.Language != "" {
		for j, a := range after {
			if !used[j] && a.Language == b.Language {
				return j
			}
		}
	}
	return -1
}

// subtitleRows is the same table for the subtitle tracks; a subtitle's sound is its format.
func subtitleRows(before []media.TrackSubtitle, after []media.TrackSubtitle, hasAfter bool) []mediaRowJSON {
	out := []mediaRowJSON{}
	used := make([]bool, len(after))
	for i, b := range before {
		desc := subtitleDisplay(b.Codec)
		field := trackLabel("Track "+strconv.Itoa(i+1), trackName(b.Language, b.Title), desc)
		var afterVal any
		changed := false
		if hasAfter {
			if j := matchSubtitle(after, used, b); j >= 0 {
				used[j] = true
				afterVal = subtitleDisplay(after[j].Codec)
				changed = afterVal != desc
			} else {
				afterVal, changed = "removed", true
			}
		}
		out = append(out, mediaRowJSON{Group: "Subtitles", Field: field, Before: desc, After: afterVal, Changed: changed})
	}
	if !hasAfter {
		return out
	}
	for j, a := range after {
		if used[j] {
			continue
		}
		desc := subtitleDisplay(a.Codec)
		field := trackLabel("", trackName(a.Language, a.Title), desc)
		out = append(out, mediaRowJSON{Group: "Subtitles", Field: field, Before: "—", After: "new", Changed: true})
	}
	return out
}

// matchSubtitle is matchAudio's pairing for subtitle tracks.
func matchSubtitle(after []media.TrackSubtitle, used []bool, b media.TrackSubtitle) int {
	for j, a := range after {
		if !used[j] && a.Language == b.Language && a.Title == b.Title {
			return j
		}
	}
	if b.Title != "" {
		for j, a := range after {
			if !used[j] && a.Title == b.Title {
				return j
			}
		}
	}
	if b.Language != "" {
		for j, a := range after {
			if !used[j] && a.Language == b.Language {
				return j
			}
		}
	}
	return -1
}

// audioOf and subtitlesOf are the result's tracks; nil when there was no after probe.
func audioOf(after *media.Tracks) []media.TrackAudio {
	if after == nil {
		return nil
	}
	return after.Audio
}

func subtitlesOf(after *media.Tracks) []media.TrackSubtitle {
	if after == nil {
		return nil
	}
	return after.Subtitles
}

// intOrNil writes a number as a row value, or null when the side was not read.
func intOrNil(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// trackLabel joins the parts the page writes with " · ", skipping the ones it does not have.
func trackLabel(number, name, desc string) string {
	parts := []string{}
	for _, p := range []string{number, name, desc} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " · ")
}

// trackName is the track's word on the page: its title when the file has one, else its language's name.
func trackName(language, title string) string {
	if t := strings.TrimSpace(title); t != "" {
		return t
	}
	return languageDisplay(language)
}

// languageDisplay is the app's English name for a language code, or the code itself when it is not one it knows.
func languageDisplay(code string) string {
	c := strings.ToLower(strings.TrimSpace(code))
	if c == "" || c == "und" {
		return ""
	}
	for _, l := range flow.Languages() {
		if l.Code == c {
			return l.Name
		}
	}
	return c
}

// resolution writes the picture's size the way the mock does, 1920×1080.
func resolution(w, h int) string {
	return strconv.Itoa(w) + "×" + strconv.Itoa(h)
}

// codecDisplay is the name a person knows a video codec by.
func codecDisplay(c string) string {
	switch strings.ToLower(c) {
	case "h264":
		return "H.264"
	case "hevc", "h265":
		return "HEVC"
	case "av1":
		return "AV1"
	case "vp9":
		return "VP9"
	case "mpeg4":
		return "MPEG-4"
	}
	return strings.ToUpper(c)
}

// audioDesc is a sound's codec and channels, AC-3 5.1.
func audioDesc(t media.TrackAudio) string {
	codec := audioCodecDisplay(t.Codec)
	if ch := channelsDisplay(t.Channels); ch != "" {
		return codec + " " + ch
	}
	return codec
}

// audioCodecDisplay is the name a person knows an audio codec by.
func audioCodecDisplay(c string) string {
	switch strings.ToLower(c) {
	case "aac":
		return "AAC"
	case "opus":
		return "Opus"
	case "ac3":
		return "AC-3"
	case "eac3":
		return "E-AC-3"
	case "flac":
		return "FLAC"
	case "dts":
		return "DTS"
	case "truehd":
		return "TrueHD"
	}
	return strings.ToUpper(c)
}

// channelsDisplay is the channel count as a layout, 5.1 for six channels; "" when the file does not say.
func channelsDisplay(n int) string {
	switch n {
	case 1:
		return "1.0"
	case 2:
		return "2.0"
	case 3:
		return "3.0"
	case 4:
		return "4.0"
	case 5:
		return "5.0"
	case 6:
		return "5.1"
	case 7:
		return "6.1"
	case 8:
		return "7.1"
	}
	return ""
}

// subtitleDisplay is a subtitle stream's format as the page names it.
func subtitleDisplay(c string) string {
	switch strings.ToLower(c) {
	case "subrip", "srt":
		return "SRT"
	case "hdmv_pgs_subtitle", "pgs":
		return "PGS"
	case "ass":
		return "ASS"
	case "ssa":
		return "SSA"
	case "webvtt", "vtt":
		return "WebVTT"
	case "mov_text":
		return "MOV text"
	case "dvd_subtitle":
		return "DVD"
	}
	return strings.ToUpper(c)
}
