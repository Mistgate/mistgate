package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/usernotify/v1/usernotifyv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// policy_usernotify.go names the procedures by literal paths so that auth does not import the generated package; the literals must
// be the generated names.
func TestUserNotifyPolicyLiteralsAreTheGeneratedNames(t *testing.T) {
	for literal, generated := range map[string]string{
		UserNotifyGetBotProcedure:       usernotifyv1connect.UserNotifyServiceGetUserBotProcedure,
		UserNotifySetBotProcedure:       usernotifyv1connect.UserNotifyServiceSetUserBotProcedure,
		UserNotifyClearBotProcedure:     usernotifyv1connect.UserNotifyServiceClearUserBotProcedure,
		UserNotifyBeginLinkProcedure:    usernotifyv1connect.UserNotifyServiceBeginUserTelegramLinkProcedure,
		UserNotifyCancelLinkProcedure:   usernotifyv1connect.UserNotifyServiceCancelUserTelegramLinkProcedure,
		UserNotifyListChatsProcedure:    usernotifyv1connect.UserNotifyServiceListUserTelegramChatsProcedure,
		UserNotifyUnlinkChatProcedure:   usernotifyv1connect.UserNotifyServiceUnlinkUserTelegramChatProcedure,
		UserNotifySetChatMutedProcedure: usernotifyv1connect.UserNotifyServiceSetUserTelegramChatMutedProcedure,
		UserNotifyTestChatProcedure:     usernotifyv1connect.UserNotifyServiceTestUserTelegramChatProcedure,
		UserNotifySetChatLimitProcedure: usernotifyv1connect.UserNotifyServiceSetUserTelegramChatLimitProcedure,
	} {
		if literal != generated {
			t.Errorf("policy names %q, the generated procedure is %q", literal, generated)
		}
	}
}

// The bot and the chat limit are the owner's (the bot also needs a step-up); a helper hands out links and manages a person's chats;
// reading is for every admin. No token or MCP agent may call any of it.
func TestUserNotifyServicePolicy(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		path                  string
		owner, helper, readon bool
		stepUp                bool
	}{
		{"GetUserBot", UserNotifyGetBotProcedure, true, true, true, false},
		{"SetUserBot", UserNotifySetBotProcedure, true, false, false, true},
		{"ClearUserBot", UserNotifyClearBotProcedure, true, false, false, true},
		{"BeginUserTelegramLink", UserNotifyBeginLinkProcedure, true, true, false, false},
		{"CancelUserTelegramLink", UserNotifyCancelLinkProcedure, true, true, false, false},
		{"ListUserTelegramChats", UserNotifyListChatsProcedure, true, true, true, false},
		{"UnlinkUserTelegramChat", UserNotifyUnlinkChatProcedure, true, true, false, false},
		{"SetUserTelegramChatMuted", UserNotifySetChatMutedProcedure, true, true, false, false},
		{"TestUserTelegramChat", UserNotifyTestChatProcedure, true, true, false, false},
		{"SetUserTelegramChatLimit", UserNotifySetChatLimitProcedure, true, false, false, false},
	} {
		if _, listed := procedureLevels[tc.path]; !listed {
			t.Errorf("%s has no explicit level", tc.name)
		}
		for role, want := range map[string]bool{store.RoleOwner: tc.owner, store.RoleHelper: tc.helper, store.RoleReadonly: tc.readon} {
			if got := roleAllows(role, levelOf(tc.path)); got != want {
				t.Errorf("%s as %s: allowed = %v, want %v", tc.name, role, got, want)
			}
		}
		if got := NeedsStepUp(tc.path); got != tc.stepUp {
			t.Errorf("%s needs step-up = %v, want %v", tc.name, got, tc.stepUp)
		}
		if _, allowed := TokenAccess(tc.path); allowed {
			t.Errorf("%s must stay closed to API tokens and MCP", tc.name)
		}
	}
}
