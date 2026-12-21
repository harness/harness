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

package pullreq

import (
	"context"
	"testing"

	"github.com/harness/gitness/app/services/importer"

	"github.com/stretchr/testify/require"
)

type repoContextKey struct{}

func TestWithRepoContextUsesTheInstalledEnricher(t *testing.T) {
	importer.SetRepoContextEnricher(func(ctx context.Context, repoPath string) context.Context {
		return context.WithValue(ctx, repoContextKey{}, repoPath)
	})
	t.Cleanup(func() { importer.SetRepoContextEnricher(nil) })

	got := withRepoContext(context.Background(), "space/repo")

	require.Equal(t, "space/repo", got.Value(repoContextKey{}))
}

func TestWithRepoContextLeavesTheContextUnchangedByDefault(t *testing.T) {
	ctx := context.WithValue(context.Background(), repoContextKey{}, "keep")

	got := withRepoContext(ctx, "space/repo")

	require.Equal(t, "keep", got.Value(repoContextKey{}))
}
