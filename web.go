package main

// The web page listens on localhost only. nginx in front of it provides HTTPS
// and the password.

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)

type issueDetail struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	State     string `json:"state"`
	HTMLURL   string `json:"html_url"`
	User      struct{ Login string }
	Assignees []struct{ Login string }
	Labels    []struct{ Name string }
}

type comment struct {
	Body string
	User struct{ Login string }
}

type page struct {
	Title, Error string
	All          bool
	Sort         string
	Rows         []Row
	Repos        []Repo
	RepoOptions  []string
	Repo         string
	ToggleURL    string
	Issue        *issueDetail
	Comments     []comment
	More         bool
	Warnings     []string
	Checked      bool
}

var views = template.Must(template.New("page").Funcs(template.FuncMap{
	"join": strings.Join,
	"ago": func(t time.Time) string {
		d := time.Since(t)
		if d < 0 {
			d = 0
		}
		switch {
		case d < time.Hour:
			return fmt.Sprintf("%d min ago", int(d.Minutes()))
		case d < 48*time.Hour:
			return fmt.Sprintf("%d h ago", int(d.Hours()))
		default:
			return fmt.Sprintf("%d days ago", int(d.Hours()/24))
		}
	},
}).Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Title}} · Issue Radar</title>
<style>
:root{--bg:#0d1117;--card:#161b22;--line:#30363d;--text:#e6edf3;--dim:#8b949e;--link:#58a6ff;--warn:#d29922;--ok:#3fb950}
*{box-sizing:border-box}body{margin:0 auto;max-width:760px;padding:16px;background:var(--bg);color:var(--text);font:16px/1.5 system-ui,sans-serif}
a{color:var(--link);text-decoration:none}nav{display:flex;gap:16px;align-items:center;margin-bottom:16px}nav b{margin-right:auto}
.card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:12px 14px;margin-bottom:10px;overflow-wrap:anywhere}
.dim{color:var(--dim);font-size:14px}.warn{color:var(--warn)}.ok{color:var(--ok)}
pre{white-space:pre-wrap;overflow-wrap:anywhere;font:14px/1.5 ui-monospace,monospace;margin:8px 0 0}
input[type=text]{width:100%;padding:9px;margin:4px 0 10px;background:var(--bg);color:var(--text);border:1px solid var(--line);border-radius:6px;font-size:16px}
select{padding:8px 10px;background:var(--bg);color:var(--text);border:1px solid var(--line);border-radius:6px;font-size:15px}
.filters{display:flex;flex-wrap:wrap;gap:8px;align-items:center;margin-bottom:12px}
button,.btn{display:inline-block;padding:8px 14px;border-radius:6px;border:1px solid var(--line);background:#21262d;color:var(--text);font-size:15px;cursor:pointer}
</style></head><body>
<nav><b>📡 Issue Radar updated</b><a href="/">Inbox</a><a href="/repos">Repos</a></nav>
{{if .Error}}<div class="card warn">{{.Error}}</div>{{end}}
{{if eq .Title "Inbox"}}
<p class="dim">{{if .All}}Showing everything (last 48 h) · <a href="{{.ToggleURL}}">only new</a>{{else}}New in the last 48 h · <a href="{{.ToggleURL}}">show everything</a>{{end}}</p>
<form class="filters" method="get" action="/">
{{if .All}}<input type="hidden" name="all" value="1">{{end}}
<select name="sort" aria-label="Sort by">
<option value="created"{{if ne .Sort "found"}} selected{{end}}>Latest created</option>
<option value="found"{{if eq .Sort "found"}} selected{{end}}>Latest found</option>
</select>
<select name="repo" aria-label="Repository">
<option value="">All repositories</option>
{{range .RepoOptions}}<option value="{{.}}"{{if eq $.Repo .}} selected{{end}}>{{.}}</option>{{end}}
</select>
<button type="submit">Apply</button>
</form>
{{range .Rows}}<div class="card"><a href="/issue?repo={{.Repo}}&n={{.Number}}">{{.Title}}</a>
<div class="dim">{{.Repo}} #{{.Number}} · {{.Labels}} · {{.Comment}} comments when found · created {{ago .CreatedAt}} · found {{ago .FoundAt}}</div></div>
{{else}}<div class="card dim">{{if .Repo}}No {{if not .All}}new {{end}}issues for {{.Repo}} created in the last 48 hours.{{else}}No {{if not .All}}new {{end}}issues created in the last 48 hours.{{end}}</div>{{end}}
{{end}}
{{if .Issue}}{{with .Issue}}
<h2>{{.Title}}</h2>
<p class="dim">{{$.Repo}} #{{.Number}} · {{.State}} · by {{.User.Login}}{{range .Labels}} · {{.Name}}{{end}}</p>
{{if ne .State "open"}}<div class="card warn">This issue is closed.</div>{{end}}
{{if .Assignees}}<div class="card warn">Already assigned to{{range .Assignees}} {{.Login}}{{end}}.</div>{{end}}
{{end}}
{{range .Warnings}}<div class="card warn">Careful: {{.}}.</div>{{end}}
{{if and .Checked (not .Warnings)}}<div class="card ok">No claim or open pull request spotted. Read the comments to be sure.</div>{{end}}
<p><a class="btn" href="{{.Issue.HTMLURL}}" rel="noreferrer">Open on GitHub</a>
<a class="btn" href="https://github.com/{{.Repo}}/contribute" rel="noreferrer">Contribution guide</a></p>
<div class="card"><pre>{{.Issue.Body}}</pre></div>
<h3>Comments</h3>
{{range .Comments}}<div class="card"><b>{{.User.Login}}</b><pre>{{.Body}}</pre></div>{{else}}<p class="dim">No comments.</p>{{end}}
{{if .More}}<p class="dim">More comments are on GitHub.</p>{{end}}
{{end}}
{{if eq .Title "Repos"}}
<form class="card" method="post" action="/repos/add">
<label>Repository (owner/name or GitHub link)<input type="text" name="name" required autocapitalize="off" placeholder="react/react-native"></label>
<label>Labels, separated by commas<input type="text" name="labels" required value="good first issue" autocapitalize="off"></label>
<label><input type="checkbox" name="priority"> Priority (check every minute)</label><p><button>Add or update</button></p></form>
{{range .Repos}}<div class="card"><b>{{.Name}}</b>
<div class="dim">{{join .Labels ", "}} · every {{if .Priority}}1 min{{else}}4 min{{end}}</div>
<form method="post" action="/repos/remove" onsubmit="return confirm('Stop watching this repo?')"><input type="hidden" name="name" value="{{.Name}}"><button>Remove</button></form></div>{{end}}
{{end}}
</body></html>`))

func render(rw http.ResponseWriter, status int, p page) {
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(status)
	if err := views.Execute(rw, p); err != nil {
		log.Print(err)
	}
}

// sameOrigin blocks other websites from submitting forms with your saved password.
func sameOrigin(r *http.Request) bool {
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" {
		return s == "same-origin"
	}
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Host != "" && u.Host == r.Host
}

func (w *Watcher) getJSON(ctx context.Context, u string, v any) (next string, err error) {
	res, err := w.GH.get(ctx, u, "")
	if err != nil {
		return "", err
	}
	return res.next, json.Unmarshal(res.body, v)
}

// checkLabels returns the repo's own spelling of each wanted label.
func (w *Watcher) checkLabels(ctx context.Context, repo string, want []string) ([]string, error) {
	have := map[string]string{}
	for u := w.GH.Base + "/repos/" + repo + "/labels?per_page=100"; u != ""; {
		var ls []struct{ Name string }
		next, err := w.getJSON(ctx, u, &ls)
		if err != nil {
			return nil, err
		}
		for _, l := range ls {
			have[strings.ToLower(l.Name)] = l.Name
		}
		u = next
	}
	var out []string
	for _, l := range want {
		real, ok := have[strings.ToLower(l)]
		if !ok {
			return nil, fmt.Errorf("%s has no label named %q", repo, l)
		}
		out = append(out, real)
	}
	return out, nil
}

func webHandler(w *Watcher) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(rw, r)
			return
		}
		q := r.URL.Query()
		sortBy := "created"
		if q.Get("sort") == "found" {
			sortBy = "found"
		}
		p := page{
			Title: "Inbox",
			All:   q.Get("all") == "1",
			Sort:  sortBy,
			Repo:  strings.TrimSpace(q.Get("repo")),
		}
		tq := url.Values{}
		if !p.All {
			tq.Set("all", "1")
		}
		if p.Sort == "found" {
			tq.Set("sort", "found")
		} else if q.Get("sort") == "created" {
			tq.Set("sort", "created")
		}
		if p.Repo != "" {
			tq.Set("repo", p.Repo)
		}
		p.ToggleURL = "/"
		if enc := tq.Encode(); enc != "" {
			p.ToggleURL = "/?" + enc
		}
		var err error
		if p.RepoOptions, err = w.Store.RepoNames(); err != nil {
			p.Error = err.Error()
		}
		if p.Rows, err = w.Store.List(ListOptions{All: p.All, Sort: p.Sort, Repo: p.Repo}); err != nil {
			p.Error = err.Error()
		}
		render(rw, http.StatusOK, p)
	})

	mux.HandleFunc("/issue", func(rw http.ResponseWriter, r *http.Request) {
		repo := r.URL.Query().Get("repo")
		n, err := strconv.Atoi(r.URL.Query().Get("n"))
		if err != nil || n < 1 || !repoName.MatchString(repo) {
			render(rw, http.StatusBadRequest, page{Title: "Issue", Error: "That issue link is not valid."})
			return
		}
		base := fmt.Sprintf("%s/repos/%s/issues/%d", w.GH.Base, repo, n)
		p := page{Title: "Issue", Repo: repo}
		var d issueDetail
		if _, err := w.getJSON(r.Context(), base, &d); err != nil {
			p.Error = "Could not load the issue: " + err.Error()
			render(rw, http.StatusBadGateway, p)
			return
		}
		p.Issue, p.Title = &d, d.Title
		next, err := w.getJSON(r.Context(), base+"/comments?per_page=100", &p.Comments)
		if err != nil {
			p.Error = "Could not load comments: " + err.Error()
		}
		p.More = next != ""
		if p.Warnings, err = w.GH.Warnings(r.Context(), repo, n, len(p.Comments)); err != nil {
			p.Error = "Could not check for claims or pull requests."
		}
		p.Checked = err == nil && d.State == "open" && len(d.Assignees) == 0
		render(rw, http.StatusOK, p)
	})

	repos := func(rw http.ResponseWriter, status int, msg string) {
		list, err := w.Store.Repos()
		if err != nil {
			msg = err.Error()
		}
		render(rw, status, page{Title: "Repos", Repos: list, Error: msg})
	}
	mux.HandleFunc("/repos", func(rw http.ResponseWriter, r *http.Request) { repos(rw, http.StatusOK, "") })

	change := func(path string, fn func(*http.Request) error) {
		mux.HandleFunc(path, func(rw http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || !sameOrigin(r) {
				http.Error(rw, "forbidden", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(rw, r.Body, 4096)
			if err := fn(r); err != nil {
				repos(rw, http.StatusBadRequest, err.Error())
				return
			}
			http.Redirect(rw, r, "/repos", http.StatusSeeOther)
		})
	}
	change("/repos/add", func(r *http.Request) error {
		name := strings.TrimSpace(r.PostFormValue("name"))
		name = strings.TrimSuffix(strings.Trim(strings.TrimPrefix(name, "https://github.com/"), "/"), ".git")
		var want []string
		for _, l := range strings.Split(r.PostFormValue("labels"), ",") {
			if l = strings.TrimSpace(l); l != "" {
				want = append(want, l)
			}
		}
		if !repoName.MatchString(name) || len(want) == 0 {
			return fmt.Errorf("enter owner/name and at least one label")
		}
		labels, err := w.checkLabels(r.Context(), name, want)
		if err != nil {
			return err
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.Store.PutRepo(Repo{Name: name, Priority: r.PostFormValue("priority") != "", Labels: labels})
	})
	change("/repos/remove", func(r *http.Request) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.Store.RemoveRepo(r.PostFormValue("name"))
	})

	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		h := rw.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(rw, r)
	})
}
