// Copyright 2019 Drone IO, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package contents

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/drone/drone/core"
	"github.com/drone/go-scm/scm"
)

// default number of backoff attempts.
var attempts = 3

// default time to wait after failed attempt.
var wait = time.Second * 15

// New returns a new FileService.
func New(client *scm.Client, renewer core.Renewer) core.FileService {
	return &service{client: client, renewer: renewer, attempts: attempts, wait: wait}
}

// NewRepositoryConfig returns a FileService for saved repository configuration
// paths, which could use URL escapes with drivers that previously accepted them.
func NewRepositoryConfig(client *scm.Client, renewer core.Renewer) core.FileService {
	return &service{client: client, renewer: renewer, attempts: attempts, wait: wait, legacyConfigPaths: true}
}

type service struct {
	renewer           core.Renewer
	client            *scm.Client
	attempts          int
	wait              time.Duration
	legacyConfigPaths bool
}

func (s *service) Find(ctx context.Context, user *core.User, repo, commit, ref, path string) (*core.File, error) {
	// TODO(gogs) ability to fetch a yaml by pull request ref.
	// it is not currently possible to fetch the yaml
	// configuration file from a pull request sha. This
	// workaround defaults to master.
	if s.client.Driver == scm.DriverGogs &&
		strings.HasPrefix(ref, "refs/pull") {
		commit = "master"
	}
	// TODO(gogs) ability to fetch a file in tag from commit sha.
	// this is a workaround for gogs which does not allow
	// fetching a file by commit sha for a tag. This forces
	// fetching a file by reference instead.
	if s.client.Driver == scm.DriverGogs &&
		strings.HasPrefix(ref, "refs/tag") {
		commit = ref
	}
	err := s.renewer.Renew(ctx, user, false)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, scm.TokenKey{}, &scm.Token{
		Token:   user.Token,
		Refresh: user.Refresh,
	})
	// These go-scm drivers interpolate paths directly into URL paths. Escape
	// once here so literal %, #, and ? remain filename data. GitLab already
	// escapes its complete file-path parameter and must receive the raw name.
	var fallback string
	switch s.client.Driver {
	case scm.DriverGithub, scm.DriverGitee, scm.DriverGitea, scm.DriverGogs, scm.DriverBitbucket, scm.DriverStash:
		if s.legacyConfigPaths {
			path = legacyConfigPath(path)
		} else if decoded := legacyConfigPath(path); decoded != path {
			// Prefer a literal filename and only try the legacy spelling on
			// a 404. Escape both paths before passing them to the SCM driver.
			fallback = decoded
		}
		path = escapePath(path)
	}
	return s.findRetry(ctx, repo, path, commit, fallback)
}

func escapePath(name string) string {
	return (&url.URL{Path: name}).EscapedPath()
}

// legacyConfigPath preserves a path's previous URL-decoded filename
// without reinterpreting separators or path segments that change its location.
func legacyConfigPath(saved string) string {
	// The SCM URL resolver historically removed leading literal ./ segments.
	// Remove only those segments, before decoding any escapes.
	name := saved
	for strings.HasPrefix(name, "./") {
		name = strings.TrimPrefix(name, "./")
	}
	if name != saved && path.IsAbs(name) {
		return saved
	}
	decoded, err := url.PathUnescape(name)
	if err != nil || strings.Count(decoded, "/") != strings.Count(name, "/") ||
		strings.ContainsAny(decoded, "\\\x00") || path.Clean(decoded) != decoded ||
		decoded == "." || decoded == ".." || strings.HasPrefix(decoded, "../") {
		return saved
	}
	return decoded
}

// helper function attempts to get the yaml configuration file
// with backoff on failure. This may be required due to eventual
// consistency issues with the github datastore.
func (s *service) findRetry(ctx context.Context, repo, path, commit, fallback string) (*core.File, error) {
	var fallbackPath string
	if fallback != "" {
		fallbackPath = escapePath(fallback)
	}
	var err error
	for i := 0; i < s.attempts; i++ {
		content, res, findErr := s.client.Contents.Find(ctx, repo, path, commit)
		err = findErr
		if err == nil {
			return &core.File{Data: content.Data, Hash: []byte{}}, nil
		}
		if fallbackPath != "" && res != nil && res.Status == http.StatusNotFound {
			content, _, err = s.client.Contents.Find(ctx, repo, fallbackPath, commit)
			if err == nil {
				return &core.File{Data: content.Data, Hash: []byte{}, ResolvedPath: fallback}, nil
			}
		}
		// wait a few seconds before retry. according to github
		// support 30 seconds total should be enough time. we
		// try 3 x 15 seconds, giving a total of 45 seconds.
		time.Sleep(s.wait)
	}
	return nil, err
}
