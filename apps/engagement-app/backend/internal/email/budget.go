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

package email

import (
	"fmt"
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Budget emails use the finance template and the shared sender. They never
// copy a travel agent or agency address: budget figures stay inside WSO2.

// BudgetLineNeeded is the notification type of the "needs a budget line" email.
const BudgetLineNeeded = "travelBudgetLineNeeded"

// BudgetSettings are the addresses and links the "line needed" email uses.
type BudgetSettings struct {
	// Recipients (BUDGET_LINE_RECIPIENTS) are the To. The allocator is the CC.
	Recipients []string
	// AppBaseURL is the One WSO2 base URL for the action link.
	AppBaseURL string
}

// BudgetLineTrip is the trip the email names. JobNumber is empty while the trip
// does not exist (it is created after the budget is approved).
type BudgetLineTrip struct {
	JobNumber string
	// AllocationID references the allocation the trip comes from.
	AllocationID string
	// Year is the budget year of the trip (0: none).
	Year           int
	TravellerName  string
	TravellerEmail string
	Country        string
	// StartDate and EndDate are YYYY-MM-DD.
	StartDate      string
	EndDate        string
	Engagement     string
	AllocationType string
	// Allocator is the CC of the "line needed" email.
	Allocator string
}

// reference is what the email is filed under: the job number, else the allocation.
func (t BudgetLineTrip) reference() string {
	if t.JobNumber != "" {
		return t.JobNumber
	}
	return t.AllocationID
}

// BudgetLineNeededMessage asks the budget line recipients to set the line of an
// allocation type that has none. No travel request is created until it is set.
// To: the recipients. CC: the allocator.
func BudgetLineNeededMessage(s BudgetSettings, t BudgetLineTrip) Message {
	link := strings.TrimRight(s.AppBaseURL,
		"/") + "/finance/engagement-app/settings/allocation-types?allocation=" + url.QueryEscape(t.AllocationID)
	details := detailsSection("Trip",
		personRow("Traveller", t.TravellerName, t.TravellerEmail),
		row{"Destination", t.Country},
		row{"Dates", dateRange(t.StartDate, t.EndDate)},
		row{"Engagement", t.Engagement},
		row{"Allocation Type", t.AllocationType})
	to := append([]string{}, s.Recipients...)
	return Message{
		App: AppTravel,
		To:  to,
		CC:  budgetCC(to, t.Allocator),
		Subject: subjectFor("Travel Budget Line Needed", t.reference(),
			joinNonEmpty(" ", t.AllocationType, tripName(t.TravellerName, t.Country))),
		TemplateID: FinanceTemplate,
		Content: map[string]string{
			"title":         "Travel Budget Line Needed",
			"description":   "This allocation needs travel, but its allocation type has no travel budget line. No travel request is created until a budget line is set for the allocation type.",
			"greeting_name": "Travel Budget Owner",
			"reason":        "You are receiving this because you set the budget lines of allocation types, or because you are copied on it.",
			"action_label":  "Set Budget Line",
			"action_link":   link,
			"details_html":  details,
		},
		NotificationType: BudgetLineNeeded,
		ReferenceID:      t.reference(),
		Audience:         Audience{To: []string{"the travel budget owner"}, CC: []string{"the allocator"}},
	}
}

// BudgetLineRequested is the notification type of the request for a budget line made from a form.
const BudgetLineRequested = "travelBudgetLineRequested"

// BudgetLineRequest is a request for the budget line of an allocation type, made before any allocation exists.
type BudgetLineRequest struct {
	RequesterName, RequesterEmail  string
	AllocationTypeID               int
	AllocationType, EngagementType string
	// EngagementID and EngagementName are set when the request comes from an engagement.
	EngagementID, EngagementName string
}

// BudgetLineRequestMessage asks the budget line recipients to set the line of an allocation type. To: the
// recipients. CC: the requester.
func BudgetLineRequestMessage(s BudgetSettings, r BudgetLineRequest) Message {
	link := strings.TrimRight(s.AppBaseURL,
		"/") + "/finance/engagement-app/settings/allocation-types?type=" + url.QueryEscape(strconv.Itoa(r.AllocationTypeID))
	who := joinNonEmpty(" ", r.RequesterName, r.RequesterEmail)
	details := detailsSection("Request",
		personRow("Asked By", r.RequesterName, r.RequesterEmail),
		row{"Allocation Type", r.AllocationType},
		row{"Engagement Type", r.EngagementType},
		row{"Engagement", joinNonEmpty(" ", r.EngagementID, r.EngagementName)})
	to := append([]string{}, s.Recipients...)
	return Message{
		App:        AppTravel,
		To:         to,
		CC:         budgetCC(to, r.RequesterEmail),
		Subject:    subjectFor("Travel Budget Line Needed", strconv.Itoa(r.AllocationTypeID), r.AllocationType),
		TemplateID: FinanceTemplate,
		Content: map[string]string{
			"title": "Travel Budget Line Needed",
			"description": html.EscapeString(who + " asked for a budget line for the allocation type " + r.AllocationType +
				". Allocations of this type that need travel cannot be added until a budget line is set. " +
				joinNonEmpty(" ", r.RequesterName, r.RequesterEmail) + " is copied on this email."),
			"greeting_name": "Travel Budget Owner",
			"reason":        "You are receiving this because you set the budget lines of allocation types, or because you are copied on it.",
			"action_label":  "Set Budget Line",
			"action_link":   link,
			"details_html":  details,
		},
		NotificationType: BudgetLineRequested,
		ReferenceID:      strconv.Itoa(r.AllocationTypeID),
		Audience:         Audience{To: []string{"the travel budget owner"}, CC: []string{"the person who asked"}},
	}
}

// Notification types of the budget approval emails.
const (
	BudgetApprovalNeeded     = "travelBudgetApprovalNeeded"
	BudgetOverApprovalNeeded = "travelBudgetOverApprovalNeeded"
	BudgetApproved           = "travelBudgetApproved"
	BudgetRejected           = "travelBudgetRejected"
)

// BudgetApprovalSettings are the addresses and links of the approval emails.
type BudgetApprovalSettings struct {
	AppBaseURL string
	// TravelGroup is the Travel Team address, as the allocation email uses it.
	// AllocationsGroup stands in when it is blank, as there.
	TravelGroup      string
	AllocationsGroup string
}

// team is the team address copied on a decision email: the Travel Team's, else the allocations team's.
func (s BudgetApprovalSettings) team() string {
	if t := strings.TrimSpace(s.TravelGroup); t != "" {
		return t
	}
	return strings.TrimSpace(s.AllocationsGroup)
}

// BudgetApprovalTrip is the trip an approval email names.
type BudgetApprovalTrip struct {
	BudgetLineTrip
	// Line is the budget line, the USD figures are the line's and the typical
	// cost of this trip (nil when unknown).
	Line        string
	BudgetUSD   *float64
	SpentUSD    *float64
	UpcomingUSD *float64
	AwaitingUSD *float64
	LeftUSD     *float64
	TypicalUSD  *float64
	OverBudget  bool
	// OverByUSD is 0 when the amount is not known (no typical cost, or incomplete figures). Note says why.
	OverByUSD float64
	Note      string
	// TravellerTeam is the traveller's team from HR, EngagementID and
	// EngagementName and Customer split what Engagement joins, AllocatedBy is
	// who allocated.
	TravellerTeam  string
	EngagementID   string
	EngagementName string
	Customer       string
	AllocatedBy    string
	// Owners, Leadership are To or CC as each email says. Allocator is the CC.
	Owners     []string
	Leadership []string
	Allocator  string
	// AllocatorName is the allocator's name when known (the greeting of the decision emails).
	AllocatorName string
	// Decider, Stage and Reason describe a decision.
	Decider string
	Stage   string
	Reason  string
}

// budgetUSD formats a nullable USD amount for a table cell, empty when nil.
func budgetUSD(v *float64) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("USD %s", strconv.FormatFloat(*v, 'f', 2, 64))
}

