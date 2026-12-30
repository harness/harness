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

package render

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"syscall"

	"github.com/harness/gitness/app/api/usererror"

	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// firstChunkSize is how much of a body ReadFrom sends through Write before handing the copy to the
// wrapped writer's io.ReaderFrom. It matches the size net/http uses for content sniffing.
const firstChunkSize = 512

// StreamWriter wraps an http.ResponseWriter and records whether the response has started, i.e. whether
// a status code or any body bytes have been sent, and the last error writing to the client. Handlers
// that stream a body (archives, raw diffs, downloads) use it to decide whether an error can still be
// rendered as a proper error response, and whether a failure was caused by the client going away.
type StreamWriter struct {
	http.ResponseWriter
	started  bool
	writeErr error
}

// NewStreamWriter returns a StreamWriter wrapping w.
func NewStreamWriter(w http.ResponseWriter) *StreamWriter {
	return &StreamWriter{ResponseWriter: w}
}

// WriteHeader marks the response as started for any status code. Even an informational (1xx) status
// can't be treated as uncommitted, as some wrappers in the middleware chain latch on the first
// WriteHeader call and drop any later status.
func (w *StreamWriter) WriteHeader(code int) {
	w.started = true
	w.ResponseWriter.WriteHeader(code)
}

// Write marks the response as started even for an empty p: net/http commits the 200 status on any
// Write call, including a zero-length one.
func (w *StreamWriter) Write(p []byte) (int, error) {
	w.started = true
	n, err := w.ResponseWriter.Write(p)
	if err != nil {
		w.writeErr = err
	}
	return n, err
}

// ReadFrom implements io.ReaderFrom so io.Copy into a StreamWriter uses the wrapped writer's ReadFrom.
// Until the response has started, the first bytes go through Write: some wrappers commit the status as
// soon as their ReadFrom is called, which would leave a source that fails before producing any data
// unable to report the error.
//
// A failure reading src is told apart from a failure writing to the client, so a broken source, such as
// an upstream connection reset, is never mistaken for a disconnected client. That takes wrapping src,
// which would hide it from net/http's sendfile path, so a regular file is passed through unwrapped: an
// *os.File reaches ReadFrom through the io.Copy fallback in its WriteTo, and net's sendfile accepts it
// there. Reading a regular file never fails with the errors that mark a client as gone, so a failure
// while copying one is recorded as a write failure without that risk.
func (w *StreamWriter) ReadFrom(src io.Reader) (int64, error) {
	rf, ok := w.ResponseWriter.(io.ReaderFrom)
	if !ok {
		return io.Copy(writerOnly{w}, src)
	}

	var n int64
	if !w.started {
		n0, err := io.Copy(writerOnly{w}, io.LimitReader(src, firstChunkSize))
		n += n0
		if err != nil || n0 < firstChunkSize {
			return n, err
		}
	}

	if isRegularFile(src) {
		n1, err := rf.ReadFrom(src)
		n += n1
		if err != nil {
			w.writeErr = err
		}
		return n, err
	}

	rec := &readErrRecorder{Reader: src}
	n1, err := rf.ReadFrom(rec)
	n += n1
	if err != nil && rec.err == nil {
		w.writeErr = err
	}

	return n, err
}

// Flush implements http.Flusher if the wrapped writer supports it.
func (w *StreamWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		w.started = true
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *StreamWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Started reports whether a status code or any part of the body has been sent.
func (w *StreamWriter) Started() bool {
	return w.started
}

// clientGone reports whether a streaming failure was caused by the client going away: writing to it
// failed with a disconnect error, or the request was canceled. An error reading the source never
// counts by itself, as a dropped connection to storage looks the same as a dropped client.
func (w *StreamWriter) clientGone(ctx context.Context) bool {
	return isClientGone(w.writeErr) || errors.Is(ctx.Err(), context.Canceled)
}

// StreamError handles an error returned while streaming a response body into w.
// If nothing has been sent yet the error is rendered as a translated user error (e.g. 504 on a timeout).
// Otherwise see AbortStream.
func StreamError(ctx context.Context, w *StreamWriter, err error) {
	if w.Started() {
		AbortStream(ctx, w, err)
		return
	}

	// The error body is JSON, not the attachment the handler was about to send.
	w.Header().Del("Content-Disposition")
	TranslatedUserError(ctx, w, err)
}

// AbortStream handles an error that happened after the response written through w started. The status
// code and part of the body are already on the wire, so rendering an error would only append it to the
// body and leave the client with a corrupt but successful-looking response. Instead the error is logged
// and the handler is aborted with http.ErrAbortHandler, which makes net/http drop the connection (HTTP/1)
// or reset the stream (HTTP/2), so the client sees a failed, truncated transfer.
//
// If the client already went away there is nothing to abort and the function returns.
//
// Middleware that must run for every request (logging, metering, tracing) has to do its work in a defer,
// as the panic skips code placed after next.ServeHTTP.
func AbortStream(ctx context.Context, w *StreamWriter, err error) {
	if w.clientGone(ctx) {
		log.Ctx(ctx).Debug().Err(err).Msg("client disconnected while streaming response")
		return
	}

	log.Ctx(ctx).Err(err).Msg("failed to stream response after it started, aborting the response")

	// The status line already went out, so the access log and the HTTP server metrics record the
	// response as a success, and the panic skips the code that would otherwise finish the request
	// span. Mark the span here so the trace shows the failure.
	span := trace.SpanFromContext(ctx)
	span.RecordError(err)
	span.SetStatus(codes.Error, "response aborted after streaming started")

	panic(http.ErrAbortHandler)
}

// StreamTextError handles an error from a plain text streaming endpoint. If nothing was written yet
// it writes the user facing message of the error as plain text with the given status code, so
// internal error details don't reach the client (usererror.Translate logs the full error).
// Otherwise it aborts the response like AbortStream.
func StreamTextError(ctx context.Context, w *StreamWriter, err error, code int) {
	if w.Started() {
		AbortStream(ctx, w, err)
		return
	}

	http.Error(w, usererror.Translate(ctx, err).Message, code)
}

// isRegularFile reports whether src is a regular file that net's sendfile can copy from: an *os.File,
// or the WriteTo-less wrapper os passes to io.Copy, optionally behind an *io.LimitedReader. Pipes and
// sockets opened as files are excluded: sendfile gains nothing from them, and a socket can fail on the
// read side with the errors that mark a client as gone.
func isRegularFile(src io.Reader) bool {
	if lr, ok := src.(*io.LimitedReader); ok {
		src = lr.R
	}
	if _, ok := src.(syscall.Conn); !ok {
		return false
	}
	st, ok := src.(interface{ Stat() (os.FileInfo, error) })
	if !ok {
		return false
	}
	fi, err := st.Stat()
	return err == nil && fi.Mode().IsRegular()
}

// writerOnly hides every method of the writer but Write, so io.Copy doesn't call back into ReadFrom.
type writerOnly struct {
	io.Writer
}

// readErrRecorder remembers the error returned by the wrapped reader, other than io.EOF.
type readErrRecorder struct {
	io.Reader
	err error
}

func (r *readErrRecorder) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}
