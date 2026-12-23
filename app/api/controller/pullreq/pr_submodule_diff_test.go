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
	"fmt"
	"strings"
	"testing"

	"github.com/harness/gitness/app/api/usererror"
	"github.com/harness/gitness/app/auth"
	"github.com/harness/gitness/app/url"
	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/git"
	gitenum "github.com/harness/gitness/git/enum"
	"github.com/harness/gitness/git/sha"
	mockgit "github.com/harness/gitness/mocks/git"
	mockstore "github.com/harness/gitness/mocks/store"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	smPath      = "libs/agent"
	smMergeBase = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	smSource    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	smOld       = "1111111111111111111111111111111111111111"
	smNew       = "2222222222222222222222222222222222222222"
	smURL       = "https://git.example.com/git/acct/agent.git" // the standalone clone URL form.
)

// smProvider is a real url.Provider (see smTestProvider) with predictable compare URLs.
type smProvider struct {
	url.Provider
}

func (smProvider) GenerateUICompareURL(_ context.Context, repoPath, ref1, ref2 string) string {
	return fmt.Sprintf("https://ui/%s/compare/%s...%s", repoPath, ref1, ref2)
}

// smAuthzError makes smAuthorizer fail with an unclassified error for the submodule repo.
const smAuthzError = "!error"

// smAuthorizer allows everything except resources whose identifier contains the denied substring.
type smAuthorizer struct {
	ctlAuthorizer
	denied string
}

func (a smAuthorizer) Check(
	_ context.Context, _ *auth.Session, _ *types.Scope, res *types.Resource, _ enum.Permission,
) (bool, error) {
	if a.denied == smAuthzError && strings.Contains(res.Identifier, "agent") {
		return false, errors.New("authorizer unavailable")
	}
	return a.denied == "" || !strings.Contains(res.Identifier, a.denied), nil
}

type smFixture struct {
	ctrl    *Controller
	git     *mockgit.Interface
	prStore *mockstore.PullReqStore
	base    *ctlBase
	mainRef string
	// revs maps the revisions of the PR repo to the commit SHAs they resolve to; others are not found.
	revs map[string]string
}

func newSMFixture(t *testing.T, denied string) *smFixture {
	t.Helper()
	b := ctlNewBase(t)
	space := b.createSpace(t, "acct")
	b.createRepo(t, space, "main")
	b.createRepo(t, space, "agent")

	f := &smFixture{
		base: b, git: &mockgit.Interface{}, prStore: &mockstore.PullReqStore{}, mainRef: "acct/main",
		revs: map[string]string{smMergeBase: smMergeBase, smSource: smSource},
	}
	f.ctrl = &Controller{
		urlProvider:  smProvider{Provider: smTestProvider(t)},
		repoFinder:   b.repoFinder,
		authorizer:   smAuthorizer{denied: denied},
		git:          f.git,
		pullreqStore: f.prStore,
	}
	f.prStore.On("FindByNumber", mock.Anything, mock.Anything).
		Return(&types.PullReq{MergeBaseSHA: smMergeBase, SourceSHA: smSource}, nil)
	// Revisions of the PR repo resolve through revs. Registered first, so it takes precedence over
	// the catch-all GetCommit expectations tests add for the submodule repo.
	f.git.On("GetCommit", mock.Anything, mock.MatchedBy(func(p *git.GetCommitParams) bool {
		return p.RepoUID == "git-main"
	})).Return(func(_ context.Context, p *git.GetCommitParams) (*git.GetCommitOutput, error) {
		resolved, ok := f.revs[p.Revision]
		if !ok {
			return nil, errors.NotFound("revision not found")
		}
		return &git.GetCommitOutput{Commit: git.Commit{SHA: sha.Must(resolved)}}, nil
	}).Maybe()
	t.Cleanup(func() { f.git.AssertExpectations(t) })
	return f
}

