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
	"database/sql/driver"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

func TestReconcile_ACommittedAllocationWithoutTripOrRowIsEnsured(t *testing.T) {
	withAllocationBudget(t, true)
	inYear(t, 2025) // 2027 is past the rollover limit: no year after it is looked at
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s",
		"e"}).AddRow("2027-01-01", "2027-12-31"))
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

func TestReconcile_OrphanOpenRowsAreWithdrawnAndApprovedOnesOnlyReported(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).
		WithArgs("", "NoLine", "Pending", "PendingLeadership", "Approved", defaultReconcileLimits.page).
		WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}).AddRow("G1", "Pending", "").AddRow("G2", "Approved",
			"TRV-9").AddRow("OK", "Pending", ""))
	m.alloc.ExpectQuery(re("SELECT id FROM allocation WHERE id IN (?, ?, ?)")).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("OK"))
	expectLive(m, 1)                             // G2: the approved trip is live, so it needs attention (checked first)
	expectWithdrawOrphan(m, "Pending", false, 1) // G1 (the mock's allocation read ignores the id)
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || out.Withdrawn != 1 || out.NeedsAttention != 1 || out.Failed != 0 || out.Aborted {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t) // no UPDATE travel and no write to the Approved row was expected, so none happened
}

func TestReconcile_AnOrphanThatQualifiesUnderTheLockIsLeftAlone(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}})
	expectWithdrawOrphan(m, "Pending", true, 0)
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || out.Withdrawn != 0 || out.Failed != 0 {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t)
}

func TestReconcile_ARowAnotherPodClosedIsNotCounted(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}})
	expectWithdrawOrphan(m, "Pending", false, 0)
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || out.Withdrawn != 0 {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}

func TestReconcile_WithdrawalsAreCappedPerPass(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	lim := defaultReconcileLimits
	lim.withdrawCap = 1
	a.limitsOverride = &lim
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}, {"G2", "NoLine", ""}})
	expectWithdrawOrphan(m, "Pending", false, 1)
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || out.Withdrawn != 1 || !out.Capped {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t)
}

// The orphan scan stops at its cap, says so, and the next full pass continues after the last row it saw.
func TestReconcile_TheOrphanScanResumesAfterItsCap(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	lim := defaultReconcileLimits
	lim.page, lim.max = 2, 2
	a.limitsOverride = &lim
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}, {"G2", "Pending", ""}}, "G1", "G2")
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || !out.Capped {
		t.Fatalf("first pass: %+v err = %v", out, err)
	}
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).
		WithArgs("G2", "NoLine", "Pending", "PendingLeadership", "Approved", 2).
		WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
	noOpenNoLine(m)
	if out, err = a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"}); err != nil || out.Capped {
		t.Fatalf("second pass: %+v err = %v", out, err)
	}
	m.verify(t)
}

// A cap that stops a phase before any ensure was tried must not erase the saved cursor, or the phase would
// start over at the first rows on every pass.
func TestReconcile_ACapBeforeAnyAttemptKeepsTheCursor(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	lim := defaultReconcileLimits
	lim.ensureCap = 0
	a.limitsOverride = &lim
	a.cursors().set("c", "S5")
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?")).
		WithArgs("S5", "NoLine", lim.page).WillReturnRows(sqlmock.NewRows([]string{"a"}).AddRow("S6"))
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || !out.Capped {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	if got := a.cursors().get("c"); got != "S5" {
		t.Errorf("cursor after a cap with no attempt = %q, want S5", got)
	}
	m.verify(t)
}

func TestReconcile_TooManyOrphansAbortsTheWithdrawals(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	lim := defaultReconcileLimits
	lim.orphanAbove = 1
	a.limitsOverride = &lim
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}, {"G2", "NoLine", ""}})
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || !out.Aborted || out.Withdrawn != 0 || out.AbortReason == "" {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t) // no transaction was opened
}

func TestReconcile_DryRunWritesNothing(t *testing.T) {
	withAllocationBudget(t, true)
	inYear(t, 2025) // 2027 is past the rollover limit: no year after it is looked at
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s",
		"e"}).AddRow("2027-01-01", "2027-12-31"))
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

func TestReconcile_AScopeLimitsEveryPhase(t *testing.T) {
	withAllocationBudget(t, true)
	inYear(t, 2025) // 2027 is past the rollover limit: no year after it is looked at
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s",
		"e"}).AddRow("2027-01-01", "2027-12-31"))
	m.alloc.ExpectQuery(re("AND a.id IN (?)")).WillReturnRows(sqlmock.NewRows([]string{"id", "e", "m"}))
	m.travel.ExpectQuery(re("AND allocation_id IN (?) ORDER BY allocation_id LIMIT ?")).WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
	m.travel.ExpectQuery(re("AND status = ? AND allocation_id IN (?) ORDER BY")).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	if _, err := a.Reconcile(ctx(),
		domain.BudgetReconcileRequest{UpdatedBy: "x", AllocationIDs: []string{"A0000000001"}}); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}

