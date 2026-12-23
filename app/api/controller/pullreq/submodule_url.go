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

	"github.com/harness/gitness/app/api/controller"
	"github.com/harness/gitness/app/auth"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"
)

// resolveSubmoduleRepo resolves a submodule URL to a repository of this instance the caller can view.
// See controller.ResolveSubmoduleRepo.
func (c *Controller) resolveSubmoduleRepo(
	ctx context.Context,
	session *auth.Session,
	prRepoPath string,
	raw string,
) *types.RepositoryCore {
	return controller.ResolveSubmoduleRepo(ctx, c.urlProvider, prRepoPath, raw,
		func(ctx context.Context, repoPath string) (*types.RepositoryCore, error) {
			return c.getRepoCheckAccess(ctx, session, repoPath, enum.PermissionRepoView)
		})
}
