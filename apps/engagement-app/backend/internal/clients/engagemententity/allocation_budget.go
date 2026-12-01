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

package engagemententity

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Statuses of an allocation's budget decision, holds a request can ask for and
// decision stages (entity allocation_budget).
const (
	AllocationBudgetPreparing         = "Preparing"
	AllocationBudgetNoLine            = "NoLine"
	AllocationBudgetPending           = "Pending"
	AllocationBudgetPendingLeadership = "PendingLeadership"
	AllocationBudgetApproved          = "Approved"
	AllocationBudgetRejected          = "Rejected"
	AllocationBudgetWithdrawn         = "Withdrawn"

	BudgetStageOwner      = "OWNER"
	BudgetStageLeadership = "LEADERSHIP"
)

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
	OverByUSD           float64  `json:"overByUsd"`
	IncompleteFigures   bool     `json:"incompleteFigures"`
	Note                *string  `json:"note"`
}

// AllocationBudget is the budget decision of one allocation.
type AllocationBudget struct {
	AllocationID        string           `json:"allocationId"`
	Status              string           `json:"status"`
	BudgetYear          *int             `json:"budgetYear"`
	BudgetLineID        *int             `json:"budgetLineId"`
	AllocationTypeID    *int             `json:"allocationTypeId"`
	EngagementID        string           `json:"engagementId"`
	TravellerEmail      string           `json:"travellerEmail"`
	StartDate           string           `json:"startDate"`
	EndDate             string           `json:"endDate"`
	Country             *string          `json:"country"`
	AllocationType      *string          `json:"allocationType"`
	CustomerName        *string          `json:"customerName"`
	AddedBy             string           `json:"addedBy"`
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
	// StateKey names the state (status#sequence) and NotifiedKey the state whose email
	// was sent: the email is due while they differ.
	StateKey    string `json:"stateKey"`
	NotifiedKey string `json:"notifiedKey"`
	// ConfirmNotifiedKey is the Approved state whose allocation confirmation was sent (tracked apart).
	ConfirmNotifiedKey string `json:"confirmNotifiedKey"`
	// Fingerprint is never sent by the entity; fakes use it to follow the entity's rules.
	Fingerprint string `json:"-"`
}

// AllocationBudgetRef is the budget state of an allocation row in a search.
type AllocationBudgetRef struct {
	Status       string  `json:"status"`
	BudgetLineID *int    `json:"budgetLineId"`
	BudgetYear   *int    `json:"budgetYear"`
	Reason       *string `json:"reason"`
	AddedBy      string  `json:"addedBy"`
}

// AllocationBudgetFilter selects the decisions. Statuses are row statuses,
// Decided adds Approved and Rejected rows of the last 90 days, LineIDs nil is
// every line.
type AllocationBudgetFilter struct {
	Statuses         []string
	Decided          bool
	LineIDs          []int
	AllocationTypeID int
	// AllocationID limits the list to one allocation.
	AllocationID string
	Limit        int
	Offset       int
}

// AllocationBudgetPage is one page of decisions.
type AllocationBudgetPage struct {
	Items []AllocationBudget `json:"items"`
	Total int                `json:"total"`
}

// AllocationBudgetDecisionRequest is one owner or leadership decision.
type AllocationBudgetDecisionRequest struct {
	Stage        string           `json:"stage"`
	Decision     string           `json:"decision"`
	BudgetLineID int              `json:"budgetLineId"`
	Reason       *string          `json:"reason,omitempty"`
	DecidedBy    string           `json:"decidedBy"`
	OverBudget   bool             `json:"overBudget"`
	Breakdown    *BudgetBreakdown `json:"breakdown,omitempty"`
	// StateKey is the state the approver was shown: the entity refuses (409) a decision on another state.
	StateKey string `json:"stateKey,omitempty"`
}

