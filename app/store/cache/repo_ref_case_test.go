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

package cache_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/harness/gitness/app/store"
	"github.com/harness/gitness/app/store/cache"
	"github.com/harness/gitness/types"

	"github.com/stretchr/testify/require"
)

// caseRepoStore mimics the database: repo identifiers are unique and matched case-insensitively.
type caseRepoStore struct {
	store.RepoStore

	mu          sync.Mutex
	repos       map[int64]types.Repository
	activeCalls atomic.Int32
}

func (s *caseRepoStore) FindActiveByUID(_ context.Context, parentID int64, uid string) (*types.Repository, error) {
	s.activeCalls.Add(1)

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, r := range s.repos {
		if r.ParentID == parentID && strings.EqualFold(r.Identifier, uid) {
			return &r, nil
		}
	}

	return nil, errRstNotFound
}

func (s *caseRepoStore) put(r types.Repository) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repos[r.ID] = r
}

func TestRepoRefCache_KeyIsCaseInsensitive(t *testing.T) {
	ctx := context.Background()
	bus := rstNewBus()
	spaceEvictor := cache.NewEvictor[*types.SpaceCore]("ns", "space", bus)
	repoEvictor := cache.NewEvictor[*types.RepositoryCore]("ns", "repo", bus)

	repos := &caseRepoStore{repos: map[int64]types.Repository{}}
	repos.put(types.Repository{ID: 1, ParentID: 7, Identifier: "Backend"})

	c := cache.NewRepoRefCache(ctx, repos, spaceEvictor, repoEvictor, time.Minute)

	lower := types.RepoCacheKey{SpaceID: 7, RepoIdentifier: "backend"}
	stored := types.RepoCacheKey{SpaceID: 7, RepoIdentifier: "Backend"}

	// Every spelling shares one entry: the second lookup is served from the cache.
	id, err := c.Get(ctx, lower)
	require.NoError(t, err)
	require.Equal(t, int64(1), id)

	id, err = c.Get(ctx, stored)
	require.NoError(t, err)
	require.Equal(t, int64(1), id)
	require.Equal(t, int32(1), repos.activeCalls.Load())

	hits, misses := c.Stats()
	require.Equal(t, int64(1), hits)
	require.Equal(t, int64(1), misses)

	// Rename "Backend" to "Backend-legacy" and create a new repo "backend".
	// Evicting the old repo (by its stored spelling) must drop the entry primed by the lowercase request.
	repos.put(types.Repository{ID: 1, ParentID: 7, Identifier: "Backend-legacy"})
	repos.put(types.Repository{ID: 2, ParentID: 7, Identifier: "backend"})
	repoEvictor.Evict(ctx, &types.RepositoryCore{ID: 1, ParentID: 7, Identifier: "Backend"})

	require.Eventually(t, func() bool {
		gotID, getErr := c.Get(ctx, lower)
		return getErr == nil && gotID == 2
	}, 5*time.Second, 10*time.Millisecond, "lowercase spelling must resolve to the new repo, not the renamed one")
}
