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
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/audit"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/textnorm"
)

// allocationCommentMax is the length of the allocation's comment (255, as the API accepts).
const allocationCommentMax = 255

// budgetRejectionNote starts the line rejectAllocation appends to the comment. Reconcile reads it back to tell a
// budget rejection that never reached the budget row from an allocation rejected for any other reason.
const budgetRejectionNote = "Travel budget not approved"

// rejectAllocation turns an allocation whose travel budget was not approved into Rejected - Other (saved Inactive,
// as every rejected status is), so it stops holding the person's calendar. It only moves an Active allocation that is
// still Confirmed or Confirmed - Visa Pending, the statuses that wait for this budget: one that was cancelled or
// rejected meanwhile is left alone. The reason is appended on a new line to the comment, which is never replaced
// (when the comment has no room left the status still changes and the reason stays on the decision). Idempotent:
// after it the allocation no longer matches.
func (a *allocationBudgetRepo) rejectAllocation(ctx context.Context, id string, reason *string, decidedBy string) error {
	return WithTx(ctx, a.r.alloc, func(tx *sql.Tx) error {
		var clearance, status string
		var comment sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT clearance_status, status, comment FROM allocation WHERE Id = ? FOR UPDATE`, id).
			Scan(&clearance, &status, &comment)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("allocationBudget.rejectAllocation read: %w", err)
		}
		if status != "Active" || (clearance != domain.AllocationClearanceConfirmed && clearance != domain.AllocationClearanceConfirmedVisaPending) {
			return nil
		}
		t, err := audit.Track(ctx, tx, "allocation", "id", `Id = ?`, id)
		if err != nil {
			return err
		}
		note := budgetRejectionNote
		// The note stays on one line (line breaks in the reason become spaces) so budgetRejectionOf, which
		// reads the comment's last line, recognises it whatever the reason holds.
		if r := strings.Join(strings.Fields(textnorm.Latin1(derefString(reason))), " "); r != "" {
			note += ": " + r
		}
		newComment := appendComment(comment.String, note, allocationCommentMax)
		if _, err := tx.ExecContext(ctx, `UPDATE allocation SET clearance_status = ?, status = 'Inactive', comment = ?, updated_by = ? WHERE Id = ?`,
			domain.AllocationClearanceRejectedOther, newComment, nullableActor(decidedBy), id); err != nil {
			return fmt.Errorf("allocationBudget.rejectAllocation: %w", err)
		}
		return t.Record(ctx, tx, audit.Event{Action: audit.StatusChange, EntityType: "allocation", ParentType: "engagement",
			ParentColumn: "engagement_id", Actor: decidedBy,
			Metadata: map[string]any{"automatic": "travel budget not approved", "onBehalfOf": decidedBy}})
	})
}

// appendComment adds note on a new line after comment, keeping the comment whole and the result within max
// characters (the note is cut, and left out when no room is left).
func appendComment(comment, note string, max int) string {
	if strings.TrimSpace(comment) == "" {
		return truncateRunes(note, max)
	}
	room := max - utf8.RuneCountInString(comment) - 1
	if room <= 0 {
		return comment
	}
	return comment + "\n" + truncateRunes(note, room)
}

// truncateRunes cuts s to at most n characters.
func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// derefString is *s, or "" for nil.
func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// budgetRejectionOf says whether pre is an allocation that rejectAllocation turned to Rejected - Other for a
// budget row waiting at status, and with what stage and reason. It is the cautious reading: the allocation must be
// Rejected - Other and the LAST line of its comment must start with the budget note. An allocation rejected for
// another reason, or whose note was cut away for want of room, does not match and its row is withdrawn instead.
func budgetRejectionOf(pre *domain.AllocationRecord, status string) (stage string, reason *string, ok bool) {
	switch status {
	case domain.AllocationBudgetPending:
		stage = domain.BudgetStageOwner
	case domain.AllocationBudgetPendingLeadership:
		stage = domain.BudgetStageLeadership
	default:
		return "", nil, false
	}
	if pre == nil || pre.ClearanceStatus == nil || *pre.ClearanceStatus != domain.AllocationClearanceRejectedOther || pre.Comment == nil {
		return "", nil, false
	}
	lines := strings.Split(strings.TrimRight(*pre.Comment, " \t\r\n"), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if !strings.HasPrefix(last, budgetRejectionNote) {
		return "", nil, false
	}
	if r := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(last, budgetRejectionNote), ":")); r != "" {
		reason = &r
	}
	return stage, reason, true
}

// finishRejectionTx marks the waiting row Rejected, as the decision that did not land on this side would have.
// Who decided is not known, so the decider columns stay empty.
func finishRejectionTx(ctx context.Context, tx *sql.Tx, id, actor, status, stage string, reason *string) (bool, error) {
	t, err := audit.Track(ctx, tx, "allocation_budget", "allocation_id", `allocation_id = ? AND status = ?`, id, status)
	if err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, rejected_stage = ?, decision_reason = ?,
		updated_by = ?, updated_at = NOW() WHERE allocation_id = ? AND status = ?`,
		domain.AllocationBudgetRejected, stage, budgetNullable(reason), nullableActor(actor), id, status)
	if err != nil {
		return false, fmt.Errorf("allocationBudget.finishRejection: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("allocationBudget.finishRejection rows: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	return true, t.Record(ctx, tx, audit.Event{Action: audit.StatusChange, EntityType: "allocation_budget", ParentType: "allocation",
		ParentID: id, Actor: actor, Metadata: map[string]any{"stage": stage, "decision": domain.BudgetApprovalRejected, "automatic": "reconcile"}})
}
