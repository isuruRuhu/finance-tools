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
	"database/sql/driver"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

var allocationBudgetTestCols = []string{"allocation_id", "status", "budget_year", "budget_line_id", "allocation_type_id",
	"engagement_id", "traveller_email", "start_date", "end_date", "country", "allocation_type", "customer_name", "added_by",
	"over_budget", "breakdown_json", "owner_decided_by", "owner_decided_at", "leadership_decided_by", "leadership_decided_at",
	"rejected_stage", "decision_reason", "job_number", "created_at", "updated_at", "fingerprint", "state_seq", "notified_key", "confirm_notified_key"}

// testTrip is the trip engagementAllocationRow describes (what the entity reads at decision time).
func testTrip() allocationTravelInput {
	c, typ := "Sri Lanka", 12
	return allocationTravelInput{travellerEmail: "jane@example.com", startDate: "2026-11-10", endDate: "2026-11-20",
		engagementType: allocStr("Consulting"), customerName: allocStr("Acme"), engagementID: "E07201", country: &c,
		allocationID: "A0000000001", allocationTypeID: &typ}
}

// testFingerprint is the fingerprint of the allocation engagementAllocationRow returns.
func testFingerprint() string { return tripFingerprint(testTrip()) }

// abRow is a row of allocation_budget of A0000000001 on line 7 of 2027 whose fingerprint is that of testTrip.
func abRow(status string, job any) []driver.Value {
	return []driver.Value{"A0000000001", status, 2027, 7, 12, "E07201", "jane@example.com", "2027-02-01", "2027-02-05", "Germany",
		"Pre-Sale Engagement", "Acme", "mgr@example.com", false, nil, nil, nil, nil, nil, nil, nil, job, "2027-01-10T10:00:00", nil, testFingerprint(), 1, nil, nil}
}

// abRowWith is abRow with another fingerprint.
func abRowWith(status, fp string) []driver.Value {
	r := abRow(status, nil)
	r[len(r)-4] = fp
	return r
}

// dv converts bound arguments for sqlmock.
func dv(a []any) []driver.Value {
	out := make([]driver.Value, len(a))
	for i, v := range a {
		out[i] = v
	}
	return out
}

// anyArgs is n arguments that are not asserted.
func anyArgs(n int) []driver.Value {
	out := make([]driver.Value, n)
	for i := range out {
		out[i] = sqlmock.AnyArg()
	}
	return out
}

func withAllocationBudget(t *testing.T, present bool) {
	t.Helper()
	was := HasAllocationBudget()
	SetAllocationBudget(present)
	t.Cleanup(func() { SetAllocationBudget(was) })
	withBudgetTables(t, true)
	withBudgetApproval(t, true)
}

func newAllocationBudgetRepo(t *testing.T) (*allocationBudgetRepo, allocationMocks) {
	t.Helper()
	m := newAllocationMocks(t)
	return &allocationBudgetRepo{r: m.repo}, m
}

func ctx() context.Context { return context.Background() }

func isConflictErr(err error) bool { return errors.As(err, new(*apierror.ConflictError)) }

// expectAB expects the read of the allocation's budget row.
func expectAB(m allocationMocks, status string, job any) {
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).WithArgs("A0000000001").
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow(status, job)...))
}

// expectLockedRow expects the locked read of the row inside a transaction (none when row is nil).
func expectLockedRow(m allocationMocks, row []driver.Value) {
	rows := sqlmock.NewRows(allocationBudgetTestCols)
	if row != nil {
		rows.AddRow(row...)
	}
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ? FOR UPDATE")).WillReturnRows(rows)
}

func expectLive(m allocationMocks, n int) {
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM travel WHERE allocation_id = ? AND COALESCE(status, '') != ?")).
		WithArgs(sqlmock.AnyArg(), "Cancelled").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(n))
}

