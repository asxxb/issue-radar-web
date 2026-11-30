package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeStarterGitHub struct {
	base       string
	items      []string
	stars      map[string]int
	repoHits   map[string]int
	queries    []string
	searchHits int
}

func (f *fakeStarterGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/search/issues":
		f.searchHits++
		f.queries = append(f.queries, r.URL.Query().Get("q"))
		fmt.Fprintf(w, `{"items":[%s]}`, strings.Join(f.items, ","))
	case strings.HasPrefix(r.URL.Path, "/repos/") && strings.HasSuffix(r.URL.Path, "/timeline"):
		fmt.Fprint(w, `[]`)
	case strings.HasPrefix(r.URL.Path, "/repos/") && strings.HasSuffix(r.URL.Path, "/comments"):
		fmt.Fprint(w, `[]`)
	case strings.HasPrefix(r.URL.Path, "/repos/") && strings.HasSuffix(r.URL.Path, "/issues"):
		w.Header().Set("ETag", `"w1"`)
		fmt.Fprint(w, `[`+issue(10, 0)+`]`)
	case strings.HasPrefix(r.URL.Path, "/repos/"):
		repo := strings.TrimPrefix(r.URL.Path, "/repos/")
		f.repoHits[repo]++
		stars, ok := f.stars[repo]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"stargazers_count":%d}`, stars)
	default:
		http.NotFound(w, r)
	}
}

func searchItemJSON(base, repo string, num int, title string, createdAt time.Time, isPR bool) string {
	pr := ""
	if isPR {
		pr = `,"pull_request":{}`
	}
	return fmt.Sprintf(`{"number":%d,"title":%q,"html_url":"https://github.com/%s/issues/%d","comments":0,"created_at":%q,"labels":[{"name":"good first issue"}],"repository_url":"%s/repos/%s"%s}`,
		num, title, repo, num, createdAt.UTC().Format(time.RFC3339), base, repo, pr)
}

func TestStarterScanAndDedupe(t *testing.T) {
	now := time.Now()
	f := &fakeStarterGitHub{
		stars: map[string]int{
			"big/fifty":   50000,
			"edge/tenk":   10000,
			"below/9999":  9999,
			"small/two":   200,
			"other/seen":  50000,
			"pr/repo":     50000,
			"retry/repo":  12345,
			"watch/combo": 230000,
		},
		repoHits: map[string]int{},
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	f.base = srv.URL

	s, err := openStore(filepath.Join(t.TempDir(), "starter.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Pre-populate one issue already in seen.
	if err := s.InsertStarterIssue("other/seen", Issue{Number: 1, Title: "Already", HTMLURL: "https://x", CreatedAt: now}, stateSent); err != nil {
		t.Fatal(err)
	}

	n := &fakeNotify{}
	w := &Watcher{
		GH:     &GitHub{Base: srv.URL, Token: "t", HTTP: srv.Client()},
		Store:  s,
		Notify: n,
	}

	// First scan: silent baseline (0 alerts), records 50k and 10k only, skips 9999/200/PR.
	f.items = []string{
		searchItemJSON(f.base, "big/fifty", 1, "Base50k", now.Add(-1*time.Hour), false),
		searchItemJSON(f.base, "edge/tenk", 1, "Base10k", now.Add(-1*time.Hour), false),
		searchItemJSON(f.base, "below/9999", 1, "Below9999", now.Add(-1*time.Hour), false),
		searchItemJSON(f.base, "small/two", 1, "Small200", now.Add(-1*time.Hour), false),
		searchItemJSON(f.base, "pr/repo", 1, "SomePR", now.Add(-1*time.Hour), true),
		searchItemJSON(f.base, "other/seen", 1, "Already", now.Add(-1*time.Hour), false),
	}
	if err := w.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(n.sent) != 0 {
		t.Fatalf("first scan should baseline silently, sent=%v", n.sent)
	}
	if len(f.queries) != 1 || !strings.Contains(f.queries[0], "updated:>=") || strings.Contains(f.queries[0], "created:>=") {
		t.Fatalf("unexpected search query: %v", f.queries)
	}
	if ok, _ := s.SeenExists("below/9999", 1); ok {
		t.Fatalf("below-threshold repo should not be recorded in seen")
	}
	if ok, _ := s.SeenExists("pr/repo", 1); ok {
		t.Fatalf("PR should not be recorded in seen")
	}
	if ok, _ := s.SeenExists("big/fifty", 1); !ok {
		t.Fatalf("qualifying baseline issue should be recorded in seen")
	}

	hitsAfterFirst := map[string]int{}
	for k, v := range f.repoHits {
		hitsAfterFirst[k] = v
	}

	// Second scan: new 50k and 10k issues alert (exactly 2); 9999/200/PR/already-seen send none.
	f.items = append(f.items,
		searchItemJSON(f.base, "big/fifty", 2, "New50k", now.Add(-10*time.Minute), false),
		searchItemJSON(f.base, "edge/tenk", 2, "New10k", now.Add(-5*time.Minute), false),
		searchItemJSON(f.base, "below/9999", 2, "Below9999New", now.Add(-5*time.Minute), false),
	)
	if err := w.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(n.sent) != 2 {
		t.Fatalf("expected 2 alerts, got %d: %v", len(n.sent), n.sent)
	}
	if !strings.HasPrefix(n.sent[0], "★ big/fifty #2") || !strings.Contains(n.sent[0], "Stars: 50k") {
		t.Fatalf("unexpected first alert: %s", n.sent[0])
	}
	if !strings.HasPrefix(n.sent[1], "★ edge/tenk #2") || !strings.Contains(n.sent[1], "Stars: 10k") {
		t.Fatalf("unexpected second alert: %s", n.sent[1])
	}
	// Cached stars: /repos should NOT be hit again for repos already looked up.
	if f.repoHits["big/fifty"] != hitsAfterFirst["big/fifty"] || f.repoHits["edge/tenk"] != hitsAfterFirst["edge/tenk"] {
		t.Fatalf("expected cached stars without extra /repos hits: before=%v after=%v", hitsAfterFirst, f.repoHits)
	}

	// Third scan: no repeat alerts.
	if err := w.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(n.sent) != 2 {
		t.Fatalf("expected no repeat alerts on third scan, got %v", n.sent)
	}

	// Failed notify leaves issue unrecorded; next scan retries and delivers with 12.3k format.
	n.fail = true
	f.items = []string{searchItemJSON(f.base, "retry/repo", 7, "RetryIssue", now.Add(-2*time.Minute), false)}
	if err := w.Scan(context.Background()); err == nil {
		t.Fatal("expected error when notify fails")
	}
	if ok, _ := s.SeenExists("retry/repo", 7); ok {
		t.Fatalf("failed notify must not insert issue into seen")
	}
	n.fail = false
	if err := w.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(n.sent) != 3 || !strings.HasPrefix(n.sent[2], "★ retry/repo #7") || !strings.Contains(n.sent[2], "Stars: 12.3k") {
		t.Fatalf("expected retried alert with 12.3k stars, got %v", n.sent)
	}

	// Watcher polling the same repo/issue does not re-alert what scanner already recorded.
	if err := s.Save("retry/repo", "good first issue", srv.URL+"/repos/retry/repo/issues", `"w0"`, []Issue{}, true); err != nil {
		t.Fatal(err)
	}
	// Even if GitHub returns issue #7 on a later poll, it is already in seen as stateSent.
	if err := s.Save("retry/repo", "good first issue", srv.URL+"/repos/retry/repo/issues", `"w1"`, []Issue{{Number: 7, Title: "RetryIssue", HTMLURL: "https://x", CreatedAt: now}}, false); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(n.sent) != 3 {
		t.Fatalf("watcher must not re-alert scanner-recorded issue, got %v", n.sent)
	}
}

func TestStarterPage(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "starter_web.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Ensure no GitHub calls happen when loading /starter.
	ghCalls := 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ghCalls++
		http.NotFound(w, r)
	}))
	defer gh.Close()

	h := webHandler(&Watcher{GH: &GitHub{Base: gh.URL, HTTP: gh.Client()}, Store: s})
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Empty state, CSP matching /inbox, Cache-Control: no-store.
	res := get("/starter")
	inbox := get("/inbox")
	if res.Code != http.StatusOK {
		t.Fatalf("/starter status=%d", res.Code)
	}
	if res.Header().Get("Content-Security-Policy") != inbox.Header().Get("Content-Security-Policy") {
		t.Fatalf("CSP mismatch: starter=%q inbox=%q", res.Header().Get("Content-Security-Policy"), inbox.Header().Get("Content-Security-Policy"))
	}
	if res.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control no-store, got %q", res.Header().Get("Cache-Control"))
	}
	if !strings.Contains(res.Body.String(), "No good first issues from repos with 10k+ stars in the last 2 days.") {
		t.Fatalf("expected empty state message: %s", res.Body.String())
	}

	// Clamping of ?days= parameter.
	if b := get("/starter?days=0").Body.String(); !strings.Contains(b, "last 1 days") {
		t.Fatalf("expected days=0 clamped to 1: %s", b)
	}
	if b := get("/starter?days=99").Body.String(); !strings.Contains(b, "last 14 days") {
		t.Fatalf("expected days=99 clamped to 14: %s", b)
	}
	if b := get("/starter?days=abc").Body.String(); !strings.Contains(b, "last 2 days") {
		t.Fatalf("expected invalid days defaulted to 2: %s", b)
	}

	// Seed a qualifying 230k-star issue and a <10k issue.
	now := time.Now()
	if err := s.PutStars("facebook/react", 230000); err != nil {
		t.Fatal(err)
	}
	if err := s.PutStars("small/repo", 9999); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertStarterIssue("facebook/react", Issue{
		Number:    42,
		Title:     "Fix pixel grid",
		HTMLURL:   "https://github.com/facebook/react/issues/42",
		CreatedAt: now.Add(-3 * time.Hour),
		Labels: []struct {
			Name string `json:"name"`
		}{{Name: "good first issue"}},
	}, stateSent); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertStarterIssue("small/repo", Issue{
		Number:    7,
		Title:     "Hidden small repo",
		HTMLURL:   "https://github.com/small/repo/issues/7",
		CreatedAt: now.Add(-1 * time.Hour),
	}, stateSent); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMark("facebook/react", 42, "saved"); err != nil {
		t.Fatal(err)
	}

	body := get("/starter").Body.String()
	for _, want := range []string{
		`<a href="/starter">Starter</a>`,
		`Fix pixel grid`,
		`facebook/react · 230k ★ · #42`,
		`/issue?repo=facebook%2freact&n=42`,
		`created 3 h ago`,
		`data-s="saved" class="on"`,
		`<form method="post" action="/repos/add">`,
		`<input type="hidden" name="name" value="facebook/react">`,
		`<input type="hidden" name="label" value="good first issue">`,
		`<input type="hidden" name="priority" value="on">`,
		`+ Add to watch (priority)`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in /starter: %s", want, body)
		}
	}
	if strings.Contains(body, "Hidden small repo") {
		t.Fatalf("did not expect <10k repo issue on /starter")
	}
	if ghCalls != 0 {
		t.Fatalf("expected 0 GitHub calls on /starter load, got %d", ghCalls)
	}
}
