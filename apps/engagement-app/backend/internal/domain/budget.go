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

import "encoding/json"

// Travel budget suggestion sources, stored with each trip.
const (
	BudgetSourceEngagement     = "ENGAGEMENT"
	BudgetSourceAllocationType = "ALLOCATION_TYPE"
	BudgetSourceRegion         = "REGION"
	BudgetSourceTeam           = "TEAM"
	BudgetSourceNone           = "NONE"
)

// Who chose the line of a trip.
const (
	BudgetChosenByUser   = "USER"
	BudgetChosenBySystem = "SYSTEM"
)

// Allocation type rule kinds.
const (
	BudgetRuleLine       = "LINE"
	BudgetRuleRegion     = "REGION"
	BudgetRuleTeam       = "TEAM"
	BudgetRuleEngagement = "ENGAGEMENT"
	BudgetRuleNone       = "NONE"
)

// Budget approval statuses of a trip.
const (
	BudgetApprovalPending  = "Pending"
	BudgetApprovalApproved = "Approved"
	BudgetApprovalRejected = "Rejected"
	// BudgetApprovalPendingLeadership is the status of an allocation the owner
	// approved that goes over budget and waits for leadership.
	BudgetApprovalPendingLeadership = "PendingLeadership"
	// BudgetHoldNoLine is the hold of a trip in a budget year that has no
	// budget line yet. It is not an approval status.
	BudgetHoldNoLine = "NoLine"
)

// States of the budget of an allocation (AllocationBudgetView.State).
const (
	// BudgetStateNotRequired: the line needs no approval, the trip was created at once.
	BudgetStateNotRequired = "NotRequired"
	// BudgetStateNoLine: the allocation type has no line, no trip yet.
	BudgetStateNoLine = "NoLine"
	// BudgetStatePreparing: the allocation is saved, its budget step has not finished yet (no emails yet).
	BudgetStatePreparing         = "Preparing"
	BudgetStatePendingApproval   = "PendingApproval"
	BudgetStatePendingLeadership = "PendingLeadership"
	BudgetStateApproved          = "Approved"
	BudgetStateRejected          = "Rejected"
	BudgetStateWithdrawn         = "Withdrawn"
)

// Stages of an approval.
const (
	BudgetStageOwner      = "OWNER"
	BudgetStageLeadership = "LEADERSHIP"
)

// BudgetLineToBeDecided is what the client is told when the allocation type has no line.
const BudgetLineToBeDecided = "Budget line to be decided"

// BudgetBreakdown is what an approver sees and what is recorded with a
// decision: the line's figures, this trip's typical cost, and whether
// approving would take the line over its budget.
type BudgetBreakdown struct {
	LineBudgetUSD       float64  `json:"lineBudgetUsd"`
	SpentUSD            float64  `json:"spentUsd"`
	UpcomingUSD         float64  `json:"upcomingUsd"`
	AwaitingApprovalUSD float64  `json:"awaitingApprovalUsd"`
	LeftUSD             float64  `json:"leftUsd"`
	TypicalCostUSD      *float64 `json:"typicalCostUsd"`
	OverBudget          bool     `json:"overBudget"`
	OverByUSD           float64  `json:"overByUsd"`
	// IncompleteFigures: some costs of the line could not be converted to USD
	// (no rate exists, so retrying cannot help). The figures may be too low, so
	// the line is treated as over budget (leadership must approve) and Note says why.
	IncompleteFigures bool    `json:"incompleteFigures"`
	Note              *string `json:"note"`
}

// Budget line statuses.
const (
	BudgetLineActive  = "Active"
	BudgetLineRetired = "Retired"
)

// BudgetLine is a budget line of a year. Name is "Sales: EU" (budgetLineName).
type BudgetLine struct {
	ID           int      `json:"id"`
	Year         int      `json:"year"`
	Code         string   `json:"code"`
	FunctionName string   `json:"functionName"`
	SubFunction  string   `json:"subFunction"`
	Name         string   `json:"name"`
	HolderEmails []string `json:"holderEmails"`
	AmountUSD    float64  `json:"amountUsd"`
	// ApprovalRequired: trips on the line need approval from one of the owners
	// (holderEmails). Never true without an owner.
	ApprovalRequired bool    `json:"approvalRequired"`
	Status           string  `json:"status"`
	SortOrder        int     `json:"sortOrder"`
	UpdatedBy        *string `json:"updatedBy"`
	UpdatedAt        *string `json:"updatedAt"`
}

