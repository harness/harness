// Copyright 2019 Drone.IO Inc. All rights reserved.
// Use of this source code is governed by the Drone Non-Commercial License
// that can be found in the LICENSE file.

package contents

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/drone/drone/core"
	"github.com/drone/drone/mock"
	"github.com/drone/drone/mock/mockscm"
	"github.com/drone/drone/plugin/config"
	"github.com/drone/drone/plugin/converter/jsonnet"
	"github.com/drone/go-scm/scm"
	"github.com/drone/go-scm/scm/driver/bitbucket"
	"github.com/drone/go-scm/scm/driver/gitea"
	"github.com/drone/go-scm/scm/driver/gitee"
	"github.com/drone/go-scm/scm/driver/github"
	"github.com/drone/go-scm/scm/driver/gitlab"
	"github.com/drone/go-scm/scm/driver/gogs"
	"github.com/drone/go-scm/scm/driver/stash"
	"github.com/google/go-cmp/cmp"

	"github.com/golang/mock/gomock"
)

var noContext = context.Background()

// Exercise the actual SCM drivers: a mock ContentService cannot detect URL
// fragments, query injection, invalid percent escapes, or double encoding.
func TestFindPreservesFilenameInSCMRequest(t *testing.T) {
	for _, driver := range []struct {
		name   string
		new    func(string) (*scm.Client, error)
		prefix string
		query  string
		json   bool
	}{
		{"github", github.New, "/repos/owner/repo/contents/", "ref=commit", true},
		{"gitee", gitee.New, "/repos/owner/repo/contents/", "ref=commit", true},
		{"gitlab", gitlab.New, "/api/v4/projects/owner/repo/repository/files/", "ref=commit", true},
		{"gitea", gitea.New, "/api/v1/repos/owner/repo/raw/commit/", "", false},
		{"gogs", gogs.New, "/api/v1/repos/owner/repo/raw/commit/", "", false},
		{"stash", stash.New, "/rest/api/1.0/projects/owner/repos/repo/raw/", "at=commit", false},
		{"bitbucket", bitbucket.New, "/2.0/repositories/owner/repo/src/commit/", "", false},
	} {
		for _, tt := range []struct{ filename, legacyLookup string }{
			{filename: ".ci/pipeline.libsonnet"},
			{filename: "dir/a#b%c?.libsonnet"},
			{filename: "q?ref=other#ignored"},
			{filename: "%2e%2e/%2fsecret"},
			{filename: "dir/space and 日本語.libsonnet"},
			{filename: "ci%20files/build.yml"},
			{filename: "ci%20files/build.yml", legacyLookup: "ci files/build.yml"},
			{filename: "./ci%20files/build.yml", legacyLookup: "ci files/build.yml"},
			{filename: "././ci%20files/build.yml", legacyLookup: "ci files/build.yml"},
			{filename: "ci%2520files/build.yml", legacyLookup: "ci%20files/build.yml"},
			{filename: "ci%20files/build%23a%3Fb.yml", legacyLookup: "ci files/build#a?b.yml"},
		} {
			t.Run(driver.name+"/"+tt.filename+"/"+tt.legacyLookup, func(t *testing.T) {
				filename := tt.filename
				if tt.legacyLookup != "" && driver.name != "gitlab" {
					filename = tt.legacyLookup
				}
				calls := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					if r.URL.Path != driver.prefix+filename {
						t.Errorf("filename changed in transport: want %q, got %q", driver.prefix+filename, r.URL.Path)
					}
					wantQuery := driver.query
					if driver.name == "bitbucket" && calls == 2 {
						wantQuery = "format=meta"
					}
					want, _ := url.ParseQuery(wantQuery)
					if diff := cmp.Diff(want, r.URL.Query()); diff != "" {
						t.Errorf("filename changed query parameters: %s", diff)
					}
					if strings.Contains(filename, "%2e") && !strings.Contains(r.URL.EscapedPath(), "%252e") {
						t.Error("literal encoded traversal was not escaped as filename data")
					}
					w.Header().Set("Content-Type", "application/json")
					switch {
					case driver.json:
						fmt.Fprint(w, `{"content":"aGVsbG8=","encoding":"base64"}`)
					case driver.name == "bitbucket" && calls == 2:
						fmt.Fprint(w, `{"commit":{"hash":"commit"}}`)
					default:
						fmt.Fprint(w, "hello")
					}
				}))
				defer server.Close()
				client, err := driver.new(server.URL)
				if err != nil {
					t.Fatal(err)
				}
				controller := gomock.NewController(t)
				renewer := mock.NewMockRenewer(controller)
				renewer.EXPECT().Renew(gomock.Any(), gomock.Any(), false).Return(nil)
				s := New(client, renewer).(*service)
				if tt.legacyLookup != "" {
					s = NewRepositoryConfig(client, renewer).(*service)
				}
				s.attempts, s.wait = 1, 0
				file, err := s.Find(noContext, &core.User{}, "owner/repo", "commit", "refs/heads/main", tt.filename)
				if err != nil {
					t.Fatal(err)
				}
				if string(file.Data) != "hello" || calls == 0 {
					t.Fatalf("unexpected SCM response: %q (%d requests)", file.Data, calls)
				}
			})
		}
	}
}

