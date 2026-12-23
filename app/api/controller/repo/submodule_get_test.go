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

package repo

import (
	"context"
	"net/http"
	"testing"

	"github.com/harness/gitness/app/api/usererror"
	"github.com/harness/gitness/app/auth"
	"github.com/harness/gitness/app/auth/authz/authztest"
	"github.com/harness/gitness/app/services/refcache"
	storecache "github.com/harness/gitness/app/store/cache"
	"github.com/harness/gitness/app/url"
	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/git"
	gitnessstore "github.com/harness/gitness/store"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestGetSubmodule(t *testing.T) {
	ctx := t.Context()
	gitlink := &git.GetTreeNodeOutput{Node: crpTreeNode(git.TreeNodeModeCommit, git.TreeNodeTypeCommit, "agent")}

	newEnv := func(t *testing.T) *crpEnv {
		t.Helper()
		e := crpNewEnv(t)
		p, err := url.NewProvider(
			"http://localhost:3000", "http://localhost:3000", "https://git.example.com/api",
			"https://git.example.com/git", "ssh://git.example.com:3022", "git", true,
			"https://git.example.com", "https://git.example.com/registry",
		)
		require.NoError(t, err)
		e.c.urlProvider = p
		// The default harness finds repos by ID only; submodule URLs resolve by path.
		e.c.repoFinder = refcache.NewRepoFinder(
			e.c.repoStore,
			smMapCache[string, *types.SpacePath]{"space": {Value: "space", IsPrimary: true, SpaceID: 3}},
			&crpIDCache{repos: map[int64]*types.RepositoryCore{
				crpRepoID: {
					ID: crpRepoID, ParentID: 3, Identifier: crpRepoIdentifier, Path: crpRepoPath, GitUID: crpGitUID,
					DefaultBranch: crpDefaultBranch, State: enum.RepoStateActive,
				},
				smAgentRepoID: {
					ID: smAgentRepoID, ParentID: 3, Identifier: smAgentIdentifier, Path: smAgentRepoPath,
					GitUID: "agentuid", DefaultBranch: crpDefaultBranch, State: enum.RepoStateActive,
				},
			}},
			smMapCache[types.RepoCacheKey, int64]{
				{SpaceID: 3, RepoIdentifier: crpRepoIdentifier}: crpRepoID,
				{SpaceID: 3, RepoIdentifier: smAgentIdentifier}: smAgentRepoID,
			},
			storecache.Evictor[*types.RepositoryCore]{},
		)
		return e
	}

	t.Run("foreign url stays unresolved", func(t *testing.T) {
		e := newEnv(t)
		e.git.On("GetTreeNode", mock.Anything, mock.Anything).Return(gitlink, nil)
		e.git.On("GetSubmodule", mock.Anything, mock.Anything).Return(&git.GetSubmoduleOutput{
			Submodule: git.Submodule{Name: "agent", URL: "https://github.com/acme/agent.git"},
		}, nil)

		out, err := e.c.GetSubmodule(ctx, crpSession(), crpRepoRef, "", "agent")

		require.NoError(t, err)
		require.False(t, out.Resolved)
		require.Empty(t, out.RepoPath)
		require.Equal(t, "https://github.com/acme/agent.git", out.URL)
		require.Equal(t, "agent", out.Name)
		require.Equal(t, crpTestSHA.String(), out.CommitSHA)
	})

	t.Run("missing gitmodules entry still returns the commit", func(t *testing.T) {
		e := newEnv(t)
		e.git.On("GetTreeNode", mock.Anything, mock.Anything).Return(gitlink, nil)
		e.git.On("GetSubmodule", mock.Anything, mock.Anything).Return(nil, errors.NotFound("no .gitmodules"))

		out, err := e.c.GetSubmodule(ctx, crpSession(), crpRepoRef, "", "agent")

		require.NoError(t, err)
		require.False(t, out.Resolved)
		require.Equal(t, crpTestSHA.String(), out.CommitSHA)
	})

	t.Run("regular files are rejected", func(t *testing.T) {
		e := newEnv(t)
		e.git.On("GetTreeNode", mock.Anything, mock.Anything).Return(&git.GetTreeNodeOutput{
			Node: crpTreeNode(git.TreeNodeModeFile, git.TreeNodeTypeBlob, "a.txt"),
		}, nil)

		_, err := e.c.GetSubmodule(ctx, crpSession(), crpRepoRef, "", "a.txt")

		var uerr *usererror.Error
		require.ErrorAs(t, err, &uerr)
		require.Equal(t, http.StatusBadRequest, uerr.Status)
	})

	t.Run("url of a repo on this instance resolves", func(t *testing.T) {
		e := newEnv(t)
		e.git.On("GetTreeNode", mock.Anything, mock.Anything).Return(gitlink, nil)
		// A relative URL resolves against the parent repo path; "../repo.git" points at the parent itself,
		// the only repo the test store has.
		e.git.On("GetSubmodule", mock.Anything, mock.Anything).Return(&git.GetSubmoduleOutput{
			Submodule: git.Submodule{Name: "agent", URL: "../" + crpRepoIdentifier + ".git"},
		}, nil)

		out, err := e.c.GetSubmodule(ctx, crpSession(), crpRepoRef, "", "agent")

		require.NoError(t, err)
		require.True(t, out.Resolved)
		require.Equal(t, crpRepoPath, out.RepoPath)
	})

	t.Run("clone url of another repo on this instance resolves", func(t *testing.T) {
		e := newEnv(t)
		e.git.On("GetTreeNode", mock.Anything, mock.Anything).Return(gitlink, nil)
		e.git.On("GetSubmodule", mock.Anything, mock.Anything).Return(&git.GetSubmoduleOutput{
			Submodule: git.Submodule{Name: "agent", URL: smAgentCloneURL},
		}, nil)

		out, err := e.c.GetSubmodule(ctx, crpSession(), crpRepoRef, "", "agent")

		require.NoError(t, err)
		require.True(t, out.Resolved)
		require.Equal(t, smAgentRepoPath, out.RepoPath)
		require.Equal(t, smAgentCloneURL, out.URL)
	})

	t.Run("repo the caller can't view stays unresolved", func(t *testing.T) {
		e := newEnv(t)
		e.setAuthorizer(smDenyRepoAuthorizer{identifier: smAgentIdentifier})
		e.git.On("GetTreeNode", mock.Anything, mock.Anything).Return(gitlink, nil)
		e.git.On("GetSubmodule", mock.Anything, mock.Anything).Return(&git.GetSubmoduleOutput{
			Submodule: git.Submodule{Name: "agent", URL: smAgentCloneURL},
		}, nil)

		out, err := e.c.GetSubmodule(ctx, crpSession(), crpRepoRef, "", "agent")

		require.NoError(t, err)
		require.False(t, out.Resolved)
		require.Empty(t, out.RepoPath)
		require.Equal(t, smAgentCloneURL, out.URL)
	})

	t.Run("url of a missing repo stays unresolved", func(t *testing.T) {
		e := newEnv(t)
		e.git.On("GetTreeNode", mock.Anything, mock.Anything).Return(gitlink, nil)
		e.git.On("GetSubmodule", mock.Anything, mock.Anything).Return(&git.GetSubmoduleOutput{
			Submodule: git.Submodule{Name: "agent", URL: "../missing.git"},
		}, nil)

		out, err := e.c.GetSubmodule(ctx, crpSession(), crpRepoRef, "", "agent")

		require.NoError(t, err)
		require.False(t, out.Resolved)
		require.Empty(t, out.RepoPath)
	})
}

const (
	smAgentRepoID     int64 = 8
	smAgentIdentifier       = "agent"
	smAgentRepoPath         = "space/agent"
	smAgentCloneURL         = "https://git.example.com/git/space/agent.git"
)

// smDenyRepoAuthorizer allows everything except access to the repository with the given identifier.
type smDenyRepoAuthorizer struct {
	authztest.AllowAuthorizer
	identifier string
}

func (a smDenyRepoAuthorizer) Check(
	_ context.Context, _ *auth.Session, _ *types.Scope, resource *types.Resource, _ enum.Permission,
) (bool, error) {
	return resource == nil || resource.Type != enum.ResourceTypeRepo || resource.Identifier != a.identifier, nil
}

// smMapCache is a read-only cache backed by a map; missing keys are not found.
type smMapCache[K comparable, V any] map[K]V

func (c smMapCache[K, V]) Stats() (int64, int64) { return 0, 0 }

func (c smMapCache[K, V]) Get(_ context.Context, key K) (V, error) {
	v, ok := c[key]
	if !ok {
		return v, gitnessstore.ErrResourceNotFound
	}
	return v, nil
}

func (c smMapCache[K, V]) Evict(context.Context, K) {}
