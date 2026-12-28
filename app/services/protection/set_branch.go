// Copyright 2023 Harness, Inc.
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
	"fmt"

	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"golang.org/x/exp/constraints"
	"golang.org/x/exp/slices"
)

type branchRuleSet struct {
	rules   []types.RuleInfoInternal
	manager *Manager
}

var (
	_ BranchProtection = branchRuleSet{} // ensure that ruleSet implements the BranchProtection interface.
)

func (s branchRuleSet) MergeVerify(
	ctx context.Context,
	in MergeVerifyInput,
) (MergeVerifyOutput, []types.RuleViolations, error) {
	var out MergeVerifyOutput
	var violations []types.RuleViolations

	out.AllowedMethods = slices.Clone(enum.MergeMethods)

	modeIn := CodeOwnersModeInput{Repo: in.TargetRepo, TargetBranch: in.PullReq.TargetBranch}
	effectiveMode := enum.CodeOwnersModeOff

	err := s.forEachRuleMatchBranch(
		in.TargetRepo.ID,
		in.TargetRepo.Path,
		in.TargetRepo.DefaultBranch,
		in.PullReq.TargetBranch,
		func(r *types.RuleInfoInternal, p BranchProtection) error {
			rOut, rVs, err := p.MergeVerify(ctx, in)

			if err != nil {
				return err
			}

			mode, err := p.GetCodeOwnersMode(modeIn)
			if err != nil {
				return err
			}
			if codeOwnersModeRank(mode) > codeOwnersModeRank(effectiveMode) {
				effectiveMode = mode
			}

			// combine output across rules
			violations = append(violations, backFillRule(rVs, r.RuleInfo)...)
			out.AllowedMethods = intersectSorted(out.AllowedMethods, rOut.AllowedMethods)
			out.DeleteSourceBranch = out.DeleteSourceBranch || rOut.DeleteSourceBranch
			out.MinimumRequiredApprovalsCount = maxInt(out.MinimumRequiredApprovalsCount, rOut.MinimumRequiredApprovalsCount)
			out.MinimumRequiredApprovalsCountLatest = maxInt(out.MinimumRequiredApprovalsCountLatest, rOut.MinimumRequiredApprovalsCountLatest) //nolint:lll
			out.RequiresCodeOwnersApproval = out.RequiresCodeOwnersApproval || rOut.RequiresCodeOwnersApproval
			out.RequiresCodeOwnersApprovalLatest = out.RequiresCodeOwnersApprovalLatest || rOut.RequiresCodeOwnersApprovalLatest
			out.RequiresCommentResolution = out.RequiresCommentResolution || rOut.RequiresCommentResolution
			out.RequiresTargetIsAncestor = out.RequiresTargetIsAncestor || rOut.RequiresTargetIsAncestor
			out.RequiresNoChangeRequests = out.RequiresNoChangeRequests || rOut.RequiresNoChangeRequests
			out.RequiresDifferentReviewerThanLastPush = out.RequiresDifferentReviewerThanLastPush ||
				rOut.RequiresDifferentReviewerThanLastPush
			out.RequiresBypassMessage = out.RequiresBypassMessage || rOut.RequiresBypassMessage
			out.DefaultReviewerApprovals = append(out.DefaultReviewerApprovals, rOut.DefaultReviewerApprovals...)
			out.RequiresMergeQueue = out.RequiresMergeQueue || rOut.RequiresMergeQueue
			for _, w := range rOut.WaivedCodeOwners {
				w.RuleIdentifier = r.Identifier
				out.WaivedCodeOwners = append(out.WaivedCodeOwners, w)
			}

			return nil
		})
	if err != nil {
		return out, nil, fmt.Errorf("failed to process each rule in ruleSet: %w", err)
	}

	// A strict rule keeps requiring every owner, so nothing is waived for the pull request as a whole.
	if effectiveMode == enum.CodeOwnersModeStrict {
		out.WaivedCodeOwners = nil
	}

	return out, violations, nil
}

