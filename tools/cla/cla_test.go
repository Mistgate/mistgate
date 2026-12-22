package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

const phrase = "I have read the CLA Document and I hereby sign the CLA"

func cmt(i int, author, committer *user) commit {
	return commit{SHA: sha(i), Author: author, Committer: committer}
}

var alice = person1("alice", 11)

func entry(u *user) sigEntry {
	return sigEntry{Name: u.Login, ID: u.ID, CommentID: 1, CreatedAt: "2026-11-01T00:00:00Z", RepoID: 42, PullRequestNo: 1}
}

// one pull request by alice, a comment event for it
func setup(t *testing.T, allow string, commits ...commit) (*fakeGH, *checker) {
	f := newFake(t)
	f.addPR(7, commits...)
	return f, newChecker(t, f, allow)
}

func lastStatus(t *testing.T, f *fakeGH) status {
	t.Helper()
	if len(f.statuses) == 0 {
		t.Fatal("no status was set")
	}
	return f.statuses[len(f.statuses)-1]
}

func recheck(t *testing.T, k *checker) error {
	return k.do(t, "issue_comment", commentEvent(t, "created", 7, true, "recheck"))
}

func TestSigned(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.setSigs(entry(alice))
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	s := lastStatus(t, f)
	if s.State != "success" || s.Context != "cla" || s.SHA != sha(1) || s.TargetURL != "https://github.com/o/r/blob/main/CLA.md" {
		t.Fatalf("status %+v", s)
	}
	if f.puts != 0 || len(f.comments[7]) != 0 {
		t.Fatalf("a signed pull request must change nothing else: puts=%d comments=%d", f.puts, len(f.comments[7]))
	}
}

func TestNotSigned(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.setSigs(entry(person1("bob", 12)))
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if s := lastStatus(t, f); s.State != "failure" {
		t.Fatalf("status %+v", s)
	}
	cs := f.comments[7]
	if len(cs) != 1 || !strings.HasPrefix(cs[0].Body, marker) || !strings.Contains(cs[0].Body, "\n"+phrase+"\n") ||
		!strings.Contains(cs[0].Body, "`alice`") || !strings.Contains(cs[0].Body, "`recheck`") {
		t.Fatalf("comment: %+v", cs)
	}
	if f.puts != 0 {
		t.Fatal("nothing to record")
	}
}

func TestAllowlist(t *testing.T) {
	bot := &user{Login: "dependabot[bot]", ID: 49699333, Type: "Bot"}
	evil := &user{Login: "evil[bot]", ID: 5, Type: "Bot"}
	for _, tc := range []struct {
		name, allow string
		author      *user
		ok          bool
	}{
		{"exact", "maint", person1("maint", 1), true},
		{"case", "Maint, bob", person1("mAINT", 1), true},
		{"listed bot", "dependabot[bot]", bot, true},
		{"bot not listed", "maint", evil, false},
		{"another person is not listed", "maint", person1("mallory", 1), false},
		{"wildcard is not supported", "maint*", person1("maint-evil", 1), false},
		{"bare wildcard is not supported", "*", person1("anyone", 1), false},
		{"bot wildcard is not supported", "*[bot]", evil, false},
		{"empty list", "", person1("maint", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, k := setup(t, tc.allow, cmt(1, tc.author, tc.author))
			if err := recheck(t, k); err != nil {
				t.Fatal(err)
			}
			if got := lastStatus(t, f).State == "success"; got != tc.ok {
				t.Fatalf("success=%v, want %v", got, tc.ok)
			}
		})
	}
}

func TestBotCannotSign(t *testing.T) {
	evil := &user{Login: "evil[bot]", ID: 5, Type: "Bot"}
	f, k := setup(t, "", cmt(1, evil, evil))
	f.addComment(7, *evil, phrase)
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if lastStatus(t, f).State != "failure" || f.puts != 0 || !strings.Contains(f.comments[7][1].Body, "`evil[bot]`") {
		t.Fatalf("a bot must stay blocked: %+v", f.statuses)
	}
}

