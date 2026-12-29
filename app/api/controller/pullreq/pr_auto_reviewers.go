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
	"slices"

	"github.com/harness/gitness/app/auth"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/rs/zerolog/log"
	"golang.org/x/exp/maps"
)

// autoAssignedReviewers holds the rule based reviewers of a pull request, split by source
// (code owners / default) so activities and notifications keep their reason, and merged so they
// can be written in one go. It is resolved on creation of a non-draft pull request and once when
// a draft pull request first becomes ready for review.
type autoAssignedReviewers struct {
	ownerUsers        map[int64]*types.PrincipalInfo
	ownerUserGroups   map[int64]*types.UserGroup
	defaultUsers      map[int64]*types.PrincipalInfo
	defaultUserGroups map[int64]*types.UserGroup

	allUsers      map[int64]*types.PrincipalInfo
	allUserGroups map[int64]*types.UserGroup
}

// prepareAutoAssignedReviewers resolves the code owner and default reviewers of the branch rules
// matching targetBranch. The author is never included. Code owner resolution failures are logged
// and skipped, as on pull request creation.
func (c *Controller) prepareAutoAssignedReviewers(
	ctx context.Context,
	session *auth.Session,
	targetRepo *types.RepositoryCore,
	targetBranch string,
	mergeBaseSHA string,
	sourceSHA string,
	authorID int64,
	bypassRules bool,
) (*autoAssignedReviewers, error) {
	out, err := c.createPullReqVerify(ctx, session, targetRepo, targetBranch, bypassRules)
	if err != nil {
		return nil, fmt.Errorf("failed to get create pull request protection: %w", err)
	}

	ownerUsers, ownerUserGroups := c.prepareCodeOwnerReviewers(
		ctx, out.RequestCodeOwners, targetRepo, targetBranch, mergeBaseSHA, sourceSHA, authorID,
	)

	defaultUsers, defaultUserGroups, err := c.getDefaultReviewers(
		ctx, authorID, out.DefaultReviewerIDs, out.DefaultGroupReviewerIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare default reviewers: %w", err)
	}

	reviewers := &autoAssignedReviewers{
		ownerUsers:        ownerUsers,
		ownerUserGroups:   ownerUserGroups,
		defaultUsers:      defaultUsers,
		defaultUserGroups: defaultUserGroups,
		allUsers:          make(map[int64]*types.PrincipalInfo, len(ownerUsers)+len(defaultUsers)),
		allUserGroups:     make(map[int64]*types.UserGroup, len(ownerUserGroups)+len(defaultUserGroups)),
	}
	reviewers.mergeInto(reviewers.allUsers, reviewers.allUserGroups)

	return reviewers, nil
}

// prepareCodeOwnerReviewers resolves the CODEOWNERS-based reviewers, logging and skipping
// failures so a broken or temporarily unreadable CODEOWNERS file does not block the transition.
func (c *Controller) prepareCodeOwnerReviewers(
	ctx context.Context,
	requestCodeOwners bool,
	targetRepo *types.RepositoryCore,
	targetBranch string,
	mergeBaseSHA string,
	sourceSHA string,
	authorID int64,
) (map[int64]*types.PrincipalInfo, map[int64]*types.UserGroup) {
	ownerUsers, ownerUserGroups, err := c.getCodeOwnerReviewers(
		ctx, requestCodeOwners, authorID, targetRepo, targetBranch, mergeBaseSHA, sourceSHA,
	)
	if err != nil {
		// error on codeowners can happen due to multiple reasons like file not exist or incorrect file format
		// logging the error is good enough
		log.Ctx(ctx).Warn().Err(err).Msg("failed to prepare code owner reviewers")
	}

	return ownerUsers, ownerUserGroups
}

// mergeInto adds the auto-assigned reviewers to the given maps, without replacing entries
// that are already present (e.g. explicitly requested reviewers).
func (r *autoAssignedReviewers) mergeInto(
	userReviewerMap map[int64]*types.PrincipalInfo,
	userGroupReviewerMap map[int64]*types.UserGroup,
) {
	for _, source := range []map[int64]*types.PrincipalInfo{r.ownerUsers, r.defaultUsers} {
		for id, reviewer := range source {
			if _, ok := userReviewerMap[id]; !ok {
				userReviewerMap[id] = reviewer
			}
		}
	}
	for _, source := range []map[int64]*types.UserGroup{r.ownerUserGroups, r.defaultUserGroups} {
		for id, userGroup := range source {
			if _, ok := userGroupReviewerMap[id]; !ok {
				userGroupReviewerMap[id] = userGroup
			}
		}
	}
}

// activityCount is the number of reviewer activity entries the assignment writes: one per
// non-empty source of users and of user groups.
func (r *autoAssignedReviewers) activityCount() int64 {
	var count int64
	for _, source := range []map[int64]*types.PrincipalInfo{r.ownerUsers, r.defaultUsers} {
		if len(source) > 0 {
			count++
		}
	}
	for _, source := range []map[int64]*types.UserGroup{r.ownerUserGroups, r.defaultUserGroups} {
		if len(source) > 0 {
			count++
		}
	}
	return count
}

