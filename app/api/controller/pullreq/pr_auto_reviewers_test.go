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

package pullreq

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/harness/gitness/app/services/codeowners"
	"github.com/harness/gitness/app/services/protection"
	"github.com/harness/gitness/app/store"
	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/git"
	"github.com/harness/gitness/git/sha"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// cprMockAutoReviewerSources configures CODEOWNERS (direct owner e.other and a group) and a
// branch rule with a default user reviewer (e.reviewer) and a default group reviewer.
func cprMockAutoReviewerSources(e *cprEnv) *types.UserGroup {
	e.t.Helper()

	group := e.createUserGroup("cpr_auto_team")
	e.ctrl.userGroupResolver = cprResolver{groups: map[string]*types.UserGroup{
		group.Identifier: {
			ID: group.ID, Identifier: group.Identifier, Name: group.Name, SpaceID: e.space.ID,
			Users: []string{e.reviewer.UID, e.author.UID},
		},
	}}

	e.ctrl.codeOwners = codeowners.New(
		e.ctrl.repoStore, e.git, codeowners.Config{FilePaths: []string{"CODEOWNERS"}},
		e.ctrl.principalStore, e.ctrl.userGroupResolver)
	e.git.On("GetTreeNode", mock.Anything, mock.Anything).Return(&git.GetTreeNodeOutput{
		Node: git.TreeNode{Type: git.TreeNodeTypeBlob, Mode: git.TreeNodeModeFile, SHA: cprBaseSHA},
	}, nil).Maybe()
	e.git.On("GetBlob", mock.Anything, mock.Anything).Return(func(
		context.Context, *git.GetBlobParams,
	) *git.GetBlobOutput {
		content := "* " + e.other.Email + " @" + group.Identifier + " " + e.author.Email + "\n"
		return &git.GetBlobOutput{
			SHA: sha.Must(cprBaseSHA), Size: int64(len(content)), ContentSize: int64(len(content)),
			Content: io.NopCloser(strings.NewReader(content)),
		}
	}, nil).Maybe()
	e.git.On("DiffFileNames", mock.Anything, mock.Anything).
		Return(git.DiffFileNamesOutput{Files: []string{"a.go"}}, nil).Maybe()

	e.createBranchRule("cpr-auto-reviewers",
		`{"pullreq":{"reviewers":{"request_code_owners":true,"default_reviewer_ids":[2],`+
			`"default_user_group_reviewer_ids":[`+strconv.FormatInt(group.ID, 10)+`]}}}`)

	return group
}

func cprReviewerIDs(t *testing.T, e *cprEnv, prID int64) []int64 {
	t.Helper()
	reviewers, err := e.reviewerStore.List(e.ctx, prID)
	require.NoError(t, err)
	ids := make([]int64, len(reviewers))
	for i, r := range reviewers {
		ids[i] = r.PrincipalID
	}
	return ids
}

func cprAutoAssignPending(t *testing.T, e *cprEnv, prID int64) bool {
	t.Helper()
	stored, err := e.pullreqStore.Find(e.ctx, prID)
	require.NoError(t, err)
	return stored.AutoAssignPending
}

