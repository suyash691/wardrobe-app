// Package notify pushes short messages to Bark or ntfy endpoints.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

//i18n:keys notify.kind.bark notify.kind.ntfy
var Kinds = []string{"bark", "ntfy"}

var ErrInvalidChannel = errors.New("invalid channel")

type Message struct {
	Title string
	Body  string
	URL   string
}

type Sender struct {
	Client *http.Client
}

func New() *Sender { return &Sender{Client: &http.Client{Timeout: 10 * time.Second}} }

// Validate accepts an https URL (http allowed for private hosts). For bark
// the URL is the server plus device key, e.g. https://api.day.app/KEY; for
// ntfy it is the topic URL, e.g. https://ntfy.sh/my-topic.
func Validate(kind, raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || strings.Trim(u.Path, "/") == "" {
		return "", ErrInvalidChannel
	}
	for _, k := range Kinds {
		if k == kind {
			return raw, nil
		}
	}
	return "", ErrInvalidChannel
}

func (s *Sender) Send(ctx context.Context, kind, target string, m Message) error {
	var req *http.Request
	var err error
	switch kind {
	case "bark":
		req, err = s.barkRequest(ctx, target, m)
	case "ntfy":
		req, err = s.ntfyRequest(ctx, target, m)
	default:
		return ErrInvalidChannel
	}
	if err != nil {
		return err
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: status %d", kind, resp.StatusCode)
	}
	return nil
}

// Bark: POST {server}/push with device_key taken from the last path segment.
func (s *Sender) barkRequest(ctx context.Context, target string, m Message) (*http.Request, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	key := parts[len(parts)-1]
	u.Path = strings.TrimSuffix(u.Path, "/"+key) + "/push"
	payload := map[string]string{"device_key": key, "title": m.Title, "body": m.Body, "group": "wardrobe"}
	if m.URL != "" {
		payload["url"] = m.URL
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	return req, nil
}

// ntfy: POST the body to the topic URL with Title/Click headers.
func (s *Sender) ntfyRequest(ctx context.Context, target string, m Message) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(m.Body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Title", m.Title)
	req.Header.Set("Tags", "shirt")
	if m.URL != "" {
		req.Header.Set("Click", m.URL)
	}
	return req, nil
}
