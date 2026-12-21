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

package database

import (
	"context"
	"fmt"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	_ "github.com/mattn/go-sqlite3"
)

func TestConnectAndMigrateWithTracing(t *testing.T) {
	ctx := context.Background()

	_, err := Connect(ctx, "sqlite3", ":memory:")
	require.Error(t, err)

	db, err := Connect(ctx, "sqlite3", "file::memory:")
	require.NoError(t, err)
	assert.NoError(t, db.Close())

	migrated := false
	db, err = ConnectAndMigrate(ctx, "sqlite3", "file::memory:", func(_ context.Context, _ *sqlx.DB) error {
		migrated = true
		return nil
	})
	require.NoError(t, err)
	assert.True(t, migrated)
	assert.NoError(t, db.Close())

	for _, traced := range []bool{true, false} {
		t.Run(fmt.Sprintf("traced=%t", traced), func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
			t.Cleanup(func() { otel.SetTracerProvider(previous) })

			tracedMigrated := false
			migrateFn := func(_ context.Context, _ *sqlx.DB) error {
				tracedMigrated = true
				return nil
			}
			tracedDB, err := ConnectAndMigrateWithTracing(ctx, "sqlite3", "file::memory:", traced, migrateFn)
			require.NoError(t, err)
			assert.True(t, tracedMigrated)

			spanCtx, parent := otel.Tracer("test").Start(ctx, "parent")
			_, err = tracedDB.ExecContext(spanCtx, "SELECT 1")
			require.NoError(t, err)
			parent.End()
			assert.NoError(t, tracedDB.Close())

			assert.Equal(t, traced, hasStatementSpan(recorder.Ended()))
		})
	}
}

func hasStatementSpan(spans []sdktrace.ReadOnlySpan) bool {
	for _, span := range spans {
		if span.Name() == "sql.conn.exec" {
			return true
		}
	}
	return false
}