func cprReviewerActivityCounts(t *testing.T, e *cprEnv, prID int64) (int, int) {
	t.Helper()
	acts, err := e.activityStore.List(e.ctx, prID, &types.PullReqActivityFilter{})
	require.NoError(t, err)
	var users, groups int
	for _, a := range acts {
		switch a.Type {
		case enum.PullReqActivityTypeReviewerAdd:
			users++
		case enum.PullReqActivityTypeUserGroupReviewerAdd:
			groups++
		case enum.PullReqActivityTypeComment,
			enum.PullReqActivityTypeCodeComment,
			enum.PullReqActivityTypeTitleChange,
			enum.PullReqActivityTypeStateChange,
			enum.PullReqActivityTypeReviewSubmit,
			enum.PullReqActivityTypeReviewerDelete,
			enum.PullReqActivityTypeUserGroupReviewerDelete,
			enum.PullReqActivityTypeReviewerReRequest,
			enum.PullReqActivityTypeBranchUpdate,
			enum.PullReqActivityTypeBranchDelete,
			enum.PullReqActivityTypeBranchRestore,
			enum.PullReqActivityTypeTargetBranchChange,
			enum.PullReqActivityTypeMerge,
			enum.PullReqActivityTypeLabelModify,
			enum.PullReqActivityTypeNonUniqueMergeBase,
			enum.PullReqActivityTypeAutoMergeUnsupportedMergeMethod,
			enum.PullReqActivityTypeAutoMergeDisabledBranchUpdate,
			enum.PullReqActivityTypeAutoMergeEnabled,
			enum.PullReqActivityTypeAutoMergeDisabled,
			enum.PullReqActivityTypeMergeQueueAdd,
			enum.PullReqActivityTypeMergeQueueRemove,
			enum.PullReqActivityTypeTargetBranchDeleted,
			enum.PullReqActivityTypeCodeOwnerRecommendations:
			// Other activity types are not reviewer assignments.
		}
	}
	return users, groups
}

func TestCprCreate_DraftDefersAutoReviewersUntilReady(t *testing.T) {
	e := cprSetup(t)
	cprMockCreateGit(e)
	cprMockAutoReviewerSources(e)

	reporter, rec := newStateEventRecorder(t)
	e.ctrl.eventReporter = reporter

	pr, err := e.ctrl.Create(e.ctx, e.session(e.author), e.repoRef(), &CreateInput{
		Title: "draft", SourceBranch: cprFeature, TargetBranch: "main", IsDraft: true,
	})
	require.NoError(t, err)
	require.True(t, pr.IsDraft)
	require.True(t, cprAutoAssignPending(t, e, pr.ID))
	require.Empty(t, cprReviewerIDs(t, e, pr.ID))
	groups, err := e.ctrl.userGroupReviewerStore.List(e.ctx, pr.ID)
	require.NoError(t, err)
	require.Empty(t, groups)
	usersActs, groupActs := cprReviewerActivityCounts(t, e, pr.ID)
	require.Zero(t, usersActs)
	require.Zero(t, groupActs)

	// Ready for review: code owner and default reviewers are assigned, once.
	_, err = e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
		&StateInput{State: enum.PullReqStateOpen, IsDraft: false})
	require.NoError(t, err)
	require.False(t, cprAutoAssignPending(t, e, pr.ID))
	require.ElementsMatch(t, []int64{e.reviewer.ID, e.other.ID}, cprReviewerIDs(t, e, pr.ID))
	groups, err = e.ctrl.userGroupReviewerStore.List(e.ctx, pr.ID)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	usersActs, groupActs = cprReviewerActivityCounts(t, e, pr.ID)
	require.Equal(t, 2, usersActs) // code owner user + default user
	require.Equal(t, 2, groupActs) // code owner group + default group

	// The state change comes first, the reviewer activities fill the following slots, without gaps.
	acts, err := e.activityStore.List(e.ctx, pr.ID, &types.PullReqActivityFilter{})
	require.NoError(t, err)
	orders := make([]int64, len(acts))
	for i, a := range acts {
		orders[i] = a.Order
	}
	require.Equal(t, []int64{1, 2, 3, 4, 5}, orders)

	payload := rec.expectDraft(t)
	require.False(t, payload.IsDraft)
	require.ElementsMatch(t, []int64{e.reviewer.ID, e.other.ID}, payload.ReviewerIDs)
	require.Equal(t, enum.PullReqReviewerTypeDefault, payload.ReviewerTypeByID[e.reviewer.ID])
	require.Equal(t, enum.PullReqReviewerTypeCodeOwners, payload.ReviewerTypeByID[e.other.ID])
	rec.expectNoMore(t)

	// Draft -> ready again: no re-assignment, even after a reviewer was removed in between.
	require.NoError(t, e.reviewerStore.Delete(e.ctx, pr.ID, e.other.ID))
	for _, isDraft := range []bool{true, false} {
		_, err = e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
			&StateInput{State: enum.PullReqStateOpen, IsDraft: isDraft})
		require.NoError(t, err)
	}
	require.Equal(t, []int64{e.reviewer.ID}, cprReviewerIDs(t, e, pr.ID))
	groups, err = e.ctrl.userGroupReviewerStore.List(e.ctx, pr.ID)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	usersActs, groupActs = cprReviewerActivityCounts(t, e, pr.ID)
	require.Equal(t, 2, usersActs)
	require.Equal(t, 2, groupActs)
}

