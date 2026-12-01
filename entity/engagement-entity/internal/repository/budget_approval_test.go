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

// A line that requires approval but has no owner reads as not requiring it.
func TestBudgetLines_ApprovalWithoutOwnerReadsAsOff(t *testing.T) {
	withBudgetApproval(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	cols := []string{"id", "y", "code", "f", "s", "amt", "st", "so", "ub", "ua", "ap"}
	expectYearWithLines(tm, 2027)
	tm.ExpectQuery(re("l.approval_required")).WillReturnRows(sqlmock.NewRows(cols).
		AddRow(7, 2027, "A", "Sales", "EU", 1.0, "Active", 1, nil, nil, 1).
		AddRow(8, 2027, "B", "Sales", "NA", 1.0, "Active", 2, nil, nil, 1))
	tm.ExpectQuery(re("FROM budget_line_holder")).WillReturnRows(sqlmock.NewRows([]string{"line_id", "email"}).AddRow(8,
		"o@wso2.com"))
	ls, err := r.Lines(context.Background(), 2027, false)
	if err != nil || ls[0].ApprovalRequired || !ls[1].ApprovalRequired {
		t.Fatalf("lines = %+v, err = %v", ls, err)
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
		WillReturnRows(sqlmock.NewRows([]string{"j", "a", "e", "s", "ap"}).AddRow("TRV-1", "A1", "j@wso2.com", "New",
			"Rejected"))
	got, err := m.repo.travelRowsOf(context.Background(), []string{"A1"})
	if err != nil || len(got["A1"]) != 1 || got["A1"][0].ApprovalStatus == nil || *got["A1"][0].ApprovalStatus != "Rejected" {
		t.Fatalf("rows = %+v, err = %v", got, err)
	}
}
