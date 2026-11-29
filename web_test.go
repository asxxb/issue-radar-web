package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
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
