package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
			var body NewPR
			json.NewDecoder(r.Body).Decode(&body)
			if body.Head != "slice/0.1a-x" || body.Base != "main" {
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
	pr, err := c.CreatePR(ctx, NewPR{Title: "t", Head: "slice/0.1a-x", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 7 || pr.Merged() {
		t.Fatalf("pr = %+v", pr)
	}
}

func TestListPaginates(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := perPage
		if r.URL.Query().Get("page") == "2" {
			n = 3
		}
		reviews := make([]Review, n)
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
