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

package notification

import (
	"context"
	"errors"
	"testing"

	pullreqevents "github.com/harness/gitness/app/events/pullreq"
	"github.com/harness/gitness/events"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/stretchr/testify/require"
)

func draftChangedEventForTest(
	actor int64,
	isDraft bool,
	reviewerIDs []int64,
) *events.Event[*pullreqevents.DraftChangedPayload] {
	return &events.Event[*pullreqevents.DraftChangedPayload]{
		Payload: &pullreqevents.DraftChangedPayload{
			Base:        pullreqevents.Base{PullReqID: 20, TargetRepoID: 10, PrincipalID: actor},
			IsDraft:     isDraft,
			ReviewerIDs: reviewerIDs,
			ReviewerTypeByID: map[int64]enum.PullReqReviewerType{
				2: enum.PullReqReviewerTypeCodeOwners,
				3: enum.PullReqReviewerTypeDefault,
			},
		},
	}
}

func draftChangedService(
	author *types.PrincipalInfo,
	principals map[int64]*types.PrincipalInfo,
	notifClient *testNotificationClient,
) *Service {
	return &Service{
		repoStore: &repoStoreStub{repo: &types.Repository{ID: 10, Path: "space/repo"}},
		pullReqStore: &pullReqStoreStub{pr: &types.PullReq{
			ID: 20, Number: 42, CreatedBy: author.ID, Title: "PR title",
		}},
		principalInfoCache: &prCreatedCacheStub{byIDMap: principals},
		urlProvider:        &urlProviderStub{prURL: "https://example/pr/42"},
		notificationClient: notifClient,
	}
}

func TestNotifyPullReqDraftChanged_SkipsDraftAndEmptyReviewers(t *testing.T) {
	t.Parallel()

	author := &types.PrincipalInfo{ID: 1}
	notifClient := &testNotificationClient{}
	svc := &Service{notificationClient: notifClient}

	require.NoError(t, svc.notifyPullReqDraftChanged(
		context.Background(), draftChangedEventForTest(author.ID, true, []int64{2}),
	))
	require.NoError(t, svc.notifyPullReqDraftChanged(
		context.Background(), draftChangedEventForTest(author.ID, false, nil),
	))
	require.Empty(t, notifClient.reviewersAddedCalls)
	require.Empty(t, notifClient.reviewerAddedCalls)
}

func TestNotifyPullReqDraftChanged_SendsAuthorAndReviewerEmails(t *testing.T) {
	t.Parallel()

	author := &types.PrincipalInfo{ID: 1, DisplayName: "Author"}
	codeOwner := &types.PrincipalInfo{ID: 2, DisplayName: "Alice"}
	defaultRev := &types.PrincipalInfo{ID: 3, DisplayName: "Bob"}
	notifClient := &testNotificationClient{}
	svc := draftChangedService(author, map[int64]*types.PrincipalInfo{
		author.ID: author, codeOwner.ID: codeOwner, defaultRev.ID: defaultRev,
	}, notifClient)

	err := svc.notifyPullReqDraftChanged(context.Background(),
		draftChangedEventForTest(author.ID, false, []int64{codeOwner.ID, defaultRev.ID}))
	require.NoError(t, err)

	require.Len(t, notifClient.reviewersAddedCalls, 1)
	authorCall := notifClient.reviewersAddedCalls[0]
	require.Equal(t, author.ID, authorCall.recipients[0].ID)
	require.Equal(t, 2, authorCall.payload.ReviewerCount)

	require.Len(t, notifClient.reviewerAddedCalls, 2)
	reasons := map[int64]ReviewerAddedReason{}
	for _, call := range notifClient.reviewerAddedCalls {
		require.Len(t, call.recipients, 1)
		reasons[call.payload.Reviewer.ID] = call.payload.Reason
	}
	require.Equal(t, ReviewerAddedReasonCodeOwners, reasons[codeOwner.ID])
	require.Equal(t, ReviewerAddedReasonDefault, reasons[defaultRev.ID])
}

