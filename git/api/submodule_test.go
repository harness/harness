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

package api

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestGetSubModules_Malformed checks that malformed lines of an untrusted .gitmodules file are skipped.
func TestGetSubModules_Malformed(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    map[string]*Submodule
	}{
		{
			name:    "url with equals sign",
			content: "[submodule \"a\"]\n\tpath = a\n\turl = https://example.com/a.git?x=1\n",
			want:    map[string]*Submodule{"a": {Name: "a", URL: "https://example.com/a.git?x=1"}},
		},
		{
			name:    "path line without equals sign",
			content: "[submodule \"a\"]\n\tpath\n\turl = https://example.com/a.git\n",
			want:    map[string]*Submodule{},
		},
		{
			name:    "path carried over from a previous section",
			content: "[submodule \"a\"]\n\tpath = a\n\turl = https://example.com/a.git\n[submodule \"b\"]\n\turl = x\n",
			want:    map[string]*Submodule{"a": {Name: "a", URL: "https://example.com/a.git"}},
		},
		{
			name:    "url before path",
			content: "[submodule \"lib\"]\n\turl = ../lib.git\n\tpath = vendor/lib\n",
			want:    map[string]*Submodule{"vendor/lib": {Name: "lib", URL: "../lib.git"}},
		},
		{
			name: "comments, quoted values and other sections",
			content: "# top comment\n[core]\n\tpath = nope\n\turl = nope\n" +
				"[submodule \"x\"]\n\t; note\n\tpath = \"x\"\n\tbranch = main\n\turl = \"https://example.com/x.git\"\n",
			want: map[string]*Submodule{"x": {Name: "x", URL: "https://example.com/x.git"}},
		},
		{
			name:    "header without name falls back to path",
			content: "[submodule]\n\tpath = p\n\turl = u\n",
			want:    map[string]*Submodule{"p": {Name: "p", URL: "u"}},
		},
		{
			name: "url line without equals sign",
			content: "[submodule \"a\"]\n\tpath = a\n\turl\n" +
				"[submodule \"b\"]\n\tpath = b\n\turl = https://example.com/b.git\n",
			want: map[string]*Submodule{"b": {Name: "b", URL: "https://example.com/b.git"}},
		},
		{
			name: "overlong line is skipped",
			content: "[submodule \"a\"]\n\tpath = a\n\tbranch = " + strings.Repeat("x", 3*gitmodulesMaxLine) + "\n" +
				"\turl = https://example.com/a.git\n",
			want: map[string]*Submodule{"a": {Name: "a", URL: "https://example.com/a.git"}},
		},
		{
			name:    "overlong last line without newline",
			content: "[submodule \"a\"]\n\tpath = a\n\turl = u\n# " + strings.Repeat("x", 2*gitmodulesMaxLine),
			want:    map[string]*Submodule{"a": {Name: "a", URL: "u"}},
		},
		{
			name:    "last line without newline",
			content: "[submodule \"a\"]\n\tpath = a\n\turl = u",
			want:    map[string]*Submodule{"a": {Name: "a", URL: "u"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := GetSubModules(&BlobReader{Content: io.NopCloser(strings.NewReader(tt.content))})
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