// expectTripInsert expects the trip of an approved allocation in the open travel transaction: the
// guard against a live trip, the insert, the rate date of the allocation and the link.
func expectTripInsert(m allocationMocks, approvedBy any) {
	expectLive(m, 0)
	m.travel.ExpectExec(re("INSERT INTO travel (")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("SELECT job_number FROM travel")).WillReturnRows(sqlmock.NewRows([]string{"j"}).AddRow("TRV-2027-02-0001"))
	m.travel.ExpectExec(re("INSERT INTO travel_budget (job_number")).WithArgs("TRV-2027-02-0001", "2026-11-10", 7, "2026-11-10", 7,
		"ALLOCATION_TYPE", "SYSTEM", "mgr@example.com").WillReturnResult(sqlmock.NewResult(0, 1))
	if approvedBy != nil {
		m.travel.ExpectExec(re("UPDATE travel_budget SET approval_status = ?, approval_decided_by = ?")).
			WithArgs("Approved", approvedBy, "TRV-2027-02-0001").WillReturnResult(sqlmock.NewResult(0, 1))
	} else {
		m.travel.ExpectExec(re("UPDATE travel_budget SET approval_status = (SELECT IF(")).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	// The rate is NetSuite's on the day the allocation was made (its added date), not the approval day.
	m.travel.ExpectExec(re("UPDATE travel_budget SET rate_date = ? WHERE job_number = ?")).
		WithArgs("2026-11-01", "TRV-2027-02-0001").WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectExec(re("UPDATE allocation_budget SET job_number = ?")).WithArgs("TRV-2027-02-0001", "A0000000001").
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func expectAllocationRead(m allocationMocks, clearance, travel string) {
	m.alloc.ExpectQuery(re("WHERE a.id = ?")).WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(allocationCols).AddRow(engagementAllocationRow(clearance, travel)...))
}

// snapshotArgCount is the arguments snapshotSet binds.
var snapshotArgCount = len(snapshotArgs(testTrip()))

// withBudgetsEnabled sets the entity's own BUDGETS_ENABLED for one test.
func withBudgetsEnabled(t *testing.T, on bool) {
	t.Helper()
	was, wasFrom := budgetsEnabled.Load(), BudgetsEffectiveFrom()
	SetBudgetsEnabled(on)
	// The go-live instant of the tests: before every allocation they use (added 2026-11-01).
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	SetBudgetsEffectiveFrom(&from)
	t.Cleanup(func() { SetBudgetsEnabled(was); SetBudgetsEffectiveFrom(wasFrom) })
}

// expectBudgetYear expects the year read of a budgeted step (only while budgets apply).
func expectBudgetYear(m allocationMocks, year any) {
	m.travel.ExpectQuery(re("SELECT (SELECT y.budget_year FROM budget_year")).WillReturnRows(sqlmock.NewRows([]string{"y"}).AddRow(year))
}

// expectLine expects the type's line of a year: none, or a line that needs approval or not.
func expectLine(m allocationMocks, has, needs bool) {
	rows := sqlmock.NewRows([]string{"id", "needs"})
	if has {
		rows.AddRow(7, needs)
	}
	m.travel.ExpectQuery(re("FROM budget_allocation_type_rule AS r")).WillReturnRows(rows)
}

// expectRowWrite expects the write of the row to a status (decisions cleared, snapshot written) and its read back.
func expectRowWrite(m allocationMocks, status, readBack string, job any) {
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, budget_line_id = ?, traveller_email = ?")).
		WithArgs(append([]driver.Value{status, sqlmock.AnyArg()}, append(anyArgs(snapshotArgCount), sqlmock.AnyArg(), "A0000000001")...)...).
		WillReturnResult(sqlmock.NewResult(0, 1))
	_ = readBack
	_ = job
}

// ensureCase is one row of testdata/ensure_cases.json, shared with the backend's fake entity so the two cannot drift.
type ensureCase struct {
	Name     string `json:"name"`
	Flag     bool   `json:"flag"`
	Year     bool   `json:"year"`
	Row      string `json:"row"`
	FPMatch  bool   `json:"fpMatch"`
	Live     bool   `json:"live"`
	Old      bool   `json:"old"`
	Rule     bool   `json:"rule"`
	Approval bool   `json:"approval"`
	Want     struct {
		Status  string `json:"status"`
		Created bool   `json:"created"`
		Trip    bool   `json:"trip"`
	} `json:"want"`
}

func loadEnsureCases(t *testing.T) []ensureCase {
	t.Helper()
	b, err := os.ReadFile("testdata/ensure_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []ensureCase
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

// expectEnsure expects exactly the SQL ensure runs for a case.
func expectEnsure(m allocationMocks, c ensureCase) {
	if !c.Flag {
		// Budgets are off: only a row that exists is maintained.
		n := 0
		if c.Row != "" {
			n = 1
		}
		m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget WHERE allocation_id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(n))
		if n == 0 {
			return
		}
	}
	m.travel.ExpectBegin()
	var row []driver.Value
	if c.Row != "" {
		if c.FPMatch {
			row = abRow(c.Row, nil)
		} else {
			row = abRowWith(c.Row, "inputs changed")
		}
	}
	expectLockedRow(m, row)
	if c.Row == "" {
		// Nothing to lock yet: the allocation decides whether a row is wanted at all.
		m.alloc.ExpectQuery(re("WHERE a.id = ?")).WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows(allocationCols).AddRow(engagementAllocationRow("Confirmed", "Yes")...))
		if c.Old {
			m.travel.ExpectCommit()
			return
		}
		if c.Year {
			expectBudgetYear(m, 2027)
		} else {
			expectBudgetYear(m, nil)
			m.travel.ExpectCommit()
			return
		}
		expectLive(m, map[bool]int{true: 1, false: 0}[c.Live])
		if c.Live {
			m.travel.ExpectCommit()
			return
		}
		m.travel.ExpectExec(re("INSERT IGNORE INTO allocation_budget (")).WillReturnResult(sqlmock.NewResult(0, 1))
		expectLockedRow(m, abRow("Withdrawn", nil))
	}
	// The allocation is read after the lock.
	m.alloc.ExpectQuery(re("WHERE a.id = ?")).WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(allocationCols).AddRow(engagementAllocationRow("Confirmed", "Yes")...))
	if c.Flag {
		if c.Year {
			expectBudgetYear(m, 2027)
		} else {
			expectBudgetYear(m, nil)
		}
	}
	applies := c.Flag && c.Year && !c.Old
	read := func(status string, job any) {
		m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
			WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow(status, job)...))
	}
	switch c.Row {
	case "Rejected":
		if !c.FPMatch {
			m.travel.ExpectExec(re("UPDATE allocation_budget SET traveller_email = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		read("Rejected", nil)
		m.travel.ExpectCommit()
		return
	case "Pending", "PendingLeadership":
		if c.FPMatch {
			m.travel.ExpectCommit()
			return
		}
		fallthrough
	case "", "NoLine", "Withdrawn":
		if applies {
			expectLive(m, map[bool]int{true: 1, false: 0}[c.Live])
			if c.Live {
				m.travel.ExpectCommit()
				return
			}
		}
	case "Approved":
		expectLive(m, map[bool]int{true: 1, false: 0}[c.Live])
		if c.Live {
			m.travel.ExpectCommit()
			return
		}
	}
	if !applies {
		m.travel.ExpectCommit()
		return
	}
	expectLine(m, c.Rule, c.Approval)
	write := func() {
		m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, budget_line_id = ?, traveller_email = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	switch {
	case !c.Rule:
		if c.Row == "NoLine" && c.FPMatch {
			m.travel.ExpectCommit()
			return
		}
		write()
		read("NoLine", nil)
	case c.Approval:
		write()
		read("Pending", nil)
	default:
		write()
		expectTripInsert(m, nil)
		read("Approved", "TRV-2027-02-0001")
	}
	m.travel.ExpectCommit()
}

// --- ensure: the entity decides from the database, the caller cannot ---

// Every rule of ensure, from the table shared with the backend's fake entity: the SQL is asserted
// here (sqlmock), the outcome against the table.
func TestEnsure_TheEntityDecidesFromTheDatabase(t *testing.T) {
	for _, c := range loadEnsureCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			withAllocationBudget(t, true)
			withBudgetsEnabled(t, c.Flag)
			if c.Old {
				later := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) // the allocation (added 2026-11-01) pre-dates it
				SetBudgetsEffectiveFrom(&later)
			}
			m := newAllocationMocks(t)
			expectEnsure(m, c)
			out, err := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "mgr@example.com")
			if err != nil {
				t.Fatal(err)
			}
			if c.Want.Status == "" {
				if out != nil {
					t.Fatalf("outcome = %+v, want none", out)
				}
				return
			}
			if out == nil || out.Record.Status != c.Want.Status || out.Created != c.Want.Created || out.TripCreated != c.Want.Trip {
				t.Fatalf("outcome = %+v, want %+v", out, c.Want)
			}
		})
	}
}

