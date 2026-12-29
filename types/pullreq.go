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

package types

import (
	"github.com/harness/gitness/git/sha"
	"github.com/harness/gitness/types/enum"

	"github.com/gotidy/ptr"
)

// PullReq represents a pull request.
type PullReq struct {
	ID                  int64  `json:"-"` // not returned, it's an internal field
	Version             int64  `json:"-"` // not returned, it's an internal field
	Number              int64  `json:"number"`
	RootSpaceID         int64  `json:"root_space_id"`
	RootSpaceIdentifier string `json:"root_space_identifier"`

	CreatedBy int64  `json:"-"` // not returned, because the author info is in the Author field
	Created   int64  `json:"created"`
	Updated   int64  `json:"updated"`
	Edited    int64  `json:"edited"` // TODO: Remove. Field Edited is equal to Updated
	Closed    *int64 `json:"closed,omitempty"`

	State    enum.PullReqState    `json:"state"`
	SubState enum.PullReqSubState `json:"substate"`
	IsDraft  bool                 `json:"is_draft"`

	// AutoAssignPending is true while the rule based reviewers (code owners and default
	// reviewers) still have to be assigned. It is set when a pull request is created as a draft and
	// cleared in the same transaction that assigns them, when the pull request first becomes ready.
	AutoAssignPending bool `json:"-"`

	CommentCount    int `json:"-"` // returned as "conversations" in the Stats
	UnresolvedCount int `json:"-"` // returned as "unresolved_count" in the Stats

	Title       string `json:"title"`
	Description string `json:"description"`

	SourceRepoID *int64 `json:"source_repo_id"`
	SourceBranch string `json:"source_branch"`
	SourceSHA    string `json:"source_sha"`

	// SourceSHAPushedBy is the ID of the principal whose push moved the source branch to SourceSHA.
	// It is updated together with SourceSHA, so the two are always consistent.
	// It is nil when the pusher is unknown, e.g. when SourceSHA was read from git on PR creation or reopen.
	SourceSHAPushedBy *int64 `json:"-"`

	TargetRepoID int64  `json:"target_repo_id"`
	TargetBranch string `json:"target_branch"`

	ActivitySeq int64 `json:"-"` // not returned, because it's a server's internal field

	MergedBy                *int64            `json:"-"` // not returned, because the merger info is in the Merger field
	Merged                  *int64            `json:"merged"`
	MergeMethod             *enum.MergeMethod `json:"merge_method"`
	MergeViolationsBypassed *bool             `json:"merge_violations_bypassed"`

	MergeTargetSHA *string `json:"merge_target_sha"`
	MergeBaseSHA   string  `json:"merge_base_sha"`
	MergeSHA       *string `json:"-"` // TODO: either remove or ensure it's being set (merge dry-run)

	MergeCheckStatus  enum.MergeCheckStatus `json:"merge_check_status"`
	MergeConflicts    []string              `json:"merge_conflicts,omitempty"`
	RebaseCheckStatus enum.MergeCheckStatus `json:"rebase_check_status"`
	RebaseConflicts   []string              `json:"rebase_conflicts,omitempty"`

	Author PrincipalInfo  `json:"author"`
	Merger *PrincipalInfo `json:"merger"`
	Stats  PullReqStats   `json:"stats"`

	Labels       []*LabelPullReqAssignmentInfo `json:"labels,omitempty"`
	CheckSummary *CheckCountSummary            `json:"check_summary,omitempty"`
	Rules        []RuleInfo                    `json:"rules,omitempty"`
	Watching     *bool                         `json:"watching,omitempty"` // only set for a single PR fetch

	Type *enum.PullReqType `json:"pullreq_type,omitempty"`

	SourceRepo *RepositoryCore `json:"source_repo,omitempty"`
}

