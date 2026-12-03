// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package sizes

import "testing"

// The units the job log's sentences use and the Job page follows: B under 1000, then KB, MB and GB,
// 1000-based, one decimal place rounded half up (1.25 MB is 1.3 MB, as the page's toFixed says). The
// unit is chosen on the rounded value, so a size that rounds to 1000.0 steps up a unit.
func TestBytesWritesTheUnitsThePageFollows(t *testing.T) {
	cases := []struct {
		n    int64
		want string
	}{
		{0, "0 B"},
		{600, "600 B"},
		{999, "999 B"},
		{1000, "1.0 KB"},
		{27_100, "27.1 KB"},
		{999_949, "999.9 KB"},
		{999_950, "1.0 MB"},
		{999_999, "1.0 MB"},
		{1_000_000, "1.0 MB"},
		{1_234_567, "1.2 MB"},
		{1_250_000, "1.3 MB"},
		{2_500_000, "2.5 MB"},
		{999_949_999, "999.9 MB"},
		{999_950_000, "1.0 GB"},
		{1_000_000_000, "1.0 GB"},
		{1_250_000_000, "1.3 GB"},
		{7_300_000_000, "7.3 GB"},
	}
	for _, c := range cases {
		if got := Bytes(c.n); got != c.want {
			t.Errorf("Bytes(%d) = %q; want %q", c.n, got, c.want)
		}
	}
}
