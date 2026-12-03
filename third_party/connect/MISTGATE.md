# Connect, patched for Mistgate

A copy of `connectrpc.com/connect` **v1.21.1** (Apache-2.0, `LICENSE`), used through a `replace` in Mistgate's `go.mod`: the
root package and the one internal package it needs (`internal/gen/connectext/grpc/status/v1`), no tests, no `cmd`, no
test data. Every file is upstream byte for byte except `handler.go` and `connect.go`, which carry a "Modified by Mistgate"
line under the licence header. `internal/vendorcheck` keeps that honest.

## Why

`connect.NewUnaryHandler[Req, Res]` is generic over the message structs, and Go stencils a generic function once per GC shape,
which for a struct is the struct itself: upstream compiled the whole handler (the request receive with its second-message
check, the interceptor wrapping, the header merging, the send) again for every pair of request and response messages.
In `js/wasm` that is about 15 KB of code per procedure, plus its type data. The admin Worker serves 207 distinct pairs and
carried 3.5 MB of it (4% of the Worker); the Provisioner Worker 0.9 MB. The patch brought the admin Worker down by 2.0 MB and the
Provisioner by about 0.6 MB (`scripts/check-edge-sizes.sh`); nothing else changes: not the wire, not the errors, not the order in which
interceptors, the initializer and the codec run.

## What is patched

- `handler.go`: `NewUnaryHandler` keeps only what has to know `Req` and `Res` (the context check and the type assertion on the request, the call of the
  procedure with its nil checks, and two small constructors) and hands everything else to the new `newUnaryHandler`, which is
  the old body with the typed parts passed in as functions and is compiled once.
- `connect.go`: `receiveUnaryMessage` takes a constructor of the message (`func() any`) instead of a type parameter, with
  `newMessage[T]`, `newRequestOf[T]` and `requestParts` beside it; `receiveUnaryRequest` and `receiveUnaryResponse` stay as thin
  generic wrappers (the server-streaming handler and the clients use them), and `receiveUnaryRequestParts` is the untyped core
  of the first.

Interceptors still see a `*connect.Request[Req]` and a `*connect.Response[Res]`: only where the request is allocated and
unpacked moved.

## Checking the patch

Upstream's own tests pass against the patched files: copy the upstream module from the Go module cache next to a scratch
directory, overwrite `handler.go` and `connect.go` with ours, and run `go test . ./internal/...` there (20 seconds).

## To move to a new upstream version

Copy the root `*.go` files (not the tests) and the `status.pb.go` named above from the new module in the Go module cache over
this directory, apply the two patches again (they are the functions named above), update the version here and in `go.mod`'s
`require`, run the upstream tests as above, `go test ./internal/vendorcheck/` and `scripts/check-edge-sizes.sh`.
