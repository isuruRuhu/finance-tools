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

package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

// flow is the allocation service and the budget service over fakes. The
// allocation type (12) maps to SALES_APAC (line 2).
type flow struct {
	alloc  AllocationService
	ent    *allocFakeEntity
	bf     *budgetFake
	bs     *BudgetService
	budget *allocFakeSender // what the budget service sent
	mail   *allocFakeSender // what the allocation service sent
}

// flowBudgetTTL is the reference cache of the flow tests: none, unless a test runs a "warm pod".
var flowBudgetTTL time.Duration

// flowBackendBudgetsOff makes the flow tests run a backend with BUDGETS_ENABLED=false against an entity that enforces.
var flowBackendBudgetsOff bool

func newFlow(enabled bool, approval bool) *flow {
	eng := allocTestEngagement(1)
	eng.StartDate, eng.EndDate = sp("2027-01-01"), sp("2027-12-31")
	ent := &allocFakeEntity{engagement: eng, allocations: map[string]engagemententity.AllocationRecord{}}
	ent.allocations["A0000000099"] = engagemententity.AllocationRecord{ID: "A0000000099", Email: "jane@wso2.com",
		StartDate: "2027-02-01",
		EndDate:   "2027-02-05", ClearanceStatus: sp("Confirmed"), IsTravelRequired: sp("Yes"), AddedBy: sp("mgr@wso2.com"),
		EngagementID: sp("E07201"), Engagement: &engagemententity.AllocationEngagementRef{ID: "E07201", EngagementTypeID: 1}}
	bf := newBudgetFake()
	if approval {
		bf.lines[1].HolderEmails, bf.lines[1].ApprovalRequired = []string{"owner1@wso2.com", "owner2@wso2.com"}, true
	}
	ent.budget, ent.budgetOn = bf, enabled // the fake entity decides like the real one, from the same rules
	bsnd, msnd := &allocFakeSender{}, &allocFakeSender{}
	bs := newBudgetSvc(bf, nil, bsnd, flowBudgetTTL)
	deps := allocTestDeps(ent, allocTestHR(), msnd)
	if enabled && !flowBackendBudgetsOff {
		deps.Budgets = bs
	}
	return &flow{alloc: NewAllocationService(deps), ent: ent, bf: bf, bs: bs, budget: bsnd, mail: msnd}
}

func (f *flow) create(t *testing.T) domain.AllocationCreated {
	t.Helper()
	out, err := f.alloc.Create(context.Background(), allocPerms(16), "E07201", domain.AllocationCreateRequest{
		ConsultantEmail: sp("jane@wso2.com"), StartDate: sp("2027-02-01"), EndDate: sp("2027-02-05"), TravelRequired: bp(true),
		ClearanceStatus: sp("Confirmed")})
	if err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	return out
}

// rec is the entity's record of A0000000099 in a status on a line.
func rec(status string, line int) engagemententity.AllocationBudget {
	y, ty := 2027, 12
	return engagemententity.AllocationBudget{AllocationID: "A0000000099", Status: status, BudgetYear: &y,
		BudgetLineID:     &line,
		AllocationTypeID: &ty, EngagementID: "E07201", TravellerEmail: "jane@wso2.com", StartDate: "2027-02-01", EndDate: "2027-02-05",
		Country: sp("Sri Lanka"), AllocationType: sp("Consulting"), AddedBy: "mgr@wso2.com"}
}

func ownerPerms(addr string) domain.Perms {
	return domain.Perms{Email: addr, Alloc: domain.NewPrivilegeSet([]int{1}), Travel: domain.NewPrivilegeSet([]int{49})}
}

func joined(v []string) string { return strings.Join(v, ",") }

func isConflict(err error) bool { return errors.As(err, new(*apierror.ConflictError)) }

// Approval not required: the trip is created at once, as before, on the type's line.
func TestFlow_NoApprovalCreatesTheTripAtOnce(t *testing.T) {
	f := newFlow(true, false)
	out := f.create(t)
	b, ok := out.Budget.Value, out.Budget.Set
	if out.TravelRequest == nil || !ok || b == nil || b.JobNumber != *out.TravelRequest || b.State != "NotRequired" || b.Line == nil || b.Line.LineID != 2 {
		t.Fatalf("out = %+v budget = %+v", out, out.Budget)
	}
	if got := f.bf.allocs["A0000000099"]; got.Status != "Approved" || *got.BudgetLineID != 2 {
		t.Errorf("record = %+v (the requested line 1 must be ignored)", got)
	}
	// The confirmation is sent in ONE place, the budget notification of the Approved state: not by the
	// allocation flow as well. Exactly one confirmation goes out (a duplicate doubles the count).
	if len(f.budget.sent) != 0 || out.EmailsSent || len(f.mail.sent) != 1 {
		t.Errorf("budget mails %d, allocation mails %d, direct send = %v", len(f.budget.sent), len(f.mail.sent),
			out.EmailsSent)
	}
}

