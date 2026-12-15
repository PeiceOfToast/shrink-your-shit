// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A paired machine's reason for taking no work (page 10): every hello carries it, so it clears on the server as
// soon as the room is back, and its log says it once per transition rather than on every try.

// TestAWorkerSaysWhyItTakesNoWork: a hello with no reason says null, one while short of room names low_disk with
// the room it has now, and one after the room comes back says null again.
func TestAWorkerSaysWhyItTakesNoWork(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	out := &strings.Builder{}
	c := &Client{Address: srv.URL, Out: out}
	ctx := context.Background()
	if _, err := c.sayHello(ctx, srv.URL, "token"); err != nil {
		t.Fatalf("hello with no reason = %v", err)
	}

	// The reason enters, then its figures move: the page is told the newer figures, but the log is not repeated.
	c.holding(&holdingWire{Code: "low_disk", Message: "Not taking work: 1.2 GB free on /data/work, below the 2.1 GB it keeps free."})
	c.holding(&holdingWire{Code: "low_disk", Message: "Not taking work: 1.1 GB free on /data/work, below the 2.1 GB it keeps free."})
	if _, err := c.sayHello(ctx, srv.URL, "token"); err != nil {
		t.Fatalf("hello while holding back = %v", err)
	}

	c.holding(nil)
	if _, err := c.sayHello(ctx, srv.URL, "token"); err != nil {
		t.Fatalf("hello after taking work again = %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 3 {
		t.Fatalf("%d hellos; want 3: %v", len(bodies), bodies)
	}
	if !strings.Contains(bodies[0], `"holdingBack":null`) {
		t.Errorf("the first hello = %s; want holdingBack null", bodies[0])
	}
	if !strings.Contains(bodies[1], `"holdingBack":{"code":"low_disk","message":"Not taking work: 1.1 GB free on /data/work`) {
		t.Errorf("the hello while short of room = %s; want the newer figures", bodies[1])
	}
	if !strings.Contains(bodies[2], `"holdingBack":null`) {
		t.Errorf("the hello after the room came back = %s; want holdingBack null", bodies[2])
	}
	if n := strings.Count(out.String(), "Not taking work: "); n != 1 {
		t.Errorf("the low-room line was said %d times; want once: %s", n, out)
	}
	if n := strings.Count(out.String(), "taking work again"); n != 1 {
		t.Errorf("the resume line was said %d times; want once: %s", n, out)
	}
}
