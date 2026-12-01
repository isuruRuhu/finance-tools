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
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/audit"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

// AllocationBudgetRepository reads and writes the budget decision of an
// allocation (travelapp.allocation_budget) and creates the trip when the
// budget is approved, by the same code the confirmation path uses.
type AllocationBudgetRepository interface {
	// List returns rows by status, newest first (oldest start first for open ones).
	List(ctx context.Context, f domain.AllocationBudgetFilter) ([]domain.AllocationBudget, int, error)
	// Get returns nil when the allocation has no row.
	Get(ctx context.Context, allocationID string) (*domain.AllocationBudget, error)
	// Decide applies one decision (see AllocationBudgetDecisionRequest). A decision
	// that cannot apply is a ConflictError and changes nothing.
	Decide(ctx context.Context, allocationID string,
		in domain.AllocationBudgetDecisionRequest) (domain.AllocationBudgetDecision, error)
	// ChangeLine sets another line on a Rejected row (a super admin's act, the
	// backend checks) and restarts the flow on it: Pending when the line needs
	// approval, else the trip is created. The rejection stays in the audit trail.
	ChangeLine(ctx context.Context, allocationID string, lineID int, actor string) (domain.AllocationBudgetDecision, error)
	// PendingNotifications lists rows whose current state has not been emailed, is not being
	// sent and has been that way for at least graceSeconds (the inline sender goes first).
	PendingNotifications(ctx context.Context, limit, graceSeconds int) ([]domain.AllocationBudget, error)
	// ClaimNotification makes the caller the one sender of the state's email: true for one
	// caller only, and only while the state is current and unsent. A claim older than ten
	// minutes can be taken over.
	ClaimNotification(ctx context.Context, allocationID string, in domain.BudgetNotificationClaim) (bool, error)
	// NotificationDone records that the claimed state was emailed.
	NotificationDone(ctx context.Context, allocationID string, in domain.BudgetNotificationClaim) error
	// ReleaseNotification gives the claim up after a failed send, so the sweep retries.
	ReleaseNotification(ctx context.Context, allocationID string, in domain.BudgetNotificationClaim) error
	// Reconcile repairs what a crash or a failure left behind (see Reconcile in the design).
	Reconcile(ctx context.Context, in domain.BudgetReconcileRequest) (domain.BudgetReconcile, error)
	LeadershipApprovers(ctx context.Context) ([]string, error)
	SaveLeadershipApprovers(ctx context.Context, emails []string, actor string) error
}

// allocationBudgetRepo is the SQL of allocation_budget: decisions, notifications and the reconciliation, over both pools.
type allocationBudgetRepo struct {
	r *allocationRepo
	// cur is where this pod's reconciliation phases stopped when a cap ended a pass.
	cur reconcileCursors
	// limitsOverride replaces the reconcile limits in tests.
	limitsOverride *reconcileLimits
	// attention remembers the Approved orphans already logged, so each is logged once per process.
	attention attentionLog
}

// cursors are the saved positions of this pod's reconcile phases.
func (a *allocationBudgetRepo) cursors() *reconcileCursors { return &a.cur }

// NewAllocationBudgetRepository constructs an AllocationBudgetRepository over
// the allocation_db and travelapp pools.
func NewAllocationBudgetRepository(alloc, travel *sql.DB) AllocationBudgetRepository {
	return &allocationBudgetRepo{r: &allocationRepo{alloc: alloc, travel: travel}}
}

// allocationBudgetClosable are the statuses a cancelled or deleted allocation
// closes: the open ones and Approved, so a later trip for the same allocation
// needs a new approval (Withdrawn rows restart the flow). Rejected is not
// closed: a rejection is final, a reopened allocation comes back Rejected.
var allocationBudgetClosable = []string{domain.AllocationBudgetNoLine, domain.AllocationBudgetPending,
	domain.AllocationBudgetPendingLeadership, domain.AllocationBudgetApproved}

// allocationBudgetOpenStates are the statuses that wait for something and that a
// reconciliation may close.
var allocationBudgetOpenStates = []string{domain.AllocationBudgetNoLine, domain.AllocationBudgetPending,
	domain.AllocationBudgetPendingLeadership}

// allocationBudgetOpen are the statuses that hold an allocation without a trip.
var allocationBudgetOpen = []string{domain.AllocationBudgetNoLine, domain.AllocationBudgetPending,
	domain.AllocationBudgetPendingLeadership, domain.AllocationBudgetRejected}

