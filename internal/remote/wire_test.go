// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import "testing"

// APILevel feeds the wire's version gate (L-REM-2): the server refuses a worker whose line names any level but its
// own, so the line this package's client sends must read back as exactly Protocol.
func TestTheClientsLineNamesThisWiresLevel(t *testing.T) {
	for _, version := range []string{"", "1.2"} {
		c := &Client{Version: version}
		if level := APILevel(c.protocol()); level != Protocol {
			t.Fatalf("client line %q reads as api=%d; want %d", c.protocol(), level, Protocol)
		}
	}
	if level := APILevel("1.2"); level != 0 {
		t.Fatalf("a line naming no level reads as api=%d; want 0", level)
	}
	if level := APILevel("1.2; api=two"); level != 0 {
		t.Fatalf("a line naming no number reads as api=%d; want 0", level)
	}
	if level := APILevel("1.2;api=1; other=x"); level != 1 {
		t.Fatalf("a packed line reads as api=%d; want 1", level)
	}
}
