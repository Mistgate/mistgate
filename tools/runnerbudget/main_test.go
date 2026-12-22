package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBilling(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		label            string
		duration         time.Duration
		multiplier, want float64
		budget           string
	}{{"blacksmith-8vcpu-ubuntu-2404", time.Minute + time.Second, 1, 8, "blacksmith"}, {"blacksmith-4vcpu-ubuntu-2404", time.Minute, 1, 2, "blacksmith"}, {"avrea-ubuntu-24.04-8-vcpu-16gb", time.Minute + time.Second, 1.5, 3, "avrea"}, {"avrea-macos-26-8-vcpu", time.Minute, 1, 1, "avrea"}, {"blacksmith-6vcpu-macos-latest", time.Minute, 1, 20, "blacksmith_macos"}}
	for _, tt := range tests {
		budget, got, e := bill(job{ID: 1, Started: start, Completed: start.Add(tt.duration), Labels: []string{tt.label}}, tt.multiplier)
		if e != nil || got != tt.want || budget != tt.budget {
			t.Fatalf("%s: %s %v %v", tt.label, budget, got, e)
		}
	}
}
func TestNeverRanIsFree(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, j := range []job{{ID: 1, Labels: []string{"blacksmith-8vcpu-ubuntu-2404"}}, {ID: 2, Started: at, Completed: at, Labels: []string{"avrea-x"}}} {
		if _, n, e := bill(j, 1); e != nil || n != 0 {
			t.Fatal(j.ID, n, e)
		}
	}
}

// The listing window starts at the last check minus scanBack (GitHub lists at most 1000 runs), and the seen jobs that
// can no longer be listed are dropped, so the state stays small all month.
func TestWindowAndPruning(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var slices []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slices = append(slices, r.URL.Query().Get("created"))
		fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
	}))
	defer server.Close()
	a := &api{server.URL, "secret", server.Client()}
	s := reset(state{}, now)
	s.Checked["x/y"] = now.Add(-time.Hour)
	s.Jobs["x/y:1"] = now.Add(-200 * time.Hour)
	s.Jobs["x/y:2"] = now.Add(-2 * time.Hour)
	s.Jobs["a/b:3"] = now.Add(-200 * time.Hour)
	if e := a.scan("x/y", &s, now, 1); e != nil {
		t.Fatal(e)
	}
	from := now.Add(-time.Hour - scanBack)
	if want := from.Format(time.RFC3339) + ".." + from.Add(sliceLen).Format(time.RFC3339); slices[0] != want {
		t.Fatalf("first slice %q, want %q", slices[0], want)
	}
	if last := slices[len(slices)-1]; !strings.HasSuffix(last, ".."+now.Format(time.RFC3339)) {
		t.Fatalf("last slice %q does not end now", last)
	}
	if _, ok := s.Jobs["x/y:1"]; ok {
		t.Fatal("old job kept")
	}
	if _, ok := s.Jobs["x/y:2"]; !ok {
		t.Fatal("recent job dropped")
	}
	if _, ok := s.Jobs["a/b:3"]; !ok {
		t.Fatal("another repository's job dropped")
	}
	slices = nil
	first := reset(state{}, now) // never checked: from the day before the month, in slices
	if e := a.scan("x/y", &first, now, 1); e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(slices[0], "2026-11-30T00:00:00Z..") || len(slices) != 82 || first.Checked["x/y"] != now {
		t.Fatal(len(slices), slices[0], first.Checked)
	}
}

func TestStateAndChoice(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	s := reset(state{}, now)
	s.Minutes["avrea"] = 2700
	s.Jobs["x:1"] = now
	s.Checked["x"] = now
	b, _ := json.Marshal(s)
	var copy state
	if e := json.Unmarshal(b, &copy); e != nil {
		t.Fatal(e)
	}
	copy = reset(copy, now)
	if copy.Jobs["x:1"].IsZero() || copy.Minutes["avrea"] != 2700 || !copy.Checked["x"].Equal(now) {
		t.Fatal(copy)
	}
	labels := map[string]string{"race_avrea": "avrea-label", "race_blacksmith": "blacksmith-label", "race_github": "ubuntu-24.04"}
	got, e := choose("race", "unknown,avrea,blacksmith,github", copy.Minutes, map[string]float64{"avrea": 3000, "blacksmith": 3000}, .9, labels)
	if e != nil || got != "blacksmith-label" {
		t.Fatal(got, e)
	}
	if len(reset(copy, now.AddDate(0, 1, 0)).Jobs) != 0 {
		t.Fatal("month did not reset")
	}
	macos := map[string]string{"macos_avrea": "avrea-macos-26-8-vcpu", "macos_github": "macos-latest"}
	if got, e := choose("macos", "avrea,github", map[string]float64{"avrea": 2000}, map[string]float64{"avrea": 3000}, .9, macos); e != nil || got != "avrea-macos-26-8-vcpu" {
		t.Fatal(got, e)
	}
	if got, e := choose("macos", "avrea,github", map[string]float64{"avrea": 2700}, map[string]float64{"avrea": 3000}, .9, macos); e != nil || got != "macos-latest" {
		t.Fatal(got, e)
	}
	if _, e = choose("go", "avrea", nil, nil, .9, nil); e == nil {
		t.Fatal("go used avrea")
	}
}