// BudgetLineInput is the body of POST and PUT /budgets/lines. Year and Code
// are only used on create (a line's code and year never change). Status is
// only used on update.
type BudgetLineInput struct {
	Year         int    `json:"year"`
	Code         string `json:"code"`
	FunctionName string `json:"functionName"`
	SubFunction  string `json:"subFunction"`
	// HolderEmails, when sent, replaces the holders; omitted leaves them.
	HolderEmails *[]string `json:"holderEmails"`
	AmountUSD    float64   `json:"amountUsd"`
	SortOrder    int       `json:"sortOrder"`
	Status       string    `json:"status"`
	// ApprovalRequired, when sent, sets the switch (needs an owner); omitted
	// leaves it.
	ApprovalRequired *bool `json:"approvalRequired"`
}

// BudgetLines is the list of lines.
type BudgetLines struct {
	Lines []BudgetLine `json:"lines"`
}

// BudgetAllocationTypeRule is an allocation type with the rule that picks
// its line (kind NONE when it has no rule).
type BudgetAllocationTypeRule struct {
	AllocationTypeID   int     `json:"allocationTypeId"`
	AllocationTypeName string  `json:"allocationTypeName"`
	EngagementTypeID   int     `json:"engagementTypeId"`
	EngagementTypeName string  `json:"engagementTypeName"`
	RuleKind           string  `json:"ruleKind"`
	LineCode           *string `json:"lineCode"`
	LineName           *string `json:"lineName"`
}

// BudgetAllocationTypeRules is the list of rules.
type BudgetAllocationTypeRules struct {
	Rules []BudgetAllocationTypeRule `json:"rules"`
}

// BudgetRuleInput is the body of PUT /budgets/allocation-type-rules/{allocationTypeId}.
type BudgetRuleInput struct {
	RuleKind string  `json:"ruleKind"`
	LineCode *string `json:"lineCode"`
}

// BudgetLineRef names a line.
type BudgetLineRef struct {
	LineID int    `json:"lineId"`
	Name   string `json:"name"`
}

// BudgetSuggested is the line suggested for a trip.
type BudgetSuggested struct {
	LineID int    `json:"lineId"`
	Code   string `json:"code"`
	Name   string `json:"name"`
	Source string `json:"source"`
}

// BudgetFigures are the money figures of one line. Left may be negative.
type BudgetFigures struct {
	LineID       int      `json:"lineId"`
	Name         string   `json:"name"`
	HolderEmails []string `json:"holderEmails"`
	BudgetUSD    float64  `json:"budgetUsd"`
	SpentUSD     float64  `json:"spentUsd"`
	CommittedUSD float64  `json:"committedUsd"`
	// UpcomingUSD is CommittedUSD under its new name.
	UpcomingUSD float64 `json:"upcomingUsd"`
	LeftUSD     float64 `json:"leftUsd"`
	UsedPercent float64 `json:"usedPercent"`
}

// BudgetAlternative is a line the allocator may pick instead.
type BudgetAlternative struct {
	LineID  int     `json:"lineId"`
	Code    string  `json:"code"`
	Name    string  `json:"name"`
	LeftUSD float64 `json:"leftUsd"`
	// Full figures, so the card can show the meter for whichever line is picked.
	BudgetUSD    float64 `json:"budgetUsd"`
	SpentUSD     float64 `json:"spentUsd"`
	CommittedUSD float64 `json:"committedUsd"`
	UsedPercent  float64 `json:"usedPercent"`
}

// BudgetTypicalCost is the typical cost of a trip. Basis is country, global or
// none (then USD is null).
type BudgetTypicalCost struct {
	USD        *float64 `json:"usd"`
	Basis      string   `json:"basis"`
	SampleSize int      `json:"sampleSize"`
}

