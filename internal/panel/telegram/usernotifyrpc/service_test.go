package usernotifyrpc

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	usernotifyv1 "github.com/mistgate/mistgate/gen/mistgate/usernotify/v1"
)

// A change with no patch is a bad request, not a panic. The service behind is never reached (it is nil here), so the whole list is
// checked first.
func TestApplyUserNoticeChangesNeedsAPatchInEveryChange(t *testing.T) {
	good := &usernotifyv1.UserNoticeChange{Patch: &usernotifyv1.SetUserNoticeKindRequest{Kind: "expired", Mode: "off"}}
	for name, kinds := range map[string][]*usernotifyv1.UserNoticeChange{
		"no patch":            {{ToDefault: true}},
		"a nil change":        {nil},
		"the second has none": {good, {StoredJson: "{}"}},
	} {
		_, err := rpc{}.ApplyUserNoticeChanges(context.Background(), connect.NewRequest(&usernotifyv1.ApplyUserNoticeChangesRequest{Kinds: kinds}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
}
