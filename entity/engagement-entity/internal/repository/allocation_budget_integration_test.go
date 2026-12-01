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

//go:build integration

package repository

// Real-MySQL tests of the approval boundary. They are NOT run by `go test ./...`: they need the build tag
// and a non-production database, and the user decides when and where.
//
//	ENTITY_IT_NON_PRODUCTION=this-is-not-production \
//	ENTITY_IT_DENY_PATTERN='<regexp of hosts and schemas that must never be used, e.g. prod>' \
//	ENTITY_IT_ALLOCATION_DSN='user:pass@tcp(host:3306)/allocation_db?parseTime=true' \
//	ENTITY_IT_TRAVEL_DSN='user:pass@tcp(host:3306)/travelapp?parseTime=true&clientFoundRows=true' \
//	ENTITY_IT_ALLOCATION_IDS='<id1>,<id2>,<id3>,<id4>' \   (confirmed, travel-required, in a budget year, no trip yet)
//	ENTITY_IT_LINE_ID=<an Active line of that year that requires approval> \
//	go test -tags integration -run TestIntegration -count=1 ./internal/repository
//
// What they touch: only the allocation_budget rows (and the trips and travel_budget rows linked to them) of the
// allocations named in ENTITY_IT_ALLOCATION_IDS; every reconciliation they run is scoped to those ids
// (AllocationIDs), never over the whole database. Their writes carry the actor integration-test and are removed
// afterwards; the allocation fields they change are restored.
// What they leave behind: audit rows (the audit trail is append-only) and the job numbers the trips consumed
// (the sequence does not go back). A test database is assumed; the tests refuse to run without
// ENTITY_IT_NON_PRODUCTION, refuse a DSN that looks like production, and refuse a DSN (host, user or schema)
// that matches ENTITY_IT_DENY_PATTERN, which is required.