// treeAt fakes the tree entry of smPath at ref: a submodule pointer, a plain file or (empty sha) nothing.
func (f *smFixture) treeAt(ref, commit string, mode git.TreeNodeMode) {
	matcher := mock.MatchedBy(func(p *git.GetTreeNodeParams) bool { return p.GitREF == ref && p.Path == smPath })
	if commit == "" {
		f.git.On("GetTreeNode", mock.Anything, matcher).Return(nil, errors.NotFound("path not found")).Once()
		return
	}
	f.git.On("GetTreeNode", mock.Anything, matcher).
		Return(&git.GetTreeNodeOutput{Node: git.TreeNode{Mode: mode, SHA: commit, Path: smPath}}, nil).Once()
}

func (f *smFixture) gitmodules(ref, url string) {
	matcher := mock.MatchedBy(func(p *git.GetSubmoduleParams) bool { return p.GitREF == ref && p.Path == smPath })
	if url == "" {
		f.git.On("GetSubmodule", mock.Anything, matcher).Return(nil, errors.NotFound("no entry")).Once()
		return
	}
	f.git.On("GetSubmodule", mock.Anything, matcher).
		Return(&git.GetSubmoduleOutput{Submodule: git.Submodule{Name: "agent", URL: url}}, nil).Once()
}

func (f *smFixture) commitsExist() {
	f.git.On("GetCommit", mock.Anything, mock.Anything).Return(&git.GetCommitOutput{}, nil)
}

func (f *smFixture) ancestor(ancestor, descendant string, result bool) {
	f.git.On("IsAncestor", mock.Anything, mock.MatchedBy(func(p git.IsAncestorParams) bool {
		return p.AncestorCommitSHA.String() == ancestor && p.DescendantCommitSHA.String() == descendant
	})).Return(git.IsAncestorOutput{Ancestor: result}, nil).Once()
}

// diff fakes the submodule diff stream with n files; wantMergeBase asserts the MergeBase flag.
func (f *smFixture) diff(n int, wantMergeBase bool) {
	// Git streams files ordered by path; the first two are swapped, since the controller must order by path.
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	if n > 1 {
		order[0], order[1] = 1, 0
	}
	files := make(chan *git.FileDiff, n)
	for _, i := range order {
		files <- &git.FileDiff{Path: fmt.Sprintf("dir/f%03d.go", i), Status: gitenum.FileDiffStatusAdded, Additions: 3}
	}
	close(files)
	errs := make(chan error) // stays open: the stream ends when the file channel closes.
	f.git.On("Diff", mock.Anything, mock.MatchedBy(func(p *git.DiffParams) bool {
		return p.BaseRef == smOld && p.HeadRef == smNew && p.MergeBase == wantMergeBase && !p.IncludePatch
	})).Return((<-chan *git.FileDiff)(files), (<-chan error)(errs)).Once()
}

func (f *smFixture) run(t *testing.T, base, head string) (*types.SubmoduleDiff, error) {
	t.Helper()
	return f.ctrl.SubmoduleDiff(t.Context(), f.base.session(), f.mainRef, 1, smPath, base, head)
}

// forwardFixture is an updated submodule that resolves to a readable repo with two changed files.
func forwardFixture(t *testing.T) *smFixture {
	f := newSMFixture(t, "")
	f.treeAt(smMergeBase, smOld, git.TreeNodeModeCommit)
	f.treeAt(smSource, smNew, git.TreeNodeModeCommit)
	f.gitmodules(smSource, smURL)
	f.commitsExist()
	return f
}

func TestSubmoduleDiff_Forward(t *testing.T) {
	f := forwardFixture(t)
	f.ancestor(smOld, smNew, true)
	f.diff(2, false)

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	require.Equal(t, types.SubmoduleStatusUpdated, got.Status)
	require.Equal(t, types.SubmoduleDirectionForward, got.Direction)
	require.True(t, got.Resolved)
	require.Equal(t, 2, got.TotalFiles)
	require.False(t, got.Truncated)
	require.Equal(t, "agent", got.Name)
	require.Equal(t, smURL, got.URL)
	require.Equal(t, smOld, got.OldSHA)
	require.Equal(t, smNew, got.NewSHA)
	require.Equal(t, "acct/agent", got.RepoPath)
	require.Equal(t, "https://ui/acct/agent/compare/"+smOld+"..."+smNew, got.CompareURL)
	require.Empty(t, got.Error)
	require.Equal(t, []types.SubmoduleDiffFile{
		{Path: "dir/f000.go", Status: "added", Additions: 3},
		{Path: "dir/f001.go", Status: "added", Additions: 3},
	}, got.Files)
}

