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
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/git"
	"github.com/harness/gitness/git/api"
	"github.com/harness/gitness/git/hook"
	"github.com/harness/gitness/git/sharedrepo"
	gittypes "github.com/harness/gitness/git/types"
	mockgit "github.com/harness/gitness/mocks/git"
	mockstore "github.com/harness/gitness/mocks/store"
	"github.com/harness/gitness/types"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	realMainUID  = "aaaa1111"
	realAgentUID = "bbbb2222"
)

type noopHookClient struct{}

func (noopHookClient) PreReceive(context.Context, hook.PreReceiveInput) (hook.Output, error) {
	return hook.Output{}, nil
}

func (noopHookClient) Update(context.Context, hook.UpdateInput) (hook.Output, error) {
	return hook.Output{}, nil
}

func (noopHookClient) PostReceive(context.Context, hook.PostReceiveInput) (hook.Output, error) {
	return hook.Output{}, nil
}

type noopHookFactory struct{}

func (noopHookFactory) NewClient(map[string]string) (hook.Client, error) {
	return noopHookClient{}, nil
}

// realGit forwards the submodule related calls to a real git service and mocks the tree lookups,
// since git services cannot easily create gitlink entries.
type realGit struct {
	*mockgit.Interface
	svc *git.Service
}

func (g realGit) GetSubmodule(ctx context.Context, p *git.GetSubmoduleParams) (*git.GetSubmoduleOutput, error) {
	return g.svc.GetSubmodule(ctx, p)
}

func (g realGit) GetCommit(ctx context.Context, p *git.GetCommitParams) (*git.GetCommitOutput, error) {
	return g.svc.GetCommit(ctx, p)
}

func (g realGit) IsAncestor(ctx context.Context, p git.IsAncestorParams) (git.IsAncestorOutput, error) {
	return g.svc.IsAncestor(ctx, p)
}

func (g realGit) Diff(
	ctx context.Context, p *git.DiffParams, files ...api.FileDiffRequest,
) (<-chan *git.FileDiff, <-chan error) {
	return g.svc.Diff(ctx, p, files...)
}

type realGitFixture struct {
	ctrl    *Controller
	svc     *git.Service
	actor   git.Identity
	mocked  *mockgit.Interface
	base    *ctlBase
	root    string
	agentGD string
}

func newRealGitFixture(t *testing.T) *realGitFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	cfg := gittypes.Config{Root: t.TempDir(), HookPath: "/path/to/githook"}
	adapter, err := api.New(cfg, api.NewInMemoryLastCommitCache(time.Minute), nil)
	require.NoError(t, err)
	runners, err := sharedrepo.NewRunnerFactory(cfg.Root)
	require.NoError(t, err)
	svc, err := git.New(cfg, adapter, noopHookFactory{}, nil, runners)
	require.NoError(t, err)

	actor := git.Identity{Name: "Tester", Email: "tester@example.com"}
	for uid, files := range map[string][]git.File{
		// the PR repo has no .gitmodules at all.
		realMainUID: {{Path: "README.md", Content: []byte("main\n")}},
		realAgentUID: {
			{Path: "a.txt", Content: []byte("a\n")},
			{Path: "dir/b.txt", Content: []byte("b\n")},
		},
	} {
		_, err = svc.CreateRepository(t.Context(), &git.CreateRepositoryParams{
			RepoUID: uid, Actor: actor, DefaultBranch: "main", Files: files,
		})
		require.NoError(t, err)
	}

	b := ctlNewBase(t)
	space := b.createSpace(t, "acct")
	for name, uid := range map[string]string{"main": realMainUID, "agent": realAgentUID} {
		repo := b.createRepo(t, space, name)
		repo.GitUID = uid
		require.NoError(t, b.repos.Update(t.Context(), repo))
	}

	mocked := &mockgit.Interface{}
	prStore := &mockstore.PullReqStore{}
	prStore.On("FindByNumber", mock.Anything, mock.Anything).Return(&types.PullReq{}, nil)
	f := &realGitFixture{
		ctrl: &Controller{
			urlProvider:  smProvider{Provider: smTestProvider(t)},
			repoFinder:   b.repoFinder,
			authorizer:   ctlAuthorizer{mode: ctlAllow},
			git:          realGit{Interface: mocked, svc: svc},
			pullreqStore: prStore,
		},
		svc:     svc,
		actor:   actor,
		mocked:  mocked,
		base:    b,
		root:    cfg.Root,
		agentGD: filepath.Join(cfg.Root, "repos", realAgentUID[0:2], realAgentUID[2:4], realAgentUID[4:]+".git"),
	}

	// The PR repo gets a second commit, so "old-ref" and "main" resolve to different commits.
	mainGD := filepath.Join(cfg.Root, "repos", realMainUID[0:2], realMainUID[2:4], realMainUID[4:]+".git")
	f.gitCmd(t, mainGD, "branch", "old-ref", "main")
	next := f.gitCmd(t, mainGD, "commit-tree", "main^{tree}", "-p", "main", "-m", "next")
	f.gitCmd(t, mainGD, "update-ref", "refs/heads/main", next)

	return f
}

