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
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

// --- go-live cutoff ---

func TestGoLive_OnlyAllocationsAddedAtOrAfterItAreInside(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	was := BudgetsEffectiveFrom()
	SetBudgetsEffectiveFrom(&from)
	t.Cleanup(func() { SetBudgetsEffectiveFrom(was) })
	for added, want := range map[string]bool{"2026-12-14 23:59:59": false, "2026-12-15 00:00:00": true, "2026-12-16": true,
		"2026-12-14T23:59:59Z": false, "garbage": false, "": false} {
		a := added
		if got := allocatedAfterGoLive(&a); got != want {
			t.Errorf("%q: got %v, want %v", added, got, want)
		}
	}
	if allocatedAfterGoLive(nil) {
		t.Error("an allocation without an added date is outside")
	}
	SetBudgetsEffectiveFrom(nil)
	a := "2030-01-01 00:00:00"
	if allocatedAfterGoLive(&a) {
		t.Error("without a go-live instant nothing is inside")
	}
}

func TestGoLive_ParseAndTheFlagNeedsIt(t *testing.T) {
	if _, err := ParseBudgetsEffectiveFrom(""); err == nil {
		t.Error("an empty value must not parse")
	}
	if _, err := ParseBudgetsEffectiveFrom("15 Dec 2026"); err == nil {
		t.Error("only RFC 3339 parses")
	}
	if tm, err := ParseBudgetsEffectiveFrom("2026-12-15T05:30:00+05:30"); err != nil || tm.Hour() != 0 || tm.Location() != time.UTC {
		t.Errorf("tm = %v err = %v", tm, err)
	}
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	if !BudgetsApply() {
		t.Fatal("flag, cutoff and tables: budgets apply")
	}
	SetBudgetsEffectiveFrom(nil)
	if BudgetsApply() {
		t.Error("without the go-live instant the budgets stay off")
	}
}

// --- the upstream path with budgets off, and what holds an allocation ---

// A Withdrawn row holds nothing: with the flag off the trip is created on the upstream path.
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

// Budgets off: a failing look-up is logged and the upstream path runs; budgets on: the call fails.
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

// An allocation added before the go-live instant never takes the budgeted path (no row holds it).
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

// No separation of duties at the entity: the traveller may decide their own trip and the owner who approved may
// decide the leadership stage (the backend has authorised them; the entity applies the decision).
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
		m.travel.ExpectCommit()
		m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
			WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Approved", "TRV-2027-02-0001")...))
		out, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: c.stage, Decision: "Approved", BudgetLineID: 7, DecidedBy: c.by})
		if err != nil || !out.TripCreated {
			t.Errorf("%s: out = %+v err = %v", c.stage, out, err)
		}
	}
}

// The line must still be Active and of the allocation's year when the trip is created.
func TestAllocationBudgetDecide_ALineThatIsNoLongerActiveIsRefused(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Confirmed")
	expectLive(m, 0)
	expectBudgetYear(m, 2027)
	m.travel.ExpectQuery(re("FROM budget_line AS l WHERE l.id = ?")).WillReturnRows(sqlmock.NewRows([]string{"n"}))
	m.travel.ExpectRollback()
	_, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7, DecidedBy: "o@example.com"})
	if !errors.As(err, new(*apierror.ValidationError)) {
		t.Fatalf("err = %v, want a validation error", err)
	}
}

// A refused decision reports what the fresh ensure did, including a trip it created and its job number.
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
	out, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7, DecidedBy: "o@example.com"})
	if err != nil || out.Refused == "" || !out.TripCreated || out.JobNumber == nil || *out.JobNumber != "TRV-2027-02-0001" || out.Record.Status != "Approved" {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}

// --- durable notifications: one sender per state ---