// budgetTripDetails is the trip section: no budget figures, so it is safe to send to the traveller.
func budgetTripDetails(t BudgetApprovalTrip) string {
	eng := joinNonEmpty(" ", t.EngagementID, t.EngagementName)
	if eng == "" {
		eng = t.Engagement
	}
	rows := []row{
		{"Job Number", t.JobNumber},
		personRow("Traveller", t.TravellerName, t.TravellerEmail),
		{"Team", t.TravellerTeam},
		{"Destination", t.Country},
		{"Dates", dateRange(t.StartDate, t.EndDate)},
		{"Engagement", eng},
		{"Customer", t.Customer},
		{"Allocation Type", t.AllocationType},
		{"Allocated By", t.AllocatedBy},
	}
	return detailsSection("Trip", rows...)
}

// budgetApprovalDetails is everything an approver needs to decide without opening the app: the trip and the
// line's figures. Only owners, special approvers and the allocator get it, never the traveller.
func budgetApprovalDetails(t BudgetApprovalTrip) string {
	out := budgetTripDetails(t) +
		detailsSection("Travel Budget",
			row{"Budget Line", t.Line},
			row{"Budget", budgetUSD(t.BudgetUSD)},
			row{"Spent So Far", budgetUSD(t.SpentUSD)},
			row{"Upcoming Trips (estimate)", budgetUSD(t.UpcomingUSD)},
			row{"Awaiting Approval (estimate)", budgetUSD(t.AwaitingUSD)},
			row{"Left", budgetUSD(t.LeftUSD)},
			row{"Typical Cost of This Trip", budgetUSD(t.TypicalUSD)})
	if t.OverBudget {
		out += detailsSection("Over Budget", row{"Note", joinNonEmpty(" ", overText(t), t.Note)})
	}
	return out
}

