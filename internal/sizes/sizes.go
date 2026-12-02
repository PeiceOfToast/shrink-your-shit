// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

// Package sizes writes the byte counts in the job log's sentences. These are the server's units:
// B under 1000, then KB, MB and GB, 1000-based, one decimal place rounded half up (the rounding
// JavaScript's toFixed uses). The Job page's own sizeText follows the same units and thresholds.
package sizes

import (
	"fmt"
	"math"
)

// Bytes writes a size in KB, MB or GB, one decimal place: 27.1 KB, 9.3 MB, 1.4 GB.
func Bytes(n int64) string {
	const k = 1000.0
	f := float64(n)
	switch {
	case f >= k*k*k:
		return oneDecimal(f/(k*k*k), "GB")
	case f >= k*k:
		return oneDecimal(f/(k*k), "MB")
	case f >= k:
		return oneDecimal(f/k, "KB")
	}
	return fmt.Sprintf("%d B", n)
}

// oneDecimal formats v to one decimal place, rounding a half up rather than to even: the page's
// toFixed rounds 1.25 to 1.3, so the server must not write 1.2.
func oneDecimal(v float64, unit string) string {
	return fmt.Sprintf("%.1f %s", math.Round(v*10)/10, unit)
}