func (pr *PullReq) UpdateMergeOutcome(method enum.MergeMethod, conflictFiles []string) {
	switch method {
	case enum.MergeMethodMerge, enum.MergeMethodSquash:
		if len(conflictFiles) > 0 {
			pr.MergeCheckStatus = enum.MergeCheckStatusConflict
			pr.MergeConflicts = conflictFiles
		} else {
			pr.MergeCheckStatus = enum.MergeCheckStatusMergeable
			pr.MergeConflicts = nil
		}
	case enum.MergeMethodRebase:
		if len(conflictFiles) > 0 {
			pr.RebaseCheckStatus = enum.MergeCheckStatusConflict
			pr.RebaseConflicts = conflictFiles
		} else {
			pr.RebaseCheckStatus = enum.MergeCheckStatusMergeable
			pr.RebaseConflicts = nil
		}
	case enum.MergeMethodFastForward:
		// fast-forward merge can't have conflicts
	}
}

// IsLinked returns true if the pull request is mirrored from an external SCM provider.
func (pr *PullReq) IsLinked() bool {
	return pr.Type != nil && *pr.Type == enum.PullReqTypeLinked
}

func (pr *PullReq) MarkAsMergeUnchecked() {
	pr.MergeCheckStatus = enum.MergeCheckStatusUnchecked
	pr.MergeConflicts = nil
	pr.RebaseCheckStatus = enum.MergeCheckStatusUnchecked
	pr.RebaseConflicts = nil
}

func (pr *PullReq) MarkAsMergeable() {
	pr.MergeCheckStatus = enum.MergeCheckStatusMergeable
	pr.MergeConflicts = nil
}

func (pr *PullReq) MarkAsRebaseable() {
	pr.RebaseCheckStatus = enum.MergeCheckStatusMergeable
	pr.RebaseConflicts = nil
}

func (pr *PullReq) MarkAsMerged() {
	pr.MergeCheckStatus = enum.MergeCheckStatusMergeable
	pr.MergeConflicts = nil
	pr.RebaseCheckStatus = enum.MergeCheckStatusMergeable
	pr.RebaseConflicts = nil
}

// DiffStats holds summary of changes in git:
// total number of commits, number modified files and number of line changes.
type DiffStats struct {
	Commits      *int64 `json:"commits,omitempty"`
	FilesChanged *int64 `json:"files_changed,omitempty"`
	Additions    *int64 `json:"additions,omitempty"`
	Deletions    *int64 `json:"deletions,omitempty"`
}

func NewDiffStats(commitCount, fileCount, additions, deletions int) DiffStats {
	return DiffStats{
		Commits:      ptr.Int64(int64(commitCount)),
		FilesChanged: ptr.Int64(int64(fileCount)),
		Additions:    ptr.Int64(int64(additions)),
		Deletions:    ptr.Int64(int64(deletions)),
	}
}

// PullReqStats shows Diff statistics and number of conversations.
type PullReqStats struct {
	DiffStats
	Conversations   int `json:"conversations,omitempty"`
	UnresolvedCount int `json:"unresolved_count,omitempty"`
}

// PullReqFilter stores pull request query parameters.
type PullReqFilter struct {
	Page               int                          `json:"page"`
	Size               int                          `json:"size"`
	Query              string                       `json:"query"`
	CreatedBy          []int64                      `json:"created_by"`
	SourceRepoID       int64                        `json:"-"` // caller should use source_repo_ref
	SourceRepoRef      string                       `json:"source_repo_ref"`
	SourceBranch       string                       `json:"source_branch"`
	SourceSHA          sha.SHA                      `json:"source_sha"`
	TargetRepoID       int64                        `json:"-"`
	TargetBranch       string                       `json:"target_branch"`
	States             []enum.PullReqState          `json:"state"`
	SubStates          []enum.PullReqSubState       `json:"sub_state"`
	IsDraft            *bool                        `json:"is_draft"`
	Sort               enum.PullReqSort             `json:"sort"`
	Order              enum.Order                   `json:"order"`
	LabelID            []int64                      `json:"label_id"`
	ValueID            []int64                      `json:"value_id"`
	CommenterID        int64                        `json:"commenter_id"`
	ReviewerID         int64                        `json:"reviewer_id"`
	ReviewDecisions    []enum.PullReqReviewDecision `json:"review_decisions"`
	MentionedID        int64                        `json:"mentioned_id"`
	ExcludeDescription bool                         `json:"exclude_description"`
	MergeCheckStatus   *enum.MergeCheckStatus       `json:"merge_check_status,omitempty"`
	RebaseCheckStatus  *enum.MergeCheckStatus       `json:"rebase_check_status,omitempty"`
	CreatedFilter
	UpdatedFilter
	EditedFilter
	PullReqMetadataOptions

	// internal use only
	SpaceIDs        []int64
	RepoIDs         []int64
	RepoIDBlacklist []int64
}

