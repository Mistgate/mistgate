// Package telegram sends the panel's alerts to the admins who linked a Telegram chat, and serves the admin TelegramService
// that sets the bot up. One bot (the owner's), long polling only to hear "/start <code>" (the panel sits behind a decoy
// site and takes no inbound webhook), sendMessage for everything else.
//
// What goes out is decided by the callers (cmd/mistgate wires them): health alert transitions, a new panel release, agents
// behind a release, a failed backup, an MCP plan waiting for the owner, an AWG kernel build that failed, and sign-in
// security events. This package owns the how: who receives it by role, never the same open alert twice, bursts coalesced
// into one message, retries with backoff and Telegram's retry_after, and a clean stop. What Telegram could not be given stays in
// memory and is tried again; a restart of the panel forgets it, and an alert already open is not announced a second time.
package telegram

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/httpheaders"
	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

const (
	tokenRecordID = "telegram_bot.token"
	offsetKey     = "telegram.offset"
	notifiedRel   = "telegram.notified.release"
	notifiedAgent = "telegram.notified.agents"

	linkCodeTTL   = 10 * time.Minute
	maxPending    = 200
	queueKeep     = 24 * time.Hour // how long a message Telegram cannot be given waits (an open alert's waits while it is open)
	retryFirst    = time.Minute    // the pause after a round that left something unsent, doubled up to retryCap
	retryCap      = 5 * time.Minute
	minSeverity   = 2 // warning and up; info-level alerts are never sent
	maxMessage    = 3500
	ipSeenFor     = 30 * 24 * time.Hour
	edgePollMax   = 25 // seconds; leave time in the cron job for processing and offset persistence
	openAlertTTL  = 30 * 24 * time.Hour
	maxOpenAlerts = 4096

	nodeNameTimeout = 5 * time.Second // the node-name read of an alert message (D1 on the edge)
)

// Sources are what the periodic watcher asks other modules (wired after they exist; nil = not watched).
type Sources struct {
	// PanelRelease: the newest signed panel release that is newer than this build, if any.
	PanelRelease func() (version string, available bool)
	// OutdatedAgents: the version of the release the nodes are compared with and the names of the connected nodes behind it.
	OutdatedAgents func(ctx context.Context) (version string, nodes []string)
}

// Config configures Service. Store and Vault are required.
type Config struct {
	Store *store.Store
	Vault *vault.Vault
	// StepUp is auth.Service.RequireStepUp: setting the bot and linking a chat ask for it. Required.
	StepUp func(context.Context) error
	// AdminURL is the public address of the admin ("" = unknown: messages carry no link).
	AdminURL string
	Log      *slog.Logger
	// Edge is the Cloudflare edition: work is triggered by EdgeTick and bounded after-response tasks, not process loops.
	Edge bool
	// AfterResponse keeps short request producers alive until a post-response flush has finished. The runner is bounded by
	// its caller; nil leaves delivery to the VPS background loop.
	AfterResponse func(func())

	// Test seams. The zero value is production.
	APIBase     string       // https://api.telegram.org
	UserAPIBase string       // the same for the bot of the people; default APIBase
	HTTPClient  *http.Client // default: a client with no timeout of its own (every call has its context's)
	Now         func() time.Time
	Window      time.Duration // how long a burst is gathered into one message; default 30 s
	PollTimeout int           // getUpdates long-poll seconds; default 30
	RetryBase   time.Duration // first wait after a failed send, doubled each time; default 2 s
	RetryMax    int           // sends tried in one round before the message waits for the next; default 6
	WatchEvery  time.Duration // release / agent check period; default 5 min
	WatchFirst  time.Duration // first check after Run starts; default 1 min
	// UserBotTestEvery is the minimum interval between the owner's tests of the people's bot; default 10 s. It stays a Go default,
	// not a setting: it only keeps a double click from sending two messages.
	UserBotTestEvery time.Duration

	// Wait replaces the timers in tests: it waits d, or until ctx ends (false) or wake fires (wake is nil where a bot
	// change must not cut the wait short).
	Wait func(ctx context.Context, d time.Duration, wake <-chan struct{}) bool
}

// Service is the Telegram module.
type Service struct {
	st    *store.Store
	vault *vault.Vault
	api   *apiClient
	uapi  *apiClient // the bot of the people (user_bot.go); the same Bot API, another token
	cfg   Config
	log   *slog.Logger
	now   func() time.Time

	flushMu    sync.Mutex // one flush at a time (the edge starts one after many a response): messages keep their order
	mu         sync.Mutex
	pending    []item
	sending    bool                 // a flush holds items it took from pending
	announcing map[string]struct{}  // watcher notices queued or being delivered
	open       map[string]time.Time // health alerts announced as open and not yet resolved
	seenIP     map[string]time.Time // admin id + address -> last sign-in seen from it
	lastTest   map[string]time.Time // admin id -> last test message
	botErr     string               // how the last conversation with Telegram went ("" = fine)
	botErrAt   time.Time            // since when it has been going wrong (zero while it is fine)
	sources    Sources
	pollStop   context.CancelFunc // ends the poll in flight when the bot changes
	// pollFrom0: the next poll starts from the beginning (another bot: update ids are per bot).
	pollFrom0 bool
	notify    chan struct{} // an item was queued
	wake      chan struct{} // the bot changed

	userPollStop context.CancelFunc // ends the poll of the people's bot in flight when that bot changes
	userWake     chan struct{}
	chatKey      []byte // the key of the chat MACs

	kindsOnce    sync.Once
	kinds        map[string]userKind // the notices to people the sender knows (user_texts.go)
	userPaceMu   sync.Mutex
	userBotNext  time.Time            // when the people's bot may send again
	userChatNext map[string]time.Time // chat row id -> when it may be sent to again
}