func TestCprCreate_NonDraftKeepsImmediateAutoReviewers(t *testing.T) {
	e := cprSetup(t)
	cprMockCreateGit(e)
	cprMockAutoReviewerSources(e)

	pr, err := e.ctrl.Create(e.ctx, e.session(e.author), e.repoRef(), &CreateInput{
		Title: "ready", SourceBranch: cprFeature, TargetBranch: "main",
	})
	require.NoError(t, err)
	require.False(t, cprAutoAssignPending(t, e, pr.ID))
	require.ElementsMatch(t, []int64{e.reviewer.ID, e.other.ID}, cprReviewerIDs(t, e, pr.ID))

	// Draft -> ready on a pull request that was never pending changes nothing.
	for _, isDraft := range []bool{true, false} {
		_, err = e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
			&StateInput{State: enum.PullReqStateOpen, IsDraft: isDraft})
		require.NoError(t, err)
	}
	require.ElementsMatch(t, []int64{e.reviewer.ID, e.other.ID}, cprReviewerIDs(t, e, pr.ID))
	usersActs, groupActs := cprReviewerActivityCounts(t, e, pr.ID)
	require.Equal(t, 2, usersActs)
	require.Equal(t, 2, groupActs)
}

func TestCprState_ReadyKeepsReviewersAddedWhileDraft(t *testing.T) {
	e := cprSetup(t)
	cprMockCreateGit(e)
	group := cprMockAutoReviewerSources(e)

	pr, err := e.ctrl.Create(e.ctx, e.session(e.author), e.repoRef(), &CreateInput{
		Title: "draft", SourceBranch: cprFeature, TargetBranch: "main", IsDraft: true,
	})
	require.NoError(t, err)

	// The code owner and the group are added manually while the pull request is a draft.
	_, err = e.ctrl.ReviewerAdd(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
		&ReviewerAddInput{ReviewerID: e.other.ID})
	require.NoError(t, err)
	_, err = e.ctrl.UserGroupReviewerAdd(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
		&UserGroupReviewerAddInput{UserGroupID: group.ID})
	require.NoError(t, err)

	_, err = e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
		&StateInput{State: enum.PullReqStateOpen, IsDraft: false})
	require.NoError(t, err)
	require.False(t, cprAutoAssignPending(t, e, pr.ID))
	require.ElementsMatch(t, []int64{e.reviewer.ID, e.other.ID}, cprReviewerIDs(t, e, pr.ID))
	groups, err := e.ctrl.userGroupReviewerStore.List(e.ctx, pr.ID)
	require.NoError(t, err)
	require.Len(t, groups, 1)
}