const allocationBudgetCols = `allocation_id, status, budget_year, budget_line_id, allocation_type_id, engagement_id,
	traveller_email, DATE_FORMAT(start_date, '%Y-%m-%d'), DATE_FORMAT(end_date, '%Y-%m-%d'), country, allocation_type,
	customer_name, added_by, over_budget, breakdown_json, owner_decided_by,
	DATE_FORMAT(owner_decided_at, '%Y-%m-%dT%H:%i:%s'), leadership_decided_by,
	DATE_FORMAT(leadership_decided_at, '%Y-%m-%dT%H:%i:%s'), rejected_stage, decision_reason, job_number,
	DATE_FORMAT(created_at, '%Y-%m-%dT%H:%i:%s'), DATE_FORMAT(updated_at, '%Y-%m-%dT%H:%i:%s'), fingerprint,
	state_seq, notified_key, confirm_notified_key`

// scanAllocationBudget reads one allocation_budget row (allocationBudgetCols) into the domain type.
func scanAllocationBudget(sc interface{ Scan(...any) error }) (domain.AllocationBudget, error) {
	var (
		b                                                          domain.AllocationBudget
		year, line, typ                                            sql.NullInt64
		country, aType, cust, breakdown, ob, oat, lb, lat, st, why sql.NullString
		job, upd, fp, notified, confirmed                          sql.NullString
		seq                                                        int
		over                                                       bool
	)
	if err := sc.Scan(&b.AllocationID, &b.Status, &year, &line, &typ, &b.EngagementID, &b.TravellerEmail, &b.StartDate,
		&b.EndDate, &country, &aType, &cust, &b.AddedBy, &over, &breakdown, &ob, &oat, &lb, &lat, &st, &why, &job,
		&b.CreatedAt, &upd, &fp, &seq, &notified, &confirmed); err != nil {
		return b, err
	}
	b.BudgetYear, b.BudgetLineID, b.AllocationTypeID = nullInt(year), nullInt(line), nullInt(typ)
	b.Country, b.AllocationType, b.CustomerName = nullStr(country), nullStr(aType), nullStr(cust)
	b.OverBudget = over
	b.OwnerDecidedBy, b.OwnerDecidedAt, b.LeadershipDecidedBy, b.LeadershipDecidedAt = nullStr(ob), nullStr(oat), nullStr(lb), nullStr(lat)
	b.RejectedStage, b.Reason, b.JobNumber, b.UpdatedAt = nullStr(st), nullStr(why), nullStr(job), nullStr(upd)
	b.Fingerprint = fp.String
	b.StateKey, b.NotifiedKey, b.ConfirmNotifiedKey = fmt.Sprintf("%s#%d", b.Status,
		seq), notified.String, confirmed.String
	if breakdown.Valid && breakdown.String != "" {
		var bd domain.BudgetBreakdown
		if err := json.Unmarshal([]byte(breakdown.String), &bd); err == nil {
			b.Breakdown = &bd
		}
	}
	return b, nil
}

// Get returns the budget row of an allocation, nil when it has none.
func (a *allocationBudgetRepo) Get(ctx context.Context, id string) (*domain.AllocationBudget, error) {
	return a.getWith(ctx, a.r.travel, id, false)
}

