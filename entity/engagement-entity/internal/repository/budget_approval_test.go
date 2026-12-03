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

// A line that requires approval but has no owner is reported as stored: ensure holds its trips for a super
// admin, so the list must not show "no approval".
func TestBudgetLines_ApprovalWithoutOwnerIsReportedAsStored(t *testing.T) {
	r, tm, _ := newBudgetRepo(t, false)
	cols := []string{"id", "y", "code", "f", "s", "amt", "st", "so", "ub", "ua", "ap"}
	tm.ExpectQuery(re("l.approval_required")).WillReturnRows(sqlmock.NewRows(cols).
		AddRow(7, 2027, "A", "Sales", "EU", 1.0, "Active", 1, nil, nil, 1).
		AddRow(8, 2027, "B", "Sales", "NA", 1.0, "Active", 2, nil, nil, 1))
	tm.ExpectQuery(re("FROM budget_line_holder")).WillReturnRows(sqlmock.NewRows([]string{"line_id", "email"}).AddRow(8,
		"o@wso2.com"))
	ls, err := r.Lines(context.Background(), 2027, false)
	if err != nil || !ls[0].ApprovalRequired || len(ls[0].HolderEmails) != 0 || !ls[1].ApprovalRequired {
		t.Fatalf("lines = %+v, err = %v", ls, err)
	}
}

// The Budget filter of the Travel Requests and Allocations lists: a trip exists only once its budget is decided, so
// the one trip state is notSet; the waiting states are the allocation's.
func TestBudgetStatesWhere(t *testing.T) {
	withBudgetTables(t, true)
	for _, states := range [][]string{{"bogus"}, {"pending", "rejected"}, {"approved", "noApproval"}} {
		if got := BudgetStatesWhere(states); got != "" {
			t.Errorf("%v = %q, want no trip condition", states, got)
		}
	}
	got := BudgetStatesWhere([]string{"pending", "notSet"})
	if !strings.Contains(got, "NOT EXISTS (SELECT 1 FROM travel_budget AS b WHERE b.job_number = t.job_number AND b.budget_line_id IS NOT NULL)") ||
		strings.Contains(got, "approval_status") {
		t.Errorf("notSet = %s", got)
	}
}

func TestTravelWhere_BudgetFilter(t *testing.T) {
	withBudgetTables(t, true)
	w, args := travelWhere(domain.TravelRequestSearch{BudgetStates: []string{"notSet"}}, true)
	if !strings.Contains(w, "NOT EXISTS (SELECT 1 FROM travel_budget AS b") || len(args) != 0 {
		t.Errorf("where = %s args = %v", w, args)
	}
	if w, _ := travelWhere(domain.TravelRequestSearch{}, true); strings.Contains(w, "travel_budget") {
		t.Errorf("no filter, budget SQL: %s", w)
	}
	// A pending or rejected budget has no trip yet, so those states match no trip.
	if w, _ := travelWhere(domain.TravelRequestSearch{BudgetStates: []string{"pending", "rejected"}}, true); !strings.Contains(w, "(1 = 0)") {
		t.Errorf("pending only: %s", w)
	}
}

// A Budget filter without notSet reads only the budget rows, never the trips.
func TestAllocationBudgetFilter_PendingReadsOnlyTheBudgetRows(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE status IN (?, ?)")).
		WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow("A1"))
	if ids, err := m.repo.budgetFilterIDs(ctx(), BudgetStatesWhere([]string{"pending"}), []string{"pending"}); err != nil ||
		len(ids) != 1 || ids[0] != "A1" {
		t.Fatalf("ids = %v err = %v", ids, err)
	}
	m.verify(t)
}

func TestAllocationSearch_BudgetFilterCutsTheListToTheTripsAllocations(t *testing.T) {
	withBudgetTables(t, true)
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("SELECT DISTINCT t.allocation_id FROM travel AS t")).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("A1").AddRow("A2"))
	m.alloc.ExpectQuery(re("SELECT COUNT(*)")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	req := domain.AllocationSearchRequest{EngagementTypeIDs: []int{2}, BudgetStates: []string{"notSet"}, Limit: 10}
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
