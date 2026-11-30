package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	priorityEvery = 60 * time.Second
	normalEvery   = 4 * time.Minute
	maxAlertAge   = 24 * time.Hour
)

type Notifier interface {
	Send(ctx context.Context, title, message, click string) error
}

type Watcher struct {
	GH     *GitHub
	Store  *Store
	Notify Notifier
	// BaseURL, if set, makes alerts open the web page instead of GitHub.
	BaseURL string

	mu sync.Mutex // held while polling, and while repos are changed
}

// Poll checks one repo and label and stores anything new.
func (w *Watcher) Poll(ctx context.Context, repo, label string) error {
	done, err := w.Store.Baselined(repo, label)
	if err != nil {
		return err
	}
	first := !done
	start := w.GH.listURL(repo, label)
	etag := ""
	if !first {
		etag = w.Store.ETag(start)
	}
	r, err := w.GH.get(ctx, start, etag)
	if err != nil || r.notModified {
		return err
	}
	newTag := r.etag
	var found []Issue
	for {
		var page []Issue
		if err := json.Unmarshal(r.body, &page); err != nil {
			return fmt.Errorf("decode issues: %w", err)
		}
		for _, i := range page {
			if i.PullRequest == nil {
				found = append(found, i)
			}
		}
		if r.next == "" {
			break
		}
		if r, err = w.GH.get(ctx, r.next, ""); err != nil {
			return err // nothing saved, so the whole poll is retried
		}
	}
	if err := w.Store.Save(repo, label, start, newTag, found, first); err != nil {
		return err
	}
	if first {
		scope := label
		if scope == "" {
			scope = "all issues"
		}
		log.Printf("first run for %s [%s]: saved %d existing issues without alerting", repo, scope, len(found))
	}
	return nil
}

func (w *Watcher) warningNote(ctx context.Context, repo string, number, comments int) string {
	warnings, err := w.GH.Warnings(ctx, repo, number, comments)
	switch {
	case err != nil:
		log.Printf("check %s#%d: %v", repo, number, err)
		return "Could not check for claims or PRs."
	case len(warnings) > 0:
		return "Warning: " + strings.Join(warnings, "; ") + "."
	default:
		return "No claim or open PR spotted. Check before commenting."
	}
}

func (w *Watcher) issueClickURL(repo string, number int, fallback string) string {
	if w.BaseURL != "" {
		return w.BaseURL + "/issue?" + url.Values{"repo": {repo}, "n": {strconv.Itoa(number)}}.Encode()
	}
	return fallback
}

// Flush sends waiting alerts. A failed alert stays pending and is retried.
func (w *Watcher) Flush(ctx context.Context) error {
	pending, err := w.Store.Pending()
	if err != nil {
		return err
	}
	for _, p := range pending {
		if time.Since(p.FoundAt) > maxAlertAge {
			if err := w.Store.Mark(p.Repo, p.Number, stateSkipped); err != nil {
				return err
			}
			continue
		}
		note := w.warningNote(ctx, p.Repo, p.Number, p.Comment)
		title := fmt.Sprintf("%s #%d", p.Repo, p.Number)
		labels := p.Labels
		if labels == "" {
			labels = "none"
		}
		msg := fmt.Sprintf("%s\nLabels: %s\n%s", p.Title, labels, note)
		click := w.issueClickURL(p.Repo, p.Number, p.URL)
		if err := w.Notify.Send(ctx, title, msg, click); err != nil {
			return fmt.Errorf("alert %s: %w", title, err)
		}
		if err := w.Store.Mark(p.Repo, p.Number, stateSent); err != nil {
			return err
		}
		log.Printf("alerted %s", title)
	}
	return nil
}

// Run polls serially until ctx is cancelled. The repo list is re-read each
// round, so changes made on the web page apply without a restart.
func (w *Watcher) Run(ctx context.Context) {
	next := map[string]time.Time{}
	for {
		repos, err := w.Store.Repos()
		if err != nil {
			log.Print(err)
		}
		for _, r := range repos {
			if ctx.Err() != nil {
				return
			}
			key := r.Name + "|" + strings.Join(r.Labels, "|") + fmt.Sprint(r.Priority)
			if time.Now().Before(next[key]) {
				continue
			}
			every := normalEvery
			if r.Priority {
				every = priorityEvery
			}
			next[key] = time.Now().Add(every)
			if until := w.pollRepo(ctx, r.Name); !until.IsZero() {
				next[key] = until
			}
		}
		w.mu.Lock()
		if err := w.Flush(ctx); err != nil {
			log.Print(err)
		}
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// pollRepo checks all labels of one repo and sends alerts. It returns a time
// only when GitHub's rate limit says to wait.
func (w *Watcher) pollRepo(ctx context.Context, name string) time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	// Re-read under the lock: the repo may have just been removed or edited.
	repos, err := w.Store.Repos()
	if err != nil {
		log.Print(err)
		return time.Time{}
	}
	for _, r := range repos {
		if r.Name != name {
			continue
		}
		labels := r.Labels
		if len(labels) == 0 {
			labels = []string{""}
		}
		for _, label := range labels {
			err := w.Poll(ctx, r.Name, label)
			var rl *RateLimitError
			if errors.As(err, &rl) {
				log.Print(rl)
				return rl.Until
			}
			if err != nil {
				scope := label
				if scope == "" {
					scope = "all issues"
				}
				log.Printf("poll %s [%s]: %v", r.Name, scope, err)
			}
		}
	}
	if err := w.Flush(ctx); err != nil {
		log.Print(err)
	}
	return time.Time{}
}