// A caller cannot change the outcome: the request body's hold and line are accepted and ignored.
func TestEnsure_ARequestCannotChangeTheOutcome(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	var req domain.AllocationBulkRequest
	if err := json.Unmarshal([]byte(`{"createdBy":"m@x.com","newAllocations":[],"travelBudget":{"hold":"NOTHING","budgetLineId":999,"suggestionSource":"X"}}`), &req); err != nil {
		t.Fatalf("an older backend's travelBudget must still decode: %v", err)
	}
	// Whatever it said, the outcome is the database's: the same case, same SQL, no client value read.
	m := newAllocationMocks(t)
	expectEnsure(m, ensureCase{Flag: true, Year: true, Rule: true, Approval: true, FPMatch: true})
	out, err := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "m@x.com")
	if err != nil || out == nil || out.Record.Status != "Pending" {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}

// Called twice, the second call changes nothing and reports Created = false.
func TestEnsure_IsIdempotent(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	first := ensureCase{Flag: true, Year: true, Rule: true, Approval: true, FPMatch: true}
	second := ensureCase{Flag: true, Year: true, Row: "Pending", Rule: true, Approval: true, FPMatch: true}
	m := newAllocationMocks(t)
	expectEnsure(m, first)
	expectEnsure(m, second)
	a, err := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "m@x.com")
	b, err2 := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "m@x.com")
	if err != nil || err2 != nil || !a.Created || b.Created || b.Record.Status != "Pending" {
		t.Fatalf("first = %+v second = %+v (%v %v)", a, b, err, err2)
	}
}

// An allocation that no longer qualifies closes its open row and creates nothing.
func TestEnsure_ACancelledAllocationClosesItsRow(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("Pending", nil))
	expectAllocationRead(m, "Tentative", "Yes")
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW() WHERE allocation_id = ? AND status IN (")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Withdrawn", nil)...))
	m.travel.ExpectCommit()
	if out, err := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "m@x.com"); err != nil || out == nil || out.Record.Status != "Withdrawn" || out.Created {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}

// --- allocation writes: the non-budget path is the upstream one, the budgeted path commits first ---

// expectCloseRow expects ensure closing the open row of an allocation that no longer qualifies: the lock, the
// allocation read under it, the withdrawal and the read back.
func expectCloseRow(m allocationMocks, clearance string) {
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("Pending", nil))
	expectAllocationRead(m, clearance, "Yes")
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW() WHERE allocation_id = ? AND status IN (")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Withdrawn", nil)...))
	m.travel.ExpectCommit()
}

func bulkCommitted(m allocationMocks, budgeted bool) {
	m.alloc.ExpectBegin()
	m.alloc.ExpectQuery(re("SELECT COUNT(*)")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	m.alloc.ExpectExec(re("INSERT INTO allocation (")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.alloc.ExpectQuery(re("SELECT id FROM allocation")).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("A1"))
	m.alloc.ExpectQuery(re("SELECT aT.allocation_type")).WillReturnRows(
		sqlmock.NewRows([]string{"t", "c", "l", "cn", "p"}).AddRow("T", "DE", nil, "Acme", nil))
}

// Budgets do not apply (flag off, no row): the trip is inserted where and how upstream does it, and
// the response is the upstream one.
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
	req := budgetBulkRequest(nil)
	resp, err := m.repo.Bulk(ctx(), req)
	if err != nil || resp.TravelJobNumber == nil || *resp.TravelJobNumber != "TRV-2027-02-0001" || resp.Budget != nil {
		t.Fatalf("resp = %+v err = %v", resp, err)
	}
	m.verify(t)
}

// A budgeted allocation: no trip inside the allocation transaction. The allocation commits, then ensure decides.
func TestBulk_ABudgetedAllocationCommitsBeforeItsTripIsDecided(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	for name, c := range map[string]struct {
		rule, approval bool
		wantStatus     string
		wantJob        bool
	}{"approval line": {true, true, "Pending", false}, "no approval line": {true, false, "Approved", true}, "no line": {false, false, "NoLine", false}} {
		m := newAllocationMocks(t)
		bulkCommitted(m, true)
		m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
		expectBudgetYear(m, 2027)
		m.alloc.ExpectCommit()
		expectEnsure(m, ensureCase{Flag: true, Year: true, Rule: c.rule, Approval: c.approval, FPMatch: true})
		resp, err := m.repo.Bulk(ctx(), budgetBulkRequest(nil))
		if err != nil || resp.Budget == nil || resp.Budget.Record.Status != c.wantStatus || (resp.TravelJobNumber != nil) != c.wantJob {
			t.Errorf("%s: resp = %+v err = %v", name, resp, err)
		}
		m.verify(t)
	}
}

// The step after the commit fails (or the process dies): the allocation is saved and returned without a
// trip or row, which the reconciliation repairs. The failure is not the caller's.
func TestBulk_AFailureAfterTheCommitDoesNotFailTheAllocation(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	bulkCommitted(m, true)
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	expectBudgetYear(m, 2027)
	m.alloc.ExpectCommit()
	m.travel.ExpectBegin()
	expectLockedRow(m, nil)
	m.alloc.ExpectQuery(re("WHERE a.id = ?")).WillReturnError(errors.New("database unavailable"))
	m.travel.ExpectRollback()
	resp, err := m.repo.Bulk(ctx(), budgetBulkRequest(nil))
	// Saved, without trip; the budget step is "Preparing" until the reconciliation has decided it.
	if err != nil || resp.FirstAllocationID == nil || resp.Budget == nil || resp.Budget.Record.Status != "Preparing" || resp.TravelJobNumber != nil {
		t.Fatalf("resp = %+v err = %v", resp, err)
	}
}

// An allocation that already has a row never takes the upstream path, flag or no flag.
func TestBulk_AnExistingRowIsBudgetedWhateverTheFlag(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, false)
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	if ok, err := m.repo.budgetedPath(ctx(), "A1", "2027-02-01", nil); err != nil || !ok {
		t.Fatalf("ok = %v err = %v", ok, err)
	}
}

// Without the v1.2.3 tables nothing changes at all.
func TestBulk_WithoutTheTablesNothingChanges(t *testing.T) {
	withAllocationBudget(t, false)
	if ok, err := newAllocationMocks(t).repo.budgetedPath(ctx(), "A1", "2027-02-01", nil); err != nil || ok {
		t.Fatalf("ok = %v err = %v", ok, err)
	}
}

// --- decisions ---

