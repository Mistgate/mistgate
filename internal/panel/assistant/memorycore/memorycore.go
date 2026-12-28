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
	Version = "0.4.0"
	// Commit is the quipu-embed commit of that release.
	Commit = "275ef96d6f4601a37f6eecfee8b144bb978996d0"
	// SHA256 is the checksum of the file, the one the release gives.
	SHA256 = "ac52d34c644dd08abb686e51918d7b4cd2ddf810897f18f58a9b32a637364412"
)

// Wasm is the core, for quipuembed.Options. Read only.
//
//go:embed quipu_embed.wasm
var Wasm []byte
