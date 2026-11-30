package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeNotify struct {
	sent []string
	fail bool
}

func (f *fakeNotify) Send(_ context.Context, title, msg, _ string) error {
	if f.fail {
		return errors.New("down")
	}
	f.sent = append(f.sent, title+"\n"+msg)
	return nil
}

// fakeGitHub serves a two-page issue list plus comments and timeline.
type fakeGitHub struct {
	url            string
	page1, page2   string
	comments, line string
	version        int
	notModified    int
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/comments"):
		fmt.Fprint(w, f.comments)
	case strings.HasSuffix(r.URL.Path, "/timeline"):
		fmt.Fprint(w, f.line)
	case r.URL.Query().Get("page") == "2":
		fmt.Fprint(w, f.page2)
	default:
		tag := fmt.Sprintf(`"v%d"`, f.version)
		if r.Header.Get("If-None-Match") == tag {
			f.notModified++
			w.WriteHeader(304)
			return
		}
		w.Header().Set("ETag", tag)
		if f.page2 != "" {
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=2>; rel="next"`, f.url, r.URL.Path))
		}
		fmt.Fprint(w, f.page1)
	}
}

func issue(n, comments int) string {
	return issueAt(n, comments, time.Now().Add(-time.Hour))
}

func issueAt(n, comments int, createdAt time.Time) string {
	return fmt.Sprintf(`{"number":%d,"title":"Issue %d","html_url":"https://x/%d","comments":%d,"created_at":%q,"labels":[{"name":"good first issue"}]}`,
		n, n, n, comments, createdAt.UTC().Format(time.RFC3339))
}

func setup(t *testing.T, f *fakeGitHub, db string) (*Watcher, *fakeNotify) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	s, err := openStore(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	n := &fakeNotify{}
	return &Watcher{GH: &GitHub{Base: srv.URL, Token: "t", HTTP: srv.Client()}, Store: s, Notify: n}, n
}

func cycle(t *testing.T, w *Watcher) {
	t.Helper()
	if err := w.Poll(context.Background(), "o/r", "good first issue"); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestBaselineAlertOnceAcrossRestart(t *testing.T) {
	db := filepath.Join(t.TempDir(), "r.db")
	f := &fakeGitHub{page1: "[" + issue(1, 0) + "]", page2: "[" + issue(2, 0) + "]", line: "[]"}
	w, n := setup(t, f, db)
	cycle(t, w)
	cycle(t, w)
	if len(n.sent) != 0 || f.notModified != 1 {
		t.Fatalf("baseline: sent=%v 304s=%d", n.sent, f.notModified)
	}
	// A new issue and a pull request appear.
	f.version, f.page1 = 1, "["+issue(3, 0)+`,{"number":4,"pull_request":{}},`+issue(1, 0)+"]"
	cycle(t, w)
	cycle(t, w)
	if len(n.sent) != 1 || !strings.HasPrefix(n.sent[0], "o/r #3") {
		t.Fatalf("want one alert for #3, got %v", n.sent)
	}
	w.Store.Close()
	w2, n2 := setup(t, f, db) // restart; new URL means no ETag shortcut
	cycle(t, w2)
	if len(n2.sent) != 0 {
		// The fake server's address changed, so the list is re-read in full.
		t.Fatalf("repeated after restart: %v", n2.sent)
	}
}

func TestRetryFailedAlertAndWarnings(t *testing.T) {
	f := &fakeGitHub{page1: "[]", line: "[]", comments: "[]"}
	w, n := setup(t, f, filepath.Join(t.TempDir(), "r.db"))
	cycle(t, w)
	f.version, f.page1 = 1, "["+issue(5, 1)+"]"
	f.comments = `[{"body":"Hi, can I work on this?"}]`
	f.line = `[{"event":"cross-referenced","source":{"issue":{"state":"open","pull_request":{}}}}]`
	n.fail = true
	if err := w.Poll(context.Background(), "o/r", "good first issue"); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(context.Background()); err == nil {
		t.Fatal("expected send error")
	}
	n.fail = false
	cycle(t, w)
	if len(n.sent) != 1 || !strings.Contains(n.sent[0], "claimed") || !strings.Contains(n.sent[0], "pull request") {
		t.Fatalf("got %v", n.sent)
	}
}

func TestRateLimitStopsRequests(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(403)
	}))
	defer srv.Close()
	g := &GitHub{Base: srv.URL, HTTP: srv.Client()}
	var rl *RateLimitError
	for i := 0; i < 3; i++ {
		if _, err := g.get(context.Background(), srv.URL+"/x", ""); !errors.As(err, &rl) {
			t.Fatal(err)
		}
	}
	if hits != 1 || time.Until(rl.Until) < 100*time.Second {
		t.Fatalf("hits=%d until=%v", hits, rl.Until)
	}
	if _, err := g.get(context.Background(), "https://evil.example/x", ""); err == nil {
		t.Fatal("token would leak")
	}
}

func TestClaimPhrases(t *testing.T) {
	for _, s := range []string{"Can I work on this?", "I'd like to take this one", "Please assign this to me", "I am working on it", "/assign"} {
		if !claimPhrase.MatchString(s) {
			t.Errorf("missed %q", s)
		}
	}
	for _, s := range []string{"I can reproduce this on Android", "see https://x.dev/take-two"} {
		if claimPhrase.MatchString(s) {
			t.Errorf("false match %q", s)
		}
	}
}

func TestMigrateOldDatabaseAndNoRepeatAlerts(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "old.db")
	rawDB, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	oldFound := time.Now().Add(-72 * time.Hour).Unix()
	_, err = rawDB.Exec(`
CREATE TABLE seen (
  repo TEXT NOT NULL, number INTEGER NOT NULL, title TEXT, url TEXT, labels TEXT,
  comments INTEGER, state TEXT NOT NULL, found_at INTEGER NOT NULL,
  PRIMARY KEY (repo, number));
CREATE TABLE baseline (repo TEXT NOT NULL, label TEXT NOT NULL, PRIMARY KEY (repo, label));
CREATE TABLE etags (url TEXT PRIMARY KEY, etag TEXT NOT NULL);
CREATE TABLE repos (name TEXT PRIMARY KEY COLLATE NOCASE, priority INTEGER NOT NULL, labels TEXT NOT NULL);
INSERT INTO repos (name, priority, labels) VALUES ('o/r', 0, 'good first issue');
INSERT INTO baseline (repo, label) VALUES ('o/r', 'good first issue');
INSERT INTO seen (repo, number, title, url, labels, comments, state, found_at)
  VALUES ('o/r', 1, 'Issue 1', 'https://x/1', 'good first issue', 0, 'baseline', ?);
INSERT INTO seen (repo, number, title, url, labels, comments, state, found_at)
  VALUES ('o/r', 2, 'Issue 2', 'https://x/2', 'good first issue', 0, 'sent', ?);
`, oldFound, oldFound)
	if err != nil {
		t.Fatal(err)
	}

	c1 := time.Now().Add(-10 * time.Hour).Truncate(time.Second)
	c2 := time.Now().Add(-5 * time.Hour).Truncate(time.Second)
	c3 := time.Now().Add(-1 * time.Hour).Truncate(time.Second)

	f := &fakeGitHub{
		version: 1,
		page1:   "[" + issueAt(1, 0, c1) + "," + issueAt(2, 0, c2) + "," + issueAt(3, 0, c3) + "]",
		line:    "[]",
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	f.url = srv.URL

	gh := &GitHub{Base: srv.URL, Token: "t", HTTP: srv.Client()}
	listURL := gh.listURL("o/r", "good first issue")
	if _, err := rawDB.Exec(`INSERT INTO etags (url, etag) VALUES (?, '"v1"')`, listURL); err != nil {
		t.Fatal(err)
	}
	rawDB.Close()

	s, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	hasCol, err := hasColumn(s.db, "seen", "created_at")
	if err != nil || !hasCol {
		t.Fatalf("expected created_at column after migration, has=%v err=%v", hasCol, err)
	}
	if et := s.ETag(listURL); et != "" {
		t.Fatalf("expected ETags cleared on migration, got %q", et)
	}
	if done, err := s.Baselined("o/r", "good first issue"); err != nil || !done {
		t.Fatalf("expected baseline preserved, done=%v err=%v", done, err)
	}

	n := &fakeNotify{}
	w := &Watcher{GH: gh, Store: s, Notify: n}
	cycle(t, w)

	// Only #3 is genuinely new; #1 (baseline) and #2 (sent) must not repeat alerts.
	if len(n.sent) != 1 || !strings.HasPrefix(n.sent[0], "o/r #3") {
		t.Fatalf("expected single alert for #3 only, got %v", n.sent)
	}
	if f.notModified != 0 {
		t.Fatalf("expected fresh fetch after ETag clear, got 304s=%d", f.notModified)
	}

	// Verify states remained unchanged and created_at was backfilled.
	checkRow := func(num int, wantState string, wantCreated int64) {
		t.Helper()
		var st string
		var ca int64
		if err := s.db.QueryRow(`SELECT state, created_at FROM seen WHERE repo='o/r' AND number=?`, num).Scan(&st, &ca); err != nil {
			t.Fatal(err)
		}
		if st != wantState || ca != wantCreated {
			t.Fatalf("issue #%d: got state=%q created_at=%d, want state=%q created_at=%d", num, st, ca, wantState, wantCreated)
		}
	}
	checkRow(1, stateBaseline, c1.Unix())
	checkRow(2, stateSent, c2.Unix())
	checkRow(3, stateSent, c3.Unix())

	// Reopening after migration must NOT clear ETags a second time.
	s.Close()
	s2, err := openStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if et := s2.ETag(listURL); et != `"v1"` {
		t.Fatalf("expected ETag preserved on subsequent open, got %q", et)
	}
	n2 := &fakeNotify{}
	w2 := &Watcher{GH: gh, Store: s2, Notify: n2}
	cycle(t, w2)
	if f.notModified != 1 || len(n2.sent) != 0 {
		t.Fatalf("expected 304 and no repeat alerts after reopen, 304s=%d sent=%v", f.notModified, n2.sent)
	}
}

func TestWatchAllIssuesWithoutLabels(t *testing.T) {
	var seenQuery string
	now := time.Now().UTC().Format(time.RFC3339)
	version := 0
	page1 := fmt.Sprintf(`[{"number":1,"title":"Unlabeled","html_url":"https://x/1","comments":0,"created_at":%q,"labels":[]}]`, now)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/timeline"):
			fmt.Fprint(w, `[]`)
		default:
			seenQuery = r.URL.RawQuery
			w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, version))
			fmt.Fprint(w, page1)
		}
	}))
	defer srv.Close()

	s, err := openStore(filepath.Join(t.TempDir(), "all.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutRepo(Repo{Name: "o/r", Priority: true}); err != nil {
		t.Fatal(err)
	}

	n := &fakeNotify{}
	w := &Watcher{GH: &GitHub{Base: srv.URL, Token: "t", HTTP: srv.Client()}, Store: s, Notify: n}
	w.pollRepo(context.Background(), "o/r")
	if strings.Contains(seenQuery, "labels=") {
		t.Fatalf("expected no labels query param when watching all issues, got %q", seenQuery)
	}
	if len(n.sent) != 0 {
		t.Fatalf("expected silent baseline, got %v", n.sent)
	}

	// New unlabeled issue arrives and triggers one alert with "Labels: none".
	version = 1
	page1 = fmt.Sprintf(`[{"number":2,"title":"Brand new unlabeled","html_url":"https://x/2","comments":0,"created_at":%q,"labels":[]}]`, now)
	w.pollRepo(context.Background(), "o/r")
	if len(n.sent) != 1 || !strings.Contains(n.sent[0], "o/r #2") || !strings.Contains(n.sent[0], "Labels: none") {
		t.Fatalf("expected alert for unlabeled #2, got %v", n.sent)
	}
}
