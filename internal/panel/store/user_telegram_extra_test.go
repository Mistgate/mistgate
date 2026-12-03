//go:build !js

package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestUserTelegramStatsAndCodes(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_a", "usr_b")
	if p, c, last, err := s.UserTelegramStats(ctx); err != nil || p != 0 || c != 0 || !last.IsZero() {
		t.Fatalf("empty stats = %d %d %v %v", p, c, last, err)
	}
	if ok, _ := s.UserExists(ctx, "usr_a"); !ok {
		t.Error("usr_a does not exist")
	}
	if ok, _ := s.UserExists(ctx, "usr_x"); ok {
		t.Error("usr_x exists")
	}
	for i, u := range []string{"usr_a", "usr_a", "usr_b"} {
		if err := s.LinkUserTelegramChat(ctx, u, []byte{byte(i)}, []byte("sealed"), "en", 3, userNotifyNow); err != nil {
			t.Fatal(err)
		}
	}
	chats, _ := s.UserTelegramChats(ctx, "usr_a")
	if err := s.SetUserTelegramChatLastSent(ctx, "usr_a", chats[1].ID, userNotifyNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if p, c, last, err := s.UserTelegramStats(ctx); err != nil || p != 2 || c != 3 || !last.Equal(userNotifyNow.Add(time.Hour)) {
		t.Errorf("stats = %d %d %v %v", p, c, last, err)
	}

	hash := strings.Repeat("a", 64)
	if err := s.SetUserTelegramCode(ctx, hash, "usr_a", userNotifyNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if exp, err := s.UserTelegramCodeExpiry(ctx, "usr_a", userNotifyNow); err != nil || !exp.Equal(userNotifyNow.Add(time.Minute)) {
		t.Errorf("expiry = %v %v", exp, err)
	}
	if _, err := s.UserTelegramCodeExpiry(ctx, "usr_a", userNotifyNow.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Errorf("an expired code has an expiry: %v", err)
	}
	if _, err := s.UserTelegramCodeExpiry(ctx, "usr_b", userNotifyNow); !errors.Is(err, ErrNotFound) {
		t.Errorf("a person with no code has an expiry: %v", err)
	}
	if ok, err := s.DeleteUserTelegramCode(ctx, "usr_a"); err != nil || !ok {
		t.Errorf("delete = %v %v", ok, err)
	}
	if ok, err := s.DeleteUserTelegramCode(ctx, "usr_a"); err != nil || ok {
		t.Errorf("second delete = %v %v", ok, err)
	}
}

func TestPendingTelegramLinkCodes(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_a")
	if a, p, err := s.PendingTelegramLinkCodes(ctx, userNotifyNow); err != nil || a || p {
		t.Fatalf("nothing waits: %v %v %v", a, p, err)
	}
	if err := s.SetUserTelegramCode(ctx, strings.Repeat("b", 64), "usr_a", userNotifyNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if a, p, err := s.PendingTelegramLinkCodes(ctx, userNotifyNow); err != nil || a || !p {
		t.Fatalf("a person's code waits: %v %v %v", a, p, err)
	}
	if a, p, err := s.PendingTelegramLinkCodes(ctx, userNotifyNow.Add(time.Hour)); err != nil || a || p {
		t.Fatalf("it ran out: %v %v %v", a, p, err)
	}
}