// decideTx expects the transaction of a decision up to the allocation read: lock, then the committed allocation.
// expectApprovalChecks expects what an approval verifies under the lock before it applies: the budget year of the
// allocation's dates and that the line is still Active and of that year.
func expectApprovalChecks(m allocationMocks) {
	expectLive(m, 0) // no live trip made elsewhere
	expectBudgetYear(m, 2027)
	m.travel.ExpectQuery(re("FROM budget_line AS l WHERE l.id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
}

func decideTx(m allocationMocks, status string, fp string, clearance string) {
	expectAB(m, status, nil)
	m.travel.ExpectBegin()
	expectLockedRow(m, abRowWith(status, fp))
	expectAllocationRead(m, clearance, "Yes")
}

func TestAllocationBudgetDecide_OwnerApprovalWithinBudgetCreatesTheTrip(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Confirmed")
	expectApprovalChecks(m)
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, over_budget = ?, breakdown_json = ?, updated_by = ?, updated_at = NOW(), traveller_email = ?")).
		WithArgs(append(append([]driver.Value{"Approved", false, nil, "o@example.com"}, dv(snapshotArgs(testTrip()))...), "o@example.com", "A0000000001", "Pending", 7)...).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectTripInsert(m, "o@example.com")
	m.travel.ExpectCommit()
	expectAB(m, "Approved", "TRV-2027-02-0001")
	out, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
		BudgetLineID: 7, DecidedBy: "o@example.com"})
	if err != nil || !out.TripCreated || out.JobNumber == nil || *out.JobNumber != "TRV-2027-02-0001" || out.Record.Status != "Approved" {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
}

func TestAllocationBudgetDecide_OverBudgetWaitsForLeadership(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Confirmed")
	expectApprovalChecks(m)
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, over_budget = ?")).
		WithArgs(append(append([]driver.Value{"PendingLeadership", true, sqlmock.AnyArg(), "o@example.com"}, anyArgs(snapshotArgCount)...), "o@example.com", "A0000000001", "Pending", 7)...).
		WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
	expectAB(m, "PendingLeadership", nil)
	out, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
		BudgetLineID: 7, DecidedBy: "o@example.com", OverBudget: true, Breakdown: &domain.BudgetBreakdown{OverBudget: true}})
	if err != nil || out.TripCreated || out.JobNumber != nil || out.Record.Status != "PendingLeadership" {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
}

func TestAllocationBudgetDecide_LeadershipApprovalCreatesTheTrip(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "PendingLeadership", testFingerprint(), "Confirmed - Visa Pending")
	expectApprovalChecks(m)
	m.travel.ExpectExec(re("leadership_decided_by = ?, leadership_decided_at = NOW() WHERE allocation_id = ? AND status = ? AND budget_line_id = ?")).
		WithArgs(append(append([]driver.Value{"Approved", false, nil, "l@example.com"}, anyArgs(snapshotArgCount)...), "l@example.com", "A0000000001", "PendingLeadership", 7)...).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectTripInsert(m, "l@example.com")
	m.travel.ExpectCommit()
	expectAB(m, "Approved", "TRV-2027-02-0001")
	out, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "LEADERSHIP", Decision: "Approved",
		BudgetLineID: 7, DecidedBy: "l@example.com"})
	if err != nil || !out.TripCreated {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
}

// A rejection needs no allocation read.
func TestAllocationBudgetDecide_RejectionCreatesNoTrip(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	why := "Not now"
	expectAB(m, "PendingLeadership", nil)
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("PendingLeadership", nil))
	m.travel.ExpectExec(re("rejected_stage = ?, decision_reason = ? WHERE allocation_id = ? AND status = ? AND budget_line_id = ?")).
		WithArgs("Rejected", false, nil, "l@example.com", "l@example.com", "LEADERSHIP", "Not now", "A0000000001", "PendingLeadership", 7).
		WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
	expectAB(m, "Rejected", nil)
	out, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "LEADERSHIP", Decision: "Rejected",
		BudgetLineID: 7, DecidedBy: "l@example.com", Reason: &why})
	if err != nil || out.TripCreated || out.Record.Status != "Rejected" {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
}

// The UPDATE is conditional and the row is locked: of two decisions one wins.
func TestAllocationBudgetDecide_DoubleDecisionOneWins(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Confirmed")
	expectApprovalChecks(m)
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?")).WillReturnResult(sqlmock.NewResult(0, 0))
	m.travel.ExpectRollback()
	if _, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
		BudgetLineID: 7, DecidedBy: "o2@example.com"}); !isConflictErr(err) {
		t.Fatalf("err = %v, want a conflict", err)
	}
	// The loser of the race for the lock finds the row already decided.
	a, m = newAllocationBudgetRepo(t)
	expectAB(m, "Pending", nil)
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("Approved", "TRV-1"))
	m.travel.ExpectRollback()
	if _, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
		BudgetLineID: 7, DecidedBy: "o2@example.com"}); !isConflictErr(err) {
		t.Fatalf("lock loser: err = %v, want a conflict", err)
	}
}

func TestAllocationBudgetDecide_WrongStateStageOrLineIsAConflict(t *testing.T) {
	withAllocationBudget(t, true)
	for name, c := range map[string]struct {
		status string
		in     domain.AllocationBudgetDecisionRequest
	}{
		"leadership while owner pending": {"Pending", domain.AllocationBudgetDecisionRequest{Stage: "LEADERSHIP", Decision: "Approved", BudgetLineID: 7}},
		"owner while leadership pending": {"PendingLeadership", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7}},
		"already approved":               {"Approved", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Rejected", BudgetLineID: 7}},
		"line changed":                   {"Pending", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 9}},
		"rejected, owner":                {"Rejected", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7}},
		"rejected, leadership":           {"Rejected", domain.AllocationBudgetDecisionRequest{Stage: "LEADERSHIP", Decision: "Approved", BudgetLineID: 7}},
	} {
		a, m := newAllocationBudgetRepo(t)
		expectAB(m, c.status, nil)
		if _, err := a.Decide(ctx(), "A0000000001", c.in); !isConflictErr(err) {
			t.Errorf("%s: err = %v, want a conflict", name, err)
		}
	}
}

// Decide re-reads the committed allocation after taking the row lock: one that was cancelled meanwhile is
// withdrawn and the decision refused, so a cancelled allocation can never end with a live trip.
func TestAllocationBudgetDecide_ACancelledAllocationIsWithdrawnAndTheDecisionRefused(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Allocation Cancelled")
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW() WHERE allocation_id = ? AND status IN (")).
		WithArgs("Withdrawn", "o@example.com", "A0000000001", "NoLine", "Pending", "PendingLeadership", "Approved").
		WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
	if _, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
		BudgetLineID: 7, DecidedBy: "o@example.com"}); !isConflictErr(err) {
		t.Fatalf("err = %v, want a conflict", err)
	}
}

