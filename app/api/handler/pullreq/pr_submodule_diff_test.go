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
	"encoding/json"
	"net/http"
	"testing"

	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/git"
	gitenum "github.com/harness/gitness/git/enum"
	"github.com/harness/gitness/git/sha"
	"github.com/harness/gitness/types"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	smhPath = "libs/agent"
	smhOld  = "1111111111111111111111111111111111111111"
	smhNew  = "2222222222222222222222222222222222222222"
)

func smhParams(e *ctlEnv) map[string]string {
	return map[string]string{
		"repo_ref":       e.repo.Path,
		"pullreq_number": "1",
	}
}

func TestHandleSubmoduleDiff_MissingPath(t *testing.T) {
	e := ctlNewEnv(t, ctlAllow)
	h := HandleSubmoduleDiff(e.ctrl)

	for _, query := range []string{"", "path="} {
		w := ctlServe(t, e.ctlBase, h, ctlRequest{params: smhParams(e), query: query})
		require.Equal(t, http.StatusBadRequest, w.Code, "query %q", query)
	}
}

func TestHandleSubmoduleDiff_OnlyOneOfBaseHead(t *testing.T) {
	e := ctlNewEnv(t, ctlAllow)
	h := HandleSubmoduleDiff(e.ctrl)

	for _, query := range []string{"path=libs/agent&base=abc", "path=libs/agent&head=abc"} {
		w := ctlServe(t, e.ctlBase, h, ctlRequest{params: smhParams(e), query: query})
		require.Equal(t, http.StatusBadRequest, w.Code, "query %q", query)
	}
}

func TestHandleSubmoduleDiff_Added(t *testing.T) {
	e := ctlNewEnv(t, ctlAllow)
	h := HandleSubmoduleDiff(e.ctrl)

	pr := &types.PullReq{
		Number: 1, CreatedBy: e.admin.ID, Title: "pr", SourceRepoID: &e.repo.ID, TargetRepoID: e.repo.ID,
		SourceBranch: "src", TargetBranch: "dst", SourceSHA: smhNew, MergeBaseSHA: smhOld,
	}
	require.NoError(t, e.prs.Create(t.Context(), pr))

	// base and head resolve to commits; the tree is read at the resolved commits.
	smhResolveRevs(e)

	// The path is a newly added submodule without .gitmodules entry.
	e.git.On("GetTreeNode", mock.Anything, mock.MatchedBy(func(p *git.GetTreeNodeParams) bool {
		return p.GitREF == smhBaseSHA
	})).Return(nil, errors.NotFound("path not found"))
	e.git.On("GetTreeNode", mock.Anything, mock.MatchedBy(func(p *git.GetTreeNodeParams) bool {
		return p.GitREF == smhHeadSHA
	})).Return(&git.GetTreeNodeOutput{Node: git.TreeNode{Mode: git.TreeNodeModeCommit, SHA: smhNew}}, nil)
	e.git.On("GetSubmodule", mock.Anything, mock.Anything).Return(nil, errors.NotFound("no entry"))

	w := ctlServe(t, e.ctlBase, h, ctlRequest{
		params: smhParams(e), query: "path=" + smhPath + "&base=base&head=head",
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Header().Get("Content-Type"), "application/json")

	var got types.SubmoduleDiff
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, smhPath, got.Path)
	require.Equal(t, smhNew, got.NewSHA)
	require.Equal(t, types.SubmoduleStatusAdded, got.Status)
	require.False(t, got.Resolved)
	require.Empty(t, got.Files)

	// the wire format of an added submodule: an empty (not null) file list and no conditional keys.
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	require.Equal(t, []any{}, raw["files"])
	require.Equal(t, float64(0), raw["total_files"])
	require.Equal(t, "", raw["old_sha"])
	for _, key := range []string{"repo_path", "direction", "compare_url", "error"} {
		require.NotContains(t, raw, key)
	}
}

// TestHandleSubmoduleDiff_OK pins the JSON wire format of a resolved, updated submodule.
func TestHandleSubmoduleDiff_OK(t *testing.T) {
	e := ctlNewEnv(t, ctlAllow)
	e.createRepo(t, e.space, "agent")
	h := HandleSubmoduleDiff(e.ctrl)

	pr := &types.PullReq{
		Number: 1, CreatedBy: e.admin.ID, Title: "pr", SourceRepoID: &e.repo.ID, TargetRepoID: e.repo.ID,
		SourceBranch: "src", TargetBranch: "dst", SourceSHA: smhNew, MergeBaseSHA: smhOld,
	}
	require.NoError(t, e.prs.Create(t.Context(), pr))

	smhResolveRevs(e)
	for ref, commit := range map[string]string{smhBaseSHA: smhOld, smhHeadSHA: smhNew} {
		e.git.On("GetTreeNode", mock.Anything, mock.MatchedBy(func(p *git.GetTreeNodeParams) bool {
			return p.GitREF == ref
		})).Return(&git.GetTreeNodeOutput{Node: git.TreeNode{Mode: git.TreeNodeModeCommit, SHA: commit}}, nil)
	}
	e.git.On("GetSubmodule", mock.Anything, mock.Anything).
		Return(&git.GetSubmoduleOutput{Submodule: git.Submodule{Name: smhPath, URL: "../agent.git"}}, nil)
	e.git.On("IsAncestor", mock.Anything, mock.Anything).Return(git.IsAncestorOutput{Ancestor: true}, nil)
	files := make(chan *git.FileDiff, 1)
	files <- &git.FileDiff{Path: "a.go", Status: gitenum.FileDiffStatusModified, Additions: 3, Deletions: 1}
	close(files)
	e.git.On("Diff", mock.Anything, mock.Anything).
		Return((<-chan *git.FileDiff)(files), (<-chan error)(make(chan error)))

	w := ctlServe(t, e.ctlBase, h, ctlRequest{
		params: smhParams(e), query: "path=" + smhPath + "&base=base&head=head",
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var got map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, map[string]any{
		"name":        smhPath,
		"path":        smhPath,
		"url":         "../agent.git",
		"old_sha":     smhOld,
		"new_sha":     smhNew,
		"status":      "updated",
		"resolved":    true,
		"repo_path":   "root/agent",
		"direction":   "forward",
		"total_files": float64(1),
		"truncated":   false,
		"files": []any{map[string]any{
			"path": "a.go", "status": "modified", "additions": float64(3), "deletions": float64(1),
		}},
		"compare_url": "https://ui.example.com/root/agent/pulls/compare/" + smhOld + "..." + smhNew,
	}, got)
}

const smhBaseSHA, smhHeadSHA = "cccccccccccccccccccccccccccccccccccccccc", "dddddddddddddddddddddddddddddddddddddddd"

// smhResolveRevs fakes GetCommit: the "base" and "head" query revisions resolve to smhBaseSHA and smhHeadSHA;
// any other revision (a submodule commit) exists as is.
func smhResolveRevs(e *ctlEnv) {
	revs := map[string]string{"base": smhBaseSHA, "head": smhHeadSHA}
	e.git.On("GetCommit", mock.Anything, mock.Anything).
		Return(func(_ context.Context, p *git.GetCommitParams) (*git.GetCommitOutput, error) {
			if resolved, ok := revs[p.Revision]; ok {
				return &git.GetCommitOutput{Commit: git.Commit{SHA: sha.Must(resolved)}}, nil
			}
			return &git.GetCommitOutput{}, nil
		})
}
