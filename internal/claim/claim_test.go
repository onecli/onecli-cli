package claim

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTakeLetsOneRunHoldTheClaim(t *testing.T) {
	t.Parallel()
	// The folder is made with the claim.
	path := filepath.Join(t.TempDir(), "state", "job.lock")
	now := time.Now()
	if !Take(path, now, time.Minute) {
		t.Fatal("the first run did not take a free claim")
	}
	if Take(path, now, time.Minute) {
		t.Fatal("a second run took a claim that is held")
	}
	Release(path)
	if !Take(path, now, time.Minute) {
		t.Fatal("a claim given back could not be taken")
	}

	// A claim whose job died lapses.
	old := now.Add(-time.Minute - time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if !Take(path, now, time.Minute) {
		t.Fatal("a lapsed claim was not taken over")
	}
}

func TestManyRunsAtOnceTakeOneClaim(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "job.lock")
	var took atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if Take(path, time.Now(), time.Minute) {
				took.Add(1)
			}
		})
	}
	wg.Wait()
	if n := took.Load(); n != 1 {
		t.Fatalf("%d runs took the claim, want 1", n)
	}
}

func TestTakeInAFolderThatCannotBeMade(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if Take(filepath.Join(file, "job.lock"), time.Now(), time.Minute) {
		t.Fatal("took a claim where no file can be made")
	}
}
