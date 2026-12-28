//go:build !js

package assistant

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"

	"connectrpc.com/connect"
	quipuembed "github.com/limeflash/quipu-embed/go"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// listMemory reads the notes of the old memory, without those the person deleted or corrected in the new one. forModel leaves out those
// the new memory refused too, a password or a key for one: they are for the admin's eyes only, whichever memory is on.
// The old row of a deleted note may still be there (dropOldNotes failed), so every carried note is looked up in the new memory first.
func (s *Service) listMemory(ctx context.Context, adminID string, forModel bool) ([]*adminv1.MemoryNote, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT id,text_enc,by_assistant,conversation_id,created_at,updated_at,moved_id FROM assistant_memory WHERE admin_id=? AND moved_id<>? AND NOT (? AND moved_id=?) ORDER BY updated_at DESC,id`, adminID, store.AssistantNoteForgotten, forModel, store.AssistantNoteRefused)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*adminv1.MemoryNote
	carried := map[string]int64{} // the number in the new memory by the old id
	for rows.Next() {
		var id, conversation string
		var sealed []byte
		var by int
		var created, updated, moved int64
		if err = rows.Scan(&id, &sealed, &by, &conversation, &created, &updated, &moved); err != nil {
			return nil, err
		}
		text, err := openText(s.vault, sealed, MemoryAAD(id))
		if err != nil {
			return nil, err
		}
		out = append(out, &adminv1.MemoryNote{Id: id, Text: text, ByAssistant: by != 0, ConversationId: conversation, CreatedUnix: created, UpdatedUnix: updated})
		if moved > 0 {
			carried[id] = moved
		}
	}
	if err = rows.Err(); err != nil || len(carried) == 0 {
		return out, err
	}
	return s.withoutForgotten(ctx, adminID, out, carried)
}

// withoutForgotten leaves out the old notes whose copy in the new memory is gone or says something else. While the database or
// the core of the memory does not answer there is no telling, so nothing is given. A record that can never be read (damaged, of a newer core) hides nothing: the
// old notes are all that is left then.
func (s *Service) withoutForgotten(ctx context.Context, adminID string, old []*adminv1.MemoryNote, carried map[string]int64) ([]*adminv1.MemoryNote, error) {
	user, err := s.memoryOf(adminID)
	if err != nil {
		return old, nil // the module did not start
	}
	ctx, cancel := context.WithTimeout(ctx, memoryOpenWait)
	defer cancel()
	notes, err := user.Notes.List(ctx)
	if memoryBusy(err) {
		return nil, err
	}
	if err != nil {
		s.log.Warn("assistant memory: the old notes are not checked", "code", string(quipuembed.CodeOf(err)))
		return old, nil
	}
	texts := map[int64]string{}
	for _, n := range notes {
		texts[n.ID] = n.Text
	}
	return slices.DeleteFunc(old, func(n *adminv1.MemoryNote) bool {
		id, there := carried[n.Id]
		return there && plainNote(texts[id]) != plainNote(n.Text)
	}), nil
}

func (s *Service) ListMemory(ctx context.Context, _ *connect.Request[adminv1.ListMemoryRequest]) (*connect.Response[adminv1.ListMemoryResponse], error) {
	admin, err := adminFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err = s.requireAccess(ctx, admin); err != nil {
		return nil, err
	}
	resp := &adminv1.ListMemoryResponse{}
	if user := s.newMemory(ctx, admin); user != nil {
		resp.NewMemory = true
		resp.ModuleVersion = s.memoryVersion(ctx)
		// both lists as of one moment: a note that comes over in between would be in neither or in both
		ctx, cancel := context.WithTimeout(ctx, memoryOpenWait) // the lock is one for all admins
		defer cancel()
		if err = s.memory.lockMoving(ctx); err != nil {
			return nil, err
		}
		defer s.memory.unlockMoving()
		if resp.Notes, err = listNewMemory(ctx, user); err == nil {
			resp.NotCarried, resp.Waiting, err = s.notCarried(ctx, admin.ID)
		}
	} else {
		resp.Notes, err = s.listMemory(ctx, admin.ID, false)
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// notCarried gives the old notes the new memory refused and those that wait for a place in it. One that does not open is left out: the
// list has to come.
func (s *Service) notCarried(ctx context.Context, adminID string) (refused, waiting []*adminv1.MemoryNote, err error) {
	old, err := s.st.AssistantOldNotes(ctx, adminID)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range old {
		if n.Moved > 0 || n.Moved == store.AssistantNoteForgotten {
			continue
		}
		text, err := openText(s.vault, n.Sealed, MemoryAAD(n.ID))
		if err != nil {
			continue
		}
		note := &adminv1.MemoryNote{Id: n.ID, Text: text, CreatedUnix: n.Created, UpdatedUnix: n.Created}
		if n.Moved == store.AssistantNoteRefused {
			refused = append(refused, note)
		} else {
			waiting = append(waiting, note)
		}
	}
	return refused, waiting, nil
}

// UndoMemory takes back one change of the new memory. The old notes behind it are gone for good: the note lives in the new memory only.
func (s *Service) UndoMemory(ctx context.Context, req *connect.Request[adminv1.UndoMemoryRequest]) (*connect.Response[adminv1.UndoMemoryResponse], error) {
	admin, err := adminFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err = s.requireAccess(ctx, admin); err != nil {
		return nil, err
	}
	number, err := strconv.ParseInt(req.Msg.UndoId, 10, 64)
	if err != nil {
		return nil, codeConnect("undo_gone")
	}
	user := s.newMemory(ctx, admin)
	if user == nil {
		if on, err := s.memoryOn(ctx, admin.Role); err != nil || on || s.memory.module() == nil {
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("the memory does not answer now")) // it may be undone later
		}
		return nil, codeConnect("undo_gone")
	}
	result, err := user.Undo(ctx, []int64{number})
	if err == nil && noPlace(result) {
		result, err = s.undoInPlace(ctx, admin.ID, user, number)
	}
	if quipuembed.CodeOf(err) == quipuembed.CodeStale {
		return nil, codeConnect("undo_gone") // everything was forgotten meanwhile
	}
	if err != nil {
		return nil, err
	}
	if len(result.Undone) == 0 {
		if noPlace(result) {
			return nil, codeConnect("too_many_notes")
		}
		return nil, codeConnect("undo_gone")
	}
	notes, err := user.Notes.List(ctx)
	if err != nil {
		return nil, err
	}
	resp := &adminv1.UndoMemoryResponse{}
	for _, n := range notes {
		if n.ID == result.Undone[0].ID {
			resp.Note = memoryNote(n)
		}
	}
	return connect.NewResponse(resp), nil
}

func noPlace(r quipuembed.UndoResult) bool {
	return len(r.Undone) == 0 && len(r.Refused) > 0 && r.Refused[0].Reason == quipuembed.CodeFull
}

// undoInPlace takes a change back when the memory is full because an old note that waited has taken the place: that one waits again.
// Only the last note that came makes way, and only as it was copied: with a new note there, or one being corrected, none does.
func (s *Service) undoInPlace(ctx context.Context, adminID string, user *quipuembed.UserMemory, number int64) (result quipuembed.UndoResult, err error) {
	if err = s.memory.lockMoving(ctx); err != nil {
		return result, err
	}
	defer s.memory.unlockMoving()
	// a closed tab does not stop it halfway
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), memoryCloseWait)
	defer cancel()
	// once more under the lock: another press may have done it meanwhile, and then no note is to make way
	if result, err = user.Undo(ctx, []int64{number}); err != nil || !noPlace(result) {
		return result, err
	}
	notes, err := user.Notes.List(ctx)
	if err != nil {
		return result, err
	}
	old, err := s.st.AssistantOldNotes(ctx, adminID)
	if err != nil {
		return result, err
	}
	last := slices.MaxFunc(notes, func(a, b quipuembed.Note) int { return cmp.Compare(a.ID, b.ID) }) // it is full: there are notes
	i := slices.IndexFunc(old, func(n store.AssistantOldNote) bool { return n.Moved == last.ID })
	if i < 0 {
		return result, nil
	}
	text, err := openText(s.vault, old[i].Sealed, MemoryAAD(old[i].ID))
	if err != nil || plainNote(text) != plainNote(last.Text) {
		return result, nil // corrected, and its old row is about to go
	}
	// the mark goes first, as in dropCarried
	if err = s.st.UnmarkAssistantNotes(ctx, adminID, last.ID); err != nil {
		return result, err
	}
	removed, err := user.Notes.Remove(ctx, last.ID)
	if err != nil && !errors.Is(memoryRefusal(err), store.ErrNotFound) {
		return result, err
	}
	if len(removed) > 0 && plainNote(removed[0].Text) != plainNote(text) { // corrected this very moment: a correction does not wait for the lock
		_, err = user.Undo(ctx, []int64{removed[0].N})
		return result, err
	}
	return user.Undo(ctx, []int64{number})
}

func (s *Service) SaveMemory(ctx context.Context, req *connect.Request[adminv1.SaveMemoryRequest]) (*connect.Response[adminv1.SaveMemoryResponse], error) {
	admin, err := adminFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err = s.requireAccess(ctx, admin); err != nil {
		return nil, err
	}
	if !validateAssistantText(req.Msg.Text, 400) {
		return nil, codeConnect("note_too_long")
	}
	if err = s.ensureRows(ctx); err != nil {
		return nil, err
	}
	if user := s.newMemory(ctx, admin); user != nil {
		note, undo, err := s.saveNewMemory(ctx, admin.ID, user, req.Msg.Id, req.Msg.Text)
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(&adminv1.SaveMemoryResponse{Note: note, UndoId: undo}), nil
	}
	id := req.Msg.Id
	now := s.now()
	created := now.Unix()
	if id == "" {
		id = newMemoryID()
		sealed := s.vault.Seal([]byte(req.Msg.Text), MemoryAAD(id))
		err = s.st.InsertAssistantMemory(ctx, id, admin.ID, sealed, false, "", now)
		if errors.Is(err, store.ErrAssistantLimit) {
			return nil, codeConnect("too_many_notes")
		}
		if err != nil {
			return nil, err
		}
	}
	if req.Msg.Id != "" {
		var old int64
		if err = s.st.R.QueryRowContext(ctx, `SELECT created_at FROM assistant_memory WHERE id=? AND admin_id=?`, id, admin.ID).Scan(&old); errors.Is(err, sql.ErrNoRows) {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("memory note not found"))
		}
		if err != nil {
			return nil, err
		}
		created = old
		// a copy of the old text that is on its way to the new memory would stay there
		if err = s.memory.lockMoving(ctx); err != nil {
			return nil, err
		}
		defer s.memory.unlockMoving()
		// a closed tab does not stop it halfway: the copy gone and the old text left would bring that text back
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), memoryCloseWait)
		defer cancel()
		if err = s.dropCarried(ctx, admin.ID, id); err != nil {
			return nil, err
		}
		sealed := s.vault.Seal([]byte(req.Msg.Text), MemoryAAD(id))
		updated, err := s.st.UpdateAssistantMemory(ctx, id, admin.ID, sealed, now)
		if err != nil {
			return nil, err
		}
		if !updated {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("memory note not found"))
		}
	}
	note := &adminv1.MemoryNote{Id: id, Text: req.Msg.Text, CreatedUnix: created, UpdatedUnix: now.Unix()}
	return connect.NewResponse(&adminv1.SaveMemoryResponse{Note: note}), nil
}

func (s *Service) DeleteMemory(ctx context.Context, req *connect.Request[adminv1.DeleteMemoryRequest]) (*connect.Response[adminv1.DeleteMemoryResponse], error) {
	admin, err := adminFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err = s.requireAccess(ctx, admin); err != nil {
		return nil, err
	}
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("memory note id is required"))
	}
	gone, err := s.forgetAssistantMemory(ctx, admin, req.Msg.Id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("memory note not found"))
	} else if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.DeleteMemoryResponse{UndoId: undoID(gone)}), nil
}

func (s *Service) ForgetAll(ctx context.Context, _ *connect.Request[adminv1.ForgetAllRequest]) (*connect.Response[adminv1.ForgetAllResponse], error) {
	admin, err := adminFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err = s.requireAccess(ctx, admin); err != nil {
		return nil, err
	}
	// both memories, whichever is on: what was forgotten must not come back with the switch
	user := s.newMemory(ctx, admin)
	if err = s.memory.lockMoving(ctx); err != nil {
		return nil, err
	}
	defer s.memory.unlockMoving()
	// Both or, after a failure, the old ones first: with those left behind, the next turn would carry them over again. A closed tab does
	// not stop it halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), memoryCloseWait)
	defer cancel()
	refused, waiting, err := s.notCarried(ctx, admin.ID)
	if err != nil {
		return nil, err
	}
	deleted, err := s.st.DeleteAssistantMemoryAll(ctx, admin.ID)
	if err != nil {
		return nil, err
	}
	cleared, err := s.clearNewMemory(ctx, admin.ID)
	if err != nil {
		return nil, err
	}
	if user != nil {
		deleted = cleared + int64(len(refused)+len(waiting)) // the other old notes were carried over: they are the same ones
	}
	return connect.NewResponse(&adminv1.ForgetAllResponse{Deleted: uint32(max(deleted, 0))}), nil
}

func (s *Service) saveAssistantMemory(ctx context.Context, adminID, conversationID, text string) (*adminv1.MemoryNote, error) {
	text = cleanContextText(text, 400)
	if !validateAssistantText(text, 400) {
		return nil, codeConnect("note_too_long")
	}
	id := newMemoryID()
	now := s.now()
	sealed := s.vault.Seal([]byte(text), MemoryAAD(id))
	err := s.st.InsertAssistantMemory(ctx, id, adminID, sealed, true, conversationID, now)
	if errors.Is(err, store.ErrAssistantLimit) {
		return nil, codeConnect("too_many_notes")
	}
	if err != nil {
		return nil, err
	}
	return &adminv1.MemoryNote{Id: id, Text: text, CreatedUnix: now.Unix(), UpdatedUnix: now.Unix(), ByAssistant: true, ConversationId: conversationID}, nil
}

// forgetAssistantMemory removes a note by the id the admin or the model knows: the new memory's number, or an old "mem_…" (a button
// under an answer from before the switch), which stands for the note it became. store.ErrNotFound when there is none.
// It gives the change of the new memory, a zero one when the note was only in the old.
func (s *Service) forgetAssistantMemory(ctx context.Context, admin store.Admin, id string) (quipuembed.Change, error) {
	none := quipuembed.Change{}
	user := s.newMemory(ctx, admin)
	if number, err := strconv.ParseInt(id, 10, 64); err == nil && user == nil {
		// A button under an answer from when the new memory was on. The note is there still and would be back with the switch.
		if user, err = s.memoryOf(admin.ID); err != nil {
			return none, connect.NewError(connect.CodeUnavailable, err)
		}
		changes, err := user.Notes.Remove(ctx, number)
		if err != nil {
			return none, memoryRefusal(err)
		}
		s.dropOldNotes(ctx, admin.ID, changes)
		return none, nil // no way back while it is off
	}
	if user != nil {
		number, err := strconv.ParseInt(id, 10, 64)
		old := err != nil
		if old {
			note, err := s.st.AssistantNoteMoved(ctx, id, admin.ID)
			if err != nil {
				return none, err
			}
			number = note.Moved
		}
		if number > 0 {
			changes, err := user.Notes.Remove(ctx, number)
			if old && quipuembed.CodeOf(err) == quipuembed.CodeID {
				changes, err = []quipuembed.Change{{Do: "remove", ID: number}}, nil // gone there already, and the old note stayed
			}
			if err != nil {
				return none, memoryRefusal(err)
			}
			s.dropOldNotes(ctx, admin.ID, changes)
			return changes[0], nil
		}
	}
	if err := s.memory.lockMoving(ctx); err != nil {
		return none, err
	}
	defer s.memory.unlockMoving()
	// a closed tab does not stop it halfway: the copy gone and the old note left would bring the note back
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), memoryCloseWait)
	defer cancel()
	if err := s.dropCarried(ctx, admin.ID, id); err != nil {
		return none, err
	}
	deleted, err := s.st.DeleteAssistantMemory(ctx, id, admin.ID)
	if err != nil {
		return none, err
	}
	if !deleted {
		return none, store.ErrNotFound
	}
	return none, nil
}

// dropCarried removes what an old note became in the new memory: a note deleted or edited on the old one must not come back as it was.
func (s *Service) dropCarried(ctx context.Context, adminID, id string) error {
	note, err := s.st.AssistantNoteMoved(ctx, id, adminID)
	moved := note.Moved
	if err != nil || moved == store.AssistantNoteRefused || s.memory.module() == nil && moved <= 0 {
		return err
	}
	user, err := s.memoryOf(adminID)
	if err != nil {
		return err
	}
	if moved <= 0 {
		// a copy cut off before its mark: found by its text.
		text, err := openText(s.vault, note.Sealed, MemoryAAD(id))
		if err != nil {
			return nil
		}
		if moved, err = noteWithText(ctx, user, text); err != nil || moved == 0 {
			return err
		}
	}
	// The mark goes first: with the copy gone and the mark left, a stop in between would hide the note from the new memory for good. A
	// like note that shared the copy stays on the old memory, so it is to be copied anew.
	if err = s.st.UnmarkAssistantNotes(ctx, adminID, moved); err != nil {
		return err
	}
	if _, err = user.Notes.Remove(ctx, moved); !errors.Is(memoryRefusal(err), store.ErrNotFound) {
		return err
	}
	return nil
}

// memoryRefusal words a refusal to change a note: it is not there, or everything was forgotten while the call ran.
func memoryRefusal(err error) error {
	switch quipuembed.CodeOf(err) {
	case quipuembed.CodeID:
		return store.ErrNotFound
	case quipuembed.CodeStale:
		return codeConnect("memory_cleared")
	}
	return err
}

func listNewMemory(ctx context.Context, user *quipuembed.UserMemory) ([]*adminv1.MemoryNote, error) {
	notes, err := user.Notes.List(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(notes, func(a, b quipuembed.Note) int { return cmp.Compare(b.Changed, a.Changed) })
	var out []*adminv1.MemoryNote
	for _, n := range notes {
		out = append(out, memoryNote(n))
	}
	return out, nil
}

func memoryNote(n quipuembed.Note) *adminv1.MemoryNote {
	return &adminv1.MemoryNote{Id: strconv.FormatInt(n.ID, 10), Text: n.Text, ByAssistant: n.Source == "model", ConversationId: n.From, CreatedUnix: n.Created / 1000, UpdatedUnix: n.Changed / 1000}
}

// saveNewMemory writes a note by hand, a new one when id is empty. After a correction it gives the id for an undo as well.
func (s *Service) saveNewMemory(ctx context.Context, adminID string, user *quipuembed.UserMemory, id, text string) (*adminv1.MemoryNote, string, error) {
	var changes []quipuembed.Change
	var err error
	if id == "" {
		changes, err = user.Notes.Add(ctx, text, quipuembed.AddOptions{NoModel: true})
	} else {
		number, parseErr := strconv.ParseInt(id, 10, 64)
		if parseErr != nil {
			// a tab opened before the switch: the note it knows has a number now
			note, err := s.st.AssistantNoteMoved(ctx, id, adminID)
			if err != nil || note.Moved <= 0 {
				return nil, "", connect.NewError(connect.CodeNotFound, errors.New("memory note not found"))
			}
			number = note.Moved
		}
		changes, err = editNote(ctx, user, number, text)
	}
	switch quipuembed.CodeOf(err) {
	case "":
	case quipuembed.CodeID:
		return nil, "", connect.NewError(connect.CodeNotFound, errors.New("memory note not found"))
	case quipuembed.CodeFull:
		return nil, "", codeConnect("too_many_notes")
	case quipuembed.CodeLong, quipuembed.CodeText:
		return nil, "", codeConnect("note_too_long")
	case quipuembed.CodeKnown:
		return nil, "", connect.NewError(connect.CodeAlreadyExists, errors.New("the memory has this note already"))
	case quipuembed.CodeStale:
		return nil, "", codeConnect("memory_cleared")
	case quipuembed.CodeSecret:
		return nil, "", connect.NewError(connect.CodeInvalidArgument, errors.New("the note looks like a password or a key"))
	default:
		return nil, "", err
	}
	s.dropOldNotes(ctx, adminID, changes)
	notes, err := user.Notes.List(ctx)
	if err != nil {
		return nil, "", err
	}
	for _, n := range notes {
		if len(changes) > 0 && n.ID == changes[0].ID || len(changes) == 0 && strconv.FormatInt(n.ID, 10) == id {
			undo := ""
			if len(changes) > 0 && changes[0].Do == "replace" {
				undo = undoID(changes[0])
			}
			return memoryNote(n), undo, nil
		}
	}
	return nil, "", connect.NewError(connect.CodeNotFound, errors.New("memory note not found"))
}

// editNote corrects a note and says what it was: the module tells that only of the model's changes.
func editNote(ctx context.Context, user *quipuembed.UserMemory, number int64, text string) ([]quipuembed.Change, error) {
	notes, err := user.Notes.List(ctx)
	if err != nil {
		return nil, err
	}
	changes, err := user.Notes.Edit(ctx, number, text, "")
	if at := slices.IndexFunc(notes, func(n quipuembed.Note) bool { return n.ID == number }); at >= 0 {
		for i := range changes {
			changes[i].Before = &notes[at].Text
		}
	}
	return changes, err
}

// clearNewMemory erases the notes of the new memory at once, those kept for an undo too, and says how many there were. It writes a
// record even where there is none: a Learn under way then finds its notes stale. A record that does not open is removed.
func (s *Service) clearNewMemory(ctx context.Context, adminID string) (int64, error) {
	if s.memory.module() == nil {
		if _, err := s.st.AssistantMemoryState(ctx, adminID); errors.Is(err, store.ErrNotFound) {
			return 0, nil
		} else if err != nil {
			return 0, err
		}
		return 0, connect.NewError(connect.CodeUnavailable, errors.New("the memory does not answer now")) // its notes would be back with the module
	}
	user, err := s.memoryOf(adminID)
	if err != nil {
		return 0, err
	}
	notes, err := user.Notes.List(ctx)
	if memoryBusy(err) {
		return 0, err // the record may be whole: thrown away, its numbers would begin anew under the buttons of old answers
	}
	if err != nil {
		return 0, user.Forget(ctx) // the module sees to it that no call that began before brings a note back
	}
	return int64(len(notes)), memoryRefusal(user.Notes.Clear(ctx))
}

func (s *Service) requireAccess(ctx context.Context, admin store.Admin) error {
	access, err := s.access(ctx, admin)
	if err != nil {
		return err
	}
	if !access.Available {
		return codeConnect(access.Reason)
	}
	return nil
}
