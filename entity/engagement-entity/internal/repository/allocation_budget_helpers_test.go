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

var allocationBudgetTestCols = []string{"allocation_id", "status", "budget_year", "budget_line_id",
	"allocation_type_id",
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
	return []driver.Value{"A0000000001", status, 2027, 7, 12, "E07201", "jane@example.com", "2027-02-01", "2027-02-05",
		"Germany",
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
	m.travel.ExpectExec(re("INSERT INTO travel_budget (job_number")).WithArgs("TRV-2027-02-0001", "2026-11-10", 7,
		"2026-11-10", 7,
		"ALLOCATION_TYPE", "SYSTEM", "mgr@example.com").WillReturnResult(sqlmock.NewResult(0, 1))
	if approvedBy != nil {
		m.travel.ExpectExec(re("UPDATE travel_budget SET approval_status = ?, approval_decided_by = ?")).
			WithArgs("Approved", approvedBy, "TRV-2027-02-0001").WillReturnResult(sqlmock.NewResult(0, 1))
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
	m.travel.ExpectQuery(re("SELECT (SELECT l.budget_year FROM budget_line AS l WHERE l.budget_year = YEAR(DATE(?))")).WillReturnRows(sqlmock.NewRows([]string{"y"}).AddRow(year))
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
		WithArgs(append([]driver.Value{status, sqlmock.AnyArg()},
			append(anyArgs(snapshotArgCount), sqlmock.AnyArg(), "A0000000001")...)...).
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

// expectRollOver expects what ensure does first: read the allocation and, when budgets govern it, make sure its
// year has lines (here it already has, so nothing is copied).
func expectRollOver(m allocationMocks, governed bool) {
	expectAllocationRead(m, "Confirmed", "Yes")
	if governed {
		expectYearHasLines(m)
	}
}

// expectYearHasLines expects the transaction of rollOverYearIn finding lines in the year.
func expectYearHasLines(m allocationMocks) {
	m.travel.ExpectBegin()
	m.travel.ExpectQuery(re("SELECT COUNT(*) FROM budget_line WHERE budget_year = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(3))
	m.travel.ExpectCommit()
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
	} else {
		expectRollOver(m, !c.Old)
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

// Called twice, the second call changes nothing and reports Created = false.

// An allocation that no longer qualifies closes its open row and creates nothing.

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

// A budgeted allocation: no trip inside the allocation transaction. The allocation commits, then ensure decides.

// The step after the commit fails (or the process dies): the allocation is saved and returned without a

// trip or row, which the reconciliation repairs. The failure is not the caller's.

// An allocation that already has a row never takes the upstream path, flag or no flag.

// Without the v1.2.3 tables nothing changes at all.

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

// A rejection needs no allocation read.

// The UPDATE is conditional and the row is locked: of two decisions one wins.

// Decide re-reads the committed allocation after taking the row lock: one that was cancelled meanwhile is

// withdrawn and the decision refused, so a cancelled allocation can never end with a live trip.

// What the approvers were asked about changed: the request is refused (200 with refused set) AND the row is decided afresh in the

// same transaction (the owners are asked again), so it can never be stuck. A rejection needs no such check.

// A display field renamed outside an allocation edit is not in the fingerprint: the approval goes through.

func changeLineTx(m allocationMocks) {
	expectAB(m, "Rejected", nil)
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("Rejected", nil))
	expectAllocationRead(m, "Confirmed", "Yes")
}

// The trip itself refuses a second one.

// (a) The process died after the allocation committed: no trip and no row. The pass ensures it, and the

// caller sends the first email exactly once because it follows Created.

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

// The page read said "orphan", but under the lock the allocation qualifies (it was confirmed again in

// between): nothing is withdrawn.

// A row another pod already closed is not counted.

// Per-pass cap: at most withdrawCap withdrawals, the rest wait for the next pass.

// Too many orphans at once points at a broken read, not at real orphans: the phase does nothing.

// A dry run counts what a pass would do and writes nothing (no transaction, no ensure).

// An allocation-id scope limits every phase to those allocations.

// Per-pass cap on CHANGES: rows that stay as they are cost none of it, so a steady state of NoLine rows

// whose type has no line never starves a later row; the pass that is capped continues, next time, after the

// last row it tried.

// (c) The pass pages through ALL NoLine rows with a keyset: rows stuck ahead of a resolvable one do not starve it.

// For one type only (a super admin just set its line): only that type's NoLine rows are looked at.

// A trip cancelled through the travel request endpoints spends its approval.

// --- lists, leadership, search ---

// A search row carries the budget state of an allocation whose trip does not exist yet; Withdrawn is left out.

// A rejection is final: cancelling the allocation closes open and Approved rows, never a Rejected one,

// so a reopened allocation comes back Rejected.

// The stable marker of "the budget tables do not exist" is what callers may treat as not installed.

func updatePre(clearance string) domain.AllocationRecord {
	typ := 12
	return domain.AllocationRecord{ID: "A0000000001", Email: "jane@example.com", StartDate: "2027-02-01",
		EndDate:          "2027-02-05",
		AllocationTypeID: &typ, ClearanceStatus: &clearance, IsTravelRequired: allocStr("Yes"), AddedBy: allocStr("mgr@example.com"),
		Engagement: &domain.AllocationEngagementRef{ID: "E07201", Country: allocStr("Sri Lanka"),
			AllocationTypeName: allocStr("Consulting")}}
}

// Confirming a budgeted allocation: the update commits with no trip inside it, then ensure decides.

// Cancelling: the trip is cancelled as before, and after the commit the entity closes the budget row.

// More waiting than the ledger returns: the figure says it is incomplete.

// withdrawInOwnTx closes the open budget row of an allocation in its own travel transaction, as the paths that cancel one do.

func withdrawInOwnTx(r *allocationRepo, id, actor string) error {
	return WithTx(context.Background(), r.travel,
		func(tx *sql.Tx) error { return withdrawTx(context.Background(), tx, id, actor) })
}

// --- go-live cutoff ---

// A Withdrawn row holds nothing: with the flag off the trip is created on the upstream path.

// Budgets off: a failing look-up is logged and the upstream path runs; budgets on: the call fails.

// An allocation added before the go-live instant never takes the budgeted path (no row holds it).

// No separation of duties at the entity: the traveller may decide their own trip and the owner who approved may

// decide the leadership stage (the backend has authorised them; the entity applies the decision).

// The line must still be Active and of the allocation's year when the trip is created.

// A refused decision reports what the fresh ensure did, including a trip it created and its job number.

// Done records the state under the claim; release gives the claim up so the sweep retries.

// The sweep sees rows whose current state was never emailed (a timed-out pass, a crash before the send,

// a refused decision whose inner ensure moved the state) and that nobody is sending.

// The state key names status and sequence, and a sent state is read back as such.

// The confirmation of an Approved state has a marker of its own: claiming and finishing it touches only

// confirm_notified_key, so the decision email's marker is never reset by it, and the other way round.

// A live trip that no Approved row backs: the approval cannot create a second one. The request is closed in

// the same transaction (one withdrawal) and refused clearly, never left Pending for every approver.

// The placeholder row of ensure is deleted in the same transaction when the re-read after the lock says the

// feature does not govern the allocation (before go-live here), so it cannot trigger the cancelled-trip guard.

// A new allocation is budgeted only once the clock has reached the go-live instant: before it the original

// path runs and no budget row is ever looked for or created.

// An allocation added in 2026 is out of scope for good, even when its trip falls in 2027 and it is edited after

// go-live (the governed test compares the allocation's own added date, never the clock).

// The engagement roster carries the budget decision of each allocation (one query for the whole roster), the

// trip's budget approval, and Preparing for an allocation that should have a decision and has neither a row nor

// a trip: the same view as the allocation search.

func expectBudgetYearOn(m sqlmock.Sqlmock, year any) {
	m.ExpectQuery(re("SELECT (SELECT l.budget_year FROM budget_line AS l WHERE l.budget_year = YEAR(DATE(?))")).WillReturnRows(sqlmock.NewRows([]string{"y"}).AddRow(year))
}

// On an OWNER approval the entity takes one value from the caller: overBudget decides whether leadership must approve

// too. The entity does not look at the breakdown, because over-budget needs exchange rates only the backend has. So a

// breakdown that says over budget with overBudget false creates the trip, and overBudget true waits for leadership.

// expectCascadeOf expects the engagement cancel cascade over one Confirmed travel-required allocation up to the point where
// the travel is cancelled, and returns the mocks.
func expectCascadeOf(t *testing.T) (sqlmock.Sqlmock, sqlmock.Sqlmock, *engagementRepo) {
	t.Helper()
	allocMock, travelMock, repo := engagementMocks(t)
	allocMock.ExpectQuery(re(`WHERE a.engagement_id = ? AND a.status = 'Active' ORDER BY a.id`)).WithArgs("E1").
		WillReturnRows(sqlmock.NewRows(engagementAllocCols).
			AddRow("A1", "a@example.com", 3, "2026-11-01", "2026-11-05", nil, "Confirmed", "Yes", "x", nil, "No", nil, nil,
				nil, "Active"))
	allocMock.ExpectBegin()
	allocMock.ExpectExec(re(`UPDATE engagement SET`)).WillReturnResult(sqlmock.NewResult(0, 1))
	allocMock.ExpectExec(re(`UPDATE allocation SET updated_by = ?, clearance_status = ?, status = ? WHERE engagement_id = ?`)).WillReturnResult(sqlmock.NewResult(0, 1))
	travelMock.ExpectBegin()
	travelMock.ExpectExec(re(`UPDATE travel SET status = ?`)).WillReturnResult(sqlmock.NewResult(0, 1))
	return allocMock, travelMock, repo
}

var cascadeRequest = domain.EngagementUpdateRequest{UpdatedBy: "me@example.com",
	EngagementStatus: engagementPtr("Cancelled"), RequestStatus: engagementPtr("Cancelled")}

// Cancelling an engagement closes the budget rows of its cancelled trips. While budgets apply the closing is part of the

// same travel transaction as the cancellation (atomic).

// With budgets off the row is closed AFTER the cancellation committed, in its own transaction, best effort: a failure

// there is logged and never fails or rolls back the upstream cancellation.

// The budget year is looked up with an inclusive BETWEEN on the DATE of the start, so the first and last day of a year

// belong to that year (SQL text only: the boundary itself needs a real MySQL).

func budgetBulkRequest() domain.AllocationBulkRequest {
	return domain.AllocationBulkRequest{CreatedBy: "mgr@example.com",
		NewAllocations: []domain.AllocationInput{{Email: "jane@example.com", AllocationTypeID: 12, Status: "Active",
			ClearanceStatus: confirmed(),
			StartDate:       "2027-02-01", EndDate: "2027-02-05", EngagementID: "E1", EngagementCode: "NWB",
			IsTravelRequired: "Yes", IsRecurring: "No"}}}
}

// expectBulkToTravelInsert expects everything up to the travel row and its job number.

func expectBulkToTravelInsert(m allocationMocks) {
	m.alloc.ExpectBegin()
	m.alloc.ExpectQuery(re("SELECT COUNT(*)")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(0))
	m.alloc.ExpectExec(re("INSERT INTO allocation (")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.alloc.ExpectQuery(re("SELECT id FROM allocation")).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("A1"))
	m.alloc.ExpectQuery(re("SELECT aT.allocation_type")).WithArgs("A1").WillReturnRows(
		sqlmock.NewRows([]string{"t", "c", "l", "cn", "p"}).AddRow("T", "DE", nil, "Acme", nil))
	m.travel.ExpectBegin()
	m.travel.ExpectExec(re("INSERT INTO travel (")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("SELECT job_number")).WillReturnRows(sqlmock.NewRows([]string{"j"}).AddRow("TRV-2027-02-0001"))
}
