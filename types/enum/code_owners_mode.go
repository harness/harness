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

// CodeOwnersMode describes how a branch rule treats code owners as reviewers of a pull request.
type CodeOwnersMode string

func (CodeOwnersMode) Enum() []any { return toInterfaceSlice(CodeOwnersModes) }
func (t CodeOwnersMode) Sanitize() (CodeOwnersMode, bool) {
	return Sanitize(t, GetAllCodeOwnersModes)
}
func GetAllCodeOwnersModes() ([]CodeOwnersMode, CodeOwnersMode) {
	return CodeOwnersModes, CodeOwnersModeStrict
}

const (
	// CodeOwnersModeOff doesn't request code owners as reviewers.
	CodeOwnersModeOff CodeOwnersMode = "off"
	// CodeOwnersModeAdaptive requests the code owners and waives those the CODEOWNERS agent judged not needed.
	CodeOwnersModeAdaptive CodeOwnersMode = "adaptive"
	// CodeOwnersModeStrict requests every code owner that applies.
	CodeOwnersModeStrict CodeOwnersMode = "strict"
)

var CodeOwnersModes = sortEnum([]CodeOwnersMode{
	CodeOwnersModeOff,
	CodeOwnersModeAdaptive,
	CodeOwnersModeStrict,
})