func TestLegacyConfigPathPreservesRepositoryLocation(t *testing.T) {
	for _, saved := range []string{
		"ci%2Ffiles/build.yml", "ci/%2e%2e/build.yml", "ci%5Cfiles/build.yml", "ci%00files/build.yml", "ci%files/build.yml",
		"./ci%2Ffiles/build.yml", "./ci/%2e%2e/build.yml", "./%2e/ci%20files/build.yml", "./../ci%20files/build.yml", "./ci%5Cfiles/build.yml",
		".//ci%20files/build.yml", "./",
	} {
		if got := legacyConfigPath(saved); got != saved {
			t.Errorf("legacyConfigPath(%q) = %q, want unchanged path", saved, got)
		}
	}
}

func TestFindLegacyImportFallback(t *testing.T) {
	for _, tt := range []struct {
		name, filename, fallback string
		status                   int
	}{
		{"not found", "ci%20files/shared.libsonnet", "ci files/shared.libsonnet", http.StatusNotFound},
		{"literal exists", "ci%20files/shared.libsonnet", "", http.StatusOK},
		{"forbidden", "ci%20files/shared.libsonnet", "", http.StatusForbidden},
		{"encoded parent", "ci/%2e%2e/shared.libsonnet", "", http.StatusNotFound},
		{"encoded slash", "ci%2Ffiles/shared.libsonnet", "", http.StatusNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			renewer := mock.NewMockRenewer(controller)
			renewer.EXPECT().Renew(gomock.Any(), gomock.Any(), false).Return(nil)
			files := mockscm.NewMockContentService(controller)
			client := &scm.Client{Driver: scm.DriverGithub, Contents: files}
			var findErr error
			if tt.status != http.StatusOK {
				findErr = fmt.Errorf("status %d", tt.status)
			}
			literal := files.EXPECT().Find(gomock.Any(), "owner/repo", escapePath(tt.filename), "commit").Return(&scm.Content{}, &scm.Response{Status: tt.status}, findErr)
			if tt.fallback != "" {
				files.EXPECT().Find(gomock.Any(), "owner/repo", escapePath(tt.fallback), "commit").After(literal).Return(&scm.Content{}, &scm.Response{Status: http.StatusOK}, nil)
			}
			s := &service{client: client, renewer: renewer, attempts: 1}
			file, err := s.Find(noContext, &core.User{}, "owner/repo", "commit", "refs/heads/main", tt.filename)
			if tt.fallback != "" || tt.status == http.StatusOK {
				if err != nil || file == nil || file.ResolvedPath != tt.fallback {
					t.Fatalf("unexpected lookup result: %+v, %v", file, err)
				}
			} else if err != findErr || file != nil {
				t.Fatalf("expected original lookup error, got %+v, %v", file, err)
			}
		})
	}
}

