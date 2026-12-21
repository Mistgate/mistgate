//go:build !linux

package resolver

import "syscall"

var freebind func(string, string, syscall.RawConn) error