// budgetQueryer is what a pool or a transaction offers to read one row.
type budgetQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// getWith reads the row; lock takes a row lock (inside a transaction).
func (a *allocationBudgetRepo) getWith(ctx context.Context, q budgetQueryer, id string,
	lock bool) (*domain.AllocationBudget, error) {
	suffix := ``
	if lock {
		suffix = ` FOR UPDATE`
	}
	b, err := scanAllocationBudget(q.QueryRowContext(ctx, `SELECT `+allocationBudgetCols+` FROM allocation_budget WHERE allocation_id = ?`+suffix, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("allocationBudget.Get: %w", err)
	}
	return &b, nil
}

// List pages through the budget rows that match the filter, with their total.
func (a *allocationBudgetRepo) List(ctx context.Context, f domain.AllocationBudgetFilter) ([]domain.AllocationBudget,
	int, error) {
	where, args := ` WHERE 1 = 1`, []any{}
	var conds []string
	if len(f.Statuses) > 0 {
		conds = append(conds, `status IN (`+Placeholders(len(f.Statuses))+`)`)
		args = append(args, Args(f.Statuses)...)
	}
	order := ` ORDER BY start_date, allocation_id`
	if f.Decided {
		conds = append(conds, `(status IN (?, ?) AND COALESCE(leadership_decided_at, owner_decided_at) >= DATE_SUB(NOW(), INTERVAL ? DAY))`)
		args = append(args, domain.AllocationBudgetApproved, domain.AllocationBudgetRejected,
			domain.BudgetApprovalDecidedDays)
		order = ` ORDER BY COALESCE(leadership_decided_at, owner_decided_at) DESC, allocation_id`
	}
	if len(conds) > 0 {
		where += ` AND (` + strings.Join(conds, ` OR `) + `)`
	}
	if f.LineIDs != nil {
		if len(f.LineIDs) == 0 {
			return []domain.AllocationBudget{}, 0, nil
		}
		where += ` AND budget_line_id IN (` + Placeholders(len(f.LineIDs)) + `)`
		args = append(args, Args(f.LineIDs)...)
	}
	if f.AllocationTypeID > 0 {
		where += ` AND allocation_type_id = ?`
		args = append(args, f.AllocationTypeID)
	}
	if f.AllocationID != "" {
		where += ` AND allocation_id = ?`
		args = append(args, f.AllocationID)
	}
	var total int
	if err := a.r.travel.QueryRowContext(ctx, `SELECT COUNT(*) FROM allocation_budget`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("allocationBudget.List count: %w", err)
	}
	rows, err := a.r.travel.QueryContext(ctx, `SELECT `+allocationBudgetCols+` FROM allocation_budget`+where+order+` LIMIT ? OFFSET ?`,
		append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("allocationBudget.List: %w", err)
	}
	defer rows.Close()
	out := []domain.AllocationBudget{}
	for rows.Next() {
		b, err := scanAllocationBudget(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("allocationBudget.List scan: %w", err)
		}
		out = append(out, b)
	}
	return out, total, rows.Err()
}

// budgetYearOf is the active budget year holding a date, as a sub select.
const budgetYearOf = `(SELECT y.budget_year FROM budget_year AS y WHERE DATE(?) BETWEEN y.start_date AND y.end_date AND y.is_active = 1 LIMIT 1)`

// lineApproval reports whether a trip on the line needs its approval. The line
// must be Active and of the year, else the caller asked for something that
// cannot be: a 400, never "no approval needed". A line that requires approval
// but has no owner still needs it (super admins of both apps decide).
func lineApproval(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, lineID int, year *int) (bool, error) {
	var needs sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT l.approval_required = 1
		FROM budget_line AS l WHERE l.id = ? AND l.status = 'Active' AND (? IS NULL OR l.budget_year = ?) LOCK IN SHARE MODE`,
		lineID, intPtr(year), intPtr(year)).Scan(&needs)
	if errors.Is(err, sql.ErrNoRows) {
		return false, &apierror.ValidationError{Msg: "Choose an Active budget line of the allocation's year."}
	}
	if err != nil {
		return false, fmt.Errorf("allocationBudget line: %w", err)
	}
	return needs.Int64 == 1, nil
}

// tripFingerprint hashes what defines the trip being approved: traveller,
// dates, engagement, destination and allocation type id (travel is required by
// definition). Display fields (customer, allocation type name) are in the
// snapshot but not here: they can be renamed without an allocation edit, which
// must not leave a decision stuck.
func tripFingerprint(in allocationTravelInput) string {
	country, typ := "", 0
	if c := allocationCountry(in.country); c != nil {
		country = *c
	}
	if in.allocationTypeID != nil {
		typ = *in.allocationTypeID
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{strings.ToLower(in.travellerEmail), in.startDate, in.endDate,
		in.engagementID, country, fmt.Sprint(typ)}, "\x1f")))
	return hex.EncodeToString(sum[:])
}

// The columns of allocation_budget that describe the trip, with the fingerprint
// of them. Every write that stores the inputs goes through snapshotSet and
// snapshotArgs, so the snapshot an approver is shown and the fingerprint a
// decision is checked against cannot drift apart.
const snapshotSet = `traveller_email = ?, engagement_id = ?, allocation_type_id = ?, allocation_type = ?, customer_name = ?,
	start_date = ?, end_date = ?, country = ?, fingerprint = ?, budget_year = ` + budgetYearOf

// snapshotArgs are the values of snapshotSet for a trip's inputs, in order.
func snapshotArgs(in allocationTravelInput) []any {
	return []any{in.travellerEmail, in.engagementID, intPtr(in.allocationTypeID), in.engagementType, in.customerName,
		in.startDate, in.endDate, in.country, tripFingerprint(in), in.startDate}
}

var errAllocationChanged = conflict("The allocation changed after the budget decision was asked for.")

// liveTrip reports whether the allocation has a trip that is not Cancelled.
func liveTrip(ctx context.Context, q budgetQueryer, allocationID string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM travel WHERE allocation_id = ? AND COALESCE(status, '') != ?`,
		allocationID, allocationTravelStatusCancelled).Scan(&n); err != nil {
		return false, fmt.Errorf("allocation.liveTrip: %w", err)
	}
	return n > 0, nil
}