func (s branchRuleSet) RequiredChecks(
	ctx context.Context,
	in RequiredChecksInput,
) (RequiredChecksOutput, error) {
	requiredIDMap := map[string]struct{}{}
	bypassableIDMap := map[string]struct{}{}

	err := s.forEachRuleMatchBranch(
		in.Repo.ID,
		in.Repo.Path,
		in.Repo.DefaultBranch,
		in.PullReq.TargetBranch,
		func(_ *types.RuleInfoInternal, p BranchProtection) error {
			out, err := p.RequiredChecks(ctx, in)
			if err != nil {
				return err
			}

			for reqCheckID := range out.RequiredIdentifiers {
				requiredIDMap[reqCheckID] = struct{}{}
				delete(bypassableIDMap, reqCheckID)
			}
			for reqCheckID := range out.BypassableIdentifiers {
				if _, ok := requiredIDMap[reqCheckID]; ok {
					continue
				}
				bypassableIDMap[reqCheckID] = struct{}{}
			}

			return nil
		})
	if err != nil {
		return RequiredChecksOutput{}, fmt.Errorf("failed to process each rule in ruleSet: %w", err)
	}

	return RequiredChecksOutput{
		RequiredIdentifiers:   requiredIDMap,
		BypassableIdentifiers: bypassableIDMap,
	}, nil
}

func (s branchRuleSet) GetMergeQueueSetup(in MergeQueueSetupInput) (MergeQueueSetup, error) {
	requiredIDMap := map[string]struct{}{}
	var out MergeQueueSetup

	err := s.forEachRuleMatchBranch(
		in.Repo.ID,
		in.Repo.Path,
		in.Repo.DefaultBranch,
		in.TargetBranch,
		func(_ *types.RuleInfoInternal, p BranchProtection) error {
			setup, err := p.GetMergeQueueSetup(in)
			if err != nil {
				return err
			}

			for _, id := range setup.RequiredChecks {
				requiredIDMap[id] = struct{}{}
			}

			if out.GroupSize == 0 || setup.GroupSize < out.GroupSize {
				out.GroupSize = setup.GroupSize
			}
			if out.ChecksConcurrency == 0 || setup.ChecksConcurrency < out.ChecksConcurrency {
				out.ChecksConcurrency = setup.ChecksConcurrency
			}
			if out.MaxCheckDurationSeconds == 0 || setup.MaxCheckDurationSeconds < out.MaxCheckDurationSeconds {
				out.MaxCheckDurationSeconds = setup.MaxCheckDurationSeconds
			}

			return nil
		})
	if err != nil {
		return MergeQueueSetup{}, fmt.Errorf("failed to process each rule in ruleSet: %w", err)
	}

	// At least one required check is necessary for the merge queue setup to be valid.
	if len(requiredIDMap) == 0 {
		return MergeQueueSetup{}, nil
	}

	out.RequiredChecks = make([]string, 0, len(requiredIDMap))
	for id := range requiredIDMap {
		out.RequiredChecks = append(out.RequiredChecks, id)
	}

	return out, nil
}

func (s branchRuleSet) GetDeleteSourceBranch(in DeleteSourceBranchInput) (bool, error) {
	var out bool

	err := s.forEachRuleMatchBranch(
		in.Repo.ID,
		in.Repo.Path,
		in.Repo.DefaultBranch,
		in.TargetBranch,
		func(_ *types.RuleInfoInternal, p BranchProtection) error {
			deleteSourceBranch, err := p.GetDeleteSourceBranch(in)
			if err != nil {
				return err
			}

			out = out || deleteSourceBranch

			return nil
		})
	if err != nil {
		return false, fmt.Errorf("failed to process each rule in ruleSet: %w", err)
	}

	return out, nil
}

