//go:build !js

// Package memorycore carries the core of the assistant's memory: quipu_embed.wasm, built once from the commit of
// github.com/limeflash/quipu-embed that go.mod names, so that a release build needs no Rust. The Cloudflare edition has no
// assistant and must not import this package (scripts/check-edge-sizes.sh).
//
// To take another commit, change go.mod and rebuild the file from a checkout of that commit, with the Rust of its
// rust-toolchain.toml. The remap replaces the folder of the local toolchain, which otherwise ends up in the file:
//
//	sysroot=$(rustc --print sysroot); hash=$(rustc -vV | sed -n 's/^commit-hash: //p')
//	RUSTFLAGS="--remap-path-prefix=$sysroot/lib/rustlib/src/rust=/rustc/$hash" \
//	  cargo build --release --locked --target wasm32-unknown-unknown
//
// On Windows write that prefix with backslashes. RUSTFLAGS splits at spaces, so the toolchain's path must have none. Then copy
// target/wasm32-unknown-unknown/release/quipu_embed.wasm here and set Commit and SHA256 below.
package memorycore

import _ "embed"

const (
	// Commit is the quipu-embed commit the file is built from; the Go wrapper in go.mod is of the same one.
	Commit = "21e09cd118fba96cb7cbabd96a78b8b67f9413bf"
	// SHA256 is the checksum of the file.
	SHA256 = "256d9c60a830419dbe5b66f6748ea98e57b2da2e152d3d0a001c677433ae1e65"
)

// Wasm is the core, for quipuembed.Options. Read only.
//
//go:embed quipu_embed.wasm
var Wasm []byte