// item is a line of news waiting for the next message: who gets it and how it reads in a language.
type item struct {
	to            func(store.TelegramLinkRow) bool
	text          func(l L, brand string) string
	noticeKey     string
	noticeVersion string
	at            time.Time // when it was queued
	// alert is the key of the health alert the line speaks of ("" for anything else, and for the alerts that are told once a day);
	// ends marks the line about its end, silent an end that says nothing and only takes back what still waits.
	alert        string
	ends, silent bool
}

func (it item) noticeID() string {
	if it.noticeKey == "" {
		return ""
	}
	return it.noticeKey + "\x00" + it.noticeVersion
}

// Audiences. What a role receives: health alerts reach every admin (every role may read them in the admin); everything
// else is the owner's business.
func everyone(store.TelegramLinkRow) bool    { return true }
func ownerOnly(l store.TelegramLinkRow) bool { return l.Role == store.RoleOwner }
func ownerAnd(id string) func(store.TelegramLinkRow) bool {
	return func(l store.TelegramLinkRow) bool { return l.Role == store.RoleOwner || (id != "" && l.AdminID == id) }
}

// New builds the module. VPS starts Run; the edge invokes the bounded polling, watcher, and flush methods from EdgeTick.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Vault == nil || cfg.StepUp == nil {
		return nil, errors.New("telegram: store, vault and step-up are required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.APIBase == "" {
		cfg.APIBase = defaultAPIBase
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{}
	}
	cfg.HTTPClient = httpheaders.Redirects(cfg.HTTPClient, httpheaders.SameHost) // the bot token is in the URL
	for p, d := range map[*time.Duration]time.Duration{&cfg.Window: 30 * time.Second, &cfg.RetryBase: 2 * time.Second, &cfg.WatchEvery: 5 * time.Minute, &cfg.WatchFirst: time.Minute} {
		if *p <= 0 {
			*p = d
		}
	}
	if cfg.UserBotTestEvery <= 0 {
		cfg.UserBotTestEvery = 10 * time.Second
	}
	if cfg.PollTimeout <= 0 {
		cfg.PollTimeout = 30
		if cfg.Edge {
			cfg.PollTimeout = edgePollMax
		}
	}
	if cfg.Edge && cfg.PollTimeout > edgePollMax {
		cfg.PollTimeout = edgePollMax
	}
	if cfg.RetryMax <= 0 {
		cfg.RetryMax = 6
	}
	if cfg.UserAPIBase == "" {
		cfg.UserAPIBase = cfg.APIBase
	}
	return &Service{
		st: cfg.Store, vault: cfg.Vault, cfg: cfg, log: cfg.Log, now: cfg.Now,
		api:        &apiClient{base: strings.TrimRight(cfg.APIBase, "/"), hc: cfg.HTTPClient, updates: []string{"message", "callback_query"}},
		uapi:       &apiClient{base: strings.TrimRight(cfg.UserAPIBase, "/"), hc: cfg.HTTPClient, updates: []string{"message"}},
		announcing: map[string]struct{}{}, open: map[string]time.Time{}, seenIP: map[string]time.Time{}, lastTest: map[string]time.Time{},
		notify: make(chan struct{}, 1), wake: make(chan struct{}, 1), userWake: make(chan struct{}, 1), chatKey: cfg.Vault.Derive("user_telegram_chat_mac"),
		userChatNext: map[string]time.Time{},
	}, nil
}

// userKinds builds the people notice registry only when it is needed.
func (s *Service) userKinds() map[string]userKind {
	s.kindsOnce.Do(func() {
		if s.kinds == nil { // a test may have set its own registry
			s.kinds = defaultUserKinds()
		}
	})
	return s.kinds
}

// Handler is the admin TelegramService (mounted behind the session like the others).
func (s *Service) Handler(opts ...connect.HandlerOption) (string, http.Handler) {
	return adminv1connect.NewTelegramServiceHandler(rpc{s}, append([]connect.HandlerOption{connect.WithReadMaxBytes(16 << 10)}, opts...)...)
}

// SetSources connects the watcher to the update module (they are built after this one).
func (s *Service) SetSources(src Sources) {
	s.mu.Lock()
	s.sources = src
	s.mu.Unlock()
}

// Run starts the VPS polling, sending, and watcher loops until ctx ends, then briefly flushes queued messages. No goroutine
// outlives it; the edge runs bounded methods from EdgeTick instead.
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, f := range []func(context.Context){s.pollLoop, s.sendLoop, s.watchLoop, s.userPollLoop, s.userSendLoop, s.userStatusLoop, s.userDraftLoop} {
		wg.Add(1)
		go func() { defer wg.Done(); f(ctx) }()
	}
	wg.Wait()
}

// token is the bot token, opened from the vault for one use. ok is false when no bot is set.
func (s *Service) token(ctx context.Context) (vault.Redacted, bool) {
	token, _, ok := s.tokenAndBotID(ctx)
	return token, ok
}

func (s *Service) tokenAndBotID(ctx context.Context) (vault.Redacted, int64, bool) {
	b, err := s.st.TelegramBot(ctx)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
			s.log.Warn("telegram: read bot", "code", "telegram_bot_read_failed", "err", err)
		}
		return "", 0, false
	}
	pt, err := s.vault.Open(b.Token, tokenRecordID)
	if err != nil {
		s.log.Error("telegram: the stored bot token cannot be opened", "code", "telegram_token_open_failed", "err", err)
		return "", 0, false
	}
	return vault.Redacted(pt), b.BotID, true
}

func (s *Service) setBotErr(code string) {
	s.mu.Lock()
	s.setBotErrLocked(code)
	s.mu.Unlock()
}

// setBotErrLocked keeps the time the trouble began: it starts with the first code after a good state and ends with the good state.
func (s *Service) setBotErrLocked(code string) {
	switch {
	case code == "":
		s.botErrAt = time.Time{}
	case s.botErr == "":
		s.botErrAt = s.now()
	}
	s.botErr = code
}