func TestReconcile_TheCapCountsChangesAndTheNextPassContinues(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	lim := defaultReconcileLimits
	lim.ensureCap = 1
	a.limitsOverride = &lim
	pass := func(afterID string, ids ...string) {
		m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
		m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
		r := sqlmock.NewRows([]string{"a"})
		for _, id := range ids {
			r.AddRow(id)
		}
		m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?")).
			WithArgs(afterID, "NoLine", defaultReconcileLimits.page).WillReturnRows(r)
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

func TestReconcile_PagesThroughEveryNoLineRow(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	lim := defaultReconcileLimits
	lim.page = 2
	a.limitsOverride = &lim
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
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

func TestReconcile_ForOneTypeLooksOnlyAtItsNoLineRows(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ? AND allocation_type_id = ?")).
		WithArgs("", "NoLine", 12, defaultReconcileLimits.page).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	if _, err := a.Reconcile(ctx(),
		domain.BudgetReconcileRequest{UpdatedBy: "sa@example.com", AllocationTypeID: 12}); err != nil {
		t.Fatal(err)
	}
}

// --- B3: a cancelled budgeted trip cannot be revived through the travel request update ---

func TestReconcile_MarksStaleRowsOnlyInAFullPass(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectExec(re("UPDATE allocation_budget SET notified_key = CONCAT(status, '#', state_seq)")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
	noOpenNoLine(m)
	if _, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "x"}); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
	// A dry run or a scoped pass writes nothing.
	a, m = newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?")).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	if _, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "x", DryRun: true}); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}

func TestReconcile_LooksAtYearsWithoutLinesUpToTheRolloverLimit(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	inYear(t, 2027)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s",
		"e"}).AddRow("2027-01-01", "2027-12-31"))
	for _, y := range []string{"2027", "2028", "2029"} {
		m.alloc.ExpectQuery(re("SELECT a.id, a.engagement_id, a.email FROM allocation AS a")).
			WithArgs(append([]driver.Value{"", "Confirmed", "Confirmed - Visa Pending", y + "-01-01", y + "-12-31"}, anyArgs(2)...)...).
			WillReturnRows(sqlmock.NewRows([]string{"id", "e", "m"}))
	}
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
	m.travel.ExpectQuery(re("SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?")).WillReturnRows(sqlmock.NewRows([]string{"a"}))
	if _, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"}); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}

// expectOrphanOfRejectedAllocation expects the locked re-check of a waiting row whose allocation is Rejected - Other
// with the given comment, and then the closing statement containing closing.
func expectOrphanOfRejectedAllocation(m allocationMocks, status, comment, closing string) {
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow(status, nil))
	row := engagementAllocationRow("Rejected - Other", "Yes")
	row[11] = comment
	m.alloc.ExpectQuery(re("WHERE a.id = ?")).WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(allocationCols).AddRow(row...))
	m.travel.ExpectExec(re(closing)).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
}

func reconcileOrphan(t *testing.T, status, comment, closing string) {
	t.Helper()
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", status, ""}})
	expectOrphanOfRejectedAllocation(m, status, comment, closing)
	noOpenNoLine(m)
	out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"})
	if err != nil || out.Withdrawn != 1 || out.Failed != 0 {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t)
}

// A budget rejection that committed on the allocation but not on the row (the note rejectAllocation writes is the
// last line of the comment) is finished: the row becomes Rejected at the stage it was waiting at.
func TestReconcile_ABudgetRejectionThatDidNotLandIsFinishedAsRejected(t *testing.T) {
	reconcileOrphan(t, "Pending", "note\nTravel budget not approved: too costly",
		"UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, rejected_stage = ?, decision_reason = ?")
	reconcileOrphan(t, "PendingLeadership", "Travel budget not approved",
		"UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, rejected_stage = ?, decision_reason = ?")
}

// An allocation rejected for any other reason while its row was waiting is not a budget rejection: its row is
// withdrawn, also when the comment only mentions the note earlier or has none.
func TestReconcile_AnOrdinaryRejectedOtherAllocationStillWithdrawsItsRow(t *testing.T) {
	for _, comment := range []string{"client cancelled", "Travel budget not approved\nclient asked to cancel", ""} {
		reconcileOrphan(t, "Pending", comment, "UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?")
	}
}

// A capped pass saw only some rows, so it must not report the logged Approved orphans it did not reach as cleared;
// a pass that scanned everything does.
func TestReconcile_ACappedPassDoesNotClearTheAttentionLog(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	lim := defaultReconcileLimits
	lim.page, lim.max = 1, 1
	a.limitsOverride = &lim
	a.attention.seen = map[string]bool{"G9": true}
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	orphanPage(m, [][]driver.Value{{"G1", "Pending", ""}}, "G1")
	noOpenNoLine(m)
	if out, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"}); err != nil || !out.Capped {
		t.Fatalf("capped pass: %+v err = %v", out, err)
	}
	if !a.attention.seen["G9"] {
		t.Fatal("a capped pass cleared an orphan it did not scan")
	}
	m.travel.ExpectQuery(re("FROM budget_line GROUP BY budget_year")).WillReturnRows(sqlmock.NewRows([]string{"s", "e"}))
	m.travel.ExpectQuery(re("FROM allocation_budget\n\t\t\tWHERE allocation_id > ?")).
		WillReturnRows(sqlmock.NewRows([]string{"a", "s", "j"}))
	noOpenNoLine(m)
	if _, err := a.Reconcile(ctx(), domain.BudgetReconcileRequest{UpdatedBy: "budget-sweep"}); err != nil {
		t.Fatal(err)
	}
	if a.attention.seen["G9"] {
		t.Fatal("a complete pass should clear an orphan that is gone")
	}
	m.verify(t)
}