func TestCprState_ReadyTrimsAutoReviewersToLimit(t *testing.T) {
	e := cprSetup(t)
	cprMockCreateGit(e)
	group := cprMockAutoReviewerSources(e)

	reporter, rec := newStateEventRecorder(t)
	e.ctrl.eventReporter = reporter

	pr, err := e.ctrl.Create(e.ctx, e.session(e.author), e.repoRef(), &CreateInput{
		Title: "draft", SourceBranch: cprFeature, TargetBranch: "main", IsDraft: true,
	})
	require.NoError(t, err)

	// 198 existing + 2 users (code owner e.other, default e.reviewer) + 1 group = 201, one above
	// the limit. Ready for review succeeds by keeping code owners (e.other + group) and skipping
	// the overflowing default reviewer (e.reviewer).
	now := int64(1)
	for i := range types.MaxPullReqReviewers - 2 {
		user := e.createUser(int64(1000+i), fmt.Sprintf("cpr_limit_%d", i))
		require.NoError(t, e.reviewerStore.Create(e.ctx, &types.PullReqReviewer{
			PullReqID: pr.ID, PrincipalID: user.ID, CreatedBy: e.author.ID, Created: now, Updated: now,
			RepoID: e.repo.ID, Type: enum.PullReqReviewerTypeRequested,
			ReviewDecision: enum.PullReqReviewDecisionPending,
		}))
	}

	_, err = e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
		&StateInput{State: enum.PullReqStateOpen, IsDraft: false})
	require.NoError(t, err)
	require.False(t, cprAutoAssignPending(t, e, pr.ID))

	reviewerIDs := cprReviewerIDs(t, e, pr.ID)
	require.Len(t, reviewerIDs, types.MaxPullReqReviewers-1)
	require.Contains(t, reviewerIDs, e.other.ID)
	require.NotContains(t, reviewerIDs, e.reviewer.ID)

	groups, err := e.ctrl.userGroupReviewerStore.List(e.ctx, pr.ID)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Equal(t, group.ID, groups[0].UserGroupID)

	payload := rec.expectDraft(t)
	require.Equal(t, []int64{e.other.ID}, payload.ReviewerIDs)

	// Draft already at the cap still transitions to ready, assigning nobody.
	prFull := e.createPR(func(pr *types.PullReq) {
		pr.IsDraft = true
		pr.AutoAssignPending = true
	})
	for i := range types.MaxPullReqReviewers {
		user := e.createUser(int64(2000+i), fmt.Sprintf("cpr_full_%d", i))
		require.NoError(t, e.reviewerStore.Create(e.ctx, &types.PullReqReviewer{
			PullReqID: prFull.ID, PrincipalID: user.ID, CreatedBy: e.author.ID, Created: now, Updated: now,
			RepoID: e.repo.ID, Type: enum.PullReqReviewerTypeRequested,
			ReviewDecision: enum.PullReqReviewDecisionPending,
		}))
	}

	_, err = e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), prFull.Number,
		&StateInput{State: enum.PullReqStateOpen, IsDraft: false})
	require.NoError(t, err)
	require.False(t, cprAutoAssignPending(t, e, prFull.ID))
	require.Len(t, cprReviewerIDs(t, e, prFull.ID), types.MaxPullReqReviewers)
	groups, err = e.ctrl.userGroupReviewerStore.List(e.ctx, prFull.ID)
	require.NoError(t, err)
	require.Empty(t, groups)
	require.Empty(t, rec.expectDraft(t).ReviewerIDs)
}