// What the approvers were asked about changed: the request is refused (200 with refused set) AND the row is decided afresh in the
// same transaction (the owners are asked again), so it can never be stuck. A rejection needs no such check.
func TestAllocationBudgetDecide_ChangedAllocationIsRefusedAndDecidedAfresh(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	for _, stage := range []string{"OWNER", "LEADERSHIP"} {
		status := map[string]string{"OWNER": "Pending", "LEADERSHIP": "PendingLeadership"}[stage]
		a, m := newAllocationBudgetRepo(t)
		decideTx(m, status, "stale", "Confirmed")
		expectApprovalChecks(m)
		expectBudgetYear(m, 2027)
		expectLive(m, 0)
		expectLine(m, true, true)
		m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, budget_line_id = ?, traveller_email = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
		m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
			WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Pending", nil)...))
		m.travel.ExpectCommit() // the fresh result is the one read inside the same transaction
		out, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: stage, Decision: "Approved",
			BudgetLineID: 7, DecidedBy: "o@example.com", OverBudget: stage == "OWNER"})
		if err != nil || out.Refused == "" || !out.Created || out.Record.Status != "Pending" {
			t.Errorf("%s: out = %+v err = %v", stage, out, err)
		}
	}
}

// A display field renamed outside an allocation edit is not in the fingerprint: the approval goes through.
func TestAllocationBudgetDecide_RenamedDisplayFieldsDoNotBlockTheApproval(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	expectAB(m, "Pending", nil)
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("Pending", nil))
	row := engagementAllocationRow("Confirmed", "Yes")
	row[24] = "Acme Renamed"
	m.alloc.ExpectQuery(re("WHERE a.id = ?")).WithArgs("A0000000001").WillReturnRows(sqlmock.NewRows(allocationCols).AddRow(row...))
	expectApprovalChecks(m)
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, over_budget = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	expectTripInsert(m, "o@example.com")
	m.travel.ExpectCommit()
	expectAB(m, "Approved", "TRV-2027-02-0001")
	out, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7, DecidedBy: "o@example.com"})
	if err != nil || !out.TripCreated {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
}

// --- a super admin sets another line on a Rejected allocation ---

func changeLineTx(m allocationMocks) {
	expectAB(m, "Rejected", nil)
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("Rejected", nil))
	expectAllocationRead(m, "Confirmed", "Yes")
}

