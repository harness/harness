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

package controller

import (
	"context"

	apiauth "github.com/harness/gitness/app/api/auth"
	"github.com/harness/gitness/app/url"
	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/store"
	"github.com/harness/gitness/types"

	"github.com/rs/zerolog/log"
)

// ResolveSubmoduleRepo resolves a submodule URL to a repository of this instance.
// The URL is matched against the clone URLs this instance generates (HTTP and SSH, including any path prefix);
// relative URLs resolve against parentRepoPath, the path of the repository that contains the submodule.
// getRepo must look up the repository and check that the caller may view it.
// It returns nil if the URL points to another host, the repository doesn't exist,
// the caller isn't allowed to view it, or the repository is importing/migrating
// (the cases are intentionally indistinguishable).
func ResolveSubmoduleRepo(
	ctx context.Context,
	urlProvider url.Provider,
	parentRepoPath string,
	raw string,
	getRepo func(ctx context.Context, repoPath string) (*types.RepositoryCore, error),
) *types.RepositoryCore {
	repoPath, ok := url.RepoPathFromCloneURL(ctx, urlProvider, raw, parentRepoPath)
	if !ok {
		return nil
	}

	repo, err := getRepo(ctx, repoPath)
	if err != nil {
		if errors.IsNotFound(err) || errors.Is(err, store.ErrResourceNotFound) || apiauth.IsNoAccess(err) ||
			errors.IsPreconditionFailed(err) {
			return nil // missing and forbidden repos must look the same.
		}
		// A failure to resolve the link must not fail the whole request: degrade to an unresolved submodule.
		log.Ctx(ctx).Warn().Err(err).Str("submodule_repo_path", repoPath).
			Msg("failed to resolve submodule repository")
		return nil
	}

	return repo
}