func TestCprState_ReadyByNonAuthorAttributesAutoReviewersToAuthor(t *testing.T) {
	e := cprSetup(t)
	cprMockCreateGit(e)
	cprMockAutoReviewerSources(e)

	actor := e.createUser(50, "cpr_teammate")

	pr, err := e.ctrl.Create(e.ctx, e.session(e.author), e.repoRef(), &CreateInput{
		Title: "draft", SourceBranch: cprFeature, TargetBranch: "main", IsDraft: true,
	})
	require.NoError(t, err)

	_, err = e.ctrl.State(e.ctx, e.session(actor), e.repoRef(), pr.Number,
		&StateInput{State: enum.PullReqStateOpen, IsDraft: false})
	require.NoError(t, err)

	reviewers, err := e.reviewerStore.List(e.ctx, pr.ID)
	require.NoError(t, err)
	require.Len(t, reviewers, 2)
	for _, r := range reviewers {
		require.Equal(t, e.author.ID, r.CreatedBy)
		require.Equal(t, e.author.ID, r.AddedBy.ID)
	}

	groups, err := e.ctrl.userGroupReviewerStore.List(e.ctx, pr.ID)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Equal(t, e.author.ID, groups[0].CreatedBy)

	acts, err := e.activityStore.List(e.ctx, pr.ID, &types.PullReqActivityFilter{})
	require.NoError(t, err)
	for _, a := range acts {
		switch a.Type {
		case enum.PullReqActivityTypeStateChange:
			require.Equal(t, actor.ID, a.CreatedBy)
		case enum.PullReqActivityTypeReviewerAdd, enum.PullReqActivityTypeUserGroupReviewerAdd:
			require.Equal(t, e.author.ID, a.CreatedBy)
		case enum.PullReqActivityTypeComment,
			enum.PullReqActivityTypeCodeComment,
			enum.PullReqActivityTypeTitleChange,
			enum.PullReqActivityTypeReviewSubmit,
			enum.PullReqActivityTypeReviewerDelete,
			enum.PullReqActivityTypeUserGroupReviewerDelete,
			enum.PullReqActivityTypeReviewerReRequest,
			enum.PullReqActivityTypeBranchUpdate,
			enum.PullReqActivityTypeBranchDelete,
			enum.PullReqActivityTypeBranchRestore,
			enum.PullReqActivityTypeTargetBranchChange,
			enum.PullReqActivityTypeMerge,
			enum.PullReqActivityTypeLabelModify,
			enum.PullReqActivityTypeNonUniqueMergeBase,
			enum.PullReqActivityTypeAutoMergeUnsupportedMergeMethod,
			enum.PullReqActivityTypeAutoMergeDisabledBranchUpdate,
			enum.PullReqActivityTypeAutoMergeEnabled,
			enum.PullReqActivityTypeAutoMergeDisabled,
			enum.PullReqActivityTypeMergeQueueAdd,
			enum.PullReqActivityTypeMergeQueueRemove,
			enum.PullReqActivityTypeTargetBranchDeleted,
			enum.PullReqActivityTypeCodeOwnerRecommendations:
			// Other activity types are not created by this test.
		}
	}
}

func TestCprState_DraftCloseAndReopen(t *testing.T) {
	e := cprSetup(t)
	cprMockCreateGit(e)
	group := cprMockAutoReviewerSources(e)

	reporter, rec := newStateEventRecorder(t)
	e.ctrl.eventReporter = reporter

	pr, err := e.ctrl.Create(e.ctx, e.session(e.author), e.repoRef(), &CreateInput{
		Title: "draft", SourceBranch: cprFeature, TargetBranch: "main", IsDraft: true,
	})
	require.NoError(t, err)

	// Close as draft, reopen as draft: no assignment either time.
	for _, in := range []*StateInput{
		{State: enum.PullReqStateClosed, IsDraft: true},
		{State: enum.PullReqStateOpen, IsDraft: true},
	} {
		_, err = e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), pr.Number, in)
		require.NoError(t, err)
	}
	require.True(t, cprAutoAssignPending(t, e, pr.ID))
	require.Empty(t, cprReviewerIDs(t, e, pr.ID))
	rec.expectClosed(t)
	reopenedDraft := rec.expectReopened(t)
	require.Empty(t, reopenedDraft.ReviewerIDs, "reopening as draft assigns nobody")
	require.Empty(t, reopenedDraft.UserGroupReviewerIDs)

	// Closing as non-draft does not assign either: the pull request is not open.
	_, err = e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
		&StateInput{State: enum.PullReqStateClosed, IsDraft: false})
	require.NoError(t, err)
	require.True(t, cprAutoAssignPending(t, e, pr.ID))
	require.Empty(t, cprReviewerIDs(t, e, pr.ID))
	rec.expectClosed(t)

	// Reopening as non-draft assigns the reviewers once.
	_, err = e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
		&StateInput{State: enum.PullReqStateOpen, IsDraft: false})
	require.NoError(t, err)
	require.False(t, cprAutoAssignPending(t, e, pr.ID))
	require.ElementsMatch(t, []int64{e.reviewer.ID, e.other.ID}, cprReviewerIDs(t, e, pr.ID))

	payload := rec.expectReopened(t)
	require.ElementsMatch(t, []int64{e.reviewer.ID, e.other.ID}, payload.ReviewerIDs)
	require.Equal(t, []int64{group.ID}, payload.UserGroupReviewerIDs)
	require.Equal(t, enum.PullReqReviewerTypeDefault, payload.ReviewerTypeByID[e.reviewer.ID])
	require.Equal(t, enum.PullReqReviewerTypeCodeOwners, payload.ReviewerTypeByID[e.other.ID])
}

