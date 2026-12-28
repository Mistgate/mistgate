//go:build !js

package assistant

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	quipuembed "github.com/limeflash/quipu-embed/go"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/assistant/memorycore"
	"github.com/mistgate/mistgate/internal/panel/store"
)

func (f *memoryFixture) save(t *testing.T, id, text string) *adminv1.SaveMemoryResponse {
	t.Helper()
	resp, err := f.service.SaveMemory(f.ctx(t), connect.NewRequest(&adminv1.SaveMemoryRequest{Id: id, Text: text}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg
}

func (f *memoryFixture) delete(t *testing.T, id string) string {
	t.Helper()
	resp, err := f.service.DeleteMemory(f.ctx(t), connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: id}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.UndoId
}

// undo gives the text of the note that came back, or the code of the refusal.
func (f *memoryFixture) undo(t *testing.T, id string) string {
	t.Helper()
	resp, err := f.service.UndoMemory(f.ctx(t), connect.NewRequest(&adminv1.UndoMemoryRequest{UndoId: id}))
	if err != nil {
		var ce *connect.Error
		errors.As(err, &ce)
		for _, d := range ce.Details() {
			if v, err := d.Value(); err == nil {
				code := v.(*adminv1.AssistantError).Code
				if ce.Code() != connect.CodeFailedPrecondition && code != "too_many_notes" {
					t.Errorf("the refusal is %v", ce)
				}
				return code
			}
		}
		return ""
	}
	return resp.Msg.Note.GetText()
}

func TestUndoBringsANoteBack(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "nl1 is the test node")
	f.listed(t)
	if got := f.save(t, "", "answer briefly"); got.UndoId != "" {
		t.Errorf("a new note can be undone: %v", got)
	}

	deleted := f.delete(t, "1")
	if got := f.undo(t, deleted); got != "nl1 is the test node" {
		t.Fatalf("undo of a deletion = %q", got)
	}
	if got := f.undo(t, deleted); got != "undo_gone" {
		t.Errorf("a second undo = %q", got)
	}
	corrected := f.save(t, "1", "nl1 is for the family").UndoId
	if got := f.undo(t, corrected); got != "nl1 is the test node" {
		t.Fatalf("undo of a correction = %q", got)
	}
	if got := f.listed(t); !slices.Equal(got, []string{"answer briefly", "nl1 is the test node"}) {
		t.Fatalf("notes = %q", got)
	}

	deleted = f.delete(t, "2")
	if _, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{})); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{deleted, "", "x", "999"} {
		if got := f.undo(t, id); got != "undo_gone" {
			t.Errorf("undo %q after forgetting everything = %q", id, got)
		}
	}
	if got := f.listed(t); len(got) != 0 {
		t.Fatalf("notes = %q", got)
	}
}

func TestOldMemoryHasNoUndo(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.exec(t, `UPDATE assistant_settings SET memory_audience=2`)
	f.as(t, store.RoleHelper)
	f.save(t, "", "answer briefly")
	kept := f.delete(t, "1")
	f.exec(t, `UPDATE assistant_settings SET memory_audience=1`)
	f.oldNote(t, "mem_1", "nl1 is the test node")
	if got := f.undo(t, kept); got != "undo_gone" {
		t.Errorf("undo with the switch off = %q", got)
	}
	if got := f.save(t, "mem_1", "nl1 is for the family").UndoId; got != "" {
		t.Errorf("undo of an old note's edit = %q", got)
	}
	if got := f.delete(t, "mem_1"); got != "" {
		t.Errorf("undo of an old note's deletion = %q", got)
	}
}

