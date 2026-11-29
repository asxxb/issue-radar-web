package main

import (
	"context"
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
	return fmt.Sprintf(`{"number":%d,"title":"Issue %d","html_url":"https://x/%d","comments":%d,"labels":[{"name":"good first issue"}]}`, n, n, n, comments)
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
