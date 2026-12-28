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

package types

// EmailsEqual reports whether two email addresses identify the same principal.
// Only ASCII letters are compared case-insensitively; every other byte must match exactly.
//
// Do not use strings.EqualFold for identity checks: its Unicode case folding makes e.g.
// "ſ" (U+017F) equal "s", while the principal email uniqueness index (LOWER(principal_email))
// keeps them distinct, so two accounts could be treated as the same identity. Lowercase
// mapping (strings.ToLower) is not a safe replacement either: it still maps "K" (U+212A,
// Kelvin sign) to "k" and "İ" (U+0130) to "i̇".
//
// This is intentionally stricter than the database: depending on the locale, LOWER() may fold
// non-ASCII letters, but here "ZOË@x.io" and "zoë@x.io" are different. That fails closed:
// at worst a non-ASCII address written in a different case does not match.
func EmailsEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		ca, cb := a[i], b[i]
		if ca == cb {
			continue
		}
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
