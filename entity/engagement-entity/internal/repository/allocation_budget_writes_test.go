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
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

func TestBulk_WithoutBudgetsTheTripIsInsertedAsBefore(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, false)
	m := newAllocationMocks(t)
	bulkCommitted(m, false)
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	m.travel.ExpectBegin()
	m.travel.ExpectExec(re("INSERT INTO travel (")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("SELECT job_number")).WillReturnRows(sqlmock.NewRows([]string{"j"}).AddRow("TRV-2027-02-0001"))
	m.travel.ExpectCommit()
	m.alloc.ExpectCommit()
	// Nothing after the commit: the non-budget path is the upstream one.
	req := budgetBulkRequest()
	resp, err := m.repo.Bulk(ctx(), req)
	if err != nil || resp.TravelJobNumber == nil || *resp.TravelJobNumber != "TRV-2027-02-0001" || resp.Budget != nil {
		t.Fatalf("resp = %+v err = %v", resp, err)
	}
	m.verify(t)
}

func TestBulk_ABudgetedAllocationCommitsBeforeItsTripIsDecided(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	for name, c := range map[string]struct {
		rule, approval bool
		wantStatus     string
		wantJob        bool
	}{"approval line": {true, true, "Pending", false}, "no approval line": {true, false, "Approved",
		true}, "no line": {false, false, "NoLine", false}} {
		m := newAllocationMocks(t)
		bulkCommitted(m, true)
		m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
		expectYearHasLines(m)
		expectBudgetYear(m, 2027)
		m.alloc.ExpectCommit()
		expectEnsure(m, ensureCase{Flag: true, Year: true, Rule: c.rule, Approval: c.approval, FPMatch: true})
		resp, err := m.repo.Bulk(ctx(), budgetBulkRequest())
		if err != nil || resp.Budget == nil || resp.Budget.Record.Status != c.wantStatus || (resp.TravelJobNumber != nil) != c.wantJob {
			t.Errorf("%s: resp = %+v err = %v", name, resp, err)
		}
		m.verify(t)
	}
}

func TestBulk_AFailureAfterTheCommitDoesNotFailTheAllocation(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	bulkCommitted(m, true)
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	expectYearHasLines(m)
	expectBudgetYear(m, 2027)
	m.alloc.ExpectCommit()
	m.alloc.ExpectQuery(re("WHERE a.id = ?")).WillReturnError(errors.New("database unavailable")) // ensure's pre-read
	resp, err := m.repo.Bulk(ctx(), budgetBulkRequest())
	// Saved, without trip; the budget step is "Preparing" until the reconciliation has decided it.
	if err != nil || resp.FirstAllocationID == nil || resp.Budget == nil || resp.Budget.Record.Status != "Preparing" || resp.TravelJobNumber != nil {
		t.Fatalf("resp = %+v err = %v", resp, err)
	}
}

func TestBulk_AnExistingRowIsBudgetedWhateverTheFlag(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, false)
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	if ok, err := m.repo.budgetedPath(ctx(), "A1", "2027-02-01", nil); err != nil || !ok {
		t.Fatalf("ok = %v err = %v", ok, err)
	}
}

func TestBulk_WithoutTheTablesNothingChanges(t *testing.T) {
	withAllocationBudget(t, false)
	if ok, err := newAllocationMocks(t).repo.budgetedPath(ctx(), "A1", "2027-02-01", nil); err != nil || ok {
		t.Fatalf("ok = %v err = %v", ok, err)
	}
}

// --- decisions ---