func TestNotification_OnlyOneCallerClaimsAState(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	claim := domain.BudgetNotificationClaim{ClaimID: "c1", StateKey: "Pending#3"}
	m.travel.ExpectExec(re("UPDATE allocation_budget SET notify_claim = ?, notify_claim_at = NOW() WHERE allocation_id = ? AND CONCAT(status, '#', state_seq) = ? AND COALESCE(notified_key, '') != ?")).
		WithArgs("c1", "A1", "Pending#3", "Pending#3", notifyClaimMinutes).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectExec(re("UPDATE allocation_budget SET notify_claim = ?")).WillReturnResult(sqlmock.NewResult(0, 0)) // the other pod
	if ok, err := a.ClaimNotification(ctx(), "A1", claim); err != nil || !ok {
		t.Fatalf("first: ok = %v err = %v", ok, err)
	}
	claim.ClaimID = "c2"
	if ok, err := a.ClaimNotification(ctx(), "A1", claim); err != nil || ok {
		t.Fatalf("second: ok = %v err = %v", ok, err)
	}
	m.verify(t)
}

// Done records the state under the claim; release gives the claim up so the sweep retries.
func TestNotification_DoneAndRelease(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	claim := domain.BudgetNotificationClaim{ClaimID: "c1", StateKey: "Pending#3"}
	m.travel.ExpectExec(re("SET notified_key = ?, notified_at = NOW(), notify_claim = NULL")).WithArgs("Pending#3", "A1", "c1").WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectExec(re("SET notify_claim = NULL, notify_claim_at = NULL WHERE allocation_id = ? AND notify_claim = ?")).WithArgs("A1", "c1").WillReturnResult(sqlmock.NewResult(0, 1))
	if err := a.NotificationDone(ctx(), "A1", claim); err != nil {
		t.Fatal(err)
	}
	if err := a.ReleaseNotification(ctx(), "A1", claim); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}

// The sweep sees rows whose current state was never emailed (a timed-out pass, a crash before the send,
// a refused decision whose inner ensure moved the state) and that nobody is sending.
func TestNotification_PendingListsUnsentStates(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	// Rows created before go-live that were never notified are marked, not emailed (cutoff 2026-01-01 here).
	m.travel.ExpectExec(re("UPDATE allocation_budget SET notified_key = CONCAT(status, '#', state_seq)")).
		WillReturnResult(sqlmock.NewResult(0, 2))
	m.travel.ExpectQuery(re("COALESCE(notified_key, '') != CONCAT(status, '#', state_seq) OR (status = ? AND job_number IS NOT NULL AND COALESCE(confirm_notified_key, '') != CONCAT(status, '#', state_seq))")).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Pending", nil)...))
	items, err := a.PendingNotifications(ctx(), 50, 60)
	if err != nil || len(items) != 1 || items[0].StateKey != "Pending#1" || items[0].NotifiedKey != "" {
		t.Fatalf("items = %+v err = %v", items, err)
	}
}

// The state key names status and sequence, and a sent state is read back as such.
func TestAllocationBudget_StateKeyAndNotifiedKey(t *testing.T) {
	row := abRow("Approved", "TRV-1")
	row[len(row)-2] = "Approved#1"
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(row...))
	withAllocationBudget(t, true)
	b, err := (&allocationBudgetRepo{r: m.repo}).Get(ctx(), "A0000000001")
	if err != nil || b == nil || b.StateKey != "Approved#1" || b.NotifiedKey != "Approved#1" {
		t.Fatalf("b = %+v err = %v", b, err)
	}
}

// --- Preparing ---

func TestSearch_AnAllocationWithoutRowOrTripIsPreparing(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	pre := updatePre("Confirmed")
	pre.Status = allocStr("Active")
	pre.AddedDate = allocStr("2026-11-01 10:20:30")
	expectBudgetYear(m, 2027)
	got, err := m.repo.preparingRefs(ctx(), []domain.AllocationRecord{pre}, map[string][]domain.AllocationTravelRef{}, map[string]*domain.AllocationBudgetRef{})
	if err != nil || got["A0000000001"] == nil || got["A0000000001"].Status != "Preparing" {
		t.Fatalf("got = %+v err = %v", got, err)
	}
	// With a trip, a row, or budgets off: not preparing.
	got, _ = m.repo.preparingRefs(ctx(), []domain.AllocationRecord{pre}, map[string][]domain.AllocationTravelRef{"A0000000001": {{}}}, nil)
	if len(got) != 0 {
		t.Errorf("an allocation with a trip is not preparing: %+v", got)
	}
	withBudgetsEnabled(t, false)
	if got, _ = m.repo.preparingRefs(ctx(), []domain.AllocationRecord{pre}, nil, nil); len(got) != 0 {
		t.Errorf("budgets off: %+v", got)
	}
	m.verify(t)
}

