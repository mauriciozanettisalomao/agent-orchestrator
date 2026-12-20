package orchestrator

import (
	"context"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

// fetchFeedback reads a pull request's reviews and keeps the ones the agent
// must address (domain.SelectFeedback).
func (r *runner) fetchFeedback(ctx context.Context, st *domain.State, include func(int64) bool) (domain.Feedback, error) {
	reviews, err := r.gh.ListReviews(ctx, st.PRNumber)
	if err != nil {
		return domain.Feedback{}, err
	}
	comments, err := r.gh.ListReviewComments(ctx, st.PRNumber)
	if err != nil {
		return domain.Feedback{}, err
	}
	return domain.SelectFeedback(reviews, comments, r.cfg.Reviewers, include), nil
}
