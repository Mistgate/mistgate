//go:build wasm
// +build wasm

package regexp2

import (
	"testing"
	"time"
)

func TestDeadlineWithoutAnotherGoroutine(t *testing.T) {
	deadline := makeDeadline(5 * time.Millisecond)
	// The matcher must observe expiry even when nothing yields to the scheduler.
	end := time.Now().Add(100 * time.Millisecond)
	for !deadline.reached() {
		if time.Now().After(end) {
			t.Fatal("the deadline did not expire on the matching goroutine")
		}
	}
}
