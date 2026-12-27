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

// listMemory reads the notes of the old memory. forModel leaves out those the new memory refused, a password or a key for one: they
// are for the admin's eyes only, whichever memory is on.
func (s *Service) listMemory(ctx context.Context, adminID string, forModel bool) ([]*adminv1.MemoryNote, error) {
	rows, err := s.st.R.QueryContext(ctx, `SELECT id,text_enc,by_assistant,conversation_id,created_at,updated_at FROM assistant_memory WHERE admin_id=? AND NOT (? AND moved_id=?) ORDER BY updated_at DESC,id`, adminID, forModel, store.AssistantNoteRefused)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*adminv1.MemoryNote
	for rows.Next() {
		var id, conversation string
		var sealed []byte
		var by int
		var created, updated int64
		if err = rows.Scan(&id, &sealed, &by, &conversation, &created, &updated); err != nil {
			return nil, err
		}
		text, err := openText(s.vault, sealed, MemoryAAD(id))
		if err != nil {
			return nil, err
		}
		out = append(out, &adminv1.MemoryNote{Id: id, Text: text, ByAssistant: by != 0, ConversationId: conversation, CreatedUnix: created, UpdatedUnix: updated})
	}
	return out, rows.Err()
}

func (s *Service) ListMemory(ctx context.Context, _ *connect.Request[adminv1.ListMemoryRequest]) (*connect.Response[adminv1.ListMemoryResponse], error) {
	admin, err := adminFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err = s.requireAccess(ctx, admin); err != nil {
		return nil, err
	}
	var notes []*adminv1.MemoryNote
	if user := s.newMemory(ctx, admin); user != nil {
		notes, err = listNewMemory(ctx, user)
	} else {
		notes, err = s.listMemory(ctx, admin.ID, false)
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.ListMemoryResponse{Notes: notes}), nil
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
		note, err := s.saveNewMemory(ctx, admin.ID, user, req.Msg.Id, req.Msg.Text)
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(&adminv1.SaveMemoryResponse{Note: note}), nil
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
	if err = s.forgetAssistantMemory(ctx, admin, req.Msg.Id); errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("memory note not found"))
	} else if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.DeleteMemoryResponse{}), nil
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
	deleted, err := s.st.DeleteAssistantMemoryAll(ctx, admin.ID)
	if err != nil {
		return nil, err
	}
	cleared, err := s.clearNewMemory(ctx, admin.ID)
	if err != nil {
		return nil, err
	}
	if user != nil {
		deleted = cleared // the old notes were carried over: they are the same ones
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
func (s *Service) forgetAssistantMemory(ctx context.Context, admin store.Admin, id string) error {
	if user := s.newMemory(ctx, admin); user != nil {
		number, err := strconv.ParseInt(id, 10, 64)
		old := err != nil
		if old {
			note, err := s.st.AssistantNoteMoved(ctx, id, admin.ID)
			if err != nil {
				return err
			}
			number = note.Moved
		}
		if number > 0 {
			changes, err := user.Notes.Remove(ctx, number)
			if old && quipuembed.CodeOf(err) == quipuembed.CodeID {
				changes, err = []quipuembed.Change{{Do: "remove", ID: number}}, nil // gone there already, and the old note stayed
			}
			if err != nil {
				return memoryNotFound(err)
			}
			s.dropOldNotes(ctx, admin.ID, changes)
			return nil
		}
	}
	if err := s.memory.lockMoving(ctx); err != nil {
		return err
	}
	defer s.memory.unlockMoving()
	// a closed tab does not stop it halfway: the copy gone and the old note left would bring the note back
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), memoryCloseWait)
	defer cancel()
	if err := s.dropCarried(ctx, admin.ID, id); err != nil {
		return err
	}
	deleted, err := s.st.DeleteAssistantMemory(ctx, id, admin.ID)
	if err != nil {
		return err
	}
	if !deleted {
		return store.ErrNotFound
	}
	return nil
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
	if _, err = user.Notes.Remove(ctx, moved); !errors.Is(memoryNotFound(err), store.ErrNotFound) {
		return err
	}
	return nil
}

func memoryNotFound(err error) error {
	if quipuembed.CodeOf(err) == quipuembed.CodeID {
		return store.ErrNotFound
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

// saveNewMemory writes a note by hand, a new one when id is empty.
func (s *Service) saveNewMemory(ctx context.Context, adminID string, user *quipuembed.UserMemory, id, text string) (*adminv1.MemoryNote, error) {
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
				return nil, connect.NewError(connect.CodeNotFound, errors.New("memory note not found"))
			}
			number = note.Moved
		}
		changes, err = editNote(ctx, user, number, text)
	}
	switch quipuembed.CodeOf(err) {
	case "":
	case quipuembed.CodeID:
		return nil, connect.NewError(connect.CodeNotFound, errors.New("memory note not found"))
	case quipuembed.CodeFull:
		return nil, codeConnect("too_many_notes")
	case quipuembed.CodeLong, quipuembed.CodeText:
		return nil, codeConnect("note_too_long")
	case quipuembed.CodeKnown:
		return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("the memory has this note already"))
	case quipuembed.CodeSecret:
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("the note looks like a password or a key"))
	default:
		return nil, err
	}
	s.dropOldNotes(ctx, adminID, changes)
	notes, err := user.Notes.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, n := range notes {
		if len(changes) > 0 && n.ID == changes[0].ID || len(changes) == 0 && strconv.FormatInt(n.ID, 10) == id {
			return memoryNote(n), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("memory note not found"))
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
// record even where there is none: a Learn under way then finds its notes stale. A record that does not open is removed whole.
func (s *Service) clearNewMemory(ctx context.Context, adminID string) (int64, error) {
	if s.memory.module() == nil {
		return 0, nil
	}
	user, err := s.memoryOf(adminID)
	if err != nil {
		return 0, err
	}
	notes, err := user.Notes.List(ctx)
	if err != nil {
		return 0, user.Forget(ctx)
	}
	return int64(len(notes)), user.Notes.Clear(ctx)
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
