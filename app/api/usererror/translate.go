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

package usererror

import (
	"context"
	"net/http"
	"net/url"

	apiauth "github.com/harness/gitness/app/api/auth"
	"github.com/harness/gitness/app/api/controller/limiter"
	"github.com/harness/gitness/app/services/codeowners"
	"github.com/harness/gitness/app/services/publicaccess"
	"github.com/harness/gitness/app/services/webhook"
	"github.com/harness/gitness/blob"
	"github.com/harness/gitness/errors"
	"github.com/harness/gitness/git/api"
	"github.com/harness/gitness/lock"
	"github.com/harness/gitness/store"
	"github.com/harness/gitness/types/check"

	"github.com/rs/zerolog/log"
)

func Translate(ctx context.Context, err error) *Error {
	var (
		rError                       *Error
		checkError                   *check.ValidationError
		appError                     *errors.Error
		unrelatedHistoriesErr        *api.UnrelatedHistoriesError
		maxBytesErr                  *http.MaxBytesError
		codeOwnersTooLargeError      *codeowners.TooLargeError
		codeOwnersFileParseError     *codeowners.FileParseError
		codeOwnersInvalidFileTypeErr *codeowners.InvalidFileTypeError
		lockError                    *lock.Error
		totalQuotaStorageErr         *limiter.TotalQuotaStorageError
	)

	// print original error for debugging purposes
	log.Ctx(ctx).Info().Err(err).Msgf("translating error to user facing error")

	// TODO: Improve performance of checking multiple errors with errors.Is

	switch {
	// api errors
	case errors.As(err, &rError):
		return rError

	// must stay above the appError case - a cancellation wrapped by errors.Internalf
	// unwraps to context.Canceled and would otherwise be translated to a 500.
	case errors.Is(err, context.Canceled):
		return ErrClientClosedRequest

	// an outgoing call to a dependency (e.g. access control) timing out is transient.
	// Keep above the appError case, which would otherwise report it as a 500.
	case isTimeout(err):
		return ErrServiceUnavailable

	// an upstream call that didn't complete in time is a gateway timeout, not an internal fault.
	// A bare context deadline is not matched, as it may come from local work (e.g. a database
	// statement). Keep above the appError case, which would otherwise report it as a 500.
	case errors.Is(err, errors.ErrUpstreamTimeout):
		return ErrGatewayTimeout

	// api auth errors
	case errors.Is(err, apiauth.ErrForbidden):
		return ErrForbidden

	case errors.Is(err, apiauth.ErrUnauthorized):
		return ErrUnauthorized

	// validation errors
	case errors.As(err, &checkError):
		return New(http.StatusBadRequest, checkError.Error())

	// store errors
	case errors.Is(err, store.ErrResourceNotFound):
		return ErrNotFound
	case errors.Is(err, store.ErrDuplicate):
		return ErrDuplicate
	case errors.Is(err, store.ErrPrimaryPathCantBeDeleted):
		return ErrPrimaryPathCantBeDeleted
	case errors.Is(err, store.ErrPathTooLong):
		return ErrPathTooLong
	case errors.Is(err, store.ErrNoChangeInRequestedMove):
		return ErrNoChange
	case errors.Is(err, store.ErrIllegalMoveCyclicHierarchy):
		return ErrCyclicHierarchy
	case errors.Is(err, store.ErrSpaceWithChildsCantBeDeleted):
		return ErrSpaceWithChildsCantBeDeleted
	case errors.Is(err, limiter.ErrMaxNumReposReached):
		return Forbidden(err.Error())
	// Only the blocking level is a rejection. The advisory ones are filtered out where the
	// limiter is called, because they are meant for the push output, so one arriving here
	// is a bug and is left to fall through to an internal error rather than be reported to
	// the user as a limit that stopped them.
	case errors.As(err, &totalQuotaStorageErr) && totalQuotaStorageErr.Blocked():
		return Forbidden(totalQuotaStorageErr.UserMessage())

	//	upload errors
	case errors.Is(err, blob.ErrNotFound):
		return ErrNotFound
	case errors.As(err, &maxBytesErr):
		return RequestTooLargef("The request is too large. maximum allowed size is %d bytes", maxBytesErr.Limit)

	case errors.Is(err, store.ErrLicenseExpired):
		return BadRequestf("license expired.")

	case errors.Is(err, store.ErrLicenseNotFound):
		return BadRequestf("license not found.")

	case errors.Is(err, ErrQuarantinedArtifact):
		return ErrQuarantinedArtifact

	// git errors
	case errors.As(err, &appError):
		if appError.Err != nil {
			log.Ctx(ctx).Warn().Err(appError.Err).Msgf("Application error translation is omitting internal details.")
		}

		return NewWithPayload(
			httpStatusCode(appError.Status),
			appError.Message,
			appError.Details,
		)
	case errors.As(err, &unrelatedHistoriesErr):
		return NewWithPayload(
			http.StatusBadRequest,
			err.Error(),
			unrelatedHistoriesErr.Map(),
		)

	// webhook errors
	case errors.Is(err, webhook.ErrWebhookNotRetriggerable):
		return ErrWebhookNotRetriggerable

	// codeowners errors
	case errors.Is(err, codeowners.ErrNotFound):
		return ErrCodeOwnersNotFound
	case errors.As(err, &codeOwnersTooLargeError):
		return UnprocessableEntity(codeOwnersTooLargeError.Error())
	case errors.As(err, &codeOwnersInvalidFileTypeErr):
		return UnprocessableEntity(codeOwnersInvalidFileTypeErr.Error())
	case errors.As(err, &codeOwnersFileParseError):
		return NewWithPayload(
			http.StatusUnprocessableEntity,
			codeOwnersFileParseError.Error(),
			map[string]any{
				"line_number": codeOwnersFileParseError.LineNumber,
				"line":        codeOwnersFileParseError.Line,
				"err":         codeOwnersFileParseError.Err.Error(),
			},
		)
	// lock errors
	case errors.As(err, &lockError):
		return errorFromLockError(lockError)

	// public access errors
	case errors.Is(err, publicaccess.ErrPublicAccessNotAllowed):
		return BadRequestf("Public access on resources is not allowed.")

	// unknown error
	default:
		log.Ctx(ctx).Warn().Err(err).Msgf("Unable to translate error - returning Internal Error.")
		return ErrInternal
	}
}

