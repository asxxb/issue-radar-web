package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWebPages(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/labels"):
			fmt.Fprint(rw, `[{"name":"Good first issue"}]`)
		case strings.HasSuffix(r.URL.Path, "/comments"), strings.HasSuffix(r.URL.Path, "/timeline"):
			fmt.Fprint(rw, `[]`)
		default:
			fmt.Fprint(rw, `{"number":1,"title":"T","body":"<script>alert(1)</script>","state":"open","html_url":"https://github.com/o/r/issues/1"}`)
		}
	}))
	defer gh.Close()
	s, err := openStore(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := webHandler(&Watcher{GH: &GitHub{Base: gh.URL, HTTP: gh.Client()}, Store: s})
	do := func(method, path, site string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Sec-Fetch-Site", site)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	add := url.Values{"name": {"https://github.com/o/r"}, "labels": {"good first issue"}}
	if c := do("POST", "/repos/add", "cross-site", add).Code; c != 403 {
		t.Fatalf("cross-site post: %d", c)
	}
	if c := do("POST", "/repos/add", "same-origin", add).Code; c != 303 {
		t.Fatalf("add: %d", c)
	}
	if l, _ := s.Repos(); len(l) != 1 || l[0].Name != "o/r" || l[0].Labels[0] != "Good first issue" {
		t.Fatalf("repos: %+v", l)
	}
	bad := url.Values{"name": {"o/r"}, "labels": {"nope"}}
	if c := do("POST", "/repos/add", "same-origin", bad).Code; c != 400 {
		t.Fatalf("unknown label: %d", c)
	}
	body := do("GET", "/issue?repo=o/r&n=1", "", nil).Body.String()
	if strings.Contains(body, "<script>alert") || !strings.Contains(body, "No claim") {
		t.Fatal("issue page wrong or unescaped")
	}
	if c := do("GET", "/issue?repo=../x&n=1", "", nil).Code; c != 400 {
		t.Fatalf("bad repo: %d", c)
	}
	if err := s.Save("o/r", "Good first issue", "u/repos/o/r/x", "e", []Issue{{Number: 1}}, true); err != nil {
		t.Fatal(err)
	}
	do("POST", "/repos/remove", "same-origin", url.Values{"name": {"o/r"}})
	if done, _ := s.Baselined("o/r", "Good first issue"); done || s.ETag("u/repos/o/r/x") != "" {
		t.Fatal("remove left state behind")
	}
}

func TestInboxCutoffSortRepoFilterAndEmptyState(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if err := s.PutRepo(Repo{Name: "alpha/one", Labels: []string{"bug"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRepo(Repo{Name: "beta/two", Labels: []string{"bug"}}); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	insertRow := func(repo string, num int, title, state string, foundAt, createdAt time.Time) {
		t.Helper()
		_, err := s.db.Exec(`INSERT INTO seen (repo, number, title, url, labels, comments, state, found_at, created_at)
VALUES (?,?,?,?,?,?,?,?,?)`,
			repo, num, title, fmt.Sprintf("https://github.com/%s/issues/%d", repo, num),
			"bug", 2, state, foundAt.Unix(), createdAt.Unix())
		if err != nil {
			t.Fatal(err)
		}
	}

	// Recent issues (<48h) with inverted created vs found order:
	// #10 created 1h ago, found 20m ago
	// #11 created 5h ago, found 1m ago
	// #12 baseline created 2h ago, found 30m ago
	// Old issues (>48h) that were found recently (must be hidden even in all=1, but kept in DB):
	// #13 sent created 49h ago, found 1m ago
	// #14 baseline created 72h ago, found 1m ago
	insertRow("alpha/one", 10, "CreatedNewest", stateSent, now.Add(-20*time.Minute), now.Add(-1*time.Hour))
	insertRow("beta/two", 11, "FoundNewest", stateSent, now.Add(-1*time.Minute), now.Add(-5*time.Hour))
	insertRow("alpha/one", 12, "BaselineRecent", stateBaseline, now.Add(-30*time.Minute), now.Add(-2*time.Hour))
	insertRow("alpha/one", 13, "OldSent", stateSent, now.Add(-1*time.Minute), now.Add(-49*time.Hour))
	insertRow("beta/two", 14, "OldBaseline", stateBaseline, now.Add(-1*time.Minute), now.Add(-72*time.Hour))

	h := webHandler(&Watcher{GH: &GitHub{Base: "https://api.github.com"}, Store: s})
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// 1. Default Inbox: latest created first, excludes baseline & >48h, shows age and security headers.
	res := get("/")
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d", res.Code)
	}
	if !strings.Contains(res.Header().Get("Content-Security-Policy"), "connect-src 'self'") || res.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: %v", res.Header())
	}
	body := res.Body.String()
	if !strings.Contains(body, `<div id="list">`) || !strings.Contains(body, `fetch(location.href,{cache:"no-store"})`) || !strings.Contains(body, `visibilitychange`) {
		t.Fatalf("expected auto-refresh list wrapper and script: %s", body)
	}
	if !strings.Contains(body, "CreatedNewest") || !strings.Contains(body, "FoundNewest") {
		t.Fatalf("missing recent issues in default inbox: %s", body)
	}
	if strings.Contains(body, "BaselineRecent") || strings.Contains(body, "OldSent") || strings.Contains(body, "OldBaseline") {
		t.Fatalf("unexpected baseline or >48h issue in default inbox: %s", body)
	}
	if strings.Index(body, "CreatedNewest") > strings.Index(body, "FoundNewest") {
		t.Fatalf("expected CreatedNewest before FoundNewest by default")
	}
	if !strings.Contains(body, "created 5 h ago") || !strings.Contains(body, "created 1 h ago") {
		t.Fatalf("expected created age in inbox, got: %s", body)
	}

	// 2. Show everything (all=1): includes recent baseline, still excludes >48h issues.
	bodyAll := get("/?all=1").Body.String()
	if !strings.Contains(bodyAll, "BaselineRecent") || !strings.Contains(bodyAll, "CreatedNewest") || !strings.Contains(bodyAll, "FoundNewest") {
		t.Fatalf("expected recent baseline and sent issues in all=1")
	}
	if strings.Contains(bodyAll, "OldSent") || strings.Contains(bodyAll, "OldBaseline") {
		t.Fatalf("expected >48h issues excluded from all=1 as well")
	}
	// Verify older issues were NOT deleted from DB.
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM seen`).Scan(&total); err != nil || total != 5 {
		t.Fatalf("expected all 5 rows kept in DB, got %d (err=%v)", total, err)
	}

	// 3. Sort by Latest found.
	bodyFound := get("/?sort=found").Body.String()
	if strings.Index(bodyFound, "FoundNewest") > strings.Index(bodyFound, "CreatedNewest") {
		t.Fatalf("expected FoundNewest before CreatedNewest when sort=found")
	}
	if !strings.Contains(bodyFound, `<option value="found" selected>`) {
		t.Fatalf("expected found option selected in form")
	}

	// 4. Repository filter + GET form preserves all=1 & URL choices.
	bodyRepo := get("/?all=1&sort=found&repo=alpha/one").Body.String()
	if !strings.Contains(bodyRepo, "CreatedNewest") || !strings.Contains(bodyRepo, "BaselineRecent") || strings.Contains(bodyRepo, "FoundNewest") {
		t.Fatalf("repo filter alpha/one failed: %s", bodyRepo)
	}
	if !strings.Contains(bodyRepo, `<form class="filters" method="get" action="/">`) ||
		!strings.Contains(bodyRepo, `<input type="hidden" name="all" value="1">`) ||
		!strings.Contains(bodyRepo, `<option value="alpha/one" selected>`) {
		t.Fatalf("expected plain GET form preserving choices: %s", bodyRepo)
	}

	// 5. Empty state message and HTML escaping.
	bodyEmpty := get("/?repo=%3Cscript%3Ealert(1)%3C/script%3E").Body.String()
	if strings.Contains(bodyEmpty, "<script>alert") || !strings.Contains(bodyEmpty, "created in the last 48 hours") {
		t.Fatalf("empty state or escaping failed: %s", bodyEmpty)
	}
}

func TestInboxCutoffBeforeLimit(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "limit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now()
	oldCreated := now.Add(-72 * time.Hour).Unix()
	recentCreated := now.Add(-2 * time.Hour).Unix()
	for i := 1; i <= 210; i++ {
		if _, err := s.db.Exec(`INSERT INTO seen (repo, number, title, url, labels, comments, state, found_at, created_at)
VALUES ('o/r', ?, 'Old', 'https://x', 'bug', 0, 'sent', ?, ?)`, i, now.Unix(), oldCreated); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO seen (repo, number, title, url, labels, comments, state, found_at, created_at)
VALUES ('o/r', 999, 'RecentWinner', 'https://x/999', 'bug', 0, 'sent', ?, ?)`, now.Add(-time.Hour).Unix(), recentCreated); err != nil {
		t.Fatal(err)
	}

	rows, err := s.List(ListOptions{All: true, Sort: "found"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Number != 999 || rows[0].Title != "RecentWinner" {
		t.Fatalf("expected only RecentWinner (48h filter before LIMIT 200), got %+v", rows)
	}
}

func TestRepoPresetLabelsAndEdit(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/labels") {
			fmt.Fprint(rw, `[{"name":"Help Wanted :octocat:"},{"name":"bug"},{"name":"Good first issue"}]`)
			return
		}
		http.NotFound(rw, r)
	}))
	defer gh.Close()

	s, err := openStore(filepath.Join(t.TempDir(), "presets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	h := webHandler(&Watcher{GH: &GitHub{Base: gh.URL, HTTP: gh.Client()}, Store: s})
	do := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// 1. Default /repos shows preset checkboxes (good first issue pre-checked) and optional text input.
	body := do("GET", "/repos", nil).Body.String()
	for _, want := range []string{`value="good first issue" checked`, `value="help wanted"`, `value="bug"`, `name="labels"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in /repos: %s", want, body)
		}
	}

	// 2. Submit preset checkboxes + custom label via POST /repos/add; GitHub spelling is preserved.
	// Also verifies that selecting preset "help wanted" matches "Help Wanted :octocat:".
	addRes := do("POST", "/repos/add", url.Values{
		"name":     {"https://github.com/o/r"},
		"label":    {"good first issue", "bug", "help wanted"},
		"priority": {"on"},
	})
	if addRes.Code != http.StatusSeeOther {
		t.Fatalf("add via presets+custom status=%d body=%s", addRes.Code, addRes.Body.String())
	}
	repos, err := s.Repos()
	if err != nil || len(repos) != 1 || !repos[0].Priority ||
		strings.Join(repos[0].Labels, ",") != "Good first issue,bug,Help Wanted :octocat:" {
		t.Fatalf("unexpected repos saved: %+v (err=%v)", repos, err)
	}

	// 3. Edit mode (/repos?name=o/r) pre-checks matching presets and puts non-preset labels in custom input.
	editBody := do("GET", "/repos?name=o/r", nil).Body.String()
	if !strings.Contains(editBody, `value="good first issue" checked`) ||
		!strings.Contains(editBody, `value="bug" checked`) ||
		strings.Contains(editBody, `value="help wanted" checked`) ||
		!strings.Contains(editBody, `value="Help Wanted :octocat:"`) ||
		!strings.Contains(editBody, `name="priority" checked`) {
		t.Fatalf("expected saved presets, custom label, and priority pre-filled: %s", editBody)
	}
}

func TestDiscoverPage(t *testing.T) {
	pushed := time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	gh := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search/repositories" {
			if r.URL.Query().Get("q") != "stars:>=10000" || r.URL.Query().Get("per_page") != "30" {
				t.Fatalf("unexpected query: %s", r.URL.RawQuery)
			}
			fmt.Fprintf(rw, `{"items":[{"full_name":"facebook/react","description":"<script>UI</script>","stargazers_count":230000,"language":"JavaScript","open_issues_count":900,"pushed_at":%q}]}`, pushed)
			return
		}
		http.NotFound(rw, r)
	}))
	defer gh.Close()

	s, err := openStore(filepath.Join(t.TempDir(), "discover.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	h := webHandler(&Watcher{GH: &GitHub{Base: gh.URL, HTTP: gh.Client()}, Store: s})
	r := httptest.NewRequest("GET", "/discover", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, "<script>UI</script>") ||
		!strings.Contains(body, `<a href="/discover">Discover</a>`) ||
		!strings.Contains(body, `facebook/react`) ||
		!strings.Contains(body, `230000`) ||
		!strings.Contains(body, `JavaScript · 900 open issues · pushed 3 h ago`) ||
		!strings.Contains(body, `<form class="actions" method="post" action="/repos/add">`) ||
		!strings.Contains(body, `<input type="hidden" name="label" value="good first issue">`) ||
		!strings.Contains(body, `+ Add to watch`) {
		t.Fatalf("unexpected discover body: %s", body)
	}
}
