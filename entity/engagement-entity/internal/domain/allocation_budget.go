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

package domain

// Budget decision of an allocation, kept in travelapp.allocation_budget until
// the trip (and its job number) exists. See Resources/travelapp_table_update_v1.2.0.sql.

// Statuses of an allocation_budget row.
const (
	AllocationBudgetPreparing         = "Preparing"
	AllocationBudgetNoLine            = "NoLine"
	AllocationBudgetPending           = "Pending"
	AllocationBudgetPendingLeadership = "PendingLeadership"
	AllocationBudgetApproved          = "Approved"
	AllocationBudgetRejected          = "Rejected"
	AllocationBudgetWithdrawn         = "Withdrawn"
)

// Stages of a decision.
const (
	BudgetStageOwner      = "OWNER"
	BudgetStageLeadership = "LEADERSHIP"
)

// BudgetLeadershipMax caps the leadership approvers.
const BudgetLeadershipMax = 20

// BudgetBreakdown is what a deciding server computed about a line when a trip
// was decided: the figures the approver saw.
type BudgetBreakdown struct {
	// LineBudgetUSD is the line's budget for the year.
	LineBudgetUSD float64 `json:"lineBudgetUsd"`
	// SpentUSD is what the line's trips have spent.
	SpentUSD float64 `json:"spentUsd"`
	// UpcomingUSD is the line's upcoming spend, as the deciding server computed it.
	UpcomingUSD float64 `json:"upcomingUsd"`
	// AwaitingApprovalUSD is the spend still awaiting approval, as the deciding server computed it.
	AwaitingApprovalUSD float64 `json:"awaitingApprovalUsd"`
	// LeftUSD is what remains of the line's budget.
	LeftUSD float64 `json:"leftUsd"`
	// TypicalCostUSD is the typical cost of such a trip, nil when unknown.
	TypicalCostUSD *float64 `json:"typicalCostUsd"`
	// OverBudget is whether the trip takes the line over budget.
	OverBudget bool `json:"overBudget"`
	// OverByUSD is how far the trip takes the line over budget.
	OverByUSD float64 `json:"overByUsd"`
	// IncompleteFigures: some costs of the line could not be converted to USD
	// (no rate exists), so the figures may be too low and the line is treated as
	// over budget. Note says so for people.
	IncompleteFigures bool `json:"incompleteFigures"`
	// Note explains, for people, why the figures may be too low; nil otherwise.
	Note *string `json:"note"`
}

