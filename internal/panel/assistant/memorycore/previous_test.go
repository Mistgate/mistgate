//go:build !js

package memorycore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	quipuembed "github.com/limeflash/quipu-embed/go"
	"github.com/limeflash/quipu-embed/go/embedtest"
)

// testdata/previous.wasm is the core of the release before this one. The database outlives both: a panel that is updated gives the new
// core the records of the old one, and a panel that is rolled back the other way round.
func TestTheRecordsPassBetweenThisCoreAndThePreviousOne(t *testing.T) {
	previous, err := os.ReadFile("testdata/previous.wasm")
	if err != nil {
		t.Fatal(err)
	}
	if string(previous) == string(Wasm) {
		t.Fatal("previous.wasm is the core of this release")
	}
	for name, c := range map[string][2][]byte{"update": {previous, Wasm}, "rollback": {Wasm, previous}} {
		t.Run(name, func(t *testing.T) {
			if err := handOver(t, c[0], c[1]); err != nil {
				t.Error(err)
			}
		})
	}
}

// The check itself: a core that reads the record otherwise is caught.
func TestAHandOverThatLosesSomethingIsSeen(t *testing.T) {
	// the same length, so the file stays valid: the core then knows a field of the note under another name
	broken := []byte(strings.Replace(string(Wasm), "textgrouppersonsourcefrom", "textgrouppersonsourcefrop", 1))
	if string(broken) == string(Wasm) {
		t.Fatal("the core has no such names any more: choose others")
	}
	err := handOver(t, Wasm, broken)
	if err == nil {
		t.Fatal("a core that does not know where a note came from passed")
	}
	t.Log(err)
}

// handOver lets one core write a record with everything a record holds, and says what goes wrong when the other one goes on with it.
func handOver(t *testing.T, writer, reader []byte) error {
	t.Helper()
	ctx := t.Context()
	store := embedtest.NewStore()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	open := func(wasm []byte) (*quipuembed.Memory, *quipuembed.UserMemory) {
		memory, err := quipuembed.New(quipuembed.Options{Wasm: wasm, Store: store, Now: func() time.Time { return now },
			Model:  embedtest.NewModel(embedtest.Reply{Text: `{"said":["nl1 is the test node"],"changes":[{"do":"add","text":"nl1 is the test node","quote":"nl1 is the test node"}]}`}).Ask,
			Limits: quipuembed.Limits{Learn: time.Minute, Recall: time.Minute}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = memory.Close() })
		alice, err := memory.ForUser("alice")
		if err != nil {
			t.Fatal(err)
		}
		return memory, alice
	}
	_, before := open(writer)
	memory, after := open(reader)

	// a note with an old date, one from a conversation, one by hand and corrected, one deleted a moment ago
	_, err := before.Notes.Import(ctx, []quipuembed.ImportNote{{Text: "answer briefly", Created: now.AddDate(0, -2, 0)}}, quipuembed.ImportOptions{})
	if quipuembed.CodeOf(err) == quipuembed.CodeUnsupported { // a core from before 0.3.0
		_, err = before.Notes.Add(ctx, "answer briefly", quipuembed.AddOptions{NoModel: true})
	}
	if err != nil {
		return fmt.Errorf("import: %w", err)
	}
	if got := before.Learn(ctx, quipuembed.LearnInput{Message: "Remember: nl1 is the test node.", From: "conversation"}); got.Err != nil || len(got.Changes) != 1 {
		return fmt.Errorf("learn: %+v", got)
	}
	added, err := before.Notes.Add(ctx, "de1 is slow", quipuembed.AddOptions{NoModel: true})
	if err != nil {
		return fmt.Errorf("add: %w", err)
	}
	if _, err := before.Notes.Edit(ctx, added[0].ID, "de1 is fast now", ""); err != nil {
		return fmt.Errorf("edit: %w", err)
	}
	gone, err := before.Notes.Add(ctx, "fi1 is for guests", quipuembed.AddOptions{NoModel: true})
	if err != nil {
		return fmt.Errorf("add: %w", err)
	}
	if gone, err = before.Notes.Remove(ctx, gone[0].ID); err != nil {
		return fmt.Errorf("remove: %w", err)
	}

	same := func(when string) error {
		var records [2]any
		for i, user := range []*quipuembed.UserMemory{before, after} {
			raw, err := user.Notes.Export(ctx)
			if err != nil {
				return fmt.Errorf("%s, core %d of 2 does not read the record: %w", when, i+1, err)
			}
			if err := json.Unmarshal(raw, &records[i]); err != nil {
				return fmt.Errorf("%s: %w", when, err)
			}
		}
		if !reflect.DeepEqual(records[0], records[1]) {
			return fmt.Errorf("%s the cores read the record differently:\n%v\n%v", when, records[0], records[1])
		}
		return nil
	}
	if err := same("as it was written"); err != nil {
		return err
	}
	if got := after.Recall(ctx, "what is nl1?"); got.Err != nil || !strings.Contains(got.Block, "nl1 is the test node") {
		return fmt.Errorf("recall: %+v", got)
	}
	if got, err := after.Undo(ctx, []int64{gone[0].N}); err != nil || len(got.Undone) != 1 {
		return fmt.Errorf("undo of what the other core removed: %+v, %v", got, err)
	}
	if err := same("after the undo"); err != nil {
		return err
	}
	// two days later the record is cleaned, that is written anew
	now = now.AddDate(0, 0, 2)
	if got, err := memory.Purge(ctx, 0); err != nil || got.Cleaned != 1 {
		return fmt.Errorf("purge: %+v, %v", got, err)
	}
	if err := same("after the cleaning"); err != nil {
		return err
	}
	notes, err := before.Notes.List(ctx)
	if err != nil {
		return err
	}
	var texts []string
	for _, n := range notes {
		texts = append(texts, n.Text)
	}
	if want := []string{"answer briefly", "nl1 is the test node", "de1 is fast now", "fi1 is for guests"}; !reflect.DeepEqual(texts, want) {
		return errors.New("the notes at the end are " + strings.Join(texts, ", "))
	}
	return nil
}
