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
	"strings"
	"sync/atomic"
	"time"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
)

// engagementCampaignColumn: whether engagement.campaign_id exists (set at
// startup); without it campaigns read as NULL.
var engagementCampaignColumn atomic.Bool

func init() { engagementCampaignColumn.Store(true) }

// SetEngagementCampaignColumn records whether the column exists.
func SetEngagementCampaignColumn(present bool) { engagementCampaignColumn.Store(present) }

// HasEngagementCampaignColumn reports whether the column exists.
func HasEngagementCampaignColumn() bool { return engagementCampaignColumn.Load() }

// campaignCol is "<alias>.campaign_id", or NULL without the column.
func campaignCol(alias string) string {
	if HasEngagementCampaignColumn() {
		return alias + ".campaign_id"
	}
	return "NULL"
}

// DetectEngagementCampaignColumn reads information_schema for the column.
func DetectEngagementCampaignColumn(ctx context.Context, db *sql.DB) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = 'engagement' AND column_name = 'campaign_id'`).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("detect engagement.campaign_id: %w", err)
	}
	return n > 0, nil
}

// errEngagementNoCampaignColumn refuses to save a campaign before the
// migration has added the column.
var errEngagementNoCampaignColumn = &apierror.ServiceUnavailableError{
	Msg: "engagement.campaign_id does not exist yet: run Resources/allocation_db_table_update_v1.0.0.sql",
}

// budgetTables: whether the travel budget tables exist (set at startup).
// Without them /budgets/* answers 503 and a new trip gets no budget row.
var budgetTables atomic.Bool

// SetBudgetTables records whether the tables exist.
func SetBudgetTables(present bool) { budgetTables.Store(present) }

// HasBudgetTables reports whether the tables exist.
func HasBudgetTables() bool { return budgetTables.Load() }

// DetectBudgetTables reads information_schema for travel_budget and budget_line.
func DetectBudgetTables(ctx context.Context, db *sql.DB) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables
		WHERE table_schema = DATABASE() AND table_name IN ('travel_budget', 'budget_line')`).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("detect budget tables: %w", err)
	}
	return n == 2, nil
}

// BudgetTablesMissingMarker is the stable code at the start of the 503 message that
// means "the budget tables are not installed". Callers must not treat any other
// 503 (an outage) as not installed.
const BudgetTablesMissingMarker = "budget_tables_missing"

// ErrBudgetNoTables refuses a /budgets/* call before the DDL has run. The
// budget handler answers 503 with this message.
var ErrBudgetNoTables = &apierror.ServiceUnavailableError{
	Msg: BudgetTablesMissingMarker + ": Travel budget tables do not exist yet: run Resources/travelapp_table_update_v1.2.0.sql",
}

// budgetApproval: whether the budget owner approval columns exist (v1.2.2,
// set at startup). Without them no trip needs approval and the approval
// fields read as empty.
var budgetApproval atomic.Bool

// SetBudgetApproval records whether the columns exist.
func SetBudgetApproval(present bool) { budgetApproval.Store(present) }

// HasBudgetApproval reports whether the columns exist.
func HasBudgetApproval() bool { return budgetApproval.Load() }

