// Package github is a minimal GitHub REST client: pull requests, reviews and comments.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	Owner   string
	Repo    string
	BaseURL string
	HTTP    *http.Client
	token   string
}

var validRepo = regexp.MustCompile(`^([A-Za-z0-9-]+)/([A-Za-z0-9._-]+)$`)

// New takes "owner/name". The token needs "Pull requests: read and write" and
// "Contents: read-only" on that one repository (creating a pull request reads
// both branches); pushing goes through git, not the API.
func New(fullName, token string) (Client, error) {
	m := validRepo.FindStringSubmatch(fullName)
	if m == nil {
		return Client{}, fmt.Errorf("github repo %q must look like owner/name", fullName)
	}
	if token == "" {
		return Client{}, errors.New("no GitHub token: set ORCHESTRATOR_GITHUB_TOKEN or GITHUB_TOKEN")
	}
	return Client{
		Owner:   m[1],
		Repo:    m[2],
		BaseURL: "https://api.github.com",
		HTTP:    &http.Client{Timeout: 30 * time.Second},
		token:   token,
	}, nil
}

type PR struct {
	Number   int        `json:"number"`
	HTMLURL  string     `json:"html_url"`
	State    string     `json:"state"` // open or closed
	MergedAt *time.Time `json:"merged_at"`
}

func (p PR) Merged() bool { return p.MergedAt != nil }

type User struct {
	Login string `json:"login"`
}

type Review struct {
	ID    int64  `json:"id"`
	State string `json:"state"` // APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED, PENDING
	Body  string `json:"body"`
	User  User   `json:"user"`
}

type ReviewComment struct {
	ID       int64  `json:"id"`
	ReviewID int64  `json:"pull_request_review_id"`
	Path     string `json:"path"`
	Line     *int   `json:"line"`
	Body     string `json:"body"`
	User     User   `json:"user"`
}

type NewPR struct {
	Title string `json:"title"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Body  string `json:"body"`
	Draft bool   `json:"draft"`
}

func (c Client) repoPath(suffix string) string {
	return "/repos/" + c.Owner + "/" + c.Repo + suffix
}

func (c Client) FindOpenPR(ctx context.Context, branch string) (PR, bool, error) {
	q := url.Values{"head": {c.Owner + ":" + branch}, "state": {"open"}}
	var prs []PR
	if err := c.do(ctx, http.MethodGet, c.repoPath("/pulls"), q, nil, &prs); err != nil {
		return PR{}, false, err
	}
	if len(prs) == 0 {
		return PR{}, false, nil
	}
	return prs[0], true, nil
}

func (c Client) CreatePR(ctx context.Context, pr NewPR) (PR, error) {
	var out PR
	err := c.do(ctx, http.MethodPost, c.repoPath("/pulls"), nil, pr, &out)
	return out, err
}

func (c Client) GetPR(ctx context.Context, number int) (PR, error) {
	var out PR
	err := c.do(ctx, http.MethodGet, c.repoPath("/pulls/"+strconv.Itoa(number)), nil, nil, &out)
	return out, err
}

func (c Client) ListReviews(ctx context.Context, number int) ([]Review, error) {
	return list[Review](ctx, c, c.repoPath("/pulls/"+strconv.Itoa(number)+"/reviews"))
}

func (c Client) ListReviewComments(ctx context.Context, number int) ([]ReviewComment, error) {
	return list[ReviewComment](ctx, c, c.repoPath("/pulls/"+strconv.Itoa(number)+"/comments"))
}

func (c Client) Comment(ctx context.Context, number int, body string) error {
	return c.do(ctx, http.MethodPost, c.repoPath("/issues/"+strconv.Itoa(number)+"/comments"), nil, map[string]string{"body": body}, nil)
}

const perPage = 100

func list[T any](ctx context.Context, c Client, path string) ([]T, error) {
	var all []T
	for page := 1; page <= 20; page++ {
		var batch []T
		q := url.Values{"per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(page)}}
		if err := c.do(ctx, http.MethodGet, path, q, nil, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < perPage {
			return all, nil
		}
	}
	return all, nil
}

type APIError struct {
	Method, Path string
	StatusCode   int
	Message      string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("github %s %s: %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
}

func (c Client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	u := c.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "agent-orchestrator")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err // net/http errors carry the URL, never the header
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 1000 {
			msg = msg[:1000] + "…"
		}
		return &APIError{Method: method, Path: path, StatusCode: resp.StatusCode, Message: msg}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}