// BudgetGoLive says when budget approval is enforced, for the screens that show "Budget approval starts on ...".
// EffectiveFrom is the entity's go-live instant (RFC 3339), nil when unknown or not applying. Enforcing is true
// when the clock has reached it and the entity is applying budgets.
type BudgetGoLive struct {
	EffectiveFrom *string `json:"effectiveFrom"`
	Enforcing     bool    `json:"enforcing"`
}

// BudgetPreview is GET /budgets/preview. When InScope is false only inScope, notActive and the go-live
// fields are written.
type BudgetPreview struct {
	BudgetGoLive
	InScope      bool                `json:"inScope"`
	Year         int                 `json:"year"`
	Country      string              `json:"country"`
	Suggested    *BudgetSuggested    `json:"suggested"`
	Source       string              `json:"source"`
	Line         *BudgetFigures      `json:"line"`
	Alternatives []BudgetAlternative `json:"alternatives"`
	TypicalCost  BudgetTypicalCost   `json:"typicalCost"`
	Warning      bool                `json:"warning"`
	RatesPending bool                `json:"ratesPending"`
	// ApprovalRequired: the allocation type's line needs its owners' approval,
	// so the trip is created only after it. NoLine: the type has no line.
	ApprovalRequired bool `json:"approvalRequired"`
	NoLine           bool `json:"noLine"`
	// NotActive: the entity is not applying budgets (its flag, go-live instant or tables), so a trip is
	// created at once whatever this says. Set only while the backend's own flag is on and the two disagree.
	NotActive bool `json:"notActive,omitempty"`
}

// MarshalJSON writes {"inScope":false} alone for a trip outside every budget year.
func (p BudgetPreview) MarshalJSON() ([]byte, error) {
	if !p.InScope {
		return json.Marshal(struct {
			InScope   bool `json:"inScope"`
			NotActive bool `json:"notActive,omitempty"`
			BudgetGoLive
		}{false, p.NotActive, p.BudgetGoLive})
	}
	type plain BudgetPreview
	return json.Marshal(plain(p))
}

// BudgetSummaryLine is a line row of the summary.
type BudgetSummaryLine struct {
	LineID           int      `json:"lineId"`
	Code             string   `json:"code"`
	FunctionName     string   `json:"functionName"`
	Name             string   `json:"name"`
	HolderEmails     []string `json:"holderEmails"`
	Status           string   `json:"status"`
	ApprovalRequired bool     `json:"approvalRequired"`
	BudgetUSD        float64  `json:"budgetUsd"`
	SpentUSD         float64  `json:"spentUsd"`
	CommittedUSD     float64  `json:"committedUsd"`
	// UpcomingUSD is CommittedUSD under its new name: approved trips not fully
	// processed yet, at the typical cost less what is processed.
	UpcomingUSD float64 `json:"upcomingUsd"`
	// AwaitingApprovalUSD and AwaitingApprovalCount are the allocations still
	// waiting for an owner or leadership, at their typical cost. Not in Upcoming.
	AwaitingApprovalUSD   float64 `json:"awaitingApprovalUsd"`
	AwaitingApprovalCount int     `json:"awaitingApprovalCount"`
	LeftUSD               float64 `json:"leftUsd"`
	UsedPercent           float64 `json:"usedPercent"`
	Trips                 int     `json:"trips"`
	OpenTripsWithoutCost  int     `json:"openTripsWithoutCost"`
	// UnconvertedCount is the costs of this line's trips left out for want of a rate.
	UnconvertedCount int `json:"unconvertedCount"`
	// RatesPending: some of those rates can still be fetched (a decision waits for them).
	RatesPending bool `json:"ratesPending"`
}

// BudgetTotals are the totals row of the summary.
type BudgetTotals struct {
	BudgetUSD    float64 `json:"budgetUsd"`
	SpentUSD     float64 `json:"spentUsd"`
	CommittedUSD float64 `json:"committedUsd"`
	UpcomingUSD  float64 `json:"upcomingUsd"`
	LeftUSD      float64 `json:"leftUsd"`
	UsedPercent  float64 `json:"usedPercent"`
	// AwaitingApprovalUSD and AwaitingApprovalCount: see BudgetSummaryLine.
	AwaitingApprovalUSD   float64 `json:"awaitingApprovalUsd"`
	AwaitingApprovalCount int     `json:"awaitingApprovalCount"`
}

