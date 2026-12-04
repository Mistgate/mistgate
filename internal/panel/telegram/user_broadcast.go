package telegram

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The owner's broadcast (spec 6, kind "broadcast"). The text is the owner's own: the notice carries it in approval_text and the sender
// (user_send.go) and the text for the app (user_app.go) take it as written, as one message of its own. The people it reaches, the
// channels and the pause are the store's (store/user_broadcast.go); this file checks what the owner wrote and asks the store.
//
// The problems a check names, and the messages of the refusals of a send, are the same words: empty, too_long, link (a link in a
// text that goes to Telegram: the bot never sends one), audience_invalid, nobody (nobody has a channel), too_soon (the pause).

// UserBroadcastTextMax is the longest text, in characters: the contract with the app (spec 6a).
const UserBroadcastTextMax = 1000

// ValidateUserBroadcast trims the text and says what is wrong with it: "" for nothing, else empty, too_long or link. A link counts
// only when Telegram is among the channels asked for (0 asks for both).
func ValidateUserBroadcast(text string, channels int) (trimmed, problem string) {
	trimmed = strings.TrimSpace(text)
	switch n := utf8.RuneCountInString(trimmed); {
	case n == 0 || !utf8.ValidString(trimmed):
		return trimmed, "empty"
	case n > UserBroadcastTextMax:
		return trimmed, "too_long"
	case (channels == 0 || channels&store.UserNoticeTelegram != 0) && store.UserTextHasLink(trimmed):
		return trimmed, "link"
	}
	return trimmed, ""
}

func broadcastText(_ string, params userParams) string {
	text, _ := params["text"].(string)
	return text
}

// UserBroadcastCheck is what a broadcast would do: the people it reaches and the first thing in its way.
type UserBroadcastCheck struct {
	store.UserBroadcastReach
	Problem string    // "" or empty, too_long, link, audience_invalid, nobody, too_soon
	Next    time.Time // when the next broadcast is allowed; zero = now
}

func (s *Service) broadcastFailed(what string, err error) error {
	return s.noticeFailed(what, "user_broadcast_failed", err)
}

// check counts the people and finds the first problem; the text it returns is the trimmed one.
func (s *Service) checkBroadcast(ctx context.Context, b store.UserBroadcast) (store.UserBroadcast, UserBroadcastCheck, error) {
	var out UserBroadcastCheck
	b.Text, out.Problem = ValidateUserBroadcast(b.Text, b.Channels)
	var err error
	if out.Next, err = s.st.UserBroadcastNext(ctx, s.now()); err != nil {
		return b, out, s.broadcastFailed("read the pause of broadcasts", err)
	}
	if out.Problem != "" && out.Problem != "link" { // the numbers are of use with a link in the text, not with none
		return b, out, nil
	}
	switch out.UserBroadcastReach, err = s.st.CountUserBroadcast(ctx, b); {
	case errors.Is(err, store.ErrUserBroadcastAudience):
		out.Problem = "audience_invalid"
	case err != nil:
		return b, out, s.broadcastFailed("count the people of a broadcast", err)
	case out.Problem == "" && out.Reach == 0:
		out.Problem = "nobody"
	case out.Problem == "" && !out.Next.IsZero():
		out.Problem = "too_soon"
	}
	return b, out, nil
}

// CheckUserBroadcast counts the people a broadcast would reach, per channel, and names what is in the way. Numbers only: every admin
// and every token may ask.
func (s *Service) CheckUserBroadcast(ctx context.Context, b store.UserBroadcast) (UserBroadcastCheck, error) {
	if _, err := noticeActor(ctx); err != nil {
		return UserBroadcastCheck{}, err
	}
	_, out, err := s.checkBroadcast(ctx, b)
	return out, err
}

// SendUserBroadcast writes the broadcast, one notice for each person it reaches, in one batch. The owner's, or a token carrying out the
// approved plan of user_broadcast. It returns the id to follow it by, how many people it was written for and when the next broadcast
// is allowed. A problem of the check is a refusal of the same word (INVALID_ARGUMENT for the text and the audience,
// FAILED_PRECONDITION for nobody and too_soon), and nothing is written.
func (s *Service) SendUserBroadcast(ctx context.Context, b store.UserBroadcast) (id string, reach int, next time.Time, err error) {
	a, err := noticeOwnerOf(ctx, auth.UserBroadcastTool)
	if err != nil {
		return "", 0, next, err
	}
	b, check, err := s.checkBroadcast(ctx, b)
	switch {
	case err != nil:
		return "", 0, next, err
	case check.Problem == "nobody" || check.Problem == "too_soon":
		return "", 0, next, fail(connect.CodeFailedPrecondition, check.Problem)
	case check.Problem != "":
		return "", 0, next, fail(connect.CodeInvalidArgument, check.Problem)
	}
	id, n, err := s.st.SendUserBroadcast(ctx, b, s.now())
	switch {
	case errors.Is(err, store.ErrUserBroadcastTooSoon): // another send was first, between the check and the write
		return "", 0, next, fail(connect.CodeFailedPrecondition, "too_soon")
	case errors.Is(err, store.ErrUserBroadcastAudience):
		return "", 0, next, fail(connect.CodeInvalidArgument, "audience_invalid")
	case err != nil:
		return "", 0, next, s.broadcastFailed("send a broadcast", err)
	case n == 0: // everybody lost their channel since the check
		return "", 0, next, fail(connect.CodeFailedPrecondition, "nobody")
	}
	// The text stays out of the audit: it is the people's, and the notices hold it. The id finds them.
	s.auditCtx(ctx, a, "user_broadcast_send", map[string]any{"id": id, "audience": b.Audience, "ids": len(b.IDs), "channels": b.Channels, "loud": b.Loud, "reach": n, "runes": utf8.RuneCountInString(b.Text)})
	next, _ = s.st.UserBroadcastNext(ctx, s.now())
	return id, int(n), next, nil
}

// UserBroadcastSummary is how a broadcast fares (the last one when id is "") and when the next is allowed. Every admin and token.
func (s *Service) UserBroadcastSummary(ctx context.Context, id string) (store.UserBroadcastStatus, time.Time, error) {
	if _, err := noticeActor(ctx); err != nil {
		return store.UserBroadcastStatus{}, time.Time{}, err
	}
	sum, err := s.st.UserBroadcastSummary(ctx, id)
	if err != nil {
		return sum, time.Time{}, s.broadcastFailed("read a broadcast", err)
	}
	next, err := s.st.UserBroadcastNext(ctx, s.now())
	if err != nil {
		return sum, next, s.broadcastFailed("read the pause of broadcasts", err)
	}
	return sum, next, nil
}