func (s *Service) botError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.botErr
}

// BotState is how the last conversation of the admin bot with Telegram went: the code ("" = fine, else unauthorized, unreachable or
// conflict) and since when it has gone wrong. It lives in memory: a restart of the panel forgets it until the next poll.
func (s *Service) BotState() (code string, since time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.botErr, s.botErrAt
}

// botChanged ends the poll in flight and makes the loops look at the new bot at once. newBot: it is another bot than before
// (or none), so the position in the old bot's updates means nothing to it.
func (s *Service) botChanged(newBot bool) {
	s.mu.Lock()
	s.setBotErrLocked("")
	s.pollFrom0 = s.pollFrom0 || newBot
	stop := s.pollStop
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// sleep waits d, or until ctx ends (false) or the bot changed.
func (s *Service) sleep(ctx context.Context, d time.Duration) bool {
	return s.wait(ctx, d, s.wake)
}

func (s *Service) wait(ctx context.Context, d time.Duration, wake <-chan struct{}) bool {
	if s.cfg.Wait != nil {
		return s.cfg.Wait(ctx, d, wake)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return ctx.Err() == nil
	case <-t.C:
		return true
	}
}

// ---- polling: only to hear "/start <code>"

func (s *Service) pollLoop(ctx context.Context) {
	backoff := time.Second
	var offset int64
	if v, err := s.st.Setting(ctx, offsetKey); err == nil {
		offset, _ = strconv.ParseInt(v, 10, 64)
	}
	for ctx.Err() == nil {
		tok, ok := s.token(ctx)
		if !ok {
			s.sleep(ctx, 15*time.Second)
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.PollTimeout+15)*time.Second)
		s.mu.Lock()
		if s.pollFrom0 {
			offset, s.pollFrom0 = 0, false
		}
		s.pollStop = cancel
		s.mu.Unlock()
		ups, err := s.api.getUpdates(pctx, tok, offset, s.cfg.PollTimeout)
		perr := pctx.Err() // before cancel: set only when the poll was cut short
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if perr != nil && !errors.Is(perr, context.DeadlineExceeded) {
				continue // the bot changed under the poll: start over with the new one
			}
			wait := backoff
			var ae *apiError
			if errors.As(err, &ae) && ae.RetryAfter > 0 {
				wait = retryAfterWait(ae.RetryAfter)
			} else {
				backoff = min(backoff*2, 5*time.Minute)
			}
			s.setBotErr(errCode(err))
			s.log.Warn("telegram: getUpdates", "code", errCode(err), "retry_in", wait.String())
			s.sleep(ctx, wait)
			continue
		}
		backoff = time.Second
		s.setBotErr("")
		var failed error
		for _, u := range ups {
			if failed = s.handleUpdate(ctx, tok, u); failed != nil {
				s.log.Warn("telegram: update failed, it is heard again", "code", "telegram_update_failed", "err", failed) // the offset stays before it
				break
			}
			offset = max(offset, u.UpdateID+1)
		}
		if len(ups) > 0 {
			if err := s.st.SetSettings(ctx, map[string]string{offsetKey: strconv.FormatInt(offset, 10)}); err != nil && ctx.Err() == nil {
				s.log.Warn("telegram: save offset", "code", "telegram_offset_store_failed", "err", err)
			}
		}
		if failed != nil {
			s.sleep(ctx, 3*time.Second)
		}
	}
}

// PollPendingLinkCode is one edge tick's bounded Telegram poll. It checks D1 before taking the cross-isolate lease, so the
// edge does not long-poll when there is no link code to hear.
func (s *Service) PollPendingLinkCode(ctx context.Context) error {
	pending, err := s.st.HasPendingTelegramLinkCode(ctx, s.now())
	if err != nil || !pending {
		return err
	}
	return s.pollAdminLink(ctx)
}

// PollPendingLinkCodes is the edge tick's whole Telegram poll step: one read says whether an admin's or a person's link code
// waits, and only a bot with a code waiting is polled, each within its own time budget.
func (s *Service) PollPendingLinkCodes(ctx context.Context) error {
	admin, people, err := s.st.PendingTelegramLinkCodes(ctx, s.now())
	if err != nil || (!admin && !people) {
		return err
	}
	var errs []error
	for _, step := range []struct {
		wanted bool
		poll   func(context.Context) error
	}{{admin, s.pollAdminLink}, {people, s.pollUserLink}} {
		if !step.wanted {
			continue
		}
		stepCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
		errs = append(errs, step.poll(stepCtx))
		cancel()
	}
	return errors.Join(errs...)
}

// pollAdminLink is one bounded poll of the owner's bot, under the lease telegram-poll.
func (s *Service) pollAdminLink(ctx context.Context) error {
	if err := s.pollAdminLinkTimeout(ctx, s.cfg.PollTimeout); !errors.Is(err, errPollHeld) {
		return err
	}
	return nil
}

var errPollHeld = errors.New("the poll of the owner's bot is held by another isolate")