// BudgetUnassigned is the spend that belongs to no line.
type BudgetUnassigned struct {
	SpentUSD         float64 `json:"spentUsd"`
	TripsWithoutLine int     `json:"tripsWithoutLine"`
	NoTripSpendUSD   float64 `json:"noTripSpendUsd"`
}

// BudgetUnconverted counts the costs left out because no rate was found.
type BudgetUnconverted struct {
	Count      int      `json:"count"`
	Currencies []string `json:"currencies"`
}

// BudgetSummary is GET /budgets/summary.
type BudgetSummary struct {
	BudgetGoLive
	Year             int    `json:"year"`
	StartDate        string `json:"startDate"`
	EndDate          string `json:"endDate"`
	Years            []int  `json:"years"`
	AsOf             string `json:"asOf"`
	RatesPending     bool   `json:"ratesPending"`
	ExpenseAvailable bool   `json:"expenseAvailable"`
	// Truncated: the ledger read hit its limit, so the figures are incomplete.
	Truncated      bool                `json:"truncated"`
	Lines          []BudgetSummaryLine `json:"lines"`
	Totals         BudgetTotals        `json:"totals"`
	Unassigned     BudgetUnassigned    `json:"unassigned"`
	NeedsLineCount int                 `json:"needsLineCount"`
	Unconverted    BudgetUnconverted   `json:"unconverted"`
}

// TripBudgetView is the budget of one trip for the caller.
type TripBudgetView struct {
	JobNumber string         `json:"jobNumber"`
	Year      *int           `json:"year"`
	Line      *BudgetLineRef `json:"line"`
	Suggested *BudgetLineRef `json:"suggested"`
	Source    string         `json:"source"`
	ChosenBy  *string        `json:"chosenBy"`
	NeedsLine bool           `json:"needsLine"`
	CanEdit   bool           `json:"canEdit"`
	// Approval is the owners' approval of the trip, null when none is needed.
	Approval *BudgetApprovalView `json:"approval"`
}

// AllocationBudgetView is the budget of an allocation: the trip's budget once
// the trip exists (the embedded TripBudgetView), and before that the state of
// the decision. JobNumber is empty until the trip is created, which happens
// only after the budget is approved.
type AllocationBudgetView struct {
	TripBudgetView
	AllocationID string `json:"allocationId"`
	// State is NotRequired, NoLine, PendingApproval, PendingLeadership,
	// Approved, Rejected or Withdrawn.
	State string `json:"state"`
	// Message is a sentence for the client ("Budget line to be decided",
	// "Waiting for budget approval", ...), empty when there is nothing to say.
	Message string `json:"message"`
}

// BudgetApprovalView is the approval of a trip. Status is Pending, Approved or
// Rejected. The UI says "Awaiting Budget Approval", "Budget Approved" and
// "Budget Rejected".
type BudgetApprovalView struct {
	Status    string  `json:"status"`
	Reason    *string `json:"reason"`
	DecidedBy *string `json:"decidedBy"`
	DecidedAt *string `json:"decidedAt"`
}