// withdrawTx closes the open or Approved row of an allocation inside tx.
func withdrawTx(ctx context.Context, tx *sql.Tx, allocationID, actor string) error {
	_, err := withdrawStatusesTx(ctx, tx, allocationID, actor, allocationBudgetClosable)
	return err
}

// withdrawStatusesTx closes the row of the allocation when it is in one of the
// statuses, and reports whether this call closed it (false: nothing to close or
// another caller got there first).
func withdrawStatusesTx(ctx context.Context, tx *sql.Tx, allocationID, actor string, statuses []string) (bool, error) {
	t, err := audit.Track(ctx, tx, "allocation_budget", "allocation_id",
		`allocation_id = ? AND status IN (`+Placeholders(len(statuses))+`)`, append([]any{allocationID}, Args(statuses)...)...)
	if err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW()
		WHERE allocation_id = ? AND status IN (`+Placeholders(len(statuses))+`)`,
		append([]any{domain.AllocationBudgetWithdrawn, nullableActor(actor), allocationID}, Args(statuses)...)...)
	if err != nil {
		return false, fmt.Errorf("allocationBudget.withdraw: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("allocationBudget.withdraw rows: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	return true, t.Record(ctx, tx,
		audit.Event{Action: audit.StatusChange, EntityType: "allocation_budget", ParentType: "allocation",
			ParentID: allocationID, Actor: actor})
}

// closeApprovedOfTrip closes the Approved row of a trip that was cancelled (by
// any path: the travel request endpoints, the engagement cascade, the
// allocation), so a re-created trip needs a new approval. liveTrip guards the
// same case when a cancellation was missed.
func closeApprovedOfTrip(ctx context.Context, tx *sql.Tx, jobNumber, actor string) error {
	if !HasAllocationBudget() {
		return nil
	}
	t, err := audit.Track(ctx, tx, "allocation_budget", "allocation_id", `job_number = ? AND status = ?`, jobNumber, domain.AllocationBudgetApproved)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW()
		WHERE job_number = ? AND status = ?`, domain.AllocationBudgetWithdrawn, nullableActor(actor), jobNumber, domain.AllocationBudgetApproved); err != nil {
		return fmt.Errorf("allocationBudget.closeApprovedOfTrip: %w", err)
	}
	return t.Record(ctx, tx,
		audit.Event{Action: audit.StatusChange, EntityType: "allocation_budget", ParentType: "travel_request",
			ParentID: jobNumber, Actor: actor})
}

// allocationTrip builds the trip an allocation gets from the allocation as it is
// committed now, the way the confirmation path builds it. ok is false when the
// allocation no longer qualifies (not Active, not Confirmed, no travel, a
// partner, a default allocation, deleted).
func (r *allocationRepo) allocationTrip(ctx context.Context, id string) (allocationTravelInput, bool, error) {
	none := allocationTravelInput{}
	pre, err := r.Get(ctx, id)
	if err != nil {
		return none, false, err
	}
	if !allocationQualifiesRecord(pre) {
		return none, false, nil
	}
	e := pre.Engagement
	code := e.EngagementCode
	if pre.EngagementCode != nil {
		code = pre.EngagementCode
	}
	var rateDate *string
	if pre.AddedDate != nil && *pre.AddedDate != "" {
		d := allocationDatePart(*pre.AddedDate)
		rateDate = &d
	}
	added := ""
	if pre.AddedBy != nil {
		added = *pre.AddedBy
	}
	return allocationTravelInput{travellerEmail: pre.Email, startDate: pre.StartDate, endDate: pre.EndDate,
		engagementType: e.AllocationTypeName, engagementCode: code, country: e.Country, city: e.Address,
		customerName: e.CustomerName, addedBy: added, lastUpdatedBy: added, productID: e.ProductID,
		engagementID: e.ID, allocationID: pre.ID, allocationTypeID: pre.AllocationTypeID, rateDate: rateDate, addedDate: pre.AddedDate}, true, nil
}

