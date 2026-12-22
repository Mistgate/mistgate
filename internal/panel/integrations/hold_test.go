package integrations

import (
	"context"
	"testing"
)

// A row that could not be read neither closes its alert nor starts the count of the bad time again.
func TestReadErrorHoldsTheAlert(t *testing.T) {
	svc := New(nil)
	st := Status{State: Degraded, Reason: "read_failed"}
	svc.Alert("backup_failed", "backup", 2, func(context.Context) Cond { return BackupCond(st, "") })
	for _, c := range []Cond{BotCond(st, svc.now()), ReachCond("bsbord", st), BackupCond(st, "")} {
		if !c.Unknown || c.Bad {
			t.Fatalf("cond %+v", c)
		}
	}
	got := svc.Conditions(context.Background())
	if len(got) != 1 || !got[0].Hold || got[0].Kind != "backup_failed" || got[0].Subject != "backup" {
		t.Fatalf("conditions %+v", got)
	}
}
