# REALITY, patched for Mistgate

A copy of `github.com/xtls/reality` at commit **4bb46b2afd8b** (module version `v0.0.0-20261108101329-4bb46b2afd8b`, the one
`github.com/xtls/xray-core` v26.11.9 requires), used through a `replace` in Mistgate's `go.mod`. The code is under the
Mozilla Public License 2.0 (`LICENSE`, `LICENSE-Go` for the parts derived from Go's `crypto/tls`); every file keeps its upstream
header and nothing of upstream was removed. The patch is two pieces in `tls.go` (the key-share rule, the listener) and one new file, all small. The source of this
directory is public with the rest of Mistgate.

`internal/vendorcheck` keeps this copy honest: it fails when the version above differs from the one `go.mod` requires (so a bump
of `xray-core` cannot silently go on building this copy), and when any file here differs from the upstream module in the Go module
cache except `tls.go` (by exactly the hunks below), `mistgate_compat.go` and this file.

## What is patched

### 1. The key-share rule

Since 2026-11 (upstream commit 8cdf7bf9) `reality.Server` sends every ClientHello that does not carry an X25519MLKEM768 key share
before its optional X25519 share to the target site, as if it came from a stranger, and also turns away a hello with two such
shares or two X25519 shares. That excludes, by design of the library, the clients that never send the post-quantum share: every
sing-box (it strips the share), Mihomo without its post-quantum flag (and, with it, every fingerprint but `chrome`), Xray cores
older than 25.5.16 with `chrome` (older than 26.3.23 with `firefox` and `safari`), and any Xray with the `ios`, `edge` and `random`
fingerprints. Xray v26.3.27, the core Mistgate nodes ran before, accepted all of them. `reality.Config` has no field that turns
the check off.

The patch gives the rule of the library of Xray 26.3.27 (xtls/reality 9234c772, `tls.go` lines 214-228 there) back to every hello
the upstream rule turns away:

- the key share is **the first 32-byte X25519 share anywhere in the list**; if there is none, **the X25519 half of the first
  X25519MLKEM768 share of the right size** (1216 bytes). Everything else (GREASE, P-256, the Kyber draft share, shares of a wrong
  size, duplicates) is skipped. Nothing is turned away for its shape.
- a hello the upstream rule accepts is not touched: it takes the same share as the older rule would (the first X25519 share, else
  the post-quantum half), so the upstream path is unchanged for every client that works with upstream.
- the authentication that follows is unchanged: the share gives the auth key, the session id has to open (AEAD with the whole hello
  as additional data), the short id has to be one of the inbound's, the client version must be inside `MinClientVer` and
  `MaxClientVer` when they are set (Mistgate never sets them). `MaxTimeDiff` is 0 in Mistgate's config, so the client's clock is
  not checked. Whatever fails goes to the target, in both modes: an active prober sees no difference.

Files:

- `mistgate_compat.go` (new): `legacyPeerPub` (the older rule) and `SetRejectClassical(func(*Config) bool)`; also the listener's
  `acceptRetry` (below).
- `tls.go`, in `serverHandshake`'s hello loop:

  ```diff
  -			if peerPub2 == nil {
  -				break // reject outdated/strange Client Hello that doesn't have X25519MLKEM768 before optional X25519
  -			}
  +			if peerPub2 == nil {
  +				if peerPub = legacyPeerPub(config, hs.clientHello.keyShares); peerPub == nil { // Mistgate: the pre-2026-11 rule, mistgate_compat.go
  +					break // reject outdated/strange Client Hello that doesn't have X25519MLKEM768 before optional X25519
  +				}
  +			}
  ```

**The default is compatible.** Nothing has to set anything: with no policy installed the older rule applies, so a node cannot
come up strict by a missed `init`. `SetRejectClassical(f)` is the only switch, and it only turns the compatibility off: for a
config where `f(config)` is true the upstream rule stands. The strict mode ("post-quantum only" per profile, the plan's stage C4)
will be such a policy that consults the profile. `SetRejectClassical(nil)` returns to the default.

`minClientVer` is never set: upstream's JSON builder defaults it to the release (26.3.27), and every sing-box (it reports 1.8.1),
Mihomo (1.8.2) and older Xray would be turned away by it. Mistgate builds the protobuf config and leaves it empty;
`TestRealityConfigLeavesClientVersionsOpen` keeps it so.

### 2. The listener (`NewListener` in `tls.go`)

Upstream's accept loop ends with `l.err = err; close(l.conns)` while the goroutines that finish a handshake send on `l.conns`
under `defer func() { recover() }()`. When the inner listener fails (a node closes an inbound), a handshake that finishes
afterwards sends on a closed channel: a panic that the `recover` swallows in production, a data race (`closechan` against
`chansend`) that the race detector reports, and a finished connection that nobody ever closes. `Accept` also read `l.err` with
no synchronisation. The patch adds a `done` channel and never closes `conns`:

- the accept loop, when it ends, writes `l.err`, then `close(l.done)` (once: it returns right after);
- a finished handshake does `select { case l.conns <- c: case <-l.done: c.Close() }`;
- `Accept` is a `select` over `conns` and `done` and returns `l.err` after the close, so a caller (xray-core) sees the same error
  as before, every time it asks. `l.err` is read only after `done` is closed, which orders it after the write.

Upstream also ends the loop on any error of the inner `Accept`, a transient one too (the process is out of file descriptors). The
port stays open and nobody is accepted any more: `net/http` under XHTTP (gRPC with REALITY uses this listener too) takes the stored error for a transient one and asks for
ever, and the engine goes on saying that the inbound runs. RAW (TCP) with REALITY does not use this listener. The patch keeps the loop:

- a transient error (`net.Error` with `Temporary()`: EMFILE, ENFILE) is waited out for 5 ms, doubled for each one in a row up to
  1 s, as `net/http` does, and the loop accepts again; a connection taken resets the pause;
- `net.ErrClosed` and any other error end the listener as before;
- `Close` ends a pause at once and does not wait for the loop; `Accept` then returns `net.ErrClosed`.

The rule is `acceptRetry` in `mistgate_compat.go`. Nothing else changes. It is three small edits in `tls.go` (the `done` and
`retry` fields, `Accept`, the accept loop in `NewListener`); the
upstream text of each is in `internal/vendorcheck/reality_test.go` (`tlsHunks`), which fails if any of them is missing or
occurs twice, or if `tls.go` differs from upstream anywhere else.

## Tests

- `internal/node/vless/realitycompat_test.go`: `TestRealityKeyShareRuleAgainst2603` feeds nineteen shapes of key_share list to the
  library's `Server` (read through its `Show` output: whether an auth key was derived and its first 16 bytes) and compares with
  the 26.3.27 rule copied into the test, with the compatibility on (default) and off (upstream's behaviour, also copied).
- `internal/node/vless/realitylistener_test.go`, `TestRealityListenerCloseWhileHandshakesFinish`: finished handshakes of real
  REALITY clients wait to be accepted while the inner listener is closed; the test wants every undelivered connection closed,
  `Accept` to return the listener's error on every call, and no goroutine of the listener left. On upstream's `NewListener` it
  fails under `-race` (`closechan` against `chansend`) and hangs on the unclosed connections.
- The same file, `TestRealityListenerOutlivesTransientAcceptErrors` (a real client gets through after errors in a row),
  `TestRealityListenerPauses` (their pauses), `TestRealityListenerCloseEndsAPause` and `TestRealityListenerEndsOnAPermanentError`.
- `TestRealityHelloKexPerKey` and `scripts/e2e/m3.sh` (`m3_vless_oldclients` and the steps after it) run real clients of older
  releases against a node.

## To move to a new upstream version

1. Copy the module that `go mod download -json github.com/xtls/reality@<version>` names (the version `xray-core`'s `go.mod`
   requires) over this directory, keeping `mistgate_compat.go` and this file.
2. Apply the hunks to `tls.go` again (search for `ensure order` for the key-share rule, `REALITY] SECTION: listener` for the
   listener; if upstream changed either, read the new text and decide what the patch has to give back; `tlsHunks` in
   `internal/vendorcheck/reality_test.go` takes the new upstream text). Update the version above and in `go.mod`'s `require`.
3. `go mod tidy`, `go build ./...`, `go test -p 1 ./internal/node/vless/ ./internal/vendorcheck/`, then the old-client matrix of
   the m3 e2e.
4. Check `LICENSE`/`LICENSE-Go` and the licences of the library's new dependencies (no GPL in the node binary).

## Published fork

The same tree is published as branch `mistgate` of `github.com/Mistgate/REALITY` (the repository root), one commit on top of the upstream
version named above, for anyone who wants the patch without Mistgate. Mistgate itself builds from this directory, not from the
fork. When this copy moves to a new upstream version or its patch changes, push the same tree to that branch in the same change.