// Approval required: no trip and no job number, the owners are asked once, and
// the allocation email waits for the trip.
func TestFlow_ApprovalRequiredCreatesNoTripUntilApproved(t *testing.T) {
	f := newFlow(true, true)
	out := f.create(t)
	b := out.Budget.Value
	if out.TravelRequest != nil || b == nil || b.State != "PendingApproval" || b.JobNumber != "" || b.Message != "Waiting for budget approval" ||
		out.Allocation.TravelRequest != nil || out.Allocation.Budget == nil || out.Allocation.Budget.State != "PendingApproval" {
		t.Fatalf("out = %+v budget = %+v", out, out.Budget)
	}
	if got := f.bf.allocs["A0000000099"]; got.Status != "Pending" || *got.BudgetLineID != 2 {
		t.Errorf("record = %+v", got)
	}
	if out.EmailsSent || len(f.mail.sent) != 0 {
		t.Errorf("the allocation email must wait for the trip: %v", f.mail.sent)
	}
	if len(f.budget.sent) != 1 {
		t.Fatalf("budget mails = %d", len(f.budget.sent))
	}
	m := f.budget.sent[0]
	if m.NotificationType != "travelBudgetApprovalNeeded" || joined(m.To) != "owner1@wso2.com,owner2@wso2.com" ||
		joined(m.CC) != "mgr@wso2.com,jane@wso2.com" {
		t.Errorf("approval needed: to %v cc %v", m.To, m.CC)
	}
	// The same confirmation again finds the record: no second email.
	f.create(t) // the same allocation again: the entity finds its row, Created is false
	if len(f.budget.sent) != 1 {
		t.Errorf("a repeat sent %d emails", len(f.budget.sent))
	}
}

// Owner approves within budget: the trip is created by the entity, "Budget
// Approved" goes to the owners (CC allocator, traveller, Travel Team, never the
// agency) and the allocation email the confirmation sends is sent now.
func TestFlow_OwnerApprovalCreatesTheTripAndSendsWhatConfirmationSends(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	v, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"})
	if err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	if v.State != "Approved" || v.JobNumber != "TRV-2027-02-0001" {
		t.Fatalf("view = %+v", v)
	}
	if len(f.bf.alDecided) != 1 || f.bf.alDecided[0].Stage != "OWNER" || f.bf.alDecided[0].OverBudget || f.bf.alDecided[0].Breakdown == nil {
		t.Errorf("decision = %+v", f.bf.alDecided)
	}
	if len(f.budget.sent) != 1 {
		t.Fatalf("budget mails = %d", len(f.budget.sent))
	}
	m := f.budget.sent[0]
	if m.NotificationType != "travelBudgetApproved" || joined(m.To) != "mgr@wso2.com" ||
		joined(m.CC) != "owner1@wso2.com,owner2@wso2.com,jane@wso2.com,travel@example.com" {
		t.Errorf("approved: to %v cc %v", m.To, m.CC)
	}
	for _, a := range append(m.To, m.CC...) {
		if strings.Contains(a, "agent") {
			t.Errorf("agency address %q", a)
		}
	}
	if len(f.mail.sent) == 0 {
		t.Error("the allocation email of the confirmation was not sent after the trip was created")
	}
}

