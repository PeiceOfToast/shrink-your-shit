package encode

import "testing"

// A HEVC QSV rung proved in low-power mode (Gen12) adds -low_power:v:0 1 to its encode. A rung proved in the default
// mode, which every card that passed before does, keeps the argv it had.
func TestQSVLowPowerRungAddsTheFlag(t *testing.T) {
	low := cardRung(FamilyQSV, CodecHEVC, "")
	low.LowPower = true
	res := buildOK(t, basePlan(CodecHEVC), baseInfo(), low)
	wantPair(t, res.Argv, "-low_power:v:0", "1", len(res.Argv))

	def := cardRung(FamilyQSV, CodecHEVC, "")
	res = buildOK(t, basePlan(CodecHEVC), baseInfo(), def)
	if i := argAt(res.Argv, "-low_power:v:0"); i >= 0 {
		t.Errorf("default-mode rung carries -low_power:v:0 at %d; want no low-power flag", i)
	}
}
