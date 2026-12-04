package flow

import (
	"io"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// A running encode's latest numbers reach the job's event stream at most once a second, with the percent, speed,
// the time left and the encoder the run chose. A source of unknown length gives no percent, so no frame.
func TestLiveProgressIsThrottledToOnePerSecond(t *testing.T) {
	rec := &progressRecorder{}
	start := time.Unix(1000, 0)
	now := start
	e := &engine{in: RunInput{JobID: 7}, env: Env{Bus: rec, Now: func() time.Time { return now }}, encoder: "hevc_qsv"}
	cb, _ := e.progress(100 * time.Second)
	// Thirty blocks, one every 100 ms: three seconds of encode. The 1 s throttle lets through the 1st, 11th and 21st.
	for i := 0; i < 30; i++ {
		now = start.Add(time.Duration(i) * 100 * time.Millisecond)
		cb(media.Progress{OutTime: time.Duration(i) * 100 * time.Millisecond, Speed: 1.5, FPS: 24})
	}
	var frames []events.Event
	for _, ev := range rec.all() {
		if ev.Kind == events.KindProgress {
			frames = append(frames, ev)
		}
	}
	if len(frames) != 3 {
		t.Fatalf("progress frames = %d; want 3, one per second", len(frames))
	}
	last := frames[2].Progress
	if last == nil {
		t.Fatal("the frame carries no progress")
	}
	if last.Encoder != "hevc_qsv" || last.FPS != 24 || last.Speed != 1.5 {
		t.Errorf("progress = %+v; want the encoder, fps and speed", last)
	}
	if math.Abs(last.Pct-2) > 0.01 {
		t.Errorf("pct = %v; want 2 (two seconds of a hundred)", last.Pct)
	}
	// 98 s left at 1.5x is about 65.3 s.
	if math.Abs(float64(last.ETAms)-65333) > 1000 {
		t.Errorf("etaMs = %d; want about 65333", last.ETAms)
	}

	// A source with no length has no percent to report: nothing is sent.
	rec2 := &progressRecorder{}
	e2 := &engine{in: RunInput{JobID: 7}, env: Env{Bus: rec2, Now: func() time.Time { return start }}, encoder: "hevc_qsv"}
	cb2, _ := e2.progress(0)
	cb2(media.Progress{OutTime: time.Second, Speed: 1})
	for _, ev := range rec2.all() {
		if ev.Kind == events.KindProgress {
			t.Errorf("a source of unknown length sent progress: %+v", ev)
		}
	}
}

// The encoder's name is the video codec argument's value, whichever stream index it was written with.
func TestEncoderLabelIsTheVideoCodecArgument(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		want string
	}{
		{[]string{"ffmpeg", "-i", "in.mkv", "-c:v:0", "hevc_qsv", "-c:a", "copy", "out.mkv"}, "Intel Quick Sync"},
		{[]string{"ffmpeg", "-c:v", "libx265", "out.mkv"}, "CPU (x265)"},
		{[]string{"ffmpeg", "-c:v", "hevc_vaapi", "out.mkv"}, "VA-API"},
		{[]string{"ffmpeg", "-i", "in.mkv", "-c:v", "copy", "out.mkv"}, ""},
		{[]string{"ffmpeg", "-i", "in.mkv", "out.mkv"}, ""},
	} {
		if got := encoderLabel(tc.argv, ""); got != tc.want {
			t.Errorf("encoderLabel(%v) = %q; want %q", tc.argv, got, tc.want)
		}
	}
}

// progressRecorder is a flow Emitter that keeps what it is given.
type progressRecorder struct {
	mu  sync.Mutex
	got []events.Event
}

func (r *progressRecorder) Emit(e events.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, e)
	return nil
}

func (r *progressRecorder) all() []events.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]events.Event(nil), r.got...)
}

// The engine's progress reaches a bus subscriber as a progress event with the plain encoder name and the step count:
// the leg the global stream reads from.
func TestEngineProgressReachesABusSubscriberWithItsNumbers(t *testing.T) {
	bus, err := events.New(events.Options{Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close(t.Context())
	ch, cancel := bus.Subscribe(events.Filter{})
	defer cancel()
	start := time.Unix(2000, 0)
	e := &engine{in: RunInput{JobID: 9}, env: Env{Bus: bus, Now: func() time.Time { return start }},
		encoder: encoderLabel([]string{"ffmpeg", "-c:v:0", "hevc_nvenc", "out.mkv"}, "")}
	e.decisions = Decisions{Steps: []StepDecision{{}, {}, {}}}
	e.cur = stepMark{ID: "s2", Name: "Encode", Index: 2}
	cb, _ := e.progress(10 * time.Second)
	cb(media.Progress{OutTime: 5 * time.Second, Speed: 2, FPS: 50})
	select {
	case ev := <-ch:
		if ev.Kind != events.KindProgress || ev.JobID != 9 || ev.StepName != "Encode" || ev.StepIndex != 2 {
			t.Fatalf("event = %+v; want the job's progress at step 2", ev)
		}
		if ev.Progress == nil || ev.Progress.Pct != 50 || ev.Progress.Encoder != "NVIDIA NVENC" || ev.Progress.Steps != 3 {
			t.Errorf("progress = %+v; want 50%%, NVIDIA NVENC, 3 steps", ev.Progress)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no progress event reached the subscriber")
	}
}