// isTimeout returns true if an outgoing HTTP call to another service timed out.
// A bare context deadline is intentionally not matched: it is kept as an internal error.
func isTimeout(err error) bool {
	var urlErr *url.Error
	return errors.As(err, &urlErr) && urlErr.Timeout()
}

// errorFromLockError returns the associated error for a given lock error.
func errorFromLockError(err *lock.Error) *Error {
	if err.Kind == lock.ErrorKindCannotLock ||
		err.Kind == lock.ErrorKindLockHeld ||
		err.Kind == lock.ErrorKindMaxRetriesExceeded {
		return ErrResourceLocked
	}

	return ErrInternal
}

// lookup of git error codes to HTTP status codes.
var codes = map[errors.Status]int{
	errors.StatusConflict:            http.StatusConflict,
	errors.StatusInvalidArgument:     http.StatusBadRequest,
	errors.StatusNotFound:            http.StatusNotFound,
	errors.StatusNotImplemented:      http.StatusNotImplemented,
	errors.StatusPreconditionFailed:  http.StatusPreconditionFailed,
	errors.StatusUnauthorized:        http.StatusUnauthorized,
	errors.StatusForbidden:           http.StatusForbidden,
	errors.StatusInternal:            http.StatusInternalServerError,
	errors.StatusUnprocessableEntity: http.StatusUnprocessableEntity,
}

// httpStatusCode returns the associated HTTP status code for a git error code.
func httpStatusCode(code errors.Status) int {
	if v, ok := codes[code]; ok {
		return v
	}
	return http.StatusInternalServerError
}