type PullReqMetadataOptions struct {
	IncludeGitStats bool `json:"include_git_stats"`
	IncludeChecks   bool `json:"include_checks"`
	IncludeRules    bool `json:"include_rules"`
}

// PullReqReview holds pull request review.
type PullReqReview struct {
	ID int64 `json:"id"`

	CreatedBy int64 `json:"created_by"`
	Created   int64 `json:"created"`
	Updated   int64 `json:"updated"`

	PullReqID int64 `json:"pullreq_id"`

	Decision enum.PullReqReviewDecision `json:"decision"`
	SHA      string                     `json:"sha"`
}

// MaxPullReqReviewers is the maximum number of reviewers a pull request can have.
// The limit is for the combined count of principal reviewers and user group reviewers.
const MaxPullReqReviewers = 200

// MaxPullReqWatchers is the maximum number of watchers returned for a pull request.
const MaxPullReqWatchers = 1000

// PullReqReviewer holds pull request reviewer.
type PullReqReviewer struct {
	PullReqID   int64 `json:"-"`
	PrincipalID int64 `json:"-"`

	CreatedBy int64 `json:"-"`
	Created   int64 `json:"created"`
	Updated   int64 `json:"updated"`

	RepoID         int64                    `json:"-"`
	Type           enum.PullReqReviewerType `json:"type"`
	LatestReviewID *int64                   `json:"latest_review_id"`

	ReviewDecision enum.PullReqReviewDecision `json:"review_decision"`
	SHA            string                     `json:"sha"`

	Reviewer PrincipalInfo `json:"reviewer"`
	AddedBy  PrincipalInfo `json:"added_by"`
}

type UserGroupReviewer struct {
	PullReqID   int64 `json:"-"`
	UserGroupID int64 `json:"-"`

	CreatedBy int64 `json:"-"`
	Created   int64 `json:"created"`
	Updated   int64 `json:"updated"`

	RepoID int64 `json:"-"`

	UserGroup UserGroupInfo `json:"user_group"`
	AddedBy   PrincipalInfo `json:"added_by"`

	// invdividual decisions by group users
	UserDecisions []ReviewerEvaluation `json:"user_decisions,omitempty"`
	// derived user group decision: change_req > approved > reviewed > pending
	Decision enum.PullReqReviewDecision `json:"decision,omitempty"`
	SHA      string                     `json:"sha,omitempty"`
}

type ReviewerEvaluation struct {
	Decision enum.PullReqReviewDecision `json:"decision"`
	SHA      string                     `json:"sha,omitempty"`
	Reviewer PrincipalInfo              `json:"reviewer"`
	Updated  int64                      `json:"updated"`
}

// PullReqFileView represents a file reviewed entry for a given pr and principal.
// NOTE: keep api lightweight and don't return unnecessary extra data.
type PullReqFileView struct {
	PullReqID   int64 `json:"-"`
	PrincipalID int64 `json:"-"`

	Path     string `json:"path"`
	SHA      string `json:"sha"`
	Obsolete bool   `json:"obsolete"`

	Created int64 `json:"-"`
	Updated int64 `json:"-"`
}