// The page shows what the new memory refused, and nothing the person deleted.
func TestNotesThatWereNotCarriedOverAreListed(t *testing.T) {
	f := newMemoryFixture(t, nil)
	list := func() *adminv1.ListMemoryResponse {
		t.Helper()
		resp, err := f.service.ListMemory(f.ctx(t), connect.NewRequest(&adminv1.ListMemoryRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg
	}
	f.oldNote(t, "mem_1", "nl1 is the test node")
	f.oldNote(t, "mem_2", "the password is hunter2-Xy7!qP")
	f.oldNote(t, "mem_3", "the password is hunter3-Xy7!qP")
	list()
	f.exec(t, `CREATE TRIGGER stop BEFORE DELETE ON assistant_memory BEGIN SELECT RAISE(ABORT,'stopped'); END`)
	f.delete(t, "1")
	f.exec(t, `DROP TRIGGER stop`)
	got := list()
	if !got.NewMemory || len(got.Notes) != 0 || len(got.NotCarried) != 2 || got.NotCarried[0].Id != "mem_2" || !strings.Contains(got.NotCarried[0].Text, "hunter2") {
		t.Fatalf("the page = %v", got)
	}
	if undo := f.delete(t, "mem_2"); undo != "" {
		t.Errorf("undo of a refused note = %q", undo)
	}
	if got := list().NotCarried; len(got) != 1 || got[0].Id != "mem_3" {
		t.Fatalf("after deleting one = %v", got)
	}
	f.save(t, "", "answer briefly")
	resp, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{}))
	if err != nil || resp.Msg.Deleted != 2 {
		t.Fatalf("forgot %v, %v", resp, err)
	}

	f.as(t, store.RoleHelper)
	f.oldNote(t, "mem_4", "nl1 is the test node")
	f.oldNote(t, "mem_5", "de1 is mine")
	f.exec(t, `UPDATE assistant_memory SET moved_id=-3 WHERE id='mem_5'`)
	if got := list(); got.NewMemory || len(got.NotCarried) != 0 || len(got.Notes) != 1 || got.Notes[0].Id != "mem_4" {
		t.Fatalf("the page of the old memory = %v", got)
	}
}

func TestChatShowsWhatTheMemoryDoes(t *testing.T) {
	f := newMemoryFixture(t, asModel(remembers))
	waits := func(events []*adminv1.ChatResponse) []adminv1.MemoryWait {
		var out []adminv1.MemoryWait
		for _, e := range events {
			if e.GetTextDelta() != "" {
				break // only before the answer
			}
			if w := e.GetMemoryWait(); w != 0 {
				out = append(out, w)
			}
		}
		return out
	}
	changed := func(events []*adminv1.ChatResponse) *adminv1.MemoryChange {
		t.Helper()
		var out []*adminv1.MemoryChange
		for _, e := range events {
			if c := e.GetMemoryChanged(); c != nil {
				out = append(out, c)
			}
		}
		if len(out) != 1 {
			t.Fatalf("changes = %v", out)
		}
		return out[0]
	}
	_, events := f.say(t, "", "nl1 is a test node")
	if got := waits(events); len(got) != 0 {
		t.Errorf("waits for a message that asks nothing of the memory: %v", got)
	}
	f.settle()
	f.delete(t, f.firstNote(t))
	_, events = f.say(t, "", "remember that nl1 is a test node")
	if got := waits(events); !slices.Equal(got, []adminv1.MemoryWait{adminv1.MemoryWait_MEMORY_WAIT_REMEMBER}) {
		t.Errorf("waits = %v", got)
	}
	note := f.firstNote(t)
	text := f.stored(t)[0]
	number, err := strconv.Atoi(note)
	if err != nil {
		t.Fatal(err)
	}

	f.adapter.remember = asModel(forgets(number))
	conversation, events := f.say(t, "", "forget that nl1 is a test node")
	if got := waits(events); !slices.Equal(got, []adminv1.MemoryWait{adminv1.MemoryWait_MEMORY_WAIT_FORGET}) {
		t.Errorf("waits = %v", got)
	}
	change := changed(events)
	if change.Kind != adminv1.MemoryChange_KIND_FORGOTTEN || change.Note.GetText() != text {
		t.Fatalf("change = %v", change)
	}
	saved, err := f.client.GetConversation(context.Background(), connect.NewRequest(&adminv1.GetConversationRequest{Id: conversation}))
	if err != nil {
		t.Fatal(err)
	}
	last := saved.Msg.Messages[len(saved.Msg.Messages)-1]
	if len(last.MemoryChanges) != 1 || last.MemoryChanges[0].UndoId != change.UndoId || last.MemoryChanges[0].Note.GetText() != text {
		t.Fatalf("the opened conversation has %v", last.MemoryChanges)
	}
	if got := f.undo(t, change.UndoId); got != text {
		t.Fatalf("undo = %q", got)
	}

	// the assistant's own tool
	f.adapter.remember = nil
	f.adapter.mu.Lock()
	f.adapter.queue = append(f.adapter.queue, modelResponse{Tools: []modelToolCall{scriptedTool("memory_forget", "call_forget", `{"id":"`+note+`"}`)}})
	f.adapter.mu.Unlock()
	_, events = f.say(t, "", "that note is of no use")
	change = changed(events)
	if change.Kind != adminv1.MemoryChange_KIND_FORGOTTEN || f.undo(t, change.UndoId) != text {
		t.Fatalf("change by the tool = %v", change)
	}
}

