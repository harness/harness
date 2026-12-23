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
	"fmt"

	"github.com/harness/gitness/app/api/controller"
	"github.com/harness/gitness/app/api/usererror"
	"github.com/harness/gitness/app/auth"
	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/git"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"
)

// GetSubmodule returns the submodule stored at path for the git ref (default branch if empty),
// including the repository of this instance it points to, if any.
func (c *Controller) GetSubmodule(
	ctx context.Context,
	session *auth.Session,
	repoRef, gitRef, path string,
) (*types.SubmoduleInfo, error) {
	repo, err := c.getRepoCheckAccess(ctx, session, repoRef, enum.PermissionRepoView)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire access to repo: %w", err)
	}

	if gitRef == "" {
		gitRef = repo.DefaultBranch
	}

	node, err := c.git.GetTreeNode(ctx, &git.GetTreeNodeParams{
		ReadParams: git.CreateReadParams(repo),
		GitREF:     gitRef,
		Path:       path,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read tree node %q at %q: %w", path, gitRef, err)
	}
	if node.Node.Mode != git.TreeNodeModeCommit {
		return nil, usererror.BadRequestf("Path %q is not a submodule.", path)
	}

	out := &types.SubmoduleInfo{Path: path, CommitSHA: node.Node.SHA}

	sm, err := c.git.GetSubmodule(ctx, &git.GetSubmoduleParams{
		ReadParams: git.CreateReadParams(repo),
		GitREF:     gitRef,
		Path:       path,
	})
	if err != nil {
		if errors.IsNotFound(err) {
			return out, nil // no .gitmodules entry: nothing to resolve.
		}
		return nil, fmt.Errorf("failed to read submodule of path %q: %w", path, err)
	}
	out.Name, out.URL = sm.Submodule.Name, sm.Submodule.URL

	subRepo := c.resolveSubmoduleRepo(ctx, session, repo.Path, out.URL)
	if subRepo != nil {
		out.Resolved = true
		out.RepoPath = subRepo.Path
	}

	return out, nil
}

// resolveSubmoduleRepo resolves a submodule URL to a repository of this instance the caller can view.
// See controller.ResolveSubmoduleRepo.
func (c *Controller) resolveSubmoduleRepo(
	ctx context.Context,
	session *auth.Session,
	parentRepoPath string,
	raw string,
) *types.RepositoryCore {
	return controller.ResolveSubmoduleRepo(ctx, c.urlProvider, parentRepoPath, raw,
		func(ctx context.Context, repoPath string) (*types.RepositoryCore, error) {
			return c.getRepoCheckAccess(ctx, session, repoPath, enum.PermissionRepoView)
		})
}