// overText says how far over the line this trip would go, without an amount when it is not known.
func overText(t BudgetApprovalTrip) string {
	if t.OverByUSD > 0 {
		over := t.OverByUSD
		return "This trip would go over the budget by " + budgetUSD(&over) + "."
	}
	return "This trip would go over the budget."
}

// budgetCC lists the addresses once, leaving out blanks and the To.
func budgetCC(to []string, addrs ...string) []string {
	has := func(list []string, a string) bool {
		return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(strings.TrimSpace(x), a) })
	}
	cc := []string{}
	for _, a := range addrs {
		if a = strings.TrimSpace(a); a != "" && !has(to, a) && !has(cc, a) {
			cc = append(cc, a)
		}
	}
	return cc
}

// approvalLink is the link to the approvals screen on the allocation waiting for the decision.
func approvalLink(s BudgetApprovalSettings, t BudgetApprovalTrip) string {
	return strings.TrimRight(s.AppBaseURL,
		"/") + "/finance/engagement-app/approvals/travel-budgets?allocation=" + url.QueryEscape(t.AllocationID)
}

// BudgetApprovalNeededMessage asks the owners of the allocation's line to
// approve it. To: the owners. CC: the allocator. Never the traveller, the email carries the line's figures.
func BudgetApprovalNeededMessage(s BudgetApprovalSettings, t BudgetApprovalTrip) Message {
	to := append([]string{}, t.Owners...)
	subject := subjectFor("Travel Budget Approval Needed", t.reference(), tripName(t.TravellerName, t.Country))
	desc := "This allocation needs your approval against the " + t.Line + " budget line. Any one owner of the line can approve or reject it. The travel request is created after the budget is approved."
	if t.OverBudget {
		desc += " " + overText(t)
	}
	return Message{
		App:        AppTravel,
		To:         to,
		CC:         budgetCC(to, t.Allocator),
		Subject:    subject,
		TemplateID: FinanceTemplate,
		Content: map[string]string{
			"title":         "Travel Budget Approval Needed",
			"description":   html.EscapeString(desc),
			"greeting_name": "Budget Owner",
			"reason":        "You are receiving this because you own this travel budget line, or because you are copied on it.",
			"action_label":  "Approve or Reject",
			"action_link":   approvalLink(s, t),
			"details_html":  budgetApprovalDetails(t),
		},
		NotificationType: BudgetApprovalNeeded,
		ReferenceID:      t.reference(),
		Audience:         Audience{To: []string{"the budget owners"}, CC: []string{"the allocator"}},
	}
}

// BudgetOverApprovalNeededMessage asks leadership to approve an allocation the
// owner approved that would take the line over budget, with the breakdown.
// To: the leadership approvers. CC: the line owners and the allocator, never the traveller.
func BudgetOverApprovalNeededMessage(s BudgetApprovalSettings, t BudgetApprovalTrip) Message {
	to := append([]string{}, t.Leadership...)
	desc := "An owner of the " + t.Line + " budget line approved this allocation. " + overText(t) +
		" Any one special approver can approve or reject it. The travel request is created after the budget is approved."
	return Message{
		App:        AppTravel,
		To:         to,
		CC:         budgetCC(to, append(append([]string{}, t.Owners...), t.Allocator)...),
		Subject:    subjectFor("Travel Budget Special Approval", t.reference(), tripName(t.TravellerName, t.Country)),
		TemplateID: FinanceTemplate,
		Content: map[string]string{
			"title":         "Travel Budget Special Approval",
			"description":   html.EscapeString(desc),
			"greeting_name": "Special Approver",
			"reason":        "You are receiving this because you approve travel that goes over a budget line, or because you are copied on it.",
			"action_label":  "Approve or Reject",
			"action_link":   approvalLink(s, t),
			"details_html":  budgetApprovalDetails(t),
		},
		NotificationType: BudgetOverApprovalNeeded,
		ReferenceID:      t.reference(),
		Audience: Audience{To: []string{"the special approvers"},
			CC: []string{"the budget owners", "the allocator"}},
	}
}

// firstName is the first word of a name, "" when unknown.
func firstName(name string) string {
	if f := strings.Fields(name); len(f) > 0 {
		return f[0]
	}
	return ""
}

// allocationLink is the Allocations tab of the engagement, where the allocation shows its budget state.
func allocationLink(s BudgetApprovalSettings, t BudgetApprovalTrip) string {
	if strings.TrimSpace(t.EngagementID) == "" {
		return ""
	}
	return strings.TrimRight(s.AppBaseURL, "/") + "/finance/engagement-app/engagements/" + url.PathEscape(t.EngagementID) + "/allocations"
}