func TestAllocationBudgetList_FiltersStatusLineAndType(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget WHERE 1 = 1 AND (status IN (?, ?)) AND budget_line_id IN (?, ?) AND allocation_type_id = ? AND allocation_id = ?")).
		WithArgs("NoLine", "Pending", 7, 8, 12, "A0000000001").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	m.travel.ExpectQuery(re("ORDER BY start_date, allocation_id LIMIT ? OFFSET ?")).WithArgs("NoLine", "Pending", 7, 8,
		12, "A0000000001", 50, 0).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Pending", nil)...))
	items, total, err := a.List(ctx(),
		domain.AllocationBudgetFilter{Statuses: []string{"NoLine", "Pending"}, LineIDs: []int{7, 8},
			AllocationTypeID: 12, AllocationID: "A0000000001", Limit: 50})
	if err != nil || total != 1 || len(items) != 1 || items[0].AllocationID != "A0000000001" || *items[0].BudgetLineID != 7 {
		t.Fatalf("items = %+v, total = %d, err = %v", items, total, err)
	}
	if items, total, err := a.List(ctx(),
		domain.AllocationBudgetFilter{LineIDs: []int{}, Limit: 50}); err != nil || total != 0 || len(items) != 0 {
		t.Fatalf("no lines: %+v %d %v", items, total, err)
	}
}

func TestAllocationBudgetLeadershipApprovers_ReplaceTheSet(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectBegin()
	m.travel.ExpectExec(re("DELETE FROM budget_leadership_approver")).WillReturnResult(sqlmock.NewResult(0, 2))
	m.travel.ExpectExec(re("INSERT INTO budget_leadership_approver (email, added_by) VALUES (?, ?)")).
		WithArgs("l1@example.com", "sa@example.com").WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
	if err := a.SaveLeadershipApprovers(ctx(), []string{"l1@example.com"}, "sa@example.com"); err != nil {
		t.Fatal(err)
	}
	m.travel.ExpectQuery(re("SELECT email FROM budget_leadership_approver ORDER BY email")).
		WillReturnRows(sqlmock.NewRows([]string{"e"}).AddRow("l1@example.com"))
	if e, err := a.LeadershipApprovers(ctx()); err != nil || len(e) != 1 {
		t.Fatalf("e = %v, err = %v", e, err)
	}
}

func TestAllocationSearch_BudgetRefsAndFilterIds(t *testing.T) {
	withAllocationBudget(t, true)
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id IN (?, ?) AND status != ?")).WithArgs("A1", "A2",
		"Withdrawn").
		WillReturnRows(sqlmock.NewRows([]string{"a", "s", "l", "y", "r", "b", "st", "who", "at"}).
			AddRow("A1", "Pending", 7, 2027, "Not now", "mgr@example.com", nil, nil, nil).
			AddRow("A2", "Rejected", 7, 2027, "Not now", "mgr@example.com", "LEADERSHIP", "l@example.com", "2027-01-05T10:00:00"))
	refs, err := m.repo.allocationBudgetRefs(ctx(), []string{"A1", "A2"})
	if err != nil || len(refs) != 2 || refs["A1"].Status != "Pending" || *refs["A1"].BudgetLineID != 7 || refs["A1"].DecidedBy != nil {
		t.Fatalf("refs = %+v, err = %v", refs, err)
	}
	if r := refs["A2"]; r.RejectedStage == nil || *r.RejectedStage != "LEADERSHIP" || *r.DecidedBy != "l@example.com" || *r.DecidedAt != "2027-01-05T10:00:00" {
		t.Errorf("who and when of the rejection: %+v", r)
	}
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE status IN (?, ?, ?)")).WithArgs("NoLine",
		"Pending", "PendingLeadership").
		WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow("A3"))
	ids, err := m.repo.allocationBudgetIDs(ctx(), []string{"notSet", "pending", "approved"})
	if err != nil || len(ids) != 1 || ids[0] != "A3" {
		t.Fatalf("ids = %v, err = %v", ids, err)
	}
}

