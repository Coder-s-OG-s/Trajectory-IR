package console

import (
	"sort"
	"time"
)

// DashboardView is the operator home page: savings plus one card per run.
type DashboardView struct {
	Savings SavingsView `json:"savings"`
	Runs    []RunCard   `json:"runs"`
}

// RunCard is a short, human-facing summary of one trajectory.
type RunCard struct {
	TrajectoryID                 string `json:"trajectory_id"`
	Runtime                      string `json:"runtime,omitempty"`
	EventCount                   int    `json:"event_count"`
	NodeCount                    int    `json:"node_count"`
	LastTS                       string `json:"last_ts,omitempty"`
	SealCreatedCount             int    `json:"seal_created_count"`
	SealVerifiedOK               int    `json:"seal_verified_ok"`
	SealVerifiedFail             int    `json:"seal_verified_fail"`
	ExportsOK                    int    `json:"exports_ok"`
	ImportsOK                    int    `json:"imports_ok"`
	TokensAvoidedEstimated       *int   `json:"tokens_avoided_estimated"`
	LatestTokensAvoidedEstimated *int   `json:"latest_tokens_avoided_estimated"`
	ProjectionHits               int    `json:"projection_hits"`
	RawCharLen                   *int   `json:"raw_char_len"`
	ProjectedCharLen             *int   `json:"projected_char_len"`
	PromptTokens                 *int   `json:"prompt_tokens"`
	CompletionTokens             *int   `json:"completion_tokens"`
	Model                        string `json:"model,omitempty"`
}

// Dashboard scans every trajectory once for the home screen.
func (s *Store) Dashboard() (DashboardView, error) {
	sums, err := s.summarizeAll()
	if err != nil {
		return DashboardView{}, err
	}
	runs := make([]RunCard, 0, len(sums))
	times := make(map[string]time.Time, len(sums))
	for _, sum := range sums {
		runs = append(runs, runCardFrom(sum))
		if ts, err := time.Parse(time.RFC3339, sum.LastTS); err == nil {
			times[sum.TrajectoryID] = ts
		}
	}
	// Order the dashboard by the latest event, with missing times last.
	// Compare instants so offsets and fractional seconds are handled correctly.
	sort.Slice(runs, func(i, j int) bool {
		a, aOK := times[runs[i].TrajectoryID]
		b, bOK := times[runs[j].TrajectoryID]
		if aOK != bOK {
			return aOK
		}
		if aOK && !a.Equal(b) {
			return a.After(b)
		}
		return runs[i].TrajectoryID < runs[j].TrajectoryID
	})
	return DashboardView{
		Savings: savingsFromSummaries(sums),
		Runs:    runs,
	}, nil
}

func runCardFrom(sum Summary) RunCard {
	return RunCard{
		TrajectoryID:                 sum.TrajectoryID,
		Runtime:                      sum.Runtime,
		EventCount:                   sum.EventCount,
		NodeCount:                    sum.NodeCount,
		LastTS:                       sum.LastTS,
		SealCreatedCount:             sum.SealCreatedCount,
		SealVerifiedOK:               sum.SealVerifiedOK,
		SealVerifiedFail:             sum.SealVerifiedFail,
		ExportsOK:                    sum.ExportsOK,
		ImportsOK:                    sum.ImportsOK,
		TokensAvoidedEstimated:       copyInt(sum.Economy.LifetimeTokensAvoidedEstimated),
		LatestTokensAvoidedEstimated: copyInt(sum.Economy.TokensAvoidedEstimated),
		ProjectionHits:               sum.Economy.ProjectionHits,
		RawCharLen:                   copyInt(sum.RawCharLen),
		ProjectedCharLen:             copyInt(sum.ProjectedCharLen),
		PromptTokens:                 copyInt(sum.PromptTokens),
		CompletionTokens:             copyInt(sum.CompletionTokens),
		Model:                        sum.Model,
	}
}
