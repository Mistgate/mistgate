package access

import (
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// A profile whose server was only on a node that is now retired can be deleted: the node cannot apply it, so its inbound must
// not block the deletion (the bug named retired nodes in profile_deployed).
func TestDeleteProfileAfterRetiringItsOnlyNode(t *testing.T) {
	e := newEnv(t)
	e.node("nod_old", "old", "old.example.com", "active")
	p := e.profile("legacy", "")
	e.inbound(p.Id, "nod_old")

	if err := e.st.RetireNode(e.ctx, "nod_old", e.clock); err != nil {
		t.Fatal(err)
	}
	if got := e.nodeIDsOf(p.Id); len(got) != 0 {
		t.Fatalf("the retired node kept its inbound: %v", got)
	}
	if _, err := e.s.DeleteProfile(e.ctx, req(&adminv1.DeleteProfileRequest{ProfileId: p.Id})); err != nil {
		t.Fatalf("delete after retire: %v", err)
	}
	_, err := e.s.GetProfile(e.ctx, req(&adminv1.GetProfileRequest{ProfileId: p.Id}))
	wantCode(t, err, connect.CodeNotFound)
}

// An inbound left on a node that was retired before inbounds were cleaned (the state an old panel left) does not keep the
// profile alive either: DeleteProfile cleans it in the same transaction, with the tombstone a deleted inbound gets.
func TestDeleteProfileCleansAnInboundLeftOnARetiredNode(t *testing.T) {
	e := newEnv(t)
	e.node("nod_old", "old", "old.example.com", "active")
	p := e.profile("legacy", "")
	in := e.inbound(p.Id, "nod_old")
	// The retirement of an older panel: the node is retired, its inbound stays.
	e.sql(`UPDATE node SET state = 'retired' WHERE id = 'nod_old'`)

	if _, err := e.s.DeleteProfile(e.ctx, req(&adminv1.DeleteProfileRequest{ProfileId: p.Id})); err != nil {
		t.Fatalf("a stale inbound on a retired node blocked the delete: %v", err)
	}
	var inbound, profile, tombstone int
	if err := e.st.R.QueryRow(`SELECT
		(SELECT count(*) FROM inbound WHERE id = ?),
		(SELECT count(*) FROM profile WHERE id = ?),
		(SELECT count(*) FROM node_inbound_stats_tombstone WHERE inbound_id = ?)`, in.Id, p.Id, in.Id).
		Scan(&inbound, &profile, &tombstone); err != nil {
		t.Fatal(err)
	}
	if inbound != 0 || profile != 0 || tombstone != 1 {
		t.Fatalf("after the delete: inbound %d, profile %d, tombstone %d; want 0, 0, 1", inbound, profile, tombstone)
	}
}

// The refusal names only the nodes that can still apply the profile; a retired node's stale inbound is not one of them.
func TestProfileDeployedNamesOnlyLiveNodes(t *testing.T) {
	e := newEnv(t)
	e.node("nod_live", "live", "live.example.com", "active")
	e.node("nod_old", "old", "old.example.com", "active")
	p := e.profile("main", "")
	e.inbound(p.Id, "nod_live")
	e.inbound(p.Id, "nod_old")
	e.sql(`UPDATE node SET state = 'retired' WHERE id = 'nod_old'`)

	_, err := e.s.DeleteProfile(e.ctx, req(&adminv1.DeleteProfileRequest{ProfileId: p.Id}))
	wantMsg(t, err, "failed_precondition: profile_deployed: nodes=live")
}

// Removing a profile from its live nodes and deleting it takes a stale inbound on a retired node with it, and a partial
// selection is still refused, naming only the live node it left out (the stale row is not a deployment).
func TestRemoveProfileFromNodesCleansARetiredRow(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"l1", "l2", "stale"} {
		e.node("nod_"+n, n, n+".example.com", "active")
	}
	p := e.profile("main", "")
	for _, n := range []string{"l1", "l2", "stale"} {
		e.inbound(p.Id, "nod_"+n)
	}
	e.sql(`UPDATE node SET state = 'retired' WHERE id = 'nod_stale'`)

	_, err := e.removeFrom(p.Id, true, "main", "nod_l1")
	wantMsg(t, err, "failed_precondition: profile_deployed: nodes=l2")
	if got := e.nodeIDsOf(p.Id); len(got) != 3 {
		t.Fatalf("a refused delete removed inbounds: %v", got)
	}

	r, err := e.removeFrom(p.Id, true, "main", "nod_l1", "nod_l2")
	if err != nil || r.Removed != 2 || !r.ProfileDeleted {
		t.Fatalf("delete with a retired row = %+v, %v", r, err)
	}
	var inbound, profile, tombstone int
	if err := e.st.R.QueryRow(`SELECT
		(SELECT count(*) FROM inbound WHERE profile_id = ?),
		(SELECT count(*) FROM profile WHERE id = ?),
		(SELECT count(*) FROM node_inbound_stats_tombstone WHERE node_id IN ('nod_l1', 'nod_l2', 'nod_stale'))`, p.Id, p.Id).
		Scan(&inbound, &profile, &tombstone); err != nil {
		t.Fatal(err)
	}
	if inbound != 0 || profile != 0 || tombstone != 3 {
		t.Fatalf("after the delete: inbound %d, profile %d, tombstones %d; want 0, 0, 3", inbound, profile, tombstone)
	}
}
