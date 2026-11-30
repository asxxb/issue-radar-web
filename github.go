package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Issue struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	HTMLURL   string    `json:"html_url"`
	Comments  int       `json:"comments"`
	CreatedAt time.Time `json:"created_at"`
	Labels    []struct {
		Name string `json:"name"`
	} `json:"labels"`
	PullRequest *struct{} `json:"pull_request"`
}

func (i Issue) labelNames() string {
	var n []string
	for _, l := range i.Labels {
		n = append(n, l.Name)
	}
	return strings.Join(n, ", ")
}

// RateLimitError means: send no requests until Until.
type RateLimitError struct{ Until time.Time }

func (e *RateLimitError) Error() string {
	return "rate limited until " + e.Until.Format(time.RFC3339)
}

type GitHub struct {
	Base  string
	Token string
	HTTP  *http.Client

	mu         sync.Mutex // GitHub asks for one request at a time
	pauseUntil time.Time
	strikes    int
}

type response struct {
	notModified bool
	etag, next  string
	body        []byte
}

var nextLink = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// get performs one request.
func (g *GitHub) get(ctx context.Context, u, etag string) (*response, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Now().Before(g.pauseUntil) {
		return nil, &RateLimitError{g.pauseUntil}
	}
	if !strings.HasPrefix(u, g.Base+"/") {
		return nil, fmt.Errorf("refusing to send token to %s", u)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "issue-radar")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := g.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 10<<20))
	if err != nil {
		return nil, err
	}

	now := time.Now()
	retry, _ := strconv.Atoi(res.Header.Get("Retry-After"))
	exhausted := res.Header.Get("X-RateLimit-Remaining") == "0"
	reset, _ := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64)
	limited := res.StatusCode == http.StatusTooManyRequests || (res.StatusCode == http.StatusForbidden &&
		(retry > 0 || exhausted || strings.Contains(strings.ToLower(string(body)), "rate limit")))
	if limited {
		switch {
		case retry > 0:
			g.pauseUntil = now.Add(time.Duration(retry) * time.Second)
		case exhausted && reset > 0:
			g.pauseUntil = time.Unix(reset+1, 0)
		default: // secondary limit without a hint: 1, 2, 4 ... minutes
			g.pauseUntil = now.Add(time.Minute << min(g.strikes, 6))
		}
		g.strikes++
		return nil, &RateLimitError{g.pauseUntil}
	}
	g.strikes = 0
	if exhausted && reset > 0 {
		g.pauseUntil = time.Unix(reset+1, 0)
	}

	switch res.StatusCode {
	case http.StatusNotModified:
		return &response{notModified: true, etag: etag}, nil
	case http.StatusOK:
		r := &response{etag: res.Header.Get("ETag"), body: body}
		if m := nextLink.FindStringSubmatch(res.Header.Get("Link")); m != nil {
			r.next = m[1]
		}
		return r, nil
	}
	return nil, fmt.Errorf("GitHub returned %s for %s", res.Status, u)
}

func (g *GitHub) listURL(repo, label string) string {
	q := url.Values{"state": {"open"}, "assignee": {"none"},
		"sort": {"updated"}, "direction": {"desc"}, "per_page": {"100"}}
	if label != "" {
		q.Set("labels", label)
	}
	return g.Base + "/repos/" + repo + "/issues?" + q.Encode()
}

var claimPhrase = regexp.MustCompile(`(?i)(\b(i['’]?d|i would) (like|love) to (work|take|fix|contribute|pick)|\b(can|may|could) i (work|take|pick|fix|have|be assigned)|\bassign (this |it )?(to )?me\b|\bi['’ ]?(a)?m (working|looking) (on|into) (this|it)|\bi(['’]ll| will) (work on|take|fix|pick)|(^|\s)/(assign|take)\b)`)

// Warnings looks for signs that someone else is already on the issue.
func (g *GitHub) Warnings(ctx context.Context, repo string, number, comments int) ([]string, error) {
	base := fmt.Sprintf("%s/repos/%s/issues/%d", g.Base, repo, number)
	var out []string

	if comments > 0 {
		claimed := false
		for u := base + "/comments?per_page=100"; u != "" && !claimed; {
			r, err := g.get(ctx, u, "")
			if err != nil {
				return nil, err
			}
			var cs []struct {
				Body string `json:"body"`
			}
			if err := json.Unmarshal(r.body, &cs); err != nil {
				return nil, err
			}
			for _, c := range cs {
				claimed = claimed || claimPhrase.MatchString(c.Body)
			}
			u = r.next
		}
		if claimed {
			out = append(out, "someone may have claimed it in the comments")
		}
	}

	for u := base + "/timeline?per_page=100"; u != ""; {
		r, err := g.get(ctx, u, "")
		if err != nil {
			return nil, err
		}
		var events []struct {
			Event  string `json:"event"`
			Source struct {
				Issue *struct {
					State       string    `json:"state"`
					PullRequest *struct{} `json:"pull_request"`
				} `json:"issue"`
			} `json:"source"`
		}
		if err := json.Unmarshal(r.body, &events); err != nil {
			return nil, err
		}
		for _, e := range events {
			if i := e.Source.Issue; e.Event == "cross-referenced" && i != nil && i.PullRequest != nil && i.State == "open" {
				return append(out, "an open pull request mentions it"), nil
			}
		}
		u = r.next
	}
	return out, nil
}
