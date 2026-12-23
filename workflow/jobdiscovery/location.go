package jobdiscovery

import (
	"fmt"
	"strings"

	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"go.temporal.io/sdk/workflow"
)

const (
	locationEligible      = "eligible"
	locationExcluded      = "excluded"
	locationRemoteUnclear = "remote_unclear"
	locationUnclear       = "unclear"
)

type locationEvidence struct {
	Hit  mergedSearchHit `json:"hit"`
	Page string          `json:"page,omitempty"`
}

func (s *searchSession) checkLocations(ctx workflow.Context, hits []mergedSearchHit) ([]sqldb.JobSearchPosting, error) {
	jobs := make([]sqldb.JobSearchPosting, 0, len(hits))
	if len(hits) == 0 {
		return jobs, nil
	}
	evidence := make([]locationEvidence, len(hits))
	for i, hit := range hits {
		evidence[i] = locationEvidence{Hit: hit}
	}
	decisions, err := s.decideLocations(ctx, evidence)
	if err != nil {
		return nil, err
	}
	s.recheckUnclearLocations(ctx, evidence, decisions)
	for i, hit := range hits {
		decision := decisions[i]
		if decision != locationEligible && decision != locationRemoteUnclear {
			continue
		}
		jobs = append(jobs, sqldb.JobSearchPosting{
			Title: hit.Title, URL: hit.Link, IndexedSnippet: hit.Snippet, DatePosted: hit.Date,
			LocationUnverified: decision == locationRemoteUnclear,
		})
	}
	return jobs, nil
}

func (s *searchSession) recheckUnclearLocations(ctx workflow.Context, evidence []locationEvidence, decisions []string) {
	const additionalChecks = 2
	const fetchConcurrency = 4
	optionalChecks := 0
	var indices []int
	for i, choice := range decisions {
		if choice != locationEligible && choice != locationRemoteUnclear && choice != locationUnclear {
			continue
		}
		if needsListingPage(evidence[i].Hit.Source) {
			// Aggregator snippets can include sponsored jobs and company boilerplate.
			decisions[i] = locationUnclear
			indices = append(indices, i)
		} else if choice != locationEligible && optionalChecks < additionalChecks {
			optionalChecks++
			indices = append(indices, i)
		}
	}

	var verified []locationEvidence
	var checked []int
	for start := 0; start < len(indices); start += fetchConcurrency {
		batch := indices[start:min(start+fetchConcurrency, len(indices))]
		pending := make([]workflow.Future, len(batch))
		for i, index := range batch {
			pending[i] = workflow.ExecuteActivity(ctx, "ScrapeWebPage", web.ScrapeWebPageInput{
				Url: evidence[index].Hit.Link, IdUser: s.input.IdUser,
			})
		}
		for i, future := range pending {
			index := batch[i]
			item := evidence[index]
			var page web.ScrapeWebPageOutput
			if err := future.Get(ctx, &page); err != nil || strings.TrimSpace(page.Data) == "" {
				continue
			}
			if page.FinalURL != "" && s.postingURL(item.Hit.Source, page.FinalURL) != item.Hit.Link {
				decisions[index] = locationExcluded
				continue
			}
			item.Page = page.Data
			verified = append(verified, item)
			checked = append(checked, index)
		}
	}
	if len(verified) == 0 {
		return
	}
	recheck, err := s.decideLocations(ctx, verified)
	if err != nil {
		workflow.GetLogger(ctx).Warn("verify job location from posting", "error", err)
		for _, index := range checked {
			decisions[index] = locationUnclear
		}
		return
	}
	for i, choice := range recheck {
		decisions[checked[i]] = choice
	}
}

func needsListingPage(source string) bool {
	return source == jobSourceRemotefront || source == "official"
}

func (s *searchSession) decideLocations(ctx workflow.Context, evidence []locationEvidence) ([]string, error) {
	questions := make(map[string]types.JevQuestion, len(evidence))
	for i := range evidence {
		questions[jobHitQuestionKey(i)] = types.JevQuestion{
			Type: "choice",
			Instructions: fmt.Sprintf("Assess only posting %d, using zero-based array indices. "+
				"Is this a relevant role for the user's request, and can the candidate work from the selected location? "+
				"Use only the role’s own location, hiring scope, and requirements. Ignore employer footprints, existing staff locations, sponsored placements and other roles. When page text is supplied, use it as the source of truth and reject expired listings, careers indexes, or pages for a different role. Explicit residency, hiring-country, "+
				"work-authorization or required residence in a time zone override generic remote wording. Working hours alone do not restrict residence when the posting explicitly allows the selected location. A search region or query term is not evidence of eligibility.", i),
			Criteria: map[string]string{
				locationEligible:      "The role matches the request and the evidence permits working from the selected location, including an on-site role there or remote work allowed there.",
				locationExcluded:      "The posting excludes the selected location or the requested role or named employer does not match.",
				locationRemoteUnclear: "The role matches the request and is explicitly remote, but the evidence does not establish which locations are eligible. Do not use this when a disqualifying restriction appears.",
				locationUnclear:       "Relevance or location is unclear and remote status is not established.",
			},
		}
	}
	var response types.JevResponse
	request := types.JevRequest{
		Model: "~perplexity/pplx-decider-latest", Questions: questions, IdUser: s.input.IdUser,
		State: map[string]any{"location": s.location, "search_text": s.input.SearchQuery, "postings": evidence},
	}
	if err := workflow.ExecuteActivity(ctx, "CallDecisions", request).Get(ctx, &response); err != nil {
		return nil, fmt.Errorf("check job location: %w", err)
	}
	decisions := make([]string, len(evidence))
	for i := range evidence {
		answer := response.Answers[jobHitQuestionKey(i)]
		if answer.Type == "choice" {
			decisions[i] = answer.Choice
		}
	}
	return decisions, nil
}