func TestAllocationBudgetChangeLine_RejectedRestartsTheFlowOnTheNewLine(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	changeLineTx(m)
	expectBudgetYear(m, 2026) // the year of the allocation's CURRENT start date, not of the stored row
	m.travel.ExpectQuery(re("FROM budget_line AS l WHERE l.id = ?")).WithArgs(9, 2026, 2026).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, budget_line_id = ?, traveller_email = ?")).
		WithArgs(append([]driver.Value{"Pending", 9}, append(anyArgs(snapshotArgCount), sqlmock.AnyArg(), "A0000000001")...)...).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Pending", nil)...))
	m.travel.ExpectCommit()
	if out, err := a.ChangeLine(ctx(), "A0000000001", 9, "sa@example.com"); err != nil || out.TripCreated || out.Record.Status != "Pending" {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
	// A line without approval: the trip is created.
	a, m = newAllocationBudgetRepo(t)
	changeLineTx(m)
	expectBudgetYear(m, 2026)
	m.travel.ExpectQuery(re("FROM budget_line AS l WHERE l.id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, budget_line_id = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	expectTripInsert(m, nil)
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Approved", "TRV-2027-02-0001")...))
	m.travel.ExpectCommit()
	if out, err := a.ChangeLine(ctx(), "A0000000001", 7, "sa@example.com"); err != nil || !out.TripCreated {
		t.Fatalf("no approval: out = %+v, err = %v", out, err)
	}
	// A line of another year than the dates' is a 400, never "no approval".
	a, m = newAllocationBudgetRepo(t)
	changeLineTx(m)
	expectBudgetYear(m, 2026)
	m.travel.ExpectQuery(re("FROM budget_line AS l WHERE l.id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}))
	m.travel.ExpectRollback()
	if _, err := a.ChangeLine(ctx(), "A0000000001", 99, "sa@example.com"); !errors.As(err, new(*apierror.ValidationError)) {
		t.Errorf("invalid line: err = %v", err)
	}
	// No budget year holds the new dates: a conflict.
	a, m = newAllocationBudgetRepo(t)
	changeLineTx(m)
	expectBudgetYear(m, nil)
	m.travel.ExpectCommit()
	if _, err := a.ChangeLine(ctx(), "A0000000001", 9, "sa@example.com"); !isConflictErr(err) {
		t.Errorf("no year: err = %v", err)
	}
	// Not Rejected: a conflict and nothing runs.
	a, m = newAllocationBudgetRepo(t)
	expectAB(m, "Pending", nil)
	if _, err := a.ChangeLine(ctx(), "A0000000001", 9, "sa@example.com"); !isConflictErr(err) {
		t.Errorf("pending: err = %v", err)
	}
}

// Resolve is the entity re-evaluating: the line the caller names is ignored, a repeat is a conflict.
func TestAllocationBudgetResolve_NoLineContinuesOnce(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	expectAB(m, "NoLine", nil)
	expectEnsure(m, ensureCase{Flag: true, Year: true, Row: "NoLine", FPMatch: true, Rule: true, Approval: true})
	if out, err := a.Resolve(ctx(), "A0000000001", 12345, "sa@example.com"); err != nil || out.Record.Status != "Pending" || !out.Created {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
	a, m = newAllocationBudgetRepo(t)
	expectAB(m, "Pending", nil)
	if _, err := a.Resolve(ctx(), "A0000000001", 7, "sa@example.com"); !isConflictErr(err) {
		t.Errorf("second run: err = %v", err)
	}
}

// The trip itself refuses a second one.
func TestAllocationBudgetCreateTrip_NeverASecondLiveTrip(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectBegin()
	expectLive(m, 1)
	m.travel.ExpectRollback()
	err := WithTx(ctx(), m.repo.travel, func(tx *sql.Tx) error {
		_, err := a.createTrip(ctx(), tx, domain.AllocationBudget{AllocationID: "A0000000001"}, testTrip(), "")
		return err
	})
	if !isConflictErr(err) {
		t.Fatalf("err = %v, want a conflict and no insert", err)
	}
}

// --- reconciliation ---

// (a) The process died after the allocation committed: no trip and no row. The pass ensures it, and the
// caller sends the first email exactly once because it follows Created.
func TestReconcile_ACommittedAllocationWithoutTripOrRowIsEnsured(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_year WHERE is_active = 1")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}).AddRow("2027-01-01", "2027-12-31"))
	m.alloc.ExpectQuery(re("SELECT a.id, a.engagement_id, a.email FROM allocation AS a")).
		WillReturnRows(sqlmock.NewRows([]string{"id", "e", "m"}).AddRow("A0000000001", "E07201", "jane@example.com").
			AddRow("A2", "-1", "jane@example.com").AddRow("A3", "E1", "partner-allocations-group+X@x.com"))
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id IN (?)")).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	m.travel.ExpectQuery(re("SELECT DISTINCT allocation_id FROM travel WHERE allocation_id IN (?)")).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	expectEnsure(m, ensureCase{Flag: true, Year: true, Rule: true, Approval: true, FPMatch: true})
	// (b) no open rows, (c) no NoLine rows
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?")).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || len(out.Results) != 1 || out.Results[0].Record.Status != "Pending" || !out.Results[0].Created {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}

// orphanPage expects the read of phase (b) and the allocation lookup that tells which rows still qualify.
func orphanPage(m allocationMocks, rows [][]driver.Value, qualifying ...string) {
	r := sqlmock.NewRows([]string{"a", "s", "j"})
	var ids []driver.Value
	for _, row := range rows {
		r.AddRow(row...)
		ids = append(ids, row[0])
	}
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).WillReturnRows(r)
	a := sqlmock.NewRows([]string{"id"})
	for _, q := range qualifying {
		a.AddRow(q)
	}
	m.alloc.ExpectQuery(re("SELECT id FROM allocation WHERE id IN (")).WillReturnRows(a)
}

// expectWithdrawOrphan expects the locked re-check of one orphan: the row, the allocation read again
// under the lock (qualifying or not) and, when it still does not qualify, the withdrawal.
func expectWithdrawOrphan(m allocationMocks, status string, stillQualifies bool, closed int64) {
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow(status, nil))
	if stillQualifies {
		expectAllocationRead(m, "Confirmed", "Yes")
	} else {
		expectAllocationRead(m, "Tentative", "Yes")
		m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?")).
			WillReturnResult(sqlmock.NewResult(0, closed))
	}
	m.travel.ExpectCommit()
}

func noOpenNoLine(m allocationMocks) {
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?")).WillReturnRows(sqlmock.NewRows([]string{"a"}))
}

// (b) An open row whose allocation is gone or no longer qualifies is withdrawn, after the row lock and a
// second read of the allocation. An Approved row is NEVER changed and its trip never cancelled: it is
// only counted, for a person to look at.
func TestReconcile_OrphanOpenRowsAreWithdrawnAndApprovedOnesOnlyReported(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_year WHERE is_active = 1")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).
		WithArgs("", "NoLine", "Pending", "PendingLeadership", "Approved", reconcilePage).
		WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}).AddRow("G1", "Pending", "").AddRow("G2", "Approved", "TRV-9").AddRow("OK", "Pending", ""))
	m.alloc.ExpectQuery(re("SELECT id FROM allocation WHERE id IN (?, ?, ?)")).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("OK"))
	expectWithdrawOrphan(m, "Pending", false, 1) // G1 (the mock's allocation read ignores the id)
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || out.Withdrawn != 1 || out.NeedsAttention != 1 || out.Failed != 0 || out.Aborted {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t) // no UPDATE travel and no write to the Approved row was expected, so none happened
}

// The page read said "orphan", but under the lock the allocation qualifies (it was confirmed again in
// between): nothing is withdrawn.
func TestReconcile_AnOrphanThatQualifiesUnderTheLockIsLeftAlone(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_year WHERE is_active = 1")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}})
	expectWithdrawOrphan(m, "Pending", true, 0)
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || out.Withdrawn != 0 || out.Failed != 0 {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t)
}

// A row another pod already closed is not counted.
func TestReconcile_ARowAnotherPodClosedIsNotCounted(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_year WHERE is_active = 1")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}})
	expectWithdrawOrphan(m, "Pending", false, 0)
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || out.Withdrawn != 0 {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}

// Per-pass cap: at most reconcileWithdrawCap withdrawals, the rest wait for the next pass.
func TestReconcile_WithdrawalsAreCappedPerPass(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	was := reconcileWithdrawCap
	reconcileWithdrawCap = 1
	t.Cleanup(func() { reconcileWithdrawCap = was })
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_year WHERE is_active = 1")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}, {"G2", "NoLine", ""}})
	expectWithdrawOrphan(m, "Pending", false, 1)
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || out.Withdrawn != 1 || !out.Capped {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t)
}

// Too many orphans at once points at a broken read, not at real orphans: the phase does nothing.
func TestReconcile_TooManyOrphansAbortsTheWithdrawals(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	was := reconcileOrphanAbove
	reconcileOrphanAbove = 1
	t.Cleanup(func() { reconcileOrphanAbove = was })
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_year WHERE is_active = 1")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}, {"G2", "NoLine", ""}})
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || !out.Aborted || out.Withdrawn != 0 || out.AbortReason == "" {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t) // no transaction was opened
}

// A dry run counts what a pass would do and writes nothing (no transaction, no ensure).
func TestReconcile_DryRunWritesNothing(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_year WHERE is_active = 1")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}).AddRow("2027-01-01", "2027-12-31"))
	m.alloc.ExpectQuery(re("SELECT a.id, a.engagement_id, a.email FROM allocation AS a")).
		WillReturnRows(sqlmock.NewRows([]string{"id", "e", "m"}).AddRow("A0000000001", "E07201", "jane@example.com"))
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id IN (?)")).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	m.travel.ExpectQuery(re("SELECT DISTINCT allocation_id FROM travel WHERE allocation_id IN (?)")).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}})
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?")).
		WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow("S1"))
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "x", DryRun: true})
	if err != nil || !out.DryRun || out.Missing != 1 || out.Withdrawn != 1 || out.Evaluated != 1 || len(out.Results) != 0 {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t)
}

// An allocation-id scope limits every phase to those allocations.
func TestReconcile_AScopeLimitsEveryPhase(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_year WHERE is_active = 1")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}).AddRow("2027-01-01", "2027-12-31"))
	m.alloc.ExpectQuery(re("AND a.id IN (?)")).WillReturnRows(sqlmock.NewRows([]string{"id", "e", "m"}))
	m.travel.ExpectQuery(re("AND allocation_id IN (?) ORDER BY allocation_id LIMIT ?")).WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
	m.travel.ExpectQuery(re("AND status = ? AND allocation_id IN (?) ORDER BY")).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	if _, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "x", AllocationIDs: []string{"A0000000001"}}); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}

