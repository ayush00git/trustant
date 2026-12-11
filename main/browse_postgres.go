// Copyright 2025-2026 Nuvolaris Inc
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published
// by the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package main

// PostgreSQL browser tools (spec/23-browsers.md), with pgx (pure Go).
//
// Every statement runs inside a transaction that is rolled back unless the
// caller asked to write: read-only is the default. The guard has three parts
// and needs all of them:
//
//   - BEGIN READ ONLY;
//   - set_config('statement_timeout', ..., true) runs first, so a later
//     SET TRANSACTION READ WRITE is refused ("must be called before any
//     query");
//   - the extended protocol (QueryExecModeExec) accepts one statement only, so
//     "COMMIT; DROP ..." cannot leave the transaction.
//
// It protects the user from a slip in the browser, not from the agent, which
// already has full access through its postgres MCP server.
//
// Results are requested in text format, so every value is shown exactly as
// PostgreSQL prints it (numeric, uuid, json, bytea as \x...).

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	browsePGRowMax    = 500
	browsePGCellMax   = 2 << 10
	browsePGReplyMax  = 1 << 20
	browsePGTimeoutMS = 15000
)

// browsePGURLOverride lets an integration test use its own database.
var browsePGURLOverride string

func pgConnect(ctx context.Context, cfg *opsConfig) (*pgx.Conn, error) {
	dsn := cfg.Postgres.URL
	if browsePGURLOverride != "" {
		dsn = browsePGURLOverride
	}
	if dsn == "" {
		return nil, errors.New("PostgreSQL is not enabled for this app")
	}
	pc, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL configuration")
	}
	pc.ConnectTimeout = 5 * time.Second
	pc.RuntimeParams["application_name"] = "trustant-browser"
	return pgx.ConnectConfig(ctx, pc)
}

// pgRun runs one statement in a transaction (read-only unless write) and
// returns its columns, rows and command tag, bounded by the row, cell and
// total-size caps.
func pgRun(ctx context.Context, cfg *opsConfig, sql string, write bool, args ...any) (map[string]any, error) {
	conn, err := pgConnect(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.Background())

	opts := pgx.TxOptions{AccessMode: pgx.ReadOnly}
	if write {
		opts.AccessMode = pgx.ReadWrite
	}
	tx, err := conn.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", strconv.Itoa(browsePGTimeoutMS)); err != nil {
		return nil, err
	}

	start := time.Now()
	queryArgs := append([]any{pgx.QueryExecModeExec}, args...)
	rows, err := tx.Query(ctx, sql, queryArgs...)
	if err != nil {
		return nil, err
	}
	fields := rows.FieldDescriptions()
	columns := make([]map[string]any, len(fields))
	for i, f := range fields {
		typ := strconv.FormatUint(uint64(f.DataTypeOID), 10)
		if t, ok := conn.TypeMap().TypeForOID(f.DataTypeOID); ok {
			typ = t.Name
		}
		columns[i] = map[string]any{"name": f.Name, "type": typ}
	}
	out := [][]any{}
	size := 0
	truncated := false
	for rows.Next() {
		if len(out) >= browsePGRowMax || size >= browsePGReplyMax {
			truncated = true
			break
		}
		raw := rows.RawValues()
		row := make([]any, len(raw))
		for i, v := range raw {
			if v == nil {
				row[i] = nil
				continue
			}
			s := string(v)
			if len(s) > browsePGCellMax {
				s = s[:browsePGCellMax] + "…"
				truncated = true
			}
			size += len(s)
			row[i] = s
		}
		out = append(out, row)
	}
	// A read-only query is cancelled at the cap, otherwise Close drains the
	// rest of the result over the network. A write is never cancelled: that
	// would abort it, so it finishes and the drain is the price.
	cancelled := truncated && !write
	if cancelled {
		_ = conn.PgConn().CancelRequest(ctx)
	}
	rows.Close()
	if err := rows.Err(); err != nil && !cancelled {
		return nil, err
	}
	tag := rows.CommandTag()
	if write {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"columns":       columns,
		"rows":          out,
		"truncated":     truncated,
		"command":       tag.String(),
		"rows_affected": tag.RowsAffected(),
		"elapsed_ms":    time.Since(start).Milliseconds(),
		"read_only":     !write,
	}, nil
}

type pgTableArgs struct {
	Schema string `json:"schema" jsonschema:"schema name"`
	Table  string `json:"table" jsonschema:"table or view name"`
}

type pgRowsArgs struct {
	Schema string `json:"schema" jsonschema:"schema name"`
	Table  string `json:"table" jsonschema:"table or view name"`
	Offset int    `json:"offset,omitempty" jsonschema:"rows to skip"`
	Limit  int    `json:"limit,omitempty" jsonschema:"rows to return, at most 500"`
	Order  string `json:"order,omitempty" jsonschema:"column to sort by"`
	Desc   bool   `json:"desc,omitempty" jsonschema:"sort descending"`
}

type pgQueryArgs struct {
	SQL   string `json:"sql" jsonschema:"one SQL statement"`
	Write bool   `json:"write,omitempty" jsonschema:"commit the statement; without it the statement runs read-only and is rolled back"`
}

func pgIdentOK(name string) error {
	if name == "" || len(name) > 63 || strings.ContainsRune(name, 0) {
		return fmt.Errorf("invalid identifier %q", name)
	}
	return nil
}

