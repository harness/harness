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
	stderrors "errors"
	"testing"

	apiauth "github.com/harness/gitness/app/api/auth"
	"github.com/harness/gitness/app/url"
	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/store"
	"github.com/harness/gitness/types"

	"github.com/stretchr/testify/require"
)

func TestResolveSubmoduleRepo(t *testing.T) {
	p, err := url.NewProvider(
		"http://localhost:3000", "http://localhost:3000", "https://git.example.com/api",
		"https://git.example.com/git", "ssh://git.example.com:3022", "git", true,
		"https://git.example.com", "https://git.example.com/registry",
	)
	require.NoError(t, err)

	agent := &types.RepositoryCore{ID: 2, Path: "space/agent"}

	tests := []struct {
		name     string
		raw      string
		repo     *types.RepositoryCore
		repoErr  error
		want     *types.RepositoryCore
		wantPath string // the path passed to getRepo; empty if getRepo must not be called.
	}{
		{name: "absolute clone url", raw: "https://git.example.com/git/space/agent.git", repo: agent, want: agent,
			wantPath: "space/agent"},
		{name: "relative url", raw: "../agent.git", repo: agent, want: agent, wantPath: "space/agent"},
		{name: "foreign host", raw: "https://github.com/acme/agent.git"},
		{name: "not found", raw: "../agent.git", repoErr: errors.NotFound("repo"), wantPath: "space/agent"},
		{name: "store not found", raw: "../agent.git", repoErr: store.ErrResourceNotFound, wantPath: "space/agent"},
		{name: "forbidden", raw: "../agent.git", repoErr: apiauth.ErrForbidden, wantPath: "space/agent"},
		{name: "importing", raw: "../agent.git", repoErr: errors.PreconditionFailed("importing"),
			wantPath: "space/agent"},
		{name: "unexpected error degrades", raw: "../agent.git", repoErr: stderrors.New("db down"),
			wantPath: "space/agent"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotPath string
			got := ResolveSubmoduleRepo(t.Context(), p, "space/main", tt.raw,
				func(_ context.Context, repoPath string) (*types.RepositoryCore, error) {
					gotPath = repoPath
					return tt.repo, tt.repoErr
				})
			require.Equal(t, tt.want, got)
			require.Equal(t, tt.wantPath, gotPath)
		})
	}
}