func (f *memoryFixture) firstNote(t *testing.T) string {
	t.Helper()
	resp, err := f.service.ListMemory(f.ctx(t), connect.NewRequest(&adminv1.ListMemoryRequest{}))
	if err != nil || len(resp.Msg.Notes) == 0 {
		t.Fatalf("notes = %v, %v", resp, err)
	}
	return resp.Msg.Notes[0].Id
}

func TestMemorySwitchInTheSettings(t *testing.T) {
	f := newMemoryFixture(t, nil)
	set := func(a adminv1.AssistantMemoryAudience) (adminv1.AssistantMemoryAudience, error) {
		resp, err := f.service.UpdateAssistantSettings(f.ctx(t), connect.NewRequest(&adminv1.UpdateAssistantSettingsRequest{Settings: &adminv1.AssistantSettings{
			Enabled: true, Provider: adminv1.AssistantProvider_ASSISTANT_PROVIDER_DEEPSEEK, Effort: adminv1.AssistantEffort_ASSISTANT_EFFORT_NORMAL, Audience: adminv1.AssistantAudience_ASSISTANT_AUDIENCE_EVERYONE, MemoryAudience: a}}))
		if err != nil {
			return 0, err
		}
		read, err := f.service.GetAssistantSettings(f.ctx(t), connect.NewRequest(&adminv1.GetAssistantSettingsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if read.Msg.Settings.MemoryAudience != resp.Msg.Settings.MemoryAudience {
			t.Errorf("answered %v, stored %v", resp.Msg.Settings.MemoryAudience, read.Msg.Settings.MemoryAudience)
		}
		return resp.Msg.Settings.MemoryAudience, nil
	}
	const owner, everyone = adminv1.AssistantMemoryAudience_ASSISTANT_MEMORY_AUDIENCE_OWNER, adminv1.AssistantMemoryAudience_ASSISTANT_MEMORY_AUDIENCE_EVERYONE
	for _, c := range []struct {
		in, want adminv1.AssistantMemoryAudience
	}{{0, owner}, {everyone, everyone}, {0, everyone}, {owner, owner}} {
		if got, err := set(c.in); err != nil || got != c.want {
			t.Errorf("set %v: %v, %v; want %v", c.in, got, err, c.want)
		}
	}
	if _, err := set(3); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("an unknown value: %v", err)
	}
}

// The old row could not be removed when its note was deleted or corrected, and then the new memory was switched off.
func TestForgottenNoteStaysForgottenAfterTheSwitch(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.as(t, store.RoleHelper)
	f.exec(t, `UPDATE assistant_settings SET memory_audience=2`)
	f.oldNote(t, "mem_1", "nl1 is the test node")
	f.oldNote(t, "mem_2", "answer briefly")
	f.oldNote(t, "mem_3", "de1 is for the family")
	f.listed(t)
	f.exec(t, `CREATE TRIGGER stop BEFORE DELETE ON assistant_memory BEGIN SELECT RAISE(ABORT,'stopped'); END`)
	f.delete(t, "1")
	f.save(t, "2", "answer at length")
	f.exec(t, `UPDATE assistant_memory SET moved_id=1 WHERE id='mem_1'`) // the correction, the next use of the new memory, has seen to it
	f.exec(t, `UPDATE assistant_settings SET memory_audience=1`)
	if got := f.marks(t); got["mem_1"] != 1 || got["mem_2"] != 2 {
		t.Fatalf("the rows are not left behind: %v", got)
	}

	if got := f.listed(t); !slices.Equal(got, []string{"de1 is for the family"}) {
		t.Errorf("the page of the old memory = %q", got)
	}
	f.say(t, "", "what do you know")
	system := f.lastAnswerRequest().System
	if !strings.Contains(system, "de1 is for the family") || strings.Contains(system, "nl1 is the test node") || strings.Contains(system, "answer briefly") {
		t.Errorf("the model gets:\n%s", system)
	}

	// no telling while the database does not answer: the page says so, the answer goes on without the notes
	f.exec(t, `ALTER TABLE assistant_memory_state RENAME TO away`)
	if _, err := f.service.ListMemory(f.ctx(t), connect.NewRequest(&adminv1.ListMemoryRequest{})); err == nil {
		t.Error("the page shows notes nobody checked")
	}
	f.say(t, "", "and now")
	if system := f.lastAnswerRequest().System; strings.Contains(system, "nl1 is the test node") {
		t.Errorf("the model gets:\n%s", system)
	}
	f.exec(t, `ALTER TABLE away RENAME TO assistant_memory_state`)

	// nor while the core of the memory fails
	whole := f.useMemory(closedMemory(t, f))
	if _, err := f.service.ListMemory(f.ctx(t), connect.NewRequest(&adminv1.ListMemoryRequest{})); err == nil {
		t.Error("the page shows notes nobody checked: the core failed")
	}
	f.say(t, "", "and then")
	if system := f.lastAnswerRequest().System; strings.Contains(system, "nl1 is the test node") {
		t.Errorf("the model gets:\n%s", system)
	}
	f.useMemory(whole)

	// a record that never opens: the old notes are all there is
	f.exec(t, `UPDATE assistant_memory_state SET state_enc=?`, []byte("not sealed"))
	if got := f.listed(t); len(got) != 3 {
		t.Errorf("with a damaged record = %q", got)
	}
}

// A made-up database with as many old notes as the old memory held, of every kind, and little room in the new one. Every note is where
// the person sees it, on the page or among those that were refused or wait, and a second run changes nothing.
func TestAHundredOldNotes(t *testing.T) {
	f := newMemoryFixture(t, nil)
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	var there []quipuembed.ImportNote
	for i := range 130 {
		there = append(there, quipuembed.ImportNote{Text: fmt.Sprintf("an earlier note %d", i)})
	}
	if _, err := user.Notes.Import(t.Context(), there, quipuembed.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	kinds := []string{"нода nl%d для гостей", "节点 %d 用于测试", "یادداشت %d برای گره", "note %d 🙂 with a smile", "the password is hunter%d-Xy7!qP"}
	texts, secrets := map[string]string{}, 0
	for i := range 100 {
		id, text := fmt.Sprintf("mem_%03d", i), fmt.Sprintf(kinds[i%len(kinds)], i)
		if i == 0 {
			text = strings.Repeat("я🙂", 200) // as long as a note may be
		}
		if strings.Contains(text, "password") {
			secrets++
		}
		texts[text] = id
		f.oldNote(t, id, text)
		f.exec(t, `UPDATE assistant_memory SET created_at=? WHERE id=?`, 1_700_000_000+i, id)
	}
	f.exec(t, `UPDATE assistant_memory SET moved_id=-2 WHERE id='mem_098'`) // written again on the old memory
	list := func() *adminv1.ListMemoryResponse {
		t.Helper()
		resp, err := f.service.ListMemory(f.ctx(t), connect.NewRequest(&adminv1.ListMemoryRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg
	}
	for run := range 2 {
		got := list()
		if len(got.Notes) != 200 || len(got.NotCarried) != secrets || len(got.Waiting) != 100-secrets-70 {
			t.Fatalf("run %d: %d notes, %d refused, %d waiting", run, len(got.Notes), len(got.NotCarried), len(got.Waiting))
		}
		seen := map[string]int{}
		for _, notes := range [][]*adminv1.MemoryNote{got.Notes, got.NotCarried, got.Waiting} {
			for _, n := range notes {
				seen[n.Text]++
				if id := texts[n.Text]; id != "" && n.CreatedUnix != 1_700_000_000+int64(must(strconv.Atoi(id[4:]))) {
					t.Errorf("%s has the date %d", id, n.CreatedUnix)
				}
			}
		}
		for text, id := range texts {
			if seen[text] != 1 {
				t.Errorf("run %d: %s is shown %d times", run, id, seen[text])
			}
		}
	}

	// a waiting note can be deleted; a place that comes free is taken by the next one
	waiting := list().Waiting
	f.delete(t, waiting[0].Id)
	f.delete(t, "1")
	got := list()
	if !slices.EqualFunc(got.Waiting, waiting[2:], func(a, b *adminv1.MemoryNote) bool { return a.Id == b.Id }) {
		t.Errorf("waiting now: %v, before: %v", got.Waiting, waiting)
	}
	if len(got.Notes) != 200 || len(got.Waiting) != len(waiting)-2 || slices.ContainsFunc(got.Notes, func(n *adminv1.MemoryNote) bool { return n.Text == waiting[0].Text }) ||
		!slices.ContainsFunc(got.Notes, func(n *adminv1.MemoryNote) bool { return n.Text == waiting[1].Text }) {
		t.Errorf("after two deletions: %d notes, %d waiting", len(got.Notes), len(got.Waiting))
	}
	resp, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{}))
	if want := uint32(200 + secrets + len(got.Waiting)); err != nil || resp.Msg.Deleted != want {
		t.Errorf("forgot %v, %v, want %d", resp, err, want)
	}
	if got := list(); len(got.Notes)+len(got.NotCarried)+len(got.Waiting) != 0 || len(f.marks(t)) != 0 {
		t.Errorf("after forgetting everything: %v", got)
	}
}

func must[T any](n T, err error) T {
	if err != nil {
		panic(err)
	}
	return n
}

// A deletion can be taken back though an old note that waited has the place by then: that one waits again, and nothing is lost. A place
// that went to a new note is not taken from anybody.
func TestUndoTakesThePlaceBackFromANoteThatWaited(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_first", "nl1 is the test node")
	f.listed(t)
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	var there []quipuembed.ImportNote
	for i := range 199 {
		there = append(there, quipuembed.ImportNote{Text: fmt.Sprintf("an earlier note %d", i)})
	}
	if _, err := user.Notes.Import(t.Context(), there, quipuembed.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	f.oldNote(t, "mem_a", "de1 is for guests")
	f.oldNote(t, "mem_b", "fi1 is for friends")
	id := func(text string) string {
		t.Helper()
		return strconv.FormatInt(must(noteWithText(t.Context(), user, text)), 10)
	}
	before := f.listed(t)
	first := f.delete(t, id("an earlier note 0"))
	f.listed(t)
	second := f.delete(t, id("an earlier note 1"))
	f.listed(t)
	if got := f.marks(t); got["mem_a"] <= 0 || got["mem_b"] <= 0 {
		t.Fatalf("the places were not taken: %v", got)
	}
	for _, undo := range []string{second, first} {
		if got := f.undo(t, undo); !strings.HasPrefix(got, "an earlier note") {
			t.Errorf("undo gave %q", got)
		}
		if undo == first {
			break
		}
		// a second press that found no place a moment ago: the note is back by now, and no other one makes way
		if _, err := f.service.undoInPlace(t.Context(), f.admin.ID, user, must(strconv.ParseInt(undo, 10, 64))); err != nil {
			t.Fatal(err)
		}
		if got := f.marks(t); got["mem_a"] <= 0 || got["mem_b"] != -2 {
			t.Errorf("after a second press: %v", got)
		}
	}
	got := f.listed(t)
	slices.Sort(before)
	slices.Sort(got)
	if marks := f.marks(t); !slices.Equal(got, before) || marks["mem_a"] != -2 || marks["mem_b"] != -2 || marks["mem_first"] <= 0 {
		t.Errorf("%d notes, %d before, marks %v", len(got), len(before), marks)
	}

	// no one waits, and the place goes to a new note: neither it nor the note carried over long ago makes way
	f.delete(t, "mem_a")
	f.delete(t, "mem_b")
	third := f.delete(t, id("an earlier note 2"))
	f.save(t, "", "sg1 is new")
	if got := f.undo(t, third); got != "too_many_notes" {
		t.Errorf("undo with no place: %q", got)
	}
	if got := f.listed(t); len(got) != 200 || !slices.Contains(got, "sg1 is new") || !slices.Contains(got, "nl1 is the test node") {
		t.Errorf("%d notes after the refusal", len(got))
	}

	// the note that has the place is being corrected, its old row is still there: the corrected words stay
	f.oldNote(t, "mem_c", "est1 is slow")
	fourth := f.delete(t, id("an earlier note 3"))
	f.listed(t)
	if _, err := user.Notes.Edit(t.Context(), f.marks(t)["mem_c"], "est1 is fast now", ""); err != nil {
		t.Fatal(err)
	}
	result, err := f.service.undoInPlace(t.Context(), f.admin.ID, user, must(strconv.ParseInt(fourth, 10, 64)))
	if err != nil || !noPlace(result) || must(noteWithText(t.Context(), user, "est1 is fast now")) == 0 {
		t.Errorf("undo beside a correction: %+v, %v", result, err)
	}
	if got := f.marks(t); got["mem_c"] <= 0 {
		t.Errorf("the old row of the corrected note is to be copied again: %v", got)
	}
}

// A correction that comes between the look at the note that has the place and its removal is not lost.
func TestUndoSparesANoteCorrectedThisMoment(t *testing.T) {
	f := newMemoryFixture(t, nil)
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	var there []quipuembed.ImportNote
	for i := range 200 {
		there = append(there, quipuembed.ImportNote{Text: fmt.Sprintf("an earlier note %d", i)})
	}
	if _, err := user.Notes.Import(t.Context(), there, quipuembed.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	f.oldNote(t, "mem_a", "est1 is slow")
	undo := f.delete(t, f.firstNote(t))
	f.listed(t)
	copied, corrected := f.marks(t)["mem_a"], false
	store := firstSave{memoryStore{st: f.st, vault: f.vault, now: time.Now}, func() {
		if !corrected {
			corrected = true
			if _, err := user.Notes.Edit(t.Context(), copied, "est1 is fast now", ""); err != nil {
				t.Error(err)
			}
		}
	}}
	other, err := quipuembed.New(quipuembed.Options{Wasm: memorycore.Wasm, Store: store, Model: f.service.memoryModel})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	result, err := f.service.undoInPlace(t.Context(), f.admin.ID, must(other.ForUser(f.admin.ID)), must(strconv.ParseInt(undo, 10, 64)))
	if err != nil || !noPlace(result) || !corrected || must(noteWithText(t.Context(), user, "est1 is fast now")) == 0 {
		t.Errorf("undo beside a correction: %+v, %v, corrected %v", result, err, corrected)
	}
}

// firstSave does something before a save, as another request would.
type firstSave struct {
	memoryStore
	before func()
}

func (s firstSave) Save(ctx context.Context, adminID, data string, rev int64, purgeAt time.Time) (bool, error) {
	s.before()
	return s.memoryStore.Save(ctx, adminID, data, rev, purgeAt)
}

// The old notes do not come over in the middle of "Forget everything": the copy waits for its end.
func TestTheCopyWaitsForForgetAll(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "nl1 is the test node")
	f.listed(t)
	saving, goOn := make(chan struct{}), make(chan struct{})
	slow, err := quipuembed.New(quipuembed.Options{Wasm: memorycore.Wasm, Store: heldSave{memoryStore{st: f.st, vault: f.vault, now: time.Now}, saving, goOn}, Model: f.service.memoryModel})
	if err != nil {
		t.Fatal(err)
	}
	whole := f.useMemory(slow)
	defer func() { _ = whole.Close() }()
	forgotten := make(chan error, 1)
	go func() {
		_, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{}))
		forgotten <- err
	}()
	<-saving // the old notes are gone, the new ones not yet
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := f.service.carryNotes(short, f.admin.ID, user); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the copy did not wait: %v", err)
	}
	close(goOn)
	if err := <-forgotten; err != nil {
		t.Fatal(err)
	}
	if got := f.listed(t); len(got) != 0 {
		t.Errorf("notes = %q", got)
	}
}