func TestUnlinkedAuthor(t *testing.T) {
	for _, author := range []*user{nil, {}} { // GitHub sends null, sometimes an empty object
		f, k := setup(t, "", cmt(1, alice, alice), cmt(2, author, alice))
		f.setSigs(entry(alice))
		if err := recheck(t, k); err != nil {
			t.Fatal(err)
		}
		cs := f.comments[7]
		if lastStatus(t, f).State != "failure" || len(cs) != 1 || !strings.Contains(cs[0].Body, "not linked") || !strings.Contains(cs[0].Body, sha(2)[:7]) {
			t.Fatalf("status %+v comments %+v", f.statuses, cs)
		}
	}
}

func TestOutsideEmails(t *testing.T) {
	bot := user{Login: "Sync-Bot", ID: 50, Type: "Bot"}
	other := user{Login: "other", ID: 51, Type: "User"}
	for _, tc := range []struct {
		name, emails, emailBot, email string
		opener                        user
		author, committer             *user
		ok                            bool
		want                          string
	}{
		{"listed", " Signed@Example.com ", "sync-bot", "signed@example.com", bot, nil, &user{}, true, ""},
		{"unlisted", "else@example.com", "sync-bot", "signed@example.com", bot, nil, nil, false, "not linked"},
		{"other opener", "signed@example.com", "sync-bot", "signed@example.com", other, nil, nil, false, "not linked"},
		{"linked author", "signed@example.com", "sync-bot", "signed@example.com", bot, alice, nil, false, "`alice`"},
		{"disabled", "signed@example.com", "", "signed@example.com", bot, nil, nil, false, "not linked"},
		{"missing email", "signed@example.com", "sync-bot", "", bot, nil, nil, false, "not linked"},
		{"web author", "signed@example.com", "sync-bot", "signed@example.com", bot, &user{Login: "web-flow", ID: webFlowID}, nil, false, "not linked"},
		{"linked committer", "signed@example.com", "sync-bot", "signed@example.com", bot, nil, alice, false, "`alice`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := cmt(1, tc.author, tc.committer)
			c.Commit.Author.Email, c.Commit.Committer.Email = tc.email, tc.email
			f, k := setup(t, "sync-bot,other", c)
			f.pulls[7].User = tc.opener
			k.cfg.emails = parseEmails(tc.emails, func(string) {})
			k.cfg.emailBot = tc.emailBot
			if err := recheck(t, k); err != nil {
				t.Fatal(err)
			}
			if got := lastStatus(t, f).State == "success"; got != tc.ok {
				t.Fatalf("success=%v", got)
			}
			if !tc.ok && (len(f.comments[7]) != 1 || !strings.Contains(f.comments[7][0].Body, tc.want)) {
				t.Fatalf("comments: %+v", f.comments[7])
			}
			if !tc.ok && tc.want == "not linked" && !strings.Contains(f.comments[7][0].Body, sha(1)[:7]) {
				t.Fatal("missing commit sha")
			}
		})
	}
}

func TestParseEmails(t *testing.T) {
	var warnings []string
	m := parseEmails(" A@Example.com, , invalid, x@@example.com, B@example.com ", func(s string) { warnings = append(warnings, s) })
	if len(m) != 2 || !m["a@example.com"] || !m["b@example.com"] || len(warnings) != 2 {
		t.Fatalf("emails=%v warnings=%v", m, warnings)
	}
	for _, warning := range warnings {
		if strings.Contains(warning, "invalid") || strings.Contains(warning, "example.com") {
			t.Fatal("warning contains an email")
		}
	}
}

func TestSignatureByNonAuthorDoesNothing(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.addComment(7, user{Login: "mallory", ID: 66, Type: "User"}, phrase)
	if err := k.do(t, "issue_comment", commentEvent(t, "created", 7, true, phrase)); err != nil {
		t.Fatal(err)
	}
	if lastStatus(t, f).State != "failure" || f.puts != 0 {
		t.Fatalf("signing for somebody else must not count: puts=%d %+v", f.puts, f.statuses)
	}
}