// TestSubmoduleDiff_RelativeURL checks that a relative submodule URL resolves against the PR repo path.
func TestSubmoduleDiff_RelativeURL(t *testing.T) {
	f := newSMFixture(t, "")
	f.treeAt(smMergeBase, smOld, git.TreeNodeModeCommit)
	f.treeAt(smSource, smNew, git.TreeNodeModeCommit)
	f.gitmodules(smSource, "../agent.git")
	f.commitsExist()
	f.ancestor(smOld, smNew, true)
	f.diff(1, false)

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	require.True(t, got.Resolved)
	require.Equal(t, "acct/agent", got.RepoPath)
}

func TestSubmoduleDiff_Added(t *testing.T) {
	f := newSMFixture(t, "")
	f.treeAt(smMergeBase, "", "")
	f.treeAt(smSource, smNew, git.TreeNodeModeCommit)
	f.gitmodules(smSource, smURL)

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	require.Equal(t, types.SubmoduleStatusAdded, got.Status)
	require.Empty(t, got.OldSHA)
	require.Equal(t, smNew, got.NewSHA)
	require.True(t, got.Resolved)
	require.Empty(t, got.Direction)
	require.Empty(t, got.Files)
}

func TestSubmoduleDiff_Removed(t *testing.T) {
	f := newSMFixture(t, "")
	f.treeAt(smMergeBase, smOld, git.TreeNodeModeCommit)
	f.treeAt(smSource, "", "")
	f.gitmodules(smMergeBase, smURL) // .gitmodules is read at the base ref.

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	require.Equal(t, types.SubmoduleStatusRemoved, got.Status)
	require.Equal(t, smOld, got.OldSHA)
	require.Empty(t, got.NewSHA)
	require.Equal(t, smURL, got.URL)
	require.Empty(t, got.Direction)
}

func TestSubmoduleDiff_Rewound(t *testing.T) {
	f := forwardFixture(t)
	f.ancestor(smOld, smNew, false)
	f.ancestor(smNew, smOld, true)
	f.diff(1, false)

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	require.Equal(t, types.SubmoduleDirectionRewound, got.Direction)
	require.Equal(t, 1, got.TotalFiles)
	// The compare view lists the commits reachable from its head, so a rewound pointer is compared reversed.
	require.Equal(t, "https://ui/acct/agent/compare/"+smNew+"..."+smOld, got.CompareURL)
}

func TestSubmoduleDiff_Diverged(t *testing.T) {
	f := forwardFixture(t)
	f.ancestor(smOld, smNew, false)
	f.ancestor(smNew, smOld, false)
	f.diff(1, true) // diverged uses a merge-base diff.

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	require.Equal(t, types.SubmoduleDirectionDiverged, got.Direction)
	require.Equal(t, 1, got.TotalFiles)
}

// TestSubmoduleDiff_DivergedUnrelatedViaRPC checks the unrelated-histories fallback with the error shape the gitrpc
// client produces: the typed error is lost and only an invalid argument error arrives.
func TestSubmoduleDiff_DivergedUnrelatedViaRPC(t *testing.T) {
	f := forwardFixture(t)
	f.ancestor(smOld, smNew, false)
	f.ancestor(smNew, smOld, false)
	errs := make(chan error, 1)
	errs <- errors.InvalidArgument("fatal: refusing to merge unrelated histories")
	f.git.On("Diff", mock.Anything, mock.MatchedBy(func(p *git.DiffParams) bool { return p.MergeBase })).
		Return((<-chan *git.FileDiff)(make(chan *git.FileDiff)), (<-chan error)(errs)).Once()
	f.diff(2, false) // retried as a direct diff.

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	require.Equal(t, types.SubmoduleDirectionDiverged, got.Direction)
	require.Equal(t, 2, got.TotalFiles)
}

