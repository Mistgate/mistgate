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
		UserNotifyTestBotProcedure:      usernotifyv1connect.UserNotifyServiceTestUserBotProcedure,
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
		UserNotifyListSamplesProcedure:  usernotifyv1connect.UserNotifyServiceListUserNoticeSamplesProcedure,
		UserNotifyGetKindsProcedure:     usernotifyv1connect.UserNotifyServiceGetUserNoticeSettingsProcedure,
		UserNotifySetKindProcedure:      usernotifyv1connect.UserNotifyServiceSetUserNoticeKindProcedure,
		UserNotifyResetKindProcedure:    usernotifyv1connect.UserNotifyServiceResetUserNoticeKindProcedure,
		UserNotifyGetOverridesProcedure: usernotifyv1connect.UserNotifyServiceGetUserNoticeOverridesProcedure,
		UserNotifySetOffProcedure:       usernotifyv1connect.UserNotifyServiceSetUserNoticeOffProcedure,
		UserNotifyApplyProcedure:        usernotifyv1connect.UserNotifyServiceApplyUserNoticeChangesProcedure,
		UserNotifyListNoticesProcedure:  usernotifyv1connect.UserNotifyServiceListUserNoticesProcedure,
		UserNotifyListHistoryProcedure:  usernotifyv1connect.UserNotifyServiceListUserNoticeHistoryProcedure,

		UserNotifyCheckBroadcastProcedure: usernotifyv1connect.UserNotifyServiceCheckUserBroadcastProcedure,
		UserNotifySendBroadcastProcedure:  usernotifyv1connect.UserNotifyServiceSendUserBroadcastProcedure,
		UserNotifyGetBroadcastProcedure:   usernotifyv1connect.UserNotifyServiceGetUserBroadcastProcedure,
	} {
		if literal != generated {
			t.Errorf("policy names %q, the generated procedure is %q", literal, generated)
		}
	}
}

// The bot and the chat limit are the owner's (the bot also needs a step-up); a helper hands out links and manages a person's chats;
// reading is for every admin. No token or MCP agent may call any of that. The settings of the kinds, the person's switched-off kinds and
// the journal are read by every admin and every token, and changed by the owner, a token only inside the owner's approved plan.
func TestUserNotifyServicePolicy(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		path                  string
		owner, helper, readon bool
		stepUp                bool
		token                 int // TokenAccess*, 0 = closed to tokens
	}{
		{"TestUserBot", UserNotifyTestBotProcedure, true, false, false, false, 0},
		{"GetUserBot", UserNotifyGetBotProcedure, true, true, true, false, 0},
		{"SetUserBot", UserNotifySetBotProcedure, true, false, false, true, 0},
		{"ClearUserBot", UserNotifyClearBotProcedure, true, false, false, true, 0},
		{"BeginUserTelegramLink", UserNotifyBeginLinkProcedure, true, true, false, false, 0},
		{"CancelUserTelegramLink", UserNotifyCancelLinkProcedure, true, true, false, false, 0},
		{"ListUserTelegramChats", UserNotifyListChatsProcedure, true, true, true, false, 0},
		{"UnlinkUserTelegramChat", UserNotifyUnlinkChatProcedure, true, true, false, false, 0},
		{"SetUserTelegramChatMuted", UserNotifySetChatMutedProcedure, true, true, false, false, 0},
		{"TestUserTelegramChat", UserNotifyTestChatProcedure, true, true, false, false, 0},
		{"SetUserTelegramChatLimit", UserNotifySetChatLimitProcedure, true, false, false, false, 0},
		{"ListUserNoticeSamples", UserNotifyListSamplesProcedure, true, true, true, false, TokenAccessDirect},
		{"GetUserNoticeSettings", UserNotifyGetKindsProcedure, true, true, true, false, TokenAccessDirect},
		{"SetUserNoticeKind", UserNotifySetKindProcedure, true, false, false, false, 0},
		{"ResetUserNoticeKind", UserNotifyResetKindProcedure, true, false, false, false, 0},
		{"GetUserNoticeOverrides", UserNotifyGetOverridesProcedure, true, true, true, false, TokenAccessDirect},
		{"SetUserNoticeOff", UserNotifySetOffProcedure, true, false, false, false, 0},
		{"ApplyUserNoticeChanges", UserNotifyApplyProcedure, true, false, false, false, TokenAccessApproved},
		{"ListUserNotices", UserNotifyListNoticesProcedure, true, true, true, false, TokenAccessDirect},
		{"ListUserNoticeHistory", UserNotifyListHistoryProcedure, true, true, true, false, 0},
		{"CheckUserBroadcast", UserNotifyCheckBroadcastProcedure, true, true, true, false, TokenAccessDirect},
		{"SendUserBroadcast", UserNotifySendBroadcastProcedure, true, false, false, false, TokenAccessApproved},
		{"GetUserBroadcast", UserNotifyGetBroadcastProcedure, true, true, true, false, TokenAccessDirect},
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
		got, allowed := TokenAccess(tc.path)
		if tc.token == 0 && allowed {
			t.Errorf("%s must stay closed to API tokens and MCP", tc.name)
		}
		if tc.token != 0 && got != tc.token {
			t.Errorf("%s token access = %d (listed: %v), want %d", tc.name, got, allowed, tc.token)
		}
	}
}

// Only the plan of user_notify_settings_set may open the apply of the changes, and nothing else it.
func TestUserNotifySettingsGrant(t *testing.T) {
	for _, p := range []string{UserNotifyApplyProcedure} {
		if !GrantAllows("user_notify_settings_set", p) {
			t.Errorf("the plan of user_notify_settings_set may not call %s", p)
		}
		if GrantAllows("retention", p) {
			t.Errorf("another plan may call %s", p)
		}
	}
	for _, p := range []string{UserNotifySetChatLimitProcedure, UserNotifySetKindProcedure, UserNotifyResetKindProcedure, UserNotifySetOffProcedure} {
		if GrantAllows("user_notify_settings_set", p) {
			t.Errorf("the settings plan may call %s", p)
		}
	}
}

// Only the plan of user_broadcast may open the send, and the plan of the settings may not; a helper's token may make the plan (the
// owner's approval is what lets the apply through), and no token may send without one (TokenAccessApproved above).
func TestUserBroadcastGrant(t *testing.T) {
	if !GrantAllows(UserBroadcastTool, UserNotifySendBroadcastProcedure) {
		t.Error("the plan of user_broadcast may not send")
	}
	for _, tool := range []string{"user_notify_settings_set", "retention", "user_broadcast_x"} {
		if GrantAllows(tool, UserNotifySendBroadcastProcedure) {
			t.Errorf("the plan of %s may send a broadcast", tool)
		}
	}
	if GrantAllows(UserBroadcastTool, UserNotifyApplyProcedure) || GrantAllows(UserBroadcastTool, UserNotifySetKindProcedure) {
		t.Error("the plan of user_broadcast may change the settings")
	}
	if TokenProcedureRole(UserNotifySendBroadcastProcedure) != store.RoleHelper {
		t.Error("a helper's token may not make the plan")
	}
}
