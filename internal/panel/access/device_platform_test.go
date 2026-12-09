package access

import "testing"

// DeviceHint.Platform feeds the routing profile of Happ and INCY: iOS, iPadOS, tvOS and "no OS" are where the 50 MB tunnel limit applies,
// so none of them may come out as android, windows, macos or linux.
func TestDeviceHintPlatform(t *testing.T) {
	for os, want := range map[string]string{
		"iOS": "ios", "iPadOS": "ios", "iPhone OS": "ios", "iPad": "ios",
		"tvOS": "other", "AppleTV": "other", "visionOS": "other", "": "", "Plan9": "other",
		"Android": "android", "Windows": "windows", "macOS": "macos", "Linux": "linux", "Darwin": "macos", "Mac Catalyst": "macos",
	} {
		if got := NewDeviceHint("", os, "", "", "").Platform(); got != want {
			t.Errorf("X-Device-OS %q: platform %q, want %q", os, got, want)
		}
	}
}