// TestSubmoduleDiff_DivergedOtherError checks that other merge-base diff failures aren't retried.
func TestSubmoduleDiff_DivergedOtherError(t *testing.T) {
	f := forwardFixture(t)
	f.ancestor(smOld, smNew, false)
	f.ancestor(smNew, smOld, false)
	errs := make(chan error, 1)
	errs <- errors.Internal(nil, "boom")
	f.git.On("Diff", mock.Anything, mock.MatchedBy(func(p *git.DiffParams) bool { return p.MergeBase })).
		Return((<-chan *git.FileDiff)(make(chan *git.FileDiff)), (<-chan error)(errs)).Once()

	_, err := f.run(t, "", "")
	require.Error(t, err)
}

func assertUnresolved(t *testing.T, got *types.SubmoduleDiff) {
	t.Helper()
	require.False(t, got.Resolved)
	require.Empty(t, got.Files)
	require.Empty(t, got.RepoPath)
	require.Empty(t, got.CompareURL)
	require.Empty(t, got.Direction)
	require.Zero(t, got.TotalFiles)
	require.Equal(t, smOld, got.OldSHA)
	require.Equal(t, smNew, got.NewSHA)
}

func TestSubmoduleDiff_UnresolvedForeignURL(t *testing.T) {
	f := newSMFixture(t, "")
	f.treeAt(smMergeBase, smOld, git.TreeNodeModeCommit)
	f.treeAt(smSource, smNew, git.TreeNodeModeCommit)
	f.gitmodules(smSource, "https://github.com/acme/agent.git")

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	assertUnresolved(t, got)
	require.Equal(t, "https://github.com/acme/agent.git", got.URL)
	require.Equal(t, types.SubmoduleStatusUpdated, got.Status)
}

func TestSubmoduleDiff_ForbiddenSameAsMissing(t *testing.T) {
	results := map[string]*types.SubmoduleDiff{}
	for name, tc := range map[string]struct{ denied, url string }{
		"forbidden": {"agent", smURL},                                          // repo exists, caller can't view it.
		"missing":   {"agent", "https://git.example.com/git/acct/nothere.git"}, // repo doesn't exist.
	} {
		f := newSMFixture(t, tc.denied)
		f.treeAt(smMergeBase, smOld, git.TreeNodeModeCommit)
		f.treeAt(smSource, smNew, git.TreeNodeModeCommit)
		f.gitmodules(smSource, tc.url)
		got, err := f.run(t, "", "")
		require.NoError(t, err, name)
		assertUnresolved(t, got)
		got.URL = ""
		results[name] = got
	}
	require.Equal(t, results["forbidden"], results["missing"])
}

func TestSubmoduleDiff_NoGitmodulesEntry(t *testing.T) {
	f := newSMFixture(t, "")
	f.treeAt(smMergeBase, smOld, git.TreeNodeModeCommit)
	f.treeAt(smSource, smNew, git.TreeNodeModeCommit)
	f.gitmodules(smSource, "")

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	assertUnresolved(t, got)
	require.Empty(t, got.URL)
	require.Empty(t, got.Name)
}

func TestSubmoduleDiff_CommitNotFound(t *testing.T) {
	f := newSMFixture(t, "")
	f.treeAt(smMergeBase, smOld, git.TreeNodeModeCommit)
	f.treeAt(smSource, smNew, git.TreeNodeModeCommit)
	f.gitmodules(smSource, smURL)
	f.git.On("GetCommit", mock.Anything, mock.Anything).Return(nil, errors.NotFound("revision not found"))

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	require.True(t, got.Resolved)
	require.Equal(t, types.SubmoduleDiffErrorCommitNotFound, got.Error)
	require.Empty(t, got.Files)
	require.Empty(t, got.CompareURL)
}

func TestSubmoduleDiff_Truncated(t *testing.T) {
	f := forwardFixture(t)
	f.ancestor(smOld, smNew, true)
	f.diff(150, false)
	f.git.On("DiffShortStat", mock.Anything, mock.MatchedBy(func(p *git.DiffParams) bool {
		return p.BaseRef == smOld && p.HeadRef == smNew && !p.MergeBase
	})).Return(git.DiffShortStatOutput{Files: 150}, nil).Once()

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	require.Equal(t, 150, got.TotalFiles)
	require.True(t, got.Truncated)
	require.Len(t, got.Files, 100)
	require.Equal(t, "dir/f000.go", got.Files[0].Path)
	require.Equal(t, "dir/f099.go", got.Files[99].Path)
}

