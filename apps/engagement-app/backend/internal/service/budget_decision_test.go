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
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

// isUnavailable: the retryable "figures not ready" (the shared PreparingError: 503, reason preparing).
func isUnavailable(err error) bool { return errors.As(err, new(*apierror.PreparingError)) }

// spentOn puts processed cost on line 2 (SALES_APAC, budget 5000) so that left = 5000 - amount.
func spentOn(f *budgetFake, amount float64, cur string) {
	two := 2
	f.ledger = engagemententity.BudgetLedger{ExpenseAvailable: true,
		Trips: []engagemententity.BudgetLedgerTrip{ltrip("T1", &two, "Completed", "Germany", "2027-02-10")},
		Costs: []engagemententity.BudgetLedgerCost{lcost("T1", cur, amount)}}
}

// --- 3: incomplete figures never pass as "under budget" ---

// Rates still being fetched, or a truncated ledger: the decision answers a retryable 503 and
// nothing changes. A rejection does not depend on the figures at all.
func TestDecision_IncompleteFiguresAnswerARetryable503AndChangeNothing(t *testing.T) {
	for name, set := range map[string]func(f *flow){
		"rates pending": func(f *flow) {
			spentOn(f.bf, 100, "LKR")
			f.bs.rates = newDashboardRates(&budgetRates{fail: true}, func() time.Time { return budgetNow })
		},
		"ledger truncated": func(f *flow) { spentOn(f.bf, 100, "USD"); f.bf.ledger.Truncated = true },
	} {
		f := newFlow(true, true)
		set(f)
		f.bf.addAlloc(rec("Pending", 2))
		_, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
			domain.BudgetApprovalDecide{Decision: "approved"})
		if !isUnavailable(err) || len(f.bf.alDecided) != 0 || f.bf.allocs["A0000000099"].Status != "Pending" {
			t.Errorf("%s: err = %v decided = %v", name, err, f.bf.alDecided)
		}
		// A rejection never depends on the figures.
		v, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
			domain.BudgetApprovalDecide{Decision: "rejected"})
		if err != nil || v.State != "Rejected" || f.bf.alDecided[0].Breakdown != nil {
			t.Errorf("%s: rejection = %+v %v", name, v, err)
		}
	}
}

// Costs in a currency with no rate at all cannot improve: the line is treated as over
// budget (leadership is required) and the breakdown says why.
func TestDecision_ACurrencyWithNoRateMeansOverBudgetAndSaysSo(t *testing.T) {
	f := newFlow(true, true)
	f.bf.leaders = []string{"lead1@wso2.com"}
	spentOn(f.bf, 10, "XYZ") // plenty left in USD terms, but this cost cannot be converted
	f.bs.rates = newDashboardRates(&budgetRates{rate: 0}, func() time.Time { return budgetNow })
	f.bf.addAlloc(rec("Pending", 2))
	v, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"})
	if err != nil || v.State != "PendingLeadership" {
		t.Fatalf("view = %+v %v", v, err)
	}
	bd := f.bf.alDecided[0].Breakdown
	if bd == nil || !bd.IncompleteFigures || !bd.OverBudget || bd.Note == nil || !strings.Contains(*bd.Note,
		"could not be converted") {
		t.Errorf("breakdown = %+v", bd)
	}
}

// --- 4: only the tables-missing marker means "not installed" ---