// pollAdminLinkTimeout is one poll that waits timeout seconds for updates (0: it only reads what is queued). errPollHeld says that
// it did not read: another isolate holds the lease.
func (s *Service) pollAdminLinkTimeout(ctx context.Context, timeout int) error {
	holder := store.NewID("lease_")
	taken, err := s.st.TakeLease(ctx, "telegram-poll", holder, 45*time.Second, s.now())
	if err != nil {
		return err
	}
	if !taken {
		return errPollHeld
	}
	defer func() {
		if err := s.st.ReleaseLease(ctx, "telegram-poll", holder); err != nil && ctx.Err() == nil {
			s.log.Warn("telegram: release poll lease", "code", "telegram_lease_release_failed", "err", err)
		}
	}()

	tok, botID, ok := s.tokenAndBotID(ctx)
	if !ok {
		return nil
	}
	offset := int64(0)
	if value, err := s.st.Setting(ctx, offsetKey); err == nil {
		offset, _ = strconv.ParseInt(value, 10, 64)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	s.mu.Lock()
	if s.pollFrom0 {
		offset, s.pollFrom0 = 0, false
	}
	pctx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.PollTimeout+15)*time.Second)
	s.pollStop = cancel
	s.mu.Unlock()
	updates, err := s.api.getUpdates(pctx, tok, offset, timeout)
	pollErr := pctx.Err()
	cancel()
	s.mu.Lock()
	s.pollStop = nil
	s.mu.Unlock()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if pollErr != nil && !errors.Is(pollErr, context.DeadlineExceeded) {
			return nil // the bot changed during the poll
		}
		s.setBotErr(errCode(err))
		s.log.Warn("telegram: getUpdates", "code", errCode(err))
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Another isolate may have replaced the bot while this poll was in flight. Its updates and offset belong to the old bot.
	current, err := s.st.TelegramBot(ctx)
	if errors.Is(err, store.ErrNotFound) || (err == nil && current.BotID != botID) {
		return nil
	}
	if err != nil {
		return err
	}
	s.setBotErr("")
	var updateErr error
	for _, update := range updates {
		if updateErr = s.handleUpdate(ctx, tok, update); updateErr != nil {
			break
		}
		offset = max(offset, update.UpdateID+1)
	}
	if len(updates) > 0 {
		return errors.Join(updateErr, s.st.SetSettings(ctx, map[string]string{offsetKey: strconv.FormatInt(offset, 10)}))
	}
	return nil
}

// resetOffset forgets the position in the updates of the old bot.
func (s *Service) resetOffset(ctx context.Context) {
	_ = s.st.SetSettings(ctx, map[string]string{offsetKey: "0"})
}

// handleUpdate hears one update of the owner's bot: a message (a link code, or an owner's reply to a draft's card) or the press of a button of a draft's card.
func (s *Service) handleUpdate(ctx context.Context, tok vault.Redacted, u tgUpdate) error {
	if m := u.Message; m != nil {
		if m.ReplyTo != nil { // an owner's reply to the card of a draft is theirs; any other message goes on as it did
			if heard, err := s.handleDraftReply(ctx, tok, *m); heard || err != nil {
				return err
			}
		}
		s.handleMessage(ctx, tok, *m)
	}
	if u.CallbackQuery != nil {
		return s.handleCallback(ctx, tok, *u.CallbackQuery)
	}
	return nil
}

// handleMessage answers a private chat that sends a valid link code (and a linked chat that says /start); every other chat
// gets no reply at all, so a stranger who finds the bot learns nothing from it.
func (s *Service) handleMessage(ctx context.Context, tok vault.Redacted, m tgMessage) {
	if m.Chat.Type != "private" {
		return
	}
	fields := strings.Fields(m.Text)
	if len(fields) == 0 {
		return
	}
	cmd, _, _ := strings.Cut(fields[0], "@")
	if cmd != "/start" {
		return
	}
	if len(fields) >= 2 {
		if adminID, ok := s.takeCode(ctx, fields[1]); ok {
			l, brand := s.panel(ctx)
			if err := s.st.BindTelegramChat(ctx, adminID, m.Chat.ID, s.now()); err != nil {
				if !errors.Is(err, store.ErrNotFound) {
					s.log.Warn("telegram: bind chat", "code", "telegram_chat_bind_failed", "err", err)
				}
				return
			}
			s.auditAs(ctx, adminID, "telegram_link", nil, store.AuditBot)
			name := adminID
			if a, err := s.st.Admin(ctx, adminID); err == nil && a.DisplayName != "" {
				name = a.DisplayName
			}
			s.reply(ctx, tok, m.Chat.ID, linkedText(l, name, brand))
			return
		}
	}
	// no valid code: only an already linked chat is answered
	if link, err := s.st.TelegramLinkByChat(ctx, m.Chat.ID); err == nil {
		l, brand := s.panel(ctx)
		s.reply(ctx, tok, m.Chat.ID, alreadyLinkedText(l, link.AdminName, brand))
	}
}

func (s *Service) reply(ctx context.Context, tok vault.Redacted, chat int64, text string) {
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := s.api.sendMessage(sctx, tok, chat, text); err != nil && ctx.Err() == nil {
		s.log.Warn("telegram: reply", "code", errCode(err))
	}
}

// ---- link codes

func codeHash(code string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(h[:])
}

// newCode makes the one-time code of an admin (12 characters of base32: 60 bits) that lives linkCodeTTL. A new code
// replaces the admin's earlier one.
func (s *Service) newCode(ctx context.Context, adminID string) (code string, expires time.Time, err error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", time.Time{}, err
	}
	code = strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:]))[:12]
	expires = s.now().Add(linkCodeTTL)
	if err := s.st.SetTelegramLinkCode(ctx, codeHash(code), adminID, expires); err != nil {
		return "", time.Time{}, err
	}
	return code, expires, nil
}

// takeCode consumes a code: it works once, and only before it expires.
func (s *Service) takeCode(ctx context.Context, code string) (adminID string, ok bool) {
	adminID, err := s.st.TakeTelegramLinkCode(ctx, codeHash(code), s.now())
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
			s.log.Warn("telegram: consume link code", "code", "telegram_link_consume_failed", "err", err)
		}
		return "", false
	}
	return adminID, true
}

// ---- what is announced

// panel is the panel language and the brand name.
func (s *Service) panel(ctx context.Context) (L, string) {
	in, err := instance.Load(ctx, s.st)
	if err != nil {
		return "en", "Mistgate"
	}
	return L(in.Language), in.BrandName()
}

func (s *Service) nodeName(ctx context.Context, id string) string {
	if id == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, nodeNameTimeout) // the callers pass Background: a hung read must not hold them for ever
	defer cancel()
	if n, err := s.st.Node(ctx, id); err == nil {
		return n.Name
	}
	return ""
}

