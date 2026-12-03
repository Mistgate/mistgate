package access

import (
	"slices"
	"testing"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

func TestProfileOrderAdminListAndConflicts(t *testing.T) {
	e := newEnv(t)
	a, b := e.profile("A", `{}`).Id, e.profile("B", `{}`).Id
	baseline := []string{a, b}
	saved := []string{b, a}
	list := func(want []string) {
		t.Helper()
		r := must(e.s.ListProfiles(e.ctx, req(&adminv1.ListProfilesRequest{}))).Msg
		if !slices.Equal(r.SavedProfileOrder, want) {
			t.Fatalf("saved order = %v, want %v", r.SavedProfileOrder, want)
		}
		var ids []string
		for _, p := range r.Profiles {
			ids = append(ids, p.Id)
		}
		if !slices.Equal(ids, baseline) {
			t.Fatalf("profile list = %v, want %v", ids, baseline)
		}
	}
	save := func(previous, ordered []string) error {
		_, err := e.s.SetProfileOrder(e.ctx, req(&adminv1.SetProfileOrderRequest{PreviousProfileIds: previous, ProfileIds: ordered}))
		return err
	}
	list(nil)
	wantCode(t, save(nil, []string{a, a}), connect.CodeInvalidArgument)
	if err := save(nil, saved); err != nil {
		t.Fatal(err)
	}
	if err := save(saved, saved); err != nil {
		t.Fatal(err)
	}
	list(saved)
	wantCode(t, save(nil, baseline), connect.CodeAborted)
	list(saved)
	if err := save(saved, nil); err != nil {
		t.Fatal(err)
	}
	list(nil)
	var audits int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM audit WHERE action = 'profile.order'`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 2 {
		t.Fatalf("order audit entries = %d, want 2 (save and reset)", audits)
	}
}
