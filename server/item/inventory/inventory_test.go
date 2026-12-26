package inventory

import (
	"sync"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/item"
)

// TestSlotFuncDuringSetItem covers replacing the SlotFunc while slots change.
func TestSlotFuncDuringSetItem(t *testing.T) {
	inv := New(1, nil)
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 1000 {
			_ = inv.SetItem(0, item.Stack{})
		}
	})
	for range 1000 {
		inv.SlotFunc(func(int, item.Stack, item.Stack) {})
	}
	wg.Wait()
}

// TestMergeWithConcurrentWriters covers merging in opposite orders, and with
// itself, while writers wait for the locks.
func TestMergeWithConcurrentWriters(t *testing.T) {
	a, b := New(1, nil), New(1, nil)
	var wg sync.WaitGroup
	for _, f := range []func(){
		func() { a.Merge(b, nil) },
		func() { b.Merge(a, nil) },
		func() { a.Merge(a, nil) },
		func() { _ = a.SetItem(0, item.Stack{}) },
		func() { _ = b.SetItem(0, item.Stack{}) },
	} {
		wg.Go(func() {
			for range 20000 {
				f()
			}
		})
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Merge deadlocked")
	}
}