// heldSave says when the first save comes and holds every one until it may go on.
type heldSave struct {
	memoryStore
	saving, goOn chan struct{}
}

func (h heldSave) Save(ctx context.Context, adminID, data string, rev int64, purgeAt time.Time) (bool, error) {
	select {
	case h.saving <- struct{}{}:
	case <-h.goOn:
	}
	<-h.goOn
	return h.memoryStore.Save(ctx, adminID, data, rev, purgeAt)
}

// The page reads the new notes and those that wait as of one moment: no note comes over in between.
func TestThePageReadsBothListsAtOnce(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.save(t, "", "nl1 is the test node")
	var held []bool // for each read of the new memory: was the lock of the move held
	seen, err := quipuembed.New(quipuembed.Options{Wasm: memorycore.Wasm, Store: seenLoad{memoryStore{st: f.st, vault: f.vault, now: time.Now}, func() {
		held = append(held, len(f.service.memory.moving) > 0)
	}}, Model: f.service.memoryModel})
	if err != nil {
		t.Fatal(err)
	}
	whole := f.useMemory(seen)
	defer func() { _ = whole.Close() }()
	if got := f.listed(t); len(got) != 1 || len(held) == 0 || !held[len(held)-1] {
		t.Errorf("notes %q, the lock at each read: %v; the last one is the list", got, held)
	}
}

