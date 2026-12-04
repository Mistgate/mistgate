package auth

// The UserNotifyService (proto/mistgate/usernotify/v1: the bot of the people and a person's Telegram chats) is a package of its
// own, plugged in by the roles that serve the admin API (app.Config.UserNotifyAPI). Its procedures are named here by path, not by
// the generated constants, for the reason policy_proposal.go gives: auth is linked into every Worker, and the generated package
// must be linked only where the service is served. A test compares these literals with the generated names
// (policy_usernotify_test.go). The levels and step-ups are lines of the literal maps in policy.go and policy_tokens.go.
//
// The policy: the bot and the chat limit are the owner's (setting or clearing the bot also needs a step-up); handing out a link and
// managing a person's chats is what a helper does for a user; reading is for every admin. None of those is open to API tokens or MCP.
//
// The settings of the kinds of notice, the kinds switched off for a person and the journal are a different case, since the MCP
// tools user_notify_settings_get, user_notify_log and user_notify_settings_set_plan / _apply work through them: the three reads are every
// admin's and every token's (a kind, a mode, a count, a person's id: no chat id, no text, no secret), the three changes the
// owner's. A token reaches only ApplyUserNoticeChanges (all the changes of a plan or none), and only inside the plan of that tool
// which the owner approved (TokenAccessApproved and the grant of "user_notify_settings_set" in policy_tokens.go); the three
// single changes stay the owner's screen.
//
// The owner's broadcast: counting who it would reach and reading how it fares are every admin's and every token's (numbers, and the text
// of the broadcast, which the owner or the token that planned it wrote); sending is the owner's, and a token reaches it only inside the
// approved plan of "user_broadcast" (TokenAccessApproved and its grant in policy_tokens.go): a helper's token makes the plan, the
// owner approves the text word for word, the apply carries it out.
//
// ListUserNoticeHistory is the exception to the exception: it carries the text of each notice (the owner's own words, node names), so it
// is every admin session's and no token's (the service checks auth.SignedInSession as the second lock); the MCP log stays on ListUserNotices.
const (
	UserNotifyTestBotProcedure      = "/mistgate.usernotify.v1.UserNotifyService/TestUserBot"
	UserNotifyGetBotProcedure       = "/mistgate.usernotify.v1.UserNotifyService/GetUserBot"
	UserNotifySetBotProcedure       = "/mistgate.usernotify.v1.UserNotifyService/SetUserBot"
	UserNotifyClearBotProcedure     = "/mistgate.usernotify.v1.UserNotifyService/ClearUserBot"
	UserNotifyBeginLinkProcedure    = "/mistgate.usernotify.v1.UserNotifyService/BeginUserTelegramLink"
	UserNotifyCancelLinkProcedure   = "/mistgate.usernotify.v1.UserNotifyService/CancelUserTelegramLink"
	UserNotifyListChatsProcedure    = "/mistgate.usernotify.v1.UserNotifyService/ListUserTelegramChats"
	UserNotifyUnlinkChatProcedure   = "/mistgate.usernotify.v1.UserNotifyService/UnlinkUserTelegramChat"
	UserNotifySetChatMutedProcedure = "/mistgate.usernotify.v1.UserNotifyService/SetUserTelegramChatMuted"
	UserNotifyTestChatProcedure     = "/mistgate.usernotify.v1.UserNotifyService/TestUserTelegramChat"
	UserNotifySetChatLimitProcedure = "/mistgate.usernotify.v1.UserNotifyService/SetUserTelegramChatLimit"

	UserNotifyListSamplesProcedure  = "/mistgate.usernotify.v1.UserNotifyService/ListUserNoticeSamples"
	UserNotifyGetKindsProcedure     = "/mistgate.usernotify.v1.UserNotifyService/GetUserNoticeSettings"
	UserNotifySetKindProcedure      = "/mistgate.usernotify.v1.UserNotifyService/SetUserNoticeKind"
	UserNotifyResetKindProcedure    = "/mistgate.usernotify.v1.UserNotifyService/ResetUserNoticeKind"
	UserNotifyGetOverridesProcedure = "/mistgate.usernotify.v1.UserNotifyService/GetUserNoticeOverrides"
	UserNotifySetOffProcedure       = "/mistgate.usernotify.v1.UserNotifyService/SetUserNoticeOff"
	UserNotifyListNoticesProcedure  = "/mistgate.usernotify.v1.UserNotifyService/ListUserNotices"
	UserNotifyListHistoryProcedure  = "/mistgate.usernotify.v1.UserNotifyService/ListUserNoticeHistory"
	UserNotifyApplyProcedure        = "/mistgate.usernotify.v1.UserNotifyService/ApplyUserNoticeChanges"

	UserNotifyCheckBroadcastProcedure = "/mistgate.usernotify.v1.UserNotifyService/CheckUserBroadcast"
	UserNotifySendBroadcastProcedure  = "/mistgate.usernotify.v1.UserNotifyService/SendUserBroadcast"
	UserNotifyGetBroadcastProcedure   = "/mistgate.usernotify.v1.UserNotifyService/GetUserBroadcast"
)