func TestNotifyPullReqDraftChanged_ActorIsNotMailedIndividually(t *testing.T) {
	t.Parallel()

	author := &types.PrincipalInfo{ID: 1, DisplayName: "Author"}
	actor := &types.PrincipalInfo{ID: 2, DisplayName: "Alice"}
	other := &types.PrincipalInfo{ID: 3, DisplayName: "Bob"}
	notifClient := &testNotificationClient{}
	svc := draftChangedService(author, map[int64]*types.PrincipalInfo{
		author.ID: author, actor.ID: actor, other.ID: other,
	}, notifClient)

	// A teammate marks the draft ready and is themselves one of the auto-assigned reviewers.
	err := svc.notifyPullReqDraftChanged(context.Background(),
		draftChangedEventForTest(actor.ID, false, []int64{actor.ID, other.ID}))
	require.NoError(t, err)

	require.Len(t, notifClient.reviewersAddedCalls, 1)
	require.Equal(t, 2, notifClient.reviewersAddedCalls[0].payload.ReviewerCount)
	require.Len(t, notifClient.reviewerAddedCalls, 1)
	require.Equal(t, other.ID, notifClient.reviewerAddedCalls[0].recipients[0].ID)
}

func TestNotifyPullReqDraftChanged_OnlyActorReviewerSendsJustAuthorEmail(t *testing.T) {
	t.Parallel()

	author := &types.PrincipalInfo{ID: 1, DisplayName: "Author"}
	actor := &types.PrincipalInfo{ID: 2, DisplayName: "Alice"}
	notifClient := &testNotificationClient{}
	svc := draftChangedService(author, map[int64]*types.PrincipalInfo{
		author.ID: author, actor.ID: actor,
	}, notifClient)

	err := svc.notifyPullReqDraftChanged(context.Background(),
		draftChangedEventForTest(actor.ID, false, []int64{actor.ID}))
	require.NoError(t, err)
	require.Len(t, notifClient.reviewersAddedCalls, 1)
	require.Empty(t, notifClient.reviewerAddedCalls)
}

func TestNotifyPullReqDraftChanged_Errors(t *testing.T) {
	t.Parallel()

	author := &types.PrincipalInfo{ID: 1, DisplayName: "Author"}
	reviewer := &types.PrincipalInfo{ID: 2, DisplayName: "Alice"}
	principals := map[int64]*types.PrincipalInfo{author.ID: author, reviewer.ID: reviewer}

	t.Run("base payload", func(t *testing.T) {
		t.Parallel()

		svc := &Service{
			repoStore:          &repoStoreStub{err: errors.New("repo not found")},
			principalInfoCache: &prCreatedCacheStub{byIDMap: principals},
		}
		err := svc.notifyPullReqDraftChanged(context.Background(),
			draftChangedEventForTest(author.ID, false, []int64{reviewer.ID}))
		require.ErrorContains(t, err, "failed to get base payload")
	})

	t.Run("principal cache", func(t *testing.T) {
		t.Parallel()

		svc := draftChangedService(author, principals, &testNotificationClient{})
		svc.principalInfoCache = &prCreatedCacheStub{byIDMap: principals, mapErr: errors.New("cache unavailable")}
		err := svc.notifyPullReqDraftChanged(context.Background(),
			draftChangedEventForTest(author.ID, false, []int64{reviewer.ID}))
		require.ErrorContains(t, err, "failed to get principal infos from cache")
	})

	t.Run("author email", func(t *testing.T) {
		t.Parallel()

		notifClient := &testNotificationClient{reviewersAddedErr: errors.New("email service down")}
		svc := draftChangedService(author, principals, notifClient)
		err := svc.notifyPullReqDraftChanged(context.Background(),
			draftChangedEventForTest(author.ID, false, []int64{reviewer.ID}))
		require.ErrorContains(t, err, "failed to send batched email to author")
		require.Empty(t, notifClient.reviewerAddedCalls)
	})

	t.Run("reviewer email", func(t *testing.T) {
		t.Parallel()

		notifClient := &testNotificationClient{reviewerAddedErr: errors.New("email service down")}
		svc := draftChangedService(author, principals, notifClient)
		err := svc.notifyPullReqDraftChanged(context.Background(),
			draftChangedEventForTest(author.ID, false, []int64{reviewer.ID}))
		require.ErrorContains(t, err, "failed to send email to reviewer")
		require.Len(t, notifClient.reviewersAddedCalls, 1)
	})
}

// reopenedTestClient also records the pull request state changed emails.
type reopenedTestClient struct {
	testNotificationClient
	statePayloads   []*PullReqStateChangedPayload
	stateRecipients [][]*types.PrincipalInfo
}

func (c *reopenedTestClient) SendPullReqStateChanged(
	_ context.Context, recipients []*types.PrincipalInfo, p *PullReqStateChangedPayload,
) error {
	c.statePayloads = append(c.statePayloads, p)
	c.stateRecipients = append(c.stateRecipients, recipients)
	return nil
}