// codeOwnersModeRank orders the modes by how restrictive they are.
func codeOwnersModeRank(mode enum.CodeOwnersMode) int {
	switch mode {
	case enum.CodeOwnersModeStrict:
		return 2
	case enum.CodeOwnersModeAdaptive:
		return 1
	case enum.CodeOwnersModeOff:
		return 0
	default:
		return 0
	}
}

// GetCodeOwnersMode returns the mode that decides whether the CODEOWNERS agent runs for a branch. Matching rules
// combine to the most restrictive mode (off < adaptive < strict), so a strict rule is never relaxed by an adaptive
// rule that overlaps it: with a strict rule present no decisions about the owners are produced and nothing is waived.
func (s branchRuleSet) GetCodeOwnersMode(in CodeOwnersModeInput) (enum.CodeOwnersMode, error) {
	out := enum.CodeOwnersModeOff

	err := s.forEachRuleMatchBranch(
		in.Repo.ID,
		in.Repo.Path,
		in.Repo.DefaultBranch,
		in.TargetBranch,
		func(_ *types.RuleInfoInternal, p BranchProtection) error {
			mode, err := p.GetCodeOwnersMode(in)
			if err != nil {
				return err
			}

			if codeOwnersModeRank(mode) > codeOwnersModeRank(out) {
				out = mode
			}

			return nil
		})
	if err != nil {
		return enum.CodeOwnersModeOff, fmt.Errorf("failed to process each rule in ruleSet: %w", err)
	}

	return out, nil
}

// HasCodeOwnersModeRule reports whether at least one rule matches the branch.
func (s branchRuleSet) HasCodeOwnersModeRule(in CodeOwnersModeInput) (bool, error) {
	matched := false

	err := s.forEachRuleMatchBranch(
		in.Repo.ID,
		in.Repo.Path,
		in.Repo.DefaultBranch,
		in.TargetBranch,
		func(_ *types.RuleInfoInternal, _ BranchProtection) error {
			matched = true
			return nil
		})
	if err != nil {
		return false, fmt.Errorf("failed to process each rule in ruleSet: %w", err)
	}

	return matched, nil
}

