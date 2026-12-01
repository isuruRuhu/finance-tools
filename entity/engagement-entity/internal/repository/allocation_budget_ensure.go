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
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/audit"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

// The entity decides whether a budgeted allocation gets its trip now, waits for its owners, or has no line. For
// a budgeted allocation that outcome is read from the database inside the entity's own transaction: the
// allocation's type, budget_allocation_type_rule, the line of the budget year of the start date, its
// approval_required. Nothing a caller sends (a hold, a line, a cache) can change it. One input is trusted: on an
// OWNER approval, the caller's overBudget decides whether leadership must approve as well, because over-budget
// needs exchange rates the entity does not have (the backend computes it, and checks the leadership list). The
// allocation commits in allocation_db first, exactly as before the feature, and then one idempotent step
// (ensureAllocationBudget) runs in travelapp under a row lock. A reconciliation (Reconcile) repairs a crash
// between the two.

// budgetYearIn is the budget year holding date when budgets apply to this
// entity (flag on, tables present), nil otherwise.
func budgetYearIn(ctx context.Context, q budgetQueryer, date string) (*int, error) {
	if !BudgetsApply() {
		return nil, nil
	}
	return budgetYearOf2(ctx, q, date)
}

// governedYear is the budget year of the trip's start date when the FEATURE governs the allocation: budgets
// apply, a year holds the dates and the allocation was added at or after the go-live instant. nil
// otherwise. Every decision (ensure, a refused decision decided afresh, a line change) uses this one test.
func governedYear(ctx context.Context, q budgetQueryer, trip allocationTravelInput) (*int, error) {
	year, err := budgetYearIn(ctx, q, trip.startDate)
	if err != nil || year == nil || !allocatedAfterGoLive(trip.addedDate) {
		return nil, err
	}
	return year, nil
}