func (s *Service) enqueue(it item) {
	s.mu.Lock()
	it.at = s.now()
	s.pending = append(s.pending, it)
	s.settleLocked()
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
	s.flushAfterResponse() // the edge has no send loop; a no-op on the VPS
}

// takeBack drops what still waits about an alert that ended with nothing to say. A flush that is out with the items gets a
// silent line to meet them when it puts them back.
func (s *Service) takeBack(alert string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = append(s.pending, item{to: everyone, alert: alert, ends: true, silent: true, at: s.now(), text: func(L, string) string { return "" }})
	s.settleLocked()
	if n := len(s.pending); !s.sending && n > 0 && s.pending[n-1].silent && s.pending[n-1].alert == alert {
		s.pending = s.pending[:n-1]
	}
}

// settleLocked keeps the queue true to the alerts it speaks of (s.mu is held):
//   - a later opening of an alert, or a silent end, replaces what still waits about it;
//   - an end gives the opening still waiting its own age: the two are sent or dropped together, "resolved" never without "broken";
//   - what has waited queueKeep is dropped, but not the opening of an alert that is still open (VPS only: on the edge another
//     isolate may hear the end, so nothing is kept for ever);
//   - over maxPending the oldest goes, with everything about the same alert.
func (s *Service) settleLocked() {
	now := s.now()
	replaced, ended := map[string]bool{}, map[string]time.Time{}
	kept := make([]item, 0, len(s.pending))
	for i := len(s.pending) - 1; i >= 0; i-- { // newest first
		it := s.pending[i]
		open := false
		if it.alert != "" {
			switch {
			case replaced[it.alert]:
				continue
			case it.silent:
				replaced[it.alert] = true
			case it.ends:
				ended[it.alert] = it.at
			default:
				replaced[it.alert] = true
				if at, ok := ended[it.alert]; ok {
					it.at = at
				} else {
					open = !s.cfg.Edge
				}
			}
		}
		if !open && now.Sub(it.at) >= queueKeep {
			delete(s.announcing, it.noticeID())
			continue
		}
		kept = append(kept, it)
	}
	slices.Reverse(kept)
	for len(kept) > maxPending { // ponytail: an end that comes after its opening was pushed out goes alone
		old := kept[0]
		delete(s.announcing, old.noticeID())
		kept = slices.DeleteFunc(kept[1:], func(it item) bool { return old.alert != "" && it.alert == old.alert })
	}
	s.pending = kept
}

func (s *Service) enqueueNotice(key, version string, it item) {
	it.noticeKey, it.noticeVersion = key, version
	id := it.noticeID()
	s.mu.Lock()
	if _, exists := s.announcing[id]; exists {
		s.mu.Unlock()
		return
	}
	s.announcing[id] = struct{}{}
	s.mu.Unlock()
	s.enqueue(it)
}

func (s *Service) noticeDelivered(ctx context.Context, it item) {
	if id := it.noticeID(); id != "" {
		if err := s.st.SetSettings(context.WithoutCancel(ctx), map[string]string{it.noticeKey: it.noticeVersion}); err != nil {
			s.log.Warn("telegram: remember announced version", "code", "telegram_notice_store_failed", "err", err)
		}
		s.mu.Lock()
		delete(s.announcing, id)
		s.mu.Unlock()
	}
}

func (s *Service) finishNotices(items []item, retained map[string]struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range items {
		id := it.noticeID()
		if id == "" {
			continue
		}
		if _, queued := retained[id]; !queued {
			delete(s.announcing, id)
		}
	}
}

// AlertTransition is health.Config.OnTransition: an alert opened (or re-opened) or ended. An alert already announced as open
// is not announced again; one that ended because a worse one replaced it, was accepted as normal or lost its node says
// nothing; one the admin muted ends and re-opens quietly.
func (s *Service) AlertTransition(a store.HealthAlert, resolved bool) {
	if a.Severity < minSeverity {
		// An alert announced and then lowered to info ends as announced: it is told once more, so that its "open" is not left
		// forgotten (and a later one is not taken for it). One that never was announced stays silent.
		s.mu.Lock()
		_, announced := s.open[a.Kind+"/"+a.NodeID+"/"+a.Subject]
		s.mu.Unlock()
		if !resolved || s.cfg.Edge || !announced {
			return
		}
	}
	// a scheduled task's alerts go to Telegram only when the owner asked for it on the task
	if (a.Kind == "scheduled_check" || a.Kind == "scheduled_task_failing") && a.Params["telegram"] != "1" {
		return
	}
	key := a.Kind + "/" + a.NodeID + "/" + a.Subject
	if !s.cfg.Edge { // on the edge the alert row and the health-eval lease decide; a per-isolate map would drop a re-open
		s.mu.Lock()
		now := s.now()
		s.pruneOpenLocked(now)
		if resolved {
			delete(s.open, key)
		} else if _, exists := s.open[key]; exists {
			s.mu.Unlock()
			return
		} else {
			s.open[key] = now
			s.pruneOpenLocked(now)
		}
		s.mu.Unlock()
	}
	// a person is told once a day: the end of a quiet day is not a second message, and the opening is news like any other
	daily := a.Kind == "torrent" || a.Kind == "device_limit"
	if resolved {
		silent := a.MutedUntil.After(s.now())
		switch a.Resolution {
		case "superseded", "accepted", "node_retired", "dismissed":
			silent = true
		}
		if daily {
			return
		}
		if silent {
			s.takeBack(key)
			return
		}
	}
	if !resolved && a.MutedUntil.After(s.now()) {
		return // a muted alert that flaps back is the news the admin silenced
	}
	node := s.nodeName(context.Background(), a.NodeID)
	adminURL := s.cfg.AdminURL
	it := item{to: everyone, text: func(l L, _ string) string {
		if resolved {
			return alertResolved(l, a, node)
		}
		return alertOpened(l, a, node, adminURL)
	}}
	if !daily {
		it.alert, it.ends = key, resolved
	}
	s.enqueue(it)
}

