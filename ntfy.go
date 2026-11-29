package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type Ntfy struct {
	Server, Topic, Token string
	HTTP                 *http.Client
}

// Send publishes using ntfy's JSON format, which handles non-ASCII titles.
// Errors never include the topic, which works like a password.
func (n *Ntfy) Send(ctx context.Context, title, message, click string) error {
	body, err := json.Marshal(map[string]any{
		"topic": n.Topic, "title": title, "message": message, "click": click, "priority": 4,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(n.Server, "/"), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if n.Token != "" {
		req.Header.Set("Authorization", "Bearer "+n.Token)
	}
	res, err := n.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	io.Copy(io.Discard, res.Body)
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("ntfy returned %s", res.Status)
	}
	return nil
}