func TestAllocationUpdate_ConfirmingABudgetedAllocationDecidesAfterTheCommit(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	confirmed := "Confirmed"
	m.alloc.ExpectBegin()
	m.alloc.ExpectExec(re("UPDATE allocation SET updated_by = ?, clearance_status = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	expectYearHasLines(m)
	expectBudgetYear(m, 2027)
	m.alloc.ExpectCommit()
	expectEnsure(m, ensureCase{Flag: true, Year: true, Rule: true, Approval: true, FPMatch: true})
	expectAllocationRead(m, "Confirmed", "Yes") // the updated allocation read back
	resp, err := m.repo.Update(ctx(), updatePre("Accepted by Consultant"),
		domain.AllocationUpdateRequest{ClearanceStatus: &confirmed, UpdatedBy: "mgr@example.com"})
	if err != nil || resp.TravelJobNumber != nil || resp.Budget == nil || resp.Budget.Record.Status != "Pending" {
		t.Fatalf("resp = %+v err = %v", resp, err)
	}
	m.verify(t)
}

func TestAllocationUpdate_CancellingClosesTheBudgetRowAfterTheCommit(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	cancelled := "Allocation Cancelled"
	m.alloc.ExpectBegin()
	m.alloc.ExpectExec(re("UPDATE allocation SET updated_by = ?, clearance_status = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectBegin()
	m.travel.ExpectExec(re("UPDATE travel SET status = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
	m.alloc.ExpectCommit()
	expectAllocationRead(m, "Allocation Cancelled", "Yes") // ensure's pre-read: no longer qualifies
	expectCloseRow(m, "Allocation Cancelled")              // not qualifying: ensure closes the row
	expectAllocationRead(m, "Allocation Cancelled", "Yes")
	if _, err := m.repo.Update(ctx(), updatePre("Confirmed"),
		domain.AllocationUpdateRequest{ClearanceStatus: &cancelled, UpdatedBy: "mgr@example.com"}); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}

func TestBudgetedPath_AWithdrawnRowWithTheFlagOffTakesTheUpstreamPath(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, false)
	m := newAllocationMocks(t)
	// The count covers only rows that hold: open states, Rejected, Approved with a live trip.
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ? AND (ab.status IN (?, ?, ?, ?) OR (ab.status = ? AND EXISTS (")).
		WithArgs("A1", "NoLine", "Pending", "PendingLeadership", "Rejected", "Approved", "Cancelled").
		WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	if ok, err := m.repo.budgetedPath(ctx(), "A1", "2027-02-01", nil); err != nil || ok {
		t.Fatalf("ok = %v err = %v", ok, err)
	}
	m.verify(t)
}

func TestBudgetedPath_AFailingLookupFailsOnlyWhileBudgetsApply(t *testing.T) {
	withAllocationBudget(t, true)
	for _, on := range []bool{false, true} {
		withBudgetsEnabled(t, on)
		m := newAllocationMocks(t)
		m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab")).WillReturnError(errors.New("boom"))
		ok, err := m.repo.budgetedPath(ctx(), "A1", "2027-02-01", nil)
		if ok || (err != nil) != on {
			t.Errorf("flag %v: ok = %v err = %v", on, ok, err)
		}
	}
}

func TestBudgetedPath_AnOlderAllocationKeepsTheUpstreamPath(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	later := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	SetBudgetsEffectiveFrom(&later)
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	added := "2026-11-01 10:20:30"
	if ok, err := m.repo.budgetedPath(ctx(), "A1", "2027-02-01", &added); err != nil || ok {
		t.Fatalf("ok = %v err = %v", ok, err)
	}
	m.verify(t)
}

// --- decisions: the entity holds the duties and the line itself ---

func TestSearch_AnAllocationWithoutRowOrTripIsPreparing(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	pre := updatePre("Confirmed")
	pre.Status = allocStr("Active")
	pre.AddedDate = allocStr("2026-11-01 10:20:30")
	expectBudgetYear(m, 2027)
	got, err := m.repo.preparingRefs(ctx(), []domain.AllocationRecord{pre}, map[string][]domain.AllocationTravelRef{},
		map[string]*domain.AllocationBudgetRef{})
	if err != nil || got["A0000000001"] == nil || got["A0000000001"].Status != "Preparing" {
		t.Fatalf("got = %+v err = %v", got, err)
	}
	// With a trip, a row, or budgets off: not preparing.
	got, _ = m.repo.preparingRefs(ctx(), []domain.AllocationRecord{pre},
		map[string][]domain.AllocationTravelRef{"A0000000001": {{}}}, nil)
	if len(got) != 0 {
		t.Errorf("an allocation with a trip is not preparing: %+v", got)
	}
	withBudgetsEnabled(t, false)
	if got, _ = m.repo.preparingRefs(ctx(), []domain.AllocationRecord{pre}, nil, nil); len(got) != 0 {
		t.Errorf("budgets off: %+v", got)
	}
	m.verify(t)
}

// --- the flag-state endpoint ---

func TestBudgetedPath_FollowsTheClockAroundGoLive(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	from := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	SetBudgetsEffectiveFrom(&from)
	was := budgetNow
	t.Cleanup(func() { budgetNow = was })
	for _, c := range []struct {
		now  time.Time
		want bool
	}{{time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC), false}, {time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), true}} {
		budgetNow = func() time.Time { return c.now }
		m := newAllocationMocks(t)
		m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
		if c.want {
			expectYearHasLines(m)
			expectBudgetYear(m, 2027)
		}
		if ok, err := m.repo.budgetedPath(ctx(), "A1", "2027-02-01", nil); err != nil || ok != c.want {
			t.Errorf("%s: ok = %v err = %v, want %v", c.now, ok, err, c.want)
		}
		m.verify(t)
	}
}

func TestAllocationSearch_ABudgetFilterOverTheCapIsAskedToNarrow(t *testing.T) {
	withAllocationBudget(t, true)
	was := budgetAllocationIDsMax
	m := newAllocationMocks(t)
	over := sqlmock.NewRows([]string{"a"})
	for i := 0; i <= was; i++ {
		over.AddRow("A")
	}
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE status IN (?) ORDER BY allocation_id LIMIT 5001")).WillReturnRows(over)
	_, err := m.repo.allocationBudgetIDs(ctx(), []string{"notSet"})
	if !errors.As(err, new(*apierror.ValidationError)) {
		t.Fatalf("err = %v, want a validation error", err)
	}
	m.travel.ExpectQuery(re("SELECT DISTINCT t.allocation_id FROM travel AS t WHERE t.allocation_id IS NOT NULL AND x ORDER BY t.allocation_id LIMIT 5001")).
		WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow("A1"))
	if ids, err := m.repo.budgetAllocationIDs(ctx(), "x"); err != nil || len(ids) != 1 {
		t.Fatalf("ids = %v err = %v", ids, err)
	}
}

// With budgets off a failed read of the budget rows is left out, but the cap is a 400 all the same.
func TestAllocationSearch_TheCapIsA400EvenWithBudgetsOff(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, false)
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("SELECT DISTINCT t.allocation_id FROM travel AS t")).WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow("A1"))
	over := sqlmock.NewRows([]string{"a"})
	for i := 0; i <= budgetAllocationIDsMax; i++ {
		over.AddRow("A")
	}
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE status IN (?)")).WillReturnRows(over)
	if _, err := m.repo.budgetFilterIDs(ctx(), "x", []string{"notSet"}); !errors.As(err, new(*apierror.ValidationError)) {
		t.Fatalf("err = %v, want a validation error", err)
	}
	m.travel.ExpectQuery(re("SELECT DISTINCT t.allocation_id FROM travel AS t")).WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow("A1"))
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE status IN (?)")).WillReturnError(errors.New("no table"))
	if ids, err := m.repo.budgetFilterIDs(ctx(), "x", []string{"notSet"}); err != nil || len(ids) != 1 {
		t.Fatalf("a failed read with budgets off is left out: %v %v", ids, err)
	}
}