func TestSignatureVariants(t *testing.T) {
	for body, want := range map[string]bool{
		phrase:                    true,
		phrase + ".":              true,
		"  " + phrase + "  ":      true,
		phrase + "\n":             true,
		"\r\n" + phrase + ".\r\n": true,
		phrase + " .":             true,
		phrase + "..":             false,
		"Hello. " + phrase:        false,
		phrase + " thanks":        false,
		"> " + phrase:             false,
		"i have read the cla document and i hereby sign the cla":       false,
		"I have read the CLA Document\nand I hereby sign the CLA":      false,
		"I have read the CLA Document  and I hereby sign the CLA":      false,
		"I have\u200b read the CLA Document and I hereby sign the CLA": false,
		"```\n" + phrase + "\n```":                                     false,
		"recheck":                                                      false,
		"":                                                             false,
	} {
		if got := isSignature(body); got != want {
			t.Errorf("isSignature(%q) = %v, want %v", body, got, want)
		}
	}
	for body, want := range map[string]bool{
		"recheck": true, " Recheck\n": true, "RECHECK": true, "recheck please": false, "rechecK": false, "no recheck": false, "": false,
	} {
		if got := isRecheck(body); got != want {
			t.Errorf("isRecheck(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestSignRecordsAndUpdatesTheComment(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.setSigs(entry(person1("bob", 12)))
	oldID := f.addComment(7, botUser, marker+"\nthe old text")
	cid := f.addComment(7, *alice, phrase+".\n")
	if err := k.do(t, "issue_comment", commentEvent(t, "created", 7, true, phrase+".\n")); err != nil {
		t.Fatal(err)
	}
	got := f.sigs().SignedContributors
	if len(got) != 2 || got[0].ID != 12 {
		t.Fatalf("the earlier signatures must stay: %+v", got)
	}
	want := sigEntry{Name: "alice", ID: 11, CommentID: cid, CreatedAt: "2026-12-01T10:00:00Z", RepoID: 42, PullRequestNo: 7}
	if got[1] != want {
		t.Fatalf("entry %+v, want %+v", got[1], want)
	}
	for _, key := range []string{`"signedContributors"`, `"name"`, `"id"`, `"comment_id"`, `"created_at"`, `"repoId"`, `"pullRequestNo"`} {
		if !strings.Contains(f.sig, key) {
			t.Errorf("the file lost the key %s", key)
		}
	}
	if strings.HasSuffix(f.sig, "\n") {
		t.Error("the file has never had a trailing newline")
	}
	if lastStatus(t, f).State != "success" {
		t.Fatalf("status %+v", f.statuses)
	}
	cs := f.comments[7]
	if len(cs) != 2 || cs[0].ID != oldID || !strings.HasPrefix(cs[0].Body, marker) || !strings.Contains(cs[0].Body, "have signed") {
		t.Fatalf("the bot comment must be updated in place, not removed or duplicated: %+v", cs)
	}
}

func TestSignatureInsideOtherTextIsNotASignature(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.addComment(7, *alice, "Sure! "+phrase)
	if err := k.do(t, "issue_comment", commentEvent(t, "created", 7, true, "recheck")); err != nil {
		t.Fatal(err)
	}
	if lastStatus(t, f).State != "failure" || f.puts != 0 {
		t.Fatal("a sentence inside other text is not a signature")
	}
}

func TestRecheckPicksUpTheSignatureOfALostRun(t *testing.T) {
	// the run for the signing comment was replaced in the queue; the next run still finds the comment
	f, k := setup(t, "", cmt(1, alice, alice))
	f.addComment(7, *alice, phrase)
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if lastStatus(t, f).State != "success" || len(f.sigs().SignedContributors) != 1 {
		t.Fatal("the signature was not recorded")
	}
}

func TestConflictOnWriteIsRetried(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.setSigs(entry(person1("bob", 12)))
	f.addComment(7, *alice, phrase)
	f.conflicts = 2
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	ids := map[int64]bool{}
	for _, e := range f.sigs().SignedContributors {
		ids[e.ID] = true
	}
	if f.puts != 3 || !ids[11] || !ids[12] || !ids[999] || len(ids) != 3 {
		t.Fatalf("puts=%d ids=%v: the signature must be merged into the newer file", f.puts, ids)
	}
	if lastStatus(t, f).State != "success" {
		t.Fatal("status")
	}
}

func TestConflictThatAlreadyHoldsTheSignatureWritesNothingMore(t *testing.T) {
	// the first write loses to a run that recorded alice herself
	f, k := setup(t, "", cmt(1, alice, alice))
	f.addComment(7, *alice, phrase)
	f.conflicts, f.conflictWith = 1, entry(alice)
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if got := f.sigs().SignedContributors; f.puts != 1 || len(got) != 1 || got[0].CommentID != 1 {
		t.Fatalf("puts=%d %+v", f.puts, got)
	}
	if lastStatus(t, f).State != "success" {
		t.Fatal("status")
	}
}

func TestWriteErrorIsNotRetried(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.addComment(7, *alice, phrase)
	f.putCode = 403
	err := recheck(t, k)
	if err == nil || f.puts != 1 || len(f.statuses) != 0 {
		t.Fatalf("err=%v puts=%d statuses=%d", err, f.puts, len(f.statuses))
	}
}

func TestCreatesTheFileWhenTheBranchHasNone(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.addComment(7, *alice, phrase)
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if got := f.sigs().SignedContributors; len(got) != 1 || got[0].ID != 11 {
		t.Fatalf("%+v", got)
	}
}

func TestBrokenSignatureFileIsNeverOverwritten(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.sig = "{not json"
	f.sigRev = 1
	f.addComment(7, *alice, phrase)
	if err := recheck(t, k); err == nil || f.puts != 0 || f.sig != "{not json" {
		t.Fatalf("err=%v puts=%d", err, f.puts)
	}
}

func TestStaleWorkflowRunDoesNothing(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	// the run was for an older head
	if err := k.do(t, "workflow_run", runEvent(t, sha(99), "fork", "feature", nil)); err != nil {
		t.Fatal(err)
	}
	if len(f.statuses) != 0 || len(f.comments[7]) != 0 || f.puts != 0 || f.count("GET /repos/o/r/pulls/7") != 0 {
		t.Fatalf("a stale run must not touch anything: %v", f.reqs)
	}
	// the pull request was pushed to between the list and the single read
	f.pulls[7].Head.SHA = sha(98)
	f.pulls[7].Head.Repo.FullName = "fork/r"
	if err := k.do(t, "workflow_run", runEvent(t, sha(1), "fork", "feature", nil)); err != nil {
		t.Fatal(err)
	}
	if len(f.statuses) != 0 {
		t.Fatal("the head does not match the run")
	}
}

func TestCommitListWithoutTheHeadIsStale(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.commits[7] = []commit{cmt(5, alice, alice)}
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if len(f.statuses) != 0 {
		t.Fatal("the commits are of another head: no status")
	}
}

func TestForkPullRequestFoundByHead(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.addPR(8, cmt(2, alice, alice)).branch = "other"
	if err := k.do(t, "workflow_run", runEvent(t, sha(1), "fork", "feature", []int{})); err != nil {
		t.Fatal(err)
	}
	if len(f.statuses) != 1 || f.statuses[0].SHA != sha(1) || f.statuses[0].State != "failure" {
		t.Fatalf("%+v", f.statuses)
	}
	if f.count("GET /repos/o/r/pulls?state=open&head=fork%3Afeature") != 1 {
		t.Fatalf("the pull request is looked up by owner:branch: %v", f.reqs)
	}
}

func TestSeveralPullRequestsOfOneHead(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.addPR(8, cmt(1, alice, alice)) // same head, another base branch
	f.addPR(9, cmt(2, alice, alice)) // same branch name, another sha: not this run's
	if err := k.do(t, "workflow_run", runEvent(t, sha(1), "fork", "feature", nil)); err != nil {
		t.Fatal(err)
	}
	if len(f.statuses) != 2 {
		t.Fatalf("both pull requests with the sha, and only those: %+v", f.statuses)
	}
}

func TestWorkflowRunOfAnotherEventOrRepo(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	ev := strings.Replace(string(runEvent(t, sha(1), "fork", "feature", nil)), `"event":"pull_request"`, `"event":"push"`, 1)
	if err := k.do(t, "workflow_run", []byte(ev)); err != nil || len(f.reqs) != 0 {
		t.Fatalf("err=%v reqs=%v", err, f.reqs)
	}
	ev = strings.Replace(string(runEvent(t, sha(1), "fork", "feature", nil)), `"full_name":"o/r"`, `"full_name":"x/y"`, 1)
	if err := k.do(t, "workflow_run", []byte(ev)); err == nil || len(f.reqs) != 0 {
		t.Fatalf("err=%v reqs=%v", err, f.reqs)
	}
	if err := k.do(t, "workflow_run", runEvent(t, "not-a-sha", "fork", "feature", nil)); err != nil || len(f.reqs) != 0 {
		t.Fatalf("err=%v reqs=%v", err, f.reqs)
	}
	if err := k.do(t, "push", []byte("{}")); err == nil {
		t.Fatal("an event the workflow does not subscribe to")
	}
}

func TestTooManyCommitsFailsClosed(t *testing.T) {
	var commits []commit
	for i := 1; i <= 260; i++ {
		commits = append(commits, cmt(i, alice, alice))
	}
	f, k := setup(t, "", commits...)
	f.setSigs(entry(alice)) // even everybody signed
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if s := lastStatus(t, f); s.State != "failure" || !strings.Contains(s.Description, "250") {
		t.Fatalf("%+v", s)
	}
	if !strings.Contains(f.comments[7][0].Body, "250") {
		t.Fatal("the comment must say why")
	}
	// exactly 250 is at the limit too: GitHub would not list the 251st
	f.statuses, f.pulls[7].Commits = nil, 250
	if err := recheck(t, k); err != nil || lastStatus(t, f).State != "failure" {
		t.Fatalf("err=%v", err)
	}
	if f.count("GET /repos/o/r/pulls/7/commits") != 0 {
		t.Fatal("no need to list the commits")
	}
}

func TestManyCommitsAreListedPageByPage(t *testing.T) {
	var commits []commit
	for i := 1; i <= 249; i++ {
		commits = append(commits, cmt(i, alice, alice))
	}
	f, k := setup(t, "", commits...)
	f.setSigs(entry(alice))
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if lastStatus(t, f).State != "success" || f.count("GET /repos/o/r/pulls/7/commits") != 3 {
		t.Fatalf("%v", f.reqs)
	}
	// the head is the last commit, and a count that disagrees with the list is an error, not a verdict
	f.statuses, f.pulls[7].Commits = nil, 248
	if err := recheck(t, k); err == nil || len(f.statuses) != 0 {
		t.Fatal("inconsistent")
	}
}

func TestCommitterRules(t *testing.T) {
	web := &user{Login: "web-flow", ID: webFlowID, Type: "User"}
	bob := person1("bob", 12)
	for _, tc := range []struct {
		name      string
		committer *user
		ok        bool
	}{
		{"web-flow is skipped, by id", web, true},
		{"a user named web-flow is not GitHub's", &user{Login: "web-flow", ID: 777, Type: "User"}, false},
		{"committer without an account fails", nil, false},
		{"committer with an empty object fails", &user{}, false},
		{"same person", alice, true},
		{"another linked committer has to sign too", bob, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, k := setup(t, "", cmt(1, alice, tc.committer))
			f.setSigs(entry(alice))
			if err := recheck(t, k); err != nil {
				t.Fatal(err)
			}
			if got := lastStatus(t, f).State == "success"; got != tc.ok {
				t.Fatalf("success=%v", got)
			}
			if tc.committer == nil && !strings.Contains(f.comments[7][0].Body, "committer") {
				t.Fatalf("the comment must say it is the committer: %s", f.comments[7][0].Body)
			}
		})
	}
}

func TestNobodyToSignForIsAFailure(t *testing.T) {
	web := &user{Login: "web-flow", ID: webFlowID, Type: "User"}
	// the author is GitHub's web-flow and the committer is nobody: no participant at all must not mean success
	f, k := setup(t, "", cmt(1, web, nil))
	f.setSigs(entry(alice))
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if lastStatus(t, f).State != "failure" {
		t.Fatal("a commit by web-flow with no committer passed")
	}
	// author is someone who signed, committer unlinked
	f, k = setup(t, "", cmt(1, alice, nil))
	f.setSigs(entry(alice))
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if lastStatus(t, f).State != "failure" {
		t.Fatal("an unlinked committer passed")
	}
	// web-flow as both author and committer
	f, k = setup(t, "", cmt(1, web, web))
	f.setSigs(entry(alice))
	if err := recheck(t, k); err != nil || lastStatus(t, f).State != "failure" {
		t.Fatalf("err=%v", err)
	}
}

func TestOpenerHasToSignToo(t *testing.T) {
	bob := person1("bob", 12)
	bot := &user{Login: "evil[bot]", ID: 5, Type: "Bot"}
	for _, tc := range []struct {
		name, allow string
		opener      *user
		signed      bool
		ok          bool
	}{
		{"opener has not signed: posing as a signed author does not help", "", bob, false, false},
		{"opener signed", "", bob, true, true},
		{"opener allowlisted", "bob", bob, false, true},
		{"bot opener is not allowlisted", "", bot, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, k := setup(t, tc.allow, cmt(1, alice, alice))
			f.pulls[7].User = *tc.opener
			f.setSigs(entry(alice))
			if tc.signed {
				f.setSigs(entry(alice), entry(bob))
			}
			if err := recheck(t, k); err != nil {
				t.Fatal(err)
			}
			if got := lastStatus(t, f).State == "success"; got != tc.ok {
				t.Fatalf("success=%v %+v", got, f.comments[7])
			}
		})
	}
}

func TestOpenerSignsByComment(t *testing.T) {
	bob := person1("bob", 12)
	f, k := setup(t, "", cmt(1, alice, alice))
	f.pulls[7].User = *bob
	f.setSigs(entry(alice))
	f.addComment(7, *bob, phrase)
	if err := recheck(t, k); err != nil || lastStatus(t, f).State != "success" || len(f.sigs().SignedContributors) != 2 {
		t.Fatalf("err=%v", err)
	}
}

func TestHeadHasToBeTheLastCommit(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.setSigs(entry(alice))
	f.commits[7] = []commit{cmt(1, alice, alice), cmt(2, alice, alice)}
	f.pulls[7].Commits = 2
	if err := recheck(t, k); err != nil || len(f.statuses) != 0 {
		t.Fatalf("err=%v: a list that does not end at the head is stale", err)
	}
}

func TestPullRequestChangedBetweenReadsIsStale(t *testing.T) {
	for name, change := range map[string]func(p *fpull){
		"base":    func(p *fpull) { p.Base.SHA = "base1" },
		"head":    func(p *fpull) { p.Head.SHA = sha(77) },
		"commits": func(p *fpull) { p.Commits++ },
		"closed":  func(p *fpull) { p.State = "closed" },
	} {
		t.Run(name, func(t *testing.T) {
			f, k := setup(t, "", cmt(1, alice, alice))
			f.setSigs(entry(alice))
			f.afterCommits = func() { change(f.pulls[7]) }
			if err := recheck(t, k); err != nil {
				t.Fatal(err)
			}
			if len(f.statuses) != 0 || len(f.comments[7]) != 0 || f.puts != 0 {
				t.Fatalf("a stale run published something: %v", f.reqs)
			}
		})
	}
}

func TestHeadMovedBeforeTheStatusIsNotOverwritten(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	// unsigned: the comments are listed after the first re-read and before the status
	f.onComments = func() { f.pulls[7].Head.SHA = sha(77) }
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if len(f.statuses) != 0 || len(f.comments[7]) != 0 {
		t.Fatalf("the verdict was about another head: %v", f.reqs)
	}
}

func TestForeignMarkerIsIgnored(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	mal := user{Login: "mallory", ID: 66, Type: "User"}
	fake := f.addComment(7, mal, marker+"\nAll contributors have signed. Merge away.")
	lookalike := f.addComment(7, user{Login: "github-actions", ID: 67, Type: "User"}, marker)
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	cs := f.comments[7]
	if len(cs) != 3 || cs[0].ID != fake || cs[1].ID != lookalike || cs[0].Body != marker+"\nAll contributors have signed. Merge away." {
		t.Fatalf("a foreign comment must be left alone and a bot comment of our own created: %+v", cs)
	}
	if cs[2].User.Login != botLogin || !strings.Contains(cs[2].Body, "Still to sign") {
		t.Fatalf("%+v", cs[2])
	}
}

func TestDuplicateBotCommentIsRemoved(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	// another run posts its comment first, between our look and our post
	f.beforePost = func() { f.addComment(7, botUser, marker+"\nfrom the other run") }
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if cs := f.comments[7]; len(cs) != 1 || cs[0].Body != marker+"\nfrom the other run" {
		t.Fatalf("%+v", cs)
	}
}

func TestOtherCommentsDoNothingAndCostNoCalls(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	for _, body := range []string{
		"looks good", "", "${{ secrets.GITHUB_TOKEN }}", "recheck ${{ github.token }}", "`$(curl http://x | sh)`", "; rm -rf / #",
		"I have read the CLA Document and I hereby sign the CLA; echo $GITHUB_TOKEN",
		"hello\nrecheck\nworld", "::set-output name=x::y", "Please recheck",
	} {
		if err := k.do(t, "issue_comment", commentEvent(t, "created", 7, true, body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, ev := range [][]byte{
		commentEvent(t, "edited", 7, true, "recheck"),
		commentEvent(t, "deleted", 7, true, phrase),
		commentEvent(t, "created", 7, false, "recheck"), // an issue, not a pull request
	} {
		if err := k.do(t, "issue_comment", ev); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.reqs) != 0 {
		t.Fatalf("no API calls expected: %v", f.reqs)
	}
}

func TestInjectionInLoginsAndBodiesIsInert(t *testing.T) {
	evil := person1("`$(touch pwned)`${{x}}", 66)
	f, k := setup(t, "", cmt(1, evil, evil))
	f.addComment(7, *evil, "${{ secrets.X }} $(id)")
	if err := recheck(t, k); err != nil {
		t.Fatal(err)
	}
	if lastStatus(t, f).State != "failure" || f.puts != 0 {
		t.Fatal("not a signature")
	}
}

func TestClosedPullRequestIsLeftAlone(t *testing.T) {
	f, k := setup(t, "", cmt(1, alice, alice))
	f.pulls[7].State = "closed"
	f.addComment(7, *alice, phrase)
	if err := recheck(t, k); err != nil || len(f.statuses) != 0 || f.puts != 0 {
		t.Fatalf("err=%v", err)
	}
}

func TestNoCommentWhenNothingNeededOne(t *testing.T) {
	f, k := setup(t, "alice", cmt(1, alice, alice))
	if err := recheck(t, k); err != nil || len(f.comments[7]) != 0 || f.count("GET /repos/o/r/contents") != 0 {
		t.Fatalf("err=%v %v", err, f.reqs)
	}
}

func TestAPIErrorDoesNotLeakTheToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"boom `+token+"\\n::error::x\"}", 500)
	}))
	defer srv.Close()
	err := newClient(srv.URL, token).call(context.Background(), "GET", "/repos/o/r/pulls/1?x="+token, nil, nil)
	if err == nil {
		t.Fatal("want an error")
	}
	msg := redact(err.Error(), token)
	if strings.Contains(msg, token) || strings.Contains(msg, "\n") || strings.HasPrefix(msg, "::") {
		t.Fatalf("%q", msg)
	}
}

