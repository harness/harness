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

package pullreq

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/harness/gitness/app/api/controller"
	"github.com/harness/gitness/app/api/usererror"
	"github.com/harness/gitness/app/auth"
	"github.com/harness/gitness/app/services/automerge"
	"github.com/harness/gitness/app/services/settings"
	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/rs/zerolog/log"
)

type AutoMergeEnableInput struct {
	Method             enum.MergeMethod `json:"method"`
	Title              string           `json:"title"`
	Message            string           `json:"message"`
	DeleteSourceBranch bool             `json:"delete_source_branch"`
}

func (in *AutoMergeEnableInput) sanitize() error {
	if in.Method == "" {
		return usererror.BadRequest("Merge method must be provided.")
	}

	method, ok := in.Method.Sanitize()
	if !ok {
		return usererror.BadRequestf("Unsupported merge method: %q", in.Method)
	}

	in.Method = method

	// cleanup title / message (NOTE: git doesn't support white space only)
	in.Title = strings.TrimSpace(in.Title)
	in.Message = strings.TrimSpace(in.Message)

	if (in.Method == enum.MergeMethodRebase || in.Method == enum.MergeMethodFastForward) &&
		(in.Title != "" || in.Message != "") {
		return usererror.BadRequestf(
			"merge method %q doesn't support customizing commit title and message", in.Method)
	}

	return nil
}

