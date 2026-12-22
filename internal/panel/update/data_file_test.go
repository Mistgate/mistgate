package update

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"connectrpc.com/connect"
)

// A data file (the ad block list) is served without a signed bundle, resumes like a bundle file, and a download that has
// started keeps its bytes when the file is replaced.
func TestServeDataFile(t *testing.T) {
	e := newEnv(t)
	const name = BlocklistFile
	var none chunkSink
	if err := e.s.Serve(e.ctx, "nod_a", name, 0, none.send); connectCode(err) != connect.CodeFailedPrecondition {
		t.Fatalf("before it is set: %v", err)
	}
	first, second := randBytes(600<<10), randBytes(10)
	digest := func(b []byte) string {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}
	if got := e.s.DataFileSHA256(name); got != "" {
		t.Fatalf("a digest of a file that is not there: %q", got)
	}
	e.s.SetDataFile(name, first)
	if got := e.s.DataFileSHA256(name); got != digest(first) {
		t.Fatalf("digest = %q", got)
	}

	var got chunkSink
	if err := e.s.ServeWithWriteDeadline(e.ctx, "nod_a", name, 0, nil, func(chunk []byte, total uint64) error {
		if len(got.chunks) == 0 {
			e.s.SetDataFile(name, second)
		}
		return got.send(chunk, total)
	}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.bytes(), first) || len(got.chunks) != 3 || got.totals[2] != uint64(len(first)) {
		t.Fatalf("%d bytes in %d chunks", len(got.bytes()), len(got.chunks))
	}

	if got := e.s.DataFileSHA256(name); got != digest(second) {
		t.Fatalf("digest of the new file = %q", got)
	}
	var rest, end chunkSink
	if err := e.s.Serve(e.ctx, "nod_a", name, 4, rest.send); err != nil || !bytes.Equal(rest.bytes(), second[4:]) || rest.totals[0] != 10 {
		t.Fatalf("resume: %v %v", err, rest.totals)
	}
	if err := e.s.Serve(e.ctx, "nod_a", name, 10, end.send); err != nil || len(end.chunks) != 1 || len(end.chunks[0]) != 0 {
		t.Fatalf("offset at the end: %v", err)
	}
	if err := e.s.Serve(e.ctx, "nod_a", name, 11, none.send); connectCode(err) != connect.CodeNotFound {
		t.Fatalf("past the end: %v", err)
	}

	// The bundle files are served as before, and the data file is no part of the bundle.
	binary := randBytes(1000)
	e.bundle("1.0", 10, map[string][]byte{"mistgate-node-linux-amd64": binary})
	var agent, list chunkSink
	if err := e.s.Serve(e.ctx, "nod_a", "mistgate-node-linux-amd64", 0, agent.send); err != nil || !bytes.Equal(agent.bytes(), binary) {
		t.Fatalf("the agent binary: %v, %d bytes", err, len(agent.bytes()))
	}
	if err := e.s.Serve(e.ctx, "nod_a", name, 0, list.send); err != nil || !bytes.Equal(list.bytes(), second) {
		t.Fatalf("the data file next to a bundle: %v", err)
	}
	if err := e.s.Serve(e.ctx, "nod_a", "mistgate-node-linux-riscv", 0, none.send); connectCode(err) != connect.CodeNotFound {
		t.Fatalf("an unknown name: %v", err)
	}
	for _, f := range e.s.current().view.Files {
		if f.Name == name {
			t.Fatal("the data file shows up in the bundle")
		}
	}
	assertServeSlotsZero(t, e.s)
}
