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
	"sync"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func inYear(t *testing.T, now int) {
	t.Helper()
	was := budgetNow
	budgetNow = func() time.Time { return time.Date(now, 6, 1, 0, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { budgetNow = was })
}

func expectCount(tm sqlmock.Sqlmock, year, n int) {
	tm.ExpectQuery(re("SELECT COUNT(*) FROM budget_line WHERE budget_year = ?")).WithArgs(year).
		WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(n))
}

func expectSource(tm sqlmock.Sqlmock, year int, from any) {
	tm.ExpectQuery(re("SELECT MAX(budget_year) FROM budget_line WHERE budget_year < ? AND status = ?")).WithArgs(year, "Active").
		WillReturnRows(sqlmock.NewRows([]string{"y"}).AddRow(from))
}

// A year with no lines gets the Active lines of the latest earlier year (Retired ones are not copied) and their
// owners, in one transaction.
func TestRollOverYear_CopiesTheActiveLinesAndTheirOwners(t *testing.T) {
	withBudgetApproval(t, true)
	inYear(t, 2026)
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectBegin()
	expectCount(tm, 2027, 0)
	expectSource(tm, 2027, 2026)
	tm.ExpectExec(re("INSERT IGNORE INTO budget_line (budget_year, code, function_name, sub_function, amount_usd, status, sort_order, approval_required) SELECT ?, code, function_name, sub_function, amount_usd, status, sort_order, approval_required FROM budget_line WHERE budget_year = ? AND status = 'Active'")).
		WithArgs(2027, int64(2026)).WillReturnResult(sqlmock.NewResult(0, 4))
	tm.ExpectExec(re("INSERT IGNORE INTO budget_line_holder (line_id, email) SELECT n.id, h.email FROM budget_line AS n JOIN budget_line AS o ON o.code = n.code AND o.budget_year = ? AND o.status = 'Active'")).
		WithArgs(int64(2026), 2027).WillReturnResult(sqlmock.NewResult(0, 5))
	tm.ExpectCommit()
	if err := rollOverYearIn(context.Background(), r.travel, 2027); err != nil {
		t.Fatal(err)
	}
	if err := tm.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// A year that already has lines is left alone, and so is a year with nothing earlier to copy from.
func TestRollOverYear_LeavesAYearWithLinesAndTheEarliestYearAlone(t *testing.T) {
	inYear(t, 2026)
	r, tm, _ := newBudgetRepo(t, false)
	expectYearWithLines(tm, 2027)
	tm.ExpectBegin()
	expectCount(tm, 2026, 0)
	expectSource(tm, 2026, nil)
	tm.ExpectCommit()
	for _, y := range []int{2027, 2026} {
		if err := rollOverYearIn(context.Background(), r.travel, y); err != nil {
			t.Fatal(err)
		}
	}
	if err := tm.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Never further ahead than the current UTC year plus 2: nothing is even read for a mistyped year.
func TestRollOverYear_NeverGoesMoreThanTwoYearsAhead(t *testing.T) {
	inYear(t, 2026)
	r, tm, _ := newBudgetRepo(t, false)
	for _, y := range []int{2029, 2099} {
		tm.ExpectBegin()
		tm.ExpectCommit()
		if err := rollOverYearIn(context.Background(), r.travel, y); err != nil {
			t.Fatal(err)
		}
	}
	expectYearWithLines(tm, 2028) // the last allowed year is still looked at
	if err := rollOverYearIn(context.Background(), r.travel, 2028); err != nil {
		t.Fatal(err)
	}
	if err := tm.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// Two replicas at once: the (budget_year, code) key lets one insert the lines; the other inserts nothing and so
// copies no owners, and its caller reads the winner's rows. Owners are copied exactly once.
func TestRollOverYear_TwoCallersCopyTheOwnersOnce(t *testing.T) {
	inYear(t, 2026)
	r, tm, _ := newBudgetRepo(t, false)
	tm.MatchExpectationsInOrder(false)
	for i := 0; i < 2; i++ {
		tm.ExpectBegin()
		expectCount(tm, 2027, 0)
		expectSource(tm, 2027, 2026)
		tm.ExpectCommit()
	}
	tm.ExpectExec(re("INSERT IGNORE INTO budget_line (")).WillReturnResult(sqlmock.NewResult(0, 4))        // the winner
	tm.ExpectExec(re("INSERT IGNORE INTO budget_line (")).WillReturnResult(sqlmock.NewResult(0, 0))        // the loser
	tm.ExpectExec(re("INSERT IGNORE INTO budget_line_holder (")).WillReturnResult(sqlmock.NewResult(0, 5)) // once
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = rollOverYearIn(context.Background(), r.travel, 2027)
		}()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("errs = %v", errs)
	}
	if err := tm.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// The years list is the years that have lines, nothing more: no year is made up for a casual look.
func TestBudgetYears_AreTheYearsWithLines(t *testing.T) {
	inYear(t, 2026)
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectQuery(re("SELECT DISTINCT budget_year FROM budget_line ORDER BY budget_year")).
		WillReturnRows(sqlmock.NewRows([]string{"y"}).AddRow(2027))
	got, err := r.Years(context.Background())
	if err != nil || len(got) != 1 || got[0].Year != 2027 || got[0].StartDate != "2027-01-01" ||
		got[0].EndDate != "2027-12-31" || !got[0].IsActive {
		t.Fatalf("years = %+v err = %v", got, err)
	}
	tm.ExpectQuery(re("SELECT DISTINCT budget_year FROM budget_line")).WillReturnRows(sqlmock.NewRows([]string{"y"}))
	if got, err = r.Years(context.Background()); err != nil || len(got) != 0 {
		t.Fatalf("no lines at all: %+v %v", got, err)
	}
}

// Reading the lines of a year writes nothing: a year is only created when asked for (EnsureYear).
func TestBudgetLines_APlainReadNeverRollsAYearOver(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectQuery(re("WHERE 1 = 1 AND l.budget_year = ?")).WillReturnRows(sqlmock.NewRows(
		[]string{"id", "y", "code", "f", "s", "amt", "st", "so", "ub", "ua", "ap"}))
	if lines, err := r.Lines(context.Background(), 2028, false); err != nil || len(lines) != 0 {
		t.Fatalf("lines = %+v err = %v", lines, err)
	}
	if err := tm.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// EnsureYear is the explicit, bounded copy.
func TestBudgetEnsureYear_RollsOverOnRequest(t *testing.T) {
	inYear(t, 2026)
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectBegin()
	expectCount(tm, 2028, 0)
	expectSource(tm, 2028, 2027)
	tm.ExpectExec(re("INSERT IGNORE INTO budget_line (")).WillReturnResult(sqlmock.NewResult(0, 2))
	tm.ExpectExec(re("INSERT IGNORE INTO budget_line_holder (")).WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if err := r.EnsureYear(context.Background(), 2028); err != nil {
		t.Fatal(err)
	}
	if err := tm.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
