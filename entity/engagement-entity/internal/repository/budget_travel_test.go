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
	"errors"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

func TestTravelRequestUpdate_ACancelledBudgetedTripCannotLeaveCancelled(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true) // go-live 2026-01-01
	db, tm := mockDB(t)
	r := &travelRequestRepo{db: db}
	inProgress := "In Progress"
	guard := "FROM travel AS t JOIN allocation_budget AS ab ON ab.allocation_id = t.allocation_id WHERE t.job_number = ? AND t.status = ? AND ab.created_at >= ?"
	// Approved, cancelled, the row restarted (its job number cleared, so nothing names the trip any
	// more) or merely Withdrawn: the guard keys on the allocation's row, whatever its status, and the
	// revival is refused.
	for _, job := range []string{"TRV-1", "TRV-1-withdrawn"} {
		tm.ExpectBegin()
		tm.ExpectQuery(re(guard)).WithArgs(job, "Cancelled",
			"2026-01-01 00:00:00").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
		tm.ExpectRollback()
		if _, err := r.Update(ctx(), job,
			domain.UpdateTravelRequestInput{Status: &inProgress, UpdatedBy: "x@example.com"}); !isConflictErr(err) {
			t.Fatalf("%s: err = %v, want a conflict", job, err)
		}
	}
	// A pre-feature cancelled trip (no row created at or after go-live) reopens as today.
	tm.ExpectBegin()
	tm.ExpectQuery(re(guard)).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	tm.ExpectExec(re("UPDATE travel SET")).WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if ok, err := r.Update(ctx(), "TRV-2",
		domain.UpdateTravelRequestInput{Status: &inProgress, UpdatedBy: "x@example.com"}); err != nil || !ok {
		t.Fatalf("ok = %v err = %v", ok, err)
	}
}

func TestTravelRequestCancel_ClosesTheApprovedBudgetRow(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	db, tm := mockDB(t)
	r := &travelRequestRepo{db: db}
	cancelled := "Cancelled"
	tm.ExpectBegin()
	tm.ExpectExec(re("UPDATE travel SET last_updated_by = ?, last_updated_date = NOW(), status = ? WHERE job_number = ?")).
		WithArgs("fin@example.com", "Cancelled", "TRV-2027-02-0001").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW() WHERE job_number = ? AND status = ?")).
		WithArgs("Withdrawn", "fin@example.com", "TRV-2027-02-0001", "Approved").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if ok, err := r.Update(ctx(), "TRV-2027-02-0001",
		domain.UpdateTravelRequestInput{Status: &cancelled, UpdatedBy: "fin@example.com"}); err != nil || !ok {
		t.Fatalf("ok = %v, err = %v", ok, err)
	}
}

func TestBudgetLedger_AwaitingTruncationIsReported(t *testing.T) {
	withAllocationBudget(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectQuery(re("FROM travel AS t")).WillReturnRows(sqlmock.NewRows([]string{"j", "l", "s", "c", "sd", "ed", "rd"}))
	rows := sqlmock.NewRows([]string{"a", "l", "c", "sd", "s"})
	for i := 0; i <= budgetLedgerTripMax; i++ {
		rows.AddRow("A", 7, "Germany", "2027-02-01", "Pending")
	}
	tm.ExpectQuery(re("FROM allocation_budget WHERE status IN (?, ?) AND start_date BETWEEN ? AND ?")).WillReturnRows(rows)
	tm.ExpectQuery(re("FROM invoice AS i")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	tm.ExpectQuery(re("FROM perdiem_payment AS pp")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	l, err := r.Ledger(ctx(), domain.BudgetLedgerFilter{From: "2027-01-01", To: "2027-12-31"})
	if err != nil || !l.AwaitingTruncated || len(l.Awaiting) != budgetLedgerTripMax {
		t.Fatalf("truncated = %v, len = %d, err = %v", l.AwaitingTruncated, len(l.Awaiting), err)
	}
}

func TestTravelRequestCancel_BudgetsOffAFailedBudgetCloseKeepsTheCancellation(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, false)
	db, tm := mockDB(t)
	r := &travelRequestRepo{db: db}
	cancelled := "Cancelled"
	tm.ExpectBegin()
	tm.ExpectExec(re("UPDATE travel SET last_updated_by = ?, last_updated_date = NOW(), status = ? WHERE job_number = ?")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	// The budget row is closed after the cancellation committed, so its failure cannot undo it.
	tm.ExpectBegin()
	tm.ExpectExec(re("UPDATE allocation_budget SET status = ?")).WillReturnError(errors.New("deadlock"))
	tm.ExpectRollback()
	if ok, err := r.Update(ctx(), "TRV-2027-02-0001",
		domain.UpdateTravelRequestInput{Status: &cancelled, UpdatedBy: "fin@example.com"}); err != nil || !ok {
		t.Fatalf("ok = %v, err = %v", ok, err)
	}
}