// --- legacy SetTripLine: a rejected allocation's line is final ---

func TestSetTripLine_ARejectedAllocationsLineIsFinal(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	r, tm, _ := newBudgetRepo(t, false)
	tm.ExpectBegin()
	tm.ExpectQuery(re("FROM allocation_budget AS ab JOIN travel AS t ON t.allocation_id = ab.allocation_id")).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	tm.ExpectRollback()
	line := 7
	if err := r.SetTripLine(ctx(), "TRV-1", nil, &line, "x@example.com"); !isConflictErr(err) {
		t.Fatalf("err = %v, want a conflict", err)
	}
}

// --- the flag-state endpoint ---

func TestBudgetsState_SaysWhatTheEntityApplies(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	if !BudgetsApply() || !BudgetsFlag() || BudgetsEffectiveFrom() == nil {
		t.Fatal("budgets must apply with the flag, the instant and the tables")
	}
	withBudgetsEnabled(t, false)
	if BudgetsApply() || BudgetsFlag() {
		t.Fatal("budgets must not apply with the flag off")
	}
}

// The confirmation of an Approved state has a marker of its own: claiming and finishing it touches only
// confirm_notified_key, so the decision email's marker is never reset by it, and the other way round.
func TestNotification_TheConfirmationHasItsOwnMarker(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectExec(re("COALESCE(confirm_notified_key, '') != ?")).
		WithArgs("c1", "A1", "Approved#3", "Approved#3:confirm", notifyClaimMinutes).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectExec(re("SET confirm_notified_key = ?, notified_at = NOW(), notify_claim = NULL")).
		WithArgs("Approved#3:confirm", "A1", "c1").WillReturnResult(sqlmock.NewResult(0, 1))
	claim := domain.BudgetNotificationClaim{ClaimID: "c1", StateKey: "Approved#3:confirm"}
	if ok, err := a.ClaimNotification(ctx(), "A1", claim); err != nil || !ok {
		t.Fatalf("ok = %v err = %v", ok, err)
	}
	if err := a.NotificationDone(ctx(), "A1", claim); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}

// A live trip that no Approved row backs: the approval cannot create a second one. The request is closed in
// the same transaction (one withdrawal) and refused clearly, never left Pending for every approver.
func TestAllocationBudgetDecide_ALiveTripNobodyBacksClosesTheRequest(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	decideTx(m, "Pending", testFingerprint(), "Confirmed")
	expectLive(m, 1)
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Withdrawn", nil)...))
	m.travel.ExpectCommit()
	out, err := a.Decide(ctx(), "A0000000001", domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7, DecidedBy: "o@example.com"})
	if err != nil || out.Refused == "" || out.Record.Status != "Withdrawn" || out.TripCreated {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t)
}

// The placeholder row of ensure is deleted in the same transaction when the re-read after the lock says the
// feature does not govern the allocation (before go-live here), so it cannot trigger the cancelled-trip guard.
func TestEnsure_ThePlaceholderIsDroppedWhenTheAllocationIsNotGoverned(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	m.travel.ExpectBegin()
	expectLockedRow(m, nil)
	expectAllocationRead(m, "Confirmed", "Yes") // pre-read: inside the go-live window
	expectBudgetYear(m, 2027)
	expectLive(m, 0)
	m.travel.ExpectExec(re("INSERT IGNORE INTO allocation_budget (")).WillReturnResult(sqlmock.NewResult(0, 1))
	expectLockedRow(m, abRow("Withdrawn", nil))
	// The post-lock read: the allocation was re-saved with no budget year holding its dates.
	expectAllocationRead(m, "Confirmed", "Yes")
	expectBudgetYear(m, nil)
	m.travel.ExpectExec(re("DELETE FROM allocation_budget WHERE allocation_id = ? AND status = ? AND job_number IS NULL")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
	if out, err := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "m@x.com"); err != nil || out != nil {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t)
}

// --- go-live by default: 1 January 2027, with the clock before and after it ---

