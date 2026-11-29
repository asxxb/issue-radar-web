package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicFoundationsP1(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "p1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	h := webHandler(&Watcher{GH: &GitHub{Base: "https://api.github.com"}, Store: s})
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// All public routes render with public CSP (includes font-src 'self') and no private nav links.
	publicRoutes := map[string]string{
		"/":         jpCopy["site"],
		"/log":      jpCopy["sec_log"],
		"/works":    jpCopy["sec_works"],
		"/about":    jpCopy["sec_about"],
		"/ashiato":  jpCopy["sec_ashiato"],
		"/terminal": jpCopy["sec_terminal"],
	}
	for path, want := range publicRoutes {
		res := get(path)
		if res.Code != http.StatusOK {
			t.Fatalf("GET %s: status=%d", path, res.Code)
		}
		csp := res.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "font-src 'self'") {
			t.Fatalf("GET %s: expected font-src 'self' in CSP, got %q", path, csp)
		}
		if res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s: expected Cache-Control no-store, got %q", path, res.Header().Get("Cache-Control"))
		}
		body := res.Body.String()
		if !strings.Contains(body, want) || !strings.Contains(body, "/static/poster.css") {
			t.Fatalf("GET %s: missing %q or stylesheet ref: %s", path, want, body)
		}
		for _, link := range []string{`href="/inbox"`, `href="/repos"`, `href="/discover"`, `href="/mine"`} {
			if !strings.Contains(body, link) {
				t.Fatalf("GET %s: missing header link %s", path, link)
			}
		}
	}

	// Custom 404 page on unknown public route.
	nf := get("/does-not-exist")
	if nf.Code != http.StatusNotFound || !strings.Contains(nf.Body.String(), jpCopy["not_found"]) {
		t.Fatalf("expected custom 404 with %q, got code=%d body=%s", jpCopy["not_found"], nf.Code, nf.Body.String())
	}
	if !strings.Contains(nf.Header().Get("Content-Security-Policy"), "font-src 'self'") {
		t.Fatalf("404 missing public CSP: %q", nf.Header().Get("Content-Security-Policy"))
	}

	// Private routes keep existing directives while adding style-src 'self' and font-src 'self'.
	for _, priv := range []string{"/inbox", "/repos", "/mine"} {
		res := get(priv)
		csp := res.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "style-src 'self'") || !strings.Contains(csp, "font-src 'self'") || !strings.Contains(csp, "connect-src 'self'") {
			t.Fatalf("GET %s: private route CSP missing expected directives, got %q", priv, csp)
		}
		if !strings.Contains(res.Body.String(), `href="/static/poster.css"`) {
			t.Fatalf("GET %s: private route missing shared stylesheet link", priv)
		}
	}

	// Static font and stylesheet served with long cache headers and explicit Content-Type.
	font := get("/static/dotgothic16.woff2")
	if font.Code != http.StatusOK || len(font.Body.Bytes()) == 0 {
		t.Fatalf("expected non-empty font, got code=%d len=%d", font.Code, len(font.Body.Bytes()))
	}
	if !strings.Contains(font.Header().Get("Cache-Control"), "max-age=31536000") || font.Header().Get("Content-Type") != "font/woff2" {
		t.Fatalf("unexpected static font headers: %v", font.Header())
	}
	css := get("/static/poster.css")
	if css.Code != http.StatusOK || !strings.Contains(css.Body.String(), "--paper:") || !strings.Contains(css.Body.String(), "--accent:") || !strings.Contains(css.Body.String(), "/static/dotgothic16.woff2") {
		t.Fatalf("expected poster.css with design tokens and font ref, got code=%d", css.Code)
	}
	if !strings.Contains(css.Header().Get("Cache-Control"), "max-age=31536000") || !strings.Contains(css.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("unexpected static css headers: %v", css.Header())
	}
	if dir := get("/static/"); dir.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for /static/ directory, got %d", dir.Code)
	}
}
