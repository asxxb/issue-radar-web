package main

import (
	"embed"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"strings"
)

//go:embed site
var siteFS embed.FS

// jpCopy keeps all Japanese UI strings in one place for easy editing.
var jpCopy = map[string]string{
	"name":         "アシーブ",                   // NEEDS-NATIVE-REVIEW
	"site":         "ASEEB // 貢献観測所",         // NEEDS-NATIVE-REVIEW
	"tagline":      "コードで、世界に恩返し。",           // NEEDS-NATIVE-REVIEW
	"vertical":     "小さな一歩を、毎日。",             // NEEDS-NATIVE-REVIEW
	"sec_log":      "記録",                     // NEEDS-NATIVE-REVIEW
	"sec_works":    "作品",                     // NEEDS-NATIVE-REVIEW
	"sec_about":    "自己紹介",                   // NEEDS-NATIVE-REVIEW
	"sec_ashiato":  "足跡",                     // NEEDS-NATIVE-REVIEW
	"sec_terminal": "端末",                     // NEEDS-NATIVE-REVIEW
	"stats_head":   "[主要指標]",                 // NEEDS-NATIVE-REVIEW
	"stat_prs":     "マージ済みPR",                // NEEDS-NATIVE-REVIEW
	"stat_repos":   "参加リポジトリ",                // NEEDS-NATIVE-REVIEW
	"stat_streak":  "連続日数",                   // NEEDS-NATIVE-REVIEW
	"stat_updated": "最終更新",                   // NEEDS-NATIVE-REVIEW
	"visit_btn":    "足跡を残す",                  // NEEDS-NATIVE-REVIEW
	"visit_thanks": "ありがとうございます。足跡を受け取りました。", // NEEDS-NATIVE-REVIEW
	"not_found":    "迷子になりました",               // NEEDS-NATIVE-REVIEW
	"back_home":    "入口へ戻る",                  // NEEDS-NATIVE-REVIEW
}

type publicPage struct {
	PageTitle string
	JP        map[string]string
}

var siteTemplates = map[string]*template.Template{
	"home":     mustSiteTemplate("home"),
	"log":      mustSiteTemplate("log"),
	"works":    mustSiteTemplate("works"),
	"about":    mustSiteTemplate("about"),
	"ashiato":  mustSiteTemplate("ashiato"),
	"terminal": mustSiteTemplate("terminal"),
	"404":      mustSiteTemplate("404"),
}

func mustSiteTemplate(name string) *template.Template {
	return template.Must(template.ParseFS(siteFS, "site/layout.html", "site/"+name+".html"))
}

func renderPublic(rw http.ResponseWriter, status int, name, title string) {
	tmpl := siteTemplates[name]
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(status)
	if err := tmpl.Execute(rw, publicPage{PageTitle: title, JP: jpCopy}); err != nil {
		log.Print(err)
	}
}

func registerPublicRoutes(mux *http.ServeMux) {
	staticSub, err := fs.Sub(siteFS, "site/static")
	if err != nil {
		log.Fatal(err)
	}
	staticHandler := http.StripPrefix("/static/", http.FileServer(http.FS(staticSub)))
	mux.HandleFunc("/static/", func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/static/" || strings.HasSuffix(r.URL.Path, "/") {
			renderPublic(rw, http.StatusNotFound, "404", jpCopy["not_found"]+" · "+jpCopy["site"])
			return
		}
		if strings.HasSuffix(r.URL.Path, ".woff2") {
			rw.Header().Set("Content-Type", "font/woff2")
		} else if strings.HasSuffix(r.URL.Path, ".css") {
			rw.Header().Set("Content-Type", "text/css; charset=utf-8")
		}
		rw.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		staticHandler.ServeHTTP(rw, r)
	})

	routes := map[string]struct{ tmpl, title string }{
		"/":         {"home", jpCopy["site"]},
		"/log":      {"log", jpCopy["sec_log"] + " · " + jpCopy["site"]},
		"/works":    {"works", jpCopy["sec_works"] + " · " + jpCopy["site"]},
		"/about":    {"about", jpCopy["sec_about"] + " · " + jpCopy["site"]},
		"/ashiato":  {"ashiato", jpCopy["sec_ashiato"] + " · " + jpCopy["site"]},
		"/terminal": {"terminal", jpCopy["sec_terminal"] + " · " + jpCopy["site"]},
	}

	mux.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		if rt, ok := routes[r.URL.Path]; ok {
			renderPublic(rw, http.StatusOK, rt.tmpl, rt.title)
			return
		}
		renderPublic(rw, http.StatusNotFound, "404", jpCopy["not_found"]+" · "+jpCopy["site"])
	})
}