type seenLoad struct {
	memoryStore
	seen func()
}

func (s seenLoad) Load(ctx context.Context, adminID string) (*quipuembed.Record, error) {
	s.seen()
	return s.memoryStore.Load(ctx, adminID)
}

// Notes without a letter are one note to the module. The copy keeps the old rows of all; deleting
// or correcting that note takes them all.
func TestNotesWithoutLetters(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "🙂")
	f.oldNote(t, "mem_2", "!!!")
	f.listed(t)
	if got := f.marks(t); !maps.Equal(got, map[string]int64{"mem_1": 1, "mem_2": 1}) {
		t.Errorf("marks = %v", got)
	}
	f.delete(t, "1")
	if got := f.marks(t); len(got) != 0 {
		t.Errorf("left after the deletion: %v", got)
	}
}

// Words that the new memory forgot or corrected, written again on the old one: whoever wrote them wants them, whichever memory is on.
func TestNoteWrittenAgainOnTheOldMemoryIsCarried(t *testing.T) {
	for _, corrected := range []bool{false, true} {
		t.Run(fmt.Sprintf("corrected=%v", corrected), func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.as(t, store.RoleHelper)
			f.exec(t, `UPDATE assistant_settings SET memory_audience=2`)
			f.oldNote(t, "mem_1", "nl1 is the test node")
			f.listed(t)
			want := []string{"nl1 is the test node"}
			if corrected {
				f.save(t, "1", "nl1 is for everybody")
				want = append(want, "nl1 is for everybody")
			} else {
				f.delete(t, "1")
			}
			f.exec(t, `UPDATE assistant_settings SET memory_audience=1`)
			f.save(t, "", "nl1 is the test node")
			f.exec(t, `UPDATE assistant_settings SET memory_audience=2`)
			got := f.listed(t)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("the new memory = %q, want %q", got, want)
			}
			f.exec(t, `UPDATE assistant_settings SET memory_audience=1`)
			if got := f.listed(t); !slices.Equal(got, []string{"nl1 is the test node"}) {
				t.Errorf("the old memory = %q", got)
			}
		})
	}
}