// BackupFailed announces a failed backup once; the next one that works resolves it. The scheduler retries with a growing
// wait, and every retry that fails again would otherwise be a message.
func (s *Service) BackupFailed(code string) {
	if s.openOnce("backup") {
		return
	}
	adminURL := s.cfg.AdminURL
	s.enqueue(item{to: ownerOnly, text: func(l L, _ string) string { return backupFailedText(l, code, adminURL) }})
}

// BackupOK resolves a failure that was announced.
func (s *Service) BackupOK() {
	s.mu.Lock()
	s.pruneOpenLocked(s.now())
	_, was := s.open["backup"]
	delete(s.open, "backup")
	s.mu.Unlock()
	if was {
		s.enqueue(item{to: ownerOnly, text: func(l L, _ string) string { return backupRecoveredText(l) }})
	}
}

// PlanWaiting announces an MCP plan that waits for the owner's approval: the owner only, with a link to the screen where the
// decision is made (never an approval from the chat).
func (s *Service) PlanWaiting(tool, tokenName string) {
	adminURL := s.cfg.AdminURL
	s.enqueue(item{to: ownerOnly, text: func(l L, _ string) string { return planWaitingText(l, tool, tokenName, adminURL) }})
}

// ProposalWaiting announces a proposal that waits for the owner's decision: the owner only, with a link to the screen where it
// is decided (never an answer from the chat, so no buttons).
func (s *Service) ProposalWaiting(n ProposalNews) { s.proposalMessage(n, proposalWaitingText) }

// ProposalApplied announces a change the panel made itself.
func (s *Service) ProposalApplied(n ProposalNews) { s.proposalMessage(n, proposalAppliedText) }

// ProposalFailed announces a change that did not happen.
func (s *Service) ProposalFailed(n ProposalNews) { s.proposalMessage(n, proposalFailedText) }

func (s *Service) proposalMessage(n ProposalNews, text func(L, ProposalNews, string, string, string) string) {
	node := s.nodeName(context.Background(), n.NodeID)
	profile := s.profileOfInbound(context.Background(), n.SubjectID)
	adminURL := s.cfg.AdminURL
	s.enqueue(item{to: ownerOnly, text: func(l L, _ string) string { return text(l, n, node, profile, adminURL) }})
}

// profileOfInbound is the name of the profile of an inbound, "" when it is gone or cannot be read in time.
func (s *Service) profileOfInbound(ctx context.Context, inboundID string) string {
	if inboundID == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, nodeNameTimeout)
	defer cancel()
	if m, err := s.st.InboundBriefs(ctx, []string{inboundID}); err == nil {
		return m[inboundID].ProfileName
	}
	return ""
}

// FollowUpProblem tells an admin that a follow-up of their assistant found a problem: only that admin's chat, and only when
// the follow-up asked for Telegram (the person asked the assistant for it). The summary is the model's one line, scrubbed.
func (s *Service) FollowUpProblem(adminID, summary string) {
	adminURL := s.cfg.AdminURL
	s.enqueue(item{to: func(l store.TelegramLinkRow) bool { return l.AdminID == adminID }, text: func(l L, _ string) string { return followUpProblemText(l, summary, adminURL) }})
}

// ClientLogs tells the owner (only the owner: a person's logs are the owner's business) that the logs of a person's app came, on
// request or on the person's own, or that the person refused the request. The text has names and a count, never a word of the logs.
// How often a device sends on its own is bounded at the intake (once in ten minutes), so there is no throttle here.
func (s *Service) ClientLogs(n ClientLogsNews) {
	switch n.Kind {
	case "received", "unasked", "declined":
	default:
		return
	}
	adminURL := s.cfg.AdminURL
	s.enqueue(item{to: ownerOnly, text: func(l L, _ string) string { return clientLogsText(l, n, adminURL) }})
}

// AwgPrepareFailed announces a failed build of the AmneziaWG kernel module on a node. at is the panel's time of the
// running-to-failed transition, which the fleet reports once per requested build: the same transition is told once, and a
// new build that fails again (even with the same code) is told again.
func (s *Service) AwgPrepareFailed(nodeID, code string, at int64) {
	key := "awgprep/" + nodeID + "/" + code + "/" + strconv.FormatInt(at, 10)
	if s.openOnce(key) {
		return
	}
	node := s.nodeName(context.Background(), nodeID)
	adminURL := s.cfg.AdminURL
	s.enqueue(item{to: ownerOnly, text: func(l L, _ string) string { return awgPrepareFailedText(l, node, code, adminURL) }})
}

func (s *Service) openOnce(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneOpenLocked(now)
	if _, exists := s.open[key]; exists {
		return true
	}
	s.open[key] = now
	s.pruneOpenLocked(now)
	return false
}

func (s *Service) pruneOpenLocked(now time.Time) {
	for key, openedAt := range s.open {
		if now.Sub(openedAt) >= openAlertTTL {
			delete(s.open, key)
		}
	}
	for len(s.open) > maxOpenAlerts {
		oldestKey := ""
		var oldest time.Time
		for key, openedAt := range s.open {
			if oldestKey == "" || openedAt.Before(oldest) {
				oldestKey, oldest = key, openedAt
			}
		}
		delete(s.open, oldestKey)
	}
}

// ---- release and agent watcher

func (s *Service) watchLoop(ctx context.Context) {
	if !s.sleepPlain(ctx, s.cfg.WatchFirst) {
		return
	}
	for {
		s.watch(ctx)
		if !s.sleepPlain(ctx, s.cfg.WatchEvery) {
			return
		}
	}
}

func (s *Service) sleepPlain(ctx context.Context, d time.Duration) bool {
	return s.wait(ctx, d, nil)
}

