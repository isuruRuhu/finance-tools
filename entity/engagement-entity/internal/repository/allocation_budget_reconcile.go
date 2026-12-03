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
	"fmt"
	"log"
	"slices"
	"strconv"
	"sync"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

// reconcileLimits bound what one pass does: an unattended pass is slow and small on purpose, the next pass continues.
// page is how many rows a pass reads at a time; max is how many items of work (an ensure, a withdrawal) one phase
// may do; ensureCap and withdrawCap cap the CHANGES per pass and attemptCap the ensures tried; orphanAbove is the
// number of orphan open rows above which phase (b) refuses to act, because that many at once points at a broken read
// of the allocations, not at real orphans.
type reconcileLimits struct{ page, max, ensureCap, attemptCap, withdrawCap, orphanAbove int }

// defaultReconcileLimits are the limits of a running entity. Tests set allocationBudgetRepo.limitsOverride instead
// of changing them.
var defaultReconcileLimits = reconcileLimits{page: 500, max: 20000, ensureCap: 50, attemptCap: 500, withdrawCap: 50,
	orphanAbove: 200}

// limits are the limits this repository uses.
func (a *allocationBudgetRepo) limits() reconcileLimits {
	if a.limitsOverride != nil {
		return *a.limitsOverride
	}
	return defaultReconcileLimits
}

// qualifyingClearance are the clearance statuses that get a trip.
var qualifyingClearance = []string{domain.AllocationClearanceConfirmed, domain.AllocationClearanceConfirmedVisaPending}

// Reconcile repairs what a crash or a failure left behind, idempotently and
// safely on several pods (every step is ensureAllocationBudget or a conditional
// update). It NEVER cancels a trip and never changes an Approved row.
//
//	(a) confirmed, travel-required allocations added at or after the go-live
//	    instant whose start date is in a budget year and that have neither a
//	    travel row nor an allocation_budget row (the process died after the
//	    allocation committed): ensure them.
//	(b) OPEN rows (NoLine, Pending, PendingLeadership) whose allocation no longer
//	    exists or qualifies are withdrawn, after taking the row lock and reading
//	    the committed allocation again under it. An Approved row in that state is
//	    only reported (one error line with the allocation id and job number), a
//	    person decides about the trip. Rejected rows are never touched.
//	(c) NoLine rows are evaluated again: the type may have a line now.
//
// AllocationTypeID > 0 runs (c) for that type only; AllocationIDs limits all
// phases to those allocations. DryRun counts what would be done and writes
// nothing. Every phase pages through the rows with a keyset (id greater than the
// last one), so rows behind a stuck page are not starved; at most
// p.lim.ensureCap ensures and p.lim.withdrawCap withdrawals happen per pass.
func (a *allocationBudgetRepo) Reconcile(ctx context.Context,
	in domain.BudgetReconcileRequest) (domain.BudgetReconcile, error) {
	out := domain.BudgetReconcile{Results: []domain.AllocationBudgetDecision{}, DryRun: in.DryRun}
	if !HasBudgetTables() {
		return out, ErrBudgetNoTables
	}
	if !BudgetsApply() {
		return out, nil
	}
	if !in.DryRun && len(in.AllocationIDs) == 0 && in.AllocationTypeID == 0 {
		// A write belongs here, in the POST, never in the read-only list of pending notifications.
		a.markStaleNotified(ctx)
	}
	p := &reconcilePass{a: a, in: in, out: &out, lim: a.limits()}
	p.ensures = p.lim.ensureCap
	p.cursors = a.cursors()
	if in.AllocationTypeID == 0 {
		if err := p.missing(ctx); err != nil {
			return out, err
		}
		if err := p.orphans(ctx); err != nil {
			return out, err
		}
	}
	p.attempts = 0 // (c) has its own attempt budget: rows (a) keeps failing on cannot starve the NoLine repairs
	if err := p.noLine(ctx); err != nil {
		return out, err
	}
	if out.Missing+out.Evaluated+out.Withdrawn+out.NeedsAttention+out.Failed > 0 || out.Capped || out.Aborted {
		// Quiet when there is nothing to report (every pass before go-live, and most after it).
		log.Printf("budget reconcile: dryRun=%t missing=%d evaluated=%d withdrawn=%d needsAttention=%d failed=%d capped=%t aborted=%t",
			out.DryRun, out.Missing, out.Evaluated, out.Withdrawn, out.NeedsAttention, out.Failed, out.Capped, out.Aborted)
	}
	return out, nil
}

