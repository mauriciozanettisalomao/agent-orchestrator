package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

// Client already has the shape of the port it will implement in slice 0.2.
var _ out.PullRequester = Client{}

func newTestClient(t *testing.T, h http.HandlerFunc) Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New("acme/my-service", "secret-token")
	if err != nil {
		t.Fatal(err)
	}
	c.BaseURL = srv.URL
	return c
}

func TestNewValidates(t *testing.T) {
	if _, err := New("acme/my-service/../x", "t"); err == nil {
		t.Fatal("want error for bad repo name")
	}
	if _, err := New("acme/my-service", ""); err == nil {
		t.Fatal("want error for missing token")
	}
}

func TestCreateAndFindPR(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			t.Errorf("missing auth header")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/my-service/pulls":
			if r.URL.Query().Get("head") != "acme:slice/0.1a-x" {
				t.Errorf("head = %q", r.URL.Query().Get("head"))
			}
			fmt.Fprint(w, `[]`)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/my-service/pulls":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			want := map[string]any{"title": "t", "head": "slice/0.1a-x", "base": "main", "body": "b", "draft": true}
			if !reflect.DeepEqual(body, want) {
				t.Errorf("body = %+v", body)
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"number": 7, "html_url": "https://github.com/acme/my-service/pull/7", "state": "open", "merged_at": null}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})
	ctx := context.Background()
	if _, found, err := c.FindOpenPR(ctx, "slice/0.1a-x"); err != nil || found {
		t.Fatalf("find: found=%v err=%v", found, err)
	}
	pr, err := c.CreatePR(ctx, domain.NewPullRequest{Title: "t", Head: "slice/0.1a-x", Base: "main", Body: "b", Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	want := domain.PullRequest{Number: 7, URL: "https://github.com/acme/my-service/pull/7", State: "open"}
	if pr != want {
		t.Fatalf("pr = %+v, want %+v", pr, want)
	}
}

func TestGetPRMerged(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"number": 7, "html_url": "u", "state": "closed", "merged_at": "2026-12-20T10:00:00Z"}`)
	})
	pr, err := c.GetPR(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if !pr.Merged || pr.State != "closed" || pr.URL != "u" {
		t.Fatalf("pr = %+v", pr)
	}
}

func TestReviewsMapToDomain(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/reviews"):
			fmt.Fprint(w, `[{"id": 1, "state": "COMMENTED", "body": "rename", "user": {"login": "mauricio"}}]`)
		case strings.HasSuffix(r.URL.Path, "/comments"):
			fmt.Fprint(w, `[{"id": 10, "pull_request_review_id": 1, "path": "a.go", "line": 12, "body": "nil check", "user": {"login": "mauricio"}}]`)
		}
	})
	ctx := context.Background()
	reviews, err := c.ListReviews(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if want := []domain.Review{{ID: 1, State: "COMMENTED", Body: "rename", Author: "mauricio"}}; !reflect.DeepEqual(reviews, want) {
		t.Fatalf("reviews = %+v", reviews)
	}
	comments, err := c.ListReviewComments(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	line := 12
	if want := []domain.ReviewComment{{ID: 10, ReviewID: 1, Path: "a.go", Line: &line, Body: "nil check", Author: "mauricio"}}; !reflect.DeepEqual(comments, want) {
		t.Fatalf("comments = %+v", comments)
	}
}

func TestListPaginates(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := perPage
		if r.URL.Query().Get("page") == "2" {
			n = 3
		}
		reviews := make([]reviewJSON, n)
		json.NewEncoder(w).Encode(reviews)
	})
	got, err := c.ListReviews(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != perPage+3 {
		t.Fatalf("got %d reviews, want %d", len(got), perPage+3)
	}
}

func TestErrorDoesNotLeakToken(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(w, `{"message": "Validation Failed"}`)
	})
	_, err := c.GetPR(context.Background(), 1)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 422 {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatal("error message contains the token")
	}
}
