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

package protection

import (
	"context"
	"testing"

	"github.com/harness/gitness/app/services/codeowners"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/stretchr/testify/require"
)

func TestDefPullReq_MergeVerify_AdaptiveCodeOwners(t *testing.T) {
	owner := func(id int64, decision enum.PullReqReviewDecision, sha string) codeowners.UserEvaluation {
		return codeowners.UserEvaluation{
			Owner:          types.PrincipalInfo{ID: id},
			ReviewDecision: decision,
			ReviewSHA:      sha,
		}
	}
	pending := func(id int64) codeowners.UserEvaluation {
		return owner(id, enum.PullReqReviewDecisionPending, "")
	}
	notNeeded := func(ids ...int64) map[int64]CodeOwnerNotNeeded {
		m := make(map[int64]CodeOwnerNotNeeded, len(ids))
		for _, id := range ids {
			m[id] = CodeOwnerNotNeeded{Reason: "docs typo"}
		}
		return m
	}
	adaptive := DefReviewers{CodeOwnersMode: enum.CodeOwnersModeAdaptive}
	strict := DefReviewers{CodeOwnersMode: enum.CodeOwnersModeStrict}
	legacy := DefReviewers{RequestCodeOwners: true}
	requireOwners := DefApprovals{RequireCodeOwners: true}
	docsPending := func(incomplete bool) *codeowners.Evaluation {
		return &codeowners.Evaluation{
			Incomplete: incomplete,
			EvaluationEntries: []codeowners.EvaluationEntry{
				{Pattern: "docs", UserEvaluations: []codeowners.UserEvaluation{pending(1)}},
			},
		}
	}

	tests := []struct {
		name       string
		def        DefPullReq
		eval       *codeowners.Evaluation
		notNeeded  map[int64]CodeOwnerNotNeeded
		wantCodes  []string
		wantWaived []string
	}{
		{
			name:       "adaptive waives a not needed owner",
			def:        DefPullReq{Approvals: requireOwners, Reviewers: adaptive},
			eval:       docsPending(false),
			notNeeded:  notNeeded(1),
			wantWaived: []string{"docs"},
		},
		{
			name:      "strict ignores the decision",
			def:       DefPullReq{Approvals: requireOwners, Reviewers: strict},
			eval:      docsPending(false),
			notNeeded: notNeeded(1),
			wantCodes: []string{codePullReqApprovalReqCodeOwnersNoApproval},
		},
		{
			name:      "legacy rule without mode ignores the decision",
			def:       DefPullReq{Approvals: requireOwners, Reviewers: legacy},
			eval:      docsPending(false),
			notNeeded: notNeeded(1),
			wantCodes: []string{codePullReqApprovalReqCodeOwnersNoApproval},
		},
		{
			name:      "missing decision keeps the owner required",
			def:       DefPullReq{Approvals: requireOwners, Reviewers: adaptive},
			eval:      docsPending(false),
			notNeeded: nil,
			wantCodes: []string{codePullReqApprovalReqCodeOwnersNoApproval},
		},
		{
			name: "one needed owner keeps the entry required",
			def:  DefPullReq{Approvals: requireOwners, Reviewers: adaptive},
			eval: &codeowners.Evaluation{EvaluationEntries: []codeowners.EvaluationEntry{
				{Pattern: "docs", UserEvaluations: []codeowners.UserEvaluation{pending(1), pending(2)}},
			}},
			notNeeded: notNeeded(1),
			wantCodes: []string{codePullReqApprovalReqCodeOwnersNoApproval},
		},
		{
			name:      "incomplete evaluation keeps the owner required",
			def:       DefPullReq{Approvals: requireOwners, Reviewers: adaptive},
			eval:      docsPending(true),
			notNeeded: notNeeded(1),
			wantCodes: []string{codePullReqApprovalReqCodeOwnersNoApproval},
		},
		{
			name: "a change request still blocks",
			def:  DefPullReq{Approvals: requireOwners, Reviewers: adaptive},
			eval: &codeowners.Evaluation{EvaluationEntries: []codeowners.EvaluationEntry{
				{Pattern: "docs", UserEvaluations: []codeowners.UserEvaluation{
					owner(1, enum.PullReqReviewDecisionChangeReq, "abc"),
				}},
			}},
			notNeeded: notNeeded(1),
			wantCodes: []string{codePullReqApprovalReqCodeOwnersChangeRequested},
		},
		{
			name: "an entry without owners is not waived",
			def:  DefPullReq{Approvals: requireOwners, Reviewers: adaptive},
			eval: &codeowners.Evaluation{EvaluationEntries: []codeowners.EvaluationEntry{
				{Pattern: "data"},
			}},
			notNeeded: notNeeded(1),
			wantCodes: []string{codePullReqApprovalReqCodeOwnersNoApproval},
		},
		{
			name: "a group is waived only if all members are not needed",
			def:  DefPullReq{Approvals: requireOwners, Reviewers: adaptive},
			eval: &codeowners.Evaluation{EvaluationEntries: []codeowners.EvaluationEntry{
				{Pattern: "a", UserGroupEvaluations: []codeowners.UserGroupEvaluation{
					{Members: []types.PrincipalInfo{{ID: 1}, {ID: 2}}},
				}},
				{Pattern: "b", UserGroupEvaluations: []codeowners.UserGroupEvaluation{
					{Members: []types.PrincipalInfo{{ID: 1}, {ID: 3}}},
				}},
				{Pattern: "c", UserGroupEvaluations: []codeowners.UserGroupEvaluation{{}}},
			}},
			notNeeded: notNeeded(1, 2),
			wantCodes: []string{
				codePullReqApprovalReqCodeOwnersNoApproval,
				codePullReqApprovalReqCodeOwnersNoApproval,
			},
			wantWaived: []string{"a"},
		},
		{
			name: "latest commit approval is waived too",
			def: DefPullReq{
				Approvals: DefApprovals{RequireCodeOwners: true, RequireLatestCommit: true},
				Reviewers: adaptive,
			},
			eval: &codeowners.Evaluation{EvaluationEntries: []codeowners.EvaluationEntry{
				{Pattern: "docs", UserEvaluations: []codeowners.UserEvaluation{
					owner(1, enum.PullReqReviewDecisionApproved, "old"),
				}},
			}},
			notNeeded:  notNeeded(1),
			wantWaived: []string{"docs"},
		},
		{
			name: "rule that doesn't require code owners reports nothing",
			def:  DefPullReq{Reviewers: adaptive},
			eval: &codeowners.Evaluation{EvaluationEntries: []codeowners.EvaluationEntry{
				{Pattern: "docs", UserEvaluations: []codeowners.UserEvaluation{pending(1)}},
			}},
			notNeeded: notNeeded(1),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, violations, err := tt.def.MergeVerify(context.Background(), MergeVerifyInput{
				PullReq:             &types.PullReq{SourceSHA: "abc"},
				CodeOwners:          tt.eval,
				CodeOwnersNotNeeded: tt.notNeeded,
				Method:              enum.MergeMethodMerge,
			})
			require.NoError(t, err)

			var codes []string
			for _, rv := range violations {
				for _, v := range rv.Violations {
					codes = append(codes, v.Code)
				}
			}
			require.Equal(t, tt.wantCodes, codes)

			var waived []string
			for _, w := range out.WaivedCodeOwners {
				waived = append(waived, w.Pattern)
			}
			require.Equal(t, tt.wantWaived, waived)
		})
	}
}
