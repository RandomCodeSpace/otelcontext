package storage

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const defaultPurgeBatchSize = 10_000

// batchedDeleteSQL returns a DELETE that removes at most one batch of rows
// from table matching predicate. SQLite orders retention batches by age so an
// empty expired range uses the time index instead of scanning retained rows
// for an id-ordered LIMIT. Other drivers retain their id ordering.
// The statement takes the predicate's arguments followed by the batch size,
// in that order, on every driver.
//
// PostgreSQL and SQLite accept a LIMIT inside the id subquery. MySQL refuses a
// subquery that reads the table being deleted from (error 1093) unless it is
// wrapped in a derived table. SQL Server has no LIMIT and only allows ORDER BY
// in a subquery together with OFFSET/FETCH.
func batchedDeleteSQL(driver, table, predicate string) string {
	switch strings.ToLower(driver) {
	case "sqlite", "":
		order := "id"
		switch table {
		case "traces", "logs", "promql_samples":
			order = "timestamp, id"
		case "promql_series":
			order = "last_timestamp, id"
		case "spans":
			order = "start_time, id"
		}
		return fmt.Sprintf(
			"DELETE FROM %s WHERE id IN (SELECT id FROM %s WHERE %s ORDER BY %s LIMIT ?)",
			table, table, predicate, order,
		)
	case "mysql":
		return fmt.Sprintf(
			"DELETE FROM %s WHERE id IN (SELECT id FROM (SELECT id FROM %s WHERE %s ORDER BY id LIMIT ?) AS purge_batch)",
			table, table, predicate,
		)
	case "mssql", "sqlserver":
		return fmt.Sprintf(
			"DELETE FROM %s WHERE id IN (SELECT id FROM %s WHERE %s ORDER BY id OFFSET 0 ROWS FETCH NEXT ? ROWS ONLY)",
			table, table, predicate,
		)
	default:
		return fmt.Sprintf(
			"DELETE FROM %s WHERE id IN (SELECT id FROM %s WHERE %s ORDER BY id LIMIT ?)",
			table, table, predicate,
		)
	}
}

// Match the trace's tenant-scoped identity with an indexed lookup. A global
// NOT IN materializes every trace ID and treats another tenant's trace as a
// live parent. The age guard preserves spans whose trace is still in flight.
const expiredOrphanSpansPredicate = "start_time < ? AND NOT EXISTS (SELECT 1 FROM traces WHERE traces.tenant_id = spans.tenant_id AND traces.trace_id = spans.trace_id)"

// Qualify spans.tenant_id so it is not ambiguous with traces.tenant_id in the
// NOT EXISTS subquery.
const tenantExpiredOrphanSpansPredicate = "spans.tenant_id = ? AND " + expiredOrphanSpansPredicate

// deleteBatched runs batchedDeleteSQL in bounded chunks until a batch deletes
// fewer than batchSize rows or ctx ends, yielding between chunks so SQLite
// releases its single writer lock.
func (r *Repository) deleteBatched(
	ctx context.Context,
	table, predicate, opName string,
	batchSize int,
	sleep time.Duration,
	predicateArgs ...any,
) (int64, error) {
	if batchSize <= 0 {
		batchSize = defaultPurgeBatchSize
	}
	query := batchedDeleteSQL(r.driver, table, predicate)
	args := make([]any, 0, len(predicateArgs)+1)
	args = append(args, predicateArgs...)
	args = append(args, batchSize)

	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		result := r.db.WithContext(ctx).Exec(query, args...)
		if result.Error != nil {
			// Return ctx.Err() directly when cancellation interrupted the query
			// (for example, SQLite returns "interrupted (9)" instead of context.Canceled).
			if ctxErr := ctx.Err(); ctxErr != nil {
				return total, ctxErr
			}
			return total, fmt.Errorf("%s: %w", opName, result.Error)
		}
		total += result.RowsAffected
		if result.RowsAffected < int64(batchSize) {
			return total, nil
		}
		if err := yield(ctx, sleep); err != nil {
			return total, err
		}
	}
}