import (
	"context"
	"database/sql"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

const itActor = "integration-test"

type itEnv struct {
	alloc, travel *sql.DB
	ids           []string
	line          int
	repo          *allocationRepo
	budget        *allocationBudgetRepo
}

func itSetup(t *testing.T) *itEnv {
	t.Helper()
	if os.Getenv("ENTITY_IT_NON_PRODUCTION") != "this-is-not-production" {
		t.Skip("set ENTITY_IT_NON_PRODUCTION=this-is-not-production to run against a non-production database")
	}
	allocDSN, travelDSN := os.Getenv("ENTITY_IT_ALLOCATION_DSN"), os.Getenv("ENTITY_IT_TRAVEL_DSN")
	for _, dsn := range []string{allocDSN, travelDSN} {
		// Any "prod" in the DSN is refused, "nonprod" and "non-prod" included: such a name is exactly where a
		// look-alike production host hides. ENTITY_IT_DENY_PATTERN below is the explicit list.
		if dsn == "" || strings.Contains(strings.ToLower(dsn), "prod") {
			t.Fatalf("refusing to run: the DSN is empty or contains \"prod\"")
		}
	}
	deny := os.Getenv("ENTITY_IT_DENY_PATTERN")
	if deny == "" {
		t.Fatal("refusing to run: ENTITY_IT_DENY_PATTERN (a regexp of hosts and schemas never to use) is required")
	}
	denyRe, err := regexp.Compile(deny)
	if err != nil {
		t.Fatalf("ENTITY_IT_DENY_PATTERN: %v", err)
	}
	for _, dsn := range []string{allocDSN, travelDSN} {
		if denyRe.MatchString(dsn) {
			t.Fatalf("refusing to run: a DSN matches ENTITY_IT_DENY_PATTERN")
		}
	}
	ids := strings.Split(os.Getenv("ENTITY_IT_ALLOCATION_IDS"), ",")
	line, _ := strconv.Atoi(os.Getenv("ENTITY_IT_LINE_ID"))
	if len(ids) < 4 || line == 0 {
		t.Fatal("ENTITY_IT_ALLOCATION_IDS needs four allocation ids and ENTITY_IT_LINE_ID a line id")
	}
	open := func(dsn string) *sql.DB {
		db, err := sql.Open("mysql", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	e := &itEnv{alloc: open(allocDSN), travel: open(travelDSN), ids: ids, line: line}
	e.repo = &allocationRepo{alloc: e.alloc, travel: e.travel}
	e.budget = &allocationBudgetRepo{r: e.repo}
	// The package flags are set for the test and put back in the cleanup, so one test never leaks into another.
	wasTables, wasApproval, wasAlloc, wasEnabled, wasFrom := HasBudgetTables(), HasBudgetApproval(), HasAllocationBudget(), BudgetsFlag(), BudgetsEffectiveFrom()
	t.Cleanup(func() {
		SetBudgetTables(wasTables)
		SetBudgetApproval(wasApproval)
		SetAllocationBudget(wasAlloc)
		SetBudgetsEnabled(wasEnabled)
		SetBudgetsEffectiveFrom(wasFrom)
	})
	SetBudgetTables(true)
	SetBudgetApproval(true)
	SetAllocationBudget(true)
	SetBudgetsEnabled(true)
	from := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	SetBudgetsEffectiveFrom(&from) // the named allocations are inside the feature whatever their added date
	// Before anything is touched: every named allocation must have NO budget row and NO live trip. A
	// row or a trip is somebody's data, and cleaning it up afterwards would destroy it.
	for _, id := range ids {
		if n, status := e.rows(t, id); n != 0 {
			t.Fatalf("refusing to run: allocation %s already has an allocation_budget row (%s)", id, status)
		}
		if n := e.liveTrips(t, id); n != 0 {
			t.Fatalf("refusing to run: allocation %s already has %d live trip(s)", id, n)
		}
	}
	t.Cleanup(func() {
		for _, id := range ids {
			e.clean(t, id)
		}
	})
	return e
}

// clean removes what a test wrote for an allocation: the budget row, and the trips and travel_budget rows linked to it.
// A failure is never ignored: it is reported with exactly what was left behind.
func (e *itEnv) clean(t *testing.T, id string) {
	t.Helper()
	ctx := context.Background()
	for _, q := range []string{
		`DELETE tb FROM travel_budget AS tb JOIN allocation_budget AS ab ON ab.job_number = tb.job_number WHERE ab.allocation_id = ? AND ab.updated_by = ?`,
		`DELETE t FROM travel AS t JOIN allocation_budget AS ab ON ab.job_number = t.job_number WHERE ab.allocation_id = ? AND ab.updated_by = ?`,
		`DELETE FROM allocation_budget WHERE allocation_id = ? AND updated_by = ?`,
	} {
		if _, err := e.travel.ExecContext(ctx, q, id, itActor); err != nil {
			t.Errorf("CLEANUP FAILED for allocation %s: %v; statement: %s; LEFT BEHIND: check allocation_budget, travel and travel_budget rows of this allocation", id, err, q)
		}
	}
	if n, status := e.rows(t, id); n != 0 {
		t.Errorf("CLEANUP INCOMPLETE: allocation %s still has an allocation_budget row (%s) the test did not delete (it was not written by %s)", id, status, itActor)
	}
}

func (e *itEnv) rows(t *testing.T, id string) (n int, status string) {
	t.Helper()
	if err := e.travel.QueryRow(`SELECT COUNT(*), COALESCE(MAX(status), '') FROM allocation_budget WHERE allocation_id = ?`, id).Scan(&n, &status); err != nil {
		t.Fatalf("reading the budget row of %s: %v", id, err)
	}
	return n, status
}

func (e *itEnv) liveTrips(t *testing.T, id string) int {
	t.Helper()
	var n int
	if err := e.travel.QueryRow(`SELECT COUNT(*) FROM travel WHERE allocation_id = ? AND COALESCE(status, '') != 'Cancelled'`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// seedPending inserts a Pending row (already marked as notified, so a running backend's sweep emails nobody) on the line for an allocation, with the allocation's current fingerprint.
func (e *itEnv) seedPending(t *testing.T, id string) {
	t.Helper()
	trip, ok, err := e.repo.allocationTrip(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("allocation %s must be confirmed and travel-required: ok=%v err=%v", id, ok, err)
	}
	if _, err := e.travel.Exec(`INSERT INTO allocation_budget (allocation_id, status, budget_year, budget_line_id, allocation_type_id, engagement_id,
			traveller_email, start_date, end_date, country, allocation_type, customer_name, added_by, updated_by, fingerprint,
			state_seq, notified_key)
		VALUES (?, 'Pending', (SELECT budget_year FROM budget_line WHERE id = ?), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 'Pending#1')`,
		id, e.line, e.line, intPtr(trip.allocationTypeID), trip.engagementID, trip.travellerEmail, trip.startDate, trip.endDate, trip.country,
		trip.engagementType, trip.customerName, itActor, itActor, tripFingerprint(trip)); err != nil {
		t.Fatal(err)
	}
}

// scoped is a reconciliation request limited to the named allocations.
func (e *itEnv) scoped() domain.BudgetReconcileRequest {
	return domain.BudgetReconcileRequest{UpdatedBy: itActor, AllocationIDs: e.ids}
}

func parallel(n int, f func(i int)) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			f(i)
		}(i)
	}
	close(start)
	wg.Wait()
}

// Two concurrent owner decisions: one wins, one trip at most.
func TestIntegrationTwoConcurrentDecisionsOneWins(t *testing.T) {
	e := itSetup(t)
	id := e.ids[0]
	e.seedPending(t, id)
	var mu sync.Mutex
	wins := 0
	parallel(2, func(i int) {
		_, err := e.budget.Decide(context.Background(), id,
			domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
				BudgetLineID: e.line, DecidedBy: itActor})
		if err == nil {
			mu.Lock()
			wins++
			mu.Unlock()
		}
	})
	if wins != 1 || e.liveTrips(t, id) != 1 {
		t.Fatalf("wins = %d, live trips = %d, want 1 and 1", wins, e.liveTrips(t, id))
	}
}

// An edit of the dates committed BEFORE the decision: the decision is refused (the approvers were asked about other
// dates), nothing is created, and the row is decided afresh.
func TestIntegrationEditBeforeDecisionIsRefused(t *testing.T) {
	e := itSetup(t)
	id := e.ids[1]
	e.seedPending(t, id)
	var start string
	if err := e.alloc.QueryRow(`SELECT DATE_FORMAT(start_date, '%Y-%m-%d') FROM allocation WHERE id = ?`, id).Scan(&start); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.alloc.Exec(`UPDATE allocation SET start_date = ? WHERE id = ?`, start, id) })
	if _, err := e.alloc.Exec(`UPDATE allocation SET start_date = DATE_ADD(start_date, INTERVAL 1 DAY) WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	out, err := e.budget.Decide(context.Background(), id,
		domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
			BudgetLineID: e.line, DecidedBy: itActor})
	if err != nil || out.Refused == "" || e.liveTrips(t, id) != 0 {
		t.Fatalf("out = %+v err = %v live trips = %d", out, err, e.liveTrips(t, id))
	}
}

// A decision racing an edit of the dates. Whichever wins, a trip that exists has the dates the approvers were shown,
// which is what the row's snapshot holds (the trip dates equal the allocation's dates when the edit came first; an
// edit AFTER the approval does not move the trip, by design: see "edit after final approval" in the design).
func TestIntegrationDecisionVersusEdit(t *testing.T) {
	e := itSetup(t)
	id := e.ids[1]
	e.seedPending(t, id)
	var start string
	if err := e.alloc.QueryRow(`SELECT DATE_FORMAT(start_date, '%Y-%m-%d') FROM allocation WHERE id = ?`, id).Scan(&start); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.alloc.Exec(`UPDATE allocation SET start_date = ? WHERE id = ?`, start, id) })
	parallel(2, func(i int) {
		if i == 0 {
			_, _ = e.budget.Decide(context.Background(), id,
				domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
					BudgetLineID: e.line, DecidedBy: itActor})
			return
		}
		_, _ = e.alloc.Exec(`UPDATE allocation SET start_date = DATE_ADD(start_date, INTERVAL 1 DAY) WHERE id = ?`, id)
		_, _ = e.repo.ensureAllocationBudget(context.Background(), id, itActor)
	})
	var tripStart, tripEnd, snapStart, snapEnd sql.NullString
	_ = e.travel.QueryRow(`SELECT DATE_FORMAT(MAX(start_date), '%Y-%m-%d'), DATE_FORMAT(MAX(end_date), '%Y-%m-%d') FROM travel
		WHERE allocation_id = ? AND COALESCE(status, '') != 'Cancelled'`, id).Scan(&tripStart, &tripEnd)
	_ = e.travel.QueryRow(`SELECT DATE_FORMAT(start_date, '%Y-%m-%d'), DATE_FORMAT(end_date, '%Y-%m-%d') FROM allocation_budget WHERE allocation_id = ?`, id).Scan(&snapStart, &snapEnd)
	if tripStart.Valid && (tripStart.String != snapStart.String || tripEnd.String != snapEnd.String) {
		t.Fatalf("trip %s..%s differs from what the approvers saw %s..%s", tripStart.String, tripEnd.String,
			snapStart.String, snapEnd.String)
	}
	if n, _ := e.rows(t, id); n != 1 {
		t.Fatalf("rows = %d", n)
	}
}

// A decision racing a cancel of the allocation (written straight to allocation_db, so nothing cancels a trip for
// it). Afterwards either the cancel won (no trip, the row Withdrawn) or the approval won (one live trip, the row
// Approved). The sweep never cancels that trip and never changes the Approved row: it only reports it.
func TestIntegrationDecisionVersusCancel(t *testing.T) {
	e := itSetup(t)
	id := e.ids[2]
	e.seedPending(t, id)
	var clearance string
	if err := e.alloc.QueryRow(`SELECT clearance_status FROM allocation WHERE id = ?`, id).Scan(&clearance); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.alloc.Exec(`UPDATE allocation SET clearance_status = ? WHERE id = ?`, clearance, id) })
	parallel(2, func(i int) {
		if i == 0 {
			_, _ = e.budget.Decide(context.Background(), id,
				domain.AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved",
					BudgetLineID: e.line, DecidedBy: itActor})
			return
		}
		_, _ = e.alloc.Exec(`UPDATE allocation SET clearance_status = 'Allocation Cancelled' WHERE id = ?`, id)
	})
	out, err := e.budget.Reconcile(context.Background(), e.scoped())
	if err != nil {
		t.Fatal(err)
	}
	_, status := e.rows(t, id)
	live := e.liveTrips(t, id)
	switch {
	case live == 0 && status == "Withdrawn":
		// The cancel won (the decision was refused and closed the row), or the sweep withdrew the open row.
	case live == 1 && status == "Approved" && out.NeedsAttention == 1:
		// The approval won: the trip stays, a person decides about it.
	default:
		t.Fatalf("live trips = %d, status = %s, reconcile = %+v", live, status, out)
	}
}

// Two ensure calls on the same new allocation: one row, at most one trip, exactly one reports Created.
func TestIntegrationTwoEnsureCallsOnANewAllocation(t *testing.T) {
	e := itSetup(t)
	id := e.ids[3]
	var mu sync.Mutex
	created := 0
	parallel(2, func(i int) {
		out, err := e.repo.ensureAllocationBudget(context.Background(), id, itActor)
		if err == nil && out != nil && out.Created {
			mu.Lock()
			created++
			mu.Unlock()
		}
	})
	if n, _ := e.rows(t, id); n != 1 || created != 1 || e.liveTrips(t, id) > 1 {
		t.Fatalf("rows = %d, created = %d, live trips = %d", n, created, e.liveTrips(t, id))
	}
}

// Two reconciliation passes at once: no duplicate row or trip.
func TestIntegrationTwoSweepsAtOnce(t *testing.T) {
	e := itSetup(t)
	parallel(2, func(i int) { _, _ = e.budget.Reconcile(context.Background(), e.scoped()) })
	for _, id := range e.ids {
		if n, _ := e.rows(t, id); n > 1 || e.liveTrips(t, id) > 1 {
			t.Fatalf("allocation %s: rows = %d, live trips = %d", id, n, e.liveTrips(t, id))
		}
	}
}

// --- the notification SQL ---

func (e *itEnv) claim(t *testing.T, id, claimID, key string) bool {
	t.Helper()
	ok, err := e.budget.ClaimNotification(context.Background(), id,
		domain.BudgetNotificationClaim{ClaimID: claimID, StateKey: key})
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// resetNotified makes the seeded state unsent, as it would be right after the entity moved the row there.
func (e *itEnv) resetNotified(t *testing.T, id string) {
	t.Helper()
	if _, err := e.travel.Exec(`UPDATE allocation_budget SET notified_key = NULL, confirm_notified_key = NULL, notify_claim = NULL, notify_claim_at = NULL WHERE allocation_id = ? AND updated_by = ?`, id, itActor); err != nil {
		t.Fatal(err)
	}
}

// Under concurrency exactly one claimant gets a state; done and release are keyed on the claim id.
func TestIntegrationNotificationClaimHasOneWinner(t *testing.T) {
	e := itSetup(t)
	id := e.ids[0]
	e.seedPending(t, id)
	e.resetNotified(t, id)
	var mu sync.Mutex
	winners := 0
	parallel(8, func(i int) {
		if e.claim(t, id, "it-claim-"+strconv.Itoa(i), "Pending#1") {
			mu.Lock()
			winners++
			mu.Unlock()
		}
	})
	if winners != 1 {
		t.Fatalf("winners = %d, want 1", winners)
	}
	var claimID string
	if err := e.travel.QueryRow(`SELECT notify_claim FROM allocation_budget WHERE allocation_id = ?`, id).Scan(&claimID); err != nil {
		t.Fatal(err)
	}
	// Done and release with another claim id change nothing.
	other := domain.BudgetNotificationClaim{ClaimID: "someone-else", StateKey: "Pending#1"}
	_ = e.budget.NotificationDone(context.Background(), id, other)
	_ = e.budget.ReleaseNotification(context.Background(), id, other)
	var notified sql.NullString
	var held sql.NullString
	_ = e.travel.QueryRow(`SELECT notified_key, notify_claim FROM allocation_budget WHERE allocation_id = ?`, id).Scan(&notified, &held)
	if notified.Valid || held.String != claimID {
		t.Fatalf("a foreign claim id changed the row: notified = %v claim = %v", notified, held)
	}
	// The holder's done records the state and frees the claim; the state cannot be claimed again.
	if err := e.budget.NotificationDone(context.Background(), id,
		domain.BudgetNotificationClaim{ClaimID: claimID, StateKey: "Pending#1"}); err != nil {
		t.Fatal(err)
	}
	if e.claim(t, id, "again", "Pending#1") {
		t.Fatal("a notified state was claimed again")
	}
}

// A claim older than the timeout can be taken over; a state that changed while claimed cannot be claimed under its old key.
func TestIntegrationNotificationTakeoverAndStateChange(t *testing.T) {
	e := itSetup(t)
	id := e.ids[0]
	e.seedPending(t, id)
	e.resetNotified(t, id)
	if !e.claim(t, id, "it-first", "Pending#1") || e.claim(t, id, "it-second", "Pending#1") {
		t.Fatal("the first claim must win and block the second")
	}
	if _, err := e.travel.Exec(`UPDATE allocation_budget SET notify_claim_at = DATE_SUB(NOW(), INTERVAL ? MINUTE) WHERE allocation_id = ?`, notifyClaimMinutes+1, id); err != nil {
		t.Fatal(err)
	}
	if !e.claim(t, id, "it-takeover", "Pending#1") {
		t.Fatal("a claim past the timeout must be taken over")
	}
	// The row moves on while claimed (its sequence changes): the old key can no longer be claimed.
	if _, err := e.travel.Exec(`UPDATE allocation_budget SET state_seq = state_seq + 1, notify_claim = NULL WHERE allocation_id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if e.claim(t, id, "it-stale", "Pending#1") || !e.claim(t, id, "it-fresh", "Pending#2") {
		t.Fatal("only the current state can be claimed")
	}
}

