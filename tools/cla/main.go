// Command cla is the CLA check of the repository (see CLA.md and .github/workflows/cla.yml). It runs from the default
// branch on a workflow_run (after cla-request, which a pull request triggers) or an issue_comment event, so nothing of
// a pull request is ever checked out or run and no pull_request_target is needed. It reads the event from
// GITHUB_EVENT_PATH only to learn where to look, then decides from the GitHub API:
//
//   - every commit author (and committer, see participants) of the pull request must have signed or be on the allowlist;
//   - a signature is a comment of exactly the sentence in CLA.md by one of them; it is recorded in signatures/cla.json on
//     the cla-signatures branch, keyed by the numeric GitHub id;
//   - the result is the commit status "cla" on the head commit and one comment of the bot, found by a hidden marker.
//
// Environment: GITHUB_TOKEN, GITHUB_REPOSITORY, GITHUB_EVENT_NAME, GITHUB_EVENT_PATH (all set by Actions), CLA_ALLOWLIST
// (comma-separated logins), CLA_EMAILS (comma-separated emails signed outside GitHub), CLA_EMAIL_BOT (the one opener
// whose pull requests may use those emails: anyone can write an email into a commit), and optionally GITHUB_API_URL and
// GITHUB_SERVER_URL.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func main() {
	if err := runMain(); err != nil {
		fmt.Fprintln(os.Stderr, "cla: "+redact(err.Error(), os.Getenv("GITHUB_TOKEN")))
		os.Exit(1)
	}
}

func runMain() error {
	token, repo := os.Getenv("GITHUB_TOKEN"), os.Getenv("GITHUB_REPOSITORY")
	if token == "" || !repoRe.MatchString(repo) {
		return fmt.Errorf("GITHUB_TOKEN and GITHUB_REPOSITORY (owner/name) are required")
	}
	f, err := os.Open(os.Getenv("GITHUB_EVENT_PATH"))
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return err
	}
	logf := func(format string, args ...any) { fmt.Printf("cla: "+format+"\n", args...) }
	k := &checker{
		c: newClient(envOr("GITHUB_API_URL", "https://api.github.com"), token),
		cfg: config{
			repo:      repo,
			server:    strings.TrimRight(envOr("GITHUB_SERVER_URL", "https://github.com"), "/"),
			allowlist: parseAllowlist(os.Getenv("CLA_ALLOWLIST"), func(m string) { logf("%s", m) }),
			emails:    parseEmails(os.Getenv("CLA_EMAILS"), func(m string) { logf("%s", m) }),
			emailBot:  strings.TrimSpace(os.Getenv("CLA_EMAIL_BOT")),
		},
		log: logf,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return k.handle(ctx, os.Getenv("GITHUB_EVENT_NAME"), raw)
}

// redact keeps the token out of the log even if some answer echoed it, and the text on one line (no workflow command).
func redact(msg, token string) string {
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "***")
	}
	return oneLine(msg, 2000)
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
