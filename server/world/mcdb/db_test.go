package mcdb

import (
	"sync"
	"testing"
)

// TestSaveSharedSettings covers the dimensions of a server, which save the
// same Settings to the same DB while others change them.
func TestSaveSharedSettings(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	set := db.Settings()

	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			for range 100 {
				set.Lock()
				set.Time++
				set.Unlock()
				db.SaveSettings(set)
			}
		})
	}
	wg.Wait()
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	if db.ldat.Time != set.Time {
		t.Fatalf("saved time = %v, want %v", db.ldat.Time, set.Time)
	}
}
