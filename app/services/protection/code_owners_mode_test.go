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
	"encoding/json"
	"fmt"
	"testing"

	"github.com/harness/gitness/app/services/codeowners"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/stretchr/testify/require"
)

func TestDefReviewers_CodeOwnersMode(t *testing.T) {
	tests := []struct {
		name     string
		in       DefReviewers
		wantMode enum.CodeOwnersMode
		wantFlag bool
		wantErr  bool
	}{
		{"legacy unset is off", DefReviewers{}, enum.CodeOwnersModeOff, false, false},
		{"legacy true is strict", DefReviewers{RequestCodeOwners: true}, enum.CodeOwnersModeStrict, true, false},
		{"mode off", DefReviewers{CodeOwnersMode: enum.CodeOwnersModeOff}, enum.CodeOwnersModeOff, false, false},
		{"mode strict sets flag", DefReviewers{CodeOwnersMode: enum.CodeOwnersModeStrict},
			enum.CodeOwnersModeStrict, true, false},
		{"mode adaptive sets flag", DefReviewers{CodeOwnersMode: enum.CodeOwnersModeAdaptive},
			enum.CodeOwnersModeAdaptive, true, false},
		{"adaptive with flag", DefReviewers{RequestCodeOwners: true, CodeOwnersMode: enum.CodeOwnersModeAdaptive},
			enum.CodeOwnersModeAdaptive, true, false},
		{"off conflicts with flag", DefReviewers{RequestCodeOwners: true, CodeOwnersMode: enum.CodeOwnersModeOff},
			"", false, true},
		{"unknown mode", DefReviewers{CodeOwnersMode: "sometimes"}, "", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := tt.in
			err := v.Sanitize()
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantMode, v.CodeOwnersMode)
			require.Equal(t, tt.wantFlag, v.RequestCodeOwners)
		})
	}
}

func TestDefReviewers_EffectiveModeWithoutSanitize(t *testing.T) {
	require.Equal(t, enum.CodeOwnersModeStrict, (&DefReviewers{RequestCodeOwners: true}).EffectiveCodeOwnersMode())
	require.Equal(t, enum.CodeOwnersModeOff, (&DefReviewers{}).EffectiveCodeOwnersMode())
}