// budgetYearOf2 is the budget year holding date whatever the flag says (a decision on a
// row that exists must work with budgets switched off too).
func budgetYearOf2(ctx context.Context, q budgetQueryer, date string) (*int, error) {
	var yr sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT `+budgetYearOf, date).Scan(&yr); err != nil {
		return nil, fmt.Errorf("budget year: %w", err)
	}
	return nullInt(yr), nil
}

// evaluateLine is the type's line for the year and whether it needs approval:
// nil when the type has no Active line in that year. Approval required with no
// owner still needs approval (super admins decide).
func evaluateLine(ctx context.Context, q budgetQueryer, typeID *int, year int) (*int, bool, error) {
	if typeID == nil {
		return nil, false, nil
	}
	var (
		id    int
		needs bool
	)
	err := q.QueryRowContext(ctx, `SELECT l.id, l.approval_required = 1 FROM budget_allocation_type_rule AS r
		JOIN budget_line AS l ON l.code = r.line_code AND l.budget_year = ? AND l.status = 'Active'
		WHERE r.allocation_type_id = ? AND r.rule_kind = 'LINE' LIMIT 1`, year, *typeID).Scan(&id, &needs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("budget line of the type: %w", err)
	}
	return &id, needs, nil
}

// budgetNow is the clock of the go-live test of an allocation being created now (replaced by tests).
var budgetNow = time.Now

// budgetedPath reports whether a trip about to be created for the allocation
// goes through ensure instead of the original insert. That is so when a row of
// the allocation HOLDS it (an open row, a Rejected row, or an Approved row whose
// trip is live: a Withdrawn row holds nothing), or when budgets apply, the
// allocation was added at or after the go-live instant (added nil: just now) and
// a budget year holds its start date. Everything else is the unchanged upstream
// path. With budgets off a failing look-up is logged and the upstream path runs;
// with budgets on it fails the call.
func (r *allocationRepo) budgetedPath(ctx context.Context, allocationID, startDate string, added *string) (bool,
	error) {
	if !HasAllocationBudget() {
		return false, nil
	}
	fail := func(err error) (bool, error) {
		if BudgetsApply() {
			return false, err
		}
		log.Printf("budget path %s: budgets are off, the original path runs: %v", allocationID, err)
		return false, nil
	}
	var n int
	if err := r.travel.QueryRowContext(ctx, `SELECT COUNT(*) FROM allocation_budget AS ab WHERE ab.allocation_id = ?
		AND (ab.status IN (`+Placeholders(len(allocationBudgetOpen))+`) OR (ab.status = ? AND EXISTS (
			SELECT 1 FROM travel AS t WHERE t.allocation_id = ab.allocation_id AND COALESCE(t.status, '') != ?)))`,
		append(append([]any{allocationID}, Args(allocationBudgetOpen)...), domain.AllocationBudgetApproved,
			allocationTravelStatusCancelled)...).Scan(&n); err != nil {
		return fail(fmt.Errorf("allocation budget row: %w", err))
	}
	if n > 0 {
		return true, nil
	}
	if !BudgetsApply() {
		return false, nil
	}
	if added == nil {
		if from := BudgetsEffectiveFrom(); from == nil || budgetNow().Before(*from) {
			return false, nil
		}
	} else if !allocatedAfterGoLive(added) {
		return false, nil
	}
	if y, ok := calendarYear(startDate); ok {
		if err := rollOverYearIn(ctx, r.travel, y); err != nil {
			return fail(err)
		}
	}
	year, err := budgetYearIn(ctx, r.travel, startDate)
	if err != nil {
		return fail(err)
	}
	return year != nil, nil
}

// writeRowTx puts the row in a status on a line with the current inputs, earlier
// decisions cleared (the audit event keeps them).
func writeRowTx(ctx context.Context, tx *sql.Tx, id string, trip allocationTravelInput, status string, line *int,
	actor string, event string) error {
	t, err := audit.Track(ctx, tx, "allocation_budget", "allocation_id", `allocation_id = ?`, id)
	if err != nil {
		return err
	}
	args := append(append([]any{status, intPtr(line)}, snapshotArgs(trip)...), nullableActor(actor), id)
	if _, err := tx.ExecContext(ctx, `UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, budget_line_id = ?, `+snapshotSet+`, over_budget = 0,
			breakdown_json = NULL, owner_decided_by = NULL, owner_decided_at = NULL, leadership_decided_by = NULL,
			leadership_decided_at = NULL, rejected_stage = NULL, decision_reason = NULL, job_number = NULL,
			updated_by = ?, updated_at = NOW() WHERE allocation_id = ?`, args...); err != nil {
		return fmt.Errorf("allocationBudget.write: %w", err)
	}
	return t.Record(ctx, tx,
		audit.Event{Action: audit.StatusChange, EntityType: "allocation_budget", ParentType: "allocation",
			ParentID: id, Actor: actor, Metadata: map[string]any{"event": event}})
}

// refreshSnapshotTx stores the current inputs on a row that keeps its status.
func refreshSnapshotTx(ctx context.Context, tx *sql.Tx, id string, trip allocationTravelInput, status,
	actor string) error {
	t, err := audit.Track(ctx, tx, "allocation_budget", "allocation_id", `allocation_id = ?`, id)
	if err != nil {
		return err
	}
	args := append(snapshotArgs(trip), nullableActor(actor), id, status)
	if _, err := tx.ExecContext(ctx, `UPDATE allocation_budget SET `+snapshotSet+`, updated_by = ?, updated_at = NOW()
		WHERE allocation_id = ? AND status = ?`, args...); err != nil {
		return fmt.Errorf("allocationBudget.refresh: %w", err)
	}
	return t.Record(ctx, tx, audit.Event{Action: audit.Update, EntityType: "allocation_budget", ParentType: "allocation",
		ParentID: id, Actor: actor, Metadata: map[string]any{"event": "allocation_changed_snapshot_refreshed"}})
}

// ensureAllocationBudget is the idempotent step that decides a budgeted
// allocation. It takes a lock on the allocation's allocation_budget row
// (insert-if-absent, then SELECT ... FOR UPDATE), THEN reads the committed
// allocation under that lock, so what it decides is what is committed now, and
// applies the rules: create the trip, or Pending, or NoLine, or do nothing when
// the state already matches these inputs. Called twice, the second call changes
// nothing and reports Created = false. It returns nil when nothing applies.
//
// Nothing applies when: budgets are off and no open row exists (the lookups are
// then best effort and never fail the caller); the allocation was added before
// BUDGETS_EFFECTIVE_FROM; the allocation already has a live trip that no
// Approved row of ours stands behind (it is never given a new or advanced row);
// or no budget year holds its dates.
//
// An allocation that no longer qualifies (cancelled, inactive, no travel) closes
// its open row instead. Existing rows keep holding when budgets are switched
// off: a row is never released by this step, only decided afresh while budgets
// apply.
func (r *allocationRepo) ensureAllocationBudget(ctx context.Context, id,
	actor string) (*domain.AllocationBudgetDecision, error) {
	if !HasAllocationBudget() {
		return nil, nil
	}
	if !BudgetsApply() {
		// Budgets are off: only a row that is still open is maintained, and a failure of
		// this look-up is logged, never raised (the upstream path must not break).
		var n int
		if err := r.travel.QueryRowContext(ctx, `SELECT COUNT(*) FROM allocation_budget WHERE allocation_id = ?`, id).Scan(&n); err != nil {
			log.Printf("budget ensure %s: budgets are off and the budget row could not be read: %v", id, err)
			return nil, nil
		}
		if n == 0 {
			return nil, nil
		}
	}
	if err := r.rollOverFor(ctx, id); err != nil {
		return nil, err
	}
	a := &allocationBudgetRepo{r: r}
	var out *domain.AllocationBudgetDecision
	err := WithTx(ctx, r.travel, func(tx *sql.Tx) error {
		old, err := a.getWith(ctx, tx, id, true)
		if err != nil {
			return err
		}
		placeholder := false
		if old == nil {
			// Nothing to lock yet: look at the allocation to see whether a row is wanted at all.
			pre, qualifies, err := r.allocationTrip(ctx, id)
			if err != nil || !qualifies || !BudgetsApply() || !allocatedAfterGoLive(pre.addedDate) {
				return err
			}
			if year, err := budgetYearIn(ctx, tx, pre.startDate); err != nil || year == nil {
				return err
			}
			if live, err := liveTrip(ctx, tx, id); err != nil || live {
				return err
			}
			// Insert-if-absent as a closed row, then lock it: two callers on the same new
			// allocation serialise here and the second finds the first one's work.
			if _, err := tx.ExecContext(ctx, `INSERT IGNORE INTO allocation_budget (allocation_id, status, allocation_type_id, engagement_id,
					traveller_email, start_date, end_date, country, allocation_type, customer_name, added_by, updated_by, fingerprint)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, domain.AllocationBudgetWithdrawn, intPtr(pre.allocationTypeID),
				pre.engagementID, pre.travellerEmail, pre.startDate, pre.endDate, pre.country, pre.engagementType, pre.customerName,
				pre.addedBy, nullableActor(actor), tripFingerprint(pre)); err != nil {
				return fmt.Errorf("allocationBudget.ensure insert: %w", err)
			}
			if old, err = a.getWith(ctx, tx, id, true); err != nil {
				return fmt.Errorf("allocationBudget.ensure lock: %w", err)
			} else if old == nil {
				return errors.New("allocationBudget.ensure lock: the placeholder row is gone")
			}
			placeholder = true
		}
		// The allocation is read AFTER the lock: an edit committed while this call waited for
		// the lock is what gets decided.
		trip, qualifies, err := r.allocationTrip(ctx, id)
		if err != nil {
			return err
		}
		if !qualifies {
			if placeholder {
				return dropPlaceholder(ctx, tx, id) // the allocation changed under us: no row at all
			}
			if err := withdrawTx(ctx, tx, id, actor); err != nil {
				return err
			}
			out, err = a.read(ctx, tx, id, false, nil)
			return err
		}
		year, err := governedYear(ctx, tx, trip)
		if err != nil {
			return err
		}
		if placeholder && year == nil {
			// The re-read says the feature does not govern it (no year, before go-live): the placeholder
			// goes in the same transaction, so a row that should never exist cannot trigger the
			// cancelled-trip guard.
			return dropPlaceholder(ctx, tx, id)
		}
		out, err = a.applyEnsure(ctx, tx, old, trip, year, actor)
		return err
	})
	return out, err
}

