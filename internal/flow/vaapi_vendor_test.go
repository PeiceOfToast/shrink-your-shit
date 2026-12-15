package flow_test

import (
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
)

// A VA-API card's maker reaches the dashboard's encoder label through the engine: the rung's PCI vendor names the
// encoder, so an Intel card says Intel VA-API and an AMD card says AMD VA-API while a run is going.
func TestVAAPIVendorReachesTheProgressLabel(t *testing.T) {
	for vendor, want := range map[string]string{"0x8086": "Intel VA-API", "0x1002": "AMD VA-API"} {
		rung := encode.Rung{Encoder: "hevc_vaapi", Family: encode.FamilyVAAPI, Decode: encode.DecodeSoftware,
			Device: "/dev/dri/renderD128", Vendor: vendor}
		runs := []fake.RunScript{{Progress: []media.Progress{{OutTime: 5 * time.Second, Speed: 1, FPS: 30}}}}
		res, _, _, bus := ladderRun(t, `{"format":"hevc","quality":3,"useGpu":true,"ifGpuFails":"cpu"}`, pickRungs(rung), runs)
		if res.Outcome != "smaller" {
			t.Fatalf("%s: outcome = %q (%s), want the card to convert", vendor, res.Outcome, res.Reason)
		}
		var got string
		for _, ev := range bus.all() {
			if ev.Kind == events.KindProgress && ev.Progress != nil {
				got = ev.Progress.Encoder
			}
		}
		if got != want {
			t.Errorf("vendor %s: progress encoder = %q, want %q", vendor, got, want)
		}
	}
}
