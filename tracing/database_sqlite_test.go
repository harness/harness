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

//go:build !nosqlite
// +build !nosqlite

package tracing

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"go.opentelemetry.io/otel/trace"

	_ "github.com/mattn/go-sqlite3"
)

func TestOpenDB(t *testing.T) {
	for _, traceStatements := range []bool{true, false} {
		t.Run(fmt.Sprintf("traceStatements=%t", traceStatements), func(t *testing.T) {
			resetGlobals(t)

			recorder := tracetest.NewSpanRecorder()
			otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))

			db, err := OpenDB("sqlite3", "file::memory:", traceStatements)
			require.NoError(t, err)
			defer db.Close()

			ctx, parent := otel.Tracer("test").Start(context.Background(), "parent")
			defer parent.End()

			_, err = db.ExecContext(ctx, "SELECT 1")
			require.NoError(t, err)

			var v int
			err = db.QueryRowContext(ctx, "SELECT 1 WHERE 1 = 0").Scan(&v)
			require.Error(t, err)

			_, err = db.ExecContext(ctx, "INVALID SQL")
			require.Error(t, err)

			var found bool
			for _, span := range recorder.Ended() {
				if span.Name() == "sql.conn.exec" {
					found = true
					assert.Contains(t, span.Attributes(), semconv.DBSystemNameSQLite)
				}
			}
			assert.Equal(t, traceStatements, found)
		})
	}
}

func TestOpenDBOmitsArguments(t *testing.T) {
	resetGlobals(t)

	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))

	db, err := OpenDB("sqlite3", "file::memory:", true)
	require.NoError(t, err)
	defer db.Close()

	ctx, parent := otel.Tracer("test").Start(context.Background(), "parent")
	defer parent.End()

	const secret = "s3cr3t-token-value"
	var v string
	err = db.QueryRowContext(ctx, "SELECT ?", secret).Scan(&v)
	require.NoError(t, err)
	require.Equal(t, secret, v)

	var statements int
	for _, span := range recorder.Ended() {
		for _, attr := range span.Attributes() {
			assert.NotContains(t, attr.Value.Emit(), secret, "span %q attribute %q", span.Name(), attr.Key)
			// otelsql names the attribute by OTEL_SEMCONV_STABILITY_OPT_IN: db.statement by default, db.query.text when
			// opted in.
			if attr.Key == "db.statement" || attr.Key == semconv.DBQueryTextKey {
				statements++
				assert.Equal(t, "SELECT ?", attr.Value.AsString())
			}
		}
	}
	assert.Positive(t, statements, "the statement text should be recorded")
}

func TestOpenDBSkipsStatementsWithoutRecordingParent(t *testing.T) {
	resetGlobals(t)

	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))

	db, err := OpenDB("sqlite3", "file::memory:", true)
	require.NoError(t, err)
	defer db.Close()

	_, err = db.ExecContext(context.Background(), "SELECT 1")
	require.NoError(t, err)

	// A sampled-out request carries a span context, but its span isn't recording.
	_, parent := otel.Tracer("test").Start(context.Background(), "parent")
	notRecording := trace.ContextWithSpanContext(context.Background(), parent.SpanContext())
	parent.End()
	_, err = db.ExecContext(notRecording, "SELECT 1")
	require.NoError(t, err)

	for _, span := range recorder.Ended() {
		assert.NotEqual(t, "sql.conn.exec", span.Name())
	}
}

func TestDBSystemAttribute(t *testing.T) {
	assert.Equal(t, semconv.DBSystemNamePostgreSQL, dbSystemAttribute("postgres"))
	assert.Equal(t, semconv.DBSystemNameSQLite, dbSystemAttribute("sqlite3"))
	assert.Equal(t, semconv.DBSystemNameKey.String("mysql"), dbSystemAttribute("mysql"))
}
