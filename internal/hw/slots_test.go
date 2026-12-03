// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The card's places are counted per encoder family (the encoders API doc): NVENC and QSV each have their own,
// and a worker with two families can run a job on each at once.

// With one place on a family, a second job for it waits until the first gives it back, and the count stays 1
// while it waits.
func TestGraphicsSlotLimitHoldsTheSecondJob(t *testing.T) {
	ctx := context.Background()
	before := Running("qsv")
	held, err := TakeSlot(ctx, "qsv", 1)
	if err != nil || held == nil {
		t.Fatalf("first place: %v %v", held, err)
	}
	defer held.Release() // however the test ends, the card is free again
	if n := Running("qsv"); n != before+1 {
		t.Fatalf("places while the first place is held: %d, want %d", n, before+1)
	}

	taken := make(chan *Slot, 1)
	go func() {
		s, err := TakeSlot(ctx, "qsv", 1)
		if err != nil {
			taken <- nil
			return
		}
		taken <- s
	}()
	select {
	case <-taken:
		t.Fatal("a second place was taken with the limit at 1")
	case <-time.After(100 * time.Millisecond):
	}
	if n := Running("qsv"); n != before+1 {
		t.Errorf("places while the second job waits: %d, want %d", n, before+1)
	}

	held.Release() // the first job's card encode ends: the second takes the place
	select {
	case s := <-taken:
		if s == nil {
			t.Fatal("the second place failed after the first was given back")
		}
		s.Release()
	case <-time.After(2 * time.Second):
		t.Fatal("the second job never got the place the first gave back")
	}
	if n := Running("qsv"); n != before {
		t.Errorf("places after both released: %d, want %d", n, before)
	}
}

// Each family has its own places: a full NVENC does not hold back a QSV job.
func TestFamiliesCountTheirOwnPlaces(t *testing.T) {
	nvencBefore, qsvBefore := Running("nvenc"), Running("qsv")
	held, err := TakeSlot(context.Background(), "nvenc", 1)
	if err != nil || held == nil {
		t.Fatalf("an NVENC place: %v %v", held, err)
	}
	defer held.Release()
	if n := Running("nvenc"); n != nvencBefore+1 {
		t.Errorf("NVENC places = %d, want %d", n, nvencBefore+1)
	}
	if n := Running("qsv"); n != qsvBefore {
		t.Errorf("QSV places = %d while NVENC holds one, want %d", n, qsvBefore)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	slot, err := TakeSlot(ctx, "qsv", 1)
	if err != nil || slot == nil {
		t.Fatalf("a QSV place while NVENC is full = %v, %v; want one", slot, err)
	}
	slot.Release()
}

// A job waiting for a place stops waiting when the job is stopped.
func TestAGraphicsSlotWaitEndsWhenTheJobStops(t *testing.T) {
	before := Running("qsv")
	held, err := TakeSlot(context.Background(), "qsv", 1)
	if err != nil || held == nil {
		t.Fatalf("first place: %v %v", held, err)
	}
	defer held.Release()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := TakeSlot(ctx, "qsv", 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting ended with %v, want context.Canceled", err)
	}
	if n := Running("qsv"); n != before+1 {
		t.Errorf("places while the first is held: %d, want %d", n, before+1)
	}
}

// Giving a place back twice is harmless: it is counted once, and the count never goes below where it started.
func TestGivingAPlaceBackTwiceChangesTheCountOnce(t *testing.T) {
	before := Running("qsv")
	slot, err := TakeSlot(context.Background(), "qsv", -1)
	if err != nil || slot == nil {
		t.Fatalf("place: %v %v", slot, err)
	}
	if n := Running("qsv"); n != before+1 {
		t.Fatalf("places while held: %d, want %d", n, before+1)
	}
	slot.Release()
	slot.Release()
	if n := Running("qsv"); n != before {
		t.Errorf("places after two releases: %d, want %d", n, before)
	}
}

// Zero places means no card encode: the caller is told why and counts nothing.
func TestZeroPlacesTakeNothing(t *testing.T) {
	before := Running("qsv")
	slot, err := TakeSlot(context.Background(), "qsv", 0)
	if !errors.Is(err, ErrNoGraphicsSlots) || slot != nil {
		t.Fatalf("TakeSlot(0) = %v, %v; want ErrNoGraphicsSlots and no place", slot, err)
	}
	if n := Running("qsv"); n != before {
		t.Errorf("places with the limit at 0: %d, want %d", n, before)
	}
}

// TryTakeSlot never waits: a full family answers false at once, a freed place is taken again, and limit 0 has no place.
func TestTryTakeSlotNeverWaitsAndHonoursTheLimit(t *testing.T) {
	const family = "trytake-test"
	a, ok := TryTakeSlot(family, 1)
	if !ok {
		t.Fatal("a free place was not taken")
	}
	if _, ok := TryTakeSlot(family, 1); ok {
		t.Fatal("a second place was taken from a family of one")
	}
	if _, ok := TryTakeSlot(family, 0); ok {
		t.Fatal("a place was taken from a family with no slots")
	}
	a.Release()
	b, ok := TryTakeSlot(family, 1)
	if !ok {
		t.Fatal("the place given back was not free to take")
	}
	b.Release()
}
