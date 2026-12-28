// Copyright 2026 Harness, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package merge

import (
	"context"
	"errors"
	"testing"

	"github.com/harness/gitness/app/services/codeowners"
	"github.com/harness/gitness/app/services/protection"
	"github.com/harness/gitness/app/store"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/stretchr/testify/require"
)

type fakeSuggestionStore struct {
	store.PullReqReviewerSuggestionStore
	suggestions []*types.PullReqReviewerSuggestion
	err         error
}

func (f fakeSuggestionStore) ListBySource(
	context.Context, int64, enum.ReviewerSuggestionSource,
) ([]*types.PullReqReviewerSuggestion, error) {
	return f.suggestions, f.err
}

func TestService_codeOwnersNotNeeded(t *testing.T) {
	const sha = "abc"
	pr := &types.PullReq{ID: 1, SourceSHA: sha}
	notNeeded := func(id int64, mutate func(*types.PullReqReviewerSuggestion)) *types.PullReqReviewerSuggestion {
		sg := &types.PullReqReviewerSuggestion{
			PullReqID:   1,
			PrincipalID: id,
			Kind:        enum.ReviewerSuggestionKindNotNeeded,
			Reason:      "docs typo",
			CommitSHA:   sha,
			Source:      enum.ReviewerSuggestionSourceCodeOwners,
		}
		if mutate != nil {
			mutate(sg)
		}
		return sg
	}

	tests := []struct {
		name        string
		suggestions []*types.PullReqReviewerSuggestion
		err         error
		want        []int64
	}{
		{"current decision counts", []*types.PullReqReviewerSuggestion{notNeeded(1, nil)}, nil, []int64{1}},
		{"required is not a waiver", []*types.PullReqReviewerSuggestion{
			notNeeded(1, func(s *types.PullReqReviewerSuggestion) { s.Kind = enum.ReviewerSuggestionKindRequired }),
		}, nil, nil},
		{"stale decision is ignored", []*types.PullReqReviewerSuggestion{
			notNeeded(1, func(s *types.PullReqReviewerSuggestion) { s.Stale = true }),
		}, nil, nil},
		{"dismissed decision is ignored", []*types.PullReqReviewerSuggestion{
			notNeeded(1, func(s *types.PullReqReviewerSuggestion) { s.Dismissed = true }),
		}, nil, nil},
		{"decision for an older commit is ignored", []*types.PullReqReviewerSuggestion{
			notNeeded(1, func(s *types.PullReqReviewerSuggestion) { s.CommitSHA = "old" }),
		}, nil, nil},
		{"decision without a commit is ignored", []*types.PullReqReviewerSuggestion{
			notNeeded(1, func(s *types.PullReqReviewerSuggestion) { s.CommitSHA = "" }),
		}, nil, nil},
		{"a load error means no decisions", nil, errors.New("db down"), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &Service{suggestionStore: fakeSuggestionStore{suggestions: tt.suggestions, err: tt.err}}

			got := svc.codeOwnersNotNeeded(context.Background(), pr)

			var ids []int64
			for id, d := range got {
				ids = append(ids, id)
				require.Equal(t, "docs typo", d.Reason)
			}
			require.ElementsMatch(t, tt.want, ids)
		})
	}
}

type fakeModeRules struct {
	protection.BranchProtection
	mode enum.CodeOwnersMode
	err  error
}

func (f fakeModeRules) GetCodeOwnersMode(protection.CodeOwnersModeInput) (enum.CodeOwnersMode, error) {
	return f.mode, f.err
}

func TestService_codeOwnersNotNeededFor(t *testing.T) {
	pr := &types.PullReq{ID: 1, SourceSHA: "abc", TargetBranch: "main"}
	in := CheckRulesInput{TargetRepo: &types.RepositoryCore{ID: 1}, PullReq: pr}
	entries := &codeowners.Evaluation{EvaluationEntries: []codeowners.EvaluationEntry{{Pattern: "docs"}}}
	suggestions := []*types.PullReqReviewerSuggestion{{
		PrincipalID: 1, Kind: enum.ReviewerSuggestionKindNotNeeded, CommitSHA: "abc", Reason: "docs typo",
	}}

	tests := []struct {
		name       string
		rules      fakeModeRules
		evaluation *codeowners.Evaluation
		wantLoaded bool
	}{
		{"adaptive loads the decisions", fakeModeRules{mode: enum.CodeOwnersModeAdaptive}, entries, true},
		{"strict skips the query", fakeModeRules{mode: enum.CodeOwnersModeStrict}, entries, false},
		{"off skips the query", fakeModeRules{mode: enum.CodeOwnersModeOff}, entries, false},
		{"no evaluation skips the query", fakeModeRules{mode: enum.CodeOwnersModeAdaptive}, nil, false},
		{"no entries skips the query", fakeModeRules{mode: enum.CodeOwnersModeAdaptive}, &codeowners.Evaluation{}, false},
		{"a mode error means no decisions", fakeModeRules{err: errors.New("boom")}, entries, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &Service{suggestionStore: fakeSuggestionStore{suggestions: suggestions}}

			got := svc.codeOwnersNotNeededFor(context.Background(), tt.rules, in, tt.evaluation)

			if tt.wantLoaded {
				require.Contains(t, got, int64(1))
			} else {
				require.Empty(t, got)
			}
		})
	}
}
