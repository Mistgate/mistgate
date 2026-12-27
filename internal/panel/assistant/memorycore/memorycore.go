//go:build !js

// Package memorycore carries the core of the assistant's memory: quipu_embed.wasm of the release of
// github.com/limeflash/quipu-embed that go.mod names, so that a build of the panel needs no Rust. The Cloudflare edition has no
// assistant and must not import this package (scripts/check-edge-sizes.sh).
//
// To take another release, change go.mod and put the file attached to that release here; do not build it: a core built on Windows
// works the same but has another checksum. Compare it with the checksum of the release and set the constants below.
package memorycore

import _ "embed"

const (
	// Version is the release of the file and of the Go wrapper in go.mod.
	Version = "0.2.0"
	// Commit is the quipu-embed commit of that release.
	Commit = "f8930c7e628a604bad5f4872372f7affe9de1c6f"
	// SHA256 is the checksum of the file, the one the release gives.
	SHA256 = "f47369a4d031736a0d09790f404d5441de5ac5941a36108e7e44c4f1df58f637"
)

// Wasm is the core, for quipuembed.Options. Read only.
//
//go:embed quipu_embed.wasm
var Wasm []byte