// DetectBudgetApproval reads information_schema for budget_line.approval_required
// and travel_budget.approval_status.
func DetectBudgetApproval(ctx context.Context, db *sql.DB) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND ((table_name = 'budget_line' AND column_name = 'approval_required')
			OR (table_name = 'travel_budget' AND column_name = 'approval_status'))`).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("detect budget approval columns: %w", err)
	}
	return n == 2, nil
}

// ErrBudgetNoApproval refuses an approval call before v1.2.2 has run.
var ErrBudgetNoApproval = &apierror.ServiceUnavailableError{
	Msg: "Budget approval columns do not exist yet: run Resources/travelapp_table_update_v1.2.2.sql",
}

// allocationBudget: whether the v1.2.3 tables exist (allocation_budget and
// budget_leadership_approver, set at startup). Without them a request's budget
// hold is ignored (the trip is created at once, as before) and the allocation
// budget endpoints answer 503.
var allocationBudget atomic.Bool

// SetAllocationBudget records whether the tables exist.
func SetAllocationBudget(present bool) { allocationBudget.Store(present) }

// HasAllocationBudget reports whether the tables exist.
func HasAllocationBudget() bool { return allocationBudget.Load() }

// DetectAllocationBudget reads information_schema for the v1.2.3 tables.
func DetectAllocationBudget(ctx context.Context, db *sql.DB) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables
		WHERE table_schema = DATABASE() AND table_name IN ('allocation_budget', 'budget_leadership_approver')`).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("detect allocation budget tables: %w", err)
	}
	if n != 2 {
		return false, nil
	}
	// The columns the code reads and writes: a table of an older shape is "not installed", never half used.
	var cols int
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = 'allocation_budget' AND column_name IN (`+allocationBudgetNeededColumns+`)`).Scan(&cols)
	if err != nil {
		return false, fmt.Errorf("detect allocation budget columns: %w", err)
	}
	if cols != allocationBudgetNeededColumnCount {
		log.Printf("ERROR: travelapp.allocation_budget exists but lacks columns the code needs (%d of %d found): run the current Resources/travelapp_table_update_v1.2.3.sql on a database that never had it; the allocation budget is treated as not installed", cols, allocationBudgetNeededColumnCount)
		return false, nil
	}
	return true, nil
}

// allocationBudgetNeededColumns are the columns of allocation_budget a start-up check requires.
const allocationBudgetNeededColumns = `'fingerprint', 'state_seq', 'notified_key', 'notified_at', 'confirm_notified_key', 'notify_claim', 'notify_claim_at'`

const allocationBudgetNeededColumnCount = 7

// ErrBudgetNoAllocation refuses an allocation budget call before v1.2.3 has run.
var ErrBudgetNoAllocation = &apierror.ServiceUnavailableError{
	Msg: BudgetTablesMissingMarker + ": Allocation budget tables do not exist yet: run Resources/travelapp_table_update_v1.2.3.sql",
}

// budgetsEnabled is the entity's own BUDGETS_ENABLED (default false). The
// entity decides whether a trip waits for its budget, so it needs the flag as
// much as the backend does: both components must have it on. Off: no new
// holds, existing rows keep holding.
var budgetsEnabled atomic.Bool

// SetBudgetsEnabled records BUDGETS_ENABLED.
func SetBudgetsEnabled(on bool) { budgetsEnabled.Store(on) }

// budgetsEffectiveFrom is the go-live instant (BUDGETS_EFFECTIVE_FROM). The
// feature only touches allocations added at or after it, so allocations that
// pre-date it keep the original behaviour whatever happens to them later.
var budgetsEffectiveFrom atomic.Pointer[time.Time]

// SetBudgetsEffectiveFrom records the go-live instant; nil clears it.
func SetBudgetsEffectiveFrom(t *time.Time) { budgetsEffectiveFrom.Store(t) }

// BudgetsEffectiveFrom returns the go-live instant, nil when not set.
func BudgetsEffectiveFrom() *time.Time { return budgetsEffectiveFrom.Load() }

// ParseBudgetsEffectiveFrom parses BUDGETS_EFFECTIVE_FROM (RFC 3339).
func ParseBudgetsEffectiveFrom(v string) (*time.Time, error) {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, fmt.Errorf("BUDGETS_EFFECTIVE_FROM %q is not an RFC 3339 instant: %w", v, err)
	}
	t = t.UTC()
	return &t, nil
}

// BudgetsFlag is BUDGETS_ENABLED as the entity runs it.
func BudgetsFlag() bool { return budgetsEnabled.Load() }

// BudgetsApply reports whether new budget decisions are made: the flag is on,
// the go-live instant is set and every budget table and column exists.
func BudgetsApply() bool {
	return budgetsEnabled.Load() && budgetsEffectiveFrom.Load() != nil && HasBudgetTables() && HasBudgetApproval() && HasAllocationBudget()
}

// allocatedAfterGoLive reports whether an allocation added at the given time
// (as the allocation table prints it, UTC) is inside the feature. An unknown or
// unparsable time is outside: the feature never touches what it cannot date.
func allocatedAfterGoLive(added *string) bool {
	from := budgetsEffectiveFrom.Load()
	if from == nil || added == nil {
		return false
	}
	s := strings.TrimSpace(*added)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return !t.Before(*from)
		}
	}
	return false
}
