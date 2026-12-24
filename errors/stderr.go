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

package errors

import "errors"

// ErrUpstreamTimeout marks an error caused by a call to another service not completing in time, be it
// the service's own timeout or the caller's deadline. It is meant to be wrapped together with the
// underlying context error, so that the API layer can tell it apart from a deadline hit by local work,
// which is not a gateway problem.
var ErrUpstreamTimeout = errors.New("upstream call timed out")

func New(text string) error {
	return errors.New(text)
}

func Is(err error, target error) bool {
	return errors.Is(err, target)
}

func As(err error, target any) bool {
	return errors.As(err, target)
}

// AsType is As for a single target type, so that a caller can bind the error and test it
// in one expression: quotaErr, ok := AsType[*QuotaError](err).
func AsType[T error](err error) (T, bool) {
	return errors.AsType[T](err)
}
