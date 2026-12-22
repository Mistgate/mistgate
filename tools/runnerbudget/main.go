package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type state struct {
	Month   string               `json:"month"`
	Minutes map[string]float64   `json:"minutes"`
	Jobs    map[string]time.Time `json:"jobs"` // job key -> completion, kept only while its run can be listed again
	Checked map[string]time.Time `json:"checked"`
}
type job struct {
	ID        int64     `json:"id"`
	Started   time.Time `json:"started_at"`
	Completed time.Time `json:"completed_at"`
	Labels    []string  `json:"labels"`
	Runner    string    `json:"runner_name"`
}
type run struct {
	ID      int64     `json:"id"`
	Updated time.Time `json:"updated_at"`
}
type api struct {
	base, token string
	client      *http.Client
}
type apiError struct {
	status int
	path   string
}

func (e *apiError) Error() string { return fmt.Sprintf("API %s: HTTP %d", e.path, e.status) }
func (a *api) call(method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		b, e := json.Marshal(input)
		if e != nil {
			return e
		}
		body = bytes.NewReader(b)
	}
	req, e := http.NewRequest(method, a.base+path, body)
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "mistgate-runner-budget")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, e := a.client.Do(req)
	if e != nil {
		return fmt.Errorf("API request failed: %w", e)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return &apiError{res.StatusCode, strings.Split(path, "?")[0]}
	}
	if output != nil {
		if e = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(output); e != nil {
			return fmt.Errorf("decode API response: %w", e)
		}
	}
	return nil
}
func (a *api) variable(repo, name string) (string, error) {
	var v struct {
		Value string `json:"value"`
	}
	e := a.call("GET", "/repos/"+repo+"/actions/variables/"+name, nil, &v)
	var ae *apiError
	if errors.As(e, &ae) && ae.status == 404 {
		return "", nil
	}
	return v.Value, e
}
func (a *api) setVariable(repo, name, value string) error {
	var current struct {
		Value string `json:"value"`
	}
	e := a.call("GET", "/repos/"+repo+"/actions/variables/"+name, nil, &current)
	var ae *apiError
	missing := errors.As(e, &ae) && ae.status == 404
	if e != nil && !missing {
		return e
	}
	if !missing && current.Value == value {
		return nil
	}
	path := "/repos/" + repo + "/actions/variables"
	if missing {
		return a.call("POST", path, map[string]string{"name": name, "value": value}, nil)
	}
	return a.call("PATCH", path+"/"+name, map[string]string{"name": name, "value": value}, nil)
}
func reset(s state, now time.Time) state {
	m := now.UTC().Format("2006-01")
	if s.Month != m {
		return state{m, map[string]float64{}, map[string]time.Time{}, map[string]time.Time{}}
	}
	if s.Minutes == nil {
		s.Minutes = map[string]float64{}
	}
	if s.Jobs == nil {
		s.Jobs = map[string]time.Time{}
	}
	if s.Checked == nil {
		s.Checked = map[string]time.Time{}
	}
	return s
}

// routed are the jobs whose runner is chosen here, each written to every configured repository as RUNNER_<JOB>:
// race and go in Mistgate/mistgate, macos (service-macos) in Mistgate/mistgate-client.
var routed = []string{"race", "go", "macos"}

// scanBack is how far before the last check runs are listed again: a run can wait and be re-run for up to two days.
const scanBack = 48 * time.Hour

// macosBudget is the account of Blacksmith's macOS minutes. They cost twenty times a Linux minute, so they have a limit of
// their own: a few macOS jobs cannot use up what the Linux checks have, and a spent Linux limit does not stop macOS.
const macosBudget = "blacksmith_macos"

var cpuRE = regexp.MustCompile(`blacksmith-(\d+)vcpu`)

func bill(j job, avrea float64) (string, float64, error) {
	names := append(append([]string{}, j.Labels...), j.Runner)
	provider := ""
	cpus, macos := 0, false
	for _, n := range names {
		n = strings.ToLower(n)
		if strings.HasPrefix(n, "avrea-") {
			provider = "avrea"
		}
		if strings.HasPrefix(n, "blacksmith-") {
			provider = "blacksmith"
			macos = macos || strings.Contains(n, "macos")
			if m := cpuRE.FindStringSubmatch(n); m != nil {
				cpus, _ = strconv.Atoi(m[1])
			}
		}
	}
	if j.Started.IsZero() || j.Completed.IsZero() || !j.Completed.After(j.Started) {
		return provider, 0, nil // never ran (skipped, or cancelled while queued): nothing billed
	}
	minutes := math.Ceil(j.Completed.Sub(j.Started).Minutes())
	switch provider {
	case "avrea":
		return provider, minutes * avrea, nil
	case "blacksmith":
		if cpus <= 0 {
			return "", 0, fmt.Errorf("job %d: blacksmith vCPU count unavailable", j.ID)
		}
		if macos {
			return macosBudget, minutes * 20, nil // Blacksmith bills a macOS minute as 20 Linux 2-vCPU minutes
		}
		return provider, minutes * float64(cpus) / 2, nil
	}
	return "", 0, nil
}

var labelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

func choose(jobName, order string, used, limits map[string]float64, threshold float64, labels map[string]string) (string, error) {
	for _, p := range strings.Split(order, ",") {
		p = strings.TrimSpace(strings.ToLower(p))
		if p != "github" && p != "avrea" && p != "blacksmith" {
			fmt.Fprintf(os.Stderr, "unknown provider %q in %s order; skipped\n", p, jobName)
			continue
		}
		if jobName == "go" && p == "avrea" {
			fmt.Fprintln(os.Stderr, "avrea is not supported for go; skipped")
			continue
		}
		budget := p
		if jobName == "macos" && p == "blacksmith" {
			budget = macosBudget
		}
		if p != "github" && used[budget] >= limits[budget]*threshold {
			continue
		}
		label := labels[jobName+"_"+p]
		if !labelRE.MatchString(label) {
			return "", fmt.Errorf("invalid label for %s/%s", jobName, p)
		}
		return label, nil
	}
	return "", fmt.Errorf("no eligible runner for %s", jobName)
}
func (a *api) scan(repo string, s *state, now time.Time, avrea float64) error {
	// Runs are listed by creation time and GitHub returns at most 1000 of them, so the window is short: from the last
	// check minus the longest a run can wait and be re-run, but not before the day before the month, so a run that
	// crosses the UTC month boundary is still counted.
	start := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	from := start.AddDate(0, 0, -1)
	if c := s.Checked[repo].Add(-scanBack); c.After(from) {
		from = c
	}
	for k, t := range s.Jobs { // a job this old belongs to a run the window no longer lists
		if strings.HasPrefix(k, repo+":") && t.Before(from.Add(-scanBack)) {
			delete(s.Jobs, k)
		}
	}
	// The window is listed in slices of a few hours: a long one (the first check of a month, or after an outage) would
	// pass GitHub's 1000-run cap and could never be checked off.
	for lo := from; lo.Before(now); lo = lo.Add(sliceLen) {
		hi := lo.Add(sliceLen)
		if hi.After(now) {
			hi = now
		}
		if e := a.scanSlice(repo, s, lo, hi, start, now, avrea); e != nil {
			return e
		}
	}
	s.Checked[repo] = now
	return nil
}

// sliceLen is the span of creation times listed at once; a slice must hold fewer than 1000 runs.
const sliceLen = 6 * time.Hour