// The macOS minutes of Blacksmith and its Linux minutes are two accounts: neither stops the other.
func TestMacosHasItsOwnBlacksmithLimit(t *testing.T) {
	labels := map[string]string{"macos_avrea": "avrea-mac", "macos_blacksmith": "blacksmith-mac", "macos_github": "macos-latest", "go_blacksmith": "blacksmith-linux", "go_github": "ubuntu-24.04"}
	limits := map[string]float64{"avrea": 3000, "blacksmith": 2500, "blacksmith_macos": 400}
	for _, tt := range []struct {
		job, order, want         string
		avrea, blacksmith, macos float64
	}{
		{"macos", "avrea,blacksmith,github", "avrea-mac", 0, 0, 0},
		{"macos", "avrea,blacksmith,github", "blacksmith-mac", 2912, 2274, 340}, // Linux is spent, macOS is not
		{"macos", "avrea,blacksmith,github", "macos-latest", 2912, 0, 360},
		{"go", "blacksmith,github", "blacksmith-linux", 2912, 2240, 1000}, // macOS is spent, Linux is not
		{"go", "blacksmith,github", "ubuntu-24.04", 0, 2250, 0},
	} {
		used := map[string]float64{"avrea": tt.avrea, "blacksmith": tt.blacksmith, "blacksmith_macos": tt.macos}
		if got, e := choose(tt.job, tt.order, used, limits, .9, labels); e != nil || got != tt.want {
			t.Errorf("%s with %v: %q %v, want %q", tt.job, used, got, e, tt.want)
		}
	}
}

func TestAPIIncrementalAndWrites(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	vars := map[string]string{}
	writes := 0
	jobCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing token")
		}
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/actions/runs"):
			if r.URL.Query().Get("status") != "completed" || r.URL.Query().Get("created") == "" {
				t.Error("missing filter")
			}
			lo, hi, _ := strings.Cut(r.URL.Query().Get("created"), "..")
			at := "2026-12-02T11:00:00Z" // when the runs below were created
			if r.URL.Query().Get("page") == "1" && lo <= at && at < hi {
				fmt.Fprint(w, `{"total_count":100,"workflow_runs":[`)
				for i := 0; i < 100; i++ {
					if i > 0 {
						fmt.Fprint(w, ",")
					}
					fmt.Fprintf(w, `{"id":%d,"updated_at":"2026-12-02T11:00:00Z"}`, i+1)
				}
				fmt.Fprint(w, `]}`)
			} else {
				fmt.Fprint(w, `{"workflow_runs":[]}`)
			}
		case strings.Contains(p, "/jobs"):
			jobCalls++
			parts := strings.Split(p, "/")
			fmt.Fprintf(w, `{"jobs":[{"id":%s,"started_at":"2026-12-02T10:00:00Z","completed_at":"2026-12-02T10:01:01Z","labels":["blacksmith-4vcpu-ubuntu-2404"]}]}`, parts[len(parts)-2])
		case strings.HasSuffix(p, "/actions/variables") && r.Method == "POST":
			var v map[string]string
			json.NewDecoder(r.Body).Decode(&v)
			vars[v["name"]] = v["value"]
			writes++
			w.WriteHeader(201)
		case strings.Contains(p, "/actions/variables/"):
			name := p[strings.LastIndex(p, "/")+1:]
			if r.Method == "GET" {
				if v, ok := vars[name]; ok {
					json.NewEncoder(w).Encode(map[string]string{"value": v})
				} else {
					http.NotFound(w, r)
				}
			} else {
				var v map[string]string
				json.NewDecoder(r.Body).Decode(&v)
				vars[name] = v["value"]
				writes++
				w.WriteHeader(204)
			}
		default:
			t.Errorf("unexpected %s %s", r.Method, p)
			http.Error(w, "unexpected", 500)
		}
	}))
	defer server.Close()
	a := &api{server.URL, "secret", server.Client()}
	s := reset(state{}, now)
	if e := a.scan("x/y", &s, now, 1); e != nil {
		t.Fatal(e)
	}
	if s.Minutes["blacksmith"] != 400 || jobCalls != 100 {
		t.Fatal(s.Minutes, jobCalls)
	}
	s.Checked["x/y"] = now.Add(-time.Hour)
	if e := a.scan("x/y", &s, now, 1); e != nil {
		t.Fatal(e)
	}
	if s.Minutes["blacksmith"] != 400 {
		t.Fatal("overlap double counted", s.Minutes)
	}
	if e := a.scan("x/y", &s, now.Add(time.Hour), 1); e != nil {
		t.Fatal(e)
	}
	if jobCalls != 200 {
		t.Fatal("rescanned old jobs")
	}
	if e := a.setVariable("x/y", "RUNNER_GO", "ubuntu-24.04"); e != nil {
		t.Fatal(e)
	}
	if e := a.setVariable("x/y", "RUNNER_GO", "ubuntu-24.04"); e != nil {
		t.Fatal(e)
	}
	if e := a.setVariable("x/y", "RUNNER_GO", "other"); e != nil {
		t.Fatal(e)
	}
	if writes != 2 {
		t.Fatal(writes)
	}
}
