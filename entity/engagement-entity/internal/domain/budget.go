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

// Travel budgets (travelapp). See Resources/travelapp_table_update_v1.2.0.sql.

// Budget line statuses.
const (
	BudgetLineActive  = "Active"
	BudgetLineRetired = "Retired"
)

// Allocation type rule kinds.
const (
	BudgetRuleLine = "LINE"
	BudgetRuleNone = "NONE"
)

// Decisions on a trip on a line that requires approval.
const (
	BudgetApprovalApproved = "Approved"
	BudgetApprovalRejected = "Rejected"
)

// BudgetApprovalDecidedDays is how far back the decided rows of GET /budgets/allocations reach.
const BudgetApprovalDecidedDays = 90

// BudgetListMax caps the page size of the budget lists (GET /budgets/allocations).
const BudgetListMax = 200

// BudgetHoldersMax caps the holders of one line.
const BudgetHoldersMax = 10

// BudgetYear is a budget year (GET /budgets/years).
type BudgetYear struct {
	// Year is the calendar year.
	Year int `json:"year"`
	// StartDate is the first day of the year (YYYY-MM-DD).
	StartDate string `json:"startDate"`
	// EndDate is the last day of the year (YYYY-MM-DD).
	EndDate string `json:"endDate"`
	// IsActive is always true: every year that has a line is listed.
	IsActive bool `json:"isActive"`
}

// BudgetYearsResponse is GET /budgets/years.
type BudgetYearsResponse struct {
	// Years are the budget years that have lines.
	Years []BudgetYear `json:"years"`
}

// BudgetLine is one budget line of a year.
type BudgetLine struct {
	// ID is the line's identifier.
	ID int `json:"id"`
	// Year is the budget year the line belongs to.
	Year int `json:"year"`
	// Code names the line; the same code recurs in every year.
	Code string `json:"code"`
	// FunctionName is the function the line funds.
	FunctionName string `json:"functionName"`
	// SubFunction is the sub-function within FunctionName.
	SubFunction string `json:"subFunction"`
	// HolderEmails are the work emails of the line's holders, sorted.
	HolderEmails []string `json:"holderEmails"`
	// AmountUSD is the line's budget for the year.
	AmountUSD float64 `json:"amountUsd"`
	// ApprovalRequired: trips on the line need approval from one of its owners, or from a super
	// admin when it has none. It is the stored value, the one ensure and the decisions apply.
	ApprovalRequired bool `json:"approvalRequired"`
	// Status is BudgetLineActive or BudgetLineRetired.
	Status string `json:"status"`
	// SortOrder orders the lines of a year in lists.
	SortOrder int `json:"sortOrder"`
	// UpdatedBy is the email of the last editor, nil when unset.
	UpdatedBy *string `json:"updatedBy"`
	// UpdatedAt is the time of the last edit, nil when unset.
	UpdatedAt *string `json:"updatedAt"`
}

// BudgetLinesResponse is GET /budgets/lines.
type BudgetLinesResponse struct {
	// Lines are the lines of the year asked for.
	Lines []BudgetLine `json:"lines"`
}

// BudgetLineCreateRequest is POST /budgets/lines.
type BudgetLineCreateRequest struct {
	// Year is the budget year of the new line.
	Year int `json:"year"`
	// Code is the new line's code, unique within the year.
	Code string `json:"code"`
	// FunctionName is the function the line funds.
	FunctionName string `json:"functionName"`
	// SubFunction is the sub-function within FunctionName.
	SubFunction string `json:"subFunction"`
	// HolderEmails, when sent, is the whole set of holders.
	HolderEmails *[]string `json:"holderEmails"`
	// AmountUSD is the line's budget for the year.
	AmountUSD float64 `json:"amountUsd"`
	// SortOrder orders the lines of the year in lists.
	SortOrder int `json:"sortOrder"`
	// ApprovalRequired defaults to false.
	ApprovalRequired *bool `json:"approvalRequired"`
	// CreatedBy is the email of the acting user.
	CreatedBy string `json:"createdBy"`
}