// dropPlaceholder deletes the closed placeholder row this transaction inserted.
func dropPlaceholder(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM allocation_budget WHERE allocation_id = ? AND status = ? AND job_number IS NULL`,
		id, domain.AllocationBudgetWithdrawn); err != nil {
		return fmt.Errorf("allocationBudget.ensure drop placeholder: %w", err)
	}
	return nil
}

// applyEnsure is the state machine of ensure, on a locked row.
func (a *allocationBudgetRepo) applyEnsure(ctx context.Context, tx *sql.Tx, old *domain.AllocationBudget,
	trip allocationTravelInput, year *int, actor string) (*domain.AllocationBudgetDecision, error) {
	same := old.Fingerprint != "" && old.Fingerprint == tripFingerprint(trip)
	noop := func() (*domain.AllocationBudgetDecision, error) {
		return &domain.AllocationBudgetDecision{Record: *old}, nil
	}
	switch old.Status {
	case domain.AllocationBudgetRejected:
		// A rejection is final. The snapshot follows the edit, nothing reopens it.
		if !same {
			if err := refreshSnapshotTx(ctx, tx, old.AllocationID, trip, old.Status, actor); err != nil {
				return nil, err
			}
		}
		return a.read(ctx, tx, old.AllocationID, false, nil)
	case domain.AllocationBudgetPending, domain.AllocationBudgetPendingLeadership:
		if same {
			return noop()
		}
		fallthrough
	default:
		if year == nil {
			return noop() // nothing may be decided: no look-up needed
		}
		// A live trip that no Approved row stands behind (made on another path) is never
		// given a new or advanced row.
		if live, err := liveTrip(ctx, tx, old.AllocationID); err != nil || live {
			if err != nil {
				return nil, err
			}
			return noop()
		}
	case domain.AllocationBudgetApproved:
		live, err := liveTrip(ctx, tx, old.AllocationID)
		if err != nil {
			return nil, err
		}
		if live {
			return noop() // a second trip is never created
		}
		// The approved trip is gone: the approval is spent, decide afresh.
	}
	if year == nil {
		// Budgets are off for this entity or no year holds the dates: no new decision
		// may be made, and an existing row is not released.
		return noop()
	}
	line, needs, err := evaluateLine(ctx, tx, trip.allocationTypeID, *year)
	if err != nil {
		return nil, err
	}
	switch {
	case line == nil:
		if old.Status == domain.AllocationBudgetNoLine && same {
			return noop()
		}
		if err := writeRowTx(ctx, tx, old.AllocationID, trip, domain.AllocationBudgetNoLine, nil, actor,
			"ensure_no_line"); err != nil {
			return nil, err
		}
		return a.read(ctx, tx, old.AllocationID, true, nil)
	case needs:
		if err := writeRowTx(ctx, tx, old.AllocationID, trip, domain.AllocationBudgetPending, line, actor,
			"ensure_pending"); err != nil {
			return nil, err
		}
		return a.read(ctx, tx, old.AllocationID, true, nil)
	}
	// The line needs no approval: the trip is created now.
	if err := writeRowTx(ctx, tx, old.AllocationID, trip, domain.AllocationBudgetApproved, line, actor,
		"ensure_trip"); err != nil {
		return nil, err
	}
	row := *old
	row.BudgetLineID = line
	job, err := a.createTrip(ctx, tx, row, trip, "")
	if err != nil {
		return nil, err
	}
	return a.read(ctx, tx, old.AllocationID, true, &job)
}

// read is the outcome of a step: the row as it is now.
func (a *allocationBudgetRepo) read(ctx context.Context, tx *sql.Tx, id string, created bool,
	job *string) (*domain.AllocationBudgetDecision, error) {
	rec, err := a.getWith(ctx, tx, id, false)
	if err != nil {
		return nil, fmt.Errorf("allocationBudget read back: %w", err)
	} else if rec == nil {
		return nil, errors.New("allocationBudget read back: the row is gone")
	}
	return &domain.AllocationBudgetDecision{Record: *rec, Created: created, JobNumber: job, TripCreated: job != nil}, nil
}

// ChangeLine sets another line on a Rejected allocation: a super admin's act,
// checked by the backend. The line is validated against the budget year of the
// allocation's CURRENT start date. The flow restarts on it: Pending when it
// needs approval, else the trip is created. The rejection stays in the audit
// trail.
func (a *allocationBudgetRepo) ChangeLine(ctx context.Context, id string, lineID int,
	actor string) (domain.AllocationBudgetDecision, error) {
	none := domain.AllocationBudgetDecision{}
	notRejected := conflict("This allocation's budget was not rejected.")
	row, err := a.Get(ctx, id)
	if err != nil {
		return none, err
	}
	if row == nil {
		return none, ErrBudgetNotFound
	}
	if row.Status != domain.AllocationBudgetRejected {
		return none, notRejected
	}
	var out *domain.AllocationBudgetDecision
	var after error
	err = WithTx(ctx, a.r.travel, func(tx *sql.Tx) error {
		lock, err := a.getWith(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if lock == nil || lock.Status != domain.AllocationBudgetRejected {
			return notRejected
		}
		trip, ok, err := a.r.allocationTrip(ctx, id)
		if err != nil {
			return err
		}
		if !ok {
			if err := withdrawTx(ctx, tx, id, actor); err != nil {
				return err
			}
			after = conflict("The allocation changed, so no travel request was created.")
			return nil
		}
		year, err := governedYear(ctx, tx, trip)
		if err != nil {
			return err
		}
		if year == nil {
			after = conflict("No budget year holds the allocation's dates.")
			return nil
		}
		needs, err := lineApproval(ctx, tx, lineID, year)
		if err != nil {
			return err
		}
		status := domain.AllocationBudgetPending
		if !needs {
			status = domain.AllocationBudgetApproved
		}
		if err := writeRowTx(ctx, tx, id, trip, status, &lineID, actor, "budget_line_set_after_rejection"); err != nil {
			return err
		}
		var job *string
		if !needs {
			row := *lock
			row.BudgetLineID = &lineID
			j, err := a.createTrip(ctx, tx, row, trip, "")
			if err != nil {
				return err
			}
			job = &j
		}
		out, err = a.read(ctx, tx, id, true, job)
		return err
	})
	if err != nil {
		return none, err
	}
	if after != nil {
		return none, after
	}
	return *out, nil
}

// Decide applies one owner or leadership decision. Under the row lock it
// re-reads the COMMITTED allocation, so a decision can never race an edit or a
// cancel: an allocation that no longer qualifies is withdrawn and the decision
// refused, one that changed is refused and decided afresh (the owners are asked
// again), and only then is the decision applied.
func (a *allocationBudgetRepo) Decide(ctx context.Context, id string,
	in domain.AllocationBudgetDecisionRequest) (domain.AllocationBudgetDecision, error) {
	none := domain.AllocationBudgetDecision{}
	row, err := a.Get(ctx, id)
	if err != nil {
		return none, err
	}
	if row == nil {
		return none, ErrBudgetNotFound
	}
	expect, next := domain.AllocationBudgetPending, domain.AllocationBudgetApproved
	if in.Stage == domain.BudgetStageLeadership {
		expect = domain.AllocationBudgetPendingLeadership
	}
	switch {
	case in.Decision == domain.BudgetApprovalRejected:
		next = domain.AllocationBudgetRejected
	case in.Stage == domain.BudgetStageOwner && in.OverBudget:
		next = domain.AllocationBudgetPendingLeadership
	}
	notWaiting := conflict("This allocation is not waiting for that budget decision.")
	changed := conflict("This allocation changed. Review it again.")
	waiting := func(r *domain.AllocationBudget) bool {
		return r != nil && r.Status == expect && r.BudgetLineID != nil && *r.BudgetLineID == in.BudgetLineID
	}
	// The approver decides on what they were shown: another state of the row (an edit or a line change
	// restarted it) is refused, whatever its status is now.
	seen := func(r *domain.AllocationBudget) bool { return in.StateKey == "" || in.StateKey == r.StateKey }
	if !waiting(row) {
		return none, notWaiting
	}
	if !seen(row) {
		return none, changed
	}
	breakdown, err := json.Marshal(in.Breakdown)
	if err != nil {
		return none, fmt.Errorf("allocationBudget.Decide breakdown: %w", err)
	}
	var out domain.AllocationBudgetDecision
	var after error
	var refused *domain.AllocationBudgetDecision
	err = WithTx(ctx, a.r.travel, func(tx *sql.Tx) error {
		lock, err := a.getWith(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if !waiting(lock) {
			return notWaiting
		}
		if !seen(lock) {
			return changed
		}
		// No separation of duties: whoever the backend authorised may decide, the traveller included, and
		// the same person may decide both stages.
		var trip allocationTravelInput
		if in.Decision == domain.BudgetApprovalApproved {
			var ok bool
			if trip, ok, err = a.r.allocationTrip(ctx, id); err != nil {
				return err
			}
			if !ok {
				if err := withdrawTx(ctx, tx, id, in.DecidedBy); err != nil {
					return err
				}
				after = conflict("The allocation changed, so no travel request was created.")
				return nil
			}
			// A live trip that no Approved row backs (made on another path) cannot be given a second
			// one: the request is closed in this transaction (one audit entry) and refused clearly,
			// instead of failing and staying Pending for every approver.
			if live, err := liveTrip(ctx, tx, id); err != nil {
				return err
			} else if live {
				if _, err := withdrawStatusesTx(ctx, tx, id, in.DecidedBy, allocationBudgetOpenStates); err != nil {
					return err
				}
				if refused, err = a.read(ctx, tx, id, false, nil); err != nil {
					return err
				}
				after = conflict("A travel request already exists for this allocation, so this budget request was closed.")
				return nil
			}
			// The line must still be Active and of the allocation's year when the trip is created
			// (the amounts and the over-budget flag are the backend's, which the entity trusts).
			yr, err := budgetYearOf2(ctx, tx, trip.startDate)
			if err != nil {
				return err
			}
			if yr == nil {
				return conflict("No budget year holds the allocation's dates.")
			}
			if _, err := lineApproval(ctx, tx, in.BudgetLineID, yr); err != nil {
				return err
			}
			if lock.Fingerprint != "" && tripFingerprint(trip) != lock.Fingerprint {
				// Not what the approvers were asked about: refuse, and decide afresh so
				// the row can never be stuck (the owners are asked again).
				year, err := governedYear(ctx, tx, trip)
				if err != nil {
					return err
				}
				fresh, err := a.applyEnsure(ctx, tx, lock, trip, year, in.DecidedBy)
				if err != nil {
					return err
				}
				after = errAllocationChanged
				if fresh != nil {
					refused = fresh
				}
				return nil
			}
		}
		t, err := audit.Track(ctx, tx, "allocation_budget", "allocation_id", `allocation_id = ?`, id)
		if err != nil {
			return err
		}
		set, args := `status = ?, state_seq = state_seq + 1, over_budget = ?, breakdown_json = ?, updated_by = ?, updated_at = NOW()`,
			[]any{next, in.OverBudget || lock.OverBudget, string(breakdown), nullableActor(in.DecidedBy)}
		if in.Breakdown == nil {
			args[2] = nil
		}
		if in.Decision == domain.BudgetApprovalApproved {
			// The snapshot shown to approvers follows the allocation, display fields included.
			set += `, ` + snapshotSet
			args = append(args, snapshotArgs(trip)...)
		}
		if in.Stage == domain.BudgetStageLeadership {
			set += `, leadership_decided_by = ?, leadership_decided_at = NOW()`
		} else {
			set += `, owner_decided_by = ?, owner_decided_at = NOW()`
		}
		args = append(args, nullableActor(in.DecidedBy))
		if next == domain.AllocationBudgetRejected {
			set += `, rejected_stage = ?, decision_reason = ?`
			args = append(args, in.Stage, budgetNullable(in.Reason))
		}
		// The status and line check in the WHERE make a decision happen once.
		res, err := tx.ExecContext(ctx, `UPDATE allocation_budget SET `+set+` WHERE allocation_id = ? AND status = ? AND budget_line_id = ?`,
			append(args, id, expect, in.BudgetLineID)...)
		if err != nil {
			return fmt.Errorf("allocationBudget.Decide: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("allocationBudget.Decide rows: %w", err)
		}
		if n == 0 {
			return notWaiting
		}
		if err := t.Record(ctx, tx,
			audit.Event{Action: audit.StatusChange, EntityType: "allocation_budget", ParentType: "allocation",
				ParentID: id, Actor: in.DecidedBy, Metadata: map[string]any{"stage": in.Stage,
					"decision": in.Decision}}); err != nil {
			return err
		}
		if next == domain.AllocationBudgetApproved {
			lock.BudgetLineID = &in.BudgetLineID
			job, err := a.createTrip(ctx, tx, *lock, trip, in.DecidedBy)
			if err != nil {
				return err
			}
			out.JobNumber, out.TripCreated = &job, true
		}
		// Read in the same transaction, so the answer is the row this decision left (a cancellation that
		// follows cannot change it, and a failed read cannot hide a trip that was created).
		rec, err := a.getWith(ctx, tx, id, false)
		if err != nil {
			return fmt.Errorf("allocationBudget.Decide read back: %w", err)
		} else if rec == nil {
			return errors.New("allocationBudget.Decide read back: the row is gone")
		}
		out.Record = *rec
		return nil
	})
	if err != nil {
		return none, err
	}
	if after != nil {
		if refused != nil {
			// The row was decided afresh in the same transaction: report what that did, including a trip it created
			// and its job number.
			res := *refused
			res.Refused = after.Error()
			return res, nil
		}
		return none, after
	}
	return out, nil
}

// logReconcile reports a failure of one item without stopping the others.
func logReconcile(what, id string, err error) {
	log.Printf("budget reconcile: %s %s: %v", what, id, err)
}
