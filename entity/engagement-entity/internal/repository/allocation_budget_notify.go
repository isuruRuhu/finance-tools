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
	"fmt"
	"log"
	"strings"
	"sync"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

// The emails of a budget state are sent by the backend, but WHICH state has been
// emailed is kept here, with the row, so a crash between the commit and the send,
// a timed-out pass or two pods cannot lose or double an email. A state is
// "status#state_seq" (the sequence moves on every status change). The sender
// claims the state (a conditional UPDATE: one winner), sends, then marks it done;
// a failed send releases the claim and the sweep tries again.

// notifiableStatuses are the states that have an email.
var notifiableStatuses = []string{domain.AllocationBudgetNoLine, domain.AllocationBudgetPending,
	domain.AllocationBudgetPendingLeadership, domain.AllocationBudgetApproved, domain.AllocationBudgetRejected}

// notifyClaimMinutes is how long a claim blocks others: a sender that died holding
// it is taken over after that.
const notifyClaimMinutes = 10

const stateKeySQL = `CONCAT(status, '#', state_seq)`

// confirmKeySQL is the key the confirmation email of the current state is recorded under (see confirmSuffix).
const confirmKeySQL = `CONCAT(status, '#', state_seq, ':confirm')`

// confirmSuffix marks the second email of an Approved state, the allocation's confirmation. It is tracked
// apart (its own notified column) so one failing never makes the other repeat.
const confirmSuffix = ":confirm"

// splitKey returns the state a key names and the column that records it as sent.
func splitKey(key string) (state, column string) {
	if strings.HasSuffix(key, confirmSuffix) {
		return strings.TrimSuffix(key, confirmSuffix), "confirm_notified_key"
	}
	return key, "notified_key"
}

// staleNotifiedLogged logs the stale rows markStaleNotified finds once per process.
var staleNotifiedLogged sync.Once

// markStaleNotified records, without sending, the current state of rows created before the go-live instant that
// were never notified: such a row should not exist (only governed allocations get one), and a straggler
// sweep must not email people about rows it did not see change.
func (a *allocationBudgetRepo) markStaleNotified(ctx context.Context) {
	from := BudgetsEffectiveFrom()
	if from == nil {
		return
	}
	res, err := a.r.travel.ExecContext(ctx, `UPDATE allocation_budget SET notified_key = `+stateKeySQL+`, confirm_notified_key = IF(status = ?, `+confirmKeySQL+`, confirm_notified_key), notified_at = NOW()
		WHERE notified_key IS NULL AND status IN (`+Placeholders(len(notifiableStatuses))+`) AND created_at < ?`,
		append(append([]any{domain.AllocationBudgetApproved}, Args(notifiableStatuses)...),
			from.Format("2006-01-02 15:04:05"))...)
	if err != nil {
		log.Printf("budget notifications: stale rows could not be marked: %v", err)
		return
	}
	n, err := res.RowsAffected()
	if err != nil {
		log.Printf("budget notifications: stale rows marked, count unknown: %v", err)
		return
	}
	if n > 0 {
		staleNotifiedLogged.Do(func() {
			log.Printf("ERROR: budget notifications: %d row(s) created before BUDGETS_EFFECTIVE_FROM had no notified state; marked as notified WITHOUT sending", n)
		})
	}
}

// PendingNotifications lists the rows whose current state is unsent and unclaimed, without writing anything.
// Oldest attempt first: a release after a failed send keeps the time of the attempt (notify_claim_at), so a row
// that keeps failing goes behind the others instead of holding the front of every batch.
func (a *allocationBudgetRepo) PendingNotifications(ctx context.Context, limit,
	graceSeconds int) ([]domain.AllocationBudget, error) {
	rows, err := a.r.travel.QueryContext(ctx, `SELECT `+allocationBudgetCols+` FROM allocation_budget
		WHERE status IN (`+Placeholders(len(notifiableStatuses))+`)
			AND (COALESCE(notified_key, '') != `+stateKeySQL+` OR (status = ? AND job_number IS NOT NULL AND COALESCE(confirm_notified_key, '') != `+confirmKeySQL+`))
			AND (notify_claim IS NULL OR notify_claim_at < DATE_SUB(NOW(), INTERVAL ? MINUTE))
			AND updated_at < DATE_SUB(NOW(), INTERVAL ? SECOND) ORDER BY COALESCE(notify_claim_at, updated_at), allocation_id LIMIT ?`,
		append(append(Args(notifiableStatuses), domain.AllocationBudgetApproved), notifyClaimMinutes, graceSeconds, limit)...)
	if err != nil {
		return nil, fmt.Errorf("allocationBudget.PendingNotifications: %w", err)
	}
	defer rows.Close()
	out := []domain.AllocationBudget{}
	for rows.Next() {
		b, err := scanAllocationBudget(rows)
		if err != nil {
			return nil, fmt.Errorf("allocationBudget.PendingNotifications scan: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ClaimNotification makes the caller the one sender of the email of a state (true for one caller only).
func (a *allocationBudgetRepo) ClaimNotification(ctx context.Context, id string,
	in domain.BudgetNotificationClaim) (bool, error) {
	state, column := splitKey(in.StateKey)
	res, err := a.r.travel.ExecContext(ctx, `UPDATE allocation_budget SET notify_claim = ?, notify_claim_at = NOW()
		WHERE allocation_id = ? AND `+stateKeySQL+` = ? AND COALESCE(`+column+`, '') != ?
			AND (notify_claim IS NULL OR notify_claim_at < DATE_SUB(NOW(), INTERVAL ? MINUTE))`,
		in.ClaimID, id, state, in.StateKey, notifyClaimMinutes)
	if err != nil {
		return false, fmt.Errorf("allocationBudget.ClaimNotification: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("allocationBudget.ClaimNotification rows: %w", err)
	}
	return n > 0, nil
}

// NotificationDone records that the claimed email was sent and frees the claim. The sent state is recorded only
// while it is still the row's state: a claim on Pending#1 never marks Pending#2 or Approved#3. The claim is freed
// either way, so the email of the state the row has moved to is not held back until the claim expires.
func (a *allocationBudgetRepo) NotificationDone(ctx context.Context, id string,
	in domain.BudgetNotificationClaim) error {
	state, column := splitKey(in.StateKey)
	if _, err := a.r.travel.ExecContext(ctx, `UPDATE allocation_budget SET
			`+column+` = IF(`+stateKeySQL+` = ?, ?, `+column+`),
			notified_at = IF(`+stateKeySQL+` = ?, NOW(), notified_at),
			notify_claim = NULL, notify_claim_at = NULL
		WHERE allocation_id = ? AND notify_claim = ?`, state, in.StateKey, state, id, in.ClaimID); err != nil {
		return fmt.Errorf("allocationBudget.NotificationDone: %w", err)
	}
	return nil
}

// ReleaseNotification gives a claim up after a failed send so a later pass retries. The attempt time stays, so the
// row queues behind the others (see PendingNotifications).
func (a *allocationBudgetRepo) ReleaseNotification(ctx context.Context, id string,
	in domain.BudgetNotificationClaim) error {
	if _, err := a.r.travel.ExecContext(ctx, `UPDATE allocation_budget SET notify_claim = NULL
		WHERE allocation_id = ? AND notify_claim = ?`, id, in.ClaimID); err != nil {
		return fmt.Errorf("allocationBudget.ReleaseNotification: %w", err)
	}
	return nil
}
