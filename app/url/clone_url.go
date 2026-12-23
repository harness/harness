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

package url

import (
	"context"
	"net/url"
	"path"
	"strings"
)

type cloneURLKind int

const (
	cloneURLKindHTTP cloneURLKind = iota
	cloneURLKindSSH
)

// CloneURLAliasProvider is implemented by URL providers under which a repository can be cloned through more
// URLs than GenerateGITCloneURL and GenerateGITCloneSSHURL return, e.g. both a vanity and the canonical host.
type CloneURLAliasProvider interface {
	// GenerateGITCloneURLAliases returns every clone URL of the repository, including the generated ones.
	GenerateGITCloneURLAliases(ctx context.Context, repoPath string) []string
}

// cloneURL is a parsed git clone URL: its kind, lowercase host, port (empty if it is the scheme's default)
// and path segments without the ".git" suffix.
type cloneURL struct {
	kind     cloneURLKind
	host     string
	port     string
	segments []string
}

// RepoPathFromCloneURL returns the path of the repository of this instance that a git clone URL points to.
// It is the reverse of GenerateGITCloneURL and GenerateGITCloneSSHURL: the prefix those methods put in front of
// a repo path is derived by generating the clone URLs of refRepoPath, so prefixes like "/git", vanity hosts that
// drop the account segment, and SSH prefixes are all honoured. Relative URLs ("./x", "../x") resolve against
// refRepoPath, as git resolves them against the superproject's URL.
// Providers implementing CloneURLAliasProvider are matched against all their aliases.
// The returned path has at least two segments (a repository always lives in a space), so it is never a repo ID.
// The repository may not exist; the caller has to look it up.
func RepoPathFromCloneURL(ctx context.Context, p Provider, raw, refRepoPath string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return "", false
	}

	if strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") {
		return resolveRelativeCloneURL(raw, refRepoPath)
	}

	target, ok := parseCloneURL(raw)
	if !ok {
		return "", false
	}

	refSegments := splitSegments(strings.TrimSuffix(strings.Trim(refRepoPath, "/"), GITSuffix))
	if len(refSegments) == 0 {
		return "", false
	}

	for _, generated := range cloneURLsOf(ctx, p, refRepoPath) {
		if generated == "" {
			continue // SSH is disabled.
		}
		ref, ok := parseCloneURL(generated)
		if !ok || ref.kind != target.kind || ref.host != target.host || ref.port != target.port {
			continue
		}
		prefix, dropped, ok := splitClonePrefix(ref.segments, refSegments)
		if !ok || len(target.segments) <= len(prefix) || !equalSegments(target.segments[:len(prefix)], prefix) {
			continue
		}

		repoSegments := append(append([]string{}, dropped...), target.segments[len(prefix):]...)
		return validRepoPath(repoSegments)
	}

	return "", false
}

// cloneURLsOf returns the clone URLs of the repository: the provider's aliases if it has any, else the generated
// HTTP and SSH clone URLs.
func cloneURLsOf(ctx context.Context, p Provider, repoPath string) []string {
	if ap, ok := p.(CloneURLAliasProvider); ok {
		return ap.GenerateGITCloneURLAliases(ctx, repoPath)
	}
	return []string{p.GenerateGITCloneURL(ctx, repoPath), p.GenerateGITCloneSSHURL(ctx, repoPath)}
}

// resolveRelativeCloneURL resolves a relative submodule URL against the repo path; it must not leave the root.
func resolveRelativeCloneURL(raw, refRepoPath string) (string, bool) {
	refRepoPath = strings.Trim(refRepoPath, "/")
	if refRepoPath == "" {
		return "", false
	}
	joined := path.Join(refRepoPath, strings.TrimRight(raw, "/"))
	joined = strings.TrimSuffix(joined, GITSuffix)
	if joined == "." || joined == ".." || strings.HasPrefix(joined, "../") {
		return "", false
	}
	return validRepoPath(splitSegments(joined))
}

// parseCloneURL parses http(s) and ssh URLs as well as the scp-like syntax ([user@]host:path).
func parseCloneURL(raw string) (cloneURL, bool) {
	var out cloneURL
	var rawPath string
	var ok bool
	if strings.Contains(raw, "://") {
		out, rawPath, ok = parseSchemeCloneURL(raw)
	} else {
		out, rawPath, ok = parseSCPCloneURL(raw)
	}
	if !ok {
		return cloneURL{}, false
	}

	rawPath = strings.Trim(rawPath, "/")
	rawPath = strings.TrimSuffix(rawPath, GITSuffix)
	out.host = strings.ToLower(out.host)
	out.segments = splitSegments(rawPath)
	if out.host == "" || out.segments == nil {
		return cloneURL{}, false
	}

	return out, true
}

// parseSchemeCloneURL parses an http(s) or ssh URL into its kind, host and port, and returns its raw path.
func parseSchemeCloneURL(raw string) (cloneURL, string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return cloneURL{}, "", false
	}

	var out cloneURL
	var defaultPort string
	switch strings.ToLower(u.Scheme) {
	case "http":
		out.kind, defaultPort = cloneURLKindHTTP, "80"
	case "https":
		out.kind, defaultPort = cloneURLKindHTTP, "443"
	case "ssh", "git+ssh", "ssh+git":
		out.kind, defaultPort = cloneURLKindSSH, "22"
	default:
		return cloneURL{}, "", false
	}

	out.host, out.port = u.Hostname(), u.Port()
	if out.port == defaultPort || out.port == "0" {
		out.port = ""
	}

	return out, u.Path, true
}

// parseSCPCloneURL parses the scp-like syntax ([user@]host:path) and returns its raw path.
// The syntax has no port, so it always uses the default SSH port.
func parseSCPCloneURL(raw string) (cloneURL, string, bool) {
	hostPart, rawPath, found := strings.Cut(raw, ":")
	if !found {
		return cloneURL{}, "", false
	}
	if i := strings.LastIndex(hostPart, "@"); i >= 0 {
		hostPart = hostPart[i+1:]
	}
	return cloneURL{kind: cloneURLKindSSH, host: hostPart}, rawPath, true
}

// splitClonePrefix splits the segments of a generated clone URL into the prefix in front of the repo path and
// the leading repo path segments the URL omits (e.g. the account of a vanity URL). The full repo path is tried
// first, then ever shorter tails of it.
func splitClonePrefix(generated, repoSegments []string) ([]string, []string, bool) {
	for k := range repoSegments {
		tail := repoSegments[k:]
		if len(generated) < len(tail) {
			continue
		}
		cut := len(generated) - len(tail)
		if equalSegments(generated[cut:], tail) {
			return generated[:cut], repoSegments[:k], true
		}
	}
	return nil, nil, false
}

func validRepoPath(segments []string) (string, bool) {
	if len(segments) < 2 {
		return "", false
	}
	return strings.Join(segments, "/"), true
}

// splitSegments splits a path into its segments; it returns nil if the path is empty or has an empty segment.
func splitSegments(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	segments := strings.Split(p, "/")
	for _, s := range segments {
		if s == "" || s == "." || s == ".." {
			return nil
		}
	}
	return segments
}

func equalSegments(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}
