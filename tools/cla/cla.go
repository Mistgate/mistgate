package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const (
	signPhrase    = "I have read the CLA Document and I hereby sign the CLA"
	marker        = "<!-- mistgate-cla -->"
	statusContext = "cla"
	sigPath       = "signatures/cla.json"
	sigBranch     = "cla-signatures"
	// GitHub lists at most 250 commits of a pull request, so 250 means "maybe more": fail closed.
	maxCommits = 250
	botLogin   = "github-actions[bot]"
	// webFlowID is GitHub's own account, the committer of whatever is changed in the web interface. By id, not by login.
	webFlowID  = 19864447
	writeTries = 5
)

var shaRe = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

type config struct {
	repo      string          // owner/name
	server    string          // https://github.com, for the link to CLA.md
	allowlist map[string]bool // lower-case logins; exact names only
	emails    map[string]bool // lower-case emails signed outside GitHub
	emailBot  string          // pull request opener allowed to use emails
}

type user struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
	Type  string `json:"type"`
}

type repoRef struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
}

type pull struct {
	Number  int    `json:"number"`
	State   string `json:"state"`
	Commits int    `json:"commits"`
	User    user   `json:"user"` // who opened it
	Head    struct {
		SHA  string   `json:"sha"`
		Repo *repoRef `json:"repo"`
	} `json:"head"`
	Base struct {
		SHA  string  `json:"sha"`
		Repo repoRef `json:"repo"`
	} `json:"base"`
}

type commit struct {
	SHA       string `json:"sha"`
	Author    *user  `json:"author"`
	Committer *user  `json:"committer"`
	Commit    struct {
		Author struct {
			Email string `json:"email"`
		} `json:"author"`
		Committer struct {
			Email string `json:"email"`
		} `json:"committer"`
	} `json:"commit"`
}

func parseEmails(s string, warn func(string)) map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Split(s, ",") {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if strings.Count(e, "@") != 1 {
			warn("email entry without exactly one @ is ignored")
			continue
		}
		m[asciiLower(e)] = true
	}
	return m
}

type comment struct {
	ID        int64  `json:"id"`
	Body      string `json:"body"`
	User      user   `json:"user"`
	CreatedAt string `json:"created_at"`
}

// sigEntry and sigFile are the format of signatures/cla.json that contributor-assistant wrote; kept as it was.
type sigEntry struct {
	Name          string `json:"name"`
	ID            int64  `json:"id"`
	CommentID     int64  `json:"comment_id"`
	CreatedAt     string `json:"created_at"`
	RepoID        int64  `json:"repoId"`
	PullRequestNo int    `json:"pullRequestNo"`
}

type sigFile struct {
	SignedContributors []sigEntry `json:"signedContributors"`
}

type person struct {
	id    int64
	login string
	typ   string
}

// bots (and anything else that is not a person) cannot sign; they pass only through the allowlist.
func (p person) bot() bool { return p.typ != "User" || strings.HasSuffix(p.login, "[bot]") }

type checker struct {
	c   *client
	cfg config
	log func(format string, args ...any)
}

// parseAllowlist reads "a,b,c". Names are exact and case-insensitive (GitHub logins are). A trailing "*" is NOT supported:
// logins are first come, first served, so "name*" would let anyone register "name-evil" and skip the CLA. Such an entry is
// dropped, which fails closed.
func parseAllowlist(s string, warn func(string)) map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Split(s, ",") {
		e = strings.TrimSpace(e)
		switch {
		case e == "":
		case strings.Contains(e, "*"):
			warn("allowlist entry with a wildcard is ignored (names are matched exactly)")
		default:
			m[asciiLower(e)] = true
		}
	}
	return m
}

// asciiLower folds only A-Z. strings.ToLower would also fold U+212A (Kelvin sign) to "k".
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// isSignature: the whole comment is the sentence, give or take surrounding white space and one closing full stop.
func isSignature(body string) bool {
	s := strings.TrimSpace(body)
	s = strings.TrimSpace(strings.TrimSuffix(s, "."))
	return s == signPhrase
}

func isRecheck(body string) bool { return asciiLower(strings.TrimSpace(body)) == "recheck" }