// AllocationBudgetDecision is the result of a decision or a resolve.
type AllocationBudgetDecision struct {
	Record      AllocationBudget `json:"record"`
	JobNumber   *string          `json:"jobNumber"`
	TripCreated bool             `json:"tripCreated"`
	// Created: this call moved the allocation into its state (send the email now).
	Created bool `json:"created"`
	// Refused is set when a decision was refused because the allocation changed
	// after the approver was asked: the row was decided afresh (Record, Created).
	Refused string `json:"refused,omitempty"`
}

// BudgetReconcile is what a reconciliation pass did (or, with DryRun, would do). It never
// cancels a trip and never changes an Approved row: those are only counted in NeedsAttention.
type BudgetReconcile struct {
	Results        []AllocationBudgetDecision `json:"results"`
	DryRun         bool                       `json:"dryRun"`
	Missing        int                        `json:"missing"`
	Evaluated      int                        `json:"evaluated"`
	Withdrawn      int                        `json:"withdrawn"`
	NeedsAttention int                        `json:"needsAttention"`
	Failed         int                        `json:"failed"`
	Capped         bool                       `json:"capped"`
	Aborted        bool                       `json:"aborted"`
	AbortReason    string                     `json:"abortReason,omitempty"`
}

// BudgetReconcileRequest is a reconciliation pass: AllocationTypeID > 0 continues only the
// allocations of that type that wait for a line, AllocationIDs limits every phase, DryRun writes nothing.
type BudgetReconcileRequest struct {
	AllocationTypeID int      `json:"allocationTypeId"`
	AllocationIDs    []string `json:"allocationIds,omitempty"`
	DryRun           bool     `json:"dryRun"`
	UpdatedBy        string   `json:"updatedBy"`
}

// BudgetsState is what the entity says about whether it applies budgets.
type BudgetsState struct {
	Enabled       bool    `json:"enabled"`
	EffectiveFrom *string `json:"effectiveFrom"`
	TablesPresent bool    `json:"tablesPresent"`
	Applying      bool    `json:"applying"`
}

// notificationClaim is the body of the notification claim, done and release calls.
type notificationClaim struct {
	ClaimID  string `json:"claimId"`
	StateKey string `json:"stateKey"`
}

// AllocationBudgets calls GET /budgets/allocations.
func (c *HTTPClient) AllocationBudgets(ctx context.Context, f AllocationBudgetFilter) (AllocationBudgetPage, error) {
	q := url.Values{"limit": {strconv.Itoa(f.Limit)}, "offset": {strconv.Itoa(f.Offset)}}
	status := append([]string{}, f.Statuses...)
	if f.Decided {
		status = append(status, "decided")
	}
	if len(status) > 0 {
		q.Set("status", strings.Join(status, ","))
	}
	if f.LineIDs != nil {
		ids := make([]string, len(f.LineIDs))
		for i, id := range f.LineIDs {
			ids[i] = strconv.Itoa(id)
		}
		q.Set("lineIds", strings.Join(ids, ","))
	}
	if f.AllocationTypeID > 0 {
		q.Set("allocationTypeId", strconv.Itoa(f.AllocationTypeID))
	}
	if f.AllocationID != "" {
		q.Set("allocationId", f.AllocationID)
	}
	var out AllocationBudgetPage
	err := c.rest.Get(ctx, withQuery("/budgets/allocations", q), &out)
	return out, err
}

// AllocationBudget calls GET /budgets/allocations/{allocationId}.
func (c *HTTPClient) AllocationBudget(ctx context.Context, allocationID string) (AllocationBudget, error) {
	var out AllocationBudget
	err := c.rest.Get(ctx, "/budgets/allocations/"+pathSegment(allocationID), &out)
	return out, err
}

// DecideAllocationBudget calls POST /budgets/allocations/{allocationId}/decision.
func (c *HTTPClient) DecideAllocationBudget(ctx context.Context, allocationID string,
	in AllocationBudgetDecisionRequest) (AllocationBudgetDecision, error) {
	var out AllocationBudgetDecision
	err := c.rest.Post(ctx, "/budgets/allocations/"+pathSegment(allocationID)+"/decision", in, &out)
	return out, err
}

