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

package enum

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCodeOwnersMode_Enum(t *testing.T) {
	require.Equal(t, []any{CodeOwnersModeAdaptive, CodeOwnersModeOff, CodeOwnersModeStrict}, CodeOwnersMode("").Enum())
}

func TestCodeOwnersMode_Sanitize(t *testing.T) {
	got, ok := CodeOwnersModeAdaptive.Sanitize()
	require.True(t, ok)
	require.Equal(t, CodeOwnersModeAdaptive, got)

	_, ok = CodeOwnersMode("bogus").Sanitize()
	require.False(t, ok)

	modes, def := GetAllCodeOwnersModes()
	require.Len(t, modes, 3)
	require.Equal(t, CodeOwnersModeStrict, def)
}