func TestCprCreate_CodeOwnerFailureStillAssignsDefaultReviewers(t *testing.T) {
	e := cprSetup(t)
	cprMockCreateGit(e)

	group := e.createUserGroup("cpr_auto_team")
	e.ctrl.userGroupResolver = cprResolver{groups: map[string]*types.UserGroup{
		group.Identifier: {ID: group.ID, Identifier: group.Identifier, Name: group.Name, SpaceID: e.space.ID},
	}}
	e.ctrl.codeOwners = codeowners.New(
		e.ctrl.repoStore, e.git, codeowners.Config{FilePaths: []string{"CODEOWNERS"}},
		e.ctrl.principalStore, e.ctrl.userGroupResolver)
	e.git.On("GetTreeNode", mock.Anything, mock.Anything).
		Return(&git.GetTreeNodeOutput{}, errors.New("git down")).Maybe()

	e.createBranchRule("cpr-auto-reviewers",
		`{"pullreq":{"reviewers":{"request_code_owners":true,"default_reviewer_ids":[2],`+
			`"default_user_group_reviewer_ids":[`+strconv.FormatInt(group.ID, 10)+`]}}}`)

	pr, err := e.ctrl.Create(e.ctx, e.session(e.author), e.repoRef(), &CreateInput{
		Title: "ready", SourceBranch: cprFeature, TargetBranch: "main",
	})
	require.NoError(t, err)
	require.Equal(t, []int64{e.reviewer.ID}, cprReviewerIDs(t, e, pr.ID))
	groups, err := e.ctrl.userGroupReviewerStore.List(e.ctx, pr.ID)
	require.NoError(t, err)
	require.Len(t, groups, 1)
}

// cprErrRuleStore fails listing branch rules, to fail the protection lookup.
type cprErrRuleStore struct {
	store.RuleStore
	err error
}

func (s cprErrRuleStore) ListAllRepoRules(
	context.Context, int64, bool, ...enum.RuleType,
) ([]types.RuleInfoInternal, error) {
	return nil, s.err
}

// cprErrPrincipalCache fails the principal info lookup, to fail default reviewer resolution.
type cprErrPrincipalCache struct {
	store.PrincipalInfoCache
	err error
}

func (s cprErrPrincipalCache) Get(context.Context, int64) (*types.PrincipalInfo, error) {
	return nil, s.err
}

func (s cprErrPrincipalCache) Map(context.Context, []int64) (map[int64]*types.PrincipalInfo, error) {
	return nil, s.err
}

// cprLockTrackingPullReqStore records FindWithLock calls and can fail them on demand.
type cprLockTrackingPullReqStore struct {
	store.PullReqStore
	onLock  func()
	lockErr error
}

func (s cprLockTrackingPullReqStore) FindWithLock(ctx context.Context, id int64) (*types.PullReq, error) {
	if s.onLock != nil {
		s.onLock()
	}
	if s.lockErr != nil {
		return nil, s.lockErr
	}
	return s.PullReqStore.FindWithLock(ctx, id)
}

// cprErrReviewerStore fails listing or creating reviewers on demand.
type cprErrReviewerStore struct {
	store.PullReqReviewerStore
	onList    func()
	listErr   error
	createErr error
}

func (s cprErrReviewerStore) List(ctx context.Context, prID int64) ([]*types.PullReqReviewer, error) {
	if s.onList != nil {
		s.onList()
	}
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.PullReqReviewerStore.List(ctx, prID)
}

