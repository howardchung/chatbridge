package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// githubCommitter commits forwards.json to GitHub through the Contents API
// whenever the local config changes, so the change survives a redeploy (the
// container filesystem itself is ephemeral). It is disabled unless a token
// is configured via GITHUB_TOKEN (or GH_TOKEN).
type githubCommitter struct {
	token   string
	repo    string // "owner/repo"
	branch  string
	path    string // path of the file inside the repo
	apiBase string
	client  *http.Client

	mu              sync.Mutex
	lastCommitHash  string
	lastCommittedAt time.Time
}

func githubCommitterFromEnv() *githubCommitter {
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GITHUB_ACCESS_TOKEN"))
	}
	if token == "" {
		return nil
	}
	repo := strings.TrimSpace(os.Getenv("GITHUB_REPO"))
	if repo == "" {
		repo = "howardchung/chatbridge"
	}
	branch := strings.TrimSpace(os.Getenv("GITHUB_BRANCH"))
	if branch == "" {
		branch = "master"
	}
	path := strings.TrimSpace(os.Getenv("GITHUB_FORWARDS_PATH"))
	if path == "" {
		path = "forwards.json"
	}
	apiBase := strings.TrimRight(strings.TrimSpace(os.Getenv("GITHUB_API_URL")), "/")
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	return &githubCommitter{
		token:   token,
		repo:    repo,
		branch:  branch,
		path:    path,
		apiBase: apiBase,
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

type githubAPIError struct {
	status int
	body   string
}

func (e *githubAPIError) Error() string {
	return fmt.Sprintf("github api returned %d: %s", e.status, e.body)
}

func (e *githubAPIError) retryable() bool {
	return e.status == 409 || e.status == 429 || e.status >= 500
}

// commit pushes content to the configured repo/branch/path. Concurrent
// calls are serialized so a stale snapshot can never overwrite a newer one.
func (g *githubCommitter) commit(ctx context.Context, content []byte, message string) error {
	if g == nil {
		return nil
	}
	if parts := strings.Split(g.repo, "/"); len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return fmt.Errorf("invalid GITHUB_REPO %q, expected \"owner/repo\"", g.repo)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	if hash == g.lastCommitHash {
		return nil // identical content already committed by this process
	}

	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		err := g.commitOnce(ctx, content, message)
		if err == nil {
			g.lastCommitHash = hash
			g.lastCommittedAt = time.Now()
			return nil
		}
		lastErr = err
		if attempt == 3 || !isRetryable(err) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
		}
	}
	return fmt.Errorf("commit %s to %s@%s: %w", g.path, g.repo, g.branch, lastErr)
}

func isRetryable(err error) bool {
	var apiErr *githubAPIError
	if errors.As(err, &apiErr) {
		return apiErr.retryable()
	}
	return true // network / transport errors
}

func (g *githubCommitter) commitOnce(ctx context.Context, content []byte, message string) error {
	// Fetch the current blob SHA (and content) of the file on the branch.
	sha, remote, err := g.getContents(ctx)
	if err != nil {
		return err
	}
	if remote != nil && bytes.Equal(remote, content) {
		return nil // already up to date on GitHub
	}

	body, err := json.Marshal(struct {
		Message string `json:"message"`
		Content string `json:"content"`
		Branch  string `json:"branch"`
		SHA     string `json:"sha,omitempty"` // empty when creating the file
	}{
		Message: message,
		Content: base64.StdEncoding.EncodeToString(content),
		Branch:  g.branch,
		SHA:     sha,
	})
	if err != nil {
		return err
	}
	req, err := g.newRequest(ctx, http.MethodPut, g.contentsURL(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return readAPIError(resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (g *githubCommitter) getContents(ctx context.Context) (string, []byte, error) {
	u := g.contentsURL() + "?ref=" + url.QueryEscape(g.branch)
	req, err := g.newRequest(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", nil, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil, nil // file does not exist yet; PUT will create it
	}
	if resp.StatusCode != http.StatusOK {
		return "", nil, readAPIError(resp)
	}
	var payload struct {
		SHA      string `json:"sha"`
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", nil, err
	}
	var remote []byte
	if payload.Encoding == "base64" && payload.Content != "" {
		decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(payload.Content, "\n", ""))
		if err == nil {
			remote = decoded
		}
	}
	return payload.SHA, remote, nil
}

func (g *githubCommitter) contentsURL() string {
	parts := strings.Split(g.path, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return fmt.Sprintf("%s/repos/%s/contents/%s", g.apiBase, g.repo, strings.Join(parts, "/"))
}

func (g *githubCommitter) newRequest(ctx context.Context, method, url string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "chatbridge")
	return req, nil
}

func readAPIError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	msg := strings.TrimSpace(string(raw))
	if len(msg) > 512 {
		msg = msg[:512]
	}
	return &githubAPIError{status: resp.StatusCode, body: msg}
}