// --- the cutoff comparison and the phases of the sweep, always scoped to the named allocations ---

// Phase (a) looks only at allocations added at or after BUDGETS_EFFECTIVE_FROM: moved past the allocation's
// added date it finds nothing, moved before it the allocation is found (dry run: nothing is written).
func TestIntegrationCutoffBoundsPhaseA(t *testing.T) {
	e := itSetup(t)
	id := e.ids[3]
	var added time.Time
	if err := e.alloc.QueryRow(`SELECT added_date FROM allocation WHERE id = ?`, id).Scan(&added); err != nil {
		t.Skipf("added_date not readable as a time: %v", err)
	}
	req := e.scoped()
	req.DryRun = true
	for _, c := range []struct {
		from time.Time
		want int
	}{{added.Add(time.Hour), 0}, {added.Add(-time.Hour), 1}} {
		from := c.from.UTC()
		SetBudgetsEffectiveFrom(&from)
		out, err := e.budget.Reconcile(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if out.Missing < c.want || (c.want == 0 && out.Missing != 0) {
			t.Fatalf("cutoff %s, added %s: missing = %d, want %d", from, added, out.Missing, c.want)
		}
	}
	if n, _ := e.rows(t, id); n != 0 {
		t.Fatal("a dry run wrote a row")
	}
}

// Phase (b): re-read under the lock, the dry run, the cap and the abort threshold, on an allocation that is cancelled for the test.
func TestIntegrationPhaseBWithdrawsOnlyOpenRowsOfNonQualifyingAllocations(t *testing.T) {
	e := itSetup(t)
	id := e.ids[2]
	e.seedPending(t, id)
	// It qualifies: the re-read under the lock leaves the row alone.
	if closed, err := e.budget.withdrawOrphan(context.Background(), id, itActor); err != nil || closed {
		t.Fatalf("a qualifying allocation's row was closed: closed = %v err = %v", closed, err)
	}
	var clearance string
	if err := e.alloc.QueryRow(`SELECT clearance_status FROM allocation WHERE id = ?`, id).Scan(&clearance); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := e.alloc.Exec(`UPDATE allocation SET clearance_status = ? WHERE id = ?`, clearance, id); err != nil {
			t.Errorf("CLEANUP FAILED: allocation %s clearance_status must be put back to %q by hand: %v", id, clearance, err)
		}
	})
	if _, err := e.alloc.Exec(`UPDATE allocation SET clearance_status = 'Allocation Cancelled' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	req := e.scoped()
	req.DryRun = true
	if out, err := e.budget.Reconcile(context.Background(), req); err != nil || out.Withdrawn != 1 {
		t.Fatalf("dry run: out = %+v err = %v", out, err)
	}
	if _, status := e.rows(t, id); status != "Pending" {
		t.Fatalf("a dry run changed the row: %s", status)
	}
	lim := defaultReconcileLimits
	e.budget.limitsOverride = &lim
	t.Cleanup(func() { e.budget.limitsOverride = nil })
	lim.orphanAbove = 0
	if out, err := e.budget.Reconcile(context.Background(), e.scoped()); err != nil || !out.Aborted || out.Withdrawn != 0 {
		t.Fatalf("abort: out = %+v err = %v", out, err)
	}
	lim = defaultReconcileLimits
	lim.withdrawCap = 0
	if out, err := e.budget.Reconcile(context.Background(), e.scoped()); err != nil || !out.Capped || out.Withdrawn != 0 {
		t.Fatalf("cap: out = %+v err = %v", out, err)
	}
	lim = defaultReconcileLimits
	if out, err := e.budget.Reconcile(context.Background(),
		e.scoped()); err != nil || out.Withdrawn != 1 || out.NeedsAttention != 0 {
		t.Fatalf("real run: out = %+v err = %v", out, err)
	}
	if _, status := e.rows(t, id); status != "Withdrawn" {
		t.Fatalf("status = %s, want Withdrawn", status)
	}
}
