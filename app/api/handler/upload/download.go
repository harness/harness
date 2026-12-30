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

package upload

import (
	"mime"
	"net/http"
	"path"

	"github.com/harness/gitness/app/api/controller/upload"
	"github.com/harness/gitness/app/api/render"
	"github.com/harness/gitness/app/api/request"

	"github.com/rs/zerolog/log"
)

// defaultContentType is used when the stored file's extension is unknown. Without an
// explicit content type the standard library sniffs the body, which combined with
// nosniff would leave the browser guessing.
const defaultContentType = "application/octet-stream"

// contentTypeForFile derives the content type from the stored file's extension. Uploads
// are stored as "<uuid><extension>" where the extension is derived from the sniffed mime
// type at upload time, so the extension is trustworthy here.
func contentTypeForFile(filename string) string {
	if contentType := mime.TypeByExtension(path.Ext(filename)); contentType != "" {
		return contentType
	}

	return defaultContentType
}

func HandleDownoad(controller *upload.Controller) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		session, _ := request.AuthSessionFrom(ctx)
		repoRef, err := request.GetRepoRefFromPath(r)
		if err != nil {
			render.TranslatedUserError(ctx, w, err)
			return
		}

		filename, err := request.GetRemainderFromPath(r)
		if err != nil {
			render.TranslatedUserError(ctx, w, err)
			return
		}

		signedFileURL, file, err := controller.Download(ctx, session, repoRef, filename)
		if err != nil {
			render.TranslatedUserError(ctx, w, err)
			return
		}
		if file != nil {
			render.UserContentSecurityHeaders(w)
			w.Header().Set("Content-Type", contentTypeForFile(filename))

			// Deferred so the file is closed even if render.Reader aborts the response.
			defer func() {
				if err := file.Close(); err != nil {
					log.Ctx(ctx).Error().Err(err).Msg("failed to close file after rendering")
				}
			}()

			render.Reader(ctx, w, http.StatusOK, file)
			return
		}
		http.Redirect(
			w,
			r,
			signedFileURL,
			http.StatusTemporaryRedirect,
		)
	}
}
