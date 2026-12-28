//go:build !js

package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	quipuembed "github.com/limeflash/quipu-embed/go"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/assistant/memorycore"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

func init() { memoryRecallTime = time.Minute }

// asModel answers a memory call of the panel with a model of the module.
func asModel(model quipuembed.Model) func(context.Context, modelRequest) (modelResponse, error) {
	return func(ctx context.Context, r modelRequest) (modelResponse, error) {
		var prompt struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal(r.History[0], &prompt); err != nil {
			return modelResponse{}, err
		}
		reply, err := model(ctx, quipuembed.ModelRequest{System: r.Stable, User: prompt.Content})
		return modelResponse{Text: reply.Text, InputTokens: 10, OutputTokens: 5, UsageReported: true}, err
	}
}

// forgets is a model that removes a note on the person's word.
func forgets(id int) quipuembed.Model {
	return func(_ context.Context, r quipuembed.ModelRequest) (quipuembed.ModelReply, error) {
		_, message, _ := strings.Cut(r.User, "<message>")
		message, _, _ = strings.Cut(message, "</message>")
		b, _ := json.Marshal(map[string]any{"said": []string{}, "changes": []any{map[string]any{"do": "remove", "id": id, "quote": strings.TrimSpace(message)}}})
		return quipuembed.ModelReply{Text: string(b)}, nil
	}
}

type memoryFixture struct {
	*assistantFixture
	log *lockedLog
}

