//go:build !js

// Package memorycore carries the core of the assistant's memory: quipu_embed.wasm of the release of
// github.com/limeflash/quipu-embed that go.mod names, so that a build of the panel needs no Rust. The Cloudflare edition has no
// assistant and must not import this package (scripts/check-edge-sizes.sh).
//
// To take another release, change go.mod and put the file attached to that release here; do not build it: a core built on Windows
// works the same but has another checksum. Compare it with the checksum of the release and set the constants below. The file
// that was here goes to testdata/previous.wasm: a test hands records over between the two, there and back.
package memorycore

import _ "embed"

const (
	// Version is the release of the file and of the Go wrapper in go.mod.
	Version = "0.3.0"
	// Commit is the quipu-embed commit of that release.
	Commit = "abc65b90242f515e12aa5de027a2a6c0b5788f83"
	// SHA256 is the checksum of the file, the one the release gives.
	SHA256 = "09bf253b580698946536942224fb3b17187f79341ec9b82bbb0ba28b821467b1"
)

// Wasm is the core, for quipuembed.Options. Read only.
//
//go:embed quipu_embed.wasm
var Wasm []byte