// filterExisting drops reviewers and user groups that are already on the pull request, so a
// reviewer added or self-assigned while the pull request was a draft is neither duplicated nor
// notified again.
func (r *autoAssignedReviewers) filterExisting(
	existingUsers []*types.PullReqReviewer,
	existingUserGroups []*types.UserGroupReviewer,
) {
	for _, reviewer := range existingUsers {
		delete(r.ownerUsers, reviewer.PrincipalID)
		delete(r.defaultUsers, reviewer.PrincipalID)
		delete(r.allUsers, reviewer.PrincipalID)
	}
	for _, userGroup := range existingUserGroups {
		delete(r.ownerUserGroups, userGroup.UserGroupID)
		delete(r.defaultUserGroups, userGroup.UserGroupID)
		delete(r.allUserGroups, userGroup.UserGroupID)
	}
}

// trimToLimit keeps at most limit distinct auto-assigned reviewers (users and user groups
// combined) and returns the number dropped. Code owners are kept ahead of default reviewers,
// ordered by ID for determinism, so a draft pull request can still become ready even if rule
// based reviewers would otherwise push it past MaxPullReqReviewers.
func (r *autoAssignedReviewers) trimToLimit(limit int) int {
	total := len(r.allUsers) + len(r.allUserGroups)
	if limit < 0 {
		limit = 0
	}
	if total <= limit {
		return 0
	}

	remaining := limit
	keptUsers := make(map[int64]struct{}, remaining)
	keptGroups := make(map[int64]struct{}, remaining)

	keepUsers := func(source map[int64]*types.PrincipalInfo) {
		ids := maps.Keys(source)
		slices.Sort(ids)
		for _, id := range ids {
			if _, ok := keptUsers[id]; ok {
				continue
			}
			if remaining == 0 {
				break
			}
			keptUsers[id] = struct{}{}
			remaining--
		}
	}
	keepGroups := func(source map[int64]*types.UserGroup) {
		ids := maps.Keys(source)
		slices.Sort(ids)
		for _, id := range ids {
			if _, ok := keptGroups[id]; ok {
				continue
			}
			if remaining == 0 {
				break
			}
			keptGroups[id] = struct{}{}
			remaining--
		}
	}

	keepUsers(r.ownerUsers)
	keepGroups(r.ownerUserGroups)
	keepUsers(r.defaultUsers)
	keepGroups(r.defaultUserGroups)

	for _, source := range []map[int64]*types.PrincipalInfo{r.ownerUsers, r.defaultUsers, r.allUsers} {
		for id := range source {
			if _, ok := keptUsers[id]; !ok {
				delete(source, id)
			}
		}
	}
	for _, source := range []map[int64]*types.UserGroup{r.ownerUserGroups, r.defaultUserGroups, r.allUserGroups} {
		for id := range source {
			if _, ok := keptGroups[id]; !ok {
				delete(source, id)
			}
		}
	}

	return total - (len(r.allUsers) + len(r.allUserGroups))
}

// storeActivities writes the reviewer activities, one per source, in the activity sequence slots
// reserved for the assignment.
func (c *Controller) storeAutoAssignedReviewerActivities(
	ctx context.Context,
	pr *types.PullReq,
	authorID int64,
	reviewers *autoAssignedReviewers,
) {
	if reviewers == nil {
		return
	}
	c.storeCreateReviewerActivity(ctx, pr, authorID, maps.Keys(reviewers.ownerUsers), enum.PullReqReviewerTypeCodeOwners)
	c.storeCreateUserGroupReviewerActivity(
		ctx, pr, authorID, maps.Keys(reviewers.ownerUserGroups), enum.PullReqReviewerTypeCodeOwners,
	)
	c.storeCreateReviewerActivity(
		ctx, pr, authorID, maps.Keys(reviewers.defaultUsers), enum.PullReqReviewerTypeDefault,
	)
	c.storeCreateUserGroupReviewerActivity(
		ctx, pr, authorID, maps.Keys(reviewers.defaultUserGroups), enum.PullReqReviewerTypeDefault,
	)
}

// notifyUserGroups emits one usergroup-reviewer-added event per source, so members learn why
// they were added.
func (c *Controller) notifyAutoAssignedUserGroupReviewers(
	ctx context.Context,
	session *auth.Session,
	pr *types.PullReq,
	reviewers *autoAssignedReviewers,
) {
	if reviewers == nil {
		return
	}
	c.notifyUserGroupReviewersAdded(ctx, session, pr, reviewers.ownerUserGroups, enum.PullReqReviewerTypeCodeOwners)
	c.notifyUserGroupReviewersAdded(ctx, session, pr, reviewers.defaultUserGroups, enum.PullReqReviewerTypeDefault)
}