func (c *Controller) AutoMergeEnable(
	ctx context.Context,
	session *auth.Session,
	repoRef string,
	pullreqNum int64,
	in *AutoMergeEnableInput,
) (*types.AutoMergeResponse, error) {
	if err := in.sanitize(); err != nil {
		return nil, err
	}

	targetRepo, err := c.getRepoCheckAccess(ctx, session, repoRef, enum.PermissionRepoPush)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire access to target repo: %w", err)
	}

	var autoMergeEnabled bool
	explicitlySet, err := c.settings.RepoGet(ctx, targetRepo.ID, settings.KeyAutoMergeEnabled, &autoMergeEnabled)
	if err != nil {
		return nil, fmt.Errorf("failed to get repo auto-merge enabled setting: %w", err)
	}
	if !explicitlySet || !autoMergeEnabled {
		return nil, usererror.BadRequest("Auto merge setting is not enabled for the repository.")
	}

	pr, err := c.pullreqStore.FindByNumber(ctx, targetRepo.ID, pullreqNum)
	if err != nil {
		return nil, fmt.Errorf("failed to get pull request by number: %w", err)
	}

	err = verifyIfAutoMergeable(pr)
	if err != nil {
		return nil, err
	}

	if c.mergeQueueService.IsEnqueued(pr) {
		return nil, usererror.BadRequest(
			"Enabling auto-merge is not allowed, because the pull request is in the merge queue.")
	}

	autoMerge := types.AutoMerge{
		PullReqID:    pr.ID,
		Requested:    time.Now().UnixMilli(),
		RequestedBy:  session.Principal.ID,
		MergeMethod:  in.Method,
		Title:        in.Title,
		Message:      in.Message,
		DeleteBranch: in.DeleteSourceBranch,
	}

	// Try to merge the pull request right now.

	prMerged, branchDeleted, err := c.autoMergeService.Merge(ctx, pr, types.AutoMergeInput{
		Principal:    session.Principal,
		MergeMethod:  autoMerge.MergeMethod,
		Title:        autoMerge.Title,
		Message:      autoMerge.Message,
		DeleteBranch: autoMerge.DeleteBranch,
	})
	if errors.Is(err, automerge.ErrMethodNotAllowed) {
		return nil, usererror.BadRequest("The provided merge method is not allowed by the rules.")
	}
	if err != nil &&
		!errors.Is(err, automerge.ErrNotEligible) &&
		!errors.Is(err, automerge.ErrRuleViolation) &&
		!errors.Is(err, automerge.ErrConflict) {
		return nil, fmt.Errorf("failed to merge pull request %d: %w", pr.ID, err)
	}

	// Merge didn't merge the PR, but has placed it in the merge queue instead.

	if prMerged != nil && prMerged.SubState == enum.PullReqSubStateMergeQueue {
		pr = prMerged
		return &types.AutoMergeResponse{
			MergeResponse:   nil,
			Requested:       autoMerge.Requested,
			RequestedBy:     session.Principal.ToPrincipalInfo(),
			PullReqState:    pr.State,
			PullReqSubState: pr.SubState,
			MergeMethod:     autoMerge.MergeMethod,
			Title:           autoMerge.Title,
			Message:         autoMerge.Message,
			DeleteBranch:    autoMerge.DeleteBranch,
		}, nil
	}

	// if merge succeeded we're done

	if prMerged != nil && prMerged.MergeMethod != nil && prMerged.MergeSHA != nil {
		pr = prMerged
		return &types.AutoMergeResponse{
			MergeResponse: &types.MergeResponse{
				SHA:           *pr.MergeSHA,
				BranchDeleted: branchDeleted,
			},
			Requested:       autoMerge.Requested,
			RequestedBy:     session.Principal.ToPrincipalInfo(),
			PullReqState:    pr.State,
			PullReqSubState: pr.SubState,
			MergeMethod:     autoMerge.MergeMethod,
			Title:           autoMerge.Title,
			Message:         autoMerge.Message,
			DeleteBranch:    autoMerge.DeleteBranch,
		}, nil
	}

	// otherwise add a new auto merge entry

	err = controller.TxOptLock(ctx, c.tx, func(ctx context.Context) error {
		pr, err = c.pullreqStore.Find(ctx, pr.ID)
		if err != nil {
			return fmt.Errorf("failed to find pull request by ID: %w", err)
		}

		err = verifyIfAutoMergeable(pr)
		if err != nil {
			return fmt.Errorf("pull request is not mergeable: %w", err)
		}

		pr.SubState = enum.PullReqSubStateAutoMerge
		pr.ActivitySeq++
		err = c.pullreqStore.Update(ctx, pr)
		if err != nil {
			return fmt.Errorf("failed to update pull request: %w", err)
		}

		err = c.autoMergeStore.Upsert(ctx, &autoMerge)
		if err != nil {
			return fmt.Errorf("failed to update auto merge state: %w", err)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to enable auto merge for the pull request: %w", err)
	}

	payload := &types.PullRequestActivityPayloadAutoMergeEnabled{
		MergeMethod: autoMerge.MergeMethod,
	}
	if _, errAct := c.activityStore.CreateWithPayload(ctx, pr, session.Principal.ID, payload, nil); errAct != nil {
		// non-critical error
		log.Ctx(ctx).Err(errAct).Msg("failed to write pull request activity after enabling auto-merge")
	}

	c.sseStreamer.Publish(ctx, targetRepo.ParentID, enum.SSETypePullReqAutoMergeEnabled, pr)

	return &types.AutoMergeResponse{
		MergeResponse:   nil,
		Requested:       autoMerge.Requested,
		RequestedBy:     session.Principal.ToPrincipalInfo(),
		PullReqState:    pr.State,
		PullReqSubState: pr.SubState,
		MergeMethod:     autoMerge.MergeMethod,
		Title:           autoMerge.Title,
		Message:         autoMerge.Message,
		DeleteBranch:    autoMerge.DeleteBranch,
	}, nil
}

func verifyIfAutoMergeable(pr *types.PullReq) error {
	if pr.IsLinked() {
		return usererror.BadRequest("Auto-merge is not supported for linked pull requests.")
	}

	if pr.Merged != nil {
		return usererror.BadRequest("Pull request already merged")
	}

	if pr.State != enum.PullReqStateOpen {
		return usererror.BadRequest("Pull request must be open")
	}

	if pr.IsDraft {
		return usererror.BadRequest("Draft pull requests can't be merged. Clear the draft flag first.")
	}

	return nil
}