// A new allocation is budgeted only once the clock has reached the go-live instant: before it the original
// path runs and no budget row is ever looked for or created.
func TestBudgetedPath_FollowsTheClockAroundGoLive(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	from, _ := ParseBudgetsEffectiveFrom("2027-01-01T00:00:00Z")
	SetBudgetsEffectiveFrom(from)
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
			expectBudgetYear(m, 2027)
		}
		if ok, err := m.repo.budgetedPath(ctx(), "A1", "2027-02-01", nil); err != nil || ok != c.want {
			t.Errorf("%s: ok = %v err = %v, want %v", c.now, ok, err, c.want)
		}
		m.verify(t)
	}
}

// An allocation added in 2026 is out of scope for good, even when its trip falls in 2027 and it is edited after
// go-live (the governed test compares the allocation's own added date, never the clock).
func TestGoLive_AnAllocationAddedBeforeItIsNeverGoverned(t *testing.T) {
	from, _ := ParseBudgetsEffectiveFrom("2027-01-01T00:00:00Z")
	was := BudgetsEffectiveFrom()
	SetBudgetsEffectiveFrom(from)
	t.Cleanup(func() { SetBudgetsEffectiveFrom(was) })
	for added, want := range map[string]bool{"2026-12-31 23:59:59": false, "2027-01-01 00:00:00": true} {
		a := added
		if got := allocatedAfterGoLive(&a); got != want {
			t.Errorf("%s: %v", added, got)
		}
	}
}

// The engagement roster carries the budget decision of each allocation (one query for the whole roster), the
// trip's budget approval, and Preparing for an allocation that should have a decision and has neither a row nor
// a trip: the same view as the allocation search.
func TestEngagementRoster_CarriesTheBudgetState(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	allocMock, travelMock, repo := engagementMocks(t)
	added := time.Date(2026, 10, 4, 16, 20, 0, 0, time.UTC)
	row := func(id string) []driver.Value {
		return []driver.Value{id, id + "@example.com", 3, "2027-02-01", "2027-02-05", nil, "Confirmed", "Yes", "mgr@example.com", added, nil, nil, nil, nil, "Active"}
	}
	allocMock.ExpectQuery(re(`FROM allocation AS a WHERE a.engagement_id = ? AND a.status = 'Active' ORDER BY a.id`)).WithArgs("E1").
		WillReturnRows(sqlmock.NewRows(engagementAllocCols).AddRow(row("A1")...).AddRow(row("A2")...).AddRow(row("A3")...))
	travelMock.ExpectQuery(re(`FROM travel AS t LEFT JOIN travel_budget AS b ON b.job_number = t.job_number WHERE t.allocation_id IN (?, ?, ?)`)).
		WillReturnRows(sqlmock.NewRows([]string{"job", "alloc", "email", "status", "approval"}).AddRow("TRV-1", "A1", "A1@example.com", "New", "Pending"))
	travelMock.ExpectQuery(re(`FROM allocation_budget WHERE allocation_id IN (?, ?, ?) AND status != ?`)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status", "line", "year", "reason", "by"}).AddRow("A2", "Pending", 7, 2027, nil, "mgr@example.com"))
	expectBudgetYearOn(travelMock, 2027) // A3: no row, no trip
	allocs, err := repo.Allocations(context.Background(), "E1", true)
	if err != nil || len(allocs) != 3 {
		t.Fatalf("allocs %v err %v", allocs, err)
	}
	if a := allocs[0]; a.TravelRequests[0].ApprovalStatus == nil || *a.TravelRequests[0].ApprovalStatus != "Pending" || a.Budget != nil {
		t.Errorf("A1 = %+v", a)
	}
	if allocs[1].Budget == nil || allocs[1].Budget.Status != "Pending" || *allocs[1].Budget.BudgetLineID != 7 {
		t.Errorf("A2 = %+v", allocs[1].Budget)
	}
	if allocs[2].Budget == nil || allocs[2].Budget.Status != "Preparing" {
		t.Errorf("A3 = %+v", allocs[2].Budget)
	}
	if err := travelMock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}

func expectBudgetYearOn(m sqlmock.Sqlmock, year any) {
	m.ExpectQuery(re("SELECT (SELECT y.budget_year FROM budget_year")).WillReturnRows(sqlmock.NewRows([]string{"y"}).AddRow(year))
}