// Per-pass cap on CHANGES: rows that stay as they are cost none of it, so a steady state of NoLine rows
// whose type has no line never starves a later row; the pass that is capped continues, next time, after the
// last row it tried.
func TestReconcile_TheCapCountsChangesAndTheNextPassContinues(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	was := reconcileEnsureCap
	reconcileEnsureCap = 1
	t.Cleanup(func() { reconcileEnsureCap = was })
	a, m := newAllocationBudgetRepo(t)
	pass := func(afterID string, ids ...string) {
		m.travel.ExpectQuery(re("FROM budget_year WHERE is_active = 1")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
		m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
		r := sqlmock.NewRows([]string{"a"})
		for _, id := range ids {
			r.AddRow(id)
		}
		m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?")).
			WithArgs(afterID, "NoLine", reconcilePage).WillReturnRows(r)
	}
	// Pass 1: S1 stays as it is (free), S2 changes (the one change allowed), S3 is not tried.
	pass("", "S1", "S2", "S3")
	expectEnsure(m, ensureCase{Flag: true, Year: true, Row: "NoLine", FPMatch: true, Rule: false})
	expectEnsure(m, ensureCase{Flag: true, Year: true, Row: "NoLine", FPMatch: true, Rule: true, Approval: true})
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "x"})
	if err != nil || !out.Capped || out.Evaluated != 1 || len(out.Results) != 1 {
		t.Fatalf("pass 1: out = %+v err = %v", out, err)
	}
	// Pass 2 starts after S2, the last one tried.
	pass("S2", "S3")
	expectEnsure(m, ensureCase{Flag: true, Year: true, Row: "NoLine", FPMatch: true, Rule: false})
	out, err = a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "x"})
	if err != nil || out.Capped || out.Evaluated != 0 {
		t.Fatalf("pass 2: out = %+v err = %v", out, err)
	}
	// The whole set was seen: the next pass starts from the beginning again.
	if a.cursors().get("c") != "" {
		t.Errorf("cursor = %q, want it reset", a.cursors().get("c"))
	}
	m.verify(t)
}

// (c) The pass pages through ALL NoLine rows with a keyset: rows stuck ahead of a resolvable one do not starve it.
func TestReconcile_PagesThroughEveryNoLineRow(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	was := reconcilePage
	reconcilePage = 2
	t.Cleanup(func() { reconcilePage = was })
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_year WHERE is_active = 1")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
	// Page 1: two stuck rows (no line yet). Page 2: the resolvable one.
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?")).WithArgs("", "NoLine", 2).
		WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow("S1").AddRow("S2"))
	for i := 0; i < 2; i++ {
		expectEnsure(m, ensureCase{Flag: true, Year: true, Row: "NoLine", FPMatch: true, Rule: false})
	}
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?")).WithArgs("S2", "NoLine", 2).
		WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow("S3"))
	expectEnsure(m, ensureCase{Flag: true, Year: true, Row: "NoLine", FPMatch: true, Rule: true, Approval: true})
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || len(out.Results) != 1 || out.Results[0].Record.Status != "Pending" {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}

// For one type only (a super admin just set its line): only that type's NoLine rows are looked at.
func TestReconcile_ForOneTypeLooksOnlyAtItsNoLineRows(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ? AND allocation_type_id = ?")).
		WithArgs("", "NoLine", 12, reconcilePage).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	if _, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "sa@example.com", AllocationTypeID: 12}); err != nil {
		t.Fatal(err)
	}
}

// --- B3: a cancelled budgeted trip cannot be revived through the travel request update ---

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
		tm.ExpectQuery(re(guard)).WithArgs(job, "Cancelled", "2026-01-01 00:00:00").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
		tm.ExpectRollback()
		if _, err := r.Update(ctx(), job, domain.UpdateTravelRequestInput{Status: &inProgress, UpdatedBy: "x@example.com"}); !isConflictErr(err) {
			t.Fatalf("%s: err = %v, want a conflict", job, err)
		}
	}
	// A pre-feature cancelled trip (no row created at or after go-live) reopens as today.
	tm.ExpectBegin()
	tm.ExpectQuery(re(guard)).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	tm.ExpectExec(re("UPDATE travel SET")).WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if ok, err := r.Update(ctx(), "TRV-2", domain.UpdateTravelRequestInput{Status: &inProgress, UpdatedBy: "x@example.com"}); err != nil || !ok {
		t.Fatalf("ok = %v err = %v", ok, err)
	}
}

// A trip cancelled through the travel request endpoints spends its approval.
func TestTravelRequestCancel_ClosesTheApprovedBudgetRow(t *testing.T) {
	withAllocationBudget(t, true)
	db, tm := mockDB(t)
	r := &travelRequestRepo{db: db}
	cancelled := "Cancelled"
	tm.ExpectBegin()
	tm.ExpectExec(re("UPDATE travel SET last_updated_by = ?, last_updated_date = NOW(), status = ? WHERE job_number = ?")).
		WithArgs("fin@example.com", "Cancelled", "TRV-2027-02-0001").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW() WHERE job_number = ? AND status = ?")).
		WithArgs("Withdrawn", "fin@example.com", "TRV-2027-02-0001", "Approved").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	if ok, err := r.Update(ctx(), "TRV-2027-02-0001", domain.UpdateTravelRequestInput{Status: &cancelled, UpdatedBy: "fin@example.com"}); err != nil || !ok {
		t.Fatalf("ok = %v, err = %v", ok, err)
	}
}