// canSend is whether a message for this audience would reach anybody (a bot and an enabled chat). The watcher checks this
// before it reads the update sources.
func (s *Service) canSend(ctx context.Context, to func(store.TelegramLinkRow) bool) bool {
	if _, err := s.st.TelegramBot(ctx); err != nil {
		return false
	}
	links, err := s.st.TelegramLinks(ctx)
	if err != nil {
		return false
	}
	for _, l := range links {
		if l.Enabled && to(l) {
			return true
		}
	}
	return false
}

// watch announces a signed panel release and agents behind a release, each once per version.
func (s *Service) watch(ctx context.Context) {
	// A watcher with no owner chat has no useful work; in particular, avoid the update-source reads on every edge isolate
	// when Telegram has not been configured.
	if !s.canSend(ctx, ownerOnly) {
		return
	}
	s.mu.Lock()
	src := s.sources
	s.mu.Unlock()
	adminURL := s.cfg.AdminURL
	told := func(key, version string) bool {
		v, err := s.st.Setting(ctx, key)
		return err == nil && v == version
	}
	if src.PanelRelease != nil {
		if v, ok := src.PanelRelease(); ok && v != "" && !told(notifiedRel, v) {
			s.enqueueNotice(notifiedRel, v, item{to: ownerOnly, text: func(l L, _ string) string { return releaseText(l, v, adminURL) }})
		}
	}
	if src.OutdatedAgents != nil {
		if v, nodes := src.OutdatedAgents(ctx); v != "" && len(nodes) > 0 && !told(notifiedAgent, v) {
			s.enqueueNotice(notifiedAgent, v, item{to: ownerOnly, text: func(l L, _ string) string { return agentsOutdatedText(l, v, nodes, adminURL) }})
		}
	}
}

// WatchTick runs the release and agent watcher every fifth scheduled minute on the edge.
func (s *Service) WatchTick(ctx context.Context, now time.Time) {
	if now.UTC().Minute()%5 == 0 {
		s.watch(ctx)
	}
}

// ---- sending

// sendLoop gathers a burst (the first queued item opens a Window) and sends it as one message per chat. What could not be sent
// is tried again after a growing pause, or with the next news.
func (s *Service) sendLoop(ctx context.Context) {
	var pause time.Duration // 0: nothing waits for another try
	for {
		if pause == 0 {
			select {
			case <-ctx.Done():
				s.finalFlush(ctx)
				return
			case <-s.notify:
			}
		} else if !s.wait(ctx, pause, s.notify) {
			s.finalFlush(ctx)
			return
		}
		if !s.sleepPlain(ctx, s.cfg.Window) {
			s.finalFlush(ctx)
			return
		}
		if s.flush(ctx) {
			pause = min(max(2*pause, retryFirst), retryCap)
		} else {
			pause = 0
		}
	}
}

// FlushNow replaces the VPS burst window for bounded edge jobs and request producers.
func (s *Service) FlushNow(ctx context.Context) {
	s.flush(ctx)
}

func (s *Service) flushAfterResponse() {
	if !s.cfg.Edge || s.cfg.AfterResponse == nil {
		return
	}
	s.cfg.AfterResponse(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second) // ends before Cloudflare's 30 s waitUntil limit
		defer cancel()
		s.FlushNow(ctx)
	})
}

// finalFlush sends what is queued when the panel stops (an update restarts it), but never holds the stop for long.
func (s *Service) finalFlush(ctx context.Context) {
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s.flush(fctx)
}

// flush sends what is queued; true: something is left to try again.
func (s *Service) flush(ctx context.Context) (retry bool) {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	s.settleLocked()
	items := s.pending
	s.pending = nil
	s.sending = len(items) > 0
	s.mu.Unlock()
	if len(items) == 0 {
		return false
	}
	defer func() {
		s.mu.Lock()
		s.sending = false
		s.mu.Unlock()
	}()
	tok, ok := s.token(ctx)
	if !ok {
		var retained map[string]struct{}
		// no bot: nobody to tell, the queue is dropped; a read that failed keeps it
		if _, err := s.st.TelegramBot(ctx); !errors.Is(err, store.ErrNotFound) || ctx.Err() != nil {
			retained, retry = s.requeueUndelivered(items, nil, nil), true
		}
		s.finishNotices(items, retained)
		return retry
	}
	links, err := s.st.TelegramLinks(ctx)
	if err != nil {
		s.log.Warn("telegram: read links", "code", "telegram_links_read_failed", "err", err)
		s.finishNotices(items, s.requeueUndelivered(items, nil, nil))
		return true
	}
	l, brand := s.panel(ctx)
	finished := make([]map[string]struct{}, len(items))
	markFinished := func(itemIndex int, adminID string) {
		if finished[itemIndex] == nil {
			finished[itemIndex] = map[string]struct{}{}
		}
		finished[itemIndex][adminID] = struct{}{}
	}
	for _, link := range links {
		if ctx.Err() != nil {
			retained := s.requeueUndelivered(items, links, finished)
			s.finishNotices(items, retained)
			return true
		}
		if !link.Enabled {
			continue
		}
		var lines []string
		lineItems := make([][]int, 0, len(items))
		lineIndexes := make(map[string]int, len(items))
		for itemIndex, it := range items {
			if !it.to(link) {
				continue
			}
			t := it.text(l, brand)
			if t == "" {
				markFinished(itemIndex, link.AdminID)
				continue
			}
			if lineIndex, found := lineIndexes[t]; found {
				lineItems[lineIndex] = append(lineItems[lineIndex], itemIndex)
				continue
			}
			lineIndexes[t] = len(lines)
			lines = append(lines, t)
			lineItems = append(lineItems, []int{itemIndex})
		}
		for _, msg := range chunk(lines) {
			if ctx.Err() != nil {
				retained := s.requeueUndelivered(items, links, finished)
				s.finishNotices(items, retained)
				return true
			}
			result := s.deliver(ctx, tok, link.ChatID, msg.text)
			if result == deliveryCanceled {
				retained := s.requeueUndelivered(items, links, finished)
				s.finishNotices(items, retained)
				return true
			}
			if result == deliveryGaveUp {
				retry = true
				break // the rest of this chat waits too: a later line never overtakes an earlier one
			}
			for _, lineIndex := range msg.lineIndexes {
				for _, itemIndex := range lineItems[lineIndex] {
					if result == deliverySent {
						s.noticeDelivered(ctx, items[itemIndex])
					}
					markFinished(itemIndex, link.AdminID)
				}
			}
		}
	}
	s.finishNotices(items, s.requeueUndelivered(items, links, finished))
	return retry
}