// A failure of the moment is not "can no longer be brought back".
func TestUndoWhileTheMemoryDoesNotAnswer(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "nl1 is the test node")
	f.listed(t)
	undo := f.delete(t, "1")
	f.exec(t, `ALTER TABLE assistant_memory_state RENAME TO away`)
	_, err := f.service.UndoMemory(f.ctx(t), connect.NewRequest(&adminv1.UndoMemoryRequest{UndoId: undo}))
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("it says %v", err)
	}
	f.exec(t, `ALTER TABLE away RENAME TO assistant_memory_state`)
	if got := f.undo(t, undo); got != "nl1 is the test node" {
		t.Errorf("later it says %q", got)
	}
}

// The button under an answer from when the new memory was on: the note must not come back with the switch.
func TestForgetByNumberWithTheNewMemoryOff(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.as(t, store.RoleHelper)
	f.exec(t, `UPDATE assistant_settings SET memory_audience=2`)
	f.save(t, "", "nl1 is the test node")
	f.exec(t, `UPDATE assistant_settings SET memory_audience=1`)
	if undo := f.delete(t, "1"); undo != "" {
		t.Errorf("it offers an undo (%s) that would be refused", undo)
	}
	f.exec(t, `UPDATE assistant_settings SET memory_audience=2`)
	if got := f.listed(t); len(got) != 0 {
		t.Errorf("the note is back: %q", got)
	}
}

