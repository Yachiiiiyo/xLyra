package router

import (
	"context"

	"github.com/google/uuid"

	"xlyra/server/internal/store"
)

type Preview struct {
	CandidateList
	Excluded []ExcludedCandidate
	result   routeResult
}

type PreviewCandidate struct {
	Candidate
	ExpectedShare float64 `json:"expected_share"`
}

func (s *Service) Preview(ctx context.Context, query CandidateQuery) (Preview, error) {
	query.Spread = true
	result, err := s.currentRoute(ctx, query, true)
	if err != nil {
		return Preview{}, err
	}
	excluded := result.Excluded
	if excluded == nil {
		excluded = []ExcludedCandidate{}
	}
	return Preview{
		CandidateList: CandidateList{CanonicalModel: result.CanonicalModel, Items: result.Items},
		Excluded:      excluded,
		result:        result,
	}, nil
}

func (p Preview) Plan(failoverLimit int) (SelectionPlan, error) {
	return selectionPlan(p.result, failoverLimit)
}

func (p Preview) Rule() *RuleHit {
	return p.result.Rule
}

func (p Preview) Share(siteModelID uuid.UUID) float64 {
	return p.result.ExpectedShares[siteModelID]
}

func (p Preview) Group() *store.RouteGroup {
	return p.result.Group
}

func (p Preview) WithShare(item Candidate) PreviewCandidate {
	if item.Group != nil {
		return PreviewCandidate{Candidate: item, ExpectedShare: item.Group.ExpectedShare}
	}
	return PreviewCandidate{Candidate: item, ExpectedShare: p.Share(item.Model.SiteModelID)}
}

func (p Preview) WithShares(items []Candidate) []PreviewCandidate {
	result := make([]PreviewCandidate, 0, len(items))
	for _, item := range items {
		result = append(result, p.WithShare(item))
	}
	return result
}
