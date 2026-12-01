//go:build windows

package dnstunnel

import (
	"errors"
	"syscall"
)

// wsaeAddrInUse is the Winsock error of a port that is taken: syscall.EADDRINUSE is a placeholder on Windows.
const wsaeAddrInUse = 10048

func addrInUse(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == wsaeAddrInUse
}
