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
)

// BudgetAPI is what the Travel Budgets area needs from the Engagement Entity
// (DESIGN.md section 2). The entity answers 503 on every /budgets route until
// its budget tables exist.
type BudgetAPI interface {
	BudgetYears(ctx context.Context) ([]BudgetYear, error)
	BudgetLines(ctx context.Context, year int, includeRetired bool) ([]BudgetLine, error)
	// EnsureBudgetYear makes the entity roll a year with no lines over from the latest earlier year.
	EnsureBudgetYear(ctx context.Context, year int) error
	CreateBudgetLine(ctx context.Context, in BudgetLineCreate) (BudgetLine, error)
	UpdateBudgetLine(ctx context.Context, id int, in BudgetLineUpdate) (BudgetLine, error)
	// RetireBudgetLine soft-retires a line: trips keep it.
	RetireBudgetLine(ctx context.Context, id int, updatedBy string) error
	BudgetAllocationTypeRules(ctx context.Context) ([]BudgetAllocationTypeRule, error)
	SaveBudgetAllocationTypeRule(ctx context.Context, allocationTypeID int, in BudgetRuleSave) (BudgetAllocationTypeRule,
		error)
	BudgetTrip(ctx context.Context, jobNumber string) (BudgetTrip, error)
	BudgetLedger(ctx context.Context, from, to string, unassigned bool) (BudgetLedger, error)

	// AllocationBudgets lists the budget decisions of allocations (the trip
	// exists only once the budget is approved).
	AllocationBudgets(ctx context.Context, f AllocationBudgetFilter) (AllocationBudgetPage, error)
	// AllocationBudget returns one decision, a 404 UpstreamError when none.
	AllocationBudget(ctx context.Context, allocationID string) (AllocationBudget, error)
	// DecideAllocationBudget applies one owner or leadership decision. The
	// entity answers 409 when the allocation is not waiting for it, and
	// creates the trip when the decision completes the budget.
	DecideAllocationBudget(ctx context.Context, allocationID string,
		in AllocationBudgetDecisionRequest) (AllocationBudgetDecision, error)
	// ChangeAllocationBudgetLine sets another line on a Rejected allocation (a
	// super admin's act) and restarts the flow on it.
	ChangeAllocationBudgetLine(ctx context.Context, allocationID string, lineID int,
		updatedBy string) (AllocationBudgetDecision, error)
	LeadershipApprovers(ctx context.Context) ([]string, error)
	SaveLeadershipApprovers(ctx context.Context, emails []string, updatedBy string) ([]string, error)
	// ReconcileAllocationBudgets asks the entity to repair what a crash or failure left behind (see
	// BudgetReconcileRequest). It never cancels a trip.
	ReconcileAllocationBudgets(ctx context.Context, in BudgetReconcileRequest) (BudgetReconcile, error)
	// BudgetsState says whether the entity applies budgets (its flag, go-live instant and tables).
	BudgetsState(ctx context.Context) (BudgetsState, error)
	// PendingAllocationNotifications lists rows whose current state has not been emailed and is not being sent.
	PendingAllocationNotifications(ctx context.Context, limit int) ([]AllocationBudget, error)
	// ClaimAllocationNotification makes the caller the one sender of the state's email (true for one caller only).
	ClaimAllocationNotification(ctx context.Context, allocationID, claimID, stateKey string) (bool, error)
	// AllocationNotificationDone records that the claimed state was emailed.
	AllocationNotificationDone(ctx context.Context, allocationID, claimID, stateKey string) error
	// ReleaseAllocationNotification gives a claim up after a failed send, so a later pass retries.
	ReleaseAllocationNotification(ctx context.Context, allocationID, claimID, stateKey string) error
}

// BudgetYear is a budget year with its date bounds.
type BudgetYear struct {
	Year      int    `json:"year"`
	StartDate string `json:"startDate"`
	EndDate   string `json:"endDate"`
	IsActive  bool   `json:"isActive"`
}

// BudgetLine is one budget line of a year.
type BudgetLine struct {
	ID           int      `json:"id"`
	Year         int      `json:"year"`
	Code         string   `json:"code"`
	FunctionName string   `json:"functionName"`
	SubFunction  string   `json:"subFunction"`
	HolderEmails []string `json:"holderEmails"`
	AmountUSD    float64  `json:"amountUsd"`
	// ApprovalRequired: trips on the line need one of its owners to approve.
	ApprovalRequired bool    `json:"approvalRequired"`
	Status           string  `json:"status"`
	SortOrder        int     `json:"sortOrder"`
	UpdatedBy        *string `json:"updatedBy"`
	UpdatedAt        *string `json:"updatedAt"`
}

