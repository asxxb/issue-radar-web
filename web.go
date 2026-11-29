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
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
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

type discoverRepo struct {
	FullName    string    `json:"full_name"`
	Description string    `json:"description"`
	Stars       int       `json:"stargazers_count"`
	Language    string    `json:"language"`
	OpenIssues  int       `json:"open_issues_count"`
	PushedAt    time.Time `json:"pushed_at"`
}

var presetLabels = []string{
	"good first issue",
	"help wanted",
	"bug",
	"enhancement",
	"documentation",
	"first-timers-only",
}

type labelOption struct {
	Name    string
	Checked bool
}

type page struct {
	Title, Error string
	All          bool
	Sort         string
	Rows         []Row
	Repos        []Repo
	RepoOptions  []string
	LabelOptions []labelOption
	CustomLabels string
	Priority     bool
	Repo         string
	ToggleURL    string
	Issue        *issueDetail
	Comments     []comment
	More         bool
	Warnings     []string
	Checked      bool
	Found        []discoverRepo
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
.labels{display:flex;flex-wrap:wrap;gap:6px;margin:8px 0 12px}
.pill{display:inline-flex;align-items:center;gap:6px;padding:5px 10px;border:1px solid var(--line);border-radius:999px;background:var(--bg);font-size:14px;cursor:pointer}
.actions{display:flex;gap:8px;align-items:center;margin-top:8px}
button,.btn{display:inline-block;padding:8px 14px;border-radius:6px;border:1px solid var(--line);background:#21262d;color:var(--text);font-size:15px;cursor:pointer}
</style></head><body>
<nav><b>📡 Issue Radar updated</b><a href="/">Inbox</a><a href="/repos">Repos</a><a href="/discover">Discover</a></nav>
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
<div id="list">{{range .Rows}}<div class="card"><a href="/issue?repo={{.Repo}}&n={{.Number}}">{{.Title}}</a>
<div class="dim">{{.Repo}} #{{.Number}} · {{.Labels}} · {{.Comment}} comments when found · created {{ago .CreatedAt}} · found {{ago .FoundAt}}</div></div>
{{else}}<div class="card dim">{{if .Repo}}No {{if not .All}}new {{end}}issues for {{.Repo}} created in the last 48 hours.{{else}}No {{if not .All}}new {{end}}issues created in the last 48 hours.{{end}}</div>{{end}}</div>
<script>
const list=()=>document.getElementById("list");
const hrefs=el=>new Set([...el.querySelectorAll("a[href^='/issue']")].map(a=>a.getAttribute("href")));
let known=hrefs(list()),fresh=0;
const base=document.title;
document.addEventListener("visibilitychange",()=>{if(!document.hidden){fresh=0;document.title=base;}});
setInterval(async()=>{
try{
const r=await fetch(location.href,{cache:"no-store"});
if(!r.ok)return;
const d=new DOMParser().parseFromString(await r.text(),"text/html");
const n=d.getElementById("list");
if(!n)return;
for(const h of hrefs(n)){if(!known.has(h)){known.add(h);if(document.hidden)fresh++;}}
list().innerHTML=n.innerHTML;
if(fresh)document.title="("+fresh+") "+base;
}catch(e){}
},30000);
</script>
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
<label>Repository (owner/name or GitHub link)<input type="text" name="name" value="{{.Repo}}" required autocapitalize="off" placeholder="facebook/react"></label>
<div>Labels</div>
<div class="labels">
{{range .LabelOptions}}<label class="pill"><input type="checkbox" name="label" value="{{.Name}}"{{if .Checked}} checked{{end}}> <span>{{.Name}}</span></label>{{end}}
</div>
<label>Other labels, separated by commas (optional)<input type="text" name="labels" value="{{.CustomLabels}}" autocapitalize="off" placeholder="e.g. Help Wanted :octocat:"></label>
<label><input type="checkbox" name="priority"{{if .Priority}} checked{{end}}> Priority (check every minute)</label><p><button>Add or update</button></p></form>
{{range .Repos}}<div class="card"><b>{{.Name}}</b>
<div class="dim">{{join .Labels ", "}} · every {{if .Priority}}1 min{{else}}4 min{{end}}</div>
<div class="actions"><a class="btn" href="/repos?name={{.Name}}">Edit</a>
<form method="post" action="/repos/remove" onsubmit="return confirm('Stop watching this repo?')"><input type="hidden" name="name" value="{{.Name}}"><button>Remove</button></form></div></div>{{end}}
{{end}}
{{if eq .Title "Discover"}}
{{range .Found}}<div class="card"><a href="https://github.com/{{.FullName}}" rel="noreferrer">{{.FullName}}</a> · ⭐ {{.Stars}}
<div class="dim">{{.Description}}</div>
<div class="dim">{{.Language}} · {{.OpenIssues}} open issues · pushed {{ago .PushedAt}}</div>
<form class="actions" method="post" action="/repos/add">
<input type="hidden" name="name" value="{{.FullName}}">
<input type="hidden" name="label" value="good first issue">
<button>+ Add to watch</button>
</form></div>
{{else}}<div class="card dim">No repositories found.</div>{{end}}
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

func normalizeRepo(raw string) string {
	name := strings.TrimSpace(raw)
	name = strings.TrimPrefix(name, "https://github.com/")
	name = strings.TrimPrefix(name, "http://github.com/")
	return strings.TrimSuffix(strings.Trim(name, "/"), ".git")
}

// fetchLabels returns all label names on a GitHub repository, sorted A-Z.
func (w *Watcher) fetchLabels(ctx context.Context, repo string) ([]string, error) {
	var out []string
	for u := w.GH.Base + "/repos/" + repo + "/labels?per_page=100"; u != ""; {
		var ls []struct{ Name string }
		next, err := w.getJSON(ctx, u, &ls)
		if err != nil {
			return nil, err
		}
		for _, l := range ls {
			out = append(out, l.Name)
		}
		u = next
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i]) < strings.ToLower(out[j])
	})
	return out, nil
}

