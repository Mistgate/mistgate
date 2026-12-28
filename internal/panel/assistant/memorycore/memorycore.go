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
	Version = "0.3.1"
	// Commit is the quipu-embed commit of that release.
	Commit = "3f92fccfbfeebd93cb6948b2e5cbbf1db7bc816f"
	// SHA256 is the checksum of the file, the one the release gives.
	SHA256 = "512273417ea1afecbb442b77b4339a54dfbb83a7f316ec243f67fcd11daba345"
)

// Wasm is the core, for quipuembed.Options. Read only.
//
//go:embed quipu_embed.wasm
var Wasm []byte
