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
	"html"
	"strings"
	"testing"
)

func lineTrip() BudgetLineTrip {
	return BudgetLineTrip{AllocationID: "A1", TravellerName: "Jane <Doe>", TravellerEmail: "jane@example.com",
		Country:   "Sri Lanka",
		StartDate: "2027-01-18", EndDate: "2027-01-22", Engagement: "E06405 Acme & Sons", AllocationType: "Pre-Sale Engagement",
		Allocator: "alloc@example.com"}
}

// Budget Line Needed: To the configured recipients, the allocator in CC, once.
func TestBudgetLineNeededMessage(t *testing.T) {
	s := BudgetSettings{Recipients: []string{"owner@example.com", "alloc@example.com"},
		AppBaseURL: "https://one.wso2.com/"}
	m := BudgetLineNeededMessage(s, lineTrip())
	if m.App != AppTravel || m.TemplateID != FinanceTemplate || m.NotificationType != "travelBudgetLineNeeded" || m.ReferenceID != "A1" ||
		strings.Join(m.To, ",") != "owner@example.com,alloc@example.com" || len(m.CC) != 0 ||
		m.Subject != "[Engagement App] Travel Budget Line Needed: A1 Pre-Sale Engagement Jane <Doe> to Sri Lanka" ||
		m.Content["action_label"] != "Set Budget Line" ||
		m.Content["action_link"] != "https://one.wso2.com/finance/engagement-app/settings/allocation-types?allocation=A1" {
		t.Errorf("message = %+v", m)
	}
	// The allocator is in CC when not already a recipient.
	s.Recipients = []string{"owner@example.com"}
	if m = BudgetLineNeededMessage(s, lineTrip()); strings.Join(m.CC, ",") != "alloc@example.com" {
		t.Errorf("CC = %v", m.CC)
	}
	page := renderMessage(t, m)
	for _, want := range []string{"Jane &lt;Doe&gt;", "Acme &amp; Sons", "Pre-Sale Engagement", "Set Budget Line"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

func approvalTrip() BudgetApprovalTrip {
	left, typical, awaiting, spent := 100.0, 450.1, 900.0, 4200.0
	t := BudgetApprovalTrip{BudgetLineTrip: lineTrip(), Line: "R&D: Choreo Cloud", LeftUSD: &left, TypicalUSD: &typical,
		AwaitingUSD: &awaiting, SpentUSD: &spent,
		Owners: []string{"o1@example.com",
			"o2@example.com"}, Leadership: []string{"l1@example.com"}, Allocator: "alloc@example.com",
		Decider: "o1@example.com", Reason: "Over budget", OverBudget: true, OverByUSD: 350.1}
	t.JobNumber = "TRV-2027-01-0042"
	t.EngagementID, t.AllocatorName = "E1", "Jamie Allocator"
	return t
}

func noAgency(t *testing.T, m Message) {
	t.Helper()
	for _, a := range append(append([]string{}, m.To...), m.CC...) {
		if strings.Contains(a, "agent") || strings.Contains(a, "agency") {
			t.Errorf("%s copies an agency address %q", m.NotificationType, a)
		}
	}
}

// Budget Approval Needed: To the line owners, CC the allocator, never the traveller.
func TestBudgetApprovalNeededMessage(t *testing.T) {
	s := BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com/", TravelGroup: "travel@example.com"}
	m := BudgetApprovalNeededMessage(s, approvalTrip())
	if m.NotificationType != BudgetApprovalNeeded || m.TemplateID != FinanceTemplate ||
		strings.Join(m.To, ",") != "o1@example.com,o2@example.com" ||
		strings.Join(m.CC, ",") != "alloc@example.com" ||
		m.Subject != "[Engagement App] Travel Budget Approval Needed: TRV-2027-01-0042 Jane <Doe> to Sri Lanka" ||
		m.Content["action_link"] != "https://one.wso2.com/finance/engagement-app/approvals/travel-budgets?allocation=A1" {
		t.Errorf("message = %+v", m)
	}
	noAgency(t, m)
	for k, v := range m.Content {
		if k != "details_html" && k != "action_link" && strings.Contains(html.UnescapeString(v), ";") {
			t.Errorf("%s has a semicolon: %q", k, v)
		}
	}
}

// Special Approval Needed: To the special approvers, CC the owners and the allocator, never the traveller, with the breakdown.
func TestBudgetOverApprovalNeededMessage(t *testing.T) {
	s := BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com"}
	m := BudgetOverApprovalNeededMessage(s, approvalTrip())
	if m.NotificationType != BudgetOverApprovalNeeded || strings.Join(m.To, ",") != "l1@example.com" ||
		strings.Join(m.CC, ",") != "o1@example.com,o2@example.com,alloc@example.com" {
		t.Errorf("message = %+v", m)
	}
	noAgency(t, m)
	page := renderMessage(t, m)
	for _, want := range []string{"Travel Budget Special Approval", "USD 350.10", "Spent So Far", "Typical Cost of This Trip", "USD 450.10",
		"Awaiting Approval"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

// Travel Budget Approved and Rejected: To the person who added the allocation, CC the line owners and
// the Travel Team (the allocations team when blank), never the agency.
func TestBudgetDecisionMessage_Recipients(t *testing.T) {
	for _, approved := range []bool{true, false} {
		s := BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com", TravelGroup: "travel@example.com"}
		m := BudgetDecisionMessage(s, approvalTrip(), approved)
		if strings.Join(m.To, ",") != "alloc@example.com" ||
			strings.Join(m.CC, ",") != "o1@example.com,o2@example.com,travel@example.com" {
			t.Errorf("approved=%v to=%v cc=%v", approved, m.To, m.CC)
		}
		noAgency(t, m)
		want, hasReason := BudgetRejected, strings.Contains(renderMessage(t, m), "Over budget")
		if approved {
			want = BudgetApproved
		}
		if !approved && (m.Content["action_label"] != "View Allocation" ||
			m.Content["action_link"] != "https://one.wso2.com/finance/engagement-app/engagements/E1/allocations" ||
			strings.Contains(m.Content["description"], "line")) {
			t.Errorf("a rejection offers the allocation, not another line: %+v", m.Content)
		}
		if m.NotificationType != want || hasReason == approved {
			t.Errorf("approved=%v kind=%s reasonShown=%v", approved, m.NotificationType, hasReason)
		}
		s.TravelGroup, s.AllocationsGroup = "", "allocations@example.com"
		if m = BudgetDecisionMessage(s, approvalTrip(), approved); m.CC[len(m.CC)-1] != "allocations@example.com" {
			t.Errorf("fallback CC = %v", m.CC)
		}
	}
}

// The rejection and the approval are for the person who added the allocation: To is that person, greeted by first
// name ("Hi," when unknown), the owners, the traveller and the Travel Team are copied; the one button of the
// rejection opens the allocation; the staging banner names the same roles.
func TestBudgetDecisionMessage_IsAddressedToTheAllocator(t *testing.T) {
	s := BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com", TravelGroup: "travel@example.com"}
	m := BudgetDecisionMessage(s, approvalTrip(), false)
	page := renderMessage(t, m)
	if m.Content["greeting_name"] != "Jamie" || !strings.Contains(page, ">Hi Jamie,<") || m.Subject != "[Engagement App] Travel Budget Rejected: TRV-2027-01-0042 Jane <Doe> to Sri Lanka" ||
		m.Content["title"] != "Travel Budget Rejected" || m.Content["action_label"] != "View Allocation" {
		t.Errorf("rejection: %+v", m.Content)
	}
	for _, want := range []string{"Unfortunately, the budget owner has not approved the travel budget for this allocation.", "Reason Given",
		"No travel request has been created", "add the person to the engagement again. That starts a new request for approval."} {
		if !strings.Contains(page, want) {
			t.Errorf("rejection page lacks %q", want)
		}
	}
	for _, bad := range []string{"another line", "admin", "Set Another"} {
		if strings.Contains(page, bad) {
			t.Errorf("rejection page mentions %q", bad)
		}
	}
	banner := stagingBanner(m.Audience)
	if !strings.Contains(banner, "the person who added the allocation") || !strings.Contains(banner, "the budget owners") ||
		strings.Contains(banner, "the traveller") || !strings.Contains(banner, "the travel team") {
		t.Errorf("banner = %s", banner)
	}
	tr := approvalTrip()
	tr.AllocatorName, tr.Stage = "", "LEADERSHIP"
	m = BudgetDecisionMessage(s, tr, false)
	if !strings.Contains(renderMessage(t, m), ">Hi,<") || !strings.Contains(m.Content["description"], "the special approver has not approved") {
		t.Errorf("unknown name or special approval stage: %+v", m.Content)
	}
	if ap := BudgetDecisionMessage(s, approvalTrip(), true); strings.Join(ap.To, ",") != "alloc@example.com" ||
		ap.Content["action_label"] != "View Travel Request" || ap.Content["title"] != "Travel Budget Approved" {
		t.Errorf("approved: %+v", ap)
	}
}

// Without a known amount the overrun is stated without one, with the note.
func TestOverTextWithoutAmount(t *testing.T) {
	tr := approvalTrip()
	tr.OverByUSD, tr.Note = 0, "Some costs could not be converted to USD."
	m := BudgetOverApprovalNeededMessage(BudgetApprovalSettings{}, tr)
	if d := m.Content["description"]; !strings.Contains(d, "This trip would go over the budget.") || strings.Contains(d, "USD 0.00") {
		t.Errorf("description = %q", d)
	}
	if !strings.Contains(m.Content["details_html"], "could not be converted") {
		t.Error("the note is missing from the details")
	}
}

// The traveller hears the decision in a message of their own: To the traveller only, with the trip and no figure
// of the line (budget, spent, upcoming, awaiting, left, typical cost, over amount).
func TestBudgetDecisionTravellerMessage_HasNoFigures(t *testing.T) {
	s := BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com", TravelGroup: "travel@example.com"}
	tr := approvalTrip()
	tr.OverBudget, tr.OverByUSD, tr.Note = true, 350.1, "A note"
	tr.Decider, tr.Reason = "o1@example.com", "No money"
	for _, approved := range []bool{true, false} {
		m := BudgetDecisionTravellerMessage(s, tr, approved)
		want := BudgetRejected
		if approved {
			want = BudgetApproved
		}
		if strings.Join(m.To, ",") != "jane@example.com" || len(m.CC) != 0 || m.NotificationType != want {
			t.Errorf("approved=%v message = %+v", approved, m)
		}
		noAgency(t, m)
		if b := stagingBanner(m.Audience); !strings.Contains(b, "<b>To</b> the traveller") || strings.Contains(b, "CC") {
			t.Errorf("banner = %s", b)
		}
		page := renderMessage(t, m)
		for _, banned := range []string{"USD", "Spent So Far", "Awaiting Approval", "Upcoming", "Typical Cost", "Left", "Over Budget",
			"Budget Line", "Choreo Cloud"} {
			if strings.Contains(page, banned) {
				t.Errorf("approved=%v page shows %q", approved, banned)
			}
		}
		if !strings.Contains(page, "Sri Lanka") || !strings.Contains(page, "Decided By") {
			t.Errorf("approved=%v page lacks the trip or the decider", approved)
		}
		if !approved && !strings.Contains(page, "No money") {
			t.Errorf("the rejection reason is missing")
		}
	}
}