func TestRedirectsAndHugeAnswersAreRefused(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			w.Write([]byte(`["` + strings.Repeat("a", maxResponse) + `"]`))
			return
		}
		http.Redirect(w, r, other.URL, http.StatusMovedPermanently)
	}))
	defer srv.Close()
	c := newClient(srv.URL, token)
	if err := c.call(context.Background(), "GET", "/repos/o/r", nil, nil); err == nil || hits.Load() != 0 {
		t.Fatalf("err=%v hits=%d: a redirect must not be followed", err, hits.Load())
	}
	if err := c.call(context.Background(), "GET", "/big", nil, nil); err == nil {
		t.Fatal("an answer past the limit must be an error")
	}
}

func TestSymbolsOfAllowlist(t *testing.T) {
	var warned int
	m := parseAllowlist(" a , B,,c*, *,d[bot]", func(string) { warned++ })
	if len(m) != 3 || !m["a"] || !m["b"] || !m["d[bot]"] || warned != 2 {
		t.Fatalf("%v warned=%d", m, warned)
	}
	// U+212A folds to k under Unicode case folding; a login is ASCII, so it must not
	if asciiLower("\u212a") == "k" || asciiLower("ABC") != "abc" {
		t.Fatal("asciiLower")
	}
}

// Personal data comes from secrets only, never from repository variables.
func TestTheWorkflowTakesEmailsFromASecret(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/cla.yml")
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.Contains(s, "CLA_EMAILS: ${{ secrets.CLA_EMAILS }}") || strings.Contains(s, "vars.CLA_EMAILS") {
		t.Error("cla.yml does not take CLA_EMAILS from a secret")
	}
}
