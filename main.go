// Command issue-radar watches GitHub repos and sends an ntfy alert for new issues.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type Repo struct {
	Name     string   `json:"name"`
	Priority bool     `json:"priority"`
	Labels   []string `json:"labels"`
}

type Config struct {
	NtfyServer string `json:"ntfy_server"`
	Repos      []Repo `json:"repos"`
}

func loadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if c.NtfyServer == "" {
		c.NtfyServer = "https://ntfy.sh"
	}
	if len(c.Repos) == 0 {
		return c, fmt.Errorf("%s: no repos listed", path)
	}
	for _, r := range c.Repos {
		if strings.Count(r.Name, "/") != 1 {
			return c, fmt.Errorf("repo %q needs the form owner/name", r.Name)
		}
	}
	return c, nil
}

func main() {
	cfgPath := flag.String("config", "config.json", "config file")
	dbPath := flag.String("db", "radar.db", "SQLite file")
	listen := flag.String("listen", "", "web page address, e.g. 127.0.0.1:3001 (empty: no web page)")
	baseURL := flag.String("base-url", "", "public address of the web page, used in alerts")
	testAlert := flag.Bool("test-alert", false, "send one test notification and exit")
	flag.Parse()

	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		log.Fatal(err)
	}
	token, topic := os.Getenv("GITHUB_TOKEN"), os.Getenv("NTFY_TOPIC")
	if topic == "" {
		log.Fatal("NTFY_TOPIC is not set")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := &http.Client{Timeout: 30 * time.Second}
	ntfy := &Ntfy{Server: cfg.NtfyServer, Topic: topic, Token: os.Getenv("NTFY_TOKEN"), HTTP: client}
	if *testAlert {
		if err := ntfy.Send(ctx, "Issue radar test", "Alerts are working.", "https://github.com"); err != nil {
			log.Fatal(err)
		}
		log.Print("test alert sent")
		return
	}
	if token == "" {
		log.Fatal("GITHUB_TOKEN is not set")
	}
	store, err := openStore(*dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()

	if err := store.SeedRepos(cfg.Repos); err != nil {
		log.Fatal(err)
	}

	w := &Watcher{
		GH:      &GitHub{Base: "https://api.github.com", Token: token, HTTP: client},
		Store:   store,
		Notify:  ntfy,
		BaseURL: strings.TrimRight(*baseURL, "/"),
	}
	if *listen != "" {
		host, _, err := net.SplitHostPort(*listen)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			log.Fatal("-listen must be a local address such as 127.0.0.1:3001; nginx provides the password and HTTPS")
		}
		srv := &http.Server{Addr: *listen, Handler: webHandler(w), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := srv.ListenAndServe(); err != http.ErrServerClosed {
				log.Fatal(err)
			}
		}()
		defer srv.Close()
		log.Printf("web page on %s", *listen)
	}
	log.Print("starter scanner started")
	go w.RunScanner(ctx)
	log.Print("watcher started")
	w.Run(ctx)
}
