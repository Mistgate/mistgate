//go:build !linux && !darwin

package relayfwd

// msgTrunc: other systems report a datagram that did not fit as an error of the read, which drops it too.
const msgTrunc = 0
