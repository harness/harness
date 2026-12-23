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
	"fmt"
	"testing"

	"github.com/harness/gitness/app/url"
	"github.com/harness/gitness/types/enum"

	"github.com/stretchr/testify/require"
)

// smTestProvider is a real url.Provider with the standalone defaults: git under /git, SSH on its own port.
func smTestProvider(t *testing.T) url.Provider {
	t.Helper()
	p, err := url.NewProvider(
		"http://localhost:3000", "http://localhost:3000", "https://git.example.com/api",
		"https://git.example.com/git", "ssh://git.example.com:3022", "git", true,
		"https://git.example.com", "https://git.example.com/registry",
	)
	require.NoError(t, err)
	return p
}

func TestResolveSubmoduleRepo_ImportingRepo(t *testing.T) {
	b := ctlNewBase(t)
	space := b.createSpace(t, "acct")
	repo := b.createRepo(t, space, "importing")
	repo.State = enum.RepoStateGitImport
	require.NoError(t, b.repos.Update(t.Context(), repo))

	c := &Controller{
		urlProvider: smTestProvider(t),
		repoFinder:  b.repoFinder,
		authorizer:  ctlAuthorizer{mode: ctlAllow},
	}
	got := c.resolveSubmoduleRepo(t.Context(), b.session(), "acct/main",
		"https://git.example.com/git/acct/importing.git")
	require.Nil(t, got)
}

func TestResolveSubmoduleRepo(t *testing.T) {
	b := ctlNewBase(t)
	space := b.createSpace(t, "acct")
	repo := b.createRepo(t, space, "agent")

	newCtrl := func(mode ctlAuthMode) *Controller {
		return &Controller{
			urlProvider: smTestProvider(t),
			repoFinder:  b.repoFinder,
			authorizer:  ctlAuthorizer{mode: mode},
		}
	}

	tests := []struct {
		name     string
		raw      string
		mode     ctlAuthMode
		wantRepo bool
	}{
		{"foreign host", "https://other.example.com/git/acct/agent.git", ctlAllow, false},
		{"unparsable url", "not a url", ctlAllow, false},
		{"readable repo", "https://git.example.com/git/acct/agent.git", ctlAllow, true},
		{"without git prefix", "https://git.example.com/acct/agent.git", ctlAllow, false},
		{"ssh form", "ssh://git@git.example.com:3022/acct/agent.git", ctlAllow, true},
		{"relative sibling", "../agent.git", ctlAllow, true},
		{"relative escape", "../../../agent.git", ctlAllow, false},
		{"missing repo", "https://git.example.com/git/acct/missing.git", ctlAllow, false},
		{"missing space", "https://git.example.com/git/nospace/agent.git", ctlAllow, false},
		{"single segment path", "https://git.example.com/git/agent.git", ctlAllow, false},
		{"numeric repo id", fmt.Sprintf("https://git.example.com/git/%d.git", repo.ID), ctlAllow, false},
		{"view denied", "https://git.example.com/git/acct/agent.git", ctlDeny, false},
		{"relative view denied", "../agent", ctlDeny, false},
		{"authorizer failure degrades", "https://git.example.com/git/acct/agent.git", ctlError, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := newCtrl(tt.mode).resolveSubmoduleRepo(t.Context(), b.session(), "acct/main", tt.raw)
			if !tt.wantRepo {
				require.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			require.Equal(t, repo.ID, got.ID)
		})
	}
}
