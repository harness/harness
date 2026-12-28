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

import (
	"strings"
	"testing"
)

func TestEmailsEqual(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want bool
	}{
		{name: "identical", a: "jane@example.com", b: "jane@example.com", want: true},
		{name: "ascii case differs", a: "Jane@Example.COM", b: "jane@example.com", want: true},
		{name: "different", a: "jane@example.com", b: "john@example.com", want: false},
		{name: "different length", a: "jane@example.com", b: "jane@example.co", want: false},
		{name: "empty", a: "", b: "", want: true},
		{name: "long s look-alike", a: "ſam@example.com", b: "sam@example.com", want: false},
		{name: "kelvin sign look-alike", a: "Kate@example.com", b: "kate@example.com", want: false},
		{name: "same non-ascii", a: "zoë@example.com", b: "zoë@example.com", want: true},
		{name: "non-ascii case differs", a: "ZOË@example.com", b: "zoë@example.com", want: false},
		{name: "ascii adjacent to letters", a: "a[@x.io", b: "a{@x.io", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EmailsEqual(tt.a, tt.b); got != tt.want {
				t.Errorf("EmailsEqual(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
			if got := EmailsEqual(tt.b, tt.a); got != tt.want {
				t.Errorf("EmailsEqual(%q, %q) = %v, want %v", tt.b, tt.a, got, tt.want)
			}
		})
	}

	// Sanity: the look-alikes above are exactly what strings.EqualFold would accept.
	if !strings.EqualFold("ſam@example.com", "sam@example.com") {
		t.Fatal("expected strings.EqualFold to fold U+017F to 's'")
	}
}
