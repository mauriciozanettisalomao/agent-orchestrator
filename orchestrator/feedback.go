package orchestrator

import (
	"fmt"
	"strings"

	"github.com/mauriciozanettisalomao/agent-orchestrator/github"
)

type feedback struct {
	Reviews []reviewFeedback
}

type reviewFeedback struct {
	ID       int64
	Author   string
	Body     string
	Comments []github.ReviewComment
}

func (f feedback) IDs() []int64 {
	ids := make([]int64, 0, len(f.Reviews))
	for _, r := range f.Reviews {
		ids = append(ids, r.ID)
	}
	return ids
}

// selectFeedback keeps the reviews that ask for something: from an allowed
// reviewer, in state CHANGES_REQUESTED or COMMENTED, with a body or inline
// comments, and accepted by include. COMMENTED counts because GitHub does not
// let you request changes on a pull request opened with your own token.
func selectFeedback(reviews []github.Review, comments []github.ReviewComment, reviewers []string, include func(int64) bool) feedback {
	allowed := map[string]bool{}
	for _, r := range reviewers {
		allowed[strings.ToLower(r)] = true
	}
	byReview := map[int64][]github.ReviewComment{}
	for _, c := range comments {
		if allowed[strings.ToLower(c.User.Login)] {
			byReview[c.ReviewID] = append(byReview[c.ReviewID], c)
		}
	}
	var fb feedback
	for _, r := range reviews {
		if !allowed[strings.ToLower(r.User.Login)] || !include(r.ID) {
			continue
		}
		if r.State != "CHANGES_REQUESTED" && r.State != "COMMENTED" {
			continue
		}
		inline := byReview[r.ID]
		if strings.TrimSpace(r.Body) == "" && len(inline) == 0 {
			continue
		}
		fb.Reviews = append(fb.Reviews, reviewFeedback{ID: r.ID, Author: r.User.Login, Body: r.Body, Comments: inline})
	}
	return fb
}

func (f feedback) Markdown() string {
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