// Over budget means nothing is left before this trip (budget - spent -
// upcoming <= 0): the owner's approval then goes to leadership, whose approval
// creates the trip.
func TestFlow_NothingLeftSendsTheOwnersApprovalToLeadership(t *testing.T) {
	f := newFlow(true, true)
	f.bf.leaders = []string{"lead1@wso2.com"}
	two := 2
	f.bf.ledger = engagemententity.BudgetLedger{ExpenseAvailable: true,
		Trips: []engagemententity.BudgetLedgerTrip{ltrip("T1", &two, "Completed", "Germany", "2027-02-10")},
		Costs: []engagemententity.BudgetLedgerCost{lcost("T1", "USD", 5000)}}
	f.bf.addAlloc(rec("Pending", 2))
	ctx := context.Background()
	v, err := f.bs.DecideAllocation(ctx, ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "Approved"})
	if err != nil || v.State != "PendingLeadership" || v.JobNumber != "" {
		t.Fatalf("owner stage: %+v %v", v, err)
	}
	f.bs.wait()
	if d := f.bf.alDecided[0]; !d.OverBudget || d.Breakdown == nil || !d.Breakdown.OverBudget || d.Breakdown.LeftUSD != 0 {
		t.Errorf("decision = %+v breakdown = %+v", d, d.Breakdown)
	}
	if len(f.budget.sent) != 1 {
		t.Fatalf("mails = %d", len(f.budget.sent))
	}
	m := f.budget.sent[0]
	if m.NotificationType != "travelBudgetOverApprovalNeeded" || joined(m.To) != "lead1@wso2.com" ||
		joined(m.CC) != "owner1@wso2.com,owner2@wso2.com,mgr@wso2.com,jane@wso2.com" {
		t.Errorf("over budget mail: to %v cc %v", m.To, m.CC)
	}
	// An owner cannot decide the leadership stage, a stranger neither.
	for _, who := range []string{"owner1@wso2.com", "stranger@wso2.com"} {
		if _, err := f.bs.DecideAllocation(ctx, ownerPerms(who), "A0000000099",
			domain.BudgetApprovalDecide{Decision: "Approved"}); !isForbidden(err) {
			t.Errorf("%s decided the leadership stage: %v", who, err)
		}
	}
	// Any one leadership approver approves: the trip is created.
	v, err = f.bs.DecideAllocation(ctx, ownerPerms("lead1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "Approved"})
	f.bs.wait()
	if err != nil || v.State != "Approved" || v.JobNumber == "" || f.bf.alDecided[1].Stage != "LEADERSHIP" {
		t.Fatalf("leadership stage: %+v %v", v, err)
	}
	if got := f.budget.sent[len(f.budget.sent)-1].NotificationType; got != "travelBudgetApproved" || len(f.mail.sent) == 0 {
		t.Errorf("last mail %q, allocation mails %d", got, len(f.mail.sent))
	}
}

// The trip's own estimate is not counted: with USD 0.01 left the owner's
// approval alone creates the trip, however high the typical cost is. A line
// with nothing, or less than nothing, left goes to leadership.
func TestFlow_LeadershipOnlyWhenNothingIsLeft(t *testing.T) {
	for name, c := range map[string]struct {
		spent      float64
		leadership bool
	}{
		"0.01 left":    {4999.99, false},
		"nothing left": {5000, true},
		"already over": {5200, true},
		"plenty left":  {10, false},
	} {
		f := newFlow(true, true)
		f.bf.leaders = []string{"lead1@wso2.com"}
		two := 2
		f.bf.ledger = engagemententity.BudgetLedger{ExpenseAvailable: true,
			Trips: []engagemententity.BudgetLedgerTrip{ltrip("T1", &two, "Completed", "Sri Lanka", "2027-02-10"),
				ltrip("P1", nil, "Completed", "Sri Lanka", "2026-06-10")},
			Costs: []engagemententity.BudgetLedgerCost{lcost("T1", "USD", c.spent),
				lcost("P1", "USD", 9000)}} // a typical trip far above what is left
		f.bf.addAlloc(rec("Pending", 2))
		v, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
			domain.BudgetApprovalDecide{Decision: "Approved"})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.leadership != (v.State == "PendingLeadership") || c.leadership == (v.JobNumber != "") {
			t.Errorf("%s: state %s job %q", name, v.State, v.JobNumber)
		}
		if bd := f.bf.alDecided[0].Breakdown; bd.TypicalCostUSD == nil {
			t.Errorf("%s: the breakdown still shows the typical cost: %+v", name, bd)
		}
	}
}

// Nothing left and nobody to ask: the owner's approval is refused, never let through.
func TestFlow_NoLeadershipApproverRefusesTheOwnersApproval(t *testing.T) {
	f := newFlow(true, true)
	two := 2
	f.bf.ledger = engagemententity.BudgetLedger{Trips: []engagemententity.BudgetLedgerTrip{ltrip("T1", &two, "Completed",
		"Germany", "2027-02-10")},
		Costs: []engagemententity.BudgetLedgerCost{lcost("T1", "USD", 5000)}}
	f.bf.addAlloc(rec("Pending", 2))
	_, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "Approved"})
	if !isAllocValidation(err, "") || len(f.bf.alDecided) != 0 {
		t.Errorf("err = %v decided = %v", err, f.bf.alDecided)
	}
}

// Rejection (owner or leadership) is final: no trip, "Travel Budget Rejected" with the
// reason to the owners (CC allocator, traveller, Travel Team).
func TestFlow_RejectionIsFinalAndMailed(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	v, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner2@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "rejected", Reason: "Not this quarter"})
	f.bs.wait()
	if err != nil || v.State != "Rejected" || v.JobNumber != "" || v.Approval == nil || v.Approval.Reason == nil {
		t.Fatalf("view = %+v %v", v, err)
	}
	m := f.budget.sent[0]
	if m.NotificationType != "travelBudgetRejected" || joined(m.To) != "mgr@wso2.com" ||
		joined(m.CC) != "owner1@wso2.com,owner2@wso2.com,jane@wso2.com,travel@example.com" ||
		!strings.Contains(m.Content["details_html"], "Not this quarter") || m.Content["action_label"] != "View Allocation" ||
		m.Content["action_link"] != "https://one.example/finance/engagement-app/engagements/E07201/allocations" {
		t.Errorf("rejected mail: %+v", m)
	}
	// Nobody can decide it again.
	if _, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); !isConflict(err) {
		t.Errorf("second decision: %v", err)
	}
}

