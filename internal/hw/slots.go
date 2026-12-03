// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"context"
	"errors"
	"sync"
)

// ErrNoGraphicsSlots is a job asking for a place on a card family the person gave no places to (its slots are 0).
// The job goes to the processor and says why.
var ErrNoGraphicsSlots = errors.New("graphics slots are set to 0")

// The card's places are counted per encoder family (the encoders API doc): NVENC's two places and QSV's one are
// separate, so a QSV job does not wait behind two NVENC jobs. The counts are one for the whole process: every slot
// and every built-in worker shares this computer's cards, so it is the card that is limited, not a slot (L-HW-8).
var slots = struct {
	sync.Mutex
	running map[string]int
	freed   map[string]chan struct{} // closed and replaced when a place on that family comes free
}{running: map[string]int{}, freed: map[string]chan struct{}{}}

// Running is how many jobs encode on family now. A job waiting for a place is not counted.
func Running(family string) int {
	slots.Lock()
	defer slots.Unlock()
	return slots.running[family]
}

// Slot is a place on a card family while a job encodes with it. Give it back as soon as that card's encode ends: a
// job the processor finishes does not hold a place. Release may be called more than once (L-HW-8).
type Slot struct {
	once   sync.Once
	family string
}

// Release gives the place back, waking every job waiting for one on the same family. Calling it twice is harmless.
func (s *Slot) Release() {
	s.once.Do(func() {
		slots.Lock()
		slots.running[s.family]--
		if freed := slots.freed[s.family]; freed != nil {
			close(freed)
		}
		slots.freed[s.family] = make(chan struct{})
		slots.Unlock()
	})
}

// TryTakeSlot takes a place on family if one is free now, and never waits. It answers false for a full family and for
// limit 0 (no place at all). A negative limit takes a place with no limit, as TakeSlot does. The picker uses it so the
// choice of family and the taking of its place are one step: a place it returns is held for the job that was given it.
func TryTakeSlot(family string, limit int) (*Slot, bool) {
	if limit == 0 {
		return nil, false
	}
	slots.Lock()
	defer slots.Unlock()
	if limit > 0 && slots.running[family] >= limit {
		return nil, false
	}
	slots.running[family]++
	return &Slot{family: family}, true
}

// TakeSlot waits while the family's places are all in use and then takes one. limit is the family's slots: 0 means
// no encode on it at all, which reports ErrNoGraphicsSlots so the caller can put the job on the processor and say
// why; a negative limit means no limit is set (the family takes every job, still counted). The error is the job
// being stopped while it waited.
func TakeSlot(ctx context.Context, family string, limit int) (*Slot, error) {
	if limit == 0 {
		return nil, ErrNoGraphicsSlots
	}
	if limit < 0 {
		slots.Lock()
		slots.running[family]++
		slots.Unlock()
		return &Slot{family: family}, nil
	}
	for {
		slots.Lock()
		if slots.running[family] < limit {
			slots.running[family]++
			slots.Unlock()
			return &Slot{family: family}, nil
		}
		freed := slots.freed[family]
		if freed == nil {
			freed = make(chan struct{})
			slots.freed[family] = freed
		}
		slots.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-freed:
		}
	}
}