// BudgetLineUpdateRequest is PUT /budgets/lines/{id}. Everything is sent;
// code and year never change.
type BudgetLineUpdateRequest struct {
	// FunctionName is the function the line funds.
	FunctionName string `json:"functionName"`
	// SubFunction is the sub-function within FunctionName.
	SubFunction string `json:"subFunction"`
	// HolderEmails, when sent, replaces the set of holders; nil leaves it.
	HolderEmails *[]string `json:"holderEmails"`
	// AmountUSD is the line's budget for the year.
	AmountUSD float64 `json:"amountUsd"`
	// SortOrder orders the lines of the year in lists.
	SortOrder int `json:"sortOrder"`
	// Status is the line's new status, BudgetLineActive or BudgetLineRetired.
	Status string `json:"status"`
	// ApprovalRequired, when sent, sets the switch; nil leaves it.
	ApprovalRequired *bool `json:"approvalRequired"`
	// UpdatedBy is the email of the acting user.
	UpdatedBy string `json:"updatedBy"`
}

// BudgetLineRetireRequest is the body of DELETE /budgets/lines/{id}.
type BudgetLineRetireRequest struct {
	// UpdatedBy is the email of the acting user.
	UpdatedBy string `json:"updatedBy"`
}

// BudgetAllocationTypeRule is the rule of one allocation type.
type BudgetAllocationTypeRule struct {
	// AllocationTypeID is the allocation type the rule applies to.
	AllocationTypeID int `json:"allocationTypeId"`
	// RuleKind is BudgetRuleLine (trips go on LineCode) or BudgetRuleNone (no budget).
	RuleKind string `json:"ruleKind"`
	// LineCode is the line's code, the same in every year. nil for BudgetRuleNone.
	LineCode *string `json:"lineCode"`
}

// BudgetAllocationTypeRulesResponse is GET /budgets/allocation-type-rules.
type BudgetAllocationTypeRulesResponse struct {
	// Rules are the budget rules of the allocation types.
	Rules []BudgetAllocationTypeRule `json:"rules"`
}

// BudgetAllocationTypeRuleRequest is PUT /budgets/allocation-type-rules/{allocationTypeId}.
type BudgetAllocationTypeRuleRequest struct {
	// RuleKind is BudgetRuleLine or BudgetRuleNone.
	RuleKind string `json:"ruleKind"`
	// LineCode is the line trips go on; required for BudgetRuleLine.
	LineCode *string `json:"lineCode"`
	// UpdatedBy is the email of the acting user.
	UpdatedBy string `json:"updatedBy"`
}

// BudgetTrip is a trip with its budget line (TripBudget).
type BudgetTrip struct {
	// JobNumber identifies the trip.
	JobNumber string `json:"jobNumber"`
	// TravellerEmail is the traveller's work email.
	TravellerEmail *string `json:"travellerEmail"`
	// Country is the destination country.
	Country *string `json:"country"`
	// StartDate is the first day of the trip (YYYY-MM-DD).
	StartDate string `json:"startDate"`
	// EndDate is the last day of the trip (YYYY-MM-DD).
	EndDate string `json:"endDate"`
	// Status is the trip's travel status.
	Status *string `json:"status"`
	// EngagementID is the engagement the trip is for.
	EngagementID *string `json:"engagementId"`
	// EngagementType is the type of that engagement.
	EngagementType *string `json:"engagementType"`
	// CustomerName is the engagement's customer.
	CustomerName *string `json:"customerName"`
	// BudgetYear is the year of the trip's line, nil without a line.
	BudgetYear *int `json:"budgetYear"`
	// BudgetLineID is the trip's line, nil when it has none.
	BudgetLineID *int `json:"budgetLineId"`
	// RateDate is the day the trip row was created, or its start date when
	// it has no budget row.
	RateDate string `json:"rateDate"`
	// HasRow is whether the trip has a travel_budget row.
	HasRow bool `json:"hasRow"`
	// AgentEmails are the active employees of the trip's assigned travel
	// agency (GET /budgets/trips/{jobNumber} only, empty elsewhere).
	AgentEmails []string `json:"agentEmails"`
	// AddedBy is the allocator who created the trip.
	AddedBy *string `json:"addedBy"`
}