func pgSchema(ctx context.Context, cfg *opsConfig, _ mcpNoArgs) (map[string]any, error) {
	res, err := pgRun(ctx, cfg, `
SELECT n.nspname, c.relname,
       CASE c.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'table' WHEN 'v' THEN 'view'
                      WHEN 'm' THEN 'materialized view' WHEN 'f' THEN 'foreign table' END,
       GREATEST(c.reltuples, 0)::bigint
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f')
   AND n.nspname NOT IN ('pg_catalog', 'information_schema')
   AND n.nspname NOT LIKE 'pg_toast%'
   AND n.nspname NOT LIKE 'pg_temp%'
   AND has_schema_privilege(n.oid, 'USAGE')
 ORDER BY 1, 2`, false)
	if err != nil {
		return nil, err
	}
	schemas := map[string][]map[string]any{}
	var order []string
	for _, r := range res["rows"].([][]any) {
		schema, _ := r[0].(string)
		if _, ok := schemas[schema]; !ok {
			order = append(order, schema)
		}
		rows, _ := strconv.ParseInt(fmt.Sprint(r[3]), 10, 64)
		schemas[schema] = append(schemas[schema], map[string]any{"name": r[1], "kind": r[2], "rows": rows})
	}
	list := make([]map[string]any, 0, len(order))
	for _, s := range order {
		list = append(list, map[string]any{"schema": s, "tables": schemas[s]})
	}
	return map[string]any{"schemas": list, "truncated": res["truncated"]}, nil
}

func pgColumns(ctx context.Context, cfg *opsConfig, a pgTableArgs) (map[string]any, error) {
	if err := pgIdentOK(a.Schema); err != nil {
		return nil, err
	}
	if err := pgIdentOK(a.Table); err != nil {
		return nil, err
	}
	res, err := pgRun(ctx, cfg, `
SELECT a.attname, format_type(a.atttypid, a.atttypmod), NOT a.attnotnull,
       pg_get_expr(d.adbin, d.adrelid),
       COALESCE(a.attnum = ANY (i.indkey), false)
  FROM pg_attribute a
  JOIN pg_class c ON c.oid = a.attrelid
  JOIN pg_namespace n ON n.oid = c.relnamespace
  LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
  LEFT JOIN pg_index i ON i.indrelid = c.oid AND i.indisprimary
 WHERE n.nspname = $1 AND c.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped
 ORDER BY a.attnum`, false, a.Schema, a.Table)
	if err != nil {
		return nil, err
	}
	cols := []map[string]any{}
	for _, r := range res["rows"].([][]any) {
		cols = append(cols, map[string]any{"name": r[0], "type": r[1], "nullable": r[2] == "t", "default": r[3], "primary_key": r[4] == "t"})
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("no table %s.%s, or no access to it", a.Schema, a.Table)
	}
	return map[string]any{"schema": a.Schema, "table": a.Table, "columns": cols}, nil
}

func pgRows(ctx context.Context, cfg *opsConfig, a pgRowsArgs) (map[string]any, error) {
	if err := pgIdentOK(a.Schema); err != nil {
		return nil, err
	}
	if err := pgIdentOK(a.Table); err != nil {
		return nil, err
	}
	limit := a.Limit
	if limit <= 0 || limit > browsePGRowMax {
		limit = 100
	}
	offset := a.Offset
	if offset < 0 {
		offset = 0
	}
	sql := "SELECT * FROM " + pgx.Identifier{a.Schema, a.Table}.Sanitize()
	if a.Order != "" {
		if err := pgIdentOK(a.Order); err != nil {
			return nil, err
		}
		sql += " ORDER BY " + pgx.Identifier{a.Order}.Sanitize()
		if a.Desc {
			sql += " DESC"
		}
	}
	sql += fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset)
	res, err := pgRun(ctx, cfg, sql, false)
	if err != nil {
		return nil, err
	}
	res["schema"], res["table"], res["offset"], res["limit"] = a.Schema, a.Table, offset, limit
	return res, nil
}

func pgQuery(ctx context.Context, cfg *opsConfig, a pgQueryArgs) (map[string]any, error) {
	sql := strings.TrimSpace(a.SQL)
	sql = strings.TrimSpace(strings.TrimSuffix(sql, ";"))
	if sql == "" {
		return nil, errors.New("an SQL statement is required")
	}
	res, err := pgRun(ctx, cfg, sql, a.Write)
	if err != nil {
		if !a.Write && strings.Contains(err.Error(), "read-only transaction") {
			return nil, fmt.Errorf("%s — turn on Allow writes to change data", err)
		}
		return nil, err
	}
	return res, nil
}

func registerBrowsePostgresTools() {
	defineBrowseTool("pg_schema", "List the schemas, tables and views of the app's PostgreSQL database with estimated row counts (for the PostgreSQL browser).", pgSchema)
	defineBrowseTool("pg_columns", "Describe the columns of one table of the app's PostgreSQL database.", pgColumns)
	defineBrowseTool("pg_rows", "Read a page of rows of one table of the app's PostgreSQL database (500 rows max).", pgRows)
	defineBrowseTool("pg_query", "Run one SQL statement on the app's PostgreSQL database; read-only and rolled back unless write is set.", pgQuery)
}
