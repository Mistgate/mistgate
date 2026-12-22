//go:build !linux

package backup

// freeDiskBytes is only known on Linux, where the panel runs. A variable for the tests.
var freeDiskBytes = func(string) (int64, bool) { return 0, false }