// Budget filter states of the Travel Requests and Allocations lists.
const (
	BudgetStateNotSet   = "notSet"
	BudgetStatePending  = "pending"
	BudgetStateRejected = "rejected"
)

// BudgetStates are the valid Budget filter states.
var BudgetStates = []string{BudgetStateNotSet, BudgetStatePending, BudgetStateRejected}

// BudgetLedgerFilter selects the ledger: trips whose start date is in From..To.
type BudgetLedgerFilter struct {
	// From and To bound the trips' start dates (YYYY-MM-DD, inclusive).
	From, To string
	// Unassigned adds the travel spend that has no job number.
	Unassigned bool
}

// BudgetLedgerTrip is a trip of the ledger range.
type BudgetLedgerTrip struct {
	// JobNumber identifies the trip.
	JobNumber string `json:"jobNumber"`
	// BudgetLineID is the trip's line, nil when it has none.
	BudgetLineID *int `json:"budgetLineId"`
	// Status is the trip's travel status.
	Status *string `json:"status"`
	// Country is the destination country.
	Country *string `json:"country"`
	// StartDate is the first day of the trip (YYYY-MM-DD).
	StartDate string `json:"startDate"`
	// EndDate is the last day of the trip (YYYY-MM-DD).
	EndDate string `json:"endDate"`
	// RateDate is the day the exchange rate is taken from.
	RateDate string `json:"rateDate"`
}

// BudgetLedgerCost is the sum of one trip's cost in one source and currency.
type BudgetLedgerCost struct {
	// JobNumber is the trip the cost belongs to.
	JobNumber string `json:"jobNumber"`
	// Source is the cost source (a domain.DashboardCost* value).
	Source string `json:"source"`
	// Currency is the currency of Amount.
	Currency string `json:"currency"`
	// Amount is the summed cost in Currency.
	Amount float64 `json:"amount"`
}

// BudgetLedgerUnassigned is travel spend of one month with no job number.
type BudgetLedgerUnassigned struct {
	// Source is the cost source.
	Source string `json:"source"`
	// Month is the month of the spend (YYYY-MM).
	Month string `json:"month"`
	// Currency is the currency of Amount.
	Currency string `json:"currency"`
	// Amount is the summed spend in Currency.
	Amount float64 `json:"amount"`
}

// BudgetLedger is GET /budgets/ledger. Unassigned is omitted unless asked for.
type BudgetLedger struct {
	// From is the first start date of the range (YYYY-MM-DD).
	From string `json:"from"`
	// To is the last start date of the range (YYYY-MM-DD).
	To string `json:"to"`
	// ExpenseAvailable is false when expense_app could not be read, so card and claim costs are left out.
	ExpenseAvailable bool `json:"expenseAvailable"`
	// Truncated: the range has more trips than the ledger returns.
	Truncated bool `json:"truncated"`
	// Trips are the trips starting in the range, except Cancelled and On Hold ones.
	Trips []BudgetLedgerTrip `json:"trips"`
	// ClosedTrips are the Cancelled and On Hold trips starting in the range. Their processed costs are in Costs
	// and count as spent (money already processed stays spent); their upcoming costs do not count.
	ClosedTrips []BudgetLedgerTrip `json:"closedTrips"`
	// Costs are the processed costs of Trips and ClosedTrips.
	Costs []BudgetLedgerCost `json:"costs"`
	// Unassigned is the travel spend without a job number.
	Unassigned *[]BudgetLedgerUnassigned `json:"unassigned,omitempty"`
	// Awaiting are the allocations (and pre-existing trips) still waiting for a
	// budget approval, owner or leadership. Their costs are not in Trips.
	Awaiting []BudgetLedgerAwaiting `json:"awaiting"`
	// AwaitingTruncated: more were waiting than the ledger returns, so the awaiting figure is incomplete.
	AwaitingTruncated bool `json:"awaitingTruncated"`
}