func (f *realGitFixture) gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t.t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t.t")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// mockPointers fakes the gitlink at smPath: old at the "old-ref" commit, new at the "main" commit.
func (f *realGitFixture) mockPointers(t *testing.T, oldSHA, newSHA string) {
	t.Helper()
	node := func(ref, commit string) {
		out, err := f.svc.GetCommit(t.Context(), &git.GetCommitParams{
			ReadParams: git.ReadParams{RepoUID: realMainUID}, Revision: ref,
		})
		require.NoError(t, err)
		resolved := out.Commit.SHA.String()
		f.mocked.On("GetTreeNode", mock.Anything, mock.MatchedBy(func(p *git.GetTreeNodeParams) bool {
			return p.GitREF == resolved && p.Path == smPath
		})).Return(&git.GetTreeNodeOutput{Node: git.TreeNode{Mode: git.TreeNodeModeCommit, SHA: commit}}, nil)
	}
	node("old-ref", oldSHA)
	node("main", newSHA)
}

func (f *realGitFixture) run(t *testing.T) (*types.SubmoduleDiff, error) {
	t.Helper()
	return f.ctrl.SubmoduleDiff(t.Context(), f.base.session(), "acct/main", 1, smPath, "old-ref", "main")
}

// TestSubmoduleDiff_NoGitmodulesFile checks both flavours of a missing .gitmodules entry against a real repo.
func TestSubmoduleDiff_NoGitmodulesFile(t *testing.T) {
	f := newRealGitFixture(t)
	f.mockPointers(t, smOld, smNew)

	// No .gitmodules file at the head ref.
	got, err := f.run(t)
	require.NoError(t, err)
	require.False(t, got.Resolved)
	require.Empty(t, got.URL)
	require.Equal(t, smNew, got.NewSHA)

	// .gitmodules exists but has no entry for the path.
	_, err = f.svc.CommitFiles(t.Context(), &git.CommitFilesParams{
		WriteParams: git.WriteParams{RepoUID: realMainUID, Actor: f.actor},
		Message:     "add gitmodules",
		Branch:      "main",
		Actions: []git.CommitFileAction{{
			Action: git.CreateAction, Path: ".gitmodules",
			Payload: []byte("[submodule \"other\"]\n\tpath = vendor/other\n\turl = https://example.com/o.git\n"),
		}},
	})
	require.NoError(t, err)
	f.mockPointers(t, smOld, smNew) // main moved to the new commit.

	got, err = f.run(t)
	require.NoError(t, err)
	require.False(t, got.Resolved)
	require.Empty(t, got.URL)
	require.Empty(t, got.Files)
}