// BudgetLineCreate is POST /budgets/lines.
type BudgetLineCreate struct {
	Year         int       `json:"year"`
	Code         string    `json:"code"`
	FunctionName string    `json:"functionName"`
	SubFunction  string    `json:"subFunction"`
	HolderEmails *[]string `json:"holderEmails,omitempty"`
	AmountUSD    float64   `json:"amountUsd"`
	SortOrder    int       `json:"sortOrder"`
	// ApprovalRequired false is sent as absent: the entity default is off.
	ApprovalRequired *bool  `json:"approvalRequired,omitempty"`
	CreatedBy        string `json:"createdBy"`
}

// BudgetLineUpdate is PUT /budgets/lines/{id}: every field is sent, the code
// and year never change.
type BudgetLineUpdate struct {
	FunctionName string    `json:"functionName"`
	SubFunction  string    `json:"subFunction"`
	HolderEmails *[]string `json:"holderEmails,omitempty"`
	AmountUSD    float64   `json:"amountUsd"`
	SortOrder    int       `json:"sortOrder"`
	Status       string    `json:"status"`
	// ApprovalRequired, when set, changes the switch; nil leaves it.
	ApprovalRequired *bool  `json:"approvalRequired,omitempty"`
	UpdatedBy        string `json:"updatedBy"`
}

// BudgetAllocationTypeRule says how an allocation type picks a line.
type BudgetAllocationTypeRule struct {
	AllocationTypeID int     `json:"allocationTypeId"`
	RuleKind         string  `json:"ruleKind"`
	LineCode         *string `json:"lineCode"`
}

// BudgetRuleSave is PUT /budgets/allocation-type-rules/{allocationTypeId}.
type BudgetRuleSave struct {
	RuleKind  string  `json:"ruleKind"`
	LineCode  *string `json:"lineCode"`
	UpdatedBy string  `json:"updatedBy"`
}

// BudgetTrip is a trip with its budget row (TripBudget).
type BudgetTrip struct {
	JobNumber      string  `json:"jobNumber"`
	TravellerEmail *string `json:"travellerEmail"`
	Country        *string `json:"country"`
	StartDate      *string `json:"startDate"`
	EndDate        *string `json:"endDate"`
	Status         *string `json:"status"`
	EngagementID   *string `json:"engagementId"`
	EngagementType *string `json:"engagementType"`
	CustomerName   *string `json:"customerName"`
	BudgetYear     *int    `json:"budgetYear"`
	BudgetLineID   *int    `json:"budgetLineId"`
	RateDate       *string `json:"rateDate"`
	HasRow         bool    `json:"hasRow"`
	// AddedBy is the allocator. AgentEmails (single-trip read only) are the
	// active people of the assigned travel agency.
	AddedBy     *string  `json:"addedBy"`
	AgentEmails []string `json:"agentEmails"`
	// ApprovalStatus is Pending, Approved or Rejected; nil when no approval is needed.
	ApprovalStatus    *string `json:"approvalStatus"`
	ApprovalReason    *string `json:"approvalReason"`
	ApprovalDecidedBy *string `json:"approvalDecidedBy"`
	ApprovalDecidedAt *string `json:"approvalDecidedAt"`
}

// BudgetLedgerTrip is a trip of the ledger range with its line.
type BudgetLedgerTrip struct {
	JobNumber    string  `json:"jobNumber"`
	BudgetLineID *int    `json:"budgetLineId"`
	Status       string  `json:"status"`
	Country      *string `json:"country"`
	StartDate    string  `json:"startDate"`
	EndDate      *string `json:"endDate"`
	RateDate     *string `json:"rateDate"`
	// ApprovalStatus is the v1 approval of the trip (nil when none).
	ApprovalStatus *string `json:"approvalStatus"`
}

// BudgetLedgerCost is the sum of one trip's cost per source and currency.
type BudgetLedgerCost struct {
	JobNumber string  `json:"jobNumber"`
	Source    string  `json:"source"`
	Currency  string  `json:"currency"`
	Amount    float64 `json:"amount"`
}

// BudgetLedgerUnassigned is travel spend that names no trip, per month.
type BudgetLedgerUnassigned struct {
	Source   string  `json:"source"`
	Month    string  `json:"month"`
	Currency string  `json:"currency"`
	Amount   float64 `json:"amount"`
}

// BudgetLedger is the trips and costs of a date range.
type BudgetLedger struct {
	From             string                   `json:"from"`
	To               string                   `json:"to"`
	ExpenseAvailable bool                     `json:"expenseAvailable"`
	Truncated        bool                     `json:"truncated"`
	Trips            []BudgetLedgerTrip       `json:"trips"`
	Costs            []BudgetLedgerCost       `json:"costs"`
	Unassigned       []BudgetLedgerUnassigned `json:"unassigned"`
	// Awaiting are the allocations (and pre-existing trips) waiting for a budget
	// approval, owner or leadership. Their costs are not in Trips.
	Awaiting []BudgetLedgerAwaiting `json:"awaiting"`
	// AwaitingTruncated: more were waiting than the ledger returns.
	AwaitingTruncated bool `json:"awaitingTruncated"`
}

