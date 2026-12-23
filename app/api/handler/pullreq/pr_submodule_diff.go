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

package pullreq

import (
	"net/http"

	"github.com/harness/gitness/app/api/controller/pullreq"
	"github.com/harness/gitness/app/api/render"
	"github.com/harness/gitness/app/api/request"
	"github.com/harness/gitness/app/api/usererror"
)

// HandleSubmoduleDiff returns a http.HandlerFunc that expands a submodule pointer change of a pull request
// into the files changed in the submodule repository.
func HandleSubmoduleDiff(pullreqCtrl *pullreq.Controller) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		session, _ := request.AuthSessionFrom(ctx)

		repoRef, err := request.GetRepoRefFromPath(r)
		if err != nil {
			render.TranslatedUserError(ctx, w, err)
			return
		}

		pullreqNumber, err := request.GetPullReqNumberFromPath(r)
		if err != nil {
			render.TranslatedUserError(ctx, w, err)
			return
		}

		path := request.QueryParamOrDefault(r, "path", "")
		if path == "" {
			render.TranslatedUserError(ctx, w, usererror.BadRequest("Query parameter 'path' is required."))
			return
		}

		base := request.QueryParamOrDefault(r, "base", "")
		head := request.QueryParamOrDefault(r, "head", "")
		if (base == "") != (head == "") {
			render.TranslatedUserError(ctx, w,
				usererror.BadRequest("Query parameters 'base' and 'head' must be provided together."))
			return
		}

		out, err := pullreqCtrl.SubmoduleDiff(ctx, session, repoRef, pullreqNumber, path, base, head)
		if err != nil {
			render.TranslatedUserError(ctx, w, err)
			return
		}

		render.JSON(w, http.StatusOK, out)
	}
}