func TestPreserveCodeOwnersMode(t *testing.T) {
	stored := json.RawMessage(
		`{"pullreq":{"reviewers":{"request_code_owners":true,"code_owners_mode":"adaptive"},"merge":{}}}`)

	tests := []struct {
		name     string
		oldDef   json.RawMessage
		newDef   string
		wantMode string
	}{
		{"old client writes back the flag", stored,
			`{"pullreq":{"reviewers":{"request_code_owners":true},"merge":{}}}`, "adaptive"},
		{"explicit mode wins", stored,
			`{"pullreq":{"reviewers":{"request_code_owners":true,"code_owners_mode":"strict"}}}`, "strict"},
		{"flag turned off", stored,
			`{"pullreq":{"reviewers":{"request_code_owners":false}}}`, ""},
		{"reviewers dropped", stored, `{"pullreq":{"merge":{}}}`, ""},
		{"stored strict is not rewritten",
			json.RawMessage(`{"pullreq":{"reviewers":{"request_code_owners":true,"code_owners_mode":"strict"}}}`),
			`{"pullreq":{"reviewers":{"request_code_owners":true}}}`, ""},
		{"legacy stored rule", json.RawMessage(`{"pullreq":{"reviewers":{"request_code_owners":true}}}`),
			`{"pullreq":{"reviewers":{"request_code_owners":true}}}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := PreserveCodeOwnersMode(tt.oldDef, json.RawMessage(tt.newDef))
			var got struct {
				PullReq struct {
					Reviewers struct {
						Mode string `json:"code_owners_mode"`
					} `json:"reviewers"`
				} `json:"pullreq"`
			}
			require.NoError(t, json.Unmarshal(out, &got))
			require.Equal(t, tt.wantMode, got.PullReq.Reviewers.Mode)
		})
	}

	t.Run("other fields are kept", func(t *testing.T) {
		out := PreserveCodeOwnersMode(stored,
			json.RawMessage(`{"bypass":{"repo_owners":true},"pullreq":{`+
				`"reviewers":{"request_code_owners":true},"merge":{"delete_branch":true}}}`))
		require.JSONEq(t, `{"bypass":{"repo_owners":true},"pullreq":{"reviewers":{"request_code_owners":true,`+
			`"code_owners_mode":"adaptive"},"merge":{"delete_branch":true}}}`, string(out))
	})

	t.Run("uninterpretable definitions are returned as is", func(t *testing.T) {
		for name, def := range map[string][2]string{
			"stored definition is not json": {`{not json`, `{"pullreq":{"reviewers":{"request_code_owners":true}}}`},
			"stored pullreq is not an object": {
				`{"pullreq":1}`, `{"pullreq":{"reviewers":{"request_code_owners":true}}}`,
			},
			"stored reviewers not an object": {`{"pullreq":{"reviewers":1}}`, `{"pullreq":{}}`},
			"stored mode is not a string": {
				`{"pullreq":{"reviewers":{"code_owners_mode":5}}}`,
				`{"pullreq":{"reviewers":{"request_code_owners":true}}}`,
			},
			"new pullreq is not an object": {string(stored), `{"pullreq":"x"}`},
			"new reviewers not an object":  {string(stored), `{"pullreq":{"reviewers":"x"}}`},
			"new flag is not a bool": {
				string(stored), `{"pullreq":{"reviewers":{"request_code_owners":"yes"}}}`,
			},
		} {
			t.Run(name, func(t *testing.T) {
				in := json.RawMessage(def[1])
				require.Equal(t, def[1], string(PreserveCodeOwnersMode(json.RawMessage(def[0]), in)))
			})
		}
	})

	t.Run("invalid json is returned as is", func(t *testing.T) {
		in := json.RawMessage(`{not json`)
		require.Equal(t, string(in), string(PreserveCodeOwnersMode(stored, in)))
	})
}

func TestRuleSet_GetCodeOwnersMode(t *testing.T) {
	ruleDef := func(id int, pattern, reviewers string) types.RuleInfoInternal {
		return types.RuleInfoInternal{
			RuleInfo: types.RuleInfo{
				ID:         int64(id),
				Identifier: fmt.Sprintf("rule%d", id),
				Type:       TypeBranch,
				State:      enum.RuleStateActive,
			},
			Pattern:    []byte(pattern),
			Definition: []byte(fmt.Sprintf(`{"pullreq":{"reviewers":%s}}`, reviewers)),
			RepoTarget: emptyRepoTarget,
		}
	}
	const all = `{"default":true}`

	tests := []struct {
		name  string
		rules []types.RuleInfoInternal
		want  enum.CodeOwnersMode
	}{
		{"no rules", nil, enum.CodeOwnersModeOff},
		{"legacy flag is strict", []types.RuleInfoInternal{ruleDef(1, all, `{"request_code_owners":true}`)},
			enum.CodeOwnersModeStrict},
		{"legacy rule without flag is off", []types.RuleInfoInternal{ruleDef(1, all, `{}`)}, enum.CodeOwnersModeOff},
		{"adaptive", []types.RuleInfoInternal{ruleDef(1, all, `{"code_owners_mode":"adaptive"}`)},
			enum.CodeOwnersModeAdaptive},
		{"strict wins over adaptive", []types.RuleInfoInternal{
			ruleDef(1, all, `{"code_owners_mode":"strict"}`),
			ruleDef(2, all, `{"code_owners_mode":"adaptive"}`),
		}, enum.CodeOwnersModeStrict},
		{"strict wins regardless of order", []types.RuleInfoInternal{
			ruleDef(1, all, `{"code_owners_mode":"adaptive"}`),
			ruleDef(2, all, `{"code_owners_mode":"strict"}`),
		}, enum.CodeOwnersModeStrict},
		{"strict wins over off", []types.RuleInfoInternal{
			ruleDef(1, all, `{"code_owners_mode":"off"}`),
			ruleDef(2, all, `{"code_owners_mode":"strict"}`),
		}, enum.CodeOwnersModeStrict},
		{"rule of another branch is ignored", []types.RuleInfoInternal{
			ruleDef(1, `{"include":["feature/**"]}`, `{"code_owners_mode":"adaptive"}`),
		}, enum.CodeOwnersModeOff},
	}

	m := NewManager(nil)
	require.NoError(t, m.Register(TypeBranch, func() Definition { return &Branch{} }))
	in := CodeOwnersModeInput{Repo: &types.RepositoryCore{ID: 1, DefaultBranch: "main"}, TargetBranch: "main"}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := branchRuleSet{rules: tt.rules, manager: m}.GetCodeOwnersMode(in)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestRuleSet_HasCodeOwnersModeRule(t *testing.T) {
	ruleDef := func(pattern string) types.RuleInfoInternal {
		return types.RuleInfoInternal{
			RuleInfo: types.RuleInfo{
				ID:         1,
				Identifier: "rule1",
				Type:       TypeBranch,
				State:      enum.RuleStateActive,
			},
			Pattern:    []byte(pattern),
			Definition: []byte(`{"pullreq":{"reviewers":{"code_owners_mode":"off"}}}`),
			RepoTarget: emptyRepoTarget,
		}
	}

	tests := []struct {
		name  string
		rules []types.RuleInfoInternal
		want  bool
	}{
		{"no rules", nil, false},
		{"rule of another branch", []types.RuleInfoInternal{ruleDef(`{"include":["feature/**"]}`)}, false},
		{"rule that sets off matches", []types.RuleInfoInternal{ruleDef(`{"default":true}`)}, true},
	}

	m := NewManager(nil)
	require.NoError(t, m.Register(TypeBranch, func() Definition { return &Branch{} }))
	in := CodeOwnersModeInput{Repo: &types.RepositoryCore{ID: 1, DefaultBranch: "main"}, TargetBranch: "main"}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := branchRuleSet{rules: tt.rules, manager: m}.HasCodeOwnersModeRule(in)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestRebuildDefinition_InvalidDefinitionIsReturnedAsIs(t *testing.T) {
	def := json.RawMessage(`[1,2]`)
	out := rebuildDefinition(def, map[string]json.RawMessage{}, map[string]json.RawMessage{})
	require.Equal(t, string(def), string(out))
}

func TestReviewersOf(t *testing.T) {
	reviewers, pullReq, ok := reviewersOf(json.RawMessage(`{}`))
	require.True(t, ok)
	require.Empty(t, reviewers)
	require.Empty(t, pullReq)

	_, _, ok = reviewersOf(json.RawMessage(`{"pullreq":[]}`))
	require.False(t, ok)

	_, _, ok = reviewersOf(json.RawMessage(`{"pullreq":{"reviewers":[]}}`))
	require.False(t, ok)
}

// Strict wins GetCodeOwnersMode, so the agent produces no decisions. Even if decisions exist, a strict rule on the
// same branch keeps requiring the owners and nothing is reported as waived.
func TestBranchRuleSet_MergeVerify_StrictRuleIsNotWeakenedByAdaptive(t *testing.T) {
	ruleWithMode := func(id int, mode string) types.RuleInfoInternal {
		return types.RuleInfoInternal{
			RuleInfo: types.RuleInfo{
				ID:         int64(id),
				Identifier: mode,
				Type:       TypeBranch,
				State:      enum.RuleStateActive,
			},
			Pattern: []byte(`{"default":true}`),
			Definition: []byte(fmt.Sprintf(
				`{"pullreq":{"approvals":{"require_code_owners":true},"reviewers":{"code_owners_mode":%q}}}`, mode)),
			RepoTarget: emptyRepoTarget,
		}
	}

	m := NewManager(nil)
	require.NoError(t, m.Register(TypeBranch, func() Definition { return &Branch{} }))

	in := MergeVerifyInput{
		TargetRepo: &types.RepositoryCore{ID: 1, Path: "space/repo", DefaultBranch: "main"},
		PullReq:    &types.PullReq{TargetBranch: "main", SourceSHA: "abc"},
		Method:     enum.MergeMethodMerge,
		CodeOwners: &codeowners.Evaluation{EvaluationEntries: []codeowners.EvaluationEntry{{
			Pattern: "docs",
			UserEvaluations: []codeowners.UserEvaluation{{
				Owner:          types.PrincipalInfo{ID: 1},
				ReviewDecision: enum.PullReqReviewDecisionPending,
			}},
		}}},
		CodeOwnersNotNeeded: map[int64]CodeOwnerNotNeeded{1: {Reason: "docs typo"}},
	}
	modeIn := CodeOwnersModeInput{Repo: in.TargetRepo, TargetBranch: "main"}

	t.Run("adaptive and strict", func(t *testing.T) {
		set := branchRuleSet{rules: []types.RuleInfoInternal{
			ruleWithMode(1, "strict"), ruleWithMode(2, "adaptive"),
		}, manager: m}

		mode, err := set.GetCodeOwnersMode(modeIn)
		require.NoError(t, err)
		require.Equal(t, enum.CodeOwnersModeStrict, mode)

		out, violations, err := set.MergeVerify(context.Background(), in)
		require.NoError(t, err)

		require.Len(t, violations, 1, "only the strict rule reports the owner")
		require.Equal(t, "strict", violations[0].Rule.Identifier)
		require.Equal(t, codePullReqApprovalReqCodeOwnersNoApproval, violations[0].Violations[0].Code)

		require.Empty(t, out.WaivedCodeOwners, "a strict rule keeps requiring the owner, so nothing is reported as waived")
	})

	t.Run("adaptive alone", func(t *testing.T) {
		set := branchRuleSet{rules: []types.RuleInfoInternal{ruleWithMode(1, "adaptive")}, manager: m}

		out, violations, err := set.MergeVerify(context.Background(), in)
		require.NoError(t, err)
		require.Empty(t, violations)
		require.Len(t, out.WaivedCodeOwners, 1, "an adaptive rule alone waives the owner")
		require.Equal(t, "adaptive", out.WaivedCodeOwners[0].RuleIdentifier)
	})
}