// BudgetLedgerAwaiting is an allocation or pre-existing trip waiting for approval.
type BudgetLedgerAwaiting struct {
	AllocationID string  `json:"allocationId"`
	JobNumber    *string `json:"jobNumber"`
	BudgetLineID *int    `json:"budgetLineId"`
	Country      *string `json:"country"`
	StartDate    string  `json:"startDate"`
	Status       string  `json:"status"`
}

// BudgetYears calls GET /budgets/years.
func (c *HTTPClient) BudgetYears(ctx context.Context) ([]BudgetYear, error) {
	var out struct {
		Years []BudgetYear `json:"years"`
	}
	if err := c.rest.Get(ctx, "/budgets/years", &out); err != nil {
		return nil, err
	}
	return out.Years, nil
}

// EnsureBudgetYear calls GET /budgets/lines?year=&ensureYear=true and discards the lines.
func (c *HTTPClient) EnsureBudgetYear(ctx context.Context, year int) error {
	var out struct{}
	return c.rest.Get(ctx, withQuery("/budgets/lines", url.Values{"year": {strconv.Itoa(year)}, "ensureYear": {"true"}}), &out)
}

// BudgetLines calls GET /budgets/lines.
func (c *HTTPClient) BudgetLines(ctx context.Context, year int, includeRetired bool) ([]BudgetLine, error) {
	q := url.Values{"year": {strconv.Itoa(year)}}
	if includeRetired {
		q.Set("includeRetired", "true")
	}
	var out struct {
		Lines []BudgetLine `json:"lines"`
	}
	if err := c.rest.Get(ctx, withQuery("/budgets/lines", q), &out); err != nil {
		return nil, err
	}
	return out.Lines, nil
}

// CreateBudgetLine calls POST /budgets/lines.
func (c *HTTPClient) CreateBudgetLine(ctx context.Context, in BudgetLineCreate) (BudgetLine, error) {
	var out BudgetLine
	err := c.rest.Post(ctx, "/budgets/lines", in, &out)
	return out, err
}

// UpdateBudgetLine calls PUT /budgets/lines/{id}.
func (c *HTTPClient) UpdateBudgetLine(ctx context.Context, id int, in BudgetLineUpdate) (BudgetLine, error) {
	var out BudgetLine
	err := c.rest.Do(ctx, http.MethodPut, "/budgets/lines/"+strconv.Itoa(id), in, &out)
	return out, err
}

// RetireBudgetLine calls DELETE /budgets/lines/{id}.
func (c *HTTPClient) RetireBudgetLine(ctx context.Context, id int, updatedBy string) error {
	path := withQuery("/budgets/lines/"+strconv.Itoa(id), url.Values{"updatedBy": {updatedBy}})
	return c.rest.Do(ctx, http.MethodDelete, path, nil, nil)
}

// BudgetAllocationTypeRules calls GET /budgets/allocation-type-rules.
func (c *HTTPClient) BudgetAllocationTypeRules(ctx context.Context) ([]BudgetAllocationTypeRule, error) {
	var out struct {
		Rules []BudgetAllocationTypeRule `json:"rules"`
	}
	if err := c.rest.Get(ctx, "/budgets/allocation-type-rules", &out); err != nil {
		return nil, err
	}
	return out.Rules, nil
}

// SaveBudgetAllocationTypeRule calls PUT /budgets/allocation-type-rules/{allocationTypeId}.
func (c *HTTPClient) SaveBudgetAllocationTypeRule(ctx context.Context, allocationTypeID int,
	in BudgetRuleSave) (BudgetAllocationTypeRule, error) {
	var out BudgetAllocationTypeRule
	err := c.rest.Do(ctx, http.MethodPut, "/budgets/allocation-type-rules/"+strconv.Itoa(allocationTypeID), in, &out)
	return out, err
}

// BudgetTrip calls GET /budgets/trips/{jobNumber}.
func (c *HTTPClient) BudgetTrip(ctx context.Context, jobNumber string) (BudgetTrip, error) {
	var out BudgetTrip
	err := c.rest.Get(ctx, "/budgets/trips/"+pathSegment(jobNumber), &out)
	return out, err
}

// BudgetLedger calls GET /budgets/ledger.
func (c *HTTPClient) BudgetLedger(ctx context.Context, from, to string, unassigned bool) (BudgetLedger, error) {
	q := url.Values{"from": {from}, "to": {to}}
	if unassigned {
		q.Set("unassigned", "true")
	}
	var out BudgetLedger
	err := c.rest.Get(ctx, withQuery("/budgets/ledger", q), &out)
	return out, err
}
