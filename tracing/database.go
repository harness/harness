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

package tracing

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"

	"github.com/XSAM/otelsql"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"go.opentelemetry.io/otel/trace"
)

// OpenDB opens a database handle. With traceStatements, its driver creates a span for every statement run under
// a recording span. Statements without one (background loops, migrations) get none, so they don't become
// single-span root traces. Spans carry the statement text but never its arguments, so values must be passed as
// bind parameters rather than formatted into the SQL.
func OpenDB(driver string, datasource string, traceStatements bool) (*sql.DB, error) {
	if !traceStatements {
		return sql.Open(driver, datasource)
	}

	return otelsql.Open(driver, datasource,
		otelsql.WithAttributes(dbSystemAttribute(driver)),
		otelsql.WithSpanOptions(otelsql.SpanOptions{
			DisableErrSkip:       true,
			OmitConnResetSession: true,
			OmitConnPrepare:      true,
			OmitRows:             true,
			OmitConnectorConnect: true,
			RecordError: func(err error) bool {
				return !errors.Is(err, sql.ErrNoRows)
			},
			SpanFilter: func(ctx context.Context, _ otelsql.Method, _ string, _ []sqldriver.NamedValue) bool {
				return trace.SpanFromContext(ctx).IsRecording()
			},
		}),
	)
}

func dbSystemAttribute(driver string) attribute.KeyValue {
	switch driver {
	case "postgres":
		return semconv.DBSystemNamePostgreSQL
	case "sqlite3":
		return semconv.DBSystemNameSQLite
	default:
		return semconv.DBSystemNameKey.String(driver)
	}
}
