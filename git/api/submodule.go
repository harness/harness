// Copyright 2023 Harness, Inc.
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

package api

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/harness/gitness/errors"
)

type Submodule struct {
	Name string
	URL  string
}

// GetSubmodule returns the submodule at the given path reachable from ref.
// Note: ref can be Branch / Tag / CommitSHA.
func (g *Git) GetSubmodule(
	ctx context.Context,
	repoPath string,
	ref string,
	treePath string,
) (*Submodule, error) {
	if repoPath == "" {
		return nil, ErrRepositoryPathEmpty
	}
	treePath = cleanTreePath(treePath)

	// Get the commit object for the ref
	commitSHA, err := g.ResolveRev(ctx, repoPath, ref)
	if err != nil {
		return nil, processGitErrorf(err, "error getting commit for ref '%s'", ref)
	}

	node, err := g.GetTreeNode(ctx, repoPath, nil, commitSHA.String(), ".gitmodules")
	if err != nil {
		if errors.IsNotFound(err) {
			// Keep the not-found class: processGitErrorf would turn it into an internal error.
			return nil, errors.NotFoundf("no .gitmodules file at ref '%s'", ref)
		}
		return nil, processGitErrorf(err, "error reading  tree node for ref '%s' with commit '%s'",
			ref, commitSHA)
	}

	reader, err := GetBlob(ctx, repoPath, nil, node.SHA, 0)
	if err != nil {
		return nil, processGitErrorf(err, "error reading  commit for ref '%s'", ref)
	}
	defer reader.Content.Close()

	modules, err := GetSubModules(reader)
	if err != nil {
		return nil, processGitErrorf(err, "error getting submodule '%s' from commit", treePath)
	}

	return modules[treePath], nil
}

// GetSubModules returns all submodules declared in a .gitmodules file, keyed by path.
// Keys of a section may appear in any order; a section is kept once it has both a path and a url.
func GetSubModules(rd *BlobReader) (map[string]*Submodule, error) {
	submodules := make(map[string]*Submodule, 4)

	var (
		inModule  bool
		name      string
		path, url string
	)
	flush := func() {
		if inModule && path != "" && url != "" {
			if name == "" {
				name = path
			}
			submodules[path] = &Submodule{Name: name, URL: url}
		}
		inModule, name, path, url = false, "", "", ""
	}

	handleLine := func(raw string) {
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == '#' || line[0] == ';' {
			return
		}
		if line[0] == '[' {
			flush()
			name, inModule = parseSubmoduleHeader(line)
			return
		}
		if !inModule {
			return
		}
		// .gitmodules is untrusted input: skip lines that aren't "key = value".
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "path":
			path = unquoteGitConfigValue(v)
		case "url":
			url = unquoteGitConfigValue(v)
		}
	}

	r := bufio.NewReaderSize(rd.Content, gitmodulesMaxLine)
	for {
		raw, tooLong, eof, err := readGitmodulesLine(r)
		if err != nil {
			return nil, fmt.Errorf("failed to read .gitmodules: %w", err)
		}
		if !tooLong {
			handleLine(raw)
		}
		if eof {
			break
		}
	}
	flush()

	return submodules, nil
}

// gitmodulesMaxLine is the longest .gitmodules line that is parsed; longer lines are skipped.
const gitmodulesMaxLine = 64 * 1024

// readGitmodulesLine reads the next line from r. A line longer than the reader's buffer is consumed
// and reported as tooLong, so untrusted .gitmodules content can't fail the whole parse.
// eof is set once the input is exhausted; the returned line is then the last one, without a newline.
func readGitmodulesLine(r *bufio.Reader) (line string, tooLong, eof bool, err error) {
	b, err := r.ReadSlice('\n')
	for errors.Is(err, bufio.ErrBufferFull) {
		tooLong = true
		_, err = r.ReadSlice('\n')
	}
	if errors.Is(err, io.EOF) {
		eof, err = true, nil
	}
	if err != nil {
		return "", false, false, err
	}
	if tooLong {
		return "", true, eof, nil
	}
	return string(b), false, eof, nil
}

// parseSubmoduleHeader parses a section header like `[submodule "name"]`.
// It returns the submodule name and whether the section is a submodule section.
func parseSubmoduleHeader(line string) (string, bool) {
	inner, ok := strings.CutSuffix(strings.TrimPrefix(line, "["), "]")
	if !ok {
		return "", false
	}
	section, sub, _ := strings.Cut(strings.TrimSpace(inner), " ")
	if !strings.EqualFold(section, "submodule") {
		return "", false
	}

	return unquoteGitConfigValue(sub), true
}

// unquoteGitConfigValue trims whitespace and surrounding double quotes from a git config value.
func unquoteGitConfigValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		v = v[1 : len(v)-1]
	}
	return v
}