func (a *api) scanSlice(repo string, s *state, lo, hi, start, now time.Time, avrea float64) error {
	path := "/repos/" + repo + "/actions/runs?status=completed&created=" + url.QueryEscape(lo.Format(time.RFC3339)+".."+hi.Format(time.RFC3339))
	for page := 1; page <= 10; page++ {
		var result struct {
			Total int   `json:"total_count"`
			Runs  []run `json:"workflow_runs"`
		}
		if e := a.call("GET", fmt.Sprintf("%s&per_page=100&page=%d", path, page), nil, &result); e != nil {
			return e
		}
		if result.Total > 1000 {
			return fmt.Errorf("%s has over 1000 runs between %s and %s; shorten sliceLen", repo, lo.Format(time.RFC3339), hi.Format(time.RFC3339))
		}
		for _, r := range result.Runs {
			if r.Updated.Before(s.Checked[repo].Add(-5 * time.Minute)) {
				continue
			}
			for jp := 1; jp <= 100; jp++ {
				var result struct {
					Jobs []job `json:"jobs"`
				}
				if e := a.call("GET", fmt.Sprintf("/repos/%s/actions/runs/%d/jobs?filter=all&per_page=100&page=%d", repo, r.ID, jp), nil, &result); e != nil {
					return e
				}
				for _, j := range result.Jobs {
					key := repo + ":" + strconv.FormatInt(j.ID, 10)
					if _, seen := s.Jobs[key]; seen || j.Completed.Before(start) || j.Completed.After(now) {
						continue
					}
					p, n, e := bill(j, avrea)
					if e != nil {
						return e
					}
					if p != "" {
						s.Minutes[p] += n
						s.Jobs[key] = j.Completed
					}
				}
				if len(result.Jobs) < 100 {
					break
				}
				if jp == 100 {
					return fmt.Errorf("too many job pages")
				}
			}
		}
		if len(result.Runs) < 100 {
			return nil
		}
	}
	return fmt.Errorf("too many run pages")
}
func main() {
	if e := execute(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func execute() error {
	token := os.Getenv("RUNNER_BUDGET_TOKEN")
	if token == "" {
		return fmt.Errorf("RUNNER_BUDGET_TOKEN is missing")
	}
	repo := os.Getenv("GITHUB_REPOSITORY")
	if repo == "" {
		return fmt.Errorf("GITHUB_REPOSITORY is missing")
	}
	apiURL := os.Getenv("GITHUB_API_URL")
	if apiURL == "" {
		apiURL = "https://api.github.com"
	}
	a := &api{strings.TrimRight(apiURL, "/"), token, &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	get := func(name, def string) (string, error) {
		v, e := a.variable(repo, name)
		if v == "" {
			v = def
		}
		return v, e
	}
	number := func(name, def string) (float64, error) {
		v, e := get(name, def)
		if e != nil {
			return 0, e
		}
		n, e := strconv.ParseFloat(v, 64)
		if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
			return 0, fmt.Errorf("invalid %s", name)
		}
		return n, nil
	}
	limits := map[string]float64{}
	// both accounts of Blacksmith are one plan of 3000 minutes a month
	for p, def := range map[string]string{"avrea": "3000", "blacksmith": "2500", macosBudget: "400"} {
		n, e := number("RUNNER_LIMIT_"+strings.ToUpper(p), def)
		if e != nil {
			return e
		}
		limits[p] = n
	}
	threshold, e := number("RUNNER_THRESHOLD", "0.9")
	if e != nil {
		return e
	}
	if threshold > 1 {
		return fmt.Errorf("RUNNER_THRESHOLD must be at most 1")
	}
	multiplier, e := number("RUNNER_MULTIPLIER_AVREA", "1")
	if e != nil {
		return e
	}
	reposText, e := get("RUNNER_BUDGET_REPOS", "Mistgate/mistgate,Mistgate/mistgate-client")
	if e != nil {
		return e
	}
	repos := strings.Split(reposText, ",")
	repoRE := regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	for i := range repos {
		repos[i] = strings.TrimSpace(repos[i])
		if !repoRE.MatchString(repos[i]) {
			return fmt.Errorf("invalid repository")
		}
	}
	raw, e := a.variable(repo, "RUNNER_BUDGET_STATE")
	if e != nil {
		return e
	}
	var s state
	if raw != "" {
		if e = json.Unmarshal([]byte(raw), &s); e != nil {
			return fmt.Errorf("invalid runner budget state: %w", e)
		}
	}
	now := time.Now().UTC()
	s = reset(s, now)
	for _, r := range repos {
		if e = a.scan(r, &s, now, multiplier); e != nil {
			return e
		}
	}
	labels := map[string]string{"race_avrea": "avrea-ubuntu-24.04-8-vcpu-16gb", "race_blacksmith": "blacksmith-8vcpu-ubuntu-2404", "race_github": "ubuntu-24.04", "go_blacksmith": "blacksmith-4vcpu-ubuntu-2404", "go_github": "ubuntu-24.04",
		// the client's macOS job (Apple Silicon)
		"macos_avrea": "avrea-macos-26-8-vcpu", "macos_blacksmith": "blacksmith-6vcpu-macos-latest", "macos_github": "macos-latest"}
	for k, v := range labels {
		labels[k], e = get("RUNNER_LABEL_"+strings.ToUpper(k), v)
		if e != nil {
			return e
		}
	}
	chosen := map[string]string{}
	for _, j := range routed {
		def := "avrea,blacksmith,github"
		if j == "go" {
			def = "blacksmith,github"
		}
		order, err := get("RUNNER_ORDER_"+strings.ToUpper(j), def)
		if err != nil {
			return err
		}
		chosen[j], e = choose(j, order, s.Minutes, limits, threshold, labels)
		if e != nil {
			return e
		}
	}
	// Persist state before routing: a partial write is safe to retry without double billing.
	data, e := json.Marshal(s)
	if e != nil {
		return e
	}
	if len(data) > 48000 {
		return fmt.Errorf("runner budget state exceeds repository variable size limit")
	}
	if e = a.setVariable(repo, "RUNNER_BUDGET_STATE", string(data)); e != nil {
		return e
	}
	for _, r := range repos {
		for _, j := range routed {
			if e = a.setVariable(r, "RUNNER_"+strings.ToUpper(j), chosen[j]); e != nil {
				return e
			}
		}
	}
	summary := fmt.Sprintf("Runner budget %s UTC: Avrea %.0f/%.0f, Blacksmith %.0f/%.0f and macOS %.0f/%.0f minutes; race %s; go %s; macos %s\n", s.Month, s.Minutes["avrea"], limits["avrea"], s.Minutes["blacksmith"], limits["blacksmith"], s.Minutes[macosBudget], limits[macosBudget], chosen["race"], chosen["go"], chosen["macos"])
	fmt.Print(summary)
	if p := os.Getenv("GITHUB_STEP_SUMMARY"); p != "" {
		f, e := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		defer f.Close()
		if _, e = f.WriteString(summary); e != nil {
			return e
		}
	}
	return nil
}
