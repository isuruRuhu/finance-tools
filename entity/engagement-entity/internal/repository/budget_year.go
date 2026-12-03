// Copyright (c) 2026 WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied. See the License for the
// specific language governing permissions and limitations
// under the License.

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
)

// A budget year is the calendar year (UTC, as stored) of a trip's start date, and it exists when it has rows in
// budget_line. There is no table of years.

// BudgetYearMaxAhead is how many years past the current UTC year a year may be rolled over to or created for.
const BudgetYearMaxAhead = 2

// budgetYearOf is the budget year holding a date (bound once, as ?): its calendar year, or NULL when that year has
// no lines.
const budgetYearOf = `(SELECT l.budget_year FROM budget_line AS l WHERE l.budget_year = YEAR(DATE(?)) LIMIT 1)`

// calendarYear is the year of a stored date (YYYY-MM-DD...).
func calendarYear(date string) (int, bool) {
	if len(date) < 4 {
		return 0, false
	}
	y, err := strconv.Atoi(date[:4])
	return y, err == nil && y > 0
}

// rollOverYear gives a year with no lines the lines of the latest earlier year that has Active ones: same code,
// names, amount, order and approval switch, and the same owners (Retired lines are not copied). One transaction: a
// year is never seen half copied. The (budget_year, code) unique key makes it safe on several replicas: a caller that
// loses the race inserts nothing and copies no owners, and the winner's rows are there once its transaction commits.
// Never earlier than the earliest year (there is nothing to copy from) and never past the current year plus
// BudgetYearMaxAhead. Call it before the reads of the year (own transaction: rollOverYearIn).
func rollOverYear(ctx context.Context, tx *sql.Tx, year int) error {
	_, err := rollOverYearCopied(ctx, tx, year)
	return err
}

// rollOverYearCopied is rollOverYear that also says whether THIS call copied the lines, so a caller that adds a line
// right after can tell a row the copy just made from one that existed before.
func rollOverYearCopied(ctx context.Context, tx *sql.Tx, year int) (bool, error) {
	if year > budgetNow().UTC().Year()+BudgetYearMaxAhead {
		return false, nil
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_line WHERE budget_year = ?`, year).Scan(&n); err != nil {
		return false, fmt.Errorf("budget year rollover count: %w", err)
	}
	if n > 0 {
		return false, nil
	}
	var from sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(budget_year) FROM budget_line WHERE budget_year < ? AND status = ?`,
		year, "Active").Scan(&from); err != nil {
		return false, fmt.Errorf("budget year rollover source: %w", err)
	}
	if !from.Valid {
		return false, nil
	}
	res, err := tx.ExecContext(ctx, `INSERT IGNORE INTO budget_line (budget_year, code, function_name, sub_function,
			amount_usd, status, sort_order, approval_required)
		SELECT ?, code, function_name, sub_function, amount_usd, status, sort_order, approval_required
		FROM budget_line WHERE budget_year = ? AND status = 'Active'`, year, from.Int64)
	if err != nil {
		return false, fmt.Errorf("budget year rollover lines: %w", err)
	}
	if copied, err := res.RowsAffected(); err != nil || copied == 0 {
		return false, err // lost the race: the winner copied the owners too
	}
	if _, err := tx.ExecContext(ctx, `INSERT IGNORE INTO budget_line_holder (line_id, email)
		SELECT n.id, h.email FROM budget_line AS n
		JOIN budget_line AS o ON o.code = n.code AND o.budget_year = ? AND o.status = 'Active'
		JOIN budget_line_holder AS h ON h.line_id = o.id WHERE n.budget_year = ?`, from.Int64, year); err != nil {
		return false, fmt.Errorf("budget year rollover owners: %w", err)
	}
	return true, nil
}

// rollOverYearIn is rollOverYear in a transaction of its own, for the callers that read the year afterwards.
func rollOverYearIn(ctx context.Context, db *sql.DB, year int) error {
	return WithTx(ctx, db, func(tx *sql.Tx) error { return rollOverYear(ctx, tx, year) })
}

// rollOverFor rolls over the year of the allocation's start date when budgets govern it, before the decision reads
// the year (the decision's own transaction then starts after the copy committed).
func (r *allocationRepo) rollOverFor(ctx context.Context, allocationID string) error {
	if !BudgetsApply() {
		return nil
	}
	pre, ok, err := r.allocationTrip(ctx, allocationID)
	if err != nil || !ok || !allocatedAfterGoLive(pre.addedDate) {
		return err
	}
	if y, ok := calendarYear(pre.startDate); ok {
		return rollOverYearIn(ctx, r.travel, y)
	}
	return nil
}