func TestJsonnetImportsFromEncodedRepositoryConfig(t *testing.T) {
	// The saved path does not become the base for entry imports. A top-level
	// import either names the directory itself or refers to the repository root.
	files := map[string]string{
		"ci files/.drone.jsonnet":     `[import 'ci%20files/pipeline.libsonnet', import 'ci files/pipeline.libsonnet', import 'ci%20files/pipeline.libsonnet']`,
		"ci files/pipeline.libsonnet": `{ root: import '../shared.libsonnet', nested: import 'shared.libsonnet' }`,
		"ci files/shared.libsonnet":   `"nested"`,
		"shared.libsonnet":            `"root"`,
	}
	scmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, "/repos/owner/repo/contents/")
		if !ok || r.URL.RawQuery != "ref=commit" {
			t.Errorf("unexpected SCM request: %s", r.URL)
			http.NotFound(w, r)
			return
		}
		data, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"content":%q,"encoding":"base64"}`, base64.StdEncoding.EncodeToString([]byte(data)))
	}))
	defer scmServer.Close()
	client, err := github.New(scmServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	renewer := mock.NewMockRenewer(gomock.NewController(t))
	renewer.EXPECT().Renew(gomock.Any(), gomock.Any(), false).Return(nil).AnyTimes()
	repo := &core.Repository{Slug: "owner/repo", Config: "./ci%20files/.drone.jsonnet"}
	build := &core.Build{After: "commit"}
	user := &core.User{}
	configFiles := NewRepositoryConfig(client, renewer).(*service)
	importFiles := New(client, renewer).(*service)
	configFiles.attempts, configFiles.wait = 1, 0
	importFiles.attempts, importFiles.wait = 1, 0
	entry, err := config.Repository(configFiles).Find(noContext, &core.ConfigArgs{Repo: repo, Build: build, User: user})
	if err != nil {
		t.Fatal(err)
	}
	out, err := jsonnet.Parse(&core.ConvertArgs{Repo: repo, Build: build, User: user, Config: entry}, importFiles, 3, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, `"root": "root"`) != 3 || strings.Count(out, `"nested": "nested"`) != 3 {
		t.Fatalf("unexpected pipeline: %s", out)
	}
}

func TestFind(t *testing.T) {
	controller := gomock.NewController(t)
	defer controller.Finish()

	mockUser := &core.User{}
	mockFile := &scm.Content{
		Path: ".drone.yml",
		Data: []byte("hello world"),
	}

	mockContents := mockscm.NewMockContentService(controller)
	mockContents.EXPECT().Find(gomock.Any(), "octocat/hello-world", ".drone.yml", "a6586b3db244fb6b1198f2b25c213ded5b44f9fa").Return(mockFile, nil, nil)

	mockRenewer := mock.NewMockRenewer(controller)
	mockRenewer.EXPECT().Renew(gomock.Any(), mockUser, false)

	client := new(scm.Client)
	client.Contents = mockContents

	want := &core.File{
		Data: []byte("hello world"),
		Hash: []byte(""),
	}

	service := New(client, mockRenewer)
	got, err := service.Find(noContext, mockUser, "octocat/hello-world", "a6586b3db244fb6b1198f2b25c213ded5b44f9fa", "master", ".drone.yml")
	if err != nil {
		t.Error(err)
	}
	if diff := cmp.Diff(got, want); diff != "" {
		t.Errorf("Diff: %s", diff)
	}
}

func TestFind_Error(t *testing.T) {
	controller := gomock.NewController(t)
	defer controller.Finish()

	mockUser := &core.User{}

	mockContents := mockscm.NewMockContentService(controller)
	mockContents.EXPECT().Find(gomock.Any(), "octocat/hello-world", ".drone.yml", "a6586b3db244fb6b1198f2b25c213ded5b44f9fa").Return(nil, nil, scm.ErrNotFound)

	mockRenewer := mock.NewMockRenewer(controller)
	mockRenewer.EXPECT().Renew(gomock.Any(), mockUser, false)

	client := new(scm.Client)
	client.Contents = mockContents

	s := New(client, mockRenewer)
	s.(*service).attempts = 1
	s.(*service).wait = 0
	_, err := s.Find(noContext, mockUser, "octocat/hello-world", "a6586b3db244fb6b1198f2b25c213ded5b44f9fa", "master", ".drone.yml")
	if err != scm.ErrNotFound {
		t.Errorf("Expect not found error, got %s", err)
	}
}

func TestFind_RenewalError(t *testing.T) {
	controller := gomock.NewController(t)
	defer controller.Finish()

	mockUser := &core.User{}

	mockRenewer := mock.NewMockRenewer(controller)
	mockRenewer.EXPECT().Renew(gomock.Any(), mockUser, false).Return(scm.ErrNotAuthorized)

	client := new(scm.Client)

	service := New(client, mockRenewer)
	_, err := service.Find(noContext, mockUser, "octocat/hello-world", "a6586b3db244fb6b1198f2b25c213ded5b44f9fa", "master", ".drone.yml")
	if err == nil {
		t.Errorf("Expect error refreshing token")
	}
}