func reopenedService(
	author *types.PrincipalInfo,
	principals map[int64]*types.PrincipalInfo,
	notifClient *reopenedTestClient,
) *Service {
	return &Service{
		repoStore: &repoStoreStub{repo: &types.Repository{ID: 10, Path: "space/repo"}},
		pullReqStore: &pullReqStoreStub{pr: &types.PullReq{
			ID: 20, Number: 42, CreatedBy: author.ID, Title: "PR title",
		}},
		principalInfoCache:     &prCreatedCacheStub{byIDMap: principals},
		urlProvider:            &urlProviderStub{prURL: "https://example/pr/42"},
		notificationClient:     notifClient,
		pullReqReviewersStore:  &pullReqReviewerStoreStub{},
		pullReqWatcherStore:    &pullReqWatcherStoreStub{},
		userGroupReviewerStore: &userGroupReviewerStoreStub{},
		userGroupService:       &userGroupServiceStub{},
	}
}

func TestNotifyPullReqStateReOpened_NotifiesAutoAssignedReviewers(t *testing.T) {
	t.Parallel()

	author := &types.PrincipalInfo{ID: 1, DisplayName: "Author"}
	codeOwner := &types.PrincipalInfo{ID: 2, DisplayName: "Alice"}
	defaultRev := &types.PrincipalInfo{ID: 3, DisplayName: "Bob"}
	notifClient := &reopenedTestClient{}
	svc := reopenedService(author, map[int64]*types.PrincipalInfo{
		author.ID: author, codeOwner.ID: codeOwner, defaultRev.ID: defaultRev,
	}, notifClient)

	event := &events.Event[*pullreqevents.ReopenedPayload]{
		Payload: &pullreqevents.ReopenedPayload{
			Base:        pullreqevents.Base{PullReqID: 20, TargetRepoID: 10, PrincipalID: author.ID},
			ReviewerIDs: []int64{codeOwner.ID, defaultRev.ID},
			ReviewerTypeByID: map[int64]enum.PullReqReviewerType{
				codeOwner.ID:  enum.PullReqReviewerTypeCodeOwners,
				defaultRev.ID: enum.PullReqReviewerTypeDefault,
			},
		},
	}

	require.NoError(t, svc.notifyPullReqStateReOpened(context.Background(), event))
	require.Len(t, notifClient.statePayloads, 1)
	require.Len(t, notifClient.reviewersAddedCalls, 1)
	require.Len(t, notifClient.reviewerAddedCalls, 2)
}

func TestNotifyPullReqStateReOpened_ExcludesAutoAssignedReviewersFromReopenEmail(t *testing.T) {
	t.Parallel()

	author := &types.PrincipalInfo{ID: 1, DisplayName: "Author"}
	existingRev := &types.PrincipalInfo{ID: 2, DisplayName: "Existing"}
	autoRev := &types.PrincipalInfo{ID: 3, DisplayName: "AutoUser"}
	existingGroupMember := &types.PrincipalInfo{ID: 4, DisplayName: "ExistingGroupMember"}
	autoGroupMember := &types.PrincipalInfo{ID: 5, DisplayName: "AutoGroupMember"}

	const (
		existingGroupID int64 = 100
		autoGroupID     int64 = 200
	)

	notifClient := &reopenedTestClient{}
	svc := reopenedService(author, map[int64]*types.PrincipalInfo{
		author.ID:              author,
		existingRev.ID:         existingRev,
		autoRev.ID:             autoRev,
		existingGroupMember.ID: existingGroupMember,
		autoGroupMember.ID:     autoGroupMember,
	}, notifClient)

	svc.pullReqReviewersStore = &pullReqReviewerStoreStub{
		reviewers: []*types.PullReqReviewer{
			{PrincipalID: existingRev.ID, Reviewer: *existingRev},
			{PrincipalID: autoRev.ID, Reviewer: *autoRev},
		},
	}
	svc.userGroupReviewerStore = &userGroupReviewerStoreStub{
		reviewers: []*types.UserGroupReviewer{
			{UserGroupID: existingGroupID},
			{UserGroupID: autoGroupID},
		},
	}
	svc.userGroupService = &groupMembersByGroupStub{
		byGroup: map[int64][]int64{
			existingGroupID: {existingGroupMember.ID},
			autoGroupID:     {autoGroupMember.ID},
		},
	}

	event := &events.Event[*pullreqevents.ReopenedPayload]{
		Payload: &pullreqevents.ReopenedPayload{
			Base:                 pullreqevents.Base{PullReqID: 20, TargetRepoID: 10, PrincipalID: author.ID},
			ReviewerIDs:          []int64{autoRev.ID},
			UserGroupReviewerIDs: []int64{autoGroupID},
			ReviewerTypeByID: map[int64]enum.PullReqReviewerType{
				autoRev.ID: enum.PullReqReviewerTypeCodeOwners,
			},
		},
	}

	require.NoError(t, svc.notifyPullReqStateReOpened(context.Background(), event))
	require.Len(t, notifClient.stateRecipients, 1)
	require.ElementsMatch(t,
		[]int64{author.ID, existingRev.ID, existingGroupMember.ID},
		recipientIDs(notifClient.stateRecipients[0]),
	)
	require.Len(t, notifClient.reviewersAddedCalls, 1)
	require.Len(t, notifClient.reviewerAddedCalls, 1)
	require.Equal(t, autoRev.ID, notifClient.reviewerAddedCalls[0].recipients[0].ID)
}

