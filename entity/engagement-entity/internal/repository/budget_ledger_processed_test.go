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
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

// Spent counts processed costs only, and Cancelled and On Hold trips count nothing.
func TestBudgetLedger_CountsProcessedCostsOfLiveTripsOnly(t *testing.T) {
	withBudgetTables(t, true)
	withBudgetApproval(t, false)
	r, tm, em := newBudgetRepo(t, true)
	const live = `COALESCE(t.status, '') NOT IN ('Cancelled', 'On Hold')`
	tm.ExpectQuery(re(live)).WillReturnRows(sqlmock.NewRows([]string{"j", "l", "s", "c", "sd", "ed", "rd", "ap"}).
		AddRow("TRV-1", 7, "New", "Germany", "2027-01-18", "2027-01-22", "2027-01-18", "Approved"))
	tm.ExpectQuery(re(live + ` AND COALESCE(i.status, '') = 'Complete'`)).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}).AddRow("TRV-1", "USD", 10.0))
	tm.ExpectQuery(re(live + ` AND COALESCE(pp.ns_status, '') = 'Complete'`)).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}).AddRow("TRV-1", "USD", 5.0))
	em.ExpectQuery(re(`WHERE TRIM(c.travel_job_number) IN (?) AND COALESCE(c.status, '') = 'submitted'`)).
		WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a", "cc", "cca"}).AddRow("TRV-1", "USD", 40.0, "", nil))
	em.ExpectQuery(re(`WHERE TRIM(c.travel_job_number) IN (?) AND COALESCE(c.status, '') = '3'`)).
		WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a", "cc", "cca"}).AddRow("TRV-1", "USD", 2.0, "", 0.0))
	l, err := r.Ledger(context.Background(), domain.BudgetLedgerFilter{From: "2027-01-01", To: "2027-12-31"})
	if err != nil || len(l.Costs) != 4 || l.Trips[0].ApprovalStatus == nil || *l.Trips[0].ApprovalStatus != "Approved" {
		t.Fatalf("ledger = %+v, err = %v", l, err)
	}
}

// The travel spend with no job number counts processed card and claim rows only.
func TestBudgetLedger_UnassignedSpendIsProcessedToo(t *testing.T) {
	withBudgetTables(t, true)
	withBudgetApproval(t, false)
	r, tm, em := newBudgetRepo(t, true)
	tm.ExpectQuery(re("FROM travel AS t")).WillReturnRows(sqlmock.NewRows([]string{"j", "l", "s", "c", "sd", "ed", "rd", "ap"}))
	tm.ExpectQuery(re("FROM invoice AS i")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	tm.ExpectQuery(re("FROM perdiem_payment AS pp")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	em.ExpectQuery(re(`AND COALESCE(c.status, '') = 'submitted' AND (c.travel_job_number IS NULL`)).
		WillReturnRows(sqlmock.NewRows([]string{"m", "c", "a", "cc", "cca"}))
	em.ExpectQuery(re(`AND COALESCE(c.status, '') = '3' AND (c.travel_job_number IS NULL`)).
		WillReturnRows(sqlmock.NewRows([]string{"m", "c", "a", "cc", "cca"}))
	if _, err := r.Ledger(context.Background(), domain.BudgetLedgerFilter{From: "2027-01-01", To: "2027-12-31", Unassigned: true}); err != nil {
		t.Fatal(err)
	}
}

// Allocations waiting for an owner or leadership, and pre-existing Pending
// trips, are reported separately from the trips.
func TestBudgetLedger_AwaitingApprovalIsSeparate(t *testing.T) {
	withAllocationBudget(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectQuery(re("FROM travel AS t")).WillReturnRows(sqlmock.NewRows([]string{"j", "l", "s", "c", "sd", "ed", "rd", "ap"}))
	tm.ExpectQuery(re("FROM allocation_budget WHERE status IN (?, ?) AND start_date BETWEEN ? AND ?")).
		WithArgs("Pending", "PendingLeadership", "2027-01-01", "2027-12-31", budgetLedgerTripMax+1).
		WillReturnRows(sqlmock.NewRows([]string{"a", "l", "c", "sd", "s"}).
			AddRow("A1", 7, "Germany", "2027-02-01", "Pending").AddRow("A2", 7, nil, "2027-03-01", "PendingLeadership"))
	tm.ExpectQuery(re("WHERE tb.approval_status = ? AND DATE(t.start_date) BETWEEN ? AND ?")).
		WillReturnRows(sqlmock.NewRows([]string{"j", "a", "l", "c", "sd"}).AddRow("TRV-9", "A9", 8, "India", "2027-04-01"))
	tm.ExpectQuery(re("FROM invoice AS i")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	tm.ExpectQuery(re("FROM perdiem_payment AS pp")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	l, err := r.Ledger(context.Background(), domain.BudgetLedgerFilter{From: "2027-01-01", To: "2027-12-31"})
	if err != nil || len(l.Awaiting) != 3 || l.Awaiting[0].AllocationID != "A1" || l.Awaiting[1].Status != "PendingLeadership" ||
		l.Awaiting[2].JobNumber == nil || len(l.Trips) != 0 {
		t.Fatalf("awaiting = %+v, err = %v", l.Awaiting, err)
	}
}

// Leaving Confirmed cancels the trip and withdraws the open budget decision.
func TestAllocationUpdate_LeavingConfirmedWithdrawsTheBudgetRow(t *testing.T) {
	withAllocationBudget(t, true)
	m := newAllocationMocks(t)
	// The same sequence as the cancel path, then the withdrawal in its own travel transaction.
	m.travel.ExpectBegin()
	m.travel.ExpectExec(re("UPDATE travel SET status = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
	m.travel.ExpectBegin()
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW() WHERE allocation_id = ? AND status IN (")).
		WithArgs("Withdrawn", "mgr@example.com", "A0000000001", "NoLine", "Pending", "PendingLeadership", "Approved").
		WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
	cancelled, err := m.repo.cancelTravel(context.Background(), "jane@example.com", "A0000000001", "mgr@example.com")
	if err != nil || !cancelled {
		t.Fatal(cancelled, err)
	}
	if err := m.repo.withdrawAllocationBudget(context.Background(), "A0000000001", "mgr@example.com"); err != nil {
		t.Fatal(err)
	}
}