func (s cprErrReviewerStore) Create(ctx context.Context, v *types.PullReqReviewer) error {
	if s.createErr != nil {
		return s.createErr
	}
	return s.PullReqReviewerStore.Create(ctx, v)
}

// cprErrUserGroupReviewerStore fails listing or creating user group reviewers on demand.
type cprErrUserGroupReviewerStore struct {
	store.UserGroupReviewerStore
	listErr   error
	createErr error
}

func (s cprErrUserGroupReviewerStore) List(ctx context.Context, prID int64) ([]*types.UserGroupReviewer, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.UserGroupReviewerStore.List(ctx, prID)
}

func (s cprErrUserGroupReviewerStore) Create(ctx context.Context, v *types.UserGroupReviewer) error {
	if s.createErr != nil {
		return s.createErr
	}
	return s.UserGroupReviewerStore.Create(ctx, v)
}

func TestCprState_ReadyAutoReviewerErrorBranches(t *testing.T) {
	boom := errors.New("boom")

	tests := []struct {
		name      string
		withGroup bool
		asOther   bool
		mutate    func(e *cprEnv)
		wantErr   string
	}{
		{
			name:    "author lookup fails for non-author actor",
			asOther: true,
			mutate: func(e *cprEnv) {
				e.ctrl.principalInfoCache = cprErrPrincipalCache{err: boom}
			},
			wantErr: "failed to get pull request author",
		},
		{
			name: "protection lookup fails",
			mutate: func(e *cprEnv) {
				manager, err := protection.ProvideManager(cprErrRuleStore{err: boom})
				require.NoError(e.t, err)
				e.ctrl.protectionManager = manager
			},
			wantErr: "failed to get create pull request protection",
		},
		{
			name: "default reviewer resolution fails",
			mutate: func(e *cprEnv) {
				e.ctrl.principalInfoCache = cprErrPrincipalCache{err: boom}
			},
			wantErr: "failed to prepare default reviewers",
		},
		{
			name: "locking pull request fails",
			mutate: func(e *cprEnv) {
				e.ctrl.pullreqStore = cprLockTrackingPullReqStore{
					PullReqStore: e.ctrl.pullreqStore, lockErr: boom,
				}
			},
			wantErr: "failed to lock pull request",
		},
		{
			name: "listing reviewers fails",
			mutate: func(e *cprEnv) {
				e.ctrl.reviewerStore = cprErrReviewerStore{PullReqReviewerStore: e.ctrl.reviewerStore, listErr: boom}
			},
			wantErr: "failed to list reviewers",
		},
		{
			name: "listing user group reviewers fails",
			mutate: func(e *cprEnv) {
				e.ctrl.userGroupReviewerStore = cprErrUserGroupReviewerStore{
					UserGroupReviewerStore: e.ctrl.userGroupReviewerStore, listErr: boom,
				}
			},
			wantErr: "failed to list user group reviewers",
		},
		{
			name: "creating a user reviewer fails",
			mutate: func(e *cprEnv) {
				e.ctrl.reviewerStore = cprErrReviewerStore{PullReqReviewerStore: e.ctrl.reviewerStore, createErr: boom}
			},
			wantErr: "failed to create user reviewers",
		},
		{
			name:      "creating a user group reviewer fails",
			withGroup: true,
			mutate: func(e *cprEnv) {
				e.ctrl.userGroupReviewerStore = cprErrUserGroupReviewerStore{
					UserGroupReviewerStore: e.ctrl.userGroupReviewerStore, createErr: boom,
				}
			},
			wantErr: "failed to create user group reviewers",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := cprSetup(t)

			definition := `{"pullreq":{"reviewers":{"default_reviewer_ids":[2]}}}`
			if tt.withGroup {
				group := e.createUserGroup("cpr_auto_team")
				e.ctrl.userGroupResolver = cprResolver{groups: map[string]*types.UserGroup{
					group.Identifier: {ID: group.ID, Identifier: group.Identifier, Name: group.Name},
				}}
				definition = `{"pullreq":{"reviewers":{"default_user_group_reviewer_ids":[` +
					strconv.FormatInt(group.ID, 10) + `]}}}`
			}
			e.createBranchRule("cpr-auto-reviewers", definition)
			tt.mutate(e)

			pr := e.createPR(func(pr *types.PullReq) {
				pr.IsDraft = true
				pr.AutoAssignPending = true
			})

			actor := e.author
			if tt.asOther {
				actor = e.other
			}
			_, err := e.ctrl.State(e.ctx, e.session(actor), e.repoRef(), pr.Number,
				&StateInput{State: enum.PullReqStateOpen, IsDraft: false})
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.wantErr)
			require.True(t, cprAutoAssignPending(t, e, pr.ID), "a failed assignment stays pending")
		})
	}
}

