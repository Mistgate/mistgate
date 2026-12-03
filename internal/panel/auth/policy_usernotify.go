package auth

// The UserNotifyService (proto/mistgate/usernotify/v1: the bot of the people and a person's Telegram chats) is a package of its
// own, plugged in by the roles that serve the admin API (app.Config.UserNotifyAPI). Its procedures are named here by path, not by
// the generated constants, for the reason policy_proposal.go gives: auth is linked into every Worker, and the generated package
// must be linked only where the service is served. A test compares these literals with the generated names
// (policy_usernotify_test.go). The levels and step-ups are lines of the literal maps in policy.go and policy_tokens.go.
//
// The policy: the bot and the chat limit are the owner's (setting or clearing the bot also needs a step-up); handing out a link and
// managing a person's chats is what a helper does for a user; reading is for every admin. None is open to API tokens or MCP.
const (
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
)