// reconcilePass is the state of one pass: where it writes and what is left of its caps.
type reconcilePass struct {
	a   *allocationBudgetRepo
	in  domain.BudgetReconcileRequest
	out *domain.BudgetReconcile
	// ensures is what is left of the cap on CHANGES (an ensure that wrote nothing costs none of it, so
	// rows that stay as they are, such as NoLine rows whose type still has no line, never starve later
	// ones); attempts counts every ensure tried in the current phase, and its own cap bounds that phase's time.
	ensures, attempts int
	lim               reconcileLimits
	cursors           *reconcileCursors
}

// reconcileCursors is where each phase stopped the last time a cap ended a pass of this pod: the next
// pass continues from there, so work beyond a cap is reached, not starved. In memory, per pod: a restart
// starts from the beginning, which only repeats idempotent work.
type reconcileCursors struct {
	mu   sync.Mutex
	last map[string]string
}

// get is the saved position of a reconcile phase, "" when it has none.
func (c *reconcileCursors) get(k string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last[k]
}

// set saves the position of a reconcile phase; an empty value forgets it.
func (c *reconcileCursors) set(k, v string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == nil {
		c.last = map[string]string{}
	}
	if v == "" {
		delete(c.last, k)
		return
	}
	c.last[k] = v
}

// scopedPass reports whether the pass is a full one: only those use and move the cursors.
func (p *reconcilePass) scopedPass() bool {
	return p.in.DryRun || len(p.in.AllocationIDs) > 0 || p.in.AllocationTypeID > 0
}

// ensure runs ensure for one allocation and keeps what it changed. It reports
// false when the pass has no ensures left.
func (p *reconcilePass) ensure(ctx context.Context, id string, counter *int, expect ...string) bool {
	if p.ensures <= 0 || p.attempts >= p.lim.attemptCap {
		p.out.Capped = true
		return false
	}
	p.attempts++
	if p.in.DryRun {
		p.ensures--
		*counter++
		return true
	}
	res, err := p.a.r.ensureAllocationBudget(ctx, id, p.in.UpdatedBy, expect...)
	if err != nil {
		logReconcile("ensure", id, err)
		p.out.Failed++
		return true
	}
	if res != nil && res.Created {
		p.ensures--
		*counter++
		p.out.Results = append(p.out.Results, *res)
	}
	return true
}

// inScope narrows a query to the requested allocation ids.
func (p *reconcilePass) inScope(column string) (string, []any) {
	if len(p.in.AllocationIDs) == 0 {
		return ``, nil
	}
	return ` AND ` + column + ` IN (` + Placeholders(len(p.in.AllocationIDs)) + `)`, Args(p.in.AllocationIDs)
}