func TestDecision_OnlyTheTablesMissingMarkerMeansNotInstalled(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"transient outage": {&apierror.UpstreamError{Service: "e", StatusCode: 503, Msg: "database unavailable"}, false},
		"server error":     {&apierror.UpstreamError{Service: "e", StatusCode: 500, Msg: "boom"}, false},
		"tables not created": {&apierror.UpstreamError{Service: "e", StatusCode: 503, Reason: budgetTablesMissingReason},
			true},
		"not an upstream": {errors.New("x"), false},
	} {
		if got := budgetUnavailable(c.err); got != c.want {
			t.Errorf("%s: budgetUnavailable = %v, want %v", name, got, c.want)
		}
	}
	// The sweep says once, at warn level, that the tables are not installed, and never again.
	f := newFlow(true, true)
	f.bf.failReconcile, f.bf.reconcileErr = 3, &apierror.UpstreamError{Service: "e", StatusCode: 503,
		Reason: budgetTablesMissingReason}
	for i := 0; i < 3; i++ {
		f.bs.Sweep(context.Background())
	}
	if f.bf.reconciles != 3 {
		t.Errorf("reconciles = %d", f.bf.reconciles)
	}
}

// --- 5: a decision on an allocation that changed is refused AND the row is started again ---

func TestDecision_ChangedAllocationIsRefusedAndTheOwnersAreAskedAgain(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	f.bf.staleOnDecide = true
	_, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"})
	f.bs.wait()
	if !isConflict(err) {
		t.Fatalf("err = %v, want a conflict", err)
	}
	if got := f.bf.allocs["A0000000099"]; got.Status != "Pending" {
		t.Errorf("record = %+v", got)
	}
	if len(f.budget.sent) != 1 || f.budget.sent[0].NotificationType != "travelBudgetApprovalNeeded" {
		t.Errorf("the owners must be asked once more: %+v", f.budget.sent)
	}
}

// --- 6: a failed or missed continuation is retried by the sweep, once, safely ---

func TestDecision_AFailedContinuationIsRetriedBySweepAndIsIdempotent(t *testing.T) {
	f := newFlow(true, true)
	f.bf.rules = nil
	r := rec("NoLine", 0)
	r.BudgetLineID = nil
	f.bf.addAlloc(r)
	ctx := context.Background()
	f.bf.failReconcile = 1
	if _, err := f.bs.SaveAllocationTypeRule(ctx, budgetAdminPerms(), 12,
		domain.BudgetRuleInput{RuleKind: "LINE", LineCode: sp("SALES_APAC")}); err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	if f.bf.allocs["A0000000099"].Status != "NoLine" || len(f.budget.sent) != 0 {
		t.Fatalf("the failed continuation must leave the record waiting: %+v", f.bf.allocs["A0000000099"])
	}
	f.bs.Sweep(ctx)
	f.bs.wait()
	if got := f.bf.allocs["A0000000099"]; got.Status != "Pending" || len(f.budget.sent) != 1 {
		t.Fatalf("sweep: record %+v mails %d", got, len(f.budget.sent))
	}
	// Another pod, or the next tick: nothing is NoLine any more.
	f.bs.Sweep(ctx)
	f.bs.wait()
	if len(f.budget.sent) != 1 {
		t.Errorf("a second sweep sent mail: %d", len(f.budget.sent))
	}
	// A type that still has no line is left alone.
	f2 := newFlow(true, true)
	f2.bf.rules = nil
	f2.bf.addAlloc(r)
	f2.bs.Sweep(ctx)
	f2.bs.wait()
	// Still NoLine. The state's own email (to the line recipients) was never sent, so the sweep sends it, once.
	if f2.bf.allocs["A0000000099"].Status != "NoLine" || len(f2.budget.sent) != 1 {
		t.Error("an allocation of a type with no line was continued, or its NoLine email was not sent once")
	}
}

