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

var validMark = map[string]bool{"saved": true, "working": true, "skipped": true, "clear": true}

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
	Spark        string
	Week         int
	Status       string
}

var views = template.Must(template.New("page").Funcs(template.FuncMap{
	"join": strings.Join,
	"unix": func(t time.Time) int64 { return t.Unix() },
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
.dot{display:inline-block;width:8px;height:8px;border-radius:50%;margin-right:8px;background:var(--dim)}
.dot.g{background:var(--ok)}.dot.y{background:var(--warn)}
.pill.on{border-color:var(--link);color:var(--link)}
#list .card{cursor:pointer}
.more{margin-top:8px;border-top:1px solid var(--line);padding-top:8px}
.more pre{max-height:240px;overflow:auto}
.stats{display:flex;flex-wrap:wrap;gap:14px;margin-bottom:12px}
.stats b{color:var(--text)}
.pulse{display:inline-block;width:8px;height:8px;border-radius:50%;background:var(--ok);margin-right:6px;animation:p 2s infinite}
@keyframes p{50%{opacity:.3}}
.spark{vertical-align:middle}.spark polyline{fill:none;stroke:var(--link);stroke-width:2;vector-effect:non-scaling-stroke}
.acts{display:flex;gap:6px;margin-top:8px}
.acts button{padding:4px 10px;font-size:13px}
.acts button.on{border-color:var(--link);color:var(--link)}
</style></head><body>
<nav><b>📡 Issue Radar updated</b><a href="/inbox">Inbox</a><a href="/repos">Repos</a><a href="/discover">Discover</a><a href="/mine">Mine</a></nav>
{{if .Error}}<div class="card warn">{{.Error}}</div>{{end}}
{{if eq .Title "Inbox"}}
<p class="dim">{{if .All}}Showing everything (last 48 h) · <a href="{{.ToggleURL}}">only new</a>{{else}}New in the last 48 h · <a href="{{.ToggleURL}}">show everything</a>{{end}}</p>
<form class="filters" method="get" action="/inbox">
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
<div class="stats dim"><span><b id="s-new">0</b> new in 24 h</span><span><b id="s-show">0</b> shown</span><span><b>{{len .RepoOptions}}</b> repos watched</span><span><i class="pulse"></i>checked <b id="s-ago">just now</b></span></div>
{{if .Spark}}<div class="dim"><svg class="spark" viewBox="0 0 100 30" width="140" height="30" preserveAspectRatio="none" role="img" aria-label="Issues created per day, last 7 days"><polyline points="{{.Spark}}"/></svg> {{.Week}} issues in 7 days</div>{{end}}
<div id="heat" class="labels"></div>
<input type="text" id="q" placeholder="Filter by title, repo or label…" autocomplete="off" autocapitalize="off">
<div class="labels"><button type="button" id="fresh" class="pill">&lt; 2 h old</button></div>
<div id="list">{{range .Rows}}<div class="card" data-created="{{unix .CreatedAt}}" data-repo="{{.Repo}}" data-mark="{{.Mark}}"><span class="dot"></span><a href="/issue?repo={{.Repo}}&n={{.Number}}">{{.Title}}</a>
<div class="dim">{{.Repo}} #{{.Number}} · {{.Labels}} · {{.Comment}} comments when found · created {{ago .CreatedAt}} · found {{ago .FoundAt}}</div>
<div class="acts" data-repo="{{.Repo}}" data-n="{{.Number}}"><button type="button" data-s="saved">Save</button><button type="button" data-s="working">Working</button><button type="button" data-s="skipped">Skip</button></div></div>
{{else}}<div class="card dim">{{if .Repo}}No {{if not .All}}new {{end}}issues for {{.Repo}} created in the last 48 hours.{{else}}No {{if not .All}}new {{end}}issues created in the last 48 hours.{{end}}</div>{{end}}</div>
<script>
const list=()=>document.getElementById("list");
const hrefs=el=>new Set([...el.querySelectorAll("a[href^='/issue']")].map(a=>a.getAttribute("href")));
let known=hrefs(list()),fresh=0;
const q=document.getElementById("q");
let onlyFresh=false;
const marks=new Map();
const mk=c=>{const a=c.querySelector(".acts");return a?a.dataset.repo+"#"+a.dataset.n:"";};
const seed=()=>{for(const c of list().children){if(!c.querySelector(".acts"))continue;const m=c.dataset.mark;if(m)marks.set(mk(c),m);else marks.delete(mk(c));}};
seed();
const apply=()=>{const t=q.value.trim().toLowerCase(),now=Date.now()/1000;for(const c of list().children){const age=now-(+c.dataset.created||0),d=c.querySelector(".dot");if(d)d.className="dot "+(age<3600?"g":age<21600?"y":"");c.hidden=(!!t&&!c.textContent.toLowerCase().includes(t))||(onlyFresh&&age>7200)||marks.get(mk(c))==="skipped";}};
q.addEventListener("input",apply);
document.getElementById("fresh").addEventListener("click",e=>{onlyFresh=!onlyFresh;e.currentTarget.classList.toggle("on",onlyFresh);apply();});
apply();
const base=document.title;
document.addEventListener("visibilitychange",()=>{if(!document.hidden){fresh=0;document.title=base;}});
list().addEventListener("click",async e=>{
const c=e.target.closest(".card");
if(!c||e.target.closest("a,button"))return;
const old=c.querySelector(".more");
if(old){old.remove();return;}
const a=c.querySelector("a[href^='/issue']");
if(!a)return;
const m=document.createElement("div");m.className="more";m.textContent="Loading…";c.appendChild(m);
try{
const r=await fetch(a.getAttribute("href"),{cache:"no-store"});
const d=new DOMParser().parseFromString(await r.text(),"text/html");
m.textContent="";
for(const w of d.querySelectorAll(".card.warn,.card.ok")){const p=document.createElement("div");p.className=w.classList.contains("warn")?"warn":"ok";p.textContent=w.textContent;m.appendChild(p);}
const b=d.querySelector(".card pre");
const pre=document.createElement("pre");pre.textContent=b?b.textContent.slice(0,1500):"No description.";m.appendChild(pre);
}catch(err){m.textContent="Could not load preview.";}
});
setInterval(async()=>{
try{
const r=await fetch(location.href,{cache:"no-store"});
if(!r.ok)return;
last=Date.now();
const d=new DOMParser().parseFromString(await r.text(),"text/html");
const n=d.getElementById("list");
if(!n)return;
for(const h of hrefs(n)){if(!known.has(h)){known.add(h);if(document.hidden)fresh++;}}
list().innerHTML=n.innerHTML;seed();paint();apply();heat();
if(fresh)document.title="("+fresh+") "+base;
}catch(e){}
},30000);
let last=Date.now();
const $=id=>document.getElementById(id);
const stats=()=>{
const now=Date.now()/1000;let n=0,s=0;
for(const c of list().children){
if(!c.dataset.created)continue;
if(now-c.dataset.created<86400)n++;
if(!c.hidden)s++;
}
$("s-new").textContent=n;$("s-show").textContent=s;
const a=Math.round((Date.now()-last)/1000);
$("s-ago").textContent=a<5?"just now":a<60?a+" s ago":Math.floor(a/60)+" min ago";
};
setInterval(stats,1000);stats();
const heat=()=>{
const m={};
for(const c of list().children){const r=c.dataset.repo;if(r)m[r]=(m[r]||0)+1;}
const h=$("heat");h.textContent="";
Object.entries(m).sort((a,b)=>b[1]-a[1]).slice(0,8).forEach(([r,n])=>{
const b=document.createElement("button");b.type="button";b.className="pill";b.textContent=r+" · "+n;
b.onclick=()=>{q.value=q.value===r?"":r;apply();};
h.appendChild(b);
});
};
heat();
const paint=()=>{for(const c of list().children){const a=c.querySelector(".acts");if(!a)continue;const s=marks.get(mk(c));for(const b of a.children)b.classList.toggle("on",b.dataset.s===s);}};
paint();
list().addEventListener("click",async e=>{
const b=e.target.closest(".acts button");if(!b)return;
const c=b.closest(".card"),a=b.parentElement,k=mk(c);
const s=marks.get(k)===b.dataset.s?"clear":b.dataset.s;
try{
const r=await fetch("/marks",{method:"POST",headers:{"Content-Type":"application/x-www-form-urlencoded"},body:new URLSearchParams({repo:a.dataset.repo,n:a.dataset.n,status:s})});
if(!r.ok)return;
if(s==="clear")marks.delete(k);else marks.set(k,b.dataset.s);
paint();apply();stats();
}catch(err){}
});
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
{{if eq .Title "Mine"}}
<p class="dim"><a href="/mine">All</a> · <a href="/mine?status=saved">Saved</a> · <a href="/mine?status=working">Working</a> · <a href="/mine?status=skipped">Skipped</a>{{if .Status}} · showing {{.Status}}{{end}}</p>
{{range .Rows}}<div class="card"><a href="/issue?repo={{.Repo}}&n={{.Number}}">{{.Title}}</a>
<div class="dim">{{.Repo}} #{{.Number}} · {{.Mark}} · {{.State}}</div>
<div class="acts" data-repo="{{.Repo}}" data-n="{{.Number}}">
<button type="button" data-s="saved" class="{{if eq .Mark "saved"}}on{{end}}">Save</button>
<button type="button" data-s="working" class="{{if eq .Mark "working"}}on{{end}}">Working</button>
<button type="button" data-s="skipped" class="{{if eq .Mark "skipped"}}on{{end}}">Skip</button>
<button type="button" data-s="clear">Remove</button></div></div>
{{else}}<div class="card dim">Nothing marked here yet.</div>{{end}}
<script>
document.addEventListener("click",async e=>{
const b=e.target.closest(".acts button");if(!b)return;
const a=b.parentElement;
const s=b.classList.contains("on")?"clear":b.dataset.s;
try{
const r=await fetch("/marks",{method:"POST",headers:{"Content-Type":"application/x-www-form-urlencoded"},body:new URLSearchParams({repo:a.dataset.repo,n:a.dataset.n,status:s})});
if(r.ok)location.reload();
}catch(err){}
});
</script>
{{end}}
</body></html>`))

// sparkPoints turns daily counts into SVG polyline points (viewBox 0 0 100 30).
func sparkPoints(c []int) string {
	if len(c) < 2 {
		return ""
	}
	max := 1
	for _, v := range c {
		if v > max {
			max = v
		}
	}
	var b strings.Builder
	for i, v := range c {
		fmt.Fprintf(&b, "%d,%d ", i*100/(len(c)-1), 28-v*26/max)
	}
	return strings.TrimSpace(b.String())
}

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

func isPrivatePath(path string) bool {
	switch path {
	case "/inbox", "/issue", "/repos", "/repos/add", "/repos/remove", "/discover", "/mine", "/marks", "/visitors":
		return true
	}
	return false
}

func webHandler(w *Watcher) http.Handler {
	mux := http.NewServeMux()

	registerPublicRoutes(mux)

	mux.HandleFunc("/inbox", func(rw http.ResponseWriter, r *http.Request) {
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
		p.ToggleURL = "/inbox"
		if enc := tq.Encode(); enc != "" {
			p.ToggleURL = "/inbox?" + enc
		}
		var err error
		if p.RepoOptions, err = w.Store.RepoNames(); err != nil {
			p.Error = err.Error()
		}
		if counts, err := w.Store.DayCounts(7); err != nil {
			p.Error = err.Error()
		} else {
			p.Spark = sparkPoints(counts)
			for _, n := range counts {
				p.Week += n
			}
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

	mux.HandleFunc("/marks", func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !sameOrigin(r) {
			http.Error(rw, "forbidden", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(rw, r.Body, 4096)
		if err := r.ParseForm(); err != nil {
			http.Error(rw, "bad request", http.StatusBadRequest)
			return
		}
		repo, status := r.PostFormValue("repo"), r.PostFormValue("status")
		n, err := strconv.Atoi(r.PostFormValue("n"))
		if err != nil || n < 1 || !repoName.MatchString(repo) || !validMark[status] {
			http.Error(rw, "bad request", http.StatusBadRequest)
			return
		}
		if status == "clear" {
			status = ""
		}
		if err := w.Store.SetMark(repo, n, status); err != nil {
			log.Print(err)
			http.Error(rw, "could not save", http.StatusInternalServerError)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("/mine", func(rw http.ResponseWriter, r *http.Request) {
		status := r.URL.Query().Get("status")
		if status != "saved" && status != "working" && status != "skipped" {
			status = ""
		}
		p := page{Title: "Mine", Status: status}
		rows, err := w.Store.ListMarked(status)
		if err != nil {
			p.Error = err.Error()
		}
		p.Rows = rows
		render(rw, http.StatusOK, p)
	})

	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		h := rw.Header()
		if isPrivatePath(r.URL.Path) {
			h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'")
			h.Set("Cache-Control", "no-store")
		} else {
			h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; font-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'")
			if !strings.HasPrefix(r.URL.Path, "/static/") {
				h.Set("Cache-Control", "no-store")
			}
		}
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		mux.ServeHTTP(rw, r)
	})
}
