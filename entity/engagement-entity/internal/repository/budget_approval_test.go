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
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

func withBudgetApproval(t *testing.T, present bool) {
	t.Helper()
	was := HasBudgetApproval()
	SetBudgetApproval(present)
	t.Cleanup(func() { SetBudgetApproval(was) })
}

// A different line starts a new approval: Pending when the line needs it and
// has an owner, the decision fields are cleared.
func TestBudgetSetTripLine_DifferentLineResetsApproval(t *testing.T) {
	withBudgetApproval(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	year, line := 2027, 8
	tm.ExpectBegin()
	tm.ExpectQuery(re("FROM travel_budget WHERE job_number = ? FOR UPDATE")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	tm.ExpectQuery(re("SELECT budget_line_id FROM travel_budget WHERE job_number = ?")).WillReturnRows(sqlmock.NewRows([]string{"l"}).AddRow(7))
	tm.ExpectExec(re("approval_status = (SELECT IF(l.approval_required = 1,")).
		WithArgs(2027, 8, "USER", "a@example.com", 8, "TRV-1").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if err := r.SetTripLine(context.Background(), "TRV-1", &year, &line, "a@example.com"); err != nil {
		t.Fatal(err)
	}
}

// The same line keeps the approval it has.
func TestBudgetSetTripLine_SameLineKeepsApproval(t *testing.T) {
	withBudgetApproval(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	year, line := 2027, 7
	tm.ExpectBegin()
	tm.ExpectQuery(re("FOR UPDATE")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	tm.ExpectQuery(re("SELECT budget_line_id FROM travel_budget")).WillReturnRows(sqlmock.NewRows([]string{"l"}).AddRow(7))
	tm.ExpectExec(re("UPDATE travel_budget SET budget_year = ?, budget_line_id = ?, chosen_by = ?, updated_by = ?, updated_at = NOW() WHERE job_number = ?")).
		WithArgs(2027, 7, "USER", "a@example.com", "TRV-1").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if err := r.SetTripLine(context.Background(), "TRV-1", &year, &line, "a@example.com"); err != nil {
		t.Fatal(err)
	}
}

// A decision applies once: the UPDATE only matches a Pending trip on that line.
func TestBudgetDecideApproval_OnlyWhilePendingOnTheLine(t *testing.T) {
	withBudgetApproval(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	reason := "Over budget"
	in := domain.BudgetApprovalRequest{Decision: "Rejected", BudgetLineID: 7, Reason: &reason, DecidedBy: "o@example.com"}
	for name, affected := range map[string]int64{"decided": 1, "already decided": 0} {
		tm.ExpectBegin()
		tm.ExpectExec(re("WHERE job_number = ? AND approval_status = ? AND budget_line_id = ?")).
			WithArgs("Rejected", "Over budget", "o@example.com", "o@example.com", "TRV-1", "Pending", 7).
			WillReturnResult(sqlmock.NewResult(0, affected))
		tm.ExpectCommit()
		done, err := r.DecideApproval(context.Background(), "TRV-1", 7, in)
		if err != nil || done != (affected == 1) {
			t.Fatalf("%s: done = %v, err = %v", name, done, err)
		}
	}
}

func TestBudgetApprovals_PendingAndDecidedLists(t *testing.T) {
	withBudgetApproval(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectQuery(re("SELECT COUNT(*)")).WithArgs("Pending", 7, 8).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	tm.ExpectQuery(`tb\.approval_status = \? AND tb\.budget_line_id IN \(\?, \?\)[\s\S]*ORDER BY t\.start_date`).
		WithArgs("Pending", 7, 8, 50, 0).WillReturnRows(sqlmock.NewRows(budgetTripTestCols).
		AddRow("TRV-1", "a@wso2.com", "Germany", "2027-01-18", "2027-01-22", "New", "1234", "Pre-Sale", "Acme",
			2027, 7, nil, nil, "USER", "2027-01-18", true, "mgr@wso2.com", "Pending", nil, nil, nil))
	items, total, err := r.Approvals(context.Background(), domain.BudgetApprovalFilter{LineIDs: []int{7, 8}, Limit: 50})
	if err != nil || total != 1 || len(items) != 1 || *items[0].ApprovalStatus != "Pending" || *items[0].AddedBy != "mgr@wso2.com" {
		t.Fatalf("items = %+v, total = %d, err = %v", items, total, err)
	}
	// Decided: Approved and Rejected of the last 90 days, newest first.
	tm.ExpectQuery(re("SELECT COUNT(*)")).WithArgs("Approved", "Rejected", 90).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	tm.ExpectQuery(`approval_decided_at DESC`).WithArgs("Approved", "Rejected", 90, 50, 0).WillReturnRows(sqlmock.NewRows(budgetTripTestCols))
	if _, total, err := r.Approvals(context.Background(), domain.BudgetApprovalFilter{Decided: true, Limit: 50}); err != nil || total != 0 {
		t.Fatalf("decided: total = %d, err = %v", total, err)
	}
	// An owner with no lines gets nothing and no SQL runs.
	if items, total, err := r.Approvals(context.Background(), domain.BudgetApprovalFilter{LineIDs: []int{}, Limit: 50}); err != nil || total != 0 || len(items) != 0 {
		t.Fatalf("no lines: %+v %d %v", items, total, err)
	}
}

// A line that requires approval but has no owner reads as not requiring it.
func TestBudgetLines_ApprovalWithoutOwnerReadsAsOff(t *testing.T) {
	withBudgetApproval(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	cols := []string{"id", "y", "code", "f", "s", "amt", "st", "so", "ub", "ua", "ap"}
	tm.ExpectQuery(re("l.approval_required")).WillReturnRows(sqlmock.NewRows(cols).
		AddRow(7, 2027, "A", "Sales", "EU", 1.0, "Active", 1, nil, nil, 1).
		AddRow(8, 2027, "B", "Sales", "NA", 1.0, "Active", 2, nil, nil, 1))
	tm.ExpectQuery(re("FROM budget_line_holder")).WillReturnRows(sqlmock.NewRows([]string{"line_id", "email"}).AddRow(8, "o@wso2.com"))
	ls, err := r.Lines(context.Background(), 2027, false)
	if err != nil || ls[0].ApprovalRequired || !ls[1].ApprovalRequired {
		t.Fatalf("lines = %+v, err = %v", ls, err)
	}
}

// Without the v1.2.2 columns nothing needs approval and the calls answer 503.
func TestBudgetApproval_WithoutColumns(t *testing.T) {
	withBudgetApproval(t, false)
	r, _, _ := newBudgetRepo(t, false)
	if _, _, err := r.Approvals(context.Background(), domain.BudgetApprovalFilter{Limit: 5}); err != ErrBudgetNoApproval {
		t.Fatalf("Approvals err = %v", err)
	}
	if _, err := r.DecideApproval(context.Background(), "TRV-1", 7, domain.BudgetApprovalRequest{}); err != ErrBudgetNoApproval {
		t.Fatalf("DecideApproval err = %v", err)
	}
}

func TestBudgetNeedsLine_Filters(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	f := domain.BudgetNeedsLineFilter{AllocationType: "Pre-Sale", EngagementID: "E1", Month: "2027-03", Search: "jane"}
	tm.ExpectQuery(re("SELECT COUNT(*)")).WithArgs(2027, "Pre-Sale", "E1", "2027-03", "%jane%", "%jane%", "%jane%").
		WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	tm.ExpectQuery(`t\.engagement_type = \? AND t\.engagement_id = \? AND DATE_FORMAT\(t\.start_date, '%Y-%m'\) = \? AND \(t\.job_number LIKE`).
		WithArgs(2027, "Pre-Sale", "E1", "2027-03", "%jane%", "%jane%", "%jane%", 50, 0).WillReturnRows(sqlmock.NewRows(budgetTripTestCols))
	if _, total, err := r.NeedsLine(context.Background(), 2027, 50, 0, f); err != nil || total != 0 {
		t.Fatalf("total = %d, err = %v", total, err)
	}
}

// The Budget filter of the Travel Requests and Allocations lists.
func TestBudgetStatesWhere(t *testing.T) {
	withBudgetTables(t, true)
	withBudgetApproval(t, true)
	if got := BudgetStatesWhere([]string{"bogus"}); got != "" {
		t.Errorf("unknown state = %q", got)
	}
	got := BudgetStatesWhere([]string{"notSet", "pending", "approved", "rejected", "noApproval"})
	for _, want := range []string{"NOT EXISTS (SELECT 1 FROM travel_budget AS b WHERE b.job_number = t.job_number AND b.budget_line_id IS NOT NULL)",
		"b.approval_status = 'Pending'", "b.approval_status = 'Approved'", "b.approval_status = 'Rejected'", "b.approval_status IS NULL"} {
		if !strings.Contains(got, want) {
			t.Errorf("condition lacks %q: %s", want, got)
		}
	}
	// Without the approval columns nothing is pending, and a line set means no approval needed.
	withBudgetApproval(t, false)
	if got := BudgetStatesWhere([]string{"pending"}); got != "(1 = 0)" {
		t.Errorf("pending without columns = %q", got)
	}
	if got := BudgetStatesWhere([]string{"noApproval"}); strings.Contains(got, "approval_status") {
		t.Errorf("noApproval without columns = %q", got)
	}
}

func TestTravelWhere_BudgetFilter(t *testing.T) {
	withBudgetTables(t, true)
	withBudgetApproval(t, true)
	w, args := travelWhere(domain.TravelRequestSearch{BudgetStates: []string{"pending"}}, true)
	if !strings.Contains(w, "b.approval_status = 'Pending'") || len(args) != 0 {
		t.Errorf("where = %s args = %v", w, args)
	}
	if w, _ := travelWhere(domain.TravelRequestSearch{}, true); strings.Contains(w, "travel_budget") {
		t.Errorf("no filter, budget SQL: %s", w)
	}
}

func TestAllocationSearch_BudgetFilterCutsTheListToTheTripsAllocations(t *testing.T) {
	withBudgetTables(t, true)
	withBudgetApproval(t, true)
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("SELECT DISTINCT t.allocation_id FROM travel AS t")).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("A1").AddRow("A2"))
	m.alloc.ExpectQuery(re("SELECT COUNT(*)")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	req := domain.AllocationSearchRequest{EngagementTypeIDs: []int{2}, BudgetStates: []string{"pending"}, Limit: 10}
	if _, total, err := m.repo.Search(context.Background(), req); err != nil || total != 0 {
		t.Fatalf("total = %d, err = %v", total, err)
	}
	// No trip matches: an empty list, and the allocation query never runs.
	m.travel.ExpectQuery(re("SELECT DISTINCT t.allocation_id")).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if items, total, err := m.repo.Search(context.Background(), req); err != nil || total != 0 || len(items) != 0 {
		t.Fatalf("empty: %v %d %v", items, total, err)
	}
	m.verify(t)
}

// The allocation list carries each trip's budget approval once the columns exist.
func TestAllocationTravelRows_CarryTheBudgetApproval(t *testing.T) {
	withBudgetApproval(t, true)
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("LEFT JOIN travel_budget AS b ON b.job_number = t.job_number")).
		WillReturnRows(sqlmock.NewRows([]string{"j", "a", "e", "s", "ap"}).AddRow("TRV-1", "A1", "j@wso2.com", "New", "Rejected"))
	got, err := m.repo.travelRowsOf(context.Background(), []string{"A1"})
	if err != nil || len(got["A1"]) != 1 || got["A1"][0].ApprovalStatus == nil || *got["A1"][0].ApprovalStatus != "Rejected" {
		t.Fatalf("rows = %+v, err = %v", got, err)
	}
}
