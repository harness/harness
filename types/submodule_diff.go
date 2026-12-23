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

package types

// Submodule change statuses.
const (
	SubmoduleStatusUpdated = "updated"
	SubmoduleStatusAdded   = "added"
	SubmoduleStatusRemoved = "removed"
)

// Submodule pointer directions.
const (
	SubmoduleDirectionForward  = "forward"
	SubmoduleDirectionRewound  = "rewound"
	SubmoduleDirectionDiverged = "diverged"
)

// SubmoduleDiffErrorCommitNotFound is reported when a submodule commit doesn't exist in the submodule repository.
const SubmoduleDiffErrorCommitNotFound = "commit_not_found"

// SubmoduleDiffFile is a file changed between two submodule commits.
type SubmoduleDiffFile struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Additions int64  `json:"additions"`
	Deletions int64  `json:"deletions"`
}

// SubmoduleDiff describes how a submodule pointer changed, expanded into the files changed in the submodule repo.
type SubmoduleDiff struct {
	Name       string              `json:"name"`
	Path       string              `json:"path"`
	URL        string              `json:"url"`
	OldSHA     string              `json:"old_sha"`
	NewSHA     string              `json:"new_sha"`
	Status     string              `json:"status"`
	Resolved   bool                `json:"resolved"`
	RepoPath   string              `json:"repo_path,omitempty"`
	Direction  string              `json:"direction,omitempty"`
	TotalFiles int                 `json:"total_files"`
	Truncated  bool                `json:"truncated"`
	Files      []SubmoduleDiffFile `json:"files"`
	CompareURL string              `json:"compare_url,omitempty"`
	Error      string              `json:"error,omitempty"`
}

// SubmoduleInfo describes a submodule of a repository at a given ref.
type SubmoduleInfo struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	URL       string `json:"url"`
	CommitSHA string `json:"commit_sha"`
	// Resolved is true if URL points to a repository of this instance that the caller is allowed to view.
	Resolved bool   `json:"resolved"`
	RepoPath string `json:"repo_path,omitempty"`
}
