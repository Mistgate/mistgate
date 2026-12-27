//go:build !js

package memorycore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	quipuembed "github.com/limeflash/quipu-embed/go"
	"github.com/limeflash/quipu-embed/go/embedtest"
	"golang.org/x/mod/modfile"
)

func TestTheFileIsTheOneOfTheCommit(t *testing.T) {
	sum := sha256.Sum256(Wasm)
	if got := hex.EncodeToString(sum[:]); got != SHA256 {
		t.Errorf("quipu_embed.wasm has the checksum %s, SHA256 says %s", got, SHA256)
	}
	// a rebuild without the remap of the package comment puts the builder's home folder, their name with it, into the file
	for _, folder := range []string{".rustup", ".cargo", "toolchains", `:\Users\`, "/home/", "/Users/"} {
		if bytes.Contains(Wasm, []byte(folder)) {
			t.Errorf("quipu_embed.wasm holds a path of the computer it was built on (%q)", folder)
		}
	}
}

// The wrapper and the core speak a private protocol: they must be of one commit.
func TestTheWrapperIsOfTheSameCommit(t *testing.T) {
	raw, err := os.ReadFile("../../../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	mod, err := modfile.Parse("go.mod", raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range mod.Replace {
		if r.Old.Path == "github.com/limeflash/quipu-embed/go" {
			t.Errorf("go.mod replaces the wrapper: the commit cannot be compared")
		}
	}
	for _, r := range mod.Require {
		if r.Mod.Path == "github.com/limeflash/quipu-embed/go" {
			if !strings.HasSuffix(r.Mod.Version, "-"+Commit[:12]) {
				t.Errorf("go.mod has the wrapper %s, the core is of %s", r.Mod.Version, Commit)
			}
			return
		}
	}
	t.Fatal("go.mod has no quipu-embed wrapper")
}

// The file loads in the wrapper and does its work: one message is learned, recalled for its person only and undone.
func TestTheCoreWorks(t *testing.T) {
	model := embedtest.NewModel(embedtest.Reply{Text: `{"said":["nl1 is the test node"],"changes":[{"do":"add","text":"nl1 is the test node","quote":"nl1 is the test node"}]}`})
	memory, err := quipuembed.New(quipuembed.Options{Wasm: Wasm, Store: embedtest.NewStore(), Model: model.Ask,
		// the first call compiles the core; a slow runner must not turn that into a failure
		Limits: quipuembed.Limits{Learn: time.Minute, Recall: time.Minute}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := memory.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := t.Context()
	alice, err := memory.ForUser("alice")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := memory.ForUser("bob")
	if err != nil {
		t.Fatal(err)
	}

	learned := alice.Learn(ctx, quipuembed.LearnInput{Message: "Remember: nl1 is the test node.", From: "conversation"})
	if learned.Err != nil || len(learned.Changes) != 1 || learned.Asked != quipuembed.AskedRemember {
		t.Fatalf("learn = %+v", learned)
	}
	if got := alice.Recall(ctx, "what is nl1?"); got.Err != nil || !strings.Contains(got.Block, "nl1 is the test node") {
		t.Errorf("recall = %+v", got)
	}
	if got := bob.Recall(ctx, "what is nl1?"); got.Err != nil || got.Block != "" {
		t.Errorf("another person's recall = %+v", got)
	}
	if undone, err := alice.Undo(ctx, []int64{learned.Changes[0].N}); err != nil || len(undone.Undone) != 1 {
		t.Errorf("undo = %+v, %v", undone, err)
	}
	if got := alice.Recall(ctx, "what is nl1?"); got.Err != nil || got.Block != "" {
		t.Errorf("recall after the undo = %+v", got)
	}
}