// The process died after the allocation committed: no trip and no row. The sweep repairs it and the first
// email goes out exactly once (it follows Created, and a second pass finds the row).
func TestDecision_ACrashAfterTheCommitIsRepairedBySweepWithOneEmail(t *testing.T) {
	f := newFlow(true, true)
	f.bf.unensured = []ensureTarget{{ID: "A0000000099", Traveller: "jane@wso2.com", Engagement: "E07201",
		Start: "2027-02-01", TypeID: 12}}
	ctx := context.Background()
	f.bs.Sweep(ctx)
	f.bs.wait()
	f.bs.Sweep(ctx)
	f.bs.wait()
	if got := f.bf.allocs["A0000000099"]; got.Status != "Pending" || len(f.budget.sent) != 1 || f.budget.sent[0].NotificationType != "travelBudgetApprovalNeeded" {
		t.Errorf("record %+v mails %d", got, len(f.budget.sent))
	}
	// A line that needs no approval: the trip is created and the allocation email is sent, once.
	f = newFlow(true, false)
	f.bf.unensured = []ensureTarget{{ID: "A0000000099", Traveller: "jane@wso2.com", Engagement: "E07201",
		Start: "2027-02-01", TypeID: 12}}
	f.bs.Sweep(ctx)
	f.bs.wait()
	f.bs.Sweep(ctx)
	f.bs.wait()
	if got := f.bf.allocs["A0000000099"]; got.Status != "Approved" || got.JobNumber == nil || len(f.mail.sent) != 1 {
		t.Errorf("record %+v allocation mails %d", got, len(f.mail.sent))
	}
}

// --- 8: no separation of duties: whoever holds the privilege may decide ---