// "Forget everything" while the database does not answer throws no record away.
func TestForgetEverythingWhileTheMemoryDoesNotAnswer(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.save(t, "", "nl1 is the test node")
	failing, err := quipuembed.New(quipuembed.Options{Wasm: memorycore.Wasm, Store: failingLoad{memoryStore{st: f.st, vault: f.vault, now: time.Now}}, Model: f.service.memoryModel})
	if err != nil {
		t.Fatal(err)
	}
	whole := f.useMemory(failing)
	for _, what := range []string{"the database", "the core"} {
		if _, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{})); err == nil {
			t.Errorf("%s fails, and it says that everything is forgotten", what)
		}
		f.useMemory(closedMemory(t, f))
	}
	f.useMemory(nil)
	if _, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{})); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("without the module it says %v", err)
	}
	f.useMemory(whole)
	_ = failing.Close()
	if got := f.listed(t); !slices.Equal(got, []string{"nl1 is the test node"}) {
		t.Errorf("the record was thrown away: %q", got)
	}
}

// useMemory puts another module in place and gives the one that was there.
func (f *memoryFixture) useMemory(m *quipuembed.Memory) *quipuembed.Memory {
	f.service.memory.mu.Lock()
	defer f.service.memory.mu.Unlock()
	was := f.service.memory.current
	f.service.memory.current = m
	return was
}