// AllocationBudget is one allocation_budget row.
type AllocationBudget struct {
	// AllocationID is the allocation the row decides about.
	AllocationID string `json:"allocationId"`
	// Status is one of the AllocationBudget* statuses.
	Status string `json:"status"`
	// BudgetYear is the year of BudgetLineID, nil without a line.
	BudgetYear *int `json:"budgetYear"`
	// BudgetLineID is the line the trip goes on, nil without a line.
	BudgetLineID *int `json:"budgetLineId"`
	// AllocationTypeID is the allocation's type, nil when unknown.
	AllocationTypeID *int `json:"allocationTypeId"`
	// EngagementID is the allocation's engagement.
	EngagementID string `json:"engagementId"`
	// TravellerEmail is the allocated person's work email.
	TravellerEmail string `json:"travellerEmail"`
	// StartDate is the allocation's first day (YYYY-MM-DD).
	StartDate string `json:"startDate"`
	// EndDate is the allocation's last day (YYYY-MM-DD).
	EndDate string `json:"endDate"`
	// Country is the destination country, nil when unknown.
	Country *string `json:"country"`
	// AllocationType is the allocation type's name, nil when unknown.
	AllocationType *string `json:"allocationType"`
	// CustomerName is the engagement's customer, nil when unknown.
	CustomerName *string `json:"customerName"`
	// AddedBy is the email of whoever added the allocation.
	AddedBy string `json:"addedBy"`
	// OverBudget and Breakdown are what the deciding server computed for the line.
	OverBudget bool `json:"overBudget"`
	// Breakdown is the figures the approver saw, nil until a decision.
	Breakdown *BudgetBreakdown `json:"breakdown"`
	// OwnerDecidedBy is the line owner who decided, nil until then.
	OwnerDecidedBy *string `json:"ownerDecidedBy"`
	// OwnerDecidedAt is when the owner decided, nil until then.
	OwnerDecidedAt *string `json:"ownerDecidedAt"`
	// LeadershipDecidedBy is the leadership approver who decided, nil until then.
	LeadershipDecidedBy *string `json:"leadershipDecidedBy"`
	// LeadershipDecidedAt is when leadership decided, nil until then.
	LeadershipDecidedAt *string `json:"leadershipDecidedAt"`
	// RejectedStage is BudgetStageOwner or BudgetStageLeadership for a rejected row, nil otherwise.
	RejectedStage *string `json:"rejectedStage"`
	// Reason is the rejection reason, nil when none was given.
	Reason *string `json:"reason"`
	// JobNumber is the trip the approval created, nil until then.
	JobNumber *string `json:"jobNumber"`
	// CreatedAt is when the row was created.
	CreatedAt string `json:"createdAt"`
	// UpdatedAt is when the row last changed, nil when never.
	UpdatedAt *string `json:"updatedAt"`
	// Fingerprint is the hash of the trip inputs the approvers were asked
	// about. Internal: it is never written to a response.
	Fingerprint string `json:"-"`
	// StateKey names the state (status#sequence) and NotifiedKey the state whose email
	// was sent: the email is due while they differ.
	StateKey string `json:"stateKey"`
	// NotifiedKey is the state whose email was sent.
	NotifiedKey string `json:"notifiedKey"`
	// ConfirmNotifiedKey is the Approved state whose allocation confirmation email was sent (tracked apart).
	ConfirmNotifiedKey string `json:"confirmNotifiedKey"`
}

// AllocationBudgetRef is the budget state of an allocation row in a search.
type AllocationBudgetRef struct {
	// Status is the row's AllocationBudget* status.
	Status string `json:"status"`
	// BudgetLineID is the row's line, nil without one.
	BudgetLineID *int `json:"budgetLineId"`
	// BudgetYear is the year of that line, nil without one.
	BudgetYear *int `json:"budgetYear"`
	// Reason is the rejection reason, nil when none was given.
	Reason *string `json:"reason"`
	// AddedBy is the email of whoever added the allocation.
	AddedBy string `json:"addedBy"`
	// RejectedStage (OWNER or LEADERSHIP), DecidedBy and DecidedAt say who rejected it and when; left out otherwise.
	RejectedStage *string `json:"rejectedStage,omitempty"`
	// DecidedBy is who rejected it, set for a rejected row only.
	DecidedBy *string `json:"decidedBy,omitempty"`
	// DecidedAt is when it was rejected, set for a rejected row only.
	DecidedAt *string `json:"decidedAt,omitempty"`
}

// AllocationBudgetFilter selects GET /budgets/allocations.
type AllocationBudgetFilter struct {
	// Statuses are row statuses; Decided adds Approved and Rejected rows of the last 90 days.
	Statuses []string
	// Decided adds the Approved and Rejected rows of the last 90 days.
	Decided bool
	// LineIDs limits the lines; nil is every line.
	LineIDs []int
	// AllocationTypeID limits the list to one allocation type; 0 is every type.
	AllocationTypeID int
	// AllocationID limits the list to one allocation (still subject to every other condition).
	AllocationID string
	// Limit is the page size.
	Limit int
	// Offset is the number of rows skipped.
	Offset int
}

// AllocationBudgetsResponse is GET /budgets/allocations.
type AllocationBudgetsResponse struct {
	// Items are the rows of the page.
	Items []AllocationBudget `json:"items"`
	// Total is the number of rows the filter matches.
	Total int `json:"total"`
}

