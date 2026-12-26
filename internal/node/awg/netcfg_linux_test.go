//go:build linux

package awg

import (
	"errors"
	"net"
	"os"
	"testing"

	"github.com/vishvananda/netlink"
)

func TestLinkResultUp(t *testing.T) {
	for _, tt := range []struct {
		name  string
		flags net.Flags
		err   error
		want  bool
	}{
		{"up", net.FlagUp, nil, true},
		{"down", 0, nil, false},
		{"missing", 0, netlink.LinkNotFoundError{}, false},
		{"unknown", 0, errors.New("permission denied"), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := linkResultUp(tt.flags, tt.err); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPortListeningFiles(t *testing.T) {
	for _, tt := range []struct {
		name string
		data map[string]string
		errs map[string]error
		want bool
	}{
		{"found", map[string]string{"4": "header\n  0: 00000000:1234\n"}, nil, true},
		{"empty and missing", map[string]string{"4": "header\n"}, nil, false},
		{"neither exists", nil, nil, true},
		{"read error", map[string]string{"4": "header\n"}, map[string]error{"6": os.ErrPermission}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			read := func(path string) ([]byte, error) {
				if err := tt.errs[path]; err != nil {
					return nil, err
				}
				if data, ok := tt.data[path]; ok {
					return []byte(data), nil
				}
				return nil, os.ErrNotExist
			}
			if got := portListeningFiles(0x1234, read, []string{"4", "6"}); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
