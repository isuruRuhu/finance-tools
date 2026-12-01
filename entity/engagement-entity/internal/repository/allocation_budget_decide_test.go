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
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

func TestAllocationBudgetDecide_OwnerApprovalWithinBudgetCreatesTheTrip(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Confirmed")
	expectApprovalChecks(m)
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, over_budget = ?, breakdown_json = ?, updated_by = ?, updated_at = NOW(), traveller_email = ?")).
		WithArgs(append(append([]driver.Value{"Approved", false, nil, "o@example.com"}, dv(snapshotArgs(testTrip()))...),
			"o@example.com", "A0000000001", "Pending", 7)...).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectTripInsert(m, "o@example.com")
	expectAB(m, "Approved", "TRV-2027-02-0001")
	m.travel.ExpectCommit()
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
		WithArgs(append(append([]driver.Value{"PendingLeadership", true, sqlmock.AnyArg(), "o@example.com"},
			anyArgs(snapshotArgCount)...), "o@example.com", "A0000000001", "Pending", 7)...).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectAB(m, "PendingLeadership", nil)
	m.travel.ExpectCommit()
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
		WithArgs(append(append([]driver.Value{"Approved", false, nil, "l@example.com"}, anyArgs(snapshotArgCount)...),
			"l@example.com", "A0000000001", "PendingLeadership", 7)...).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectTripInsert(m, "l@example.com")
	expectAB(m, "Approved", "TRV-2027-02-0001")
	m.travel.ExpectCommit()
	out, err := a.Decide(ctx(), "A0000000001",
		domain.AllocationBudgetDecisionRequest{Stage: "LEADERSHIP", Decision: "Approved",
			BudgetLineID: 7, DecidedBy: "l@example.com"})
	if err != nil || !out.TripCreated {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
}

func TestAllocationBudgetDecide_RejectionCreatesNoTrip(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	why := "Not now"
	expectAB(m, "PendingLeadership", nil)
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("PendingLeadership", nil))
	m.travel.ExpectExec(re("rejected_stage = ?, decision_reason = ? WHERE allocation_id = ? AND status = ? AND budget_line_id = ?")).
		WithArgs("Rejected", false, nil, "l@example.com", "l@example.com", "LEADERSHIP", "Not now", "A0000000001",
			"PendingLeadership", 7).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectAB(m, "Rejected", nil)
	m.travel.ExpectCommit()
	out, err := a.Decide(ctx(), "A0000000001",
		domain.AllocationBudgetDecisionRequest{Stage: "LEADERSHIP", Decision: "Rejected",
			BudgetLineID: 7, DecidedBy: "l@example.com", Reason: &why})
	if err != nil || out.TripCreated || out.Record.Status != "Rejected" {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
}

func TestAllocationBudgetDecide_DoubleDecisionOneWins(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Confirmed")
	expectApprovalChecks(m)
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?")).WillReturnResult(sqlmock.NewResult(0, 0))
	m.travel.ExpectRollback()
	if _, err := a.Decide(ctx(), "A0000000001",
		domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
			BudgetLineID: 7, DecidedBy: "o2@example.com"}); !isConflictErr(err) {
		t.Fatalf("err = %v, want a conflict", err)
	}
	// The loser of the race for the lock finds the row already decided.
	a, m = newAllocationBudgetRepo(t)
	expectAB(m, "Pending", nil)
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("Approved", "TRV-1"))
	m.travel.ExpectRollback()
	if _, err := a.Decide(ctx(), "A0000000001",
		domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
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
		"leadership while owner pending": {"Pending",
			domain.AllocationBudgetDecisionRequest{Stage: "LEADERSHIP", Decision: "Approved", BudgetLineID: 7}},
		"owner while leadership pending": {"PendingLeadership",
			domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7}},
		"already approved": {"Approved",
			domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Rejected", BudgetLineID: 7}},
		"line changed": {"Pending",
			domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 9}},
		"rejected, owner": {"Rejected",
			domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7}},
		"rejected, leadership": {"Rejected",
			domain.AllocationBudgetDecisionRequest{Stage: "LEADERSHIP", Decision: "Approved", BudgetLineID: 7}},
	} {
		a, m := newAllocationBudgetRepo(t)
		expectAB(m, c.status, nil)
		if _, err := a.Decide(ctx(), "A0000000001", c.in); !isConflictErr(err) {
			t.Errorf("%s: err = %v, want a conflict", name, err)
		}
	}
}