// missing is (a).
func (p *reconcilePass) missing(ctx context.Context) error {
	from := BudgetsEffectiveFrom()
	if from == nil {
		return nil
	}
	a := p.a
	rows, err := a.r.travel.QueryContext(ctx, `SELECT CONCAT(budget_year, '-01-01'), CONCAT(budget_year, '-12-31') FROM budget_line GROUP BY budget_year ORDER BY budget_year`)
	if err != nil {
		return fmt.Errorf("reconcile years: %w", err)
	}
	type span struct{ from, to string }
	var years []span
	for rows.Next() {
		var y span
		if err := rows.Scan(&y.from, &y.to); err != nil {
			rows.Close()
			return fmt.Errorf("reconcile years scan: %w", err)
		}
		years = append(years, y)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	// A year without lines up to the rollover limit is looked at too: ensure rolls it over before
	// it decides, so an allocation moved into such a year is not left without a decision.
	if len(years) > 0 {
		last, _ := strconv.Atoi(years[len(years)-1].from[:4])
		for y := last + 1; y <= budgetNow().UTC().Year()+BudgetYearMaxAhead; y++ {
			years = append(years, span{fmt.Sprintf("%d-01-01", y), fmt.Sprintf("%d-12-31", y)})
		}
	}
	scope, scopeArgs := p.inScope("a.id")
	for _, y := range years {
		ckey := "a:" + y.from
		last, done := "", 0
		if !p.scopedPass() {
			last = p.cursors.get(ckey)
		}
		attempted := last // a cap that stops before any attempt keeps where this pass began
		for done < p.lim.max {
			cand, err := a.r.alloc.QueryContext(ctx, `SELECT a.id, a.engagement_id, a.email FROM allocation AS a
				WHERE a.id > ? AND a.status = 'Active' AND a.isTravelRequired = 'Yes' AND a.clearance_status IN (?, ?)
					AND DATE(a.start_date) BETWEEN ? AND ? AND a.added_date >= ?`+scope+` ORDER BY a.id LIMIT ?`,
				append(append([]any{last, qualifyingClearance[0], qualifyingClearance[1], y.from, y.to,
					from.Format("2006-01-02 15:04:05")},
					scopeArgs...), p.lim.page)...)
			if err != nil {
				return fmt.Errorf("reconcile candidates: %w", err)
			}
			var ids []string
			n := 0
			for cand.Next() {
				var id, eng, email string
				if err := cand.Scan(&id, &eng, &email); err != nil {
					cand.Close()
					return fmt.Errorf("reconcile candidates scan: %w", err)
				}
				n++
				last = id
				if !domain.AllocationIsDefault(eng) && !allocationIsPartner(email) {
					ids = append(ids, id)
				}
			}
			err = cand.Err()
			cand.Close()
			if err != nil {
				return err
			}
			missing, err := a.withoutTripOrRow(ctx, ids)
			if err != nil {
				return err
			}
			for _, id := range missing {
				done++
				if !p.ensure(ctx, id, &p.out.Missing) {
					if !p.scopedPass() {
						p.cursors.set(ckey, attempted) // continue after the last one tried
					}
					return nil
				}
				attempted = id
			}
			if n < p.lim.page {
				break
			}
		}
		if !p.scopedPass() {
			p.cursors.set(ckey, "") // the whole year was seen: start again next time
		}
	}
	return nil
}

// withoutTripOrRow keeps the ids that have no travel row (any status: a trip
// cancelled on purpose is not missing) and no allocation_budget row.
func (a *allocationBudgetRepo) withoutTripOrRow(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	has := map[string]bool{}
	for _, q := range []string{
		`SELECT allocation_id FROM allocation_budget WHERE allocation_id IN (` + Placeholders(len(ids)) + `)`,
		`SELECT DISTINCT allocation_id FROM travel WHERE allocation_id IN (` + Placeholders(len(ids)) + `)`,
	} {
		rows, err := a.r.travel.QueryContext(ctx, q, Args(ids)...)
		if err != nil {
			return nil, fmt.Errorf("reconcile existing: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, fmt.Errorf("reconcile existing scan: %w", err)
			}
			has[id] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	var out []string
	for _, id := range ids {
		if !has[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

// orphan is a row whose allocation looked gone or unqualified in a page read.
type orphan struct{ id, status, job string }

// orphans is (b). It first collects the candidates, then refuses to act when
// there are suspiciously many, then re-checks each one under its row lock.
func (p *reconcilePass) orphans(ctx context.Context) error {
	a := p.a
	statuses := append(append([]string{}, allocationBudgetOpenStates...), domain.AllocationBudgetApproved)
	scope, scopeArgs := p.inScope("allocation_id")
	var found []orphan
	last := ""
	if !p.scopedPass() {
		last = p.cursors.get("b") // continue where the last full pass stopped
	}
	exhausted := false
	for scanned := 0; scanned < p.lim.max; {
		rows, err := a.r.travel.QueryContext(ctx, `SELECT allocation_id, status, COALESCE(job_number, '') FROM allocation_budget
			WHERE allocation_id > ? AND status IN (`+Placeholders(len(statuses))+`)`+scope+` ORDER BY allocation_id LIMIT ?`,
			append(append(append([]any{last}, Args(statuses)...), scopeArgs...), p.lim.page)...)
		if err != nil {
			return fmt.Errorf("reconcile rows: %w", err)
		}
		var page []orphan
		for rows.Next() {
			var r orphan
			if err := rows.Scan(&r.id, &r.status, &r.job); err != nil {
				rows.Close()
				return fmt.Errorf("reconcile rows scan: %w", err)
			}
			page = append(page, r)
			last = r.id
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		scanned += len(page)
		if len(page) == 0 {
			exhausted = true
			break
		}
		ids := make([]string, len(page))
		for i, r := range page {
			ids[i] = r.id
		}
		ok := map[string]bool{}
		live, err := a.r.alloc.QueryContext(ctx, `SELECT id FROM allocation WHERE id IN (`+Placeholders(len(ids))+`)
			AND status = 'Active' AND isTravelRequired = 'Yes' AND clearance_status IN (?, ?)`,
			append(Args(ids), qualifyingClearance[0], qualifyingClearance[1])...)
		if err != nil {
			return fmt.Errorf("reconcile allocations: %w", err)
		}
		for live.Next() {
			var id string
			if err := live.Scan(&id); err != nil {
				live.Close()
				return fmt.Errorf("reconcile allocations scan: %w", err)
			}
			ok[id] = true
		}
		err = live.Err()
		live.Close()
		if err != nil {
			return err
		}
		for _, r := range page {
			if !ok[r.id] {
				found = append(found, r)
			}
		}
		if len(page) < p.lim.page {
			exhausted = true
			break
		}
	}
	if !p.scopedPass() {
		if exhausted {
			p.cursors.set("b", "")
		} else {
			// The scan cap stopped it: say so, and the next pass continues after the last row seen.
			p.cursors.set("b", last)
			p.out.Capped = true
		}
	}
	// An Approved row needs a person only while its trip is really live; one without a live trip is stale and said nothing.
	kept := found[:0]
	unchecked := false // a row whose live trip could not be read is unknown, not cleared
	for _, o := range found {
		if o.status == domain.AllocationBudgetApproved {
			live, err := liveTrip(ctx, a.r.travel, o.id)
			if err != nil {
				logReconcile("live trip", o.id, err)
				p.out.Failed++
				unchecked = true
				continue
			}
			if !live {
				continue
			}
		}
		kept = append(kept, o)
	}
	found = kept
	open := 0
	for _, o := range found {
		if o.status != domain.AllocationBudgetApproved {
			open++ // only open orphans count against the threshold: Approved ones are never acted on
		}
	}
	// The list of rows needing attention is complete only after a pass that scanned every row and read every
	// live trip: after a capped pass it holds just the rows reached, and updating from it would log the others as
	// cleared and then log them again on the next pass.
	if len(p.in.AllocationIDs) == 0 && !p.in.DryRun && exhausted && !unchecked {
		cur := map[string]string{}
		for _, o := range found {
			if o.status == domain.AllocationBudgetApproved {
				cur[o.id] = o.job
			}
		}
		a.attention.update(cur)
	}
	if open > p.lim.orphanAbove {
		p.out.Aborted = true
		p.out.AbortReason = fmt.Sprintf("%d open orphan rows found, more than %d", open, p.lim.orphanAbove)
		log.Printf("ERROR: budget reconcile: %s: phase (b) did nothing; check the allocation database before trusting it",
			p.out.AbortReason)
		return nil
	}
	withdrawals := p.lim.withdrawCap
	for _, o := range found {
		if o.status == domain.AllocationBudgetApproved {
			// The trip is a person's to decide about: never cancelled, never touched here. It is
			// logged once per process (attentionLog), counted on every pass.
			p.out.NeedsAttention++
			continue
		}
		if withdrawals <= 0 {
			p.out.Capped = true
			break
		}
		if p.in.DryRun {
			withdrawals--
			p.out.Withdrawn++
			continue
		}
		closed, err := a.withdrawOrphan(ctx, o.id, p.in.UpdatedBy)
		if err != nil {
			logReconcile("close", o.id, err)
			p.out.Failed++
			continue
		}
		if closed {
			withdrawals--
			p.out.Withdrawn++
		}
	}
	return nil
}

// withdrawOrphan closes the OPEN row of an allocation (Withdrawn, or Rejected when the allocation shows a budget
// rejection that never reached the row), under the row lock and only
// if the committed allocation still does not qualify. It reports whether this
// call closed the row (false: someone else did, or the allocation qualifies).
func (a *allocationBudgetRepo) withdrawOrphan(ctx context.Context, id, actor string) (bool, error) {
	closed := false
	err := WithTx(ctx, a.r.travel, func(tx *sql.Tx) error {
		row, err := a.getWith(ctx, tx, id, true)
		if err != nil || row == nil || !slices.Contains(allocationBudgetOpenStates, row.Status) {
			return err
		}
		pre, err := a.r.Get(ctx, id)
		if err != nil || allocationQualifiesRecord(pre) {
			return err
		}
		// A budget rejection whose allocation side committed but whose row did not: finish it as Rejected,
		// so the allocation and the row agree. Anything else that no longer qualifies is withdrawn.
		if stage, reason, ok := budgetRejectionOf(pre, row.Status); ok {
			closed, err = finishRejectionTx(ctx, tx, id, actor, row.Status, stage, reason)
			return err
		}
		closed, err = withdrawStatusesTx(ctx, tx, id, actor, allocationBudgetOpenStates)
		return err
	})
	return closed, err
}

// noLine is (c).
func (p *reconcilePass) noLine(ctx context.Context) error {
	a := p.a
	scope, scopeArgs := p.inScope("allocation_id")
	last := ""
	if !p.scopedPass() {
		last = p.cursors.get("c")
	}
	attempted := last // a cap that stops before any attempt keeps where this pass began
	for done := 0; done < p.lim.max; {
		q := `SELECT allocation_id FROM allocation_budget WHERE allocation_id > ? AND status = ?`
		args := []any{last, domain.AllocationBudgetNoLine}
		if p.in.AllocationTypeID > 0 {
			q += ` AND allocation_type_id = ?`
			args = append(args, p.in.AllocationTypeID)
		}
		rows, err := a.r.travel.QueryContext(ctx, q+scope+` ORDER BY allocation_id LIMIT ?`, append(append(args, scopeArgs...), p.lim.page)...)
		if err != nil {
			return fmt.Errorf("reconcile no line: %w", err)
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return fmt.Errorf("reconcile no line scan: %w", err)
			}
			ids = append(ids, id)
			last = id
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, id := range ids {
			done++
			if !p.ensure(ctx, id, &p.out.Evaluated, domain.AllocationBudgetNoLine) {
				if !p.scopedPass() {
					p.cursors.set("c", attempted)
				}
				return nil
			}
			attempted = id
		}
		if len(ids) < p.lim.page {
			break
		}
	}
	if !p.scopedPass() {
		p.cursors.set("c", "")
	}
	return nil
}

// attentionLog logs each Approved orphan once per process, and once more when it clears, instead of one
// error per row per pod every pass.
type attentionLog struct {
	mu   sync.Mutex
	seen map[string]bool
}

// update compares the orphans found now (allocation id to job number) with those already logged.
func (l *attentionLog) update(current map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	for id, job := range current {
		if !l.seen[id] {
			l.seen[id] = true
			log.Printf("ERROR: budget reconcile: needs attention: allocation %s no longer qualifies but its approved trip %s is live", id, job)
		}
	}
	for id := range l.seen {
		if _, still := current[id]; !still {
			delete(l.seen, id)
			log.Printf("budget reconcile: allocation %s no longer needs attention", id)
		}
	}
}
