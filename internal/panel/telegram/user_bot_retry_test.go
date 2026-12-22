package telegram

import (
	"context"
	"testing"
)

// A /stop that could not be written down is heard again: the person asked for silence and must get it.
func TestUserBotHearsAgainWhatItCouldNotStore(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_1")
	e.join("usr_1", 401, "en")
	if _, err := e.st.W.Exec(`CREATE TRIGGER no_unlink BEFORE DELETE ON user_telegram_chat BEGIN SELECT RAISE(ABORT, 'disk'); END`); err != nil {
		t.Fatal(err)
	}
	e.utg.sayAs(401, "en", "/stop")
	if _, err := e.svc.pollUserBot(context.Background()); err == nil {
		t.Fatal("a failed /stop is reported as done")
	}
	if _, err := e.st.W.Exec(`DROP TRIGGER no_unlink`); err != nil {
		t.Fatal(err)
	}
	e.poll()
	if n := len(e.chats("usr_1")); n != 0 {
		t.Errorf("%d chats are still linked after the second hearing", n)
	}
}
