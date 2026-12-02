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
	LineBudgetUSD       float64  `json:"lineBudgetUsd"`
	SpentUSD            float64  `json:"spentUsd"`
	UpcomingUSD         float64  `json:"upcomingUsd"`
	AwaitingApprovalUSD float64  `json:"awaitingApprovalUsd"`
	LeftUSD             float64  `json:"leftUsd"`
	TypicalCostUSD      *float64 `json:"typicalCostUsd"`
	OverBudget          bool     `json:"overBudget"`
	// OverByUSD is how far the trip takes the line over budget.
	OverByUSD float64 `json:"overByUsd"`
	// IncompleteFigures: some costs of the line could not be converted to USD
	// (no rate exists), so the figures may be too low and the line is treated as
	// over budget. Note says so for people.
	IncompleteFigures bool    `json:"incompleteFigures"`
	Note              *string `json:"note"`
}

// AllocationBudget is one allocation_budget row.
type AllocationBudget struct {
	AllocationID string `json:"allocationId"`
	// Status is one of the AllocationBudget* statuses.
	Status           string  `json:"status"`
	BudgetYear       *int    `json:"budgetYear"`
	BudgetLineID     *int    `json:"budgetLineId"`
	AllocationTypeID *int    `json:"allocationTypeId"`
	EngagementID     string  `json:"engagementId"`
	TravellerEmail   string  `json:"travellerEmail"`
	StartDate        string  `json:"startDate"`
	EndDate          string  `json:"endDate"`
	Country          *string `json:"country"`
	AllocationType   *string `json:"allocationType"`
	CustomerName     *string `json:"customerName"`
	AddedBy          string  `json:"addedBy"`
	// OverBudget and Breakdown are what the deciding server computed for the line.
	OverBudget          bool             `json:"overBudget"`
	Breakdown           *BudgetBreakdown `json:"breakdown"`
	OwnerDecidedBy      *string          `json:"ownerDecidedBy"`
	OwnerDecidedAt      *string          `json:"ownerDecidedAt"`
	LeadershipDecidedBy *string          `json:"leadershipDecidedBy"`
	LeadershipDecidedAt *string          `json:"leadershipDecidedAt"`
	RejectedStage       *string          `json:"rejectedStage"`
	Reason              *string          `json:"reason"`
	JobNumber           *string          `json:"jobNumber"`
	CreatedAt           string           `json:"createdAt"`
	UpdatedAt           *string          `json:"updatedAt"`
	// Fingerprint is the hash of the trip inputs the approvers were asked
	// about. Internal: it is never written to a response.
	Fingerprint string `json:"-"`
	// StateKey names the state (status#sequence) and NotifiedKey the state whose email
	// was sent: the email is due while they differ.
	StateKey    string `json:"stateKey"`
	NotifiedKey string `json:"notifiedKey"`
	// ConfirmNotifiedKey is the Approved state whose allocation confirmation email was sent (tracked apart).
	ConfirmNotifiedKey string `json:"confirmNotifiedKey"`
}

// AllocationBudgetRef is the budget state of an allocation row in a search.
type AllocationBudgetRef struct {
	Status       string  `json:"status"`
	BudgetLineID *int    `json:"budgetLineId"`
	BudgetYear   *int    `json:"budgetYear"`
	Reason       *string `json:"reason"`
	AddedBy      string  `json:"addedBy"`
	// RejectedStage (OWNER or LEADERSHIP), DecidedBy and DecidedAt say who rejected it and when; left out otherwise.
	RejectedStage *string `json:"rejectedStage,omitempty"`
	DecidedBy     *string `json:"decidedBy,omitempty"`
	DecidedAt     *string `json:"decidedAt,omitempty"`
}

// AllocationBudgetFilter selects GET /budgets/allocations.
type AllocationBudgetFilter struct {
	// Statuses are row statuses; Decided adds Approved and Rejected rows of the last 90 days.
	Statuses []string
	Decided  bool
	// LineIDs limits the lines; nil is every line.
	LineIDs          []int
	AllocationTypeID int
	// AllocationID limits the list to one allocation (still subject to every other condition).
	AllocationID string
	Limit        int
	Offset       int
}

// AllocationBudgetsResponse is GET /budgets/allocations.
type AllocationBudgetsResponse struct {
	Items []AllocationBudget `json:"items"`
	Total int                `json:"total"`
}

