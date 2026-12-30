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
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	gitnesserrors "github.com/harness/gitness/errors"

	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestStreamWriter_Started(t *testing.T) {
	tests := []struct {
		name  string
		write func(w *StreamWriter)
		want  bool
	}{
		{"nothing written", func(*StreamWriter) {}, false},
		{"header only", func(w *StreamWriter) { w.Header().Set("X-Test", "1") }, false},
		{"write header", func(w *StreamWriter) { w.WriteHeader(http.StatusOK) }, true},
		{"write body", func(w *StreamWriter) { _, _ = w.Write([]byte("x")) }, true},
		// net/http commits the status on any Write, and some wrappers latch on a 1xx WriteHeader.
		{"empty write", func(w *StreamWriter) { _, _ = w.Write(nil) }, true},
		{"informational header", func(w *StreamWriter) { w.WriteHeader(http.StatusEarlyHints) }, true},
		{"flush", func(w *StreamWriter) { w.Flush() }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := NewStreamWriter(httptest.NewRecorder())
			tt.write(w)
			if got := w.Started(); got != tt.want {
				t.Fatalf("Started() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStreamError_BeforeStart_RendersError(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NewStreamWriter(rec)
	w.Header().Set("Content-Disposition", "attachment; filename=repo.zip")
	w.Header().Set("Content-Type", "application/zip")

	StreamError(context.Background(), w, fmt.Errorf("archive: %w", gitnesserrors.ErrUpstreamTimeout))

	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusGatewayTimeout)
	}
	if got := rec.Header().Get("Content-Disposition"); got != "" {
		t.Fatalf("Content-Disposition = %q, want it removed", got)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
}

func TestStreamError_AfterStart_Aborts(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NewStreamWriter(rec)
	_, _ = w.Write([]byte("partial archive"))

	defer func() {
		if r := recover(); !errors.Is(asError(r), http.ErrAbortHandler) {
			t.Fatalf("recovered %v, want http.ErrAbortHandler", r)
		}
		if got := rec.Body.String(); got != "partial archive" {
			t.Fatalf("body = %q, want the partial data with no error appended", got)
		}
	}()

	StreamError(context.Background(), w, context.DeadlineExceeded)
	t.Fatal("StreamError returned, want it to abort")
}

func TestAbortStream_MarksSpanAsError(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx, span := provider.Tracer("test").Start(context.Background(), "request")

	w := NewStreamWriter(httptest.NewRecorder())
	_, _ = w.Write([]byte("partial"))

	func() {
		defer func() { _ = recover() }()
		AbortStream(ctx, w, errors.New("storage failure"))
	}()
	span.End()

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	if got := spans[0].Status().Code; got != codes.Error {
		t.Fatalf("span status = %v, want Error", got)
	}
	if len(spans[0].Events()) == 0 {
		t.Fatal("span has no events, want the error recorded")
	}
}

func TestStreamTextError_BeforeStart_HidesInternalDetails(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NewStreamWriter(rec)

	StreamTextError(context.Background(), w, errors.New("dial tcp 10.0.0.7:3000: connection refused"),
		http.StatusOK)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	if strings.Contains(body, "10.0.0.7") {
		t.Fatalf("body = %q, leaks the internal error", body)
	}
	if !strings.Contains(body, "Internal error occurred") {
		t.Fatalf("body = %q, want the user facing message", body)
	}
}

func TestStreamTextError_AfterStart_Aborts(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NewStreamWriter(rec)
	_, _ = w.Write([]byte("diff --git"))

	defer func() {
		if r := recover(); !errors.Is(asError(r), http.ErrAbortHandler) {
			t.Fatalf("recovered %v, want http.ErrAbortHandler", r)
		}
		if got := rec.Body.String(); got != "diff --git" {
			t.Fatalf("body = %q, want the partial data with no error appended", got)
		}
	}()

	StreamTextError(context.Background(), w, errors.New("storage failure"), http.StatusOK)
	t.Fatal("StreamTextError returned, want it to abort")
}

func TestAbortStream_ClientGone(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name      string
		ctx       context.Context
		writeErr  error
		err       error
		wantAbort bool
	}{
		{
			name:     "write to client failed with broken pipe",
			ctx:      context.Background(),
			writeErr: fmt.Errorf("write: %w", syscall.EPIPE),
			err:      fmt.Errorf("write: %w", syscall.EPIPE),
		},
		{
			name: "request canceled",
			ctx:  canceledCtx,
			err:  fmt.Errorf("read: %w", context.Canceled),
		},
		{
			// A reset on the connection to storage is not the client going away.
			name:      "source read failed with connection reset",
			ctx:       context.Background(),
			err:       fmt.Errorf("read: %w", syscall.ECONNRESET),
			wantAbort: true,
		},
		{
			name:      "source read failed with context canceled from elsewhere",
			ctx:       context.Background(),
			err:       fmt.Errorf("read: %w", context.Canceled),
			wantAbort: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := NewStreamWriter(httptest.NewRecorder())
			w.writeErr = tt.writeErr

			aborted := func() (aborted bool) {
				defer func() {
					r := recover()
					if r != nil && r != http.ErrAbortHandler { //nolint:errorlint // sentinel panic value
						t.Fatalf("recovered %v, want http.ErrAbortHandler", r)
					}
					aborted = r != nil
				}()
				AbortStream(tt.ctx, w, tt.err)
				return false
			}()

			if aborted != tt.wantAbort {
				t.Fatalf("aborted = %v, want %v", aborted, tt.wantAbort)
			}
		})
	}
}

// readerFromRecorder is a ResponseWriter whose ReadFrom commits the status before reading anything, like
// some middleware wrappers do.
type readerFromRecorder struct {
	*httptest.ResponseRecorder
	readFromCalled bool
	readFromSrc    io.Reader
	wroteHeader    bool
}

func (w *readerFromRecorder) WriteHeader(code int) {
	w.wroteHeader = true
	w.ResponseRecorder.WriteHeader(code)
}

func (w *readerFromRecorder) ReadFrom(src io.Reader) (int64, error) {
	w.readFromCalled = true
	w.readFromSrc = src
	w.WriteHeader(http.StatusOK)
	return io.Copy(w.ResponseRecorder, src)
}

func TestStreamWriter_ReadFrom(t *testing.T) {
	t.Run("source failing before any data leaves the response unstarted", func(t *testing.T) {
		rec := &readerFromRecorder{ResponseRecorder: httptest.NewRecorder()}
		w := NewStreamWriter(rec)

		_, err := io.Copy(w, failingReader{err: syscall.ECONNRESET})
		if !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("err = %v, want ECONNRESET", err)
		}
		if w.Started() {
			t.Fatal("response started, want unstarted")
		}
		if rec.readFromCalled {
			t.Fatal("wrapped ReadFrom called, want the first bytes to go through Write")
		}
		if rec.wroteHeader {
			t.Fatal("status committed, want none")
		}
		if w.writeErr != nil {
			t.Fatalf("writeErr = %v, want nil for a read failure", w.writeErr)
		}
	})

	t.Run("regular file reaches the wrapped ReaderFrom unwrapped", func(t *testing.T) {
		body := strings.Repeat("f", 4*firstChunkSize)
		f, err := os.CreateTemp(t.TempDir(), "body")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err = f.WriteString(body); err != nil {
			t.Fatal(err)
		}
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}

		rec := &readerFromRecorder{ResponseRecorder: httptest.NewRecorder()}
		w := NewStreamWriter(rec)

		// The file's WriteTo falls back to io.Copy into the StreamWriter's ReadFrom, as it does for a
		// real response.
		n, err := io.Copy(w, f)
		if err != nil || n != int64(len(body)) {
			t.Fatalf("copy = %d, %v; want %d, nil", n, err, len(body))
		}
		if !rec.readFromCalled {
			t.Fatal("wrapped ReadFrom not called")
		}
		if !isRegularFile(rec.readFromSrc) {
			t.Fatalf("wrapped ReadFrom got %T, want the file so sendfile can be used", rec.readFromSrc)
		}
		if got := rec.Body.String(); got != body {
			t.Fatalf("body has %d bytes, want %d", len(got), len(body))
		}
	})

	t.Run("large body is handed to the wrapped ReaderFrom", func(t *testing.T) {
		rec := &readerFromRecorder{ResponseRecorder: httptest.NewRecorder()}
		w := NewStreamWriter(rec)
		body := strings.Repeat("x", 4*firstChunkSize)

		n, err := io.Copy(w, readerOnly{strings.NewReader(body)})
		if err != nil || n != int64(len(body)) {
			t.Fatalf("copy = %d, %v; want %d, nil", n, err, len(body))
		}
		if !rec.readFromCalled || rec.Body.String() != body || !w.Started() {
			t.Fatalf("readFromCalled=%v started=%v body len %d", rec.readFromCalled, w.Started(), rec.Body.Len())
		}
	})

	t.Run("read failure mid-stream is not recorded as a write failure", func(t *testing.T) {
		rec := &readerFromRecorder{ResponseRecorder: httptest.NewRecorder()}
		w := NewStreamWriter(rec)
		src := readerOnly{io.MultiReader(
			strings.NewReader(strings.Repeat("x", 2*firstChunkSize)),
			failingReader{err: syscall.ECONNRESET},
		)}

		_, err := io.Copy(w, src)
		if !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("err = %v, want ECONNRESET", err)
		}
		if !rec.readFromCalled {
			t.Fatal("wrapped ReadFrom not called")
		}
		if w.writeErr != nil {
			t.Fatalf("writeErr = %v, want nil", w.writeErr)
		}
	})

	t.Run("write failure is recorded", func(t *testing.T) {
		w := NewStreamWriter(failingWriter{ResponseRecorder: httptest.NewRecorder(), err: syscall.EPIPE})

		_, err := io.Copy(w, strings.NewReader("data"))
		if !errors.Is(err, syscall.EPIPE) || !errors.Is(w.writeErr, syscall.EPIPE) {
			t.Fatalf("err = %v, writeErr = %v; want EPIPE", err, w.writeErr)
		}
	})
}