// allocationBudgetLine is the body of a line change of an allocation.
type allocationBudgetLine struct {
	BudgetLineID int    `json:"budgetLineId"`
	UpdatedBy    string `json:"updatedBy"`
}

// ChangeAllocationBudgetLine calls PUT /budgets/allocations/{allocationId}/line.
func (c *HTTPClient) ChangeAllocationBudgetLine(ctx context.Context, allocationID string, lineID int,
	updatedBy string) (AllocationBudgetDecision, error) {
	var out AllocationBudgetDecision
	err := c.rest.Do(ctx, http.MethodPut, "/budgets/allocations/"+pathSegment(allocationID)+"/line",
		allocationBudgetLine{lineID, updatedBy}, &out)
	return out, err
}

// leadershipApprovers is the body of the leadership approvers calls.
type leadershipApprovers struct {
	Emails    []string `json:"emails"`
	UpdatedBy string   `json:"updatedBy,omitempty"`
}

// LeadershipApprovers calls GET /budgets/leadership-approvers.
func (c *HTTPClient) LeadershipApprovers(ctx context.Context) ([]string, error) {
	var out leadershipApprovers
	err := c.rest.Get(ctx, "/budgets/leadership-approvers", &out)
	return out.Emails, err
}

// SaveLeadershipApprovers calls PUT /budgets/leadership-approvers.
func (c *HTTPClient) SaveLeadershipApprovers(ctx context.Context, emails []string, updatedBy string) ([]string, error) {
	var out leadershipApprovers
	err := c.rest.Do(ctx, http.MethodPut, "/budgets/leadership-approvers", leadershipApprovers{emails, updatedBy}, &out)
	return out.Emails, err
}

// ReconcileAllocationBudgets calls POST /budgets/reconcile.
func (c *HTTPClient) ReconcileAllocationBudgets(ctx context.Context, in BudgetReconcileRequest) (BudgetReconcile,
	error) {
	var out BudgetReconcile
	err := c.rest.Post(ctx, "/budgets/reconcile", in, &out)
	return out, err
}

// BudgetsState calls GET /budgets/state.
func (c *HTTPClient) BudgetsState(ctx context.Context) (BudgetsState, error) {
	var out BudgetsState
	err := c.rest.Get(ctx, "/budgets/state", &out)
	return out, err
}

// PendingAllocationNotifications calls GET /budgets/notifications/pending: rows whose current
// state has not been emailed and is not being sent.
func (c *HTTPClient) PendingAllocationNotifications(ctx context.Context, limit int) ([]AllocationBudget, error) {
	var out struct {
		Items []AllocationBudget `json:"items"`
	}
	err := c.rest.Get(ctx, "/budgets/notifications/pending?limit="+strconv.Itoa(limit), &out)
	return out.Items, err
}

// ClaimAllocationNotification calls POST /budgets/allocations/{id}/notification/claim: true for
// exactly one caller per state.
func (c *HTTPClient) ClaimAllocationNotification(ctx context.Context, allocationID, claimID, stateKey string) (bool,
	error) {
	var out struct {
		Claimed bool `json:"claimed"`
	}
	err := c.rest.Post(ctx, "/budgets/allocations/"+pathSegment(allocationID)+"/notification/claim",
		notificationClaim{claimID, stateKey}, &out)
	return out.Claimed, err
}

// AllocationNotificationDone calls POST /budgets/allocations/{id}/notification/done.
func (c *HTTPClient) AllocationNotificationDone(ctx context.Context, allocationID, claimID, stateKey string) error {
	return c.rest.Post(ctx, "/budgets/allocations/"+pathSegment(allocationID)+"/notification/done",
		notificationClaim{claimID, stateKey}, nil)
}

// ReleaseAllocationNotification calls POST /budgets/allocations/{id}/notification/release.
func (c *HTTPClient) ReleaseAllocationNotification(ctx context.Context, allocationID, claimID, stateKey string) error {
	return c.rest.Post(ctx, "/budgets/allocations/"+pathSegment(allocationID)+"/notification/release",
		notificationClaim{claimID, stateKey}, nil)
}