func TestAllocationBudgetDecide_ACancelledAllocationIsWithdrawnAndTheDecisionRefused(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Allocation Cancelled")
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW() WHERE allocation_id = ? AND status IN (")).
		WithArgs("Withdrawn", "o@example.com", "A0000000001", "NoLine", "Pending", "PendingLeadership", "Approved").
		WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
	if _, err := a.Decide(ctx(), "A0000000001",
		domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
			BudgetLineID: 7, DecidedBy: "o@example.com"}); !isConflictErr(err) {
		t.Fatalf("err = %v, want a conflict", err)
	}
}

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
	expectAB(m, "Approved", "TRV-2027-02-0001")
	m.travel.ExpectCommit()
	out, err := a.Decide(ctx(), "A0000000001",
		domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7,
			DecidedBy: "o@example.com"})
	if err != nil || !out.TripCreated {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
}

// --- a super admin sets another line on a Rejected allocation ---

func TestAllocationBudgetChangeLine_RejectedRestartsTheFlowOnTheNewLine(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	changeLineTx(m)
	expectBudgetYear(m, 2026) // the year of the allocation's CURRENT start date, not of the stored row
	m.travel.ExpectQuery(re("FROM budget_line AS l WHERE l.id = ?")).WithArgs(9, 2026,
		2026).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, budget_line_id = ?, traveller_email = ?")).
		WithArgs(append([]driver.Value{"Pending", 9},
			append(anyArgs(snapshotArgCount), sqlmock.AnyArg(), "A0000000001")...)...).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Pending", nil)...))
	m.travel.ExpectCommit()
	if out, err := a.ChangeLine(ctx(), "A0000000001", 9,
		"sa@example.com"); err != nil || out.TripCreated || out.Record.Status != "Pending" {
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
	if _, err := a.ChangeLine(ctx(), "A0000000001", 99, "sa@example.com"); !errors.As(err,
		new(*apierror.ValidationError)) {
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
	if err := withdrawInOwnTx(m.repo, "A0000000001", "mgr@example.com"); err != nil {
		t.Fatal(err)
	}
}

func TestAllocationBudgetDecide_TheTravellerAndTheSamePersonMayDecide(t *testing.T) {
	withAllocationBudget(t, true)
	for _, c := range []struct{ status, stage, by string }{
		{"Pending", "OWNER", "Jane@Example.com"},
		{"PendingLeadership", "LEADERSHIP", "owner@example.com"},
	} {
		a, m := newAllocationBudgetRepo(t)
		row := abRow(c.status, nil)
		row[15] = "owner@example.com"
		m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(row...))
		m.travel.ExpectBegin()
		expectLockedRow(m, row)
		expectAllocationRead(m, "Confirmed", "Yes")
		expectApprovalChecks(m)
		m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, over_budget = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
		expectTripInsert(m, c.by)
		m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
			WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Approved", "TRV-2027-02-0001")...))
		m.travel.ExpectCommit()
		out, err := a.Decide(ctx(), "A0000000001",
			domain.AllocationBudgetDecisionRequest{Stage: c.stage, Decision: "Approved", BudgetLineID: 7, DecidedBy: c.by})
		if err != nil || !out.TripCreated {
			t.Errorf("%s: out = %+v err = %v", c.stage, out, err)
		}
	}
}

func TestAllocationBudgetDecide_ALineThatIsNoLongerActiveIsRefused(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Confirmed")
	expectLive(m, 0)
	expectBudgetYear(m, 2027)
	m.travel.ExpectQuery(re("FROM budget_line AS l WHERE l.id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}))
	m.travel.ExpectRollback()
	_, err := a.Decide(ctx(), "A0000000001",
		domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7,
			DecidedBy: "o@example.com"})
	if !errors.As(err, new(*apierror.ValidationError)) {
		t.Fatalf("err = %v, want a validation error", err)
	}
}

func TestAllocationBudgetDecide_ARefusedDecisionReportsTheTripTheFreshEnsureCreated(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", "stale", "Confirmed")
	expectApprovalChecks(m)
	expectBudgetYear(m, 2027)
	expectLive(m, 0)
	expectLine(m, true, false) // the line needs no approval any more
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, budget_line_id = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	expectTripInsert(m, nil)
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Approved", "TRV-2027-02-0001")...))
	m.travel.ExpectCommit()
	out, err := a.Decide(ctx(), "A0000000001",
		domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7,
			DecidedBy: "o@example.com"})
	if err != nil || out.Refused == "" || !out.TripCreated || out.JobNumber == nil || *out.JobNumber != "TRV-2027-02-0001" || out.Record.Status != "Approved" {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}

// --- durable notifications: one sender per state ---

func TestAllocationBudgetDecide_ALiveTripNobodyBacksClosesTheRequest(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Confirmed")
	expectLive(m, 1)
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Withdrawn", nil)...))
	m.travel.ExpectCommit()
	out, err := a.Decide(ctx(), "A0000000001",
		domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7,
			DecidedBy: "o@example.com"})
	if err != nil || out.Refused == "" || out.Record.Status != "Withdrawn" || out.TripCreated {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t)
}

func TestAllocationBudgetDecide_TheEntityTrustsTheCallersOverBudgetFlagOnly(t *testing.T) {
	withAllocationBudget(t, true)
	for _, c := range []struct {
		over       bool
		wantStatus string
		wantTrip   bool
	}{{false, "Approved", true}, {true, "PendingLeadership", false}} {
		a, m := newAllocationBudgetRepo(t)
		decideTx(m, "Pending", testFingerprint(), "Confirmed")
		expectApprovalChecks(m)
		m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, over_budget = ?")).
			WithArgs(append(append([]driver.Value{c.wantStatus, c.over, sqlmock.AnyArg(), "o@example.com"},
				anyArgs(snapshotArgCount)...), "o@example.com", "A0000000001", "Pending", 7)...).
			WillReturnResult(sqlmock.NewResult(0, 1))
		if c.wantTrip {
			expectTripInsert(m, "o@example.com")
		}
		m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
			WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow(c.wantStatus, nil)...))
		m.travel.ExpectCommit()
		out, err := a.Decide(ctx(), "A0000000001",
			domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7,
				DecidedBy: "o@example.com", OverBudget: c.over, Breakdown: &domain.BudgetBreakdown{OverBudget: true}})
		if err != nil || out.TripCreated != c.wantTrip || out.Record.Status != c.wantStatus {
			t.Errorf("overBudget=%v: out = %+v err = %v", c.over, out, err)
		}
		m.verify(t)
	}
}