// AllocationBudgetDecisionRequest is POST /budgets/allocations/{allocationId}/decision.
// It applies only while the row is in the status the stage expects (Pending
// for OWNER, PendingLeadership for LEADERSHIP) on BudgetLineID.
type AllocationBudgetDecisionRequest struct {
	// Stage is BudgetStageOwner or BudgetStageLeadership.
	Stage string `json:"stage"`
	// Decision is BudgetApprovalApproved or BudgetApprovalRejected.
	Decision string `json:"decision"`
	// BudgetLineID is the line the approver decided on.
	BudgetLineID int `json:"budgetLineId"`
	// Reason is the rejection reason, nil when none was given.
	Reason *string `json:"reason"`
	// DecidedBy is the email of the approver.
	DecidedBy string `json:"decidedBy"`
	// OverBudget is whether the trip takes the line over budget (the backend decides).
	OverBudget bool `json:"overBudget"`
	// Breakdown is the figures the approver saw.
	Breakdown *BudgetBreakdown `json:"breakdown"`
	// StateKey is the stateKey of the row the approver was shown. Optional: when present and different from
	// the row's current key the decision is refused with a 409 and nothing changes.
	StateKey string `json:"stateKey"`
}

// AllocationBudgetDecision is the result of a decision or a resolve.
type AllocationBudgetDecision struct {
	// Record is the row after the call.
	Record AllocationBudget `json:"record"`
	// JobNumber is the trip the call created, nil when none.
	JobNumber *string `json:"jobNumber"`
	// TripCreated is whether the call created the trip.
	TripCreated bool `json:"tripCreated"`
	// Created is true only for the call that moved the allocation into its state
	// (inserted, restarted or decided afresh): the caller sends its email then, so
	// a repeat of the same call sends nothing.
	Created bool `json:"created"`
	// Refused is set (with status 200) when a decision was refused because the
	// allocation changed after the approvers were asked: the row was decided
	// afresh in the same transaction (Record, Created) and the caller asks the
	// owners again.
	Refused string `json:"refused,omitempty"`
}

// BudgetLeadershipApprovers is GET and PUT /budgets/leadership-approvers.
type BudgetLeadershipApprovers struct {
	// Emails are the leadership approvers' work emails.
	Emails []string `json:"emails"`
}

// BudgetLeadershipRequest is PUT /budgets/leadership-approvers.
type BudgetLeadershipRequest struct {
	// Emails are the leadership approvers' work emails, replacing the list.
	Emails []string `json:"emails"`
	// UpdatedBy is the email of the acting user.
	UpdatedBy string `json:"updatedBy"`
}

// BudgetLedgerAwaiting is an allocation waiting for
// a budget approval, for the ledger's "awaiting approval" figure.
type BudgetLedgerAwaiting struct {
	// AllocationID is the allocation waiting for approval.
	AllocationID string `json:"allocationId"`
	// BudgetLineID is the line it waits on.
	BudgetLineID *int `json:"budgetLineId"`
	// Country is the destination country, nil when unknown.
	Country *string `json:"country"`
	// StartDate is the allocation's first day (YYYY-MM-DD).
	StartDate string `json:"startDate"`
	// Status is the row's AllocationBudget* status.
	Status string `json:"status"`
}

// BudgetReconcile is POST /budgets/reconcile: what a pass did (or, with DryRun,
// would do). Results are the allocations whose state this pass changed. The
// pass never cancels a trip and never changes an Approved row.
type BudgetReconcile struct {
	// Results are the allocations whose state this pass changed.
	Results []AllocationBudgetDecision `json:"results"`
	// DryRun is true when nothing was written.
	DryRun bool `json:"dryRun"`
	// Missing counts the allocations (phase a) that had neither trip nor row and
	// were ensured, Evaluated the NoLine rows (phase c) evaluated again.
	Missing int `json:"missing"`
	// Evaluated counts the NoLine rows evaluated again.
	Evaluated int `json:"evaluated"`
	// Withdrawn counts open rows closed (withdrawn, or rejected when the allocation shows a
	// budget rejection that never reached the row) because their allocation is gone or no
	// longer qualifies (phase b). NeedsAttention counts Approved rows in that case:
	// left as they are, a person decides about the trip.
	Withdrawn int `json:"withdrawn"`
	// NeedsAttention counts Approved rows whose allocation no longer qualifies; they are left as they are.
	NeedsAttention int `json:"needsAttention"`
	// Failed counts the allocations a pass could not handle.
	Failed int `json:"failed"`
	// Capped is true when a per-pass cap stopped some work (the next pass continues),
	// Aborted when phase (b) found more orphans than the threshold and did nothing.
	Capped bool `json:"capped"`
	// Aborted is true when phase (b) found too many orphans and did nothing.
	Aborted bool `json:"aborted"`
	// AbortReason says why, when Aborted.
	AbortReason string `json:"abortReason,omitempty"`
}

