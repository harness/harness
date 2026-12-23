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
	"strings"
	"testing"
)

// cloneURLTestProvider builds a real provider with the standalone defaults: git under /git, SSH on its own port.
func cloneURLTestProvider(t *testing.T, gitURL, gitSSHURL string, sshEnabled bool) Provider {
	t.Helper()
	p, err := NewProvider(
		"http://localhost:3000",
		"http://host.docker.internal:3000",
		"https://code.example.com/api",
		gitURL,
		gitSSHURL,
		"git",
		sshEnabled,
		"https://code.example.com",
		"https://code.example.com/registry",
	)
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	return p
}

func TestRepoPathFromCloneURL(t *testing.T) {
	const base = "acct/main"

	standalone := cloneURLTestProvider(t, "https://code.example.com/git", "ssh://code.example.com:3022", true)
	smp := cloneURLTestProvider(t, "https://lb.example.com/code/git", "ssh://ssh.example.com", true)
	rootGit := cloneURLTestProvider(t, "https://git.example.com", "ssh://git.example.com:22/prefix", true)
	noSSH := cloneURLTestProvider(t, "https://code.example.com/git", "", false)

	tests := []struct {
		name     string
		provider Provider
		raw      string
		want     string
		wantOK   bool
	}{
		// standalone: clone URLs carry the /git prefix.
		{"standalone clone button url", standalone, "https://code.example.com/git/acct/agent.git", "acct/agent", true},
		{"standalone nested space", standalone, "https://code.example.com/git/acct/org/agent.git", "acct/org/agent", true},
		{"standalone host case and port", standalone, "https://CODE.example.com:443/git/acct/agent", "acct/agent", true},
		{"standalone prefix case", standalone, "https://code.example.com/GIT/acct/agent.git", "acct/agent", true},
		{"standalone missing prefix", standalone, "https://code.example.com/acct/agent.git", "", false},
		{"standalone only prefix", standalone, "https://code.example.com/git/", "", false},
		{"standalone single segment", standalone, "https://code.example.com/git/agent.git", "", false},
		{"standalone numeric id", standalone, "https://code.example.com/git/42.git", "", false},
		{"standalone foreign host", standalone, "https://github.com/git/acct/agent.git", "", false},
		{"standalone other port", standalone, "https://code.example.com:8443/git/acct/agent.git", "", false},
		{"standalone http default port", standalone, "http://code.example.com:80/git/acct/agent.git", "acct/agent", true},
		{"standalone ssh with port", standalone, "ssh://git@code.example.com:3022/acct/agent.git", "acct/agent", true},
		// SCP syntax has no port, so it means 22 and can't match standalone SSH on 3022.
		{"standalone scp without port", standalone, "git@code.example.com:acct/agent.git", "", false},
		{"standalone ssh no prefix strip", standalone, "ssh://git@code.example.com:3022/git/acct/agent.git",
			"git/acct/agent", true},
		{"standalone userinfo with password", standalone, "https://u:p%40ss@code.example.com/git/acct/agent.git",
			"acct/agent", true},
		{"standalone query and fragment", standalone, "https://code.example.com/git/acct/agent.git?x=1#frag",
			"acct/agent", true},
		{"standalone .git with trailing slash", standalone, "https://code.example.com/git/acct/agent.git/",
			"acct/agent", true},

		// SMP: git under /code/git, SSH on another host.
		{"smp clone url", smp, "https://lb.example.com/code/git/acct/org/proj/agent.git", "acct/org/proj/agent", true},
		{"smp partial prefix", smp, "https://lb.example.com/git/acct/agent.git", "", false},
		{"smp scp ssh", smp, "git@ssh.example.com:acct/agent.git", "acct/agent", true},
		{"smp scp uppercase host", smp, "git@SSH.Example.COM:acct/agent.git", "acct/agent", true},
		{"smp ssh default port", smp, "ssh://git@ssh.example.com:22/acct/agent.git", "acct/agent", true},
		{"smp ssh other port", smp, "ssh://git@ssh.example.com:2222/acct/agent.git", "", false},
		{"smp ssh on http host", smp, "git@lb.example.com:acct/agent.git", "", false},
		{"smp http on ssh host", smp, "https://ssh.example.com/acct/agent.git", "", false},

		// git served at the root, SSH with a path prefix.
		{"root git url", rootGit, "https://git.example.com/acct/agent.git", "acct/agent", true},
		{"root git ssh prefix", rootGit, "git@git.example.com:prefix/acct/agent.git", "acct/agent", true},
		{"root git ssh without prefix", rootGit, "git@git.example.com:acct/agent.git", "", false},

		// SSH disabled: SSH URLs can't point at this instance.
		{"ssh disabled", noSSH, "git@code.example.com:acct/agent.git", "", false},
		{"ssh disabled http still works", noSSH, "https://code.example.com/git/acct/agent.git", "acct/agent", true},

		// relative URLs resolve against the repository path.
		{"relative sibling", standalone, "../agent.git", "acct/agent", true},
		{"relative sibling no suffix", standalone, "../agent", "acct/agent", true},
		{"relative other space", standalone, "../../other/agent", "other/agent", true},
		{"relative child", standalone, "./x", "acct/main/x", true},
		{"relative escape root", standalone, "../../../agent.git", "", false},
		{"relative to root", standalone, "../..", "", false},
		{"relative single segment", standalone, "../../agent.git", "", false},
		{"relative numeric", standalone, "../../42", "", false},

		{"empty", standalone, "", "", false},
		{"not a url", standalone, "not a url", "", false},
		{"bare word", standalone, "agent", "", false},
		{"file scheme", standalone, "file:///git/acct/agent.git", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := RepoPathFromCloneURL(context.Background(), tt.provider, tt.raw, base)
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("RepoPathFromCloneURL(%q) = %q, %v; want %q, %v", tt.raw, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// TestRepoPathFromCloneURL_RoundTrip checks that every URL the provider generates resolves back to its repo.
func TestRepoPathFromCloneURL_RoundTrip(t *testing.T) {
	ctx := context.Background()
	providers := map[string]Provider{
		"standalone": cloneURLTestProvider(t, "http://localhost:3000/git", "ssh://localhost:3022", true),
		"smp":        cloneURLTestProvider(t, "https://lb.example.com/code/git/", "ssh://ssh.example.com:22", true),
	}
	for name, p := range providers {
		for _, repoPath := range []string{"acct/agent", "acct/org/agent", "acct/org/proj/agent"} {
			for _, raw := range []string{p.GenerateGITCloneURL(ctx, repoPath), p.GenerateGITCloneSSHURL(ctx, repoPath)} {
				got, ok := RepoPathFromCloneURL(ctx, p, raw, "acct/main")
				if !ok || got != repoPath {
					t.Errorf("%s: RepoPathFromCloneURL(%q) = %q, %v; want %q", name, raw, got, ok, repoPath)
				}
			}
		}
	}
}

// aliasProvider adds clone URL aliases to a provider.
type aliasProvider struct {
	Provider
	aliases func(repoPath string) []string
}

func (p aliasProvider) GenerateGITCloneURLAliases(_ context.Context, repoPath string) []string {
	return p.aliases(repoPath)
}

func TestRepoPathFromCloneURL_Aliases(t *testing.T) {
	// a vanity host drops the account segment; the canonical host keeps it.
	p := aliasProvider{
		Provider: cloneURLTestProvider(t, "https://code.example.com/git", "", false),
		aliases: func(repoPath string) []string {
			account, rest, _ := strings.Cut(repoPath, "/")
			return []string{
				"https://code.example.com/git/" + repoPath + ".git",
				"https://" + account + ".example.com/git/" + rest + ".git",
				"git@ssh.example.com:" + repoPath + ".git",
			}
		},
	}

	tests := []struct {
		name   string
		raw    string
		want   string
		wantOK bool
	}{
		{"canonical", "https://code.example.com/git/acct/org/agent.git", "acct/org/agent", true},
		{"vanity", "https://acct.example.com/git/org/agent.git", "acct/org/agent", true},
		{"ssh alias while ssh disabled", "git@ssh.example.com:acct/org/agent.git", "acct/org/agent", true},
		{"vanity of another account", "https://other.example.com/git/org/agent.git", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := RepoPathFromCloneURL(context.Background(), p, tt.raw, "acct/main")
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("RepoPathFromCloneURL(%q) = %q, %v; want %q, %v", tt.raw, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}