// Two owners decide at the same time: the entity applies one, the other is a
// conflict and sends nothing.
func TestFlow_DoubleDecisionOneWins(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, who := range []string{"owner1@wso2.com", "owner2@wso2.com"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = f.bs.DecideAllocation(context.Background(), ownerPerms(who), "A0000000099",
				domain.BudgetApprovalDecide{Decision: "approved"})
		}()
	}
	wg.Wait()
	f.bs.wait()
	wins := 0
	for _, e := range errs {
		if e == nil {
			wins++
		} else if !isConflict(e) {
			t.Errorf("loser: %v", e)
		}
	}
	if wins != 1 || len(f.bf.alDecided) != 1 || len(f.budget.sent) != 1 {
		t.Errorf("wins %d, applied %d, mails %d", wins, len(f.bf.alDecided), len(f.budget.sent))
	}
}

// Gates: a non-owner, a travel agent and an allocator cannot decide.
func TestFlow_OnlyOwnersAndSuperAdminsDecide(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	agent := domain.Perms{Email: "agent@acme.com", Alloc: domain.NewPrivilegeSet(nil),
		Travel: domain.NewPrivilegeSet([]int{4, 6, 49})}
	for name, p := range map[string]domain.Perms{"non-owner": ownerPerms("stranger@wso2.com"), "agent": agent,
		"allocator": domain.Perms{Email: "mgr@wso2.com", Alloc: domain.NewPrivilegeSet([]int{6, 16, 21}),
			Travel: domain.NewPrivilegeSet(nil)}} {
		if _, err := f.bs.DecideAllocation(context.Background(), p, "A0000000099",
			domain.BudgetApprovalDecide{Decision: "approved"}); !isForbidden(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.bs.DecideAllocation(context.Background(), budgetAdminPerms(), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "rejected"}); err != nil {
		t.Errorf("a super admin of both apps decides the owner stage: %v", err)
	}
	if _, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "maybe"}); !isAllocValidation(err, "") {
		t.Errorf("bad decision: %v", err)
	}
}

// Nobody but a super admin of both apps changes a line, in any state. From
// Rejected the flow restarts on the new line and its owners are asked.
func TestFlow_OnlySuperAdminSetsAnotherLineAfterARejection(t *testing.T) {
	ctx := context.Background()
	for _, status := range []string{"Pending", "PendingLeadership", "Rejected", "Approved", "NoLine"} {
		f := newFlow(true, true)
		f.bf.addAlloc(rec(status, 2))
		creator := domain.Perms{Email: "mgr@wso2.com", Alloc: domain.NewPrivilegeSet([]int{6, 16, 21}),
			Travel: domain.NewPrivilegeSet([]int{1, 5, 29})}
		for name, p := range map[string]domain.Perms{"creator": creator, "owner": ownerPerms("owner1@wso2.com"),
			"only the allocations group": {Email: "x@wso2.com", Alloc: domain.NewPrivilegeSet([]int{23}),
				Travel:     domain.NewPrivilegeSet([]int{29}),
				AllocRoles: []string{domain.AllocationsSuperAdminGroup}}} {
			if _, err := f.bs.ChangeAllocationLine(ctx, p, "A0000000099", 1); !isForbidden(err) {
				t.Errorf("%s (%s): %v", name, status, err)
			}
		}
		if len(f.bf.resolved) != 0 {
			t.Errorf("%s: a forbidden change reached the entity", status)
		}
	}
	// A super admin from Rejected: another line that needs approval asks its owners.
	f := newFlow(true, true)
	f.bf.lines[0].HolderEmails, f.bf.lines[0].ApprovalRequired = []string{"eu-owner@wso2.com"}, true
	f.bf.addAlloc(func() engagemententity.AllocationBudget { r := rec("Rejected", 2); r.Reason = sp("No"); return r }())
	v, err := f.bs.ChangeAllocationLine(ctx, budgetAdminPerms(), "A0000000099", 1)
	f.bs.wait()
	if err != nil || v.State != "PendingApproval" || v.Line == nil || v.Line.LineID != 1 {
		t.Fatalf("view = %+v %v", v, err)
	}
	if len(f.budget.sent) != 1 || joined(f.budget.sent[0].To) != "eu-owner@wso2.com" || joined(f.budget.sent[0].CC) != "mgr@wso2.com,jane@wso2.com" {
		t.Errorf("mails = %+v", f.budget.sent)
	}
	// A line that needs no approval creates the trip (and sends the allocation email).
	f = newFlow(true, true)
	f.bf.addAlloc(rec("Rejected", 2))
	if v, err = f.bs.ChangeAllocationLine(ctx, budgetAdminPerms(), "A0000000099",
		3); err != nil || v.State != "Approved" || v.JobNumber == "" {
		t.Fatalf("no approval line: %+v %v", v, err)
	}
	f.bs.wait()
	if len(f.mail.sent) == 0 {
		t.Error("the allocation email was not sent for the created trip")
	}
	// Only a Rejected allocation, only an Active line of its year.
	f = newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	if _, err := f.bs.ChangeAllocationLine(ctx, budgetAdminPerms(), "A0000000099", 1); !isConflict(err) {
		t.Errorf("not rejected: %v", err)
	}
	f.bf.addAlloc(rec("Rejected", 2))
	if _, err := f.bs.ChangeAllocationLine(ctx, budgetAdminPerms(), "A0000000099", 99); !isAllocValidation(err, "") {
		t.Errorf("unknown line: %v", err)
	}
}