func TestNotifyPullReqStateReOpened_AllGroupsAutoAssignedSkipsGroupMemberLookup(t *testing.T) {
	t.Parallel()

	author := &types.PrincipalInfo{ID: 1, DisplayName: "Author"}
	notifClient := &reopenedTestClient{}
	svc := reopenedService(author, map[int64]*types.PrincipalInfo{author.ID: author}, notifClient)
	svc.userGroupReviewerStore = &userGroupReviewerStoreStub{
		reviewers: []*types.UserGroupReviewer{{UserGroupID: 200}},
	}
	svc.userGroupService = &userGroupServiceStub{err: errors.New("should not be called")}

	event := &events.Event[*pullreqevents.ReopenedPayload]{
		Payload: &pullreqevents.ReopenedPayload{
			Base:                 pullreqevents.Base{PullReqID: 20, TargetRepoID: 10, PrincipalID: author.ID},
			UserGroupReviewerIDs: []int64{200},
		},
	}

	require.NoError(t, svc.notifyPullReqStateReOpened(context.Background(), event))
	require.Len(t, notifClient.stateRecipients, 1)
	require.Equal(t, []int64{author.ID}, recipientIDs(notifClient.stateRecipients[0]))
}

type groupMembersByGroupStub struct {
	userGroupServiceStub
	byGroup map[int64][]int64
}

func (s *groupMembersByGroupStub) ListUserIDsByGroupIDs(_ context.Context, groupIDs []int64) ([]int64, error) {
	var ids []int64
	for _, gid := range groupIDs {
		ids = append(ids, s.byGroup[gid]...)
	}
	return ids, nil
}

func TestNotifyPullReqStateReOpened_NoAutoReviewersSendsOnlyStateEmail(t *testing.T) {
	t.Parallel()

	author := &types.PrincipalInfo{ID: 1, DisplayName: "Author"}
	notifClient := &reopenedTestClient{}
	svc := reopenedService(author, map[int64]*types.PrincipalInfo{author.ID: author}, notifClient)

	event := &events.Event[*pullreqevents.ReopenedPayload]{
		Payload: &pullreqevents.ReopenedPayload{
			Base: pullreqevents.Base{PullReqID: 20, TargetRepoID: 10, PrincipalID: author.ID},
		},
	}

	require.NoError(t, svc.notifyPullReqStateReOpened(context.Background(), event))
	require.Len(t, notifClient.statePayloads, 1)
	require.Empty(t, notifClient.reviewersAddedCalls)
	require.Empty(t, notifClient.reviewerAddedCalls)
}

func TestNotifyPullReqStateReOpened_ReviewerBatchErrorPropagates(t *testing.T) {
	t.Parallel()

	author := &types.PrincipalInfo{ID: 1, DisplayName: "Author"}
	reviewer := &types.PrincipalInfo{ID: 2, DisplayName: "Alice"}
	notifClient := &reopenedTestClient{testNotificationClient: testNotificationClient{
		reviewersAddedErr: errors.New("email service down"),
	}}
	svc := reopenedService(author, map[int64]*types.PrincipalInfo{
		author.ID: author, reviewer.ID: reviewer,
	}, notifClient)

	event := &events.Event[*pullreqevents.ReopenedPayload]{
		Payload: &pullreqevents.ReopenedPayload{
			Base:        pullreqevents.Base{PullReqID: 20, TargetRepoID: 10, PrincipalID: author.ID},
			ReviewerIDs: []int64{reviewer.ID},
		},
	}

	err := svc.notifyPullReqStateReOpened(context.Background(), event)
	require.ErrorContains(t, err, "failed to send batched email to author")
	require.Len(t, notifClient.statePayloads, 1)
}