func TestSubmoduleDiff_PathNotSubmodule(t *testing.T) {
	f := newSMFixture(t, "")
	f.treeAt(smMergeBase, smOld, git.TreeNodeModeFile)

	_, err := f.run(t, "", "")
	var uerr *usererror.Error
	require.ErrorAs(t, err, &uerr)
	require.Equal(t, 400, uerr.Status)

	// A path that doesn't exist on either side is a bad request too.
	f = newSMFixture(t, "")
	f.treeAt(smMergeBase, "", "")
	f.treeAt(smSource, "", "")
	_, err = f.run(t, "", "")
	require.ErrorAs(t, err, &uerr)
	require.Equal(t, 400, uerr.Status)
}

// TestSubmoduleDiff_DefaultsToPRSHAs checks that a partial base/head pair is ignored: both fall back to the
// PR pair. The supplied value resolves to a commit with no fakes, so using it would fail the test.
func TestSubmoduleDiff_DefaultsToPRSHAs(t *testing.T) {
	const custom, customSHA = "custom", "cccccccccccccccccccccccccccccccccccccccc"
	for _, tc := range []struct{ name, base, head string }{
		{name: "base missing", head: custom},
		{name: "head missing", base: custom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := forwardFixture(t)
			f.revs[custom] = customSHA
			f.ancestor(smOld, smNew, true)
			f.diff(1, false)

			got, err := f.run(t, tc.base, tc.head)
			require.NoError(t, err)
			require.Equal(t, smOld, got.OldSHA)
			require.Equal(t, smNew, got.NewSHA)
		})
	}
}

func TestSubmoduleDiff_HonoursBaseHead(t *testing.T) {
	const base, head = "customBase", "customHead"
	const baseSHA, headSHA = "cccccccccccccccccccccccccccccccccccccccc", "dddddddddddddddddddddddddddddddddddddddd"
	f := newSMFixture(t, "")
	f.revs[base], f.revs[head] = baseSHA, headSHA
	// The tree and .gitmodules are read at the resolved commits.
	f.treeAt(baseSHA, smOld, git.TreeNodeModeCommit)
	f.treeAt(headSHA, smNew, git.TreeNodeModeCommit)
	f.gitmodules(headSHA, smURL)
	f.commitsExist()
	f.ancestor(smOld, smNew, true)
	f.diff(1, false)

	got, err := f.run(t, base, head)
	require.NoError(t, err)
	require.Equal(t, smOld, got.OldSHA)
	require.Equal(t, smNew, got.NewSHA)
	require.True(t, got.Resolved)
}

// TestSubmoduleDiff_UnknownRevision checks that an unknown base or head is a not found error,
// not a submodule that was added or removed.
func TestSubmoduleDiff_UnknownRevision(t *testing.T) {
	for _, tc := range []struct{ name, base, head string }{
		{name: "base", base: "nope", head: smSource},
		{name: "head", base: smMergeBase, head: "nope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSMFixture(t, "")
			_, err := f.run(t, tc.base, tc.head)
			var uerr *usererror.Error
			require.ErrorAs(t, err, &uerr)
			require.Equal(t, 404, uerr.Status)
		})
	}
}

// TestSubmoduleDiff_AuthorizerError checks that an unexpected error while resolving the submodule repo
// degrades to an unresolved submodule instead of failing the request.
func TestSubmoduleDiff_AuthorizerError(t *testing.T) {
	f := newSMFixture(t, smAuthzError)
	f.treeAt(smMergeBase, smOld, git.TreeNodeModeCommit)
	f.treeAt(smSource, smNew, git.TreeNodeModeCommit)
	f.gitmodules(smSource, smURL)

	got, err := f.run(t, "", "")
	require.NoError(t, err)
	assertUnresolved(t, got)
}
