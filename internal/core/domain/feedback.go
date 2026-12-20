package domain

import (
	"fmt"
	"strings"
)

// Review is one review submitted on a pull request.
type Review struct {
	ID     int64
	State  string // APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED, PENDING
	Body   string
	Author string // the reviewer's login
}

// ReviewComment is one inline comment of a review.
type ReviewComment struct {
	ID       int64
	ReviewID int64
	Path     string
	Line     *int // nil for a comment on the whole file
	Body     string
	Author   string
}

// Feedback is the reviews the agent must address.
type Feedback struct {
	Reviews []ReviewFeedback
}

// ReviewFeedback is one selected review with its inline comments.
type ReviewFeedback struct {
	ID       int64
	Author   string
	Body     string
	Comments []ReviewComment
}

func (f Feedback) IDs() []int64 {
	ids := make([]int64, 0, len(f.Reviews))
	for _, r := range f.Reviews {
		ids = append(ids, r.ID)
	}
	return ids
}

// SelectFeedback keeps the reviews that ask for something: from an allowed
// reviewer, in state CHANGES_REQUESTED or COMMENTED, with a body or inline
// comments, and accepted by include. COMMENTED counts because GitHub does not
// let you request changes on a pull request opened with your own token.
func SelectFeedback(reviews []Review, comments []ReviewComment, reviewers []string, include func(int64) bool) Feedback {
	allowed := map[string]bool{}
	for _, r := range reviewers {
		allowed[strings.ToLower(r)] = true
	}
	byReview := map[int64][]ReviewComment{}
	for _, c := range comments {
		if allowed[strings.ToLower(c.Author)] {
			byReview[c.ReviewID] = append(byReview[c.ReviewID], c)
		}
	}
	var fb Feedback
	for _, r := range reviews {
		if !allowed[strings.ToLower(r.Author)] || !include(r.ID) {
			continue
		}
		if r.State != "CHANGES_REQUESTED" && r.State != "COMMENTED" {
			continue
		}
		inline := byReview[r.ID]
		if strings.TrimSpace(r.Body) == "" && len(inline) == 0 {
			continue
		}
		fb.Reviews = append(fb.Reviews, ReviewFeedback{ID: r.ID, Author: r.Author, Body: r.Body, Comments: inline})
	}
	return fb
}

// Markdown is the feedback as the revise prompt shows it.
func (f Feedback) Markdown() string {
	var b strings.Builder
	for _, r := range f.Reviews {
		fmt.Fprintf(&b, "### Review %d by %s\n", r.ID, r.Author)
		if body := strings.TrimSpace(r.Body); body != "" {
			b.WriteString(body + "\n")
		}
		for _, c := range r.Comments {
			loc := c.Path
			if c.Line != nil {
				loc = fmt.Sprintf("%s:%d", c.Path, *c.Line)
			}
			fmt.Fprintf(&b, "- `%s`: %s\n", loc, strings.TrimSpace(c.Body))
		}
		b.WriteString("\n")
	}
	return b.String()
}
