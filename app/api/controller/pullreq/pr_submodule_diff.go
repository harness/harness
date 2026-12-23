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
	"io"
	"sort"
	"strings"

	"github.com/harness/gitness/app/api/usererror"
	"github.com/harness/gitness/app/auth"
	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/git"
	gitapi "github.com/harness/gitness/git/api"
	"github.com/harness/gitness/git/sha"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"
)

// submoduleDiffMaxFiles is the maximum number of files returned for a submodule diff.
const submoduleDiffMaxFiles = 100

// SubmoduleDiff expands a submodule pointer change of a pull request into the files changed in the submodule repo.
// The pointer is compared between base and head, which default to the PR merge base and source SHAs.
func (c *Controller) SubmoduleDiff(
	ctx context.Context,
	session *auth.Session,
	repoRef string,
	pullreqNum int64,
	path, base, head string,
) (*types.SubmoduleDiff, error) {
	repo, err := c.getRepoCheckAccess(ctx, session, repoRef, enum.PermissionRepoView)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire access to target repo: %w", err)
	}

	pr, err := c.pullreqStore.FindByNumber(ctx, repo.ID, pullreqNum)
	if err != nil {
		return nil, fmt.Errorf("failed to get pull request by number: %w", err)
	}

	if base == "" || head == "" {
		base, head = pr.MergeBaseSHA, pr.SourceSHA
	}

	// Resolve the revisions first, so an unknown revision isn't mistaken for a missing submodule path.
	base, err = c.resolveCommitSHA(ctx, repo, base)
	if err != nil {
		return nil, err
	}
	head, err = c.resolveCommitSHA(ctx, repo, head)
	if err != nil {
		return nil, err
	}

	oldSHA, err := c.submoduleCommitSHA(ctx, repo, base, path)
	if err != nil {
		return nil, err
	}
	newSHA, err := c.submoduleCommitSHA(ctx, repo, head, path)
	if err != nil {
		return nil, err
	}

	out := &types.SubmoduleDiff{
		Path:   path,
		OldSHA: oldSHA,
		NewSHA: newSHA,
		Files:  []types.SubmoduleDiffFile{},
	}
	gitmodulesRef := head
	switch {
	case oldSHA == "" && newSHA == "":
		return nil, usererror.BadRequestf("Path %q is not a submodule.", path)
	case oldSHA == "":
		out.Status = types.SubmoduleStatusAdded
	case newSHA == "":
		out.Status = types.SubmoduleStatusRemoved
		gitmodulesRef = base
	default:
		out.Status = types.SubmoduleStatusUpdated
	}

	sm, err := c.git.GetSubmodule(ctx, &git.GetSubmoduleParams{
		ReadParams: git.CreateReadParams(repo),
		GitREF:     gitmodulesRef,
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
	if subRepo == nil {
		return out, nil
	}
	out.Resolved = true
	out.RepoPath = subRepo.Path

	if out.Status != types.SubmoduleStatusUpdated {
		return out, nil
	}

	if err := c.fillSubmoduleDiff(ctx, subRepo, out); err != nil {
		return nil, err
	}

	return out, nil
}

// resolveCommitSHA resolves a revision of the repo to a commit SHA. It returns a not found error
// if the revision doesn't exist.
func (c *Controller) resolveCommitSHA(ctx context.Context, repo *types.RepositoryCore, rev string) (string, error) {
	out, err := c.git.GetCommit(ctx, &git.GetCommitParams{ReadParams: git.CreateReadParams(repo), Revision: rev})
	if errors.IsNotFound(err) {
		return "", usererror.NotFoundf("Revision %q not found.", rev)
	}
	if err != nil {
		return "", fmt.Errorf("failed to resolve revision %q: %w", rev, err)
	}

	return out.Commit.SHA.String(), nil
}

// submoduleCommitSHA returns the submodule commit SHA stored at path for the ref.
// It returns an empty SHA if the path doesn't exist at the ref and a bad request error
// if the path exists but isn't a submodule.
func (c *Controller) submoduleCommitSHA(
	ctx context.Context,
	repo *types.RepositoryCore,
	ref, path string,
) (string, error) {
	node, err := c.git.GetTreeNode(ctx, &git.GetTreeNodeParams{
		ReadParams: git.CreateReadParams(repo),
		GitREF:     ref,
		Path:       path,
	})
	if err != nil {
		if errors.IsNotFound(err) {
			return "", nil
		}
		return "", fmt.Errorf("failed to read tree node %q at %q: %w", path, ref, err)
	}
	if node.Node.Mode != git.TreeNodeModeCommit {
		return "", usererror.BadRequestf("Path %q is not a submodule.", path)
	}

	return node.Node.SHA, nil
}

// fillSubmoduleDiff computes direction, changed files and the compare URL of an updated submodule.
func (c *Controller) fillSubmoduleDiff(
	ctx context.Context,
	subRepo *types.RepositoryCore,
	out *types.SubmoduleDiff,
) error {
	readParams := git.CreateReadParams(subRepo)

	for _, rev := range []string{out.OldSHA, out.NewSHA} {
		_, err := c.git.GetCommit(ctx, &git.GetCommitParams{ReadParams: readParams, Revision: rev})
		if errors.IsNotFound(err) {
			out.Error = types.SubmoduleDiffErrorCommitNotFound
			return nil
		}
		if err != nil {
			return fmt.Errorf("failed to get submodule commit %q: %w", rev, err)
		}
	}

	oldSHA, err := sha.New(out.OldSHA)
	if err != nil {
		return fmt.Errorf("invalid old submodule sha %q: %w", out.OldSHA, err)
	}
	newSHA, err := sha.New(out.NewSHA)
	if err != nil {
		return fmt.Errorf("invalid new submodule sha %q: %w", out.NewSHA, err)
	}

	forward, err := c.git.IsAncestor(ctx, git.IsAncestorParams{
		ReadParams: readParams, AncestorCommitSHA: oldSHA, DescendantCommitSHA: newSHA,
	})
	if err != nil {
		return fmt.Errorf("failed to check submodule commit ancestry: %w", err)
	}

	out.Direction = types.SubmoduleDirectionForward
	if !forward.Ancestor {
		rewound, err := c.git.IsAncestor(ctx, git.IsAncestorParams{
			ReadParams: readParams, AncestorCommitSHA: newSHA, DescendantCommitSHA: oldSHA,
		})
		if err != nil {
			return fmt.Errorf("failed to check submodule commit ancestry: %w", err)
		}
		out.Direction = types.SubmoduleDirectionDiverged
		if rewound.Ancestor {
			out.Direction = types.SubmoduleDirectionRewound
		}
	}

	if err := c.submoduleDiffFiles(ctx, readParams, out); err != nil {
		return err
	}

	// The compare view shows the commits reachable from its head only, so a rewound pointer is shown reversed.
	compareBase, compareHead := out.OldSHA, out.NewSHA
	if out.Direction == types.SubmoduleDirectionRewound {
		compareBase, compareHead = out.NewSHA, out.OldSHA
	}
	out.CompareURL = c.urlProvider.GenerateUICompareURL(ctx, out.RepoPath, compareBase, compareHead)

	return nil
}

// submoduleDiffFiles fills the changed files (at most submoduleDiffMaxFiles, sorted by path) and the total
// number of changed files between the old and new submodule commits.
func (c *Controller) submoduleDiffFiles(
	ctx context.Context,
	readParams git.ReadParams,
	out *types.SubmoduleDiff,
) error {
	params := &git.DiffParams{
		ReadParams:   readParams,
		BaseRef:      out.OldSHA,
		HeadRef:      out.NewSHA,
		IncludePatch: false,
		// Diverged commits are compared against their merge base, like a PR diff.
		MergeBase: out.Direction == types.SubmoduleDirectionDiverged,
	}

	files, more, err := c.streamSubmoduleDiff(ctx, params, submoduleDiffMaxFiles)
	if params.MergeBase && (gitapi.IsUnrelatedHistoriesError(err) || errors.IsInvalidArgument(err)) {
		// Unrelated histories (e.g. force-pushed to a new root) have no merge base: compare the commits directly.
		// Through gitrpc the typed error arrives as a plain invalid argument error. Both commits are known to
		// exist at this point, so a direct diff is the right answer for any invalid merge-base diff.
		params.MergeBase = false
		files, more, err = c.streamSubmoduleDiff(ctx, params, submoduleDiffMaxFiles)
	}
	if err != nil {
		return fmt.Errorf("failed to diff submodule commits: %w", err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	out.Files = files
	out.TotalFiles = len(files)
	if more {
		out.Truncated = true
		stat, err := c.git.DiffShortStat(ctx, params)
		if err != nil {
			return fmt.Errorf("failed to count changed submodule files: %w", err)
		}
		out.TotalFiles = max(stat.Files, len(files)+1)
	}

	return nil
}

// streamSubmoduleDiff returns up to limit changed files and whether the diff has more files.
// It stops reading the diff once the limit is exceeded.
func (c *Controller) streamSubmoduleDiff(
	ctx context.Context,
	params *git.DiffParams,
	limit int,
) ([]types.SubmoduleDiffFile, bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	chData, chErr := c.git.Diff(ctx, params)
	defer func() {
		// Stop the diff and drain both channels, so the producer goroutines don't stay blocked on a send.
		cancel()
		go func() {
			for range chData { //nolint:revive // draining.
			}
		}()
		go func() {
			for range chErr { //nolint:revive // draining.
			}
		}()
	}()

	reader := git.NewStreamReader(chData, chErr)
	files := []types.SubmoduleDiffFile{}
	for {
		fd, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return files, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		if len(files) == limit {
			return files, true, nil
		}
		files = append(files, types.SubmoduleDiffFile{
			Path:      fd.Path,
			Status:    strings.ToLower(string(fd.Status)),
			Additions: fd.Additions,
			Deletions: fd.Deletions,
		})
	}
}
