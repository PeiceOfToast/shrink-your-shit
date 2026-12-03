// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

// Package sizes writes the byte counts in the job log's sentences. These are the server's units:
// B under 1000, then KB, MB and GB, 1000-based, one decimal place rounded half up (the rounding
// JavaScript's toFixed uses). The unit is chosen on the rounded value, so a size that rounds to
// 1000.0 in one unit reads 1.0 of the next. The Job page's own sizeText follows the same rule.
package sizes

import "fmt"

// Bytes writes a size in KB, MB or GB, one decimal place: 27.1 KB, 9.3 MB, 1.4 GB.
func Bytes(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d B", n)
	}
	// A tenth is a tenth of the unit; rounding is half up, in integers so no float can disagree with
	// the page. The first unit whose rounded value stays under 1000 is the one written: 999,950 B is
	// 1.0 MB, not 1000.0 KB.
	switch {
	case (n+50)/100 < 10_000:
		return tenths((n+50)/100, "KB")
	case (n+50_000)/100_000 < 10_000:
		return tenths((n+50_000)/100_000, "MB")
	}
	return tenths((n+50_000_000)/100_000_000, "GB")
}

// tenths writes a count of tenths of unit with its decimal point: 10 is 1.0.
func tenths(v int64, unit string) string {
	return fmt.Sprintf("%d.%d %s", v/10, v%10, unit)
}
