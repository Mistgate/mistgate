//go:build linux || darwin

package relayfwd

import "syscall"

// msgTrunc is the flag a read reports for a datagram that did not fit its buffer.
const msgTrunc = syscall.MSG_TRUNC
