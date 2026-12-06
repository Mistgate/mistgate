package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeGH is a small GitHub: pull requests with commits and comments, the signatures file with blob shas, statuses.
type fakeGH struct {
	t  *testing.T
	mu sync.Mutex

	pulls    map[int]*fpull
	commits  map[int][]commit
	comments map[int][]comment
	nextID   int64

	sig     string // the content of signatures/cla.json; "" means absent
	sigRev  int
	puts    int
	putCode int // answer every PUT with this status instead (0: normal)
	// conflicts: answer the next PUTs with 409 after another pull request wrote its own signature
	conflicts    int
	conflictWith sigEntry // what that other pull request wrote; the zero value means somebody with id 999

	statuses     []status
	reqs         []string
	beforePost   func() // runs before a comment is created
	afterCommits func() // runs when the commits are listed
	onComments   func() // runs once, when the comments are first listed
}

type fpull struct {
	pull
	owner, branch string
}

type status struct{ SHA, State, Description, TargetURL, Context string }

const token = "tok-secret-1"

func sha(i int) string { return fmt.Sprintf("%040x", i) }

func newFake(t *testing.T) *fakeGH {
	return &fakeGH{t: t, pulls: map[int]*fpull{}, commits: map[int][]commit{}, comments: map[int][]comment{}, nextID: 1000}
}

func person1(login string, id int64) *user { return &user{Login: login, ID: id, Type: "User"} }

// addPR adds an open pull request from a fork whose head is the last commit.
func (f *fakeGH) addPR(n int, commits ...commit) *fpull {
	p := &fpull{owner: "fork", branch: "feature"}
	p.Number, p.State, p.Commits = n, "open", len(commits)
	p.Head.SHA = commits[len(commits)-1].SHA
	p.Base.SHA = "base0"
	p.User = *alice // the opener; the author of the first commit when it is a person
	if a := commits[0].Author; a != nil && a.ID != 0 && a.ID != webFlowID {
		p.User = *a
	}
	p.Head.Repo = &repoRef{ID: 5, FullName: "fork/r"}
	p.Base.Repo = repoRef{ID: 42, FullName: "o/r", DefaultBranch: "main"}
	f.pulls[n], f.commits[n] = p, commits
	return p
}

func (f *fakeGH) addComment(n int, u user, body string) int64 {
	f.nextID++
	f.comments[n] = append(f.comments[n], comment{ID: f.nextID, Body: body, User: u, CreatedAt: "2026-12-01T10:00:00Z"})
	return f.nextID
}

var botUser = user{Login: botLogin, ID: 41898282, Type: "Bot"}

func (f *fakeGH) setSigs(entries ...sigEntry) {
	b, _ := json.MarshalIndent(sigFile{entries}, "", "  ")
	f.sig = string(b)
	f.sigRev++
}

func (f *fakeGH) sigs() sigFile {
	var s sigFile
	if f.sig != "" {
		if err := json.Unmarshal([]byte(f.sig), &s); err != nil {
			f.t.Fatalf("signature file is not JSON: %v", err)
		}
	}
	return s
}