// BudgetReconcileRequest is POST /budgets/reconcile. AllocationTypeID (> 0)
// limits the pass to the allocations waiting for a line on that type;
// AllocationIDs limits every phase to those allocations; DryRun changes nothing.
type BudgetReconcileRequest struct {
	// AllocationTypeID limits the pass to one allocation type; 0 is every type.
	AllocationTypeID int `json:"allocationTypeId"`
	// AllocationIDs limit every phase to these allocations.
	AllocationIDs []string `json:"allocationIds"`
	// DryRun changes nothing and reports what would change.
	DryRun bool `json:"dryRun"`
	// UpdatedBy is the actor recorded on the changes.
	UpdatedBy string `json:"updatedBy"`
}

// BudgetsState is GET /budgets/state: whether this entity applies budgets. The
// backend compares it with its own flag at start and on every sweep, so one
// side switched on without the other is seen and logged.
type BudgetsState struct {
	// Enabled is BUDGETS_ENABLED as the entity runs it. EffectiveFrom is the go-live
	// instant (RFC 3339 UTC; BUDGETS_EFFECTIVE_FROM or its default). TablesPresent is
	// whether the budget tables and columns exist. Applying is Enabled and TablesPresent
	// (the instant itself is always set: an unusable setting stops the entity at start).
	Enabled bool `json:"enabled"`
	// EffectiveFrom is the go-live instant (RFC 3339 UTC).
	EffectiveFrom *string `json:"effectiveFrom"`
	// TablesPresent is whether the budget tables and columns exist.
	TablesPresent bool `json:"tablesPresent"`
	// Applying is whether this entity applies budgets (Enabled and TablesPresent).
	Applying bool `json:"applying"`
}

// BudgetNotificationClaim is the body of the notification claim, done and release
// calls: ClaimID names the sender, StateKey the state (status#sequence) whose
// email is being sent.
type BudgetNotificationClaim struct {
	// ClaimID names the sender making the claim.
	ClaimID string `json:"claimId"`
	// StateKey is the state (status#sequence) whose email is claimed.
	StateKey string `json:"stateKey"`
}

// BudgetNotificationClaimResult is the answer to a claim: Claimed is true for
// exactly one caller per state, and only while that state is still the current
// one and its email has not been sent.
type BudgetNotificationClaimResult struct {
	// Claimed is whether this caller now owns the send.
	Claimed bool `json:"claimed"`
}

// BudgetNotificationsPending is GET /budgets/notifications/pending: rows whose
// current state has not been emailed and is not being sent.
type BudgetNotificationsPending struct {
	// Items are the rows whose email is due.
	Items []AllocationBudget `json:"items"`
}

// Page sizes and timings of the allocation budget lists and the notification pass.
const (
	// BudgetListDefault is the page size of GET /budgets/allocations when none is asked for.
	BudgetListDefault = 50
	// BudgetNotificationPageDefault and BudgetNotificationPageMax are the page size of the pending notification list.
	BudgetNotificationPageDefault = 50
	BudgetNotificationPageMax     = 200
	// BudgetNotificationGraceSeconds is how long a state is left to the sender that moved it before the sweep lists it.
	BudgetNotificationGraceSeconds = 60
)
