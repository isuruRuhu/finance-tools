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
		m.Subject != "[Engagement App] Budget Line Needed: Pre-Sale Engagement Jane <Doe> to Sri Lanka" ||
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

// Budget Approval Needed: To the line owners, CC the allocator and the traveller.
func TestBudgetApprovalNeededMessage(t *testing.T) {
	s := BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com/", TravelGroup: "travel@example.com"}
	m := BudgetApprovalNeededMessage(s, approvalTrip())
	if m.NotificationType != BudgetApprovalNeeded || m.TemplateID != FinanceTemplate ||
		strings.Join(m.To, ",") != "o1@example.com,o2@example.com" ||
		strings.Join(m.CC, ",") != "alloc@example.com,jane@example.com" ||
		m.Subject != "[Engagement App] Budget Approval Needed: Jane <Doe> to Sri Lanka" ||
		m.Content["action_link"] != "https://one.wso2.com/finance/engagement-app/approvals/travel-budgets?allocation=A1" {
		t.Errorf("message = %+v", m)
	}
	noAgency(t, m)
	for k, v := range m.Content {
		if k != "details_html" && k != "action_link" && strings.Contains(html.UnescapeString(v), ";") {
			t.Errorf("%s has a semicolon: %q", k, v)
		}
	}
	// After a rejection the new owners are told what was rejected and why.
	tr := approvalTrip()
	tr.AfterRejection, tr.PreviousLine, tr.RejectionReason = true, "Sales: EU", "Too late"
	m = BudgetApprovalNeededMessage(s, tr)
	if !strings.Contains(m.Content["description"], "Sales: EU") || !strings.Contains(m.Content["description"],
		"Too late") ||
		strings.Join(m.CC, ",") != "alloc@example.com,jane@example.com" {
		t.Errorf("after rejection = %+v", m)
	}
}

// Special Approval Needed: To the special approvers, CC the owners, the allocator and the traveller, with the breakdown.
func TestBudgetOverApprovalNeededMessage(t *testing.T) {
	s := BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com"}
	m := BudgetOverApprovalNeededMessage(s, approvalTrip())
	if m.NotificationType != BudgetOverApprovalNeeded || strings.Join(m.To, ",") != "l1@example.com" ||
		strings.Join(m.CC, ",") != "o1@example.com,o2@example.com,alloc@example.com,jane@example.com" {
		t.Errorf("message = %+v", m)
	}
	noAgency(t, m)
	page := renderMessage(t, m)
	for _, want := range []string{"Special Approval Needed", "USD 350.10", "Spent So Far", "Typical Cost of This Trip", "USD 450.10",
		"Awaiting Approval"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

// Budget Approved and Rejected: To the owners, CC the allocator, the traveller
// and the Travel Team (the allocations team when blank), never the agency.
func TestBudgetDecisionMessage_Recipients(t *testing.T) {
	for _, approved := range []bool{true, false} {
		s := BudgetApprovalSettings{AppBaseURL: "https://one.wso2.com", TravelGroup: "travel@example.com"}
		m := BudgetDecisionMessage(s, approvalTrip(), approved)
		if strings.Join(m.To, ",") != "o1@example.com,o2@example.com" ||
			strings.Join(m.CC, ",") != "alloc@example.com,jane@example.com,travel@example.com" {
			t.Errorf("approved=%v to=%v cc=%v", approved, m.To, m.CC)
		}
		noAgency(t, m)
		want, hasReason := BudgetRejected, strings.Contains(renderMessage(t, m), "Over budget")
		if approved {
			want = BudgetApproved
		}
		if !approved && (m.Content["action_label"] != "" || m.Content["action_link"] != "" || strings.Contains(m.Content["description"], "another")) {
			t.Errorf("a rejection has no action: %+v", m.Content)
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