// BudgetApprovalItem is a trip in the Budget Approvals list.
type BudgetApprovalItem struct {
	// AllocationID and Stage (OWNER or LEADERSHIP) key an item of the
	// allocation based flow. JobNumber is null until the trip exists, and for
	// an item of a pre-existing trip AllocationID is empty.
	AllocationID   string             `json:"allocationId"`
	Stage          string             `json:"stage"`
	JobNumber      *string            `json:"jobNumber"`
	TravellerEmail *string            `json:"travellerEmail"`
	TravellerName  *string            `json:"travellerName"`
	Country        *string            `json:"country"`
	StartDate      *string            `json:"startDate"`
	EndDate        *string            `json:"endDate"`
	AllocationType *string            `json:"allocationType"`
	CustomerName   *string            `json:"customerName"`
	Line           *BudgetLineRef     `json:"line"`
	LeftUSD        *float64           `json:"leftUsd"`
	TypicalCostUSD *float64           `json:"typicalCostUsd"`
	AllocatorEmail *string            `json:"allocatorEmail"`
	AllocatorName  *string            `json:"allocatorName"`
	Approval       BudgetApprovalView `json:"approval"`
	// Breakdown is what the approver sees: the line's figures and this trip's
	// typical cost, nil on the Decided list or when the figures cannot be read.
	Breakdown *BudgetBreakdown `json:"breakdown"`
	// CanDecide: the caller may decide this stage now (an owner of the line or
	// a super admin of both apps at OWNER, a leadership approver at LEADERSHIP).
	CanDecide bool `json:"canDecide"`
	// CannotDecideReason is kept in the contract but never set: no rule remains that stops a caller
	// who holds the privilege from deciding (the separation of duties was removed).
	CannotDecideReason string `json:"cannotDecideReason,omitempty"`
}

// BudgetApprovalPage is GET /budgets/approvals. Approver is false for a
// caller who owns no line and is no super admin (the list is then empty).
type BudgetApprovalPage struct {
	BudgetGoLive
	Items    []BudgetApprovalItem `json:"items"`
	Total    int                  `json:"total"`
	Approver bool                 `json:"approver"`
	// NotActive: the entity is not applying budgets, so nothing waits for approval there.
	NotActive bool `json:"notActive,omitempty"`
	// Leadership: the caller is a leadership approver.
	Leadership bool `json:"leadership"`
	// LegacyTrips are trips of the first version still Pending on their own
	// row (first page of the pending list only).
	LegacyTrips []BudgetApprovalItem `json:"legacyTrips"`
}

// BudgetLeadership is GET and PUT /budgets/leadership-approvers.
type BudgetLeadership struct {
	Emails []string `json:"emails"`
}

// BudgetApprovalDecide is the body of POST /budgets/trips/{jobNumber}/approval.
type BudgetApprovalDecide struct {
	// Decision is Approved or Rejected.
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

// TripBudgetSet is the body of PUT /travel-requests/{jobNumber}/budget-line.
type TripBudgetSet struct {
	BudgetLineID *int `json:"budgetLineId"`
}

// NeedsLineItem is a trip that has no budget line.
type NeedsLineItem struct {
	JobNumber        string         `json:"jobNumber"`
	TravellerEmail   *string        `json:"travellerEmail"`
	TravellerName    *string        `json:"travellerName"`
	Country          *string        `json:"country"`
	StartDate        *string        `json:"startDate"`
	EndDate          *string        `json:"endDate"`
	Status           *string        `json:"status"`
	EngagementID     *string        `json:"engagementId"`
	EngagementType   *string        `json:"engagementType"`
	CustomerName     *string        `json:"customerName"`
	BudgetYear       *int           `json:"budgetYear"`
	BudgetLineID     *int           `json:"budgetLineId"`
	SuggestedLineID  *int           `json:"suggestedLineId"`
	Suggested        *BudgetLineRef `json:"suggested"`
	SuggestionSource *string        `json:"suggestionSource"`
	ChosenBy         *string        `json:"chosenBy"`
	RateDate         *string        `json:"rateDate"`
	HasRow           bool           `json:"hasRow"`
}

// EngagementBudgetLine is the line set on an engagement.
type EngagementBudgetLine struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// BudgetReadiness is GET /budgets/readiness (budget admins only): what is still missing before approval is
// enforced. Installed is false while the entity's budget DDL has not run (no check can be made then).
type BudgetReadiness struct {
	BudgetGoLive
	Installed bool                   `json:"installed"`
	Ready     bool                   `json:"ready"`
	Checks    []BudgetReadinessCheck `json:"checks"`
}

// BudgetReadinessCheck is one gap check. Count is how many things fail it, Items names the first of them.
type BudgetReadinessCheck struct {
	Code    string   `json:"code"`
	OK      bool     `json:"ok"`
	Count   int      `json:"count"`
	Message string   `json:"message"`
	Items   []string `json:"items,omitempty"`
}