// TestSubmoduleDiff_UnrelatedHistories checks that force-pushed (unrelated roots) pointers still produce a diff.
func TestSubmoduleDiff_UnrelatedHistories(t *testing.T) {
	f := newRealGitFixture(t)
	oldSHA := f.gitCmd(t, f.agentGD, "rev-parse", "main")
	emptyTree := f.gitCmd(t, f.agentGD, "hash-object", "-t", "tree", "-w", "--stdin")
	newSHA := f.gitCmd(t, f.agentGD, "commit-tree", emptyTree, "-m", "new root")
	f.mockPointers(t, oldSHA, newSHA)

	// the PR repo needs a .gitmodules at head pointing at the agent repo.
	rg, ok := f.ctrl.git.(realGit)
	require.True(t, ok)
	f.ctrl.git = realGitWithModules{realGit: rg, url: smURL}

	got, err := f.run(t)
	require.NoError(t, err)
	require.True(t, got.Resolved)
	require.Equal(t, types.SubmoduleDirectionDiverged, got.Direction)
	require.Empty(t, got.Error)
	require.Equal(t, 2, got.TotalFiles)
	require.Equal(t, "a.txt", got.Files[0].Path)
	require.Equal(t, "deleted", got.Files[0].Status)
	require.Equal(t, "dir/b.txt", got.Files[1].Path)
}

// TestSubmoduleDiff_UnrelatedHistoriesViaRPC repeats the unrelated histories case with the errors reshaped
// the way the gitrpc client reshapes them (typed error lost, invalid argument kept).
func TestSubmoduleDiff_UnrelatedHistoriesViaRPC(t *testing.T) {
	f := newRealGitFixture(t)
	oldSHA := f.gitCmd(t, f.agentGD, "rev-parse", "main")
	emptyTree := f.gitCmd(t, f.agentGD, "hash-object", "-t", "tree", "-w", "--stdin")
	newSHA := f.gitCmd(t, f.agentGD, "commit-tree", emptyTree, "-m", "new root")
	f.mockPointers(t, oldSHA, newSHA)

	rg, ok := f.ctrl.git.(realGit)
	require.True(t, ok)
	f.ctrl.git = rpcShapedGit{realGitWithModules: realGitWithModules{realGit: rg, url: smURL}}

	got, err := f.run(t)
	require.NoError(t, err)
	require.Equal(t, types.SubmoduleDirectionDiverged, got.Direction)
	require.Equal(t, 2, got.TotalFiles)
}

// rpcShapedGit maps the typed unrelated histories error of the diff stream to a plain invalid argument error,
// like gitrpc/service/errors.go (server) and gitrpc/errors.go (client) do.
type rpcShapedGit struct {
	realGitWithModules
}

func (g rpcShapedGit) Diff(
	ctx context.Context, p *git.DiffParams, files ...api.FileDiffRequest,
) (<-chan *git.FileDiff, <-chan error) {
	data, errs := g.realGitWithModules.Diff(ctx, p, files...)
	outData := make(chan *git.FileDiff)
	outErrs := make(chan error, 2)
	go func() {
		defer close(outData)
		defer close(outErrs)
		for fd := range data {
			outData <- fd
		}
		// the error is relayed before the data channel closes, so the reader can't miss it.
		for err := range errs {
			if unrelated := api.AsUnrelatedHistoriesError(err); unrelated != nil {
				err = errors.InvalidArgument(unrelated.Error())
			}
			outErrs <- err
		}
	}()
	return outData, outErrs
}

// realGitWithModules serves a fixed .gitmodules entry instead of reading it from the repo.
type realGitWithModules struct {
	realGit
	url string
}

func (g realGitWithModules) GetSubmodule(context.Context, *git.GetSubmoduleParams) (*git.GetSubmoduleOutput, error) {
	return &git.GetSubmoduleOutput{Submodule: git.Submodule{Name: "agent", URL: g.url}}, nil
}