// The fallback for a race: the check saw a line, the line was gone when the entity decided. The allocation is
// saved, no trip, the client is told, and one email goes to the recipients with the allocator in CC, once.
func TestFlow_NoLineSavesTheAllocationAndEmailsOnce(t *testing.T) {
	flowBudgetTTL = time.Hour // a running pod: the check reads the cached rules
	t.Cleanup(func() { flowBudgetTTL = 0 })
	f := newFlow(true, false)
	if _, err := f.bs.typeRules(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.bf.rules = nil // the line goes away before the entity decides
	out := f.create(t)
	b := out.Budget.Value
	if out.TravelRequest != nil || b == nil || b.State != "NoLine" || b.Message != domain.BudgetLineToBeDecided || out.Allocation.ID == "" {
		t.Fatalf("out = %+v budget = %+v", out, out.Budget)
	}
	if got := f.bf.allocs["A0000000099"]; got.Status != "NoLine" || got.BudgetLineID != nil {
		t.Errorf("record = %+v", got)
	}
	if len(f.budget.sent) != 1 || f.budget.sent[0].NotificationType != "travelBudgetLineNeeded" ||
		joined(f.budget.sent[0].To) != "owner@example.com" || joined(f.budget.sent[0].CC) != "mgr@wso2.com" || len(f.mail.sent) != 0 {
		t.Fatalf("mails: %+v / %d", f.budget.sent, len(f.mail.sent))
	}
	f.create(t)
	if len(f.budget.sent) != 1 {
		t.Errorf("a repeat sent %d emails", len(f.budget.sent))
	}
}

// A super admin sets the type's line: the allocations that waited continue
// through the normal flow, once. A second run (or a concurrent one) changes
// nothing and sends nothing.
func TestFlow_SettingTheTypesLineContinuesPendingAllocationsOnce(t *testing.T) {
	f := newFlow(true, true)
	f.bf.rules = nil
	r := rec("NoLine", 0)
	r.BudgetLineID = nil
	f.bf.addAlloc(r)
	f.bf.addAlloc(func() engagemententity.AllocationBudget {
		o := r
		o.AllocationID = "A2"
		o.AllocationTypeID = ip(13)
		return o
	}()) // another type
	ctx := context.Background()
	if _, err := f.bs.SaveAllocationTypeRule(ctx, budgetAdminPerms(), 12,
		domain.BudgetRuleInput{RuleKind: "LINE", LineCode: sp("SALES_APAC")}); err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	if got := f.bf.allocs["A0000000099"]; got.Status != "Pending" || *got.BudgetLineID != 2 {
		t.Fatalf("record = %+v", got)
	}
	if f.bf.allocs["A2"].Status != "NoLine" {
		t.Error("an allocation of another type continued")
	}
	if len(f.budget.sent) != 1 || f.budget.sent[0].NotificationType != "travelBudgetApprovalNeeded" {
		t.Fatalf("mails = %+v", f.budget.sent)
	}
	// Saved again: nothing is NoLine any more for this type.
	if _, err := f.bs.SaveAllocationTypeRule(ctx, budgetAdminPerms(), 12,
		domain.BudgetRuleInput{RuleKind: "LINE", LineCode: sp("SALES_APAC")}); err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	if len(f.budget.sent) != 1 {
		t.Errorf("second run: %d mails", len(f.budget.sent))
	}
	// A line that needs no approval creates the trip instead.
	f = newFlow(true, false)
	f.bf.rules = nil
	f.bf.addAlloc(r)
	if _, err := f.bs.SaveAllocationTypeRule(ctx, budgetAdminPerms(), 12,
		domain.BudgetRuleInput{RuleKind: "LINE", LineCode: sp("SALES_APAC")}); err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	if got := f.bf.allocs["A0000000099"]; got.Status != "Approved" || got.JobNumber == nil || len(f.mail.sent) == 0 {
		t.Errorf("record = %+v, allocation mails %d", got, len(f.mail.sent))
	}
}

// Only a super admin of both apps maps allocation types to lines.
func TestFlow_OnlySuperAdminsMapTypesToLines(t *testing.T) {
	f := newFlow(true, false)
	if _, err := f.bs.SaveAllocationTypeRule(context.Background(), budgetPerms(29), 12,
		domain.BudgetRuleInput{RuleKind: "LINE", LineCode: sp("SALES_EU")}); !isForbidden(err) {
		t.Errorf("err = %v", err)
	}
}

// An edit sent a held allocation back to the start: the entity decided it afresh (a row made for other
// inputs is not adopted) and the owners are asked again, once, by the call that moved it.
func TestFlow_EditedAllocationRestartsTheApproval(t *testing.T) {
	f := newFlow(true, true)
	f.ent.allocations["A0000000099"] = engagemententity.AllocationRecord{ID: "A0000000099", Email: "jane@wso2.com",
		StartDate: "2027-02-01",
		EndDate:   "2027-02-05", ClearanceStatus: sp("Accepted by Consultant"), IsTravelRequired: sp("Yes"), AddedBy: sp("mgr@wso2.com"),
		AllocationTypeID: ip(12), EngagementID: sp("E07201"), Engagement: &engagemententity.AllocationEngagementRef{ID: "E07201", EngagementTypeID: 1}}
	old := rec("Pending", 2)
	old.Fingerprint = "an older version of the trip"
	f.bf.addAlloc(old)
	if _, err := f.alloc.UpdateStatus(context.Background(), allocPerms(6, 16, 20, 21, 32, 33), "A0000000099",
		domain.AllocationStatusUpdate{ClearanceStatus: sp("Confirmed")}); err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	if got := f.bf.allocs["A0000000099"]; got.Status != "Pending" || len(f.budget.sent) != 1 || f.budget.sent[0].NotificationType != "travelBudgetApprovalNeeded" {
		t.Errorf("record %+v mails %+v", got, f.budget.sent)
	}
}

// Budgets off: the entity request and the response are what they were before
// travel budgets existed.
func TestFlow_BudgetsOffIsByteIdentical(t *testing.T) {
	f := newFlow(false, true)
	out := f.create(t)
	req, _ := json.Marshal(f.ent.bulk[0])
	const wantReq = `{"newAllocations":[{"email":"jane@wso2.com","allocationTypeId":12,"status":"Active","allocationStatus":"Active",` +
		`"clearanceStatus":"Confirmed","startDate":"2027-02-01","endDate":"2027-02-05","startTime":null,"endTime":null,"timeZone":null,` +
		`"engagementId":"E07201","engagementCode":"NWB-CO","isTravelRequired":"Yes","isRecurring":"No","comment":null}],` +
		`"updateAllocations":null,"allocationLogs":null,"requestStatusInProgress":"E07201","createdBy":"mgr@wso2.com"}`
	if string(req) != wantReq {
		t.Errorf("entity request changed:\n%s\nwant\n%s", req, wantReq)
	}
	resp, _ := json.Marshal(out)
	if strings.Contains(string(resp), "budget") || !strings.Contains(string(resp), `"travelRequest":"TRV-2026-11-0001"`) || !out.EmailsSent {
		t.Errorf("response changed: %s", resp)
	}
	if len(f.budget.sent) != 0 {
		t.Errorf("budget mails with the flag off: %d", len(f.budget.sent))
	}
}

// With budgets on nothing budget related is sent either: the request to the entity is the same bytes.
func TestFlow_BudgetsOnSendsTheEntityTheSameRequest(t *testing.T) {
	on, off := newFlow(true, true), newFlow(false, true)
	on.create(t)
	off.create(t)
	a, _ := json.Marshal(on.ent.bulk[0])
	b, _ := json.Marshal(off.ent.bulk[0])
	if string(a) != string(b) {
		t.Errorf("the request changed with the flag:\n%s\n%s", a, b)
	}
}

// Leadership approvers are maintained by super admins of both apps only.
func TestFlow_LeadershipApproversAreMaintainedBySuperAdmins(t *testing.T) {
	f := newFlow(true, false)
	ctx := context.Background()
	if _, err := f.bs.SaveLeadershipApprovers(ctx, budgetPerms(29), []string{"l@wso2.com"}); !isForbidden(err) {
		t.Errorf("save: %v", err)
	}
	if _, err := f.bs.LeadershipApprovers(ctx, budgetPerms(29)); !isForbidden(err) {
		t.Errorf("read: %v", err)
	}
	got, err := f.bs.SaveLeadershipApprovers(ctx, budgetAdminPerms(), []string{"l@wso2.com"})
	if err != nil || len(got) != 1 || !f.bs.IsLeader(ctx, "L@wso2.com") || f.bs.IsLeader(ctx, "x@wso2.com") {
		t.Errorf("got %v %v", got, err)
	}
}

// The approvals list: owners see the owner stage of their lines with the
// breakdown, leadership the leadership stage, others nothing.
func TestFlow_ApprovalsList(t *testing.T) {
	f := newFlow(true, true)
	f.bf.leaders = []string{"lead1@wso2.com"}
	f.bf.addAlloc(rec("Pending", 2))
	second := rec("PendingLeadership", 2)
	second.AllocationID = "A2"
	f.bf.addAlloc(second)
	ctx := context.Background()
	pg, err := f.bs.Approvals(ctx, ownerPerms("owner1@wso2.com"), false, "", 50, 0)
	if err != nil || !pg.Approver || pg.Leadership || len(pg.Items) != 1 || pg.Items[0].AllocationID != "A0000000099" ||
		pg.Items[0].Stage != "OWNER" || !pg.Items[0].CanDecide || pg.Items[0].Breakdown == nil || pg.Items[0].JobNumber != nil {
		t.Fatalf("owner page = %+v %v", pg, err)
	}
	if it := pg.Items[0]; it.LeftUSD == nil || it.Breakdown == nil || *it.LeftUSD != it.Breakdown.LeftUSD {
		t.Errorf("the flat leftUsd copy of the breakdown is missing: %+v", it)
	}
	pg, _ = f.bs.Approvals(ctx, ownerPerms("lead1@wso2.com"), false, "", 50, 0)
	if !pg.Leadership || len(pg.Items) != 1 || pg.Items[0].Stage != "LEADERSHIP" || !pg.Items[0].CanDecide {
		t.Errorf("leadership page = %+v", pg)
	}
	pg, _ = f.bs.Approvals(ctx, ownerPerms("stranger@wso2.com"), false, "", 50, 0)
	if pg.Approver || len(pg.Items) != 0 {
		t.Errorf("stranger page = %+v", pg)
	}
}

// The allocationId filter finds one row under the same visibility as the list: an owner sees an allocation of
// their line, never another's, and a stranger sees nothing.
func TestFlow_ApprovalsListByAllocation(t *testing.T) {
	f := newFlow(true, true)
	f.bf.leaders = []string{"lead1@wso2.com"}
	f.bf.addAlloc(rec("Pending", 2))
	second := rec("PendingLeadership", 2)
	second.AllocationID = "A2"
	f.bf.addAlloc(second)
	ctx := context.Background()
	pg, err := f.bs.Approvals(ctx, ownerPerms("owner1@wso2.com"), false, "A0000000099", 50, 0)
	if err != nil || len(pg.Items) != 1 || pg.Total != 1 || pg.Items[0].AllocationID != "A0000000099" {
		t.Fatalf("owner, own pending allocation: %+v %v", pg, err)
	}
	if pg, _ = f.bs.Approvals(ctx, ownerPerms("owner1@wso2.com"), false, "A2", 50, 0); len(pg.Items) != 0 || pg.Total != 0 {
		t.Errorf("owner must not see the leadership-stage allocation: %+v", pg)
	}
	if pg, _ = f.bs.Approvals(ctx, ownerPerms("lead1@wso2.com"), false, "A2", 50, 0); len(pg.Items) != 1 {
		t.Errorf("leadership approver finds the allocation of their stage: %+v", pg)
	}
	if pg, _ = f.bs.Approvals(ctx, ownerPerms("stranger@wso2.com"), false, "A0000000099", 50, 0); len(pg.Items) != 0 || pg.Approver {
		t.Errorf("stranger: %+v", pg)
	}
	if pg, _ = f.bs.Approvals(ctx, budgetAdminPerms(), false, "nope", 50, 0); len(pg.Items) != 0 {
		t.Errorf("unknown id: %+v", pg)
	}
}

// Allocation types need a line while budgets are on, create and edit; nothing
// changes while they are off.
func TestSettings_AllocationTypeNeedsALineOnlyWithBudgetsOn(t *testing.T) {
	f := newFlow(true, false)
	ctx := context.Background()
	ent := &settingsFake{}
	f.bf.types = append(f.bf.types,
		engagemententity.AllocationType{ID: 77, AllocationTypeName: "New type", EngagementTypeID: 1})
	on := &settingsService{entity: ent, refs: noRefs{}, typeLines: f.bs}
	off := &settingsService{entity: ent, refs: noRefs{}}
	in := domain.SettingsAllocationTypeInput{EngagementTypeID: 1, AllocationTypeName: "New type"}
	if _, err := on.CreateAllocationType(ctx, budgetAdminPerms(), in); !isAllocValidation(err,
		"Choose the travel budget line of the allocation type.") || ent.created != 0 {
		t.Errorf("create without a line: %v (created %d)", err, ent.created)
	}
	in.BudgetLineCode = sp("NOPE")
	if _, err := on.CreateAllocationType(ctx, budgetAdminPerms(), in); !isAllocValidation(err, "") || ent.created != 0 {
		t.Errorf("create with an unknown line: %v", err)
	}
	in.BudgetLineCode = sp("SALES_EU")
	if _, err := on.CreateAllocationType(ctx, budgetAdminPerms(), in); err != nil || ent.created != 1 {
		t.Fatalf("create with a line: %v", err)
	}
	f.bs.wait()
	var saved bool
	for _, r := range f.bf.rules {
		saved = saved || r.AllocationTypeID == 77 && engagementVal(r.LineCode) == "SALES_EU"
	}
	if !saved {
		t.Error("the line was not saved with the new type")
	}
	// Edit: a type without a line needs one, a type with one may omit it.
	in.BudgetLineCode = nil
	if _, err := on.UpdateAllocationType(ctx, budgetAdminPerms(), 13, in); !isAllocValidation(err,
		"Choose the travel budget line of the allocation type.") || ent.updated != 0 {
		t.Errorf("edit of a type without a line: %v", err)
	}
	if _, err := on.UpdateAllocationType(ctx, budgetAdminPerms(), 12, in); err != nil {
		t.Errorf("edit of a type that has a line: %v", err)
	}
	// Without the flag nothing is required.
	in.BudgetLineCode = nil
	if _, err := off.CreateAllocationType(ctx, budgetAdminPerms(), in); err != nil {
		t.Errorf("flag off create: %v", err)
	}
	if _, err := off.UpdateAllocationType(ctx, budgetAdminPerms(), 13, in); err != nil {
		t.Errorf("flag off edit: %v", err)
	}
}

type noRefs struct{ ReferenceService }

func (noRefs) Invalidate() {}

type settingsFake struct {
	EngagementEntityAPI
	created, updated, deleted int
	types                     []engagemententity.AllocationType
}

func (f *settingsFake) SettingsDeleteAllocationType(context.Context, int, string) error {
	f.deleted++
	return nil
}

func (f *settingsFake) SettingsCreateAllocationType(context.Context,
	engagemententity.SettingsAllocationTypeFields) (engagemententity.AllocationType, error) {
	f.created++
	return engagemententity.AllocationType{ID: 77}, nil
}

func (f *settingsFake) SettingsUpdateAllocationType(_ context.Context, id int,
	_ engagemententity.SettingsAllocationTypeFields) (engagemententity.AllocationType, error) {
	f.updated++
	return engagemententity.AllocationType{ID: id}, nil
}

// The approvals list carries the stateKey of each row; a decision that sends it back is applied only while the row
// is still in that state (an edit or a line change moves the key), and one without it works as before.
func TestFlow_ADecisionIsBoundToTheStateTheApproverSaw(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	ctx := context.Background()
	owner := ownerPerms("owner1@wso2.com")
	pg, err := f.bs.Approvals(ctx, owner, false, "", 50, 0)
	if err != nil || len(pg.Items) != 1 || pg.Items[0].StateKey != "Pending#1" {
		t.Fatalf("the item must carry the state key: %+v %v", pg, err)
	}
	// The row is started again (an edit): the old key is refused and nothing is decided.
	moved := rec("Pending", 2)
	f.bf.mu.Lock()
	f.bf.put(&moved)
	f.bf.mu.Unlock()
	_, err = f.bs.DecideAllocation(ctx, owner, "A0000000099", domain.BudgetApprovalDecide{Decision: "approved", StateKey: "Pending#1"})
	var c *apierror.ConflictError
	if !errors.As(err, &c) || c.Msg != "This allocation changed. Review it again." || len(f.bf.alDecided) != 0 {
		t.Fatalf("stale key: err = %v decided = %d", err, len(f.bf.alDecided))
	}
	// The current key, and no key at all, are decided.
	if _, err = f.bs.DecideAllocation(ctx, owner, "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved", StateKey: "Pending#2"}); err != nil || len(f.bf.alDecided) != 1 ||
		f.bf.alDecided[0].StateKey != "Pending#2" {
		t.Fatalf("current key: err = %v", err)
	}
}

