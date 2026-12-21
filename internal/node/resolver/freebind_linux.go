//go:build linux

package resolver

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

func freebind(_, _ string, c syscall.RawConn) error {
	var sockErr error
	err := c.Control(func(fd uintptr) { sockErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_FREEBIND, 1) })
	return errors.Join(err, sockErr)
}