var emojiCode = regexp.MustCompile(`:[A-Za-z0-9_+-]+:`)

func normalizeLabel(s string) string {
	s = emojiCode.ReplaceAllString(s, " ")
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '+' || r == '#' {
			return unicode.ToLower(r)
		}
		if r == ' ' || r == '-' || r == '_' {
			return ' '
		}
		return -1
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// checkLabels returns the repo's own spelling of each wanted label.
func (w *Watcher) checkLabels(ctx context.Context, repo string, want []string) ([]string, error) {
	all, err := w.fetchLabels(ctx, repo)
	if err != nil {
		return nil, err
	}
	exact := make(map[string]string, len(all))
	norm := make(map[string]string, len(all))
	for _, name := range all {
		exact[strings.ToLower(name)] = name
		if n := normalizeLabel(name); n != "" {
			if _, exists := norm[n]; !exists {
				norm[n] = name
			}
		}
	}
	var out []string
	for _, l := range want {
		if real, ok := exact[strings.ToLower(l)]; ok {
			out = append(out, real)
			continue
		}
		if real, ok := norm[normalizeLabel(l)]; ok {
			out = append(out, real)
			continue
		}
		return nil, fmt.Errorf("%s has no label named %q", repo, l)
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

	reposPage := func(editName string) page {
		p := page{Title: "Repos"}
		checked := map[string]bool{"good first issue": true}
		if editName != "" {
			p.Repo = normalizeRepo(editName)
			checked = map[string]bool{}
		}
		list, err := w.Store.Repos()
		if err != nil {
			p.Error = err.Error()
		}
		p.Repos = list
		presetSet := make(map[string]bool, len(presetLabels))
		for _, l := range presetLabels {
			presetSet[strings.ToLower(l)] = true
		}
		if p.Repo != "" {
			var custom []string
			for _, existing := range list {
				if strings.EqualFold(existing.Name, p.Repo) {
					p.Priority = existing.Priority
					for _, l := range existing.Labels {
						if presetSet[strings.ToLower(l)] {
							checked[strings.ToLower(l)] = true
						} else {
							custom = append(custom, l)
						}
					}
					break
				}
			}
			p.CustomLabels = strings.Join(custom, ", ")
		}
		for _, l := range presetLabels {
			p.LabelOptions = append(p.LabelOptions, labelOption{Name: l, Checked: checked[strings.ToLower(l)]})
		}
		return p
	}
	repos := func(rw http.ResponseWriter, status int, msg string) {
		p := reposPage("")
		if msg != "" {
			p.Error = msg
		}
		render(rw, status, p)
	}
	mux.HandleFunc("/repos", func(rw http.ResponseWriter, r *http.Request) {
		render(rw, http.StatusOK, reposPage(r.URL.Query().Get("name")))
	})

	change := func(path string, fn func(*http.Request) error) {
		mux.HandleFunc(path, func(rw http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || !sameOrigin(r) {
				http.Error(rw, "forbidden", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(rw, r.Body, 16384)
			if err := fn(r); err != nil {
				repos(rw, http.StatusBadRequest, err.Error())
				return
			}
			http.Redirect(rw, r, "/repos", http.StatusSeeOther)
		})
	}
	change("/repos/add", func(r *http.Request) error {
		if err := r.ParseForm(); err != nil {
			return err
		}
		name := normalizeRepo(r.PostFormValue("name"))
		var want []string
		seen := map[string]bool{}
		addWant := func(l string) {
			if l = strings.TrimSpace(l); l != "" && !seen[strings.ToLower(l)] {
				seen[strings.ToLower(l)] = true
				want = append(want, l)
			}
		}
		for _, l := range r.PostForm["label"] {
			addWant(l)
		}
		for _, l := range strings.Split(r.PostFormValue("labels"), ",") {
			addWant(l)
		}
		if !repoName.MatchString(name) || len(want) == 0 {
			return fmt.Errorf("enter owner/name and select at least one label")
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

	mux.HandleFunc("/discover", func(rw http.ResponseWriter, r *http.Request) {
		p := page{Title: "Discover"}
		q := url.Values{
			"q":        {"stars:>=10000"},
			"sort":     {"stars"},
			"order":    {"desc"},
			"per_page": {"30"},
		}
		var res struct {
			Items []discoverRepo `json:"items"`
		}
		if _, err := w.getJSON(r.Context(), w.GH.Base+"/search/repositories?"+q.Encode(), &res); err != nil {
			p.Error = "Could not search GitHub: " + err.Error()
		}
		p.Found = res.Items
		render(rw, http.StatusOK, p)
	})

	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		h := rw.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(rw, r)
	})
}