// The cached years are never sorted in place: concurrent callers of knownCode would race on it (run with -race).
func TestKnownCode_DoesNotSortTheSharedYears(t *testing.T) {
	f := newFlow(true, false)
	f.bf.years = append(f.bf.years, engagemententity.BudgetYear{Year: 2028, StartDate: "2028-01-01", EndDate: "2028-12-31", IsActive: true},
		engagemententity.BudgetYear{Year: 2026, StartDate: "2026-01-01", EndDate: "2026-12-31", IsActive: true})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = f.bs.knownCode(context.Background(), "SALES_EU")
		}()
	}
	wg.Wait()
}

// A type editor who is not a budget admin is refused (403) before being asked for a line they cannot set.
func TestSettings_ACreatorWithoutBudgetAdminIsForbiddenBeforeTheLineIsRequired(t *testing.T) {
	f := newFlow(true, false)
	svc := &settingsService{entity: &settingsFake{}, refs: noRefs{}, typeLines: f.bs}
	p := domain.Perms{Email: "e@wso2.com", Alloc: domain.NewPrivilegeSet([]int{25})}
	_, err := svc.CreateAllocationType(context.Background(), p, domain.SettingsAllocationTypeInput{EngagementTypeID: 1, AllocationTypeName: "X"})
	if !isForbidden(err) {
		t.Fatalf("err = %v, want forbidden", err)
	}
}

// The "needs a budget line" email goes to BUDGET_LINE_RECIPIENTS when set, else to the Travel Team, else to nobody.
func TestLineRecipients_DefaultToTheTravelTeam(t *testing.T) {
	for _, c := range []struct {
		set    []string
		travel string
		want   []string
	}{
		{[]string{"a@example.com"}, "travel@example.com", []string{"a@example.com"}},
		{nil, "travel@example.com", []string{"travel@example.com"}},
		{nil, "", nil},
	} {
		s := &BudgetService{opts: BudgetOptions{LineRecipients: c.set, TravelGroup: c.travel}}
		if got := s.lineRecipients(); !slices.Equal(got, c.want) {
			t.Errorf("set %v travel %q: got %v, want %v", c.set, c.travel, got, c.want)
		}
	}
}
