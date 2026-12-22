// Package githubapi is a minimal GitHub REST client: pull requests, reviews
// and comments.
package githubapi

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

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

var _ out.PullRequester = (*Client)(nil)

// Client talks to one repository. The token is only ever put in the
// Authorization header: no error text carries it.
type Client struct {
	owner   string
	repo    string
	baseURL string
	http    *http.Client
	token   string
}

// The JSON shapes of the GitHub API. They stay in this package; the rest of
// the code sees the domain types.
type prJSON struct {
	Number   int        `json:"number"`
	HTMLURL  string     `json:"html_url"`
	State    string     `json:"state"` // open or closed
	MergedAt *time.Time `json:"merged_at"`
}

func (p prJSON) domain() domain.PullRequest {
	return domain.PullRequest{Number: p.Number, URL: p.HTMLURL, State: p.State, Merged: p.MergedAt != nil}
}

type userJSON struct {
	Login string `json:"login"`
}

type reviewJSON struct {
	ID    int64    `json:"id"`
	State string   `json:"state"` // APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED, PENDING
	Body  string   `json:"body"`
	User  userJSON `json:"user"`
}

type reviewCommentJSON struct {
	ID       int64    `json:"id"`
	ReviewID int64    `json:"pull_request_review_id"`
	Path     string   `json:"path"`
	Line     *int     `json:"line"`
	Body     string   `json:"body"`
	User     userJSON `json:"user"`
}

type newPRJSON struct {
	Title string `json:"title"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Body  string `json:"body"`
	Draft bool   `json:"draft"`
}

func (c *Client) repoPath(suffix string) string {
	return "/repos/" + c.owner + "/" + c.repo + suffix
}

func (c *Client) FindOpenPR(ctx context.Context, branch string) (domain.PullRequest, bool, error) {
	q := url.Values{"head": {c.owner + ":" + branch}, "state": {"open"}}
	var prs []prJSON
	if err := c.do(ctx, http.MethodGet, c.repoPath("/pulls"), q, nil, &prs); err != nil {
		return domain.PullRequest{}, false, err
	}
	if len(prs) == 0 {
		return domain.PullRequest{}, false, nil
	}
	return prs[0].domain(), true, nil
}

func (c *Client) CreatePR(ctx context.Context, pr domain.NewPullRequest) (domain.PullRequest, error) {
	body := newPRJSON{Title: pr.Title, Head: pr.Head, Base: pr.Base, Body: pr.Body, Draft: pr.Draft}
	var out prJSON
	err := c.do(ctx, http.MethodPost, c.repoPath("/pulls"), nil, body, &out)
	return out.domain(), err
}

func (c *Client) GetPR(ctx context.Context, number int) (domain.PullRequest, error) {
	var out prJSON
	err := c.do(ctx, http.MethodGet, c.repoPath("/pulls/"+strconv.Itoa(number)), nil, nil, &out)
	return out.domain(), err
}

func (c *Client) ListReviews(ctx context.Context, number int) ([]domain.Review, error) {
	all, err := list[reviewJSON](ctx, c, c.repoPath("/pulls/"+strconv.Itoa(number)+"/reviews"))
	if err != nil {
		return nil, err
	}
	reviews := make([]domain.Review, 0, len(all))
	for _, r := range all {
		reviews = append(reviews, domain.Review{ID: r.ID, State: r.State, Body: r.Body, Author: r.User.Login})
	}
	return reviews, nil
}

func (c *Client) ListReviewComments(ctx context.Context, number int) ([]domain.ReviewComment, error) {
	all, err := list[reviewCommentJSON](ctx, c, c.repoPath("/pulls/"+strconv.Itoa(number)+"/comments"))
	if err != nil {
		return nil, err
	}
	comments := make([]domain.ReviewComment, 0, len(all))
	for _, rc := range all {
		comments = append(comments, domain.ReviewComment{
			ID: rc.ID, ReviewID: rc.ReviewID, Path: rc.Path, Line: rc.Line, Body: rc.Body, Author: rc.User.Login,
		})
	}
	return comments, nil
}

func (c *Client) Comment(ctx context.Context, number int, body string) error {
	return c.do(ctx, http.MethodPost, c.repoPath("/issues/"+strconv.Itoa(number)+"/comments"), nil, map[string]string{"body": body}, nil)
}

const perPage = 100

func list[T any](ctx context.Context, c *Client, path string) ([]T, error) {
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

// APIError is a non-2xx answer from GitHub.
type APIError struct {
	Method, Path string
	StatusCode   int
	Message      string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("github %s %s: %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	u := c.baseURL + path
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
	resp, err := c.http.Do(req)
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

var validRepo = regexp.MustCompile(`^([A-Za-z0-9-]+)/([A-Za-z0-9._-]+)$`)

// New takes "owner/name". The token needs "Pull requests: read and write" and
// "Contents: read-only" on that one repository (creating a pull request reads
// both branches); pushing goes through git, not the API.
func New(fullName, token string) (*Client, error) {
	m := validRepo.FindStringSubmatch(fullName)
	if m == nil {
		return nil, fmt.Errorf("github repo %q must look like owner/name", fullName)
	}
	if token == "" {
		return nil, errors.New("no GitHub token: set ORCHESTRATOR_GITHUB_TOKEN or GITHUB_TOKEN")
	}
	return &Client{
		owner:   m[1],
		repo:    m[2],
		baseURL: "https://api.github.com",
		http:    &http.Client{Timeout: 30 * time.Second},
		token:   token,
	}, nil
}
