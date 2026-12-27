package routergate

import (
	"bytes"
	"crypto/rand"
	"io"
	"net/http"
	"testing"
	"time"
)

// The router answers with much and ends while the browser still sends; the browser reads slowly. Nothing of the answer is lost.
func TestTailOfABigAnswer(t *testing.T) {
	answer := make([]byte, 8<<20)
	_, _ = rand.Read(answer)
	for what, slow := range map[string]time.Duration{"a fast browser": 0, "a slow browser": 500 * time.Millisecond} {
		t.Run(what, func(t *testing.T) {
			r := newRig(t, nil)
			r.router(r1, tok1, raw(func(w http.ResponseWriter, _ *http.Request) { w.Write(answer) }))
			c, _ := r.hello(r1)
			go func() {
				b := make([]byte, 16<<10)
				for {
					if _, err := c.Write(b); err != nil {
						return
					}
				}
			}()
			time.Sleep(slow)
			var got bytes.Buffer
			buf := make([]byte, 64<<10)
			for {
				n, err := c.Read(buf)
				got.Write(buf[:n])
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("after %d of %d bytes: %v", got.Len(), len(answer), err)
				}
				if slow != 0 {
					time.Sleep(2 * time.Millisecond)
				}
			}
			if !bytes.Equal(got.Bytes(), answer) {
				t.Fatalf("got %d of %d bytes", got.Len(), len(answer))
			}
		})
	}
}

// Each small write arrives by itself, before the next one is made.
func TestSmallWritesAreNotHeld(t *testing.T) {
	r := newRig(t, nil)
	r.router(r1, tok1, page(t, r1))
	c, _ := r.browser(r1)
	start := time.Now()
	for range 200 {
		echo(t, c, 1)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("200 single bytes there and back took %v", d)
	} else {
		t.Log("200 round trips:", d)
	}
}
