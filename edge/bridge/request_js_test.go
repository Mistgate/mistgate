//go:build js && wasm

package bridge

import (
	"io"
	"syscall/js"
	"testing"
)

// A POST without a body has an empty one for the handlers, as on a server.
func TestRequestFromJSWithoutABody(t *testing.T) {
	r, err := requestFromJS(js.ValueOf(map[string]any{"method": "POST", "url": "https://example.com/x", "headers": []any{}, "body": nil}))
	if err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(r.Body); err != nil || len(b) != 0 {
		t.Fatalf("%q, %v", b, err)
	}
}