func TestCprState_ReadyLocksPullReqBeforeListingReviewers(t *testing.T) {
	e := cprSetup(t)
	e.createBranchRule("cpr-auto-reviewers", `{"pullreq":{"reviewers":{"default_reviewer_ids":[2]}}}`)

	var events []string
	e.ctrl.pullreqStore = cprLockTrackingPullReqStore{
		PullReqStore: e.ctrl.pullreqStore,
		onLock:       func() { events = append(events, "lock") },
	}
	e.ctrl.reviewerStore = cprErrReviewerStore{
		PullReqReviewerStore: e.ctrl.reviewerStore,
		onList:               func() { events = append(events, "list") },
	}

	pr := e.createPR(func(pr *types.PullReq) {
		pr.IsDraft = true
		pr.AutoAssignPending = true
	})

	_, err := e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
		&StateInput{State: enum.PullReqStateOpen, IsDraft: false})
	require.NoError(t, err)
	require.Equal(t, []string{"lock", "list"}, events)
}

func TestCprCreate_AutoReviewerProtectionError(t *testing.T) {
	e := cprSetup(t)
	cprMockCreateGit(e)

	manager, err := protection.ProvideManager(cprErrRuleStore{err: errors.New("boom")})
	require.NoError(t, err)
	e.ctrl.protectionManager = manager

	// A draft pull request never consults the rules on creation, so it is created.
	_, err = e.ctrl.Create(e.ctx, e.session(e.author), e.repoRef(), &CreateInput{
		Title: "draft", SourceBranch: cprFeature, TargetBranch: "main", IsDraft: true,
	})
	require.NoError(t, err)

	// A non-draft pull request resolves the auto-reviewers on creation and fails with the lookup.
	e.git.On("GetRef", mock.Anything, cprRefMatcher("feature-2")).
		Return(git.GetRefResponse{SHA: sha.Must(cprSourceSHA)}, nil).Once()
	_, err = e.ctrl.Create(e.ctx, e.session(e.author), e.repoRef(), &CreateInput{
		Title: "ready", SourceBranch: "feature-2", TargetBranch: "main",
	})
	require.ErrorContains(t, err, "failed to get create pull request protection")
}

func TestCprState_ReopenAutoReviewerError(t *testing.T) {
	e := cprSetup(t)
	cprMockCreateGit(e)
	e.createBranchRule("cpr-auto-reviewers", `{"pullreq":{"reviewers":{"default_reviewer_ids":[2]}}}`)
	e.ctrl.reviewerStore = cprErrReviewerStore{
		PullReqReviewerStore: e.ctrl.reviewerStore, createErr: errors.New("boom"),
	}

	pr := e.createPR(func(pr *types.PullReq) {
		pr.State = enum.PullReqStateClosed
		pr.IsDraft = true
		pr.AutoAssignPending = true
		pr.SourceBranch = cprFeature
	})

	_, err := e.ctrl.State(e.ctx, e.session(e.author), e.repoRef(), pr.Number,
		&StateInput{State: enum.PullReqStateOpen, IsDraft: false})
	require.ErrorContains(t, err, "failed to create user reviewers")
	require.True(t, cprAutoAssignPending(t, e, pr.ID), "a failed assignment stays pending")
}