// closedMemory reads the record and fails in its core.
func closedMemory(t *testing.T, f *memoryFixture) *quipuembed.Memory {
	t.Helper()
	m, err := quipuembed.New(quipuembed.Options{Wasm: memorycore.Wasm, Store: memoryStore{st: f.st, vault: f.vault, now: time.Now}, Model: f.service.memoryModel})
	if err != nil {
		t.Fatal(err)
	}
	_ = m.Close()
	return m
}

type failingLoad struct{ memoryStore }

func (failingLoad) Load(context.Context, string) (*quipuembed.Record, error) {
	return nil, errors.New("database is locked")
}

// The page names the version the running core tells, only to those who have the new memory.
func TestMemoryPageNamesTheModuleVersion(t *testing.T) {
	f := newMemoryFixture(t, nil)
	version := func() string {
		t.Helper()
		resp, err := f.service.ListMemory(f.ctx(t), connect.NewRequest(&adminv1.ListMemoryRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Msg.NewMemory != (f.admin.Role == store.RoleOwner) {
			t.Errorf("new memory = %v for %s", resp.Msg.NewMemory, f.admin.Role)
		}
		return resp.Msg.ModuleVersion
	}
	if got := version(); got != memorycore.Version {
		t.Errorf("version = %q, want %q", got, memorycore.Version)
	}
	f.as(t, store.RoleHelper)
	if got := version(); got != "" {
		t.Errorf("with the old memory the version is %q", got)
	}

	for reply, want := range map[string]string{
		`{"ok":true,"version":"9.8.7","contract":1,"reads":[1],"writes":1}`: "9.8.7",
		`{"ok":true,"version":"9.8.7","contract":2,"reads":[1],"writes":1}`: "", // does not fit the panel
	} {
		other, err := quipuembed.New(quipuembed.Options{Wasm: coreThatSays(reply), Store: memoryStore{st: f.st, vault: f.vault, now: time.Now}, Model: f.service.memoryModel})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = other.Close() })
		s := &Service{log: f.service.log}
		s.memory.current = other
		if got := s.memoryVersion(t.Context()); got != want {
			t.Errorf("a core that says %s: version = %q, want %q", reply, got, want)
		}
		if want == "" { // the list comes all the same
			f.as(t, store.RoleOwner)
			ours := f.service.memory.current
			f.service.memory.current = other
			if got := version(); got != "" {
				t.Errorf("a core that does not fit gives the version %q", got)
			}
			f.service.memory.current = ours
		}
	}
}
