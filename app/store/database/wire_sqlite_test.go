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
	"time"

	"github.com/harness/gitness/store/database"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	_ "github.com/mattn/go-sqlite3"
)

func TestProvideDatabase(t *testing.T) {
	for _, traced := range []bool{true, false} {
		t.Run(fmt.Sprintf("traced=%t", traced), func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
			t.Cleanup(func() { otel.SetTracerProvider(previous) })

			ctx, parent := otel.Tracer("test").Start(context.Background(), "parent")
			defer parent.End()
			db, err := ProvideDatabase(ctx, database.Config{
				Driver:          "sqlite3",
				Datasource:      "file::memory:",
				TraceStatements: traced,
				MaxOpenConns:    1,
				MaxIdleConns:    1,
				ConnMaxLifetime: time.Minute,
			})
			require.NoError(t, err)

			_, err = db.ExecContext(ctx, "SELECT 1")
			require.NoError(t, err)
			assert.NoError(t, db.Close())

			var traceStatements bool
			for _, span := range recorder.Ended() {
				if span.Name() == "sql.conn.exec" {
					traceStatements = true
				}
			}
			assert.Equal(t, traced, traceStatements)
		})
	}
}