// PullReqFileGroup represents a logical group of changed files in a pull request.
type PullReqFileGroup struct {
	ID int64 `json:"-"`

	PullReqID int64 `json:"-"`

	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`

	Created   int64 `json:"created"`
	Updated   int64 `json:"updated"`
	CreatedBy int64 `json:"-"`
	UpdatedBy int64 `json:"-"`
}

// PullReqFileGroupFile represents assignment of a changed file to a pull request file group.
type PullReqFileGroupFile struct {
	PullReqFileGroupID int64 `json:"-"`

	Path string `json:"path"`

	OldSHA string `json:"old_sha,omitempty"`
	NewSHA string `json:"new_sha,omitempty"`
}

// PullReqFileGroupWithFiles represents a file group together with its files.
type PullReqFileGroupWithFiles struct {
	PullReqFileGroup
	Files []*PullReqFileGroupFile `json:"files,omitempty"`
}

type DefaultReviewerApprovalsResponse struct {
	MinimumRequiredCount       int                   `json:"minimum_required_count"`
	MinimumRequiredCountLatest int                   `json:"minimum_required_count_latest"`
	CurrentCount               int                   `json:"current_count"`
	PrincipalIDs               []int64               `json:"-"`
	PrincipalInfos             []*PrincipalInfo      `json:"principals"`
	UserGroupIDs               []int64               `json:"-"`
	UserGroupInfos             []*UserGroupInfo      `json:"user_groups"`
	Evaluations                []*ReviewerEvaluation `json:"evaluations"`
}

type MergeResponse struct {
	SHA            string           `json:"sha,omitempty"`
	BranchDeleted  bool             `json:"branch_deleted,omitempty"`
	RuleViolations []RuleViolations `json:"rule_violations,omitempty"`

	// values only returned on dryrun
	DryRunRules   bool     `json:"dry_run_rules,omitempty"`
	DryRun        bool     `json:"dry_run,omitempty"`
	Mergeable     bool     `json:"mergeable,omitempty"`
	ConflictFiles []string `json:"conflict_files,omitempty"`

	MergeVerifyOutput
}

// MergeVerifyOutput is identical copy of protection.MergeVerifyOutput, but with JSON struct tags.
type MergeVerifyOutput struct {
	AllowedMethods []enum.MergeMethod `json:"allowed_methods,omitempty"`

	DeleteSourceBranch bool `json:"-"`

	MinimumRequiredApprovalsCount       int `json:"minimum_required_approvals_count,omitempty"`
	MinimumRequiredApprovalsCountLatest int `json:"minimum_required_approvals_count_latest,omitempty"`

	DefaultReviewerApprovals []*DefaultReviewerApprovalsResponse `json:"default_reviewer_approvals,omitempty"`

	RequiresCodeOwnersApproval            bool `json:"requires_code_owners_approval,omitempty"`
	RequiresCodeOwnersApprovalLatest      bool `json:"requires_code_owners_approval_latest,omitempty"`
	RequiresCommentResolution             bool `json:"requires_comment_resolution,omitempty"`
	RequiresTargetIsAncestor              bool `json:"requires_target_is_ancestor,omitempty"`
	RequiresNoChangeRequests              bool `json:"requires_no_change_requests,omitempty"`
	RequiresDifferentReviewerThanLastPush bool `json:"requires_different_reviewer_than_last_push,omitempty"`
	RequiresBypassMessage                 bool `json:"requires_bypass_message,omitempty"`
	RequiresMergeQueue                    bool `json:"requires_merge_queue,omitempty"`

	WaivedCodeOwners []WaivedCodeOwner `json:"waived_code_owners,omitempty"`
}

// WaivedCodeOwner is a CODEOWNERS entry whose approval an adaptive rule didn't require, because every owner
// of the entry was judged not needed by the CODEOWNERS agent.
type WaivedCodeOwner struct {
	// RuleIdentifier is the rule that waived the entry.
	RuleIdentifier string   `json:"rule_identifier,omitempty"`
	Pattern        string   `json:"pattern"`
	Reasons        []string `json:"reasons,omitempty"`
}

type MergeViolations struct {
	Message        string           `json:"message,omitempty"`
	ConflictFiles  []string         `json:"conflict_files,omitempty"`
	RuleViolations []RuleViolations `json:"rule_violations,omitempty"`
}

type PullReqRepo struct {
	PullRequest *PullReq        `json:"pull_request"`
	Repository  *RepositoryCore `json:"repository"`
}

type RevertResponse struct {
	Branch string `json:"branch"`
	Commit Commit `json:"commit"`
}
