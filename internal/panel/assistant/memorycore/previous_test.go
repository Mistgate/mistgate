//go:build !js

package memorycore

import (
	"bytes"
	"encoding/json"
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
	if bytes.Equal(previous, Wasm) {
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

// The check itself catches a core that knows one field of the record under another name. It is one example, not every way to differ.
func TestAHandOverThatLosesSomethingIsSeen(t *testing.T) {
	// the same length, so the file stays valid: the core then knows a field of the note under another name
	broken := bytes.Replace(Wasm, []byte("textgrouppersonsourcefrom"), []byte("textgrouppersonsourcefrop"), 1)
	if bytes.Equal(broken, Wasm) {
		t.Fatal("the core has no such names any more: choose others")
	}
	if err := handOver(t, Wasm, broken); err == nil {
		t.Error("a core that does not know where a note came from passed")
	}
}

// handOver lets one core write a record and the other one go on with it. At every step both must read it alike, and as it is when the
// first core does everything itself.
func handOver(t *testing.T, writer, reader []byte) error {
	t.Helper()
	want, err := records(t, writer, writer)
	if err != nil {
		t.Fatal(err)
	}
	got, err := records(t, writer, reader)
	if err != nil {
		return err
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			return fmt.Errorf("%s:\n%v\nwant\n%v", want[i].when, got[i], want[i])
		}
	}
	return nil
}

// recordAt is the whole record at a step, as each of the two cores gives it.
type recordAt struct {
	when        string
	first, then any
}

// records writes a record with the first core, goes on with the second and gives what the record was after each step.
func records(t *testing.T, writer, reader []byte) ([]recordAt, error) {
	t.Helper()
	ctx := t.Context()
	store := embedtest.NewStore()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	open := func(wasm []byte, replies ...embedtest.Reply) (*quipuembed.Memory, *quipuembed.UserMemory) {
		memory, err := quipuembed.New(quipuembed.Options{Wasm: wasm, Store: store, Now: func() time.Time { return now },
			Rules:  quipuembed.Rules{Groups: []quipuembed.Group{{ID: "fleet", About: "nodes"}, {ID: "habits", About: "habits"}}, Fallback: "habits"},
			Model:  embedtest.NewModel(replies...).Ask,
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
	fi1 := embedtest.Reply{Text: `{"said":["fi1 is old"],"changes":[{"do":"add","text":"fi1 is old","group":"fleet","quote":"fi1 is old"}]}`}
	_, first := open(writer,
		embedtest.Reply{Text: `{"said":["nl1 is the test node"],"changes":[{"do":"add","text":"nl1 is the test node","group":"fleet","person":"bob","quote":"nl1 is the test node"}]}`},
		embedtest.Reply{Text: `{"said":["nl1 is for guests now"],"changes":[{"do":"replace","id":1,"text":"nl1 is for guests","group":"fleet","person":"bob","quote":"nl1 is for guests now"}]}`},
		fi1)
	memory, then := open(reader, fi1)

	// a note of the model, replaced by it in another conversation, deleted at the end; one with an old date; one by hand and corrected; one of
	// the model, deleted
	people := []quipuembed.Person{{ID: "bob", Name: "Bob"}}
	var replaced int64
	for _, in := range []quipuembed.LearnInput{{Message: "Remember: nl1 is the test node.", From: "one", People: people}, {Message: "nl1 is for guests now.", From: "two", People: people}} {
		now = now.Add(time.Minute)
		if got := first.Learn(ctx, in); got.Err != nil || len(got.Changes) != 1 {
			return nil, fmt.Errorf("learn: %+v", got)
		} else {
			replaced = got.Changes[0].N // of the last one
		}
	}
	notes, err := first.Notes.List(ctx)
	if err != nil || len(notes) != 1 {
		return nil, fmt.Errorf("list: %v, %v", notes, err)
	}
	for i, v := 0, reflect.ValueOf(notes[0]); i < v.NumField(); i++ {
		if v.Field(i).IsZero() {
			t.Fatalf("the note has no %s: its loss would not be seen", v.Type().Field(i).Name)
		}
	}
	_, err = first.Notes.Import(ctx, []quipuembed.ImportNote{{Text: "answer briefly", Created: now.AddDate(0, -2, 0)}}, quipuembed.ImportOptions{})
	if quipuembed.CodeOf(err) == quipuembed.CodeUnsupported { // a core from before 0.3.0
		_, err = first.Notes.Add(ctx, "answer briefly", quipuembed.AddOptions{NoModel: true})
	}
	if err != nil {
		return nil, fmt.Errorf("import: %w", err)
	}
	added, err := first.Notes.Add(ctx, "de1 is slow", quipuembed.AddOptions{NoModel: true})
	if err != nil {
		return nil, fmt.Errorf("add: %w", err)
	}
	if _, err := first.Notes.Edit(ctx, added[0].ID, "de1 is fast now", ""); err != nil {
		return nil, fmt.Errorf("edit: %w", err)
	}
	forgotten := first.Learn(ctx, quipuembed.LearnInput{Message: "By the way, fi1 is old.", From: "two"})
	if forgotten.Err != nil || len(forgotten.Changes) != 1 {
		return nil, fmt.Errorf("learn: %+v", forgotten)
	}
	if _, err := first.Notes.Remove(ctx, forgotten.Changes[0].ID); err != nil {
		return nil, fmt.Errorf("remove: %w", err)
	}
	gone, err := first.Notes.Remove(ctx, notes[0].ID)
	if err != nil {
		return nil, fmt.Errorf("remove: %w", err)
	}

	var out []recordAt
	var begun float64
	for _, step := range []struct {
		when string
		do   func() error
	}{
		{"as it was written", func() error { return nil }},
		{"after the undo of what the first core removed", func() error {
			if got, err := then.Undo(ctx, []int64{gone[0].N}); err != nil || len(got.Undone) != 1 {
				return fmt.Errorf("%+v, %v", got, err)
			}
			return nil
		}},
		{"after the undo of what the first core replaced", func() error {
			if got, err := then.Undo(ctx, []int64{replaced}); err != nil || len(got.Undone) != 1 || got.Undone[0].Before == nil || *got.Undone[0].Before != "nl1 is the test node" {
				return fmt.Errorf("%+v, %v", got, err)
			}
			return nil
		}},
		{"after a search", func() error {
			if got := then.Recall(ctx, "what is nl1?"); got.Err != nil || !strings.Contains(got.Block, "nl1 is the test node") {
				return fmt.Errorf("%+v", got)
			}
			return nil
		}},
		{"after the model came with the deleted note again", func() error {
			got := then.Learn(ctx, quipuembed.LearnInput{Message: "By the way, fi1 is old.", From: "three"})
			if got.Err != nil || len(got.Refused) != 1 || got.Refused[0].Reason != quipuembed.CodeForgotten {
				return fmt.Errorf("%+v", got)
			}
			return nil
		}},
		{"two days later", func() error { now = now.AddDate(0, 0, 2); return nil }},
		{"after the cleaning", func() error {
			if got, err := memory.Purge(ctx, 0); err != nil || got.Cleaned != 1 {
				return fmt.Errorf("%+v, %v", got, err)
			}
			return nil
		}},
		{"after the memory was switched off", func() error { return then.SetEnabled(ctx, false, quipuembed.EnabledOptions{}) }},
	} {
		if err := step.do(); err != nil {
			return nil, fmt.Errorf("%s: %w", step.when, err)
		}
		at := recordAt{when: step.when}
		for user, into := range map[*quipuembed.UserMemory]*any{first: &at.first, then: &at.then} {
			raw, err := user.Notes.Export(ctx)
			if err != nil {
				return nil, fmt.Errorf("%s: a core does not read the record: %w", step.when, err)
			}
			if err := json.Unmarshal(raw, into); err != nil {
				return nil, fmt.Errorf("%s: %w", step.when, err)
			}
			// Each record begins with a number of its own; what counts is how it goes on.
			record := (*into).(map[string]any)
			epoch, ok := record["epoch"].(float64)
			if !ok {
				return nil, fmt.Errorf("%s: the record has no epoch", step.when)
			}
			if begun == 0 {
				begun = epoch
			}
			record["epoch"] = epoch - begun
		}
		out = append(out, at)
	}
	return out, nil
}
