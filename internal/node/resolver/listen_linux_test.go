//go:build linux

package resolver

import "testing"

func TestListenFreebind(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	if err := listen(r, "198.51.100.77/24"); err != nil {
		t.Fatal(err)
	}
	r.Listen(nil, testPorts())
}