// BudgetDecisionMessage tells the person who added the allocation that its travel budget was approved (the travel
// request was created) or not approved. To: the allocator. CC: the line owners and the Travel Team. Never the
// traveller (BudgetDecisionTravellerMessage tells them, without the figures) and never the travel agency. Without an allocator address the owners are the To, as before.
func BudgetDecisionMessage(s BudgetApprovalSettings, t BudgetApprovalTrip, approved bool) Message {
	to := budgetCC(nil, t.Allocator)
	if len(to) == 0 {
		to = append([]string{}, t.Owners...)
	}
	cc := budgetCC(to, append(append([]string{}, t.Owners...), s.team())...)
	title, kind, label, desc := "Travel Budget Approved", BudgetApproved, "View Travel Request", ""
	details := budgetApprovalDetails(t)
	link := TravelActionLink(s.AppBaseURL, t.JobNumber, "info")
	special := t.Stage == "LEADERSHIP"
	if t.Decider != "" {
		stage := "Budget Owner"
		if special {
			stage = "Special Approver"
		}
		details += detailsSection("Decided By", row{stage, t.Decider})
	}
	if approved {
		desc = "The travel budget for this allocation was approved against the " + t.Line + " budget line and the travel request " + t.JobNumber + " was created. You can now arrange travel."
	} else {
		title, kind, label, link = "Travel Budget Rejected", BudgetRejected, "View Allocation", allocationLink(s, t)
		who := "the budget owner"
		if special {
			who = "the special approver"
		}
		desc = "Unfortunately, " + who + " has not approved the travel budget for this allocation."
		details += detailsSection("Reason", row{"Reason Given", t.Reason}) +
			detailsSection("What You Can Do",
				row{"Right Now", "No travel request has been created for this allocation."},
				row{"Talk It Through", "Talk to " + who + ", named above, about the reason."},
				row{"Ask Again", "If the trip is still needed, add the person to the engagement again. That starts a new request for approval."})
	}
	return Message{
		App:        AppTravel,
		To:         to,
		CC:         cc,
		Subject:    subjectFor(title, t.JobNumber, tripName(t.TravellerName, t.Country)),
		TemplateID: FinanceTemplate,
		Content: map[string]string{
			"title":         title,
			"description":   html.EscapeString(desc),
			"greeting_name": firstName(t.AllocatorName),
			"reason":        "You are receiving this because you added this allocation, or because you are copied on it.",
			"action_label":  label,
			"action_link":   link,
			"details_html":  details,
		},
		NotificationType: kind,
		ReferenceID:      t.reference(),
		Audience: Audience{To: []string{"the person who added the allocation"},
			CC: []string{"the budget owners", "the travel team"}},
	}
}

// BudgetDecisionTravellerMessage tells the traveller the outcome of the travel budget of their trip. It is a
// message of its own because the one to the allocator carries the line's figures, which only owners, special
// approvers and the allocator see. To: the traveller. No figures, no typical cost, no over amount.
func BudgetDecisionTravellerMessage(s BudgetApprovalSettings, t BudgetApprovalTrip, approved bool) Message {
	title, kind, desc := "Travel Budget Approved", BudgetApproved,
		"The travel budget for your trip was approved and the travel request "+t.JobNumber+" was created."
	link := TravelActionLink(s.AppBaseURL, t.JobNumber, "info")
	label := "View Travel Request"
	special := t.Stage == "LEADERSHIP"
	details := budgetTripDetails(t)
	if t.Decider != "" {
		stage := "Budget Owner"
		if special {
			stage = "Special Approver"
		}
		details += detailsSection("Decided By", row{stage, t.Decider})
	}
	if !approved {
		title, kind, label, link = "Travel Budget Rejected", BudgetRejected, "", ""
		desc = "The travel budget for your trip was not approved, so no travel request has been created."
		details += detailsSection("Reason", row{"Reason Given", t.Reason})
	}
	to := budgetCC(nil, t.TravellerEmail)
	return Message{
		App:        AppTravel,
		To:         to,
		Subject:    subjectFor(title, t.JobNumber, tripName(t.TravellerName, t.Country)),
		TemplateID: FinanceTemplate,
		Content: map[string]string{
			"title":         title,
			"description":   html.EscapeString(desc),
			"greeting_name": firstName(t.TravellerName),
			"reason":        "You are receiving this because this travel budget decision is about your trip.",
			"action_label":  label,
			"action_link":   link,
			"details_html":  details,
		},
		NotificationType: kind,
		ReferenceID:      t.reference(),
		Audience:         Audience{To: []string{"the traveller"}},
	}
}