func (s branchRuleSet) MergeQueueBranchUpdateVerify(in MergeQueueBranchUpdateInput) ([]types.RuleViolations, error) {
	var violations []types.RuleViolations

	err := s.forEachRuleMatchBranch(
		in.Repo.ID,
		in.Repo.Path,
		in.Repo.DefaultBranch,
		in.TargetBranch,
		func(r *types.RuleInfoInternal, p BranchProtection) error {
			rVs, err := p.MergeQueueBranchUpdateVerify(in)
			if err != nil {
				return err
			}
			violations = append(violations, backFillRule(rVs, r.RuleInfo)...)
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("failed to process each rule in ruleSet: %w", err)
	}

	return violations, nil
}

func (s branchRuleSet) CreatePullReqVerify(
	ctx context.Context,
	in CreatePullReqVerifyInput,
) (CreatePullReqVerifyOutput, []types.RuleViolations, error) {
	var out CreatePullReqVerifyOutput
	var violations []types.RuleViolations

	err := s.forEachRuleMatchBranch(
		in.RepoID,
		in.RepoPath,
		in.DefaultBranch,
		in.TargetBranch,
		func(r *types.RuleInfoInternal, p BranchProtection) error {
			rOut, rVs, err := p.CreatePullReqVerify(ctx, in)
			if err != nil {
				return err
			}

			// combine output across rules
			violations = append(violations, backFillRule(rVs, r.RuleInfo)...)
			out.RequestCodeOwners = out.RequestCodeOwners || rOut.RequestCodeOwners
			out.DefaultReviewerIDs = append(out.DefaultReviewerIDs, rOut.DefaultReviewerIDs...)
			out.DefaultGroupReviewerIDs = append(out.DefaultGroupReviewerIDs, rOut.DefaultGroupReviewerIDs...)

			return nil
		})
	if err != nil {
		return out, nil, fmt.Errorf("failed to process each rule in ruleSet: %w", err)
	}

	out.DefaultReviewerIDs = deduplicateInt64Slice(out.DefaultReviewerIDs)
	out.DefaultGroupReviewerIDs = deduplicateInt64Slice(out.DefaultGroupReviewerIDs)

	return out, violations, nil
}

func (s branchRuleSet) RefChangeVerify(ctx context.Context, in RefChangeVerifyInput) ([]types.RuleViolations, error) {
	var violations []types.RuleViolations

	err := forEachRuleMatchRefs(
		s.manager,
		s.rules,
		in.Repo.ID,
		in.Repo.Path,
		in.Repo.DefaultBranch,
		in.RefNames,
		refChangeVerifyFunc(ctx, in, &violations),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to process each rule in ruleSet: %w", err)
	}

	return violations, nil
}

func (s branchRuleSet) UserIDs() ([]int64, error) {
	return collectIDs(s.manager, s.rules, UserIDGetter.UserIDs)
}

func (s branchRuleSet) UserGroupIDs() ([]int64, error) {
	return collectIDs(s.manager, s.rules, UserIDGetter.UserGroupIDs)
}

func (s branchRuleSet) forEachRuleMatchBranch(
	repoID int64,
	repoPath string,
	defaultBranch string,
	branchName string,
	fn func(r *types.RuleInfoInternal, p BranchProtection) error,
) error {
	for i := range s.rules {
		r := s.rules[i]

		matchedRepo, err := matchesRepo(r.RepoTarget, repoID, repoPath, r.SpacePath)
		if err != nil {
			return err
		}
		if !matchedRepo {
			continue
		}

		matchedRef, err := matchesRef(r.Pattern, defaultBranch, branchName)
		if err != nil {
			return err
		}
		if !matchedRef {
			continue
		}

		ruleDefinition, err := s.manager.FromJSON(r.Type, r.Definition, SanitizeLoose())
		if err != nil {
			return fmt.Errorf("forEachRuleMatchBranch: failed to parse ruleDefinition ID=%d Type=%s: %w",
				r.ID, r.Type, err)
		}

		branchProtection, ok := ruleDefinition.(BranchProtection)
		if !ok { // theoretically, should never happen
			return fmt.Errorf(
				"unexpected type for ruleDefinition: got %T, expected BranchProtection",
				ruleDefinition,
			)
		}

		err = fn(&r, branchProtection)
		if err != nil {
			return fmt.Errorf(
				"forEachRuleMatchBranch: failed to process rule ID=%d Type=%s: %w",
				r.ID, r.Type, err,
			)
		}
	}

	return nil
}

func backFillRule(vs []types.RuleViolations, rule types.RuleInfo) []types.RuleViolations {
	for i := range vs {
		vs[i].Rule = rule
	}
	return vs
}

// intersectSorted removed all elements of the "sliceA" that are not also in the "sliceB" slice.
// Assumes both slices are sorted.
func intersectSorted[T constraints.Ordered](sliceA, sliceB []T) []T {
	var idxA, idxB int
	for idxA < len(sliceA) && idxB < len(sliceB) {
		a, b := sliceA[idxA], sliceB[idxB]

		if a == b {
			idxA++
			continue
		}

		if a < b {
			sliceA = append(sliceA[:idxA], sliceA[idxA+1:]...)
			continue
		}

		idxB++
	}
	sliceA = sliceA[:idxA]

	return sliceA
}

func maxInt(a int, b int) int {
	if a > b {
		return a
	}
	return b
}

func deduplicateInt64Slice(slice []int64) []int64 {
	seen := make(map[int64]bool)
	result := []int64{}

	for _, val := range slice {
		if _, ok := seen[val]; ok {
			continue
		}

		seen[val] = true
		result = append(result, val)
	}

	return result
}