// handle runs the check for one event. The event only says where to look; everything that decides is read from the API.
func (k *checker) handle(ctx context.Context, eventName string, raw []byte) error {
	switch eventName {
	case "issue_comment":
		var ev struct {
			Action     string `json:"action"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
			Issue struct {
				Number      int              `json:"number"`
				PullRequest *json.RawMessage `json:"pull_request"`
			} `json:"issue"`
			Comment struct {
				Body string `json:"body"`
			} `json:"comment"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil {
			return fmt.Errorf("reading the event: %w", err)
		}
		// Anything but a fresh sign or recheck comment on a pull request ends here, before any API call.
		if ev.Action != "created" || ev.Issue.PullRequest == nil || !(isSignature(ev.Comment.Body) || isRecheck(ev.Comment.Body)) {
			k.log("not a CLA comment: nothing to do")
			return nil
		}
		if ev.Repository.FullName != k.cfg.repo {
			return errors.New("the event is for another repository")
		}
		pr, err := k.getPull(ctx, ev.Issue.Number)
		if err != nil {
			return err
		}
		return k.process(ctx, pr)

	case "workflow_run":
		var ev struct {
			WorkflowRun struct {
				Event          string  `json:"event"`
				HeadSHA        string  `json:"head_sha"`
				HeadBranch     string  `json:"head_branch"`
				Repository     repoRef `json:"repository"`
				HeadRepository *struct {
					FullName string `json:"full_name"`
					Owner    struct {
						Login string `json:"login"`
					} `json:"owner"`
				} `json:"head_repository"`
			} `json:"workflow_run"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil {
			return fmt.Errorf("reading the event: %w", err)
		}
		wr := ev.WorkflowRun
		if wr.Event != "pull_request" || wr.HeadRepository == nil || wr.HeadBranch == "" || !shaRe.MatchString(wr.HeadSHA) {
			k.log("not a pull request run: nothing to do")
			return nil
		}
		if wr.Repository.FullName != k.cfg.repo {
			return errors.New("the event is for another repository")
		}
		// workflow_run.pull_requests is empty for a pull request from a fork, so the pull request is found by its head.
		head := url.QueryEscape(wr.HeadRepository.Owner.Login + ":" + wr.HeadBranch)
		var numbers []int
		err := pages(ctx, k.c, "/repos/"+k.cfg.repo+"/pulls?state=open&head="+head, func(p pull) bool {
			if p.Head.SHA == wr.HeadSHA && p.Head.Repo != nil && p.Head.Repo.FullName == wr.HeadRepository.FullName {
				numbers = append(numbers, p.Number)
			}
			return true
		})
		if err != nil {
			return err
		}
		if len(numbers) == 0 {
			k.log("no open pull request has this head: a stale run, nothing to do")
			return nil
		}
		var errs []error
		for _, n := range numbers {
			pr, err := k.getPull(ctx, n)
			if err == nil && pr.Head.SHA != wr.HeadSHA {
				k.log("pull request #%d has moved on: a stale run, nothing to do", n)
				continue
			}
			if err == nil {
				err = k.process(ctx, pr)
			}
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}
	return fmt.Errorf("unsupported event %q", oneLine(eventName, 40))
}

func (k *checker) getPull(ctx context.Context, n int) (pull, error) {
	var pr pull
	if err := k.c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", k.cfg.repo, n), nil, &pr); err != nil {
		return pr, err
	}
	if pr.Number != n || pr.Base.Repo.FullName != k.cfg.repo || !shaRe.MatchString(pr.Head.SHA) || pr.User.ID == 0 {
		return pr, fmt.Errorf("pull request #%d: unexpected answer", n)
	}
	return pr, nil
}

type verdict struct {
	ok   bool
	desc string // the status description
	body string // the comment, without the marker
}

func (k *checker) process(ctx context.Context, pr pull) error {
	if pr.State != "open" {
		k.log("pull request #%d is not open: nothing to do", pr.Number)
		return nil
	}
	link := fmt.Sprintf("%s/%s/blob/%s/CLA.md", k.cfg.server, k.cfg.repo, pr.Base.Repo.DefaultBranch)
	v, err := k.decide(ctx, pr, link)
	if err != nil || v == nil {
		return err
	}
	state := "failure"
	if v.ok {
		state = "success"
	}
	// The last look before the write: a run for another head must not be overwritten by a verdict about this one.
	if fresh, err := k.unchanged(ctx, pr); err != nil || !fresh {
		return err
	}
	err = k.c.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/statuses/%s", k.cfg.repo, pr.Head.SHA), map[string]string{
		"state": state, "context": statusContext, "description": v.desc, "target_url": link,
	}, nil)
	if err != nil {
		return err
	}
	k.log("pull request #%d: %s", pr.Number, state)
	return k.upsertComment(ctx, pr.Number, v)
}

// decide works out who has to sign and records the signatures that are ready. It returns nil for a stale run.
func (k *checker) decide(ctx context.Context, pr pull, link string) (*verdict, error) {
	if pr.Commits >= maxCommits {
		return &verdict{false, "250 or more commits: too many to check",
			"This pull request has 250 or more commits. GitHub lists at most 250 of them, so the check cannot see them all. " +
				"Please split the work into smaller pull requests."}, nil
	}
	var commits []commit
	if err := pages(ctx, k.c, fmt.Sprintf("/repos/%s/pulls/%d/commits", k.cfg.repo, pr.Number), func(c commit) bool {
		commits = append(commits, c)
		return true
	}); err != nil {
		return nil, err
	}
	// A push between the reads would leave the list of one head next to the status of another: the head has to be the
	// last commit listed, and the pull request has to be what it was before the list.
	if len(commits) == 0 || commits[len(commits)-1].SHA != pr.Head.SHA {
		k.log("pull request #%d: the commit list does not end at the head: a stale run, nothing to do", pr.Number)
		return nil, nil
	}
	if fresh, err := k.unchanged(ctx, pr); err != nil || !fresh {
		return nil, err
	}
	if len(commits) != pr.Commits {
		return nil, fmt.Errorf("pull request #%d: %d commits listed, %d expected", pr.Number, len(commits), pr.Commits)
	}

	var emails map[string]bool
	if k.cfg.emailBot != "" && asciiLower(pr.User.Login) == asciiLower(k.cfg.emailBot) {
		emails = k.cfg.emails
	}
	who := participants(commits, pr.User, emails)
	var need, bots []person
	for _, p := range who.people {
		switch {
		case k.cfg.allowlist[asciiLower(p.login)]:
		case p.bot():
			bots = append(bots, p)
		default:
			need = append(need, p)
		}
	}

	if len(need) > 0 {
		f, _, err := k.readSigs(ctx)
		if err != nil {
			return nil, err
		}
		need = withoutSigned(need, f)
	}
	if len(need) > 0 {
		comments, err := k.comments(ctx, pr.Number)
		if err != nil {
			return nil, err
		}
		var fresh []sigEntry
		var still []person
		for _, p := range need {
			if e, ok := findSignature(comments, p, pr); ok {
				fresh = append(fresh, e)
			} else {
				still = append(still, p)
			}
		}
		if len(fresh) > 0 {
			if err := k.record(ctx, pr.Number, fresh); err != nil {
				return nil, err
			}
		}
		need = still
	}

	if len(need) == 0 && len(bots) == 0 && len(who.authors) == 0 && len(who.committers) == 0 {
		return &verdict{true, "All contributors have signed the CLA",
			fmt.Sprintf("All contributors of this pull request have signed the [Contributor License Agreement](%s) or are on the allowlist. Thank you!", link)}, nil
	}
	return &verdict{false, "The CLA is not signed by every contributor", failureBody(link, need, bots, who)}, nil
}

// unchanged reads the pull request again and says whether head, base and commit count are still those of pr. A false
// answer means a stale run: the caller must publish nothing.
func (k *checker) unchanged(ctx context.Context, pr pull) (bool, error) {
	now, err := k.getPull(ctx, pr.Number)
	if err != nil {
		return false, err
	}
	if now.State != "open" || now.Head.SHA != pr.Head.SHA || now.Base.SHA != pr.Base.SHA || now.Commits != pr.Commits {
		k.log("pull request #%d changed while it was checked: a stale run, nothing to do", pr.Number)
		return false, nil
	}
	return true, nil
}

// who is everyone the CLA covers, and the commits nobody can sign for.
type who struct {
	people     []person
	authors    []string // short shas of commits whose author has no GitHub account (or is GitHub's web-flow)
	committers []string // short shas of commits whose committer has no GitHub account
}

// participants are the people the CLA covers: whoever opened the pull request, the author of every commit and the
// committer of every commit. Opening it counts because the author of a commit is only an email in the commit, and anyone
// can write somebody else's; this way posing as a person who signed requires signing oneself. A commit whose author is
// not a GitHub account (or is web-flow, which is never an author) or whose committer is not one fails the check: nobody
// can sign for it. Only GitHub's web-flow as committer is skipped (it commits what the web interface edits).
func participants(commits []commit, opener user, emails map[string]bool) who {
	var w who
	seen := map[int64]bool{}
	add := func(u user) {
		if !seen[u.ID] {
			seen[u.ID] = true
			w.people = append(w.people, person{u.ID, u.Login, u.Type})
		}
	}
	linked := func(u *user) bool { return u != nil && u.ID != 0 && u.Login != "" }
	add(opener)
	for _, c := range commits {
		if !linked(c.Author) {
			if !emails[asciiLower(c.Commit.Author.Email)] {
				w.authors = append(w.authors, short(c.SHA))
			}
		} else if c.Author.ID == webFlowID {
			w.authors = append(w.authors, short(c.SHA))
		} else {
			add(*c.Author)
		}
		switch {
		case !linked(c.Committer):
			if !emails[asciiLower(c.Commit.Committer.Email)] {
				w.committers = append(w.committers, short(c.SHA))
			}
		case c.Committer.ID != webFlowID:
			add(*c.Committer)
		}
	}
	return w
}

func (f sigFile) has(id int64) bool {
	for _, e := range f.SignedContributors {
		if e.ID == id {
			return true
		}
	}
	return false
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func withoutSigned(need []person, f sigFile) []person {
	var out []person
	for _, p := range need {
		if !f.has(p.id) {
			out = append(out, p)
		}
	}
	return out
}

// findSignature: the first comment written by p (matched by numeric id, never by name) that is exactly the sentence.
func findSignature(comments []comment, p person, pr pull) (sigEntry, bool) {
	for _, c := range comments {
		if c.User.ID == p.id && c.User.Type == "User" && isSignature(c.Body) {
			return sigEntry{c.User.Login, p.id, c.ID, c.CreatedAt, pr.Base.Repo.ID, pr.Number}, true
		}
	}
	return sigEntry{}, false
}

func (k *checker) comments(ctx context.Context, n int) ([]comment, error) {
	var all []comment
	err := pages(ctx, k.c, fmt.Sprintf("/repos/%s/issues/%d/comments", k.cfg.repo, n), func(c comment) bool {
		all = append(all, c)
		return true
	})
	return all, err
}

// readSigs returns the signatures and the blob sha the next write must quote. A missing file is an empty list.
func (k *checker) readSigs(ctx context.Context) (sigFile, string, error) {
	var f sigFile
	var r struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		SHA      string `json:"sha"`
	}
	err := k.c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/contents/%s?ref=%s", k.cfg.repo, sigPath, sigBranch), nil, &r)
	if isStatus(err, http.StatusNotFound) {
		return f, "", nil
	}
	if err != nil {
		return f, "", err
	}
	if r.Encoding != "base64" {
		return f, "", fmt.Errorf("%s: unexpected encoding %q", sigPath, oneLine(r.Encoding, 20))
	}
	data, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "").Replace(r.Content))
	if err != nil {
		return f, "", fmt.Errorf("%s: %w", sigPath, err)
	}
	// A file that does not parse is an error, never an empty list: the next write would erase every signature.
	if err := json.Unmarshal(data, &f); err != nil {
		return sigFile{}, "", fmt.Errorf("%s: %w", sigPath, err)
	}
	return f, r.SHA, nil
}

// record adds the entries to the file on the signatures branch. The write quotes the blob sha it read, so a concurrent
// write (another pull request) makes it fail with 409 or 422; then the file is read again and the entries are merged
// into the newer one. The branch is never force-pushed.
func (k *checker) record(ctx context.Context, n int, entries []sigEntry) error {
	for try := 0; try < writeTries; try++ {
		f, sha, err := k.readSigs(ctx)
		if err != nil {
			return err
		}
		var names []string
		for _, e := range entries {
			if !f.has(e.ID) {
				f.SignedContributors = append(f.SignedContributors, e)
				names = append(names, e.Name)
			}
		}
		if len(names) == 0 {
			return nil
		}
		data, err := json.MarshalIndent(f, "", "  ") // no trailing newline, as the file has always been
		if err != nil {
			return err
		}
		put := map[string]string{
			"message": fmt.Sprintf("CLA signed by %s on pull request #%d", strings.Join(names, ", "), n),
			"content": base64.StdEncoding.EncodeToString(data),
			"branch":  sigBranch,
		}
		if sha != "" {
			put["sha"] = sha
		}
		err = k.c.call(ctx, http.MethodPut, fmt.Sprintf("/repos/%s/contents/%s", k.cfg.repo, sigPath), put, nil)
		if err == nil {
			k.log("pull request #%d: recorded %d signature(s)", n, len(names))
			return nil
		}
		if !isStatus(err, http.StatusConflict, http.StatusUnprocessableEntity) {
			return err
		}
	}
	return fmt.Errorf("%s: the file kept changing under the write, gave up after %d tries", sigPath, writeTries)
}

// botComment is the bot's own comment: the marker alone is not enough, anyone can paste it.
func botComment(comments []comment) *comment {
	for i, c := range comments {
		if c.User.Login == botLogin && c.User.Type == "Bot" && strings.Contains(c.Body, marker) {
			return &comments[i]
		}
	}
	return nil
}

// upsertComment keeps one comment per pull request, found by its marker. When everyone has signed it is updated, not
// removed; with nothing to say and no comment yet, nothing is posted.
func (k *checker) upsertComment(ctx context.Context, n int, v *verdict) error {
	comments, err := k.comments(ctx, n)
	if err != nil {
		return err
	}
	body := marker + "\n" + v.body + "\n"
	if m := botComment(comments); m != nil {
		if m.Body == body {
			return nil
		}
		return k.c.call(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/issues/comments/%d", k.cfg.repo, m.ID), map[string]string{"body": body}, nil)
	}
	if v.ok {
		return nil
	}
	var created comment
	if err := k.c.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", k.cfg.repo, n), map[string]string{"body": body}, &created); err != nil {
		return err
	}
	// Two runs for one pull request can start together (a run for the push and one for a comment). The lower id stays.
	again, err := k.comments(ctx, n)
	if err != nil {
		return err
	}
	if m := botComment(again); m != nil && m.ID != created.ID {
		return k.c.call(ctx, http.MethodDelete, fmt.Sprintf("/repos/%s/issues/comments/%d", k.cfg.repo, created.ID), nil, nil)
	}
	return nil
}

func failureBody(link string, need, bots []person, w who) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Thank you for your pull request. Before it can be merged, everyone who opened it or wrote or committed its commits has to sign the [Contributor License Agreement](%s), once for all contributions.\n", link)
	if len(need) > 0 {
		b.WriteString("\nTo sign, reply to this pull request with exactly this sentence and nothing else:\n\n```\n" + signPhrase + "\n```\n\nStill to sign:\n\n")
		for _, p := range need {
			fmt.Fprintf(&b, "- `%s`\n", p.login)
		}
	}
	if len(bots) > 0 {
		b.WriteString("\nThese accounts are bots that are not on the allowlist. A bot cannot sign; a maintainer has to allow it:\n\n")
		for _, p := range bots {
			fmt.Fprintf(&b, "- `%s`\n", p.login)
		}
	}
	unlinked := func(shas []string, role, fix string) {
		if len(shas) == 0 {
			return
		}
		shown := shas
		if len(shown) > 10 {
			shown = shown[:10]
		}
		fmt.Fprintf(&b, "\n%d commit(s) (`%s`) have %s whose email is not linked to any GitHub account, so nobody can sign for them. %s and push again.\n",
			len(shas), strings.Join(shown, "`, `"), role, fix)
	}
	unlinked(w.authors, "an author", "Add the email to your GitHub account, or commit with an email that is linked")
	unlinked(w.committers, "a committer", "Add the committer email to your GitHub account, or set one that is linked (`git config user.email`, `git commit --amend --reset-author`)")
	b.WriteString("\nReply `recheck` to run the check again.")
	return b.String()
}
