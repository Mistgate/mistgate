package auth

import (
	"context"
	"testing"
	"time"
)

// A sign-in hashes with 19 MiB of argon2 memory, and the panel must not stay that much bigger afterwards (the idle target is
// 80 MB resident). What the panel controls is the request: debug.FreeOSMemory once hashing has been quiet for the delay, one
// request for a burst of hashes. What the runtime then hands back to the OS is the runtime's: the heap figures of a test process
// move with its collections and its scavenger and are not measured here.
func TestHashingAsksForTheMemoryBackOnceItIsQuiet(t *testing.T) {
	// Longer than any pause between two hashes of the burst below, or the burst would be two bursts.
	const delay = time.Second
	// What is hashed does not matter, only that the hash is fast against the delay: a hash that outlasts it (production cost
	// under -race on a loaded machine) would fire the timer in the middle of the burst.
	savedArgon := argon
	argon = argonParams{time: 1, memKiB: 8, threads: 1}
	t.Cleanup(func() { argon = savedArgon })
	released := make(chan time.Time, 8)
	release.mu.Lock()
	if release.timer != nil {
		release.timer.Stop() // a timer an earlier hash made is bound to the real release, never to this test's
	}
	release.timer, release.delay, release.free = nil, delay, func() { released <- time.Now() }
	release.mu.Unlock()
	t.Cleanup(func() {
		release.mu.Lock()
		if release.timer != nil {
			release.timer.Stop()
		}
		release.timer, release.delay, release.free = nil, 0, nil
		release.mu.Unlock()
	})
	hash := func() (began time.Time) {
		t.Helper()
		began = time.Now()
		if _, err := hashPassword(context.Background(), nil, "a password of sufficient length"); err != nil {
			t.Fatal(err)
		}
		return began
	}
	// The release comes once, no sooner than the delay after the last hash: that hash began before it asked.
	releasedOnce := func(last time.Time) {
		t.Helper()
		select {
		case at := <-released:
			if quiet := at.Sub(last); quiet < delay {
				t.Fatalf("the release came %v after the last hash began, before the delay of %v", quiet, delay)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no release after hashing")
		}
		select {
		case <-released:
			t.Fatal("one quiet spell released more than once")
		case <-time.After(delay):
		}
	}

	releasedOnce(hash())

	// A burst of hashes causes one release after the burst, not one per hash: each hash pushes the timer back.
	var last time.Time
	for range 3 {
		last = hash()
	}
	releasedOnce(last)
}
