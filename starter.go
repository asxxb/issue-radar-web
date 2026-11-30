package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	starterMinStars       = 10000
	starterEvery          = 60 * time.Second
	starterOverlap        = 20 * time.Minute
	starterMaxStarLookups = 40
	starterStarsTTL       = 24 * time.Hour
)

type searchIssue struct {
	Issue
	RepositoryURL string `json:"repository_url"`
}

type starterCandidate struct {
	repo  string
	stars int
	issue Issue
}

func formatStars(stars int) string {
	if stars < 1000 {
		return strconv.Itoa(stars)
	}
	return strings.Replace(fmt.Sprintf("%.1fk", float64(stars)/1000), ".0k", "k", 1)
}

func (w *Watcher) lookupStars(ctx context.Context, repo string, local map[string]int, lookups *int) (int, bool, error) {
	key := strings.ToLower(repo)
	if s, ok := local[key]; ok {
		return s, true, nil
	}
	if s, ok := w.Store.Stars(repo, starterStarsTTL); ok {
		local[key] = s
		return s, true, nil
	}
	if *lookups >= starterMaxStarLookups {
		return 0, false, nil
	}
	*lookups++
	var info struct {
		StargazersCount int `json:"stargazers_count"`
	}
	if _, err := w.getJSON(ctx, w.GH.Base+"/repos/"+repo, &info); err != nil {
		var rl *RateLimitError
		if errors.As(err, &rl) {
			return 0, false, err
		}
		log.Printf("starter stars %s: %v", repo, err)
		return 0, false, nil
	}
	w.mu.Lock()
	err := w.Store.PutStars(repo, info.StargazersCount)
	w.mu.Unlock()
	if err != nil {
		return 0, false, err
	}
	local[key] = info.StargazersCount
	return info.StargazersCount, true, nil
}

// Scan searches GitHub for recent unassigned good first issues in large repositories.
func (w *Watcher) Scan(ctx context.Context) error {
	since := time.Now().Add(-starterOverlap).UTC().Format("2006-01-02T15:04:05Z")
	q := url.Values{
		"q":        {`label:"good first issue" is:issue is:open no:assignee updated:>=` + since},
		"sort":     {"updated"},
		"order":    {"desc"},
		"per_page": {"100"},
	}
	u := w.GH.Base + "/search/issues?" + q.Encode()

	var items []searchIssue
	for pageNum := 0; pageNum < 2 && u != ""; pageNum++ {
		var res struct {
			Items []searchIssue `json:"items"`
		}
		next, err := w.getJSON(ctx, u, &res)
		if err != nil {
			return err
		}
		items = append(items, res.Items...)
		u = next
	}

	starCache := map[string]int{}
	seenInScan := map[string]bool{}
	lookups := 0
	var candidates []starterCandidate

	for _, item := range items {
		if item.PullRequest != nil {
			continue
		}
		prefix := w.GH.Base + "/repos/"
		if !strings.HasPrefix(item.RepositoryURL, prefix) {
			continue
		}
		repo := strings.TrimPrefix(item.RepositoryURL, prefix)
		if !repoName.MatchString(repo) {
			continue
		}
		k := strings.ToLower(repo) + "#" + strconv.Itoa(item.Number)
		if seenInScan[k] {
			continue
		}
		seenInScan[k] = true

		stars, ok, err := w.lookupStars(ctx, repo, starCache, &lookups)
		if err != nil {
			return err
		}
		if !ok || stars < starterMinStars {
			continue
		}
		exists, err := w.Store.SeenExists(repo, item.Number)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		candidates = append(candidates, starterCandidate{repo: repo, stars: stars, issue: item.Issue})
	}

	baselined, err := w.Store.StarterBaselined()
	if err != nil {
		return err
	}
	if !baselined {
		w.mu.Lock()
		for _, c := range candidates {
			if err := w.Store.InsertStarterIssue(c.repo, c.issue, stateBaseline); err != nil {
				w.mu.Unlock()
				return err
			}
		}
		err = w.Store.SetStarterBaselined()
		w.mu.Unlock()
		if err != nil {
			return err
		}
		log.Printf("starter first run: saved %d qualifying issues without alerting", len(candidates))
		return nil
	}

	for _, c := range candidates {
		note := w.warningNote(ctx, c.repo, c.issue.Number, c.issue.Comments)
		title := fmt.Sprintf("★ %s #%d", c.repo, c.issue.Number)
		labels := c.issue.labelNames()
		if labels == "" {
			labels = "none"
		}
		msg := fmt.Sprintf("%s\nStars: %s\nLabels: %s\n%s", c.issue.Title, formatStars(c.stars), labels, note)
		click := w.issueClickURL(c.repo, c.issue.Number, c.issue.HTMLURL)
		if err := w.Notify.Send(ctx, title, msg, click); err != nil {
			return fmt.Errorf("alert %s: %w", title, err)
		}
		w.mu.Lock()
		err := w.Store.InsertStarterIssue(c.repo, c.issue, stateSent)
		w.mu.Unlock()
		if err != nil {
			return err
		}
		log.Printf("starter alerted %s", title)
	}
	return nil
}

// RunScanner periodically scans GitHub for good first issues in large repos.
func (w *Watcher) RunScanner(ctx context.Context) {
	for {
		wait := starterEvery
		if err := w.Scan(ctx); err != nil {
			var rl *RateLimitError
			if errors.As(err, &rl) {
				log.Print(rl)
				if d := time.Until(rl.Until); d > 0 {
					wait = d
				}
			} else if ctx.Err() == nil {
				log.Printf("starter scan: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