// A decision carrying the stateKey of what the approver saw is refused (409, nothing changes) when the row has
// moved on, whether the read before the lock or the locked read shows it.
func TestAllocationBudgetDecide_AStateKeyOfAnotherStateIsRefused(t *testing.T) {
	withAllocationBudget(t, true)
	in := domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7,
		DecidedBy: "o@example.com", StateKey: "Pending#1"}
	// The row is already at Pending#1 here: the key matches, so only the locked read can refuse.
	a, m := newAllocationBudgetRepo(t)
	expectAB(m, "Pending", nil)
	m.travel.ExpectBegin()
	moved := abRow("Pending", nil)
	moved[len(moved)-3] = 2 // state_seq moved between the two reads (an edit restarted the row)
	expectLockedRow(m, moved)
	m.travel.ExpectRollback()
	if _, err := a.Decide(ctx(), "A0000000001", in); !isConflictErr(err) || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("locked read: err = %v, want the changed conflict", err)
	}
	m.verify(t)
	// Seen at the first read already: no transaction is opened.
	a, m = newAllocationBudgetRepo(t)
	expectAB(m, "Pending", nil)
	in.StateKey = "Pending#7"
	if _, err := a.Decide(ctx(), "A0000000001", in); !isConflictErr(err) || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("first read: err = %v, want the changed conflict", err)
	}
	m.verify(t)
}