// AllocationBudgetDecisionRequest is POST /budgets/allocations/{allocationId}/decision.
// It applies only while the row is in the status the stage expects (Pending
// for OWNER, PendingLeadership for LEADERSHIP) on BudgetLineID.
type AllocationBudgetDecisionRequest struct {
	// Stage is BudgetStageOwner or BudgetStageLeadership.
	Stage string `json:"stage"`
	// Decision is BudgetApprovalApproved or BudgetApprovalRejected.
	Decision     string           `json:"decision"`
	BudgetLineID int              `json:"budgetLineId"`
	Reason       *string          `json:"reason"`
	DecidedBy    string           `json:"decidedBy"`
	OverBudget   bool             `json:"overBudget"`
	Breakdown    *BudgetBreakdown `json:"breakdown"`
	// StateKey is the stateKey of the row the approver was shown. Optional: when present and different from
	// the row's current key the decision is refused with a 409 and nothing changes.
	StateKey string `json:"stateKey"`
}

// AllocationBudgetDecision is the result of a decision or a resolve.
type AllocationBudgetDecision struct {
	Record      AllocationBudget `json:"record"`
	JobNumber   *string          `json:"jobNumber"`
	TripCreated bool             `json:"tripCreated"`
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
	Emails []string `json:"emails"`
}

// BudgetLeadershipRequest is PUT /budgets/leadership-approvers.
type BudgetLeadershipRequest struct {
	Emails    []string `json:"emails"`
	UpdatedBy string   `json:"updatedBy"`
}

// BudgetLedgerAwaiting is an allocation waiting for
// a budget approval, for the ledger's "awaiting approval" figure.
type BudgetLedgerAwaiting struct {
	AllocationID string  `json:"allocationId"`
	BudgetLineID *int    `json:"budgetLineId"`
	Country      *string `json:"country"`
	StartDate    string  `json:"startDate"`
	Status       string  `json:"status"`
}

// BudgetReconcile is POST /budgets/reconcile: what a pass did (or, with DryRun,
// would do). Results are the allocations whose state this pass changed. The
// pass never cancels a trip and never changes an Approved row.
type BudgetReconcile struct {
	Results []AllocationBudgetDecision `json:"results"`
	DryRun  bool                       `json:"dryRun"`
	// Missing counts the allocations (phase a) that had neither trip nor row and
	// were ensured, Evaluated the NoLine rows (phase c) evaluated again.
	Missing   int `json:"missing"`
	Evaluated int `json:"evaluated"`
	// Withdrawn counts open rows closed because their allocation is gone or no
	// longer qualifies (phase b). NeedsAttention counts Approved rows in that case:
	// left as they are, a person decides about the trip.
	Withdrawn      int `json:"withdrawn"`
	NeedsAttention int `json:"needsAttention"`
	// Failed counts the allocations a pass could not handle.
	Failed int `json:"failed"`
	// Capped is true when a per-pass cap stopped some work (the next pass continues),
	// Aborted when phase (b) found more orphans than the threshold and did nothing.
	Capped      bool   `json:"capped"`
	Aborted     bool   `json:"aborted"`
	AbortReason string `json:"abortReason,omitempty"`
}

// BudgetReconcileRequest is POST /budgets/reconcile. AllocationTypeID (> 0)
// limits the pass to the allocations waiting for a line on that type;
// AllocationIDs limits every phase to those allocations; DryRun changes nothing.
type BudgetReconcileRequest struct {
	AllocationTypeID int      `json:"allocationTypeId"`
	AllocationIDs    []string `json:"allocationIds"`
	DryRun           bool     `json:"dryRun"`
	UpdatedBy        string   `json:"updatedBy"`
}

// BudgetsState is GET /budgets/state: whether this entity applies budgets. The
// backend compares it with its own flag at start and on every sweep, so one
// side switched on without the other is seen and logged.
type BudgetsState struct {
	// Enabled is BUDGETS_ENABLED as the entity runs it. EffectiveFrom is the go-live
	// instant (RFC 3339 UTC; BUDGETS_EFFECTIVE_FROM or its default). TablesPresent is
	// whether the budget tables and columns exist. Applying is Enabled and TablesPresent
	// (the instant itself is always set: an unusable setting stops the entity at start).
	Enabled       bool    `json:"enabled"`
	EffectiveFrom *string `json:"effectiveFrom"`
	TablesPresent bool    `json:"tablesPresent"`
	Applying      bool    `json:"applying"`
}

// BudgetNotificationClaim is the body of the notification claim, done and release
// calls: ClaimID names the sender, StateKey the state (status#sequence) whose
// email is being sent.
type BudgetNotificationClaim struct {
	ClaimID  string `json:"claimId"`
	StateKey string `json:"stateKey"`
}

// BudgetNotificationClaimResult is the answer to a claim: Claimed is true for
// exactly one caller per state, and only while that state is still the current
// one and its email has not been sent.
type BudgetNotificationClaimResult struct {
	Claimed bool `json:"claimed"`
}

// BudgetNotificationsPending is GET /budgets/notifications/pending: rows whose
// current state has not been emailed and is not being sent.
type BudgetNotificationsPending struct {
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
