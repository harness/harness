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

package database_test

import (
	"context"
	"testing"

	"github.com/harness/gitness/app/store/database"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/gotidy/ptr"
)

// TestPullReqStore_AutoAssignPending verifies that the pending auto-assignment flag is
// persisted on create, and that the assignment clears it on update.
func TestPullReqStore_AutoAssignPending(t *testing.T) {
	db, teardown := setupDB(t)
	defer teardown()

	principalStore, spaceStore, spacePathStore, repoStore := setupStores(t, db)
	ctx := context.Background()

	createUser(ctx, t, principalStore)
	createSpace(ctx, t, spaceStore, spacePathStore, userID, 1, 0)
	createRepo(ctx, t, repoStore, 1, 1, 0)

	store := database.NewPullReqStore(db, activityPrincipalInfoCacheStub{})

	repoID := int64(1)
	pr := &types.PullReq{
		Number:              1,
		CreatedBy:           userID,
		State:               enum.PullReqStateOpen,
		IsDraft:             true,
		AutoAssignPending:   true,
		Title:               "draft",
		SourceRepoID:        &repoID,
		SourceBranch:        "feature",
		SourceSHA:           "1111111111111111111111111111111111111111",
		SourceSHAPushedBy:   ptr.Int64(userID),
		TargetRepoID:        repoID,
		TargetBranch:        "main",
		RootSpaceID:         1,
		RootSpaceIdentifier: "space_1",
		MergeCheckStatus:    enum.MergeCheckStatusUnchecked,
		RebaseCheckStatus:   enum.MergeCheckStatusUnchecked,
	}
	if err := store.Create(ctx, pr); err != nil {
		t.Fatalf("Create: %v", err)
	}

	assertPending := func(t *testing.T, want bool) {
		t.Helper()

		byID, err := store.Find(ctx, pr.ID)
		if err != nil {
			t.Fatalf("Find: %v", err)
		}
		if byID.AutoAssignPending != want {
			t.Fatalf("AutoAssignPending = %t, want %t", byID.AutoAssignPending, want)
		}

		byNumber, err := store.FindByNumber(ctx, repoID, pr.Number)
		if err != nil {
			t.Fatalf("FindByNumber: %v", err)
		}
		if byNumber.AutoAssignPending != want {
			t.Fatalf("AutoAssignPending = %t, want %t", byNumber.AutoAssignPending, want)
		}
	}

	assertPending(t, true)

	pr.IsDraft = false
	pr.AutoAssignPending = false
	if err := store.Update(ctx, pr); err != nil {
		t.Fatalf("Update: %v", err)
	}
	assertPending(t, false)

	// A pull request that never had the flag set reads back as not pending.
	other := &types.PullReq{
		Number:              2,
		CreatedBy:           userID,
		State:               enum.PullReqStateOpen,
		Title:               "ready",
		SourceRepoID:        &repoID,
		SourceBranch:        "feature-2",
		SourceSHA:           "2222222222222222222222222222222222222222",
		TargetRepoID:        repoID,
		TargetBranch:        "main",
		RootSpaceID:         1,
		RootSpaceIdentifier: "space_1",
		MergeCheckStatus:    enum.MergeCheckStatusUnchecked,
		RebaseCheckStatus:   enum.MergeCheckStatusUnchecked,
	}
	if err := store.Create(ctx, other); err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := store.Find(ctx, other.ID)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if got.AutoAssignPending {
		t.Fatal("AutoAssignPending must default to false")
	}
}