func TestIsRegularFile(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "body")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	conn, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()

	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		t.Fatalf("conn is %T, want *net.TCPConn", conn)
	}
	sockFile, err := tcpConn.File()
	if err != nil {
		t.Fatal(err)
	}
	defer sockFile.Close()

	tests := []struct {
		name string
		src  io.Reader
		want bool
	}{
		{name: "file", src: f, want: true},
		{name: "limited file", src: io.LimitReader(f, 10), want: true},
		{name: "tcp connection", src: conn, want: false},
		{name: "in-memory reader", src: strings.NewReader("x"), want: false},
		{name: "wrapped file", src: readerOnly{f}, want: false},
		{name: "pipe", src: pr, want: false},
		{name: "socket as a file", src: sockFile, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isRegularFile(tt.src); got != tt.want {
				t.Fatalf("isRegularFile = %v, want %v", got, tt.want)
			}
		})
	}
}

// recordAbort records whether the handler panicked with http.ErrAbortHandler, then lets the panic
// continue to the router's Recoverer.
func recordAbort(next http.Handler, aborted *atomic.Bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rv := recover(); rv != nil {
				aborted.Store(errors.Is(asError(rv), http.ErrAbortHandler))
				panic(rv)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// TestStreamError_AfterEmptyWrite_ClientSeesFailure guards against treating an empty Write as not
// started: net/http commits the 200 status on it, so rendering the error would send a 200 with a JSON
// error body.
func TestStreamError_AfterEmptyWrite_ClientSeesFailure(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		sw := NewStreamWriter(w)
		_, _ = sw.Write(nil)
		StreamError(r.Context(), sw, fmt.Errorf("archive: %w", gitnesserrors.ErrUpstreamTimeout))
	})

	var aborted atomic.Bool
	srv := httptest.NewServer(middleware.Recoverer(recordAbort(handler, &aborted)))
	defer srv.Close()

	var body []byte
	resp, err := http.Get(srv.URL) //nolint:noctx // test server
	if err == nil {
		defer resp.Body.Close()
		body, err = io.ReadAll(resp.Body)
	}

	if !aborted.Load() {
		t.Fatal("handler did not abort with http.ErrAbortHandler")
	}
	if err == nil {
		t.Fatalf("got a complete %d response with body %q, want a failed transfer", resp.StatusCode, body)
	}
	// The connection is dropped, either before the response arrives or while reading its body.
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v, want the dropped connection to show up as EOF", err)
	}
}

// TestStreamError_AfterStart_ClientSeesFailure checks, through a real server and the router's Recoverer
// middleware, that a failure after partial writes surfaces to the client as a failed transfer rather
// than a complete body with an error appended.
func TestStreamError_AfterStart_ClientSeesFailure(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		sw := NewStreamWriter(w)
		_, _ = sw.Write([]byte(strings.Repeat("a", 1024)))
		sw.Flush()
		StreamError(r.Context(), sw, context.DeadlineExceeded)
	})

	srv := httptest.NewServer(middleware.Recoverer(handler))
	defer srv.Close()

	resp, err := http.Get(srv.URL) //nolint:noctx // test server
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d (already sent before the failure)", resp.StatusCode, http.StatusOK)
	}

	body, err := io.ReadAll(resp.Body)
	if err == nil {
		t.Fatalf("reading body succeeded with %d bytes, want a truncated transfer error", len(body))
	}
	if strings.Contains(string(body), "{") {
		t.Fatalf("body contains a rendered error: %q", body)
	}
}

// readerOnly hides WriterTo, so io.Copy goes through the destination's ReadFrom.
type readerOnly struct{ io.Reader }

func asError(r any) error {
	err, _ := r.(error)
	return err
}