func (f *fakeGH) count(prefix string) int {
	n := 0
	for _, r := range f.reqs {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

var (
	rePull     = regexp.MustCompile(`^/pulls/(\d+)$`)
	reCommits  = regexp.MustCompile(`^/pulls/(\d+)/commits$`)
	reComments = regexp.MustCompile(`^/issues/(\d+)/comments$`)
	reComment  = regexp.MustCompile(`^/issues/comments/(\d+)$`)
	reStatus   = regexp.MustCompile(`^/statuses/([0-9a-f]+)$`)
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func pageOf[T any](r *http.Request, all []T) []T {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	if page < 1 || per < 1 {
		return nil
	}
	lo, hi := (page-1)*per, page*per
	if lo > len(all) {
		lo = len(all)
	}
	if hi > len(all) {
		hi = len(all)
	}
	return all[lo:hi]
}

func (f *fakeGH) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, r.Method+" "+r.URL.RequestURI())
	if r.Header.Get("Authorization") != "Bearer "+token {
		writeJSON(w, 401, map[string]string{"message": "Bad credentials"})
		return
	}
	p, ok := strings.CutPrefix(r.URL.Path, "/repos/o/r")
	if !ok {
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
		return
	}
	var m []string
	switch {
	case r.Method == "GET" && p == "/pulls":
		var out []pull
		for _, fp := range f.pulls {
			if fp.State == "open" && r.URL.Query().Get("head") == fp.owner+":"+fp.branch {
				out = append(out, fp.pull)
			}
		}
		writeJSON(w, 200, pageOf(r, out))
	case r.Method == "GET" && match(rePull, p, &m):
		n, _ := strconv.Atoi(m[1])
		if fp := f.pulls[n]; fp != nil {
			writeJSON(w, 200, fp.pull)
			return
		}
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
	case r.Method == "GET" && match(reCommits, p, &m):
		n, _ := strconv.Atoi(m[1])
		all := f.commits[n]
		if len(all) > 250 {
			all = all[:250] // GitHub's own limit
		}
		if f.afterCommits != nil {
			f.afterCommits()
		}
		writeJSON(w, 200, pageOf(r, all))
	case r.Method == "GET" && match(reComments, p, &m):
		n, _ := strconv.Atoi(m[1])
		if f.onComments != nil {
			h := f.onComments
			f.onComments = nil
			h()
		}
		writeJSON(w, 200, pageOf(r, f.comments[n]))
	case r.Method == "POST" && match(reComments, p, &m):
		n, _ := strconv.Atoi(m[1])
		if f.beforePost != nil {
			f.beforePost()
		}
		var in struct{ Body string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		id := f.addComment(n, botUser, in.Body)
		writeJSON(w, 201, comment{ID: id, Body: in.Body, User: botUser})
	case r.Method == "PATCH" && match(reComment, p, &m):
		id, _ := strconv.ParseInt(m[1], 10, 64)
		var in struct{ Body string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		for n := range f.comments {
			for i := range f.comments[n] {
				if f.comments[n][i].ID == id {
					f.comments[n][i].Body = in.Body
				}
			}
		}
		writeJSON(w, 200, map[string]int64{"id": id})
	case r.Method == "DELETE" && match(reComment, p, &m):
		id, _ := strconv.ParseInt(m[1], 10, 64)
		for n := range f.comments {
			var keep []comment
			for _, c := range f.comments[n] {
				if c.ID != id {
					keep = append(keep, c)
				}
			}
			f.comments[n] = keep
		}
		w.WriteHeader(204)
	case r.Method == "GET" && p == "/contents/"+sigPath:
		if r.URL.Query().Get("ref") != sigBranch || f.sig == "" {
			writeJSON(w, 404, map[string]string{"message": "Not Found"})
			return
		}
		enc := base64.StdEncoding.EncodeToString([]byte(f.sig))
		for i := 60; i < len(enc); i += 61 { // GitHub wraps the content
			enc = enc[:i] + "\n" + enc[i:]
		}
		writeJSON(w, 200, map[string]string{"content": enc, "encoding": "base64", "sha": fmt.Sprintf("blob%d", f.sigRev)})
	case r.Method == "PUT" && p == "/contents/"+sigPath:
		f.puts++
		var in struct{ Message, Content, SHA, Branch string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if f.putCode != 0 {
			writeJSON(w, f.putCode, map[string]string{"message": "nope"})
			return
		}
		if f.conflicts > 0 { // somebody else got in first
			f.conflicts--
			s := f.sigs()
			e := f.conflictWith
			if e.ID == 0 {
				e = sigEntry{Name: "other", ID: 999, CommentID: 1, CreatedAt: "x", RepoID: 42, PullRequestNo: 3}
			}
			s.SignedContributors = append(s.SignedContributors, e)
			b, _ := json.MarshalIndent(s, "", "  ")
			f.sig = string(b)
			f.sigRev++
		}
		if in.Branch != sigBranch {
			f.t.Errorf("PUT to branch %q", in.Branch)
		}
		want := ""
		if f.sig != "" {
			want = fmt.Sprintf("blob%d", f.sigRev)
		}
		if in.SHA != want {
			writeJSON(w, 409, map[string]string{"message": "sha does not match"})
			return
		}
		b, _ := base64.StdEncoding.DecodeString(in.Content)
		f.sig = string(b)
		f.sigRev++
		writeJSON(w, 200, map[string]string{})
	case r.Method == "POST" && match(reStatus, p, &m):
		var s status
		_ = json.NewDecoder(r.Body).Decode(&struct {
			State       *string `json:"state"`
			Context     *string `json:"context"`
			Description *string `json:"description"`
			TargetURL   *string `json:"target_url"`
		}{&s.State, &s.Context, &s.Description, &s.TargetURL})
		s.SHA = m[1]
		f.statuses = append(f.statuses, s)
		writeJSON(w, 201, map[string]string{})
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		writeJSON(w, 404, map[string]string{"message": "Not Found"})
	}
}

func match(re *regexp.Regexp, p string, m *[]string) bool {
	*m = re.FindStringSubmatch(p)
	return *m != nil
}

func newChecker(t *testing.T, f *fakeGH, allowlist string) *checker {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &checker{
		c:   newClient(srv.URL, token),
		cfg: config{repo: "o/r", server: "https://github.com", allowlist: parseAllowlist(allowlist, func(string) {})},
		log: t.Logf,
	}
}

func commentEvent(t *testing.T, action string, n int, isPR bool, body string) []byte {
	issue := map[string]any{"number": n}
	if isPR {
		issue["pull_request"] = map[string]string{"url": "x"}
	}
	b, err := json.Marshal(map[string]any{
		"action": action, "repository": map[string]string{"full_name": "o/r"},
		"issue": issue, "comment": map[string]any{"body": body},
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func runEvent(t *testing.T, headSHA, owner, branch string, pullRequests []int) []byte {
	b, err := json.Marshal(map[string]any{"workflow_run": map[string]any{
		"event": "pull_request", "head_sha": headSHA, "head_branch": branch,
		"repository":      map[string]string{"full_name": "o/r"},
		"head_repository": map[string]any{"full_name": owner + "/r", "owner": map[string]string{"login": owner}},
		"pull_requests":   pullRequests,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (k *checker) do(t *testing.T, name string, ev []byte) error {
	t.Helper()
	return k.handle(context.Background(), name, ev)
}