func (s *Service) requeueUndelivered(items []item, links []store.TelegramLinkRow, finished []map[string]struct{}) map[string]struct{} {
	retained := map[string]struct{}{}
	var remaining []item
	for i, it := range items {
		if links == nil {
			remaining = append(remaining, it)
			continue
		}
		admins := make(map[string]struct{})
		for _, link := range links {
			if !link.Enabled || !it.to(link) {
				continue
			}
			if i < len(finished) {
				if _, done := finished[i][link.AdminID]; done {
					continue
				}
			}
			admins[link.AdminID] = struct{}{}
		}
		if len(admins) == 0 {
			continue
		}
		to := it.to
		it.to = func(link store.TelegramLinkRow) bool {
			_, wanted := admins[link.AdminID]
			return wanted && to(link)
		}
		remaining = append(remaining, it)
	}
	if len(remaining) == 0 {
		return retained
	}
	s.mu.Lock()
	s.pending = append(remaining, s.pending...)
	s.settleLocked() // what was queued while these were on their way may replace them
	s.mu.Unlock()
	for _, it := range remaining {
		if id := it.noticeID(); id != "" {
			retained[id] = struct{}{}
		}
	}
	return retained
}

// chunk joins lines into messages that fit Telegram's limit (a line is never split; one too long is cut).
func chunk(lines []string) []messageChunk {
	var out []messageChunk
	var cur string
	var lineIndexes []int
	for i, ln := range lines {
		if len([]rune(ln)) > maxMessage {
			ln = string([]rune(ln)[:maxMessage])
		}
		if cur != "" && len([]rune(cur))+2+len([]rune(ln)) > maxMessage {
			out = append(out, messageChunk{text: cur, lineIndexes: lineIndexes})
			cur = ""
			lineIndexes = nil
		}
		if cur != "" {
			cur += "\n\n"
		}
		cur += ln
		lineIndexes = append(lineIndexes, i)
	}
	if cur != "" {
		out = append(out, messageChunk{text: cur, lineIndexes: lineIndexes})
	}
	return out
}

type messageChunk struct {
	text        string
	lineIndexes []int
}

type deliveryResult uint8

const (
	deliverySent    deliveryResult = iota
	deliveryRefused                // a 4xx or a refused token: retrying cannot help, dropped on both editions
	deliveryGaveUp                 // retries used up: it goes back to the queue
	deliveryCanceled
)

// deliver sends one message, trying again after a network failure or a server error with a doubling wait, and after 429 for
// as long as Telegram asks. A chat that cannot be written to (the user blocked the bot) or a refused token ends it at once
// (deliveryRefused); when the retries are used up the caller keeps the message for a later round (deliveryGaveUp).
func (s *Service) deliver(ctx context.Context, tok vault.Redacted, chat int64, text string) deliveryResult {
	wait := s.cfg.RetryBase
	attempt := 1
retry:
	for {
		if ctx.Err() != nil {
			return deliveryCanceled
		}
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := s.api.sendMessage(sctx, tok, chat, text)
		cancel()
		if err == nil {
			s.setBotErr("")
			return deliverySent
		}
		if ctx.Err() != nil {
			return deliveryCanceled
		}
		var ae *apiError
		errors.As(err, &ae)
		switch {
		case ae != nil && ae.Status == http.StatusTooManyRequests:
			d := retryAfterWait(ae.RetryAfter)
			s.log.Warn("telegram: rate limited", "code", "telegram_rate_limited", "retry_in", d.String())
			if !s.sleepPlain(ctx, d) {
				return deliveryCanceled
			}
			continue
		case ae != nil && ae.Status == http.StatusUnauthorized:
			s.setBotErr("unauthorized")
			s.log.Warn("telegram: the bot token is refused", "code", "telegram_unauthorized")
			return deliveryRefused
		case ae != nil && !ae.Transport && ae.Status >= 400 && ae.Status < 500:
			s.log.Warn("telegram: message refused", "code", "telegram_message_refused", "status", ae.Status, "desc", clip(ae.Desc, 80)) // a blocked bot, a deleted chat
			return deliveryRefused
		default:
			s.setBotErr("unreachable")
			if attempt >= s.cfg.RetryMax {
				s.log.Warn("telegram: send failed, retry limit reached", "code", errCode(err), "attempt", attempt)
				break retry
			}
			s.log.Warn("telegram: send failed, will retry", "code", errCode(err), "attempt", attempt)
			if !s.sleepPlain(ctx, wait) {
				return deliveryCanceled
			}
			wait *= 2
			attempt++
		}
	}
	return deliveryGaveUp
}

// ---- audit

func (s *Service) auditAs(ctx context.Context, actor, action string, params map[string]any, source string) {
	if params == nil {
		params = map[string]any{}
	}
	b, err := json.Marshal(params)
	if err != nil {
		return
	}
	if err := s.st.Audit(ctx, s.now(), store.AuditEntry{Actor: actor, Action: action, Params: string(b), Result: "ok", Source: source}); err != nil {
		s.log.Warn("telegram: audit", "code", "telegram_audit_failed", "action", action, "err", err)
	}
}