// --- lists, leadership, search ---
func TestAllocationBudgetList_FiltersStatusLineAndType(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget WHERE 1 = 1 AND (status IN (?, ?)) AND budget_line_id IN (?, ?) AND allocation_type_id = ?")).
		WithArgs("NoLine", "Pending", 7, 8, 12).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	m.travel.ExpectQuery(re("ORDER BY start_date, allocation_id LIMIT ? OFFSET ?")).WithArgs("NoLine", "Pending", 7, 8, 12, 50, 0).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Pending", nil)...))
	items, total, err := a.List(ctx(), domain.AllocationBudgetFilter{Statuses: []string{"NoLine", "Pending"}, LineIDs: []int{7, 8},
		AllocationTypeID: 12, Limit: 50})
	if err != nil || total != 1 || len(items) != 1 || items[0].AllocationID != "A0000000001" || *items[0].BudgetLineID != 7 {
		t.Fatalf("items = %+v, total = %d, err = %v", items, total, err)
	}
	if items, total, err := a.List(ctx(), domain.AllocationBudgetFilter{LineIDs: []int{}, Limit: 50}); err != nil || total != 0 || len(items) != 0 {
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

// A search row carries the budget state of an allocation whose trip does not exist yet; Withdrawn is left out.
func TestAllocationSearch_BudgetRefsAndFilterIds(t *testing.T) {
	withAllocationBudget(t, true)
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id IN (?, ?) AND status != ?")).WithArgs("A1", "A2", "Withdrawn").
		WillReturnRows(sqlmock.NewRows([]string{"a", "s", "l", "y", "r", "b"}).AddRow("A1", "Pending", 7, 2027, "Not now", "mgr@example.com"))
	refs, err := m.repo.allocationBudgetRefs(ctx(), []string{"A1", "A2"})
	if err != nil || len(refs) != 1 || refs["A1"].Status != "Pending" || *refs["A1"].BudgetLineID != 7 {
		t.Fatalf("refs = %+v, err = %v", refs, err)
	}
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE status IN (?, ?, ?)")).WithArgs("NoLine", "Pending", "PendingLeadership").
		WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow("A3"))
	ids, err := m.repo.allocationBudgetIDs(ctx(), []string{"notSet", "pending", "approved"})
	if err != nil || len(ids) != 1 || ids[0] != "A3" {
		t.Fatalf("ids = %v, err = %v", ids, err)
	}
}

// A rejection is final: cancelling the allocation closes open and Approved rows, never a Rejected one,
// so a reopened allocation comes back Rejected.
func TestAllocationBudgetWithdraw_NeverClosesARejectedRow(t *testing.T) {
	for _, st := range allocationBudgetClosable {
		if st == domain.AllocationBudgetRejected {
			t.Fatal("Rejected must not be closable")
		}
	}
	withAllocationBudget(t, true)
	m := newAllocationMocks(t)
	m.travel.ExpectBegin()
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW() WHERE allocation_id = ? AND status IN (?, ?, ?, ?)")).
		WithArgs("Withdrawn", "mgr@example.com", "A0000000001", "NoLine", "Pending", "PendingLeadership", "Approved").
		WillReturnResult(sqlmock.NewResult(0, 0)) // the row is Rejected: nothing matches
	m.travel.ExpectCommit()
	if err := m.repo.withdrawAllocationBudget(ctx(), "A0000000001", "mgr@example.com"); err != nil {
		t.Fatal(err)
	}
}

// The stable marker of "the budget tables do not exist" is what callers may treat as not installed.
func TestErrBudgetNoTables_CarriesTheStableMarker(t *testing.T) {
	if got := ErrBudgetNoTables.Msg; len(got) < len(BudgetTablesMissingMarker) || got[:len(BudgetTablesMissingMarker)] != BudgetTablesMissingMarker {
		t.Errorf("message = %q", got)
	}
}

// --- updates ---

func updatePre(clearance string) domain.AllocationRecord {
	typ := 12
	return domain.AllocationRecord{ID: "A0000000001", Email: "jane@example.com", StartDate: "2027-02-01", EndDate: "2027-02-05",
		AllocationTypeID: &typ, ClearanceStatus: &clearance, IsTravelRequired: allocStr("Yes"), AddedBy: allocStr("mgr@example.com"),
		Engagement: &domain.AllocationEngagementRef{ID: "E07201", Country: allocStr("Sri Lanka"), AllocationTypeName: allocStr("Consulting")}}
}

// Confirming a budgeted allocation: the update commits with no trip inside it, then ensure decides.
func TestAllocationUpdate_ConfirmingABudgetedAllocationDecidesAfterTheCommit(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	confirmed := "Confirmed"
	m.alloc.ExpectBegin()
	m.alloc.ExpectExec(re("UPDATE allocation SET updated_by = ?, clearance_status = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	expectBudgetYear(m, 2027)
	m.alloc.ExpectCommit()
	expectEnsure(m, ensureCase{Flag: true, Year: true, Rule: true, Approval: true, FPMatch: true})
	expectAllocationRead(m, "Confirmed", "Yes") // the updated allocation read back
	resp, err := m.repo.Update(ctx(), updatePre("Accepted by Consultant"), domain.AllocationUpdateRequest{ClearanceStatus: &confirmed, UpdatedBy: "mgr@example.com"})
	if err != nil || resp.TravelJobNumber != nil || resp.Budget == nil || resp.Budget.Record.Status != "Pending" {
		t.Fatalf("resp = %+v err = %v", resp, err)
	}
	m.verify(t)
}

// Cancelling: the trip is cancelled as before, and after the commit the entity closes the budget row.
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
	expectCloseRow(m, "Allocation Cancelled") // not qualifying: ensure closes the row
	expectAllocationRead(m, "Allocation Cancelled", "Yes")
	if _, err := m.repo.Update(ctx(), updatePre("Confirmed"), domain.AllocationUpdateRequest{ClearanceStatus: &cancelled, UpdatedBy: "mgr@example.com"}); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}

// More waiting than the ledger returns: the figure says it is incomplete.
func TestBudgetLedger_AwaitingTruncationIsReported(t *testing.T) {
	withAllocationBudget(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectQuery(re("FROM travel AS t")).WillReturnRows(sqlmock.NewRows([]string{"j", "l", "s", "c", "sd", "ed", "rd", "ap"}))
	rows := sqlmock.NewRows([]string{"a", "l", "c", "sd", "s"})
	for i := 0; i <= budgetLedgerTripMax; i++ {
		rows.AddRow("A", 7, "Germany", "2027-02-01", "Pending")
	}
	tm.ExpectQuery(re("FROM allocation_budget WHERE status IN (?, ?) AND start_date BETWEEN ? AND ?")).WillReturnRows(rows)
	tm.ExpectQuery(re("WHERE tb.approval_status = ?")).WillReturnRows(sqlmock.NewRows([]string{"j", "a", "l", "c", "sd"}))
	tm.ExpectQuery(re("FROM invoice AS i")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	tm.ExpectQuery(re("FROM perdiem_payment AS pp")).WillReturnRows(sqlmock.NewRows([]string{"j", "c", "a"}))
	l, err := r.Ledger(ctx(), domain.BudgetLedgerFilter{From: "2027-01-01", To: "2027-12-31"})
	if err != nil || !l.AwaitingTruncated || len(l.Awaiting) != budgetLedgerTripMax {
		t.Fatalf("truncated = %v, len = %d, err = %v", l.AwaitingTruncated, len(l.Awaiting), err)
	}
}