func TestDecision_NoSeparationOfDuties(t *testing.T) {
	ctx := context.Background()
	// The traveller who owns the line, and a traveller who is a super admin of both apps, decide their own trip.
	f := newFlow(true, true)
	f.bf.lines[1].HolderEmails = append(f.bf.lines[1].HolderEmails, "jane@wso2.com")
	f.bf.addAlloc(rec("Pending", 2))
	if _, err := f.bs.DecideAllocation(ctx, ownerPerms("jane@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); err != nil {
		t.Errorf("traveller who owns the line: %v", err)
	}
	f = newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	admin := budgetAdminPerms()
	admin.Email = "jane@wso2.com"
	if _, err := f.bs.DecideAllocation(ctx, admin, "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); err != nil {
		t.Errorf("traveller who is a super admin: %v", err)
	}
	// The same person approves as owner and then as leadership when they are on both lists.
	f = newFlow(true, true)
	f.bf.leaders = []string{"owner1@wso2.com"}
	r := rec("PendingLeadership", 2)
	r.OwnerDecidedBy = sp("owner1@wso2.com")
	f.bf.addAlloc(r)
	if _, err := f.bs.DecideAllocation(ctx, ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); err != nil {
		t.Errorf("the owner who approved decides leadership too: %v", err)
	}
	// Authorisation is otherwise unchanged: not an owner of THAT line and not leadership stays forbidden.
	f = newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	if _, err := f.bs.DecideAllocation(ctx, ownerPerms("stranger@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); !isForbidden(err) {
		t.Errorf("a stranger: %v", err)
	}
}

// --- 9: who may decide is read fresh, not from this pod's cache ---

func TestDecision_OwnersAndLeadershipAreReadFreshForEveryDecision(t *testing.T) {
	f := newFlow(true, true)
	f.bs = newBudgetSvc(f.bf, nil, f.budget, time.Hour) // a long cache
	f.bf.leaders = []string{"lead1@wso2.com"}
	ctx := context.Background()
	if _, err := f.bs.allLines(ctx); err != nil || !f.bs.isLeader(ctx, "lead1@wso2.com") { // fills the cache
		t.Fatal("setup")
	}
	// Another pod removes the owner and the leadership approver.
	f.bf.lines[1].HolderEmails = []string{"owner2@wso2.com"}
	f.bf.leaders = nil
	f.bf.addAlloc(rec("Pending", 2))
	if _, err := f.bs.DecideAllocation(ctx, ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); !isForbidden(err) {
		t.Errorf("a removed owner decided from a stale cache: %v", err)
	}
	f.bf.addAlloc(rec("PendingLeadership", 2))
	if _, err := f.bs.DecideAllocation(ctx, ownerPerms("lead1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); !isForbidden(err) {
		t.Errorf("a removed leadership approver decided from a stale cache: %v", err)
	}
}

// --- 10: approval required with no owner is still approval ---

func TestDecision_ALineThatRequiresApprovalWithNoOwnerStillWaitsForApproval(t *testing.T) {
	f := newFlow(true, false)
	f.bf.lines[1].ApprovalRequired = true // no owners
	out := f.create(t)
	b := out.Budget.Value
	if out.TravelRequest != nil || b == nil || b.State != "PendingApproval" {
		t.Fatalf("out = %+v budget = %+v", out, b)
	}
	// Nobody to ask: BUDGET_LINE_RECIPIENTS is told, and super admins of both apps can decide.
	if len(f.budget.sent) != 1 || joined(f.budget.sent[0].To) != "owner@example.com" {
		t.Errorf("mails = %+v", f.budget.sent)
	}
	f.bf.addAlloc(rec("Pending", 2))
	if _, err := f.bs.DecideAllocation(context.Background(), ownerPerms("stranger@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); !isForbidden(err) {
		t.Errorf("a stranger: %v", err)
	}
	if v, err := f.bs.DecideAllocation(context.Background(), budgetAdminPerms(), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); err != nil || v.State != "Approved" {
		t.Errorf("super admin: %+v %v", v, err)
	}
}

// --- 11: real paging with the entity's total ---

func TestDecision_ApprovalsPageWithTheRealTotal(t *testing.T) {
	f := newFlow(true, true)
	for i := 0; i < 450; i++ {
		r := rec("Pending", 2)
		r.AllocationID = fmt.Sprintf("A%04d", i)
		r.StartDate = fmt.Sprintf("2027-03-%02d", 1+i%28)
		f.bf.addAlloc(r)
	}
	ctx := context.Background()
	pg, err := f.bs.Approvals(ctx, budgetAdminPerms(), false, "", 50, 300)
	if err != nil || pg.Total != 450 || len(pg.Items) != 50 {
		t.Fatalf("admin page: total %d items %d err %v", pg.Total, len(pg.Items), err)
	}
	// An owner who is also a leadership approver: two sources merged, totals add up.
	f.bf.leaders = []string{"owner1@wso2.com"}
	for i := 0; i < 30; i++ {
		r := rec("PendingLeadership", 2)
		r.AllocationID = fmt.Sprintf("L%04d", i)
		f.bf.addAlloc(r)
	}
	pg, err = f.bs.Approvals(ctx, ownerPerms("owner1@wso2.com"), false, "", 50, 400)
	if err != nil || pg.Total != 480 || len(pg.Items) != 50 {
		t.Fatalf("merged page: total %d items %d err %v", pg.Total, len(pg.Items), err)
	}
}

// --- 12 (nits) ---

func TestDecision_OwnedSummaryKeepsUpcomingAndAwaiting(t *testing.T) {
	v := &domain.BudgetSummary{Lines: []domain.BudgetSummaryLine{
		{LineID: 1, HolderEmails: []string{"O@wso2.com"}, BudgetUSD: 100, SpentUSD: 10, UpcomingUSD: 20,
			AwaitingApprovalUSD: 30, AwaitingApprovalCount: 2},
		{LineID: 2, HolderEmails: []string{"x@wso2.com"}, BudgetUSD: 500, UpcomingUSD: 99, AwaitingApprovalUSD: 9,
			AwaitingApprovalCount: 1}}}
	got, ok := ownedSummary(v, "o@wso2.com")
	if !ok || got.Totals.UpcomingUSD != 20 || got.Totals.AwaitingApprovalUSD != 30 || got.Totals.AwaitingApprovalCount != 2 || got.Totals.LeftUSD != 70 {
		t.Errorf("totals = %+v", got.Totals)
	}
}

// Emails: addresses differing only in case are one address.
func TestDecision_NoDuplicateAddressesInEmails(t *testing.T) {
	f := newFlow(true, true)
	f.bf.lines[1].HolderEmails = []string{"Owner1@wso2.com"}
	f.bf.addAlloc(func() engagemententity.AllocationBudget {
		r := rec("Pending", 2)
		r.AddedBy = "OWNER1@wso2.com"
		return r
	}())
	if _, err := f.bs.DecideAllocation(context.Background(), ownerPerms("Owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "rejected"}); err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	for _, a := range f.budget.sent[0].CC {
		if strings.EqualFold(a, "owner1@wso2.com") {
			t.Errorf("an owner is also in CC: %v", f.budget.sent[0].CC)
		}
	}
}

// The rate date of a trip created after approval is the allocation's, in the entity (see the repository tests);
// here the backend's part: the line change after a rejection names the super admin, never the allocator.
func TestDecision_LineChangedAfterRejectionTextNamesASuperAdmin(t *testing.T) {
	f := newFlow(true, true)
	f.bf.lines[0].HolderEmails, f.bf.lines[0].ApprovalRequired = []string{"eu-owner@wso2.com"}, true
	r := rec("Rejected", 2)
	r.Reason = sp("No")
	f.bf.addAlloc(r)
	if _, err := f.bs.ChangeAllocationLine(context.Background(), budgetAdminPerms(), "A0000000099", 1); err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	if d := f.budget.sent[0].Content["description"]; !strings.Contains(d, "The budget line was changed to") || strings.Contains(d,
		"allocator chose") {
		t.Errorf("description = %q", d)
	}
}

// The preview's needsSpecialApproval is the rule of the decision: it agrees with what an owner's approval does with
// left above zero, at exactly zero and below zero, and is false when the line needs no owner approval.
func TestPreview_NeedsSpecialApprovalAgreesWithTheDecision(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		spent float64 // on line 2, budget 5000
		want  bool
	}{{"left above zero", 4000, false}, {"left exactly zero", 5000, true}, {"left below zero", 6000, true}} {
		f := newFlow(true, true)
		f.bf.leaders = []string{"lead1@wso2.com"}
		f.bf.engagement = allocTestEngagement(2)
		spentOn(f.bf, c.spent, "USD")
		pv, err := f.bs.Preview(ctx, BudgetPreviewQuery{EngagementID: f.bf.engagement.ID, TravellerEmail: "jane@wso2.com",
			StartDate: "2027-02-01", EndDate: "2027-02-05", Country: "Germany"})
		if err != nil || pv.Line == nil || !pv.ApprovalRequired {
			t.Fatalf("%s: preview %+v %v", c.name, pv, err)
		}
		f.bf.addAlloc(rec("Pending", 2))
		v, err := f.bs.DecideAllocation(ctx, ownerPerms("owner1@wso2.com"), "A0000000099", domain.BudgetApprovalDecide{Decision: "approved"})
		if err != nil {
			t.Fatalf("%s: decision %v", c.name, err)
		}
		decided := v.State == domain.BudgetStatePendingLeadership
		if pv.NeedsSpecialApproval != c.want || decided != c.want {
			t.Errorf("%s: preview says %v, the decision needed special approval = %v, want %v", c.name, pv.NeedsSpecialApproval, decided, c.want)
		}
	}
	// A line that needs no owner approval never needs the special approval, whatever is left.
	f := newFlow(true, false)
	f.bf.engagement = allocTestEngagement(2)
	spentOn(f.bf, 6000, "USD")
	if pv, err := f.bs.Preview(ctx, BudgetPreviewQuery{EngagementID: f.bf.engagement.ID, TravellerEmail: "jane@wso2.com",
		StartDate: "2027-02-01", EndDate: "2027-02-05", Country: "Germany"}); err != nil || pv.ApprovalRequired || pv.NeedsSpecialApproval {
		t.Errorf("no owner approval: %+v %v", pv, err)
	}
}