type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func newMemoryFixture(t *testing.T, remember func(context.Context, modelRequest) (modelResponse, error)) *memoryFixture {
	t.Helper()
	f := &memoryFixture{assistantFixture: newAssistantFixture(t), log: &lockedLog{}}
	f.service.log = slog.New(slog.NewTextHandler(f.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f.adapter.remember = remember
	return f
}

func (f *memoryFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.st.W.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// as makes the person of the fixture somebody else than the owner.
func (f *memoryFixture) as(t *testing.T, role string) {
	t.Helper()
	f.exec(t, `UPDATE admin SET role=? WHERE id=?`, role, f.admin.ID)
	f.admin.Role = role
}

func (f *memoryFixture) say(t *testing.T, conversationID, text string) (string, []*adminv1.ChatResponse) {
	t.Helper()
	stream, err := f.client.Chat(t.Context(), connect.NewRequest(&adminv1.ChatRequest{ConversationId: conversationID, Text: text}))
	if err != nil {
		t.Fatal(err)
	}
	events := drainChat(t, stream)
	if end := events[len(events)-1].GetDone().GetEnd(); end != "end" {
		t.Fatalf("the turn ended with %v", events[len(events)-1])
	}
	return events[0].GetStarted().GetConversationId(), events
}

func rememberedTexts(events []*adminv1.ChatResponse) []string {
	var out []string
	for _, e := range events {
		if n := e.GetRemembered(); n != nil {
			out = append(out, n.Text)
		}
	}
	return out
}

func (f *memoryFixture) oldNote(t *testing.T, id, text string) {
	t.Helper()
	if err := f.st.InsertAssistantMemory(t.Context(), id, f.admin.ID, f.vault.Seal([]byte(text), MemoryAAD(id)), false, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE assistant_memory SET moved_id=0 WHERE id=?`, id) // written before there was a new memory
}

func (f *memoryFixture) ctx(t *testing.T) context.Context {
	return auth.WithAdmin(t.Context(), f.admin)
}

func (f *memoryFixture) listed(t *testing.T) []string {
	t.Helper()
	resp, err := f.service.ListMemory(f.ctx(t), connect.NewRequest(&adminv1.ListMemoryRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, n := range resp.Msg.Notes {
		out = append(out, n.Text)
	}
	slices.Sort(out)
	return out
}

// stored reads the new memory whether or not the admin uses it.
func (f *memoryFixture) stored(t *testing.T) []string {
	t.Helper()
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	return noteTexts(t, user)
}

// settle waits for the memory's work that outlives a turn.
func (f *memoryFixture) settle() { f.service.memory.jobs.Wait() }

// lastAnswerRequest is the last call of an answer; the calls for titles carry no tools.
func (f *memoryFixture) lastAnswerRequest() modelRequest {
	var last modelRequest
	for _, r := range f.adapter.requests() {
		if len(r.Tools) > 0 {
			last = r
		}
	}
	return last
}

func toolNames(r modelRequest) []string {
	var out []string
	for _, t := range r.Tools {
		out = append(out, t.Name)
	}
	return out
}

const oldMemoryHead = "- the old note"

// One memory goes into an answer, by the switch: the block of the new one, or the notes of the old one.
func TestOneMemoryPerAnswer(t *testing.T) {
	for name, c := range map[string]struct {
		role          string
		audience      int
		fresh, learns bool
	}{
		"the owner":                          {store.RoleOwner, 1, true, true},
		"an admin while it is the owner's":   {store.RoleHelper, 1, false, false},
		"an admin once it is everybody's":    {store.RoleHelper, 2, true, true},
		"a read-only admin with the new one": {store.RoleReadonly, 2, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.as(t, c.role)
			f.exec(t, `UPDATE assistant_settings SET memory_audience=? WHERE id=1`, c.audience)
			f.oldNote(t, "mem_1", "the old note")
			f.say(t, "", "is the old note there")
			f.settle()

			r := f.adapter.requests()[0]
			if got := strings.Contains(r.System, "[1] the old note"); got != c.fresh {
				t.Errorf("the new memory's block is there: %v, want %v\n%s", got, c.fresh, r.System)
			}
			if got := strings.Contains(r.System, oldMemoryHead); got == c.fresh {
				t.Errorf("the old memory's notes are there: %v\n%s", got, r.System)
			}
			writes := c.role != store.RoleReadonly
			if tools := toolNames(r); slices.Contains(tools, "memory_save") != (writes && !c.fresh) || slices.Contains(tools, "memory_forget") != writes {
				t.Errorf("memory tools = %v", tools)
			}
			if got := len(f.adapter.memoryRequests()) == 1; got != c.learns {
				t.Errorf("memory calls = %d, want learning %v", len(f.adapter.memoryRequests()), c.learns)
			}
		})
	}
}

func TestMemoryLearnsFromTheMessage(t *testing.T) {
	f := newMemoryFixture(t, asModel(remembers))
	f.adapter.defaultResponse = modelResponse{Text: strings.Repeat("я", 3000) + "the end of the answer"}
	conversation, events := f.say(t, "", "nl1 is the test node")
	if got := rememberedTexts(events); !slices.Equal(got, []string{"nl1 is the test node"}) {
		t.Fatalf("remembered = %q", got)
	}
	var kept string
	if err := f.st.R.QueryRowContext(t.Context(), `SELECT id FROM assistant_message WHERE conversation_id=? AND role='assistant'`, conversation).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	resp, err := f.service.GetConversation(f.ctx(t), connect.NewRequest(&adminv1.GetConversationRequest{Id: conversation}))
	if err != nil {
		t.Fatal(err)
	}
	last := resp.Msg.Messages[len(resp.Msg.Messages)-1]
	if len(last.Remembered) != 1 || last.Remembered[0].Id != "1" || last.Remembered[0].ConversationId != conversation {
		t.Fatalf("the stored answer remembers %+v", last.Remembered)
	}

	f.say(t, conversation, "and which node is for tests")
	requests := f.adapter.memoryRequests()
	first, second := requests[0], requests[1]
	if first.System != "" || first.Stable == "" || first.MaxOutputTokens != memoryOutput || first.Effort != adminv1.AssistantEffort_ASSISTANT_EFFORT_QUICK || first.Model != "deepseek-flash" {
		t.Fatalf("memory request = %+v", first)
	}
	// the module cuts the previous answer to its last 2000 characters
	if before := string(second.History[0]); !strings.Contains(before, "the end of the answer") || strings.Count(before, "я") != 2000-len("the end of the answer") {
		t.Fatalf("the previous answer goes with %d of its letters", strings.Count(before, "я"))
	}
	if got := f.lastAnswerRequest().System; !strings.Contains(got, "[1] nl1 is the test node") {
		t.Fatalf("the next answer does not know the note:\n%s", got)
	}
	var spent int64
	if err := f.st.R.QueryRowContext(t.Context(), `SELECT sum(value) FROM assistant_memory_count WHERE admin_id=? AND counter=?`, f.admin.ID, memorySpent).Scan(&spent); err != nil || spent <= 0 {
		t.Fatalf("the memory's spending = %d, %v", spent, err)
	}
}

// Claude refuses an empty system block, so the module's prompt must be the first one and nothing may follow it empty.
func TestMemoryRequestHasNoEmptySystemBlock(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.say(t, "", "hello there")
	wire, err := anthropicWireRequest(f.adapter.memoryRequests()[0])
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		System []struct{ Text string } `json:"system"`
	}
	if err := json.Unmarshal(wire, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.System) != 1 || strings.TrimSpace(body.System[0].Text) == "" {
		t.Fatalf("system blocks = %+v", body.System)
	}
}

// A direct request is done before the answer, and the answer is told how it went.
func TestDirectMemoryRequestComesBeforeTheAnswer(t *testing.T) {
	f := newMemoryFixture(t, asModel(remembers))
	f.say(t, "", "remember that nl1 is a test node")
	if got := f.adapter.requests()[0].System; !strings.Contains(got, "- remembered: ") {
		t.Fatalf("the answer does not know what was remembered:\n%s", got)
	}
	f.adapter.remember = asModel(forgets(1))
	f.say(t, "", "forget that nl1 is a test node")
	if got := f.lastAnswerRequest().System; !strings.Contains(got, "- forgotten: ") {
		t.Fatalf("the answer does not know what was forgotten:\n%s", got)
	}
	f.adapter.remember = func(context.Context, modelRequest) (modelResponse, error) {
		return modelResponse{}, errors.New("provider is down")
	}
	f.say(t, "", "remember that de1 is mine")
	if got := f.lastAnswerRequest().System; !strings.Contains(got, "did not manage") {
		t.Fatalf("the answer does not know that nothing was remembered:\n%s", got)
	}
	f.settle()
	f.adapter.remember = asModel(remembers)
	f.service.memory.mu.Lock()
	f.service.memory.closed = true // the panel is stopping: no more work beside the answers
	f.service.memory.mu.Unlock()
	f.say(t, "", "remember that nl1 is a test node")
	if got := f.lastAnswerRequest().System; !strings.Contains(got, "did not manage") {
		t.Fatalf("the answer does not know that remembering did not begin:\n%s", got)
	}
}

// However the memory's call fails, the answer comes whole, and the log has neither the text nor the provider's words.
func TestFailingMemoryLeavesTheAnswer(t *testing.T) {
	const words = "nl1 is the secret-sounding node"
	for name, remember := range map[string]func(context.Context, modelRequest) (modelResponse, error){
		"an error": func(context.Context, modelRequest) (modelResponse, error) {
			return modelResponse{}, errors.New("refused: " + words)
		},
		"garbage": func(context.Context, modelRequest) (modelResponse, error) {
			return modelResponse{Text: "sure! " + words}, nil
		},
		"a panic": func(context.Context, modelRequest) (modelResponse, error) { panic(words) },
		"no answer": func(ctx context.Context, _ modelRequest) (modelResponse, error) {
			<-ctx.Done()
			return modelResponse{}, ctx.Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, remember)
			_, events := f.say(t, "", words)
			var text strings.Builder
			for _, e := range events {
				text.WriteString(e.GetTextDelta())
			}
			if text.String() != "answer" || len(rememberedTexts(events)) != 0 {
				t.Fatalf("answer %q, remembered %q", text.String(), rememberedTexts(events))
			}
			f.service.CloseMemory()
			if log := f.log.String(); strings.Contains(log, "secret-sounding") || strings.Contains(log, "provider-key") {
				t.Fatalf("the log has the text or the key:\n%s", log)
			}
		})
	}
}

// slowMemory is a memory call that waits to be let go, and one that sees its context end.
type slowMemory struct{ started, release chan struct{} }

func newSlowMemory() slowMemory {
	return slowMemory{started: make(chan struct{}, 4), release: make(chan struct{})}
}

func (m slowMemory) answer(ctx context.Context, r modelRequest) (modelResponse, error) {
	m.started <- struct{}{}
	select {
	case <-m.release:
		return asModel(remembers)(ctx, r)
	case <-ctx.Done():
		return modelResponse{}, ctx.Err()
	}
}

// A call slower than the wait does not hold the answer back; it finishes after it, unless the access or the switch is gone by then.
func TestSlowMemoryFinishesAfterTheAnswer(t *testing.T) {
	for name, c := range map[string]struct {
		role  string
		after string
		want  []string
	}{
		"left alone":                {store.RoleOwner, "", []string{"nl1 is the test node"}},
		"the switch went off":       {store.RoleHelper, `UPDATE assistant_settings SET memory_audience=1`, nil},
		"the assistant went off":    {store.RoleOwner, `UPDATE assistant_settings SET enabled=0`, nil},
		"the admin's role is other": {store.RoleHelper, `UPDATE admin SET role='readonly'`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			slow := newSlowMemory()
			f := newMemoryFixture(t, slow.answer)
			f.as(t, c.role)
			f.exec(t, `UPDATE assistant_settings SET memory_audience=2`)
			_, events := f.say(t, "", "nl1 is the test node")
			if got := rememberedTexts(events); len(got) != 0 {
				t.Fatalf("remembered %q before the memory answered", got)
			}
			if c.after != "" {
				f.exec(t, c.after)
			}
			close(slow.release)
			f.settle()
			if got := f.stored(t); !slices.Equal(got, c.want) {
				t.Fatalf("notes = %q, want %q", got, c.want)
			}
		})
	}
}

// What ends a turn early ends its memory call at once, and nothing is written.
func TestTurnCutShortRemembersNothing(t *testing.T) {
	for name, cut := range map[string]func(*testing.T, *memoryFixture, string, context.CancelFunc){
		"a stop": func(t *testing.T, f *memoryFixture, conversation string, _ context.CancelFunc) {
			if _, err := f.client.StopTurn(t.Context(), connect.NewRequest(&adminv1.StopTurnRequest{ConversationId: conversation})); err != nil {
				t.Fatal(err)
			}
		},
		"a closed tab": func(_ *testing.T, _ *memoryFixture, _ string, closeTab context.CancelFunc) { closeTab() },
		"a revoked access": func(t *testing.T, f *memoryFixture, _ string, _ context.CancelFunc) {
			f.exec(t, `UPDATE assistant_settings SET enabled=0`)
		},
		"the panel's stop": func(t *testing.T, f *memoryFixture, _ string, closeTab context.CancelFunc) {
			start := time.Now()
			f.service.CloseMemory()
			if took := time.Since(start); took > memoryLearnTime/2 {
				t.Errorf("the memory took %v to close: its call was waited for, not ended", took)
			}
			closeTab()
		},
	} {
		t.Run(name, func(t *testing.T) {
			slow := newSlowMemory()
			ended := make(chan struct{})
			f := newMemoryFixture(t, func(ctx context.Context, r modelRequest) (modelResponse, error) {
				defer close(ended)
				return slow.answer(ctx, r)
			})
			f.adapter.started = make(chan struct{}, 1) // the answer itself hangs until its context ends
			ctx, closeTab := context.WithCancel(t.Context())
			defer closeTab()
			stream, err := f.client.Chat(ctx, connect.NewRequest(&adminv1.ChatRequest{Text: "nl1 is the test node"}))
			if err != nil {
				t.Fatal(err)
			}
			if !stream.Receive() {
				t.Fatal(stream.Err())
			}
			conversation := stream.Msg().GetStarted().GetConversationId()
			<-slow.started
			<-f.adapter.started
			cut(t, f, conversation, closeTab)
			select {
			case <-ended:
			case <-time.After(10 * time.Second):
				t.Fatal("the memory's call goes on")
			}
			for stream.Receive() {
				continue
			}
			f.settle()
			// The record may be there, for a call begins it before the model is asked. The module may be closed.
			record, err := memoryStore{st: f.st, vault: f.vault, now: time.Now}.Load(t.Context(), f.admin.ID)
			if err != nil || record != nil && !strings.Contains(record.Data, `"notes":[]`) {
				t.Fatalf("the record = %+v, %v", record, err)
			}
		})
	}
}

// A closed tab may first show as a send that fails, while the request's context still lives.
func TestFailedSendEndsTheMemoryCall(t *testing.T) {
	slow := newSlowMemory()
	ended := make(chan struct{})
	f := newMemoryFixture(t, func(ctx context.Context, r modelRequest) (modelResponse, error) {
		defer close(ended)
		return slow.answer(ctx, r)
	})
	settings, err := f.service.readSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := f.service.createConversation(t.Context(), f.admin.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	const text = "nl1 is the test node"
	_, _ = f.service.runTurn(f.ctx(t), f.admin, turnInput{conversationID: conversation, settings: settings, providers: []adminv1.AssistantProvider{settings.provider}, effort: settings.effort, userText: text, modelText: text},
		func(e *adminv1.ChatResponse) error {
			if e.GetTextDelta() == "" {
				return nil
			}
			<-slow.started
			return errors.New("the tab is gone")
		})
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the memory's call goes on")
	}
	f.settle()
	if got := f.stored(t); len(got) != 0 { // the record may be there: a call begins it before the model is asked
		t.Fatalf("notes = %q", got)
	}
}

// Near the end of the month's budget the memory gives way to answers: its own, and one of another conversation.
func TestMemoryLeavesTheBudgetToAnswers(t *testing.T) {
	f := newMemoryFixture(t, nil)
	provider := adminv1.AssistantProvider_ASSISTANT_PROVIDER_DEEPSEEK
	f.say(t, "", "a turn that shows what a call reserves")
	answer := f.adapter.requests()[0]
	need := estimatePrice(provider, "deepseek-flash", estimateRequestInputTokens(answer), defaultMaxOutputTokens)
	memory := estimatePrice(provider, "deepseek-flash", estimateRequestInputTokens(f.adapter.memoryRequests()[0]), memoryOutput)
	spend := func(left float64) {
		f.exec(t, `UPDATE assistant_provider SET budget_usd=(SELECT sum(usd) FROM assistant_usage)+? WHERE provider=?`, left, int32(provider))
	}

	calls := len(f.adapter.memoryRequests())
	spend(need * 1.2) // for an answer, not for an answer and the memory beside it
	f.say(t, "", "a turn at the edge of it")
	if got := len(f.adapter.memoryRequests()); got != calls {
		t.Fatalf("the memory called the model %d times with the budget of one answer", got-calls)
	}
	spend(need*2 + memory*0.5) // enough for both now, not for an answer that begins right after
	f.say(t, "", "a turn with a little more")
	if got := len(f.adapter.memoryRequests()); got != calls {
		t.Fatal("the memory left nothing for an answer that begins after it")
	}

	// another conversation of the same admin answers now and will need as much once more
	spend(need*3 + memory*0.5)
	f.service.answerNeeds("another turn", provider, need)
	f.say(t, "", "a turn beside another")
	if got := len(f.adapter.memoryRequests()); got != calls {
		t.Fatal("the memory took what the other conversation's answer needs")
	}
	f.service.answerNeeds("another turn", provider, 0)
	spend(need*4 + memory*1.5)
	f.say(t, "", "a turn with room for both")
	if got := len(f.adapter.memoryRequests()); got != calls+1 {
		t.Fatalf("memory calls = %d, want 1", got-calls)
	}
	f.service.memory.mu.Lock()
	defer f.service.memory.mu.Unlock()
	if len(f.service.memory.answers) != 0 || len(f.service.memory.calls) != 0 {
		t.Fatalf("ended turns are still counted: %v %v", f.service.memory.answers, f.service.memory.calls)
	}
}

// An answer that finds the budget held by a memory call waits for that call instead of failing.
func TestAnswerWaitsForTheMoneyTheMemoryHolds(t *testing.T) {
	slow := newSlowMemory()
	f := newMemoryFixture(t, slow.answer)
	provider := adminv1.AssistantProvider_ASSISTANT_PROVIDER_DEEPSEEK
	key := []byte("provider-key-never-return")
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	l := f.service.learn(f.admin, user, turnProvider{provider: provider, model: "deepseek-flash", budget: 20, adapter: f.adapter, key: key}, quipuembed.LearnInput{Message: "nl1 is the test node"})
	<-slow.started
	request := modelRequest{MaxOutputTokens: defaultMaxOutputTokens}
	need := estimatePrice(provider, "deepseek-flash", estimateRequestInputTokens(request), defaultMaxOutputTokens)
	f.exec(t, `UPDATE assistant_provider SET budget_usd=? WHERE provider=?`, need*1.01, int32(provider))
	if _, err := f.service.reserveCall(t.Context(), f.admin.ID, provider, "deepseek-flash", 20, request); assistantErrorCode(err) != "budget_reached" {
		t.Fatalf("the memory's call does not hold the budget: %v", err)
	}
	// a turn that opens now is not turned away for money that comes back
	f.exec(t, `UPDATE assistant_provider SET budget_usd=(SELECT sum(estimate_usd) FROM assistant_budget_reservation WHERE state='reserved') WHERE provider=?`, int32(provider))
	if _, code := f.service.openTurnProvider(t.Context(), provider); code != "" {
		t.Fatalf("a new turn got %q", code)
	}
	f.exec(t, `UPDATE assistant_provider SET budget_usd=? WHERE provider=?`, need*1.01, int32(provider))
	time.AfterFunc(50*time.Millisecond, func() { close(slow.release) })
	if _, err := f.service.reserveProviderCall(t.Context(), f.admin.ID, provider, "deepseek-flash", 20, request); err != nil {
		t.Fatalf("the answer did not get its money: %v", err)
	}
	<-l.done
}

// A memory call that never ends holds an answer up for a while, not for the whole turn.
func TestAnswerStopsWaitingForAStuckMemoryCall(t *testing.T) {
	was := memoryMoneyWait
	memoryMoneyWait = 50 * time.Millisecond
	t.Cleanup(func() { memoryMoneyWait = was })
	f := newMemoryFixture(t, nil)
	provider := adminv1.AssistantProvider_ASSISTANT_PROVIDER_DEEPSEEK
	stuck := &memoryCallRun{provider: provider, done: make(chan struct{})}
	f.service.memory.mu.Lock()
	f.service.memory.calls[stuck] = struct{}{}
	f.service.memory.mu.Unlock()
	t.Cleanup(func() {
		f.service.memory.mu.Lock()
		delete(f.service.memory.calls, stuck)
		f.service.memory.mu.Unlock()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	start := time.Now()
	_, err := f.service.reserveProviderCall(ctx, f.admin.ID, provider, "deepseek-flash", 0, modelRequest{MaxOutputTokens: defaultMaxOutputTokens})
	if assistantErrorCode(err) != "budget_reached" || ctx.Err() != nil {
		t.Fatalf("err = %v, the turn's time: %v", err, ctx.Err())
	}
	if time.Since(start) < memoryMoneyWait {
		t.Fatal("the call was not waited for")
	}
}

// The old notes come over once: neither a second run nor the old table brings back what was forgotten.
func TestOldNotesAreCarriedOverOnce(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "nl1 is the test node")
	f.oldNote(t, "mem_2", "answer briefly")
	f.oldNote(t, "mem_3", "the password is hunter2-Xy7!qP")
	if got := f.listed(t); !slices.Equal(got, []string{"answer briefly", "nl1 is the test node"}) {
		t.Fatalf("carried over = %q", got)
	}
	var refused int64
	if err := f.st.R.QueryRowContext(t.Context(), `SELECT moved_id FROM assistant_memory WHERE id='mem_3'`).Scan(&refused); err != nil || refused != -1 {
		t.Fatalf("the password's mark = %d, %v", refused, err)
	}
	// a stop between the copy and its mark
	f.exec(t, `UPDATE assistant_memory SET moved_id=0 WHERE id='mem_2'`)
	if got := f.listed(t); len(got) != 2 {
		t.Fatalf("a second run made %q", got)
	}

	// the button under an old answer knows the old id
	if _, err := f.service.DeleteMemory(f.ctx(t), connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: "mem_1"})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SaveMemory(f.ctx(t), connect.NewRequest(&adminv1.SaveMemoryRequest{Id: "2", Text: "answer at length"})); err != nil {
		t.Fatal(err)
	}
	if got := f.listed(t); !slices.Equal(got, []string{"answer at length"}) {
		t.Fatalf("notes = %q", got)
	}
	var left int
	if err := f.st.R.QueryRowContext(t.Context(), `SELECT count(*) FROM assistant_memory WHERE moved_id>=0`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d old notes could come back with the old memory, %v", left, err)
	}

	f.oldNote(t, "mem_4", "de1 is for the family")
	if _, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{})); err != nil {
		t.Fatal(err)
	}
	if got := f.listed(t); len(got) != 0 {
		t.Fatalf("after forgetting everything: %q", got)
	}
}

// marks gives moved_id of the old notes that are left.
func (f *memoryFixture) marks(t *testing.T) map[string]int64 {
	t.Helper()
	rows, err := f.st.R.QueryContext(t.Context(), `SELECT id,moved_id FROM assistant_memory`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var moved int64
		if err := rows.Scan(&id, &moved); err != nil {
			t.Fatal(err)
		}
		out[id] = moved
	}
	return out
}

// The dates come over with the notes; one that is not known or still to come is now.
func TestOldNotesKeepTheirDates(t *testing.T) {
	f := newMemoryFixture(t, nil)
	start := time.Now().Unix()
	for id, created := range map[string]int64{"mem_1": 1_600_000_000, "mem_2": 1_700_000_000, "mem_3": 0, "mem_4": start + 1_000_000} {
		f.oldNote(t, id, "the note "+id)
		f.exec(t, `UPDATE assistant_memory SET created_at=? WHERE id=?`, created, id)
	}
	resp, err := f.service.ListMemory(f.ctx(t), connect.NewRequest(&adminv1.ListMemoryRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, n := range resp.Msg.Notes {
		if n.CreatedUnix != n.UpdatedUnix {
			t.Errorf("%q changed at %d, created at %d", n.Text, n.UpdatedUnix, n.CreatedUnix)
		}
		if n.CreatedUnix >= start && n.CreatedUnix <= time.Now().Unix() {
			n.CreatedUnix = start
		}
		got[n.Text] = n.CreatedUnix
	}
	want := map[string]int64{"the note mem_1": 1_600_000_000, "the note mem_2": 1_700_000_000, "the note mem_3": start, "the note mem_4": start}
	if !maps.Equal(got, want) {
		t.Fatalf("dates = %v, want %v", got, want)
	}
}

// Notes that do not fit wait for a place, the refused ones stay in the old table with their mark, and the log counts them without text.
func TestEveryOldNoteIsAccountedFor(t *testing.T) {
	f := newMemoryFixture(t, nil)
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	var there []quipuembed.ImportNote
	for i := range 197 {
		there = append(there, quipuembed.ImportNote{Text: fmt.Sprintf("an earlier note %d", i)})
	}
	if _, err := user.Notes.Import(t.Context(), there, quipuembed.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	f.oldNote(t, "mem_01", "the password is hunter2-Xy7!qP")
	f.oldNote(t, "mem_02", strings.Repeat("long ", 100))
	for i := 3; i <= 7; i++ {
		f.oldNote(t, fmt.Sprintf("mem_%02d", i), fmt.Sprintf("the old note %d", i))
	}
	f.exec(t, `UPDATE assistant_memory SET created_at=1700000000`)
	f.listed(t)
	want := map[string]int64{"mem_01": -1, "mem_02": -1, "mem_03": 198, "mem_04": 199, "mem_05": 200, "mem_06": 0, "mem_07": 0}
	if got := f.marks(t); !maps.Equal(got, want) {
		t.Fatalf("marks = %v, want %v", got, want)
	}
	if log := f.log.String(); !strings.Contains(log, `refused="map[long:1 secret:1]" damaged=0 waiting=2`) || strings.Contains(log, "hunter2") {
		t.Fatalf("the log = %s", log)
	}
	if _, err := user.Notes.Remove(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	f.listed(t)
	want["mem_06"] = 201
	if got := f.marks(t); !maps.Equal(got, want) {
		t.Fatalf("marks after a place came free = %v, want %v", got, want)
	}
}

// The panel stops after the notes came over and before they were marked. The next run makes no copies, and what was deleted or
// forgotten in between stays gone.
func TestStopBetweenTheCopyAndItsMark(t *testing.T) {
	for name, c := range map[string]struct {
		between func(*testing.T, *memoryFixture, *quipuembed.UserMemory)
		want    []string
		marks   map[string]int64
	}{
		"nothing happens": {func(*testing.T, *memoryFixture, *quipuembed.UserMemory) {}, []string{"answer briefly", "nl1 is the test node"}, map[string]int64{"mem_1": 1, "mem_2": 2}},
		"a note is deleted": {func(t *testing.T, _ *memoryFixture, user *quipuembed.UserMemory) {
			if _, err := user.Notes.Remove(t.Context(), 1); err != nil {
				t.Fatal(err)
			}
		}, []string{"answer briefly"}, map[string]int64{"mem_1": -3, "mem_2": 2}},
		"everything is forgotten": {func(t *testing.T, f *memoryFixture, _ *quipuembed.UserMemory) {
			if _, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{})); err != nil {
				t.Fatal(err)
			}
		}, nil, map[string]int64{}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.oldNote(t, "mem_1", "nl1 is the test node")
			f.oldNote(t, "mem_2", "answer briefly")
			user, err := f.service.memoryOf(f.admin.ID)
			if err != nil {
				t.Fatal(err)
			}
			f.exec(t, `CREATE TRIGGER stop BEFORE UPDATE ON assistant_memory BEGIN SELECT RAISE(ABORT,'stopped'); END`)
			if err := f.service.carryNotes(t.Context(), f.admin.ID, user); err == nil {
				t.Fatal("the marks were written")
			}
			if got := f.stored(t); len(got) != 2 {
				t.Fatalf("copied before the stop = %q", got)
			}
			c.between(t, f, user)
			f.exec(t, `DROP TRIGGER stop`)
			if got := f.listed(t); !slices.Equal(got, c.want) {
				t.Errorf("notes = %q, want %q", got, c.want)
			}
			if got := f.marks(t); !maps.Equal(got, c.marks) {
				t.Errorf("marks = %v, want %v", got, c.marks)
			}
		})
	}
}

// "Forget everything" pressed while the old notes come over waits for them and takes both.
func TestForgetAllDuringTheCopy(t *testing.T) {
	// the helper is on the old memory: nothing but "Forget everything" itself waits there
	for _, role := range []string{store.RoleOwner, store.RoleHelper} {
		t.Run(role, func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.oldNote(t, "mem_1", "nl1 is the test node")
			user, err := f.service.memoryOf(f.admin.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.service.memory.lockMoving(t.Context()); err != nil {
				t.Fatal(err)
			}
			f.as(t, role)
			forgotten := make(chan error, 1)
			go func() {
				_, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{}))
				forgotten <- err
			}()
			select {
			case err := <-forgotten:
				t.Fatalf("it did not wait for the copy: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			if _, err := user.Notes.Import(t.Context(), []quipuembed.ImportNote{{Text: "nl1 is the test node"}}, quipuembed.ImportOptions{}); err != nil {
				t.Fatal(err)
			}
			f.exec(t, `UPDATE assistant_memory SET moved_id=1`)
			f.service.memory.unlockMoving()
			if err := <-forgotten; err != nil {
				t.Fatal(err)
			}
			f.as(t, store.RoleOwner)
			if got, marks := f.listed(t), f.marks(t); len(got) != 0 || len(marks) != 0 {
				t.Fatalf("notes = %q, old ones %v", got, marks)
			}
		})
	}
}

// "Forget everything" that fails halfway says so and leaves nothing that would come over again; pressed once more, it takes the rest.
func TestForgetAllThatFailsHalfway(t *testing.T) {
	for name, c := range map[string]struct {
		trigger  string
		old, now int
	}{
		"at the old notes": {`CREATE TRIGGER stop BEFORE DELETE ON assistant_memory BEGIN SELECT RAISE(ABORT,'stopped'); END`, 1, 1},
		"at the new ones":  {`CREATE TRIGGER stop BEFORE UPDATE ON assistant_memory_state BEGIN SELECT RAISE(ABORT,'stopped'); END`, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.oldNote(t, "mem_1", "nl1 is the test node")
			f.listed(t)
			forget := func() error {
				_, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{}))
				return err
			}
			f.exec(t, c.trigger)
			if err := forget(); err == nil {
				t.Fatal("it says that all is forgotten")
			}
			if old, now := len(f.marks(t)), len(f.stored(t)); old != c.old || now != c.now {
				t.Fatalf("%d old and %d new notes are left, want %d and %d", old, now, c.old, c.now)
			}
			f.exec(t, `DROP TRIGGER stop`)
			if err := forget(); err != nil {
				t.Fatal(err)
			}
			if got := f.listed(t); len(got) != 0 || len(f.marks(t)) != 0 {
				t.Fatalf("notes = %q", got)
			}
		})
	}
}

// A note edited on the old memory so little that the module calls it the same comes over again.
func TestSmallEditOnTheOldMemoryComesOver(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "answer briefly")
	f.listed(t)
	f.as(t, store.RoleHelper)
	if _, err := f.service.SaveMemory(f.ctx(t), connect.NewRequest(&adminv1.SaveMemoryRequest{Id: "mem_1", Text: "Answer briefly!"})); err != nil {
		t.Fatal(err)
	}
	f.as(t, store.RoleOwner)
	if got := f.listed(t); !slices.Equal(got, []string{"Answer briefly!"}) {
		t.Fatalf("notes = %q", got)
	}
}

// Notes the module calls the same share a number, so deleting or correcting it takes all of them.
func TestLikeNotesAreCarriedOverAsOne(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "Ёлка is the test node")
	f.oldNote(t, "mem_2", "елка is the test node.")
	f.oldNote(t, "mem_3", "Answer briefly")
	f.oldNote(t, "mem_4", "answer, briefly!")
	if got := f.listed(t); len(got) != 2 {
		t.Fatalf("carried over = %q", got)
	}
	if _, err := f.service.DeleteMemory(f.ctx(t), connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: "1"})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SaveMemory(f.ctx(t), connect.NewRequest(&adminv1.SaveMemoryRequest{Id: "2", Text: "answer at length"})); err != nil {
		t.Fatal(err)
	}
	if got := f.listed(t); !slices.Equal(got, []string{"answer at length"}) {
		t.Fatalf("what was forgotten or corrected came back: %q", got)
	}
}

// The module knows an imported note by the words it came with, also after its correction. The same words noted on the old memory later
// are not that note: its number would tie the two together.
func TestOldWordsOfACorrectedNote(t *testing.T) {
	for name, c := range map[string]struct {
		mark, want int64
		notes      []string
	}{
		"noted again":             {0, -3, []string{"answer at length"}},
		"edited back by a person": {-2, 2, []string{"answer at length", "answer briefly"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.oldNote(t, "mem_1", "answer briefly")
			f.listed(t)
			if _, err := f.service.SaveMemory(f.ctx(t), connect.NewRequest(&adminv1.SaveMemoryRequest{Id: "1", Text: "answer at length"})); err != nil {
				t.Fatal(err)
			}
			f.oldNote(t, "mem_2", "answer briefly")
			f.exec(t, `UPDATE assistant_memory SET moved_id=?`, c.mark)
			for range 2 {
				if got := f.listed(t); !slices.Equal(got, c.notes) {
					t.Fatalf("notes = %q, want %q", got, c.notes)
				}
			}
			if got := f.marks(t); !maps.Equal(got, map[string]int64{"mem_2": c.want}) {
				t.Fatalf("marks = %v, want %d", got, c.want)
			}
			if log := f.log.String(); strings.Count(log, "forgotten:1") != map[bool]int{true: 1}[c.want < 0] { // refused once, then left alone
				t.Fatalf("the log = %s", log)
			}
		})
	}
}

// The panel and the module agree on which texts are the same note, in the scripts of the panel's languages too.
func TestLikeNotesAreTheModulesOwn(t *testing.T) {
	f := newMemoryFixture(t, nil)
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{
		{"Ёлка, на nl1!", "елка на NL1"},
		{"İstanbul node", "istanbul node"},
		{"ISTANBUL node", "ıstanbul node"},
		{"a\u0345b", "a b"},
		{"کتابِ من", "کتاب من"},
		{"مُحَمَّد", "محمد"},
		{"می‌روم", "می روم"},
		{"节点一。", "节点一"},
		{"x² ½ Ⅷ", "X² ½ ⅷ"},
		{"Straße ΟΔΟΣ", "straße οδος"},
		{"й", "и\u0306"},
	} {
		if err := user.Notes.Clear(t.Context()); err != nil {
			t.Fatal(err)
		}
		got, err := user.Notes.Import(t.Context(), []quipuembed.ImportNote{{Text: c[0]}, {Text: c[1]}}, quipuembed.ImportOptions{})
		if err != nil || got[0].Reason != "" {
			t.Fatalf("%q: %v, %v", c, got, err)
		}
		if same := plainNote(c[0]) == plainNote(c[1]); same != (got[1].Reason == quipuembed.CodeKnown) {
			t.Errorf("%q: the same here %v, in the module %q", c, same, got[1].Reason)
		}
	}
}

// A deletion on the old memory that stops halfway leaves the note in the new one too, not hidden from it behind a mark.
func TestStoppedDeletionLeavesTheNote(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "answer briefly")
	f.listed(t)
	f.as(t, store.RoleHelper)
	f.exec(t, `CREATE TRIGGER stop BEFORE UPDATE ON assistant_memory BEGIN SELECT RAISE(ABORT,'stopped'); END`)
	if _, err := f.service.DeleteMemory(f.ctx(t), connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: "mem_1"})); err == nil {
		t.Fatal("it says that the note is gone")
	}
	f.exec(t, `DROP TRIGGER stop`)
	f.as(t, store.RoleOwner)
	if got := f.listed(t); !slices.Equal(got, []string{"answer briefly"}) {
		t.Fatalf("notes = %q", got)
	}
}

// The note is gone or corrected in the new memory, and its old row could not be removed: the next turn sees that, so the assistant does
// not read the old text when the old memory has to serve.
func TestOldRowLeftBehindIsNotReadAgain(t *testing.T) {
	for name, do := range map[string]func(*memoryFixture) error{
		"deleted": func(f *memoryFixture) error {
			_, err := f.service.DeleteMemory(f.ctx(t), connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: "1"}))
			return err
		},
		"corrected": func(f *memoryFixture) error {
			_, err := f.service.SaveMemory(f.ctx(t), connect.NewRequest(&adminv1.SaveMemoryRequest{Id: "1", Text: "answer at length"}))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.oldNote(t, "mem_1", "answer briefly")
			f.oldNote(t, "mem_2", "nl1 is the test node")
			f.listed(t)
			f.exec(t, `CREATE TRIGGER stop BEFORE DELETE ON assistant_memory BEGIN SELECT RAISE(ABORT,'stopped'); END`)
			if err := do(f); err != nil {
				t.Fatal(err)
			}
			f.listed(t)
			if got := f.marks(t); got["mem_1"] != -3 || got["mem_2"] != 2 {
				t.Fatalf("marks = %v", got)
			}
			notes, err := f.service.listMemory(t.Context(), f.admin.ID, true)
			if err != nil || len(notes) != 1 || notes[0].Text != "nl1 is the test node" {
				t.Fatalf("the assistant reads %v, %v", notes, err)
			}
		})
	}
}

// closedTab is the context of a request whose tab closes the moment the lock of the move is taken.
type closedTab struct {
	context.Context
	moving chan struct{}
}

func (c closedTab) Err() error {
	if len(c.moving) > 0 {
		return context.Canceled
	}
	return c.Context.Err()
}

func (c closedTab) Done() <-chan struct{} {
	if len(c.moving) > 0 {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return c.Context.Done()
}

// A tab closed while a note is deleted or edited on the old memory leaves neither half done: the copy gone and the old text still
// there would bring that text back.
func TestClosedTabDoesNotStopADeletionHalfway(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(*memoryFixture, context.Context) error
		want []string
	}{
		"deleted": {func(f *memoryFixture, ctx context.Context) error {
			_, err := f.service.DeleteMemory(ctx, connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: "mem_1"}))
			return err
		}, nil},
		"edited": {func(f *memoryFixture, ctx context.Context) error {
			_, err := f.service.SaveMemory(ctx, connect.NewRequest(&adminv1.SaveMemoryRequest{Id: "mem_1", Text: "answer at length"}))
			return err
		}, []string{"answer at length"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.oldNote(t, "mem_1", "answer briefly")
			f.listed(t)
			f.as(t, store.RoleHelper)
			if err := c.do(f, closedTab{f.ctx(t), f.service.memory.moving}); err != nil {
				t.Errorf("err = %v", err)
			}
			f.as(t, store.RoleOwner)
			if got := f.listed(t); !slices.Equal(got, c.want) {
				t.Errorf("notes = %q, want %q", got, c.want)
			}
		})
	}
}

// A note deleted while the old ones are being copied goes from the old memory too: it has its number only at the end of the copy.
func TestDeletingWaitsForTheCopy(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "nl1 is the test node")
	if err := f.service.memory.lockMoving(t.Context()); err != nil {
		t.Fatal(err)
	}
	dropped := make(chan struct{})
	go func() {
		defer close(dropped)
		f.service.dropOldNotes(t.Context(), f.admin.ID, []quipuembed.Change{{Do: "remove", ID: 1}})
	}()
	select {
	case <-dropped:
		t.Error("the old note was looked for before it had its number")
	case <-time.After(100 * time.Millisecond):
	}
	f.exec(t, `UPDATE assistant_memory SET moved_id=1`)
	f.service.memory.unlockMoving()
	<-dropped
	var left int
	if err := f.st.R.QueryRowContext(t.Context(), `SELECT count(*) FROM assistant_memory`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d old notes left, %v", left, err)
	}
}

// A copy cut off before the old note got its number is found by its text, so deleting the note on the old memory deletes both.
func TestDeletingFindsACopyWithoutANumber(t *testing.T) {
	f := newMemoryFixture(t, nil)
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	// the module knows it for the same note, whatever the letters and the punctuation
	if _, err := user.Notes.Add(t.Context(), "Ёлка is the test node!", quipuembed.AddOptions{NoModel: true}); err != nil {
		t.Fatal(err)
	}
	f.oldNote(t, "mem_1", "елка is the test node")
	f.listed(t)
	f.exec(t, `UPDATE assistant_memory SET moved_id=0`)
	f.as(t, store.RoleHelper)
	if _, err := f.service.DeleteMemory(f.ctx(t), connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: "mem_1"})); err != nil {
		t.Fatal(err)
	}
	if got := f.stored(t); len(got) != 0 {
		t.Fatalf("the new memory still has %q", got)
	}
}

// Of two like notes, the button under an old answer takes both with the new memory on; on the old memory the one left stays, there and
// after the switch.
func TestDeletingOneOfTwoLikeNotes(t *testing.T) {
	for name, c := range map[string]struct {
		fresh bool
		want  []string
	}{"with the new memory": {true, nil}, "with the old one": {false, []string{"answer briefly."}}} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.oldNote(t, "mem_1", "answer briefly")
			f.oldNote(t, "mem_2", "answer briefly.")
			f.listed(t)
			if !c.fresh {
				f.as(t, store.RoleHelper)
			}
			if _, err := f.service.DeleteMemory(f.ctx(t), connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: "mem_1"})); err != nil {
				t.Fatal(err)
			}
			f.as(t, store.RoleOwner)
			if got := f.listed(t); !slices.Equal(got, c.want) {
				t.Errorf("the new memory has %q, want %q", got, c.want)
			}
			f.as(t, store.RoleHelper)
			if got := f.listed(t); !slices.Equal(got, c.want) {
				t.Errorf("the old memory has %q, want %q", got, c.want)
			}
		})
	}
}

// An old note without a number when its text was deleted or corrected does not bring the text back, copied in between or not.
func TestGoneTextDoesNotComeBackWithALateCopy(t *testing.T) {
	// AssistantNoteAgain: such a note is copied even when the new memory forgot its words
	for _, c := range []struct {
		edit, copied bool
		mark         int64
	}{{false, false, 0}, {false, true, 0}, {true, false, 0}, {true, true, 0}, {false, true, store.AssistantNoteAgain}, {true, true, store.AssistantNoteAgain}} {
		t.Run(fmt.Sprintf("edit=%v copied=%v mark=%d", c.edit, c.copied, c.mark), func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.oldNote(t, "mem_1", "nl1 is the test node")
			f.listed(t)
			user, err := f.service.memoryOf(f.admin.ID)
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			var changes []quipuembed.Change
			if c.edit {
				want = []string{"backups go at night"}
				changes, err = editNote(t.Context(), user, 1, want[0])
			} else {
				changes, err = user.Notes.Remove(t.Context(), 1)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.exec(t, `UPDATE assistant_memory SET moved_id=?`, c.mark)
			if c.copied {
				if err := f.service.carryNotes(t.Context(), f.admin.ID, user); err != nil {
					t.Fatal(err)
				}
			}
			f.service.dropOldNotes(t.Context(), f.admin.ID, changes)
			if got := f.listed(t); !slices.Equal(got, want) {
				t.Errorf("the new memory has %q, want %q", got, want)
			}
			f.as(t, store.RoleHelper)
			if got := f.listed(t); len(got) != 0 {
				t.Errorf("the old memory has %q", got)
			}
		})
	}
}

// The button under an old answer still removes the old note when its copy is gone already.
func TestOldButtonAfterTheCopyIsGone(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "nl1 is the test node")
	f.listed(t)
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := user.Notes.Remove(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.DeleteMemory(f.ctx(t), connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: "mem_1"})); err != nil {
		t.Fatal(err)
	}
	f.as(t, store.RoleHelper)
	if got := f.listed(t); len(got) != 0 {
		t.Fatalf("the old memory has %q", got)
	}
}

// A turn that waits for somebody's copy of the old notes still heeds a stop.
func TestWaitingForTheCopyHeedsAStop(t *testing.T) {
	f := newMemoryFixture(t, nil)
	if err := f.service.memory.lockMoving(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer f.service.memory.unlockMoving()
	stream, err := f.client.Chat(t.Context(), connect.NewRequest(&adminv1.ChatRequest{Text: "hello there"}))
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	start := time.Now()
	if _, err := f.client.StopTurn(t.Context(), connect.NewRequest(&adminv1.StopTurnRequest{ConversationId: stream.Msg().GetStarted().GetConversationId()})); err != nil {
		t.Fatal(err)
	}
	end := ""
	for stream.Receive() {
		end = stream.Msg().GetDone().GetEnd()
	}
	if end != "stopped" || time.Since(start) > memoryOpenWait/2 {
		t.Fatalf("the turn ended with %q after %v", end, time.Since(start))
	}
}

// A copy that hangs costs a turn a few seconds and its new memory, not the answer.
func TestHangingCopyLeavesTheAnswer(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "the old note")
	if err := f.service.memory.lockMoving(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer f.service.memory.unlockMoving()
	start := time.Now()
	f.say(t, "", "is the old note there")
	if took := time.Since(start); took > memoryOpenWait*3 {
		t.Fatalf("the answer took %v", took)
	}
	if got := f.lastAnswerRequest().System; !strings.Contains(got, oldMemoryHead) {
		t.Fatalf("the answer went without the old notes:\n%s", got)
	}
}

// A core that never comes back costs a turn some seconds and its new memory, not the answer, and the panel still stops.
func TestHangingCoreLeavesTheAnswer(t *testing.T) {
	for name, carried := range map[string]bool{"before the old notes came over": false, "after": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newMemoryFixture(t, asModel(remembers))
			f.save(t, "", "answer briefly") // with a record there, the import itself is the first call that hangs
			f.oldNote(t, "mem_1", "the old note")
			if carried {
				f.listed(t)
			}
			hanging, err := quipuembed.New(quipuembed.Options{Wasm: hangingCore(), Store: memoryStore{st: f.st, vault: f.vault, now: time.Now}, Model: f.service.memoryModel})
			if err != nil {
				t.Fatal(err)
			}
			_ = f.useMemory(hanging).Close()
			// closing it ends its calls: a turn that waits for them fails here and not with the time of the whole test
			end := time.AfterFunc(memoryOpenWait*5, func() { _ = hanging.Close() })
			defer end.Stop()

			start := time.Now()
			f.say(t, "", "remember that nl1 is the test node")
			if took := time.Since(start); took > memoryOpenWait*5 {
				t.Errorf("the answer took %v", took)
			}
			// Which of the notes that came over were deleted since is known to the core alone: then the answer does without them.
			if got := f.lastAnswerRequest(); strings.Contains(got.System, "the old note") == carried || !slices.Contains(toolNames(got), "memory_save") {
				t.Errorf("the answer is not on the old memory:\n%s", got.System)
			}
			if n := len(f.adapter.memoryRequests()); n != 0 {
				t.Errorf("%d memory calls were paid for nothing", n)
			}
			start = time.Now()
			f.service.CloseMemory()
			if took := time.Since(start); took > memoryCloseWait*3 {
				t.Errorf("the panel stopped after %v", took)
			}
		})
	}
}

// An import nobody waits for any more must not save: a deletion after it would not see the copy, and the note would be back.
func TestAnImportLeftBehindSavesNothing(t *testing.T) {
	f := newMemoryFixture(t, nil)
	m := memoryStore{st: f.st, vault: f.vault, now: time.Now}
	gate := &saveGate{}
	ctx := context.WithValue(t.Context(), memorySaveGate{}, gate)
	if saved, err := m.Save(ctx, f.admin.ID, `{"v":1}`, 0, time.Time{}); err != nil || !saved {
		t.Fatalf("while somebody waits = %v, %v", saved, err)
	}
	record, err := m.Load(ctx, f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	gate.close()
	if saved, err := m.Save(ctx, f.admin.ID, `{"v":2}`, record.Rev, time.Time{}); err == nil || saved {
		t.Fatalf("left behind = %v, %v", saved, err)
	}

	// importNotes closes the gate of what it leaves
	short, cancel := context.WithCancel(t.Context())
	defer cancel()
	left := make(chan context.Context, 1)
	store := hookedStore{memoryStore: m, load: func(ctx context.Context) error {
		left <- ctx
		cancel() // it is left once it is at work
		<-ctx.Done()
		return ctx.Err()
	}}
	memory, err := quipuembed.New(quipuembed.Options{Wasm: memorycore.Wasm, Store: store, Model: f.service.memoryModel})
	if err != nil {
		t.Fatal(err)
	}
	defer memory.Close()
	user, err := memory.ForUser(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importNotes(short, user, []quipuembed.ImportNote{{Text: "nl1 is the test node"}}); err == nil {
		t.Fatal("the import did not end with its context")
	}
	if g, ok := (<-left).Value(memorySaveGate{}).(*saveGate); !ok || !g.closed {
		t.Fatal("the import left behind may still save")
	}
}

// Who leaves an import waits for the save it has begun: that one still counts, and a deletion after it must see the copy.
func TestLeavingAnImportWaitsForItsSave(t *testing.T) {
	f := newMemoryFixture(t, nil)
	gate := &saveGate{}
	busy, err := f.st.W.BeginTx(t.Context(), nil) // the only writing connection: the save waits for it
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Rollback()
	saved, left := make(chan error, 1), make(chan struct{})
	go func() {
		_, err := memoryStore{st: f.st, vault: f.vault, now: time.Now}.Save(context.WithValue(context.Background(), memorySaveGate{}, gate), f.admin.ID, `{"v":1}`, 0, time.Time{})
		saved <- err
	}()
	for began := time.Now(); gate.mu.TryLock(); { // until the save has it
		gate.mu.Unlock()
		if time.Since(began) > 10*time.Second {
			t.Fatal("a save under way does not hold the gate")
		}
		time.Sleep(time.Millisecond)
	}
	go func() {
		gate.close()
		close(left)
	}()
	select {
	case <-left:
		t.Error("left while the save was still under way")
	case <-time.After(100 * time.Millisecond):
	}
	if err := busy.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	<-left
}

// hookedStore does something of the test before a record is read.
type hookedStore struct {
	memoryStore
	load func(context.Context) error
}

func (s hookedStore) Load(ctx context.Context, adminID string) (*quipuembed.Record, error) {
	if err := s.load(ctx); err != nil {
		return nil, err
	}
	return s.memoryStore.Load(ctx, adminID)
}

// "Forget everything" on a record that does not open, while the model still thinks about a call that began earlier.
func TestForgetWhileTheModelThinks(t *testing.T) {
	slow := newSlowMemory()
	f := newMemoryFixture(t, slow.answer)
	f.say(t, "", "nl1 is the test node") // it learns from this
	<-slow.started
	f.exec(t, `UPDATE assistant_memory_state SET state_enc=?`, []byte("not sealed"))
	if _, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AssistantMemoryState(t.Context(), f.admin.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the record that does not open = %v", err)
	}
	close(slow.release)
	f.settle()
	if got := f.stored(t); len(got) != 0 {
		t.Fatalf("notes after forgetting everything = %q", got)
	}
	if got := f.log.String(); strings.Contains(got, "stale") {
		t.Errorf("it counts as a failure:\n%s", got)
	}
}

// forgottenAtSave is a context whose save number n finds that everything was forgotten a moment ago.
func (f *memoryFixture) forgottenAtSave(t *testing.T, n int) context.Context {
	return context.WithValue(f.ctx(t), memorySaveCheck{}, func(ctx context.Context) error {
		if n--; n != 0 {
			return nil
		}
		user, err := f.service.memoryOf(f.admin.ID)
		if err != nil {
			return err
		}
		return user.Forget(ctx)
	})
}

// A change by hand that meets "Forget everything" writes nothing and says so.
func TestAChangeThatMeetsForgetEverything(t *testing.T) {
	for name, c := range map[string]struct {
		call func(*memoryFixture, context.Context) error
		want string
	}{
		"a new note": {func(f *memoryFixture, ctx context.Context) error {
			_, err := f.service.SaveMemory(ctx, connect.NewRequest(&adminv1.SaveMemoryRequest{Text: "nl1 is the test node"}))
			return err
		}, "memory_cleared"},
		"a correction": {func(f *memoryFixture, ctx context.Context) error {
			_, err := f.service.SaveMemory(ctx, connect.NewRequest(&adminv1.SaveMemoryRequest{Id: "1", Text: "answer at length"}))
			return err
		}, "memory_cleared"},
		"a deletion": {func(f *memoryFixture, ctx context.Context) error {
			_, err := f.service.DeleteMemory(ctx, connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: "1"}))
			return err
		}, "memory_cleared"},
		"a second one": {func(f *memoryFixture, ctx context.Context) error {
			_, err := f.service.ForgetAll(ctx, connect.NewRequest(&adminv1.ForgetAllRequest{}))
			return err
		}, "memory_cleared"},
		"an undo": {func(f *memoryFixture, ctx context.Context) error {
			_, err := f.service.UndoMemory(ctx, connect.NewRequest(&adminv1.UndoMemoryRequest{UndoId: f.delete(t, "2")}))
			return err
		}, "undo_gone"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.save(t, "", "answer briefly")
			f.save(t, "", "nl2 is for the family")
			var ce *connect.Error
			if err := c.call(f, f.forgottenAtSave(t, 1)); !errors.As(err, &ce) || len(ce.Details()) != 1 || ce.Code() != connect.CodeFailedPrecondition {
				t.Fatalf("the answer is %v", err)
			}
			detail, err := ce.Details()[0].Value()
			if err != nil || detail.(*adminv1.AssistantError).Code != c.want {
				t.Errorf("the code is %v, %v, want %s", detail, err, c.want)
			}
			if got := f.stored(t); len(got) != 0 {
				t.Errorf("notes after forgetting everything = %q", got)
			}
		})
	}
}

// Old notes on their way to the new memory when that one is forgotten stay as they were and come over with the next turn.
func TestACopyThatMeetsForgetComesOverLater(t *testing.T) {
	for name, save := range map[string]int{"the import": 1, "a note written again": 2} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, nil)
			f.oldNote(t, "mem_2", "answer briefly")
			f.listed(t)
			user, err := f.service.memoryOf(f.admin.ID)
			if err == nil {
				_, err = user.Notes.Remove(t.Context(), 1)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.exec(t, `UPDATE assistant_memory SET moved_id=?`, store.AssistantNoteAgain)
			f.oldNote(t, "mem_1", "nl1 is the test node")
			f.exec(t, `UPDATE assistant_memory SET created_at=1 WHERE id='mem_1'`) // the first to be taken, so that there is one to mark
			before := f.marks(t)
			if user := f.service.newMemory(f.forgottenAtSave(t, save), f.admin); user != nil {
				t.Fatal("the new memory serves without the old notes")
			}
			if got := f.marks(t); !maps.Equal(got, before) {
				t.Fatalf("marks = %v, want %v", got, before)
			}
			if got := f.listed(t); !slices.Equal(got, []string{"answer briefly", "nl1 is the test node"}) {
				t.Fatalf("the next turn has %q", got)
			}
		})
	}
}

// A note refused as a password stays out of the prompt with the old memory too; its admin still sees it there.
func TestRefusedNoteStaysOutOfThePrompt(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "the old note")
	f.oldNote(t, "mem_2", "the password is hunter2-Xy7!qP")
	f.listed(t)
	f.exec(t, `UPDATE assistant_memory_state SET state_enc=?`, []byte("not sealed"))
	f.say(t, "", "is the old note there")
	if got := f.lastAnswerRequest().System; !strings.Contains(got, oldMemoryHead) || strings.Contains(got, "hunter2") {
		t.Fatalf("the prompt:\n%s", got)
	}
	if got := f.listed(t); len(got) != 2 {
		t.Fatalf("the page shows %q", got)
	}
}

// "Forget everything" also forgets what is being learned at that moment, with a record and before the first one.
func TestForgetAllStopsWhatIsBeingLearned(t *testing.T) {
	for name, earlier := range map[string]bool{"the first note": false, "one more note": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			slow := newSlowMemory()
			f := newMemoryFixture(t, slow.answer)
			if earlier {
				if _, err := f.service.SaveMemory(f.ctx(t), connect.NewRequest(&adminv1.SaveMemoryRequest{Text: "answer briefly"})); err != nil {
					t.Fatal(err)
				}
			}
			f.say(t, "", "nl1 is the test node")
			if _, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{})); err != nil {
				t.Fatal(err)
			}
			close(slow.release)
			f.settle()
			if got := f.stored(t); len(got) != 0 {
				t.Fatalf("notes after forgetting everything = %q", got)
			}
		})
	}
}

// Off and on again: what was written and deleted in the old memory meanwhile holds in the new one.
func TestMemorySwitchedOffAndOn(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.as(t, store.RoleHelper)
	turn := func(audience int) { f.exec(t, `UPDATE assistant_settings SET memory_audience=?`, audience) }
	f.oldNote(t, "mem_1", "nl1 is the test node")
	f.oldNote(t, "mem_2", "answer briefly")
	turn(2)
	if got := f.listed(t); len(got) != 2 {
		t.Fatalf("carried over = %q", got)
	}
	turn(1)
	if _, err := f.service.DeleteMemory(f.ctx(t), connect.NewRequest(&adminv1.DeleteMemoryRequest{Id: "mem_1"})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SaveMemory(f.ctx(t), connect.NewRequest(&adminv1.SaveMemoryRequest{Id: "mem_2", Text: "answer at length"})); err != nil {
		t.Fatal(err)
	}
	turn(2)
	if got := f.listed(t); !slices.Equal(got, []string{"answer at length"}) {
		t.Fatalf("notes = %q", got)
	}
}

// A record the module cannot read costs the new memory of the turn, not the answer: the old notes serve it.
func TestDamagedMemoryFallsBackToTheOldNotes(t *testing.T) {
	t.Run("after the copy", func(t *testing.T) {
		f := newMemoryFixture(t, nil)
		f.oldNote(t, "mem_1", "the old note")
		f.listed(t)
		f.exec(t, `UPDATE assistant_memory_state SET state_enc=?`, []byte("not sealed"))
		f.say(t, "", "is the old note there")
		if got := f.lastAnswerRequest().System; !strings.Contains(got, oldMemoryHead) {
			t.Fatalf("the answer went without the old notes:\n%s", got)
		}
		if got := f.listed(t); !slices.Equal(got, []string{"the old note"}) {
			t.Fatalf("the page shows %q", got)
		}
	})
	f := newMemoryFixture(t, asModel(remembers))
	f.exec(t, `INSERT INTO assistant_memory_state(admin_id,state_enc,rev,purge_at,updated_at) VALUES(?,?,1,0,0)`, f.admin.ID, []byte("not sealed"))
	f.oldNote(t, "mem_1", "the old note")
	f.say(t, "", "is the old note there")
	if r := f.adapter.requests()[0]; !strings.Contains(r.System, oldMemoryHead) || !slices.Contains(toolNames(r), "memory_save") {
		t.Fatalf("the answer went without the old notes:\n%s", r.System)
	}
	if _, err := f.service.ForgetAll(f.ctx(t), connect.NewRequest(&adminv1.ForgetAllRequest{})); err != nil {
		t.Fatal(err)
	}
	if got := f.listed(t); len(got) != 0 {
		t.Fatalf("notes after forgetting everything = %q", got)
	}
}

// With a record of a newer core, or a core that does not fit, the old notes serve the answer, the log gets the code alone, and the
// record is there as it was: also after the hourly cleaning.
func TestMemoryThatCannotBeUsedLeavesTheAnswer(t *testing.T) {
	for _, code := range []quipuembed.Code{quipuembed.CodeNewer, quipuembed.CodeContract} {
		t.Run(string(code), func(t *testing.T) {
			f := newMemoryFixture(t, asModel(remembers))
			f.oldNote(t, "mem_1", "the old note")
			f.listed(t)
			if code == quipuembed.CodeNewer {
				state, err := f.st.AssistantMemoryState(t.Context(), f.admin.ID)
				if err != nil {
					t.Fatal(err)
				}
				record, err := f.vault.Open(state.Sealed, MemoryStateAAD(f.admin.ID))
				if err != nil {
					t.Fatal(err)
				}
				newer := bytes.Replace(record, []byte(`"v":1`), []byte(`"v":2`), 1)
				if bytes.Equal(newer, record) {
					t.Fatalf("no format in the record: %s", record)
				}
				f.exec(t, `UPDATE assistant_memory_state SET state_enc=?`, f.vault.Seal(newer, MemoryStateAAD(f.admin.ID)))
			} else {
				other, err := quipuembed.New(quipuembed.Options{Wasm: coreThatSays(`{"ok":true,"version":"9.0.0","contract":2,"reads":[1],"writes":1}`),
					Store: memoryStore{st: f.st, vault: f.vault, now: time.Now}, Model: f.service.memoryModel})
				if err != nil {
					t.Fatal(err)
				}
				f.service.memory.mu.Lock()
				fits := f.service.memory.current
				f.service.memory.current = other
				f.service.memory.mu.Unlock()
				t.Cleanup(func() { _ = fits.Close() })
			}
			f.exec(t, `UPDATE assistant_memory_state SET purge_at=1`)
			unchanged := sameMemoryState(t, f.assistantFixture, f.admin.ID)

			f.say(t, "", "is the old note there")
			f.settle()
			if got := f.lastAnswerRequest().System; !strings.Contains(got, oldMemoryHead) || !strings.Contains(got, "the old note") {
				t.Errorf("the answer went without the old notes:\n%s", got)
			}
			if n := len(f.adapter.memoryRequests()); n != 0 {
				t.Errorf("%d memory calls were paid for nothing", n)
			}
			f.service.purgeMemory(t.Context())
			unchanged()
			log := f.log.String()
			if !strings.Contains(log, "the old notes are used\" code="+string(code)) || !strings.Contains(log, "assistant memory cleaning") {
				t.Errorf("the log does not say why:\n%s", log)
			}
			if code == quipuembed.CodeContract && !strings.Contains(log, "assistant memory cleaning\" code=contract failed=0") {
				t.Errorf("the cleaning does not say why:\n%s", log)
			}
			if strings.Contains(log, "old note there") {
				t.Errorf("the log has text:\n%s", log)
			}
		})
	}
}

// An old note that does not open costs that note, neither the others nor the answer, with either memory.
func TestDamagedOldNoteLeavesTheAnswer(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.oldNote(t, "mem_1", "the old note")
	f.oldNote(t, "mem_2", "another")
	f.exec(t, `UPDATE assistant_memory SET text_enc=? WHERE id='mem_2'`, []byte("not sealed"))
	f.say(t, "", "is the old note there")
	if got := f.lastAnswerRequest().System; !strings.Contains(got, "[1] the old note") {
		t.Fatalf("the good note is not there:\n%s", got)
	}
	f.as(t, store.RoleHelper)
	f.say(t, "", "and with the old memory")
}

// What was remembered before a turn was cut short is in the memory, so the stored answer says so.
func TestCutTurnShowsWhatWasRemembered(t *testing.T) {
	f := newMemoryFixture(t, asModel(remembers))
	f.adapter.started = make(chan struct{}, 1)
	stream, err := f.client.Chat(t.Context(), connect.NewRequest(&adminv1.ChatRequest{Text: "remember that nl1 is a test node"}))
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	conversation := stream.Msg().GetStarted().GetConversationId()
	<-f.adapter.started // the answer begins once the note is there
	if _, err := f.client.StopTurn(t.Context(), connect.NewRequest(&adminv1.StopTurnRequest{ConversationId: conversation})); err != nil {
		t.Fatal(err)
	}
	for stream.Receive() {
		continue
	}
	resp, err := f.service.GetConversation(f.ctx(t), connect.NewRequest(&adminv1.GetConversationRequest{Id: conversation}))
	if err != nil {
		t.Fatal(err)
	}
	last := resp.Msg.Messages[len(resp.Msg.Messages)-1]
	if last.End != "stopped" || len(last.Remembered) != 1 {
		t.Fatalf("the stopped answer (%s) remembers %+v", last.End, last.Remembered)
	}
}

// The store closes after CloseMemory: a call it cut off has settled its money by then.
func TestCloseMemoryWaitsForTheMoneyOfACutCall(t *testing.T) {
	started := make(chan struct{})
	f := newMemoryFixture(t, func(ctx context.Context, _ modelRequest) (modelResponse, error) {
		close(started)
		<-ctx.Done()
		time.Sleep(100 * time.Millisecond) // a provider's connection takes a moment to end
		return modelResponse{}, ctx.Err()
	})
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.service.learn(f.admin, user, turnProvider{provider: adminv1.AssistantProvider_ASSISTANT_PROVIDER_DEEPSEEK, model: "deepseek-flash", budget: 20, adapter: f.adapter}, quipuembed.LearnInput{Message: "nl1 is the test node"})
	<-started
	f.service.CloseMemory()
	var open int
	if err := f.st.R.QueryRowContext(t.Context(), `SELECT count(*) FROM assistant_budget_reservation WHERE state='reserved'`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d calls are not settled, %v", open, err)
	}
}

func (f *memoryFixture) count(t *testing.T, admin, day string, counters map[string]int64) {
	t.Helper()
	if err := f.st.AddAssistantMemoryCounts(t.Context(), admin, day, counters); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryMonthCountsOnlyItsAdminAndMonth(t *testing.T) {
	f := newMemoryFixture(t, nil)
	// still December in UTC, January already where the panel stands
	f.service.now = func() time.Time { return time.Date(2027, 1, 1, 2, 0, 0, 0, time.FixedZone("", 3*3600)) }
	all := map[string]int64{"answers": 100, "withMemory": 100, "added": 100, "replaced": 100, "removed": 100, "undone": 100, "edited": 100, "failed_core": 100, memorySpent: 5_000_000}
	me := f.admin.ID
	f.count(t, me, "2026-11-30", all)
	f.count(t, me, "2027-01-01", all)
	f.count(t, me, "2026-12-01", map[string]int64{"answers": 7, "withMemory": 5, "added": 4, "replaced": 3, "removed": 2, "undone": 1, "edited": 6, memorySpent: 120_000})
	f.count(t, me, "2026-12-31", map[string]int64{"answers": 10, "failed_timeout": 2, "failed_model": 1, "failed_aborted": 50, "learns": 9, "tokensIn": 900, memorySpent: 4_000})
	f.count(t, "adm_other", "2026-12-15", map[string]int64{"answers": 1000, "failed_core": 1000, memorySpent: 1_000_000})

	want := memoryMonth{answers: 17, withMemory: 5, added: 4, replaced: 3, removed: 2, undone: 1, edited: 6, failed: 3}
	if got, err := f.service.memoryMonth(t.Context(), me); err != nil || got != want {
		t.Fatalf("month = %+v, %v; want %+v", got, err, want)
	}
	if got, err := f.service.memoryMonth(t.Context(), "adm_new"); err != nil || got != (memoryMonth{}) {
		t.Fatalf("month without answers = %+v, %v", got, err)
	}
	if got, err := f.service.memoryMonth(t.Context(), ""); err == nil {
		t.Fatalf("nobody's month = %+v", got)
	}
	if usd, err := f.service.memoryMonthUSD(t.Context()); err != nil || usd != 1.124 {
		t.Fatalf("spent = %v, %v; want 1.124", usd, err)
	}
}

// The counters of a real turn are the ones the month reads: a renamed counter would leave a zero on the page.
func TestMemoryMonthReadsWhatATurnCounts(t *testing.T) {
	f := newMemoryFixture(t, asModel(remembers))
	// the module takes the clock when it opens; one that stands still cannot pass into the next month
	f.service.CloseMemory()
	now := time.Now()
	f.service.now = func() time.Time { return now }
	f.service.memory = memoryModule{}
	f.service.openMemory()
	conversation, _ := f.say(t, "", "nl1 is the test node")
	f.adapter.remember = func(context.Context, modelRequest) (modelResponse, error) {
		return modelResponse{}, errors.New("refused")
	}
	f.say(t, conversation, "and which node is for tests")
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := user.Notes.Add(t.Context(), "de1 is for the family", quipuembed.AddOptions{NoModel: true}); err != nil {
		t.Fatal(err)
	}
	f.service.CloseMemory() // the counting goes on after the answer
	want := memoryMonth{answers: 2, withMemory: 1, added: 1, edited: 1, failed: 1}
	if got, err := f.service.memoryMonth(t.Context(), f.admin.ID); err != nil || got != want {
		t.Fatalf("month = %+v, %v; want %+v", got, err, want)
	}
	if usd, err := f.service.memoryMonthUSD(t.Context()); err != nil || usd <= 0 {
		t.Fatalf("spent = %v, %v", usd, err)
	}
}

func TestOldMemoryCountersAreDropped(t *testing.T) {
	f := newMemoryFixture(t, nil)
	f.service.now = func() time.Time { return time.Date(2027, 3, 31, 12, 0, 0, 0, time.UTC) }
	for _, day := range []string{"2025-12-31", "2026-01-31", "2026-02-01", "2027-03-31"} {
		f.count(t, f.admin.ID, day, map[string]int64{"answers": 1})
	}
	f.service.CloseMemory() // the counters age without the module too
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.service.RunMemory(ctx) }()
	var days []string
	for range 6000 { // a minute, for a busy machine; the first pass comes at once
		rows, err := f.st.AssistantMemoryCounts(t.Context(), "", "2000-01-01", "2100-01-01")
		if err != nil {
			t.Fatal(err)
		}
		days = nil
		for _, r := range rows {
			days = append(days, r.Day)
		}
		if len(days) < 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-done
	if want := []string{"2026-02-01", "2027-03-31"}; !slices.Equal(days, want) {
		t.Fatalf("days left = %v, want %v", days, want)
	}
}

// A note removed by hand is erased for good a day later.
func TestMemoryCleaningErasesWhatWasForgotten(t *testing.T) {
	f := newMemoryFixture(t, nil)
	user, err := f.service.memoryOf(f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := user.Notes.Add(t.Context(), "nl1 is the test node", quipuembed.AddOptions{NoModel: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := user.Notes.Remove(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	holds := func() bool {
		raw, err := user.Notes.Export(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(raw), "nl1")
	}
	f.service.purgeMemory(t.Context())
	if !holds() {
		t.Fatal("the note is gone before its day is over")
	}
	later := New(Config{Store: f.st, Vault: f.vault, Now: func() time.Time { return time.Now().Add(25 * time.Hour) }})
	defer later.CloseMemory()
	later.purgeMemory(t.Context())
	if holds() {
		t.Fatal("the note is still in the record a day later")
	}
}