// conflict is a 409 with msg.
func conflict(msg string) error { return &apierror.ConflictError{Msg: msg} }

// createTrip inserts the trip of row in tx on its line (the same insert the
// confirmation path makes) and links the job number. approvedBy is who approved
// it ("" when no approval was needed).
func (a *allocationBudgetRepo) createTrip(ctx context.Context, tx *sql.Tx, row domain.AllocationBudget,
	in allocationTravelInput, approvedBy string) (string, error) {
	in.budget = &tripBudget{lineID: row.BudgetLineID, suggestionSource: domain.BudgetSourceAllocationType,
		chosenBy: domain.BudgetChosenSystem}
	in.approvedBy = approvedBy
	// Never a second trip for the allocation, whatever led here.
	live, err := liveTrip(ctx, tx, row.AllocationID)
	if err != nil {
		return "", err
	}
	if live {
		return "", conflict("A travel request already exists for this allocation.")
	}
	job, err := insertTravelTx(ctx, tx, in)
	if err != nil {
		return "", err
	}
	if in.rateDate != nil {
		// NetSuite's rate on the day the allocation was made, not on the approval day.
		if _, err := tx.ExecContext(ctx, `UPDATE travel_budget SET rate_date = ? WHERE job_number = ?`, *in.rateDate, job); err != nil {
			return "", fmt.Errorf("allocationBudget.rate date: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE allocation_budget SET job_number = ? WHERE allocation_id = ?`, job, row.AllocationID); err != nil {
		return "", fmt.Errorf("allocationBudget.link trip: %w", err)
	}
	return job, nil
}

// LeadershipApprovers lists the leadership approvers' emails.
func (a *allocationBudgetRepo) LeadershipApprovers(ctx context.Context) ([]string, error) {
	rows, err := a.r.travel.QueryContext(ctx, `SELECT email FROM budget_leadership_approver ORDER BY email`)
	if err != nil {
		return nil, fmt.Errorf("allocationBudget.LeadershipApprovers: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, fmt.Errorf("allocationBudget.LeadershipApprovers scan: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SaveLeadershipApprovers replaces the leadership approvers with emails.
func (a *allocationBudgetRepo) SaveLeadershipApprovers(ctx context.Context, emails []string, actor string) error {
	return WithTx(ctx, a.r.travel, func(tx *sql.Tx) error {
		t, err := audit.Track(ctx, tx, "budget_leadership_approver", "email", `1 = 1`)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM budget_leadership_approver`); err != nil {
			return fmt.Errorf("allocationBudget.SaveLeadershipApprovers delete: %w", err)
		}
		for _, e := range emails {
			if _, err := tx.ExecContext(ctx, `INSERT INTO budget_leadership_approver (email, added_by) VALUES (?, ?)`, e, nullableActor(actor)); err != nil {
				return fmt.Errorf("allocationBudget.SaveLeadershipApprovers insert: %w", err)
			}
		}
		return t.Record(ctx, tx, audit.Event{Action: audit.Update, EntityType: "budget_leadership_approver", Actor: actor})
	})
}

// allocationQualifiesRecord reports whether the allocation gets a trip: Active,
// Confirmed (or visa pending), travel required, an engagement of its own and not
// a partner or the default allocation.
func allocationQualifiesRecord(pre *domain.AllocationRecord) bool {
	return pre != nil && pre.Engagement != nil && !allocationIsPartner(pre.Email) && pre.Status != nil &&
		*pre.Status == domain.AllocationStatusActive && !domain.AllocationIsDefault(pre.Engagement.ID) &&
		pre.IsTravelRequired != nil && *pre.IsTravelRequired == allocationTravelRequiredYes && pre.ClearanceStatus != nil &&
		(*pre.ClearanceStatus == domain.AllocationClearanceConfirmed || *pre.ClearanceStatus == domain.AllocationClearanceConfirmedVisaPending)
}
