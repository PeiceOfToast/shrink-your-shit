// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

// Package sizes writes byte counts the way the pages do, so a sentence built on the server and one
// built by the Job page name the same size.
package sizes

import "fmt"

// Bytes writes a size in KB, MB or GB, one decimal place: 27.1 KB, 9.3 MB, 1.4 GB.
func Bytes(n int64) string {
	const k = 1000.0
	f := float64(n)
	switch {
	case f >= k*k*k:
		return fmt.Sprintf("%.1f GB", f/(k*k*k))
	case f >= k*k:
		return fmt.Sprintf("%.1f MB", f/(k*k))
	case f >= k:
		return fmt.Sprintf("%.1f KB", f/k)
	}
	return fmt.Sprintf("%d B", n)
}
