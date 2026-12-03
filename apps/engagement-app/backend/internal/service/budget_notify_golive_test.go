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
	"strings"
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/config"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

func (f *settingsFake) AllocationTypes(context.Context,
	engagemententity.AllocationTypeFilter) ([]engagemententity.AllocationType, error) {
	return append([]engagemententity.AllocationType(nil), f.types...), nil // a copy, as a decoded response is
}

// settle hands a record to the allocation flow's budget step as the entity's answer.
func settle(f *flow, id string) *domain.AllocationBudgetView {
	r, _ := f.bf.AllocationBudget(context.Background(), id)
	return f.bs.Settle(context.Background(), allocPerms(16),
		TripResult{Budget: &engagemententity.AllocationBudgetDecision{Record: r, Created: true}})
}

// --- durable emails: one per (allocation, state) ---

// Two pods see the same state (a retry, the sweep): the entity's claim lets one send it.
func TestNotify_OncePerStateAcrossPods(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 1))
	pod2 := newBudgetSvc(f.bf, nil, f.budget, 0)
	r, _ := f.bf.AllocationBudget(context.Background(), "A0000000099")
	for _, bs := range []*BudgetService{f.bs, pod2, f.bs} {
		bs.Settle(context.Background(), allocPerms(16),
			TripResult{Budget: &engagemententity.AllocationBudgetDecision{Record: r}})
	}
	f.bs.wait()
	pod2.wait()
	if len(f.budget.sent) != 1 {
		t.Fatalf("owners asked %d times, want once", len(f.budget.sent))
	}
}

// A request that timed out, or a process that died between the commit and the send, left a state nobody
// emailed: the sweep sends it once, and a second sweep sends nothing.
func TestNotify_TheSweepSendsWhatNobodySent(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 1))
	f.bs.Sweep(context.Background())
	f.bs.wait()
	f.bs.Sweep(context.Background())
	f.bs.wait()
	if len(f.budget.sent) != 1 {
		t.Fatalf("mails = %d, want exactly 1", len(f.budget.sent))
	}
}

// An approval email is not sent without its figures: while they cannot be read the send fails and is released,
// and the sweep sends it, complete, once they can.
func TestNotify_AnEmailWaitsForItsFigures(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 1))
	f.bf.ledgerErr = errors.New("ledger down")
	f.bs.Sweep(context.Background())
	f.bs.wait()
	if len(f.budget.sent) != 0 {
		t.Fatalf("mails = %d while the figures cannot be read, want 0", len(f.budget.sent))
	}
	f.bf.ledgerErr = nil
	f.bs.dropCache()
	f.bs.Sweep(context.Background())
	f.bs.wait()
	if len(f.budget.sent) != 1 {
		t.Fatalf("mails = %d after the figures came back, want 1", len(f.budget.sent))
	}
}

// The same when the lines cannot be read to find the email's line: no email without figures, retried later.
func TestNotify_AnEmailWaitsForItsLine(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 1))
	f.bf.failLines = errors.New("lines down")
	f.bs.Sweep(context.Background())
	f.bs.wait()
	if len(f.budget.sent) != 0 {
		t.Fatalf("mails = %d while the lines cannot be read, want 0", len(f.budget.sent))
	}
	f.bf.failLines = nil
	f.bs.dropCache()
	f.bs.Sweep(context.Background())
	f.bs.wait()
	if len(f.budget.sent) != 1 || f.budget.sent[0].Content["details_html"] == "" ||
		!strings.Contains(f.budget.sent[0].Content["details_html"], "Spent So Far") {
		t.Fatalf("mails = %+v after the lines came back, want one with figures", f.budget.sent)
	}
}

// A failed send gives the claim back: the sweep sends it, and only then is the state done.
func TestNotify_AFailedSendIsReleasedAndRetried(t *testing.T) {
	f := newFlow(true, true)
	f.budget.fail = 1
	f.bf.addAlloc(rec("Pending", 1))
	settle(f, "A0000000099")
	f.bs.wait()
	if len(f.budget.sent) != 0 {
		t.Fatal("the first send was meant to fail")
	}
	f.bs.Sweep(context.Background())
	f.bs.wait()
	f.bs.Sweep(context.Background())
	f.bs.wait()
	if len(f.budget.sent) != 1 {
		t.Fatalf("mails = %d, want the retry once", len(f.budget.sent))
	}
}

// A decision refused because the allocation changed leaves the row decided afresh: the owners are asked
// again, once, for that new state.
func TestNotify_ARefusedDecisionAsksTheOwnersOnce(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	f.bf.staleOnDecide = true
	_, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "Approved"})
	if !isConflict(err) {
		t.Fatalf("err = %v, want the conflict", err)
	}
	f.bs.wait()
	f.bs.Sweep(context.Background())
	f.bs.wait()
	if len(f.budget.sent) != 1 {
		t.Fatalf("mails = %d, want the owners asked once", len(f.budget.sent))
	}
}

// --- Preparing: saved, the budget step not finished, nothing is sent ---

func TestPreparing_NoEmailsAndTheConfirmationIsHeld(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Preparing", 1))
	v := settle(f, "A0000000099")
	f.bs.wait()
	if v == nil || v.State != domain.BudgetStatePreparing || len(f.budget.sent) != 0 || len(f.mail.sent) != 0 {
		t.Fatalf("view = %+v mails %d/%d", v, len(f.budget.sent), len(f.mail.sent))
	}
	if !f.alloc.(*allocationService).budgetHeld(context.Background(),
		&engagemententity.AllocationBudgetDecision{Record: rec("Preparing", 1)}) {
		t.Error("the allocation flow must hold the confirmation while the budget step is preparing")
	}
}

// --- the expense app's processed costs ---

func TestFigures_WithoutTheExpenseAppTheDecisionIsNotReady(t *testing.T) {
	f := newFlow(true, true)
	sum := &domain.BudgetSummary{Lines: []domain.BudgetSummaryLine{{LineID: 2, BudgetUSD: 100, LeftUSD: 100}}}
	if _, err := f.bs.breakdownFrom(context.Background(), sum, 2027, 2, nil); !isUnavailable(err) {
		t.Errorf("strict by default: err = %v", err)
	}
	sum.ExpenseAvailable = true
	if _, err := f.bs.breakdownFrom(context.Background(), sum, 2027, 2, nil); err != nil {
		t.Errorf("expense app readable: %v", err)
	}
}

func TestFigures_AnApprovalIsRefusedAndNothingChangesWhileTheExpenseAppIsDown(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	f.bf.expenseDown = true
	_, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "Approved"})
	if !isUnavailable(err) || f.bf.allocs["A0000000099"].Status != "Pending" || len(f.bf.alDecided) != 0 {
		t.Fatalf("err = %v record = %+v", err, f.bf.allocs["A0000000099"])
	}
}

// --- the flag of the entity versus this backend's ---

func TestEntityState_AMismatchIsSeenAndTheScreensSayNotActive(t *testing.T) {
	f := newFlow(true, true)
	ctx := context.Background()
	f.bf.notApplying = true
	f.bs.Sweep(ctx)
	if f.bf.reconciles != 0 || !f.bs.EntityNotApplying() {
		t.Fatalf("reconciles = %d, notApplying = %v: a sweep must not run against an entity that is not applying",
			f.bf.reconciles, f.bs.EntityNotApplying())
	}
	pv, err := f.bs.Preview(ctx,
		BudgetPreviewQuery{EngagementID: "E07201", StartDate: "2027-02-01",
			EndDate: "2027-02-05"})
	if err != nil || !pv.NotActive {
		t.Errorf("preview = %+v err = %v", pv, err)
	}
	if page, err := f.bs.Approvals(ctx, budgetAdminPerms(), false, "", 10, 0); err != nil || !page.NotActive {
		t.Errorf("approvals = %+v err = %v", page, err)
	}
	f.bf.notApplying = false
	f.bs.Sweep(ctx)
	if f.bs.EntityNotApplying() || f.bf.reconciles != 1 {
		t.Errorf("after the entity applies budgets: notApplying = %v reconciles = %d", f.bs.EntityNotApplying(),
			f.bf.reconciles)
	}
}

// --- allocation types: a budget admin without Allocations 25 changes the line and nothing else ---

func TestSettings_ABudgetAdminWithout25OnlyChangesTheLine(t *testing.T) {
	f := newFlow(true, false)
	ctx := context.Background()
	cur := engagemententity.AllocationType{ID: 12, AllocationTypeName: "Consulting", EngagementTypeID: 1}
	ent := &settingsFake{types: []engagemententity.AllocationType{cur}}
	svc := &settingsService{entity: ent, refs: noRefs{}, typeLines: f.bs}
	admin := budgetAdminPerms()
	admin.Alloc = domain.NewPrivilegeSet([]int{23}) // no 25
	in := domain.SettingsAllocationTypeInput{EngagementTypeID: 1, AllocationTypeName: "Consulting",
		BudgetLineCode: sp("SALES_EU")}
	if _, err := svc.UpdateAllocationType(ctx, admin, 12, in); err != nil {
		t.Errorf("a line change: %v", err)
	}
	in.AllocationTypeName = "Renamed"
	if _, err := svc.UpdateAllocationType(ctx, admin, 12, in); !isForbidden(err) {
		t.Errorf("another field changed: err = %v", err)
	}
	if _, err := svc.CreateAllocationType(ctx, admin, in); !isForbidden(err) {
		t.Errorf("create without 25: err = %v", err)
	}
	notAdmin := domain.Perms{Email: "x@wso2.com", Alloc: domain.NewPrivilegeSet([]int{23}),
		Travel: domain.NewPrivilegeSet(nil)}
	in.AllocationTypeName = "Consulting"
	if _, err := svc.UpdateAllocationType(ctx, notAdmin, 12, in); !isForbidden(err) {
		t.Errorf("not a budget admin: err = %v", err)
	}
}

// Before go-live a webapp with no line field keeps working: anyone with Allocations 25, a super admin of both apps
// included, creates a type and edits a type that has no line without sending one. From go-live a super admin of
// both apps must set the line, and a line that is sent before go-live is still checked and saved.
func TestSettings_TheLineIsRequiredOnlyFromGoLive(t *testing.T) {
	ctx := context.Background()
	in := domain.SettingsAllocationTypeInput{EngagementTypeID: 1, AllocationTypeName: "Consulting"}
	with25 := domain.Perms{Email: "a@wso2.com", Alloc: domain.NewPrivilegeSet([]int{25}),
		Travel: domain.NewPrivilegeSet(nil)}
	for _, c := range []struct {
		name    string
		goLive  string
		blocked bool
	}{{"before go-live", "2099-01-01T00:00:00Z", false}, {"after go-live", "2026-01-01T00:00:00Z", true}} {
		f := newFlow(true, false)
		f.bf.goLive = c.goLive
		if _, ok, _ := f.bs.entityState(ctx, true); !ok { // the state a running backend has read
			t.Fatalf("%s: the entity's state was not read", c.name)
		}
		// Type 77 has no budget line.
		ent := &settingsFake{types: []engagemententity.AllocationType{{ID: 77, AllocationTypeName: "Consulting",
			EngagementTypeID: 1}}}
		svc := &settingsService{entity: ent, refs: noRefs{}, typeLines: f.bs}
		if _, err := svc.UpdateAllocationType(ctx, budgetAdminPerms(), 77, in); (err != nil) != c.blocked {
			t.Errorf("%s: super admin edits a type with no line: err = %v, blocked want %v", c.name, err, c.blocked)
		}
		if _, err := svc.CreateAllocationType(ctx, budgetAdminPerms(), in); (err != nil) != c.blocked {
			t.Errorf("%s: super admin creates a type with no line: err = %v, blocked want %v", c.name, err, c.blocked)
		}
		if _, err := svc.CreateAllocationType(ctx, with25, in); (err != nil) != c.blocked {
			t.Errorf("%s: Allocations 25 creates a type with no line: err = %v, blocked want %v", c.name, err, c.blocked)
		}
		if _, err := svc.UpdateAllocationType(ctx, with25, 77, in); err != nil {
			t.Errorf("%s: Allocations 25 edits a type: %v", c.name, err)
		}
		withLine := in
		withLine.BudgetLineCode = sp("NOT_A_LINE")
		if _, err := svc.CreateAllocationType(ctx, budgetAdminPerms(), withLine); err == nil {
			t.Errorf("%s: an unknown line was accepted", c.name)
		}
	}
}

// Before go-live a line that is sent is still saved, by a super admin of both apps only: on a create and on an edit.
func TestSettings_ALineSentBeforeGoLiveIsSavedByASuperAdminOnly(t *testing.T) {
	ctx := context.Background()
	with25 := domain.Perms{Email: "a@wso2.com", Alloc: domain.NewPrivilegeSet([]int{25}),
		Travel: domain.NewPrivilegeSet(nil)}
	in := domain.SettingsAllocationTypeInput{EngagementTypeID: 1, AllocationTypeName: "Consulting",
		BudgetLineCode: sp("SALES_APAC")}
	for _, op := range []string{"create", "edit"} {
		f := newFlow(true, false)
		f.bf.goLive = "2099-01-01T00:00:00Z"
		if _, ok, _ := f.bs.entityState(ctx, true); !ok {
			t.Fatalf("%s: the entity's state was not read", op)
		}
		// Type 77 has no budget line; the fake creates every type as 77.
		f.bf.types = append(f.bf.types, engagemententity.AllocationType{ID: 77, AllocationTypeName: "Consulting",
			EngagementTypeID: 1})
		ent := &settingsFake{types: []engagemententity.AllocationType{{ID: 77, AllocationTypeName: "Consulting",
			EngagementTypeID: 1}}}
		svc := &settingsService{entity: ent, refs: noRefs{}, typeLines: f.bs}
		save := func(p domain.Perms) error {
			if op == "create" {
				_, err := svc.CreateAllocationType(ctx, p, in)
				return err
			}
			_, err := svc.UpdateAllocationType(ctx, p, 77, in)
			return err
		}
		if err := save(with25); !isForbidden(err) {
			t.Errorf("%s by Allocations 25 with a line: err = %v, want forbidden", op, err)
		}
		if err := save(budgetAdminPerms()); err != nil {
			t.Errorf("%s by a super admin with a line: %v", op, err)
		}
		if got := f.bs.TypeLineCode(ctx, 77); got != "SALES_APAC" {
			t.Errorf("%s: the type's line is %q, want SALES_APAC", op, got)
		}
	}
}

// GET of the allocation types: Allocations 25, or a budget admin while the budgets are on. A super admin of
// one app alone never reads the list, and with the budgets off only Allocations 25 does.
func TestSettings_ReadingTheTypesNeedsTheRightCaller(t *testing.T) {
	ctx := context.Background()
	f := newFlow(true, false)
	ent := &settingsFake{types: []engagemententity.AllocationType{{ID: 12, AllocationTypeName: "Consulting",
		EngagementTypeID: 1, Status: "Active"}}}
	on := &settingsService{entity: ent, refs: noRefs{}, typeLines: f.bs}
	off := &settingsService{entity: ent, refs: noRefs{}}
	with25 := domain.Perms{Email: "a@wso2.com", Alloc: domain.NewPrivilegeSet([]int{25}),
		Travel: domain.NewPrivilegeSet(nil)}
	admin := budgetAdminPerms()
	admin.Alloc = domain.NewPrivilegeSet([]int{23})
	only23 := domain.Perms{Email: "b@wso2.com", Alloc: domain.NewPrivilegeSet([]int{23}),
		AllocRoles: []string{domain.AllocationsSuperAdminGroup}, Travel: domain.NewPrivilegeSet(nil)}
	only29 := domain.Perms{Email: "c@wso2.com", Alloc: domain.NewPrivilegeSet(nil),
		Travel: domain.NewPrivilegeSet([]int{29}), TravelRoles: []string{domain.TravelSuperAdminGroup}}
	for _, c := range []struct {
		name      string
		p         domain.Perms
		onAllowed bool
		offAllow  bool
	}{{"25", with25, true, true}, {"budget admin without 25", admin, true, false}, {"23 only", only23, false,
		false}, {"29 only", only29, false, false}} {
		for name, svc := range map[string]*settingsService{"budgets on": on, "budgets off": off} {
			want := c.offAllow
			if name == "budgets on" {
				want = c.onAllowed
			}
			_, err := svc.AllocationTypes(ctx, c.p, 0, "")
			if (err == nil) != want {
				t.Errorf("%s, %s: err = %v, allowed want %v", c.name, name, err, want)
			}
		}
	}
}

func approvedRec() engagemententity.AllocationBudget {
	r := rec("Approved", 2)
	job, by := "TRV-2027-02-0001", "owner1@wso2.com"
	r.JobNumber, r.OwnerDecidedBy = &job, &by
	return r
}

// The two mails of an Approved state have a marker each: the confirmation failing never makes the decision mail
// go out again, and the confirmation is retried until it works.
func TestNotify_TheTwoMailsOfApprovedAreTrackedApart(t *testing.T) {
	f := newFlow(true, true)
	calls, failFor := 0, 2
	f.bs.SetTripCreatedHook(func(context.Context, string) error {
		calls++
		if calls <= failFor {
			return errors.New("not sent")
		}
		return nil
	})
	f.bf.addAlloc(approvedRec())
	for i := 0; i < 5; i++ {
		f.bs.Sweep(context.Background())
		f.bs.wait()
	}
	if len(f.budget.sent) != 2 || calls != 3 { // the decision mail once, with the traveller copy
		t.Fatalf("decision mails = %d (want 1 plus the traveller copy), confirmation attempts = %d (want 3: two failures, then done)",
			len(f.budget.sent), calls)
	}
}

// A confirmation that keeps failing is reported once at the bound (counted in the sweep result) and is still
// tried on later sweeps: an email is never dropped, and the entity queues the failing row behind the others.
func TestNotify_ARepeatedlyFailingEmailIsReportedOnceAndStillTried(t *testing.T) {
	f := newFlow(true, true)
	calls := 0
	f.bs.SetTripCreatedHook(func(context.Context, string) error { calls++; return errors.New("never") })
	f.bf.addAlloc(approvedRec())
	gaveUp := 0
	for i := 0; i < budgetNotifyMaxFailures+4; i++ {
		gaveUp += f.bs.Sweep(context.Background()).EmailsGivenUp
		f.bs.wait()
	}
	if calls != budgetNotifyMaxFailures+4 || gaveUp != 1 || len(f.budget.sent) != 2 {
		t.Fatalf("attempts = %d (want %d), reported = %d (want 1), decision mails = %d", calls, budgetNotifyMaxFailures+4,
			gaveUp, len(f.budget.sent))
	}
}

// A confirmation whose send failed is not marked done: the sweep sends it, exactly once.
func TestNotify_AFailedConfirmationIsRetried(t *testing.T) {
	f := newFlow(true, false)
	f.mail.fail = 1
	f.create(t)
	if len(f.mail.sent) != 0 {
		t.Fatalf("the first confirmation was meant to fail, %d sent", len(f.mail.sent))
	}
	for i := 0; i < 3; i++ {
		f.bs.Sweep(context.Background())
		f.bs.wait()
	}
	if len(f.mail.sent) != 1 {
		t.Fatalf("confirmations = %d, want exactly 1", len(f.mail.sent))
	}
}

// --- go-live by default: the clock before and after the instant ---

func svcAt(f *budgetFake, now time.Time) *BudgetService {
	snd := &allocFakeSender{}
	return NewBudgetService(f, nil, snd, NewRateCache(nil, func() time.Time { return now }),
		BudgetOptions{LineRecipients: []string{"owner@example.com"}, AppBaseURL: "https://one.example",
			Now: func() time.Time { return now }})
}

var (
	beforeGoLive = time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	afterGoLive  = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
)

// Before the instant the sweep does nothing at all (no reconcile, no emails) and says nothing; from the instant
// it runs.
func TestGoLive_TheSweepIsQuietBeforeTheInstantAndRunsAfter(t *testing.T) {
	ctx := context.Background()
	f := newBudgetFake()
	f.goLive = "2027-01-01T00:00:00Z"
	before := svcAt(f, beforeGoLive)
	r := before.Sweep(ctx)
	if f.reconciles != 0 || r.EmailsSent != 0 {
		t.Fatalf("before go-live: reconciles = %d, result = %+v", f.reconciles, r)
	}
	after := svcAt(f, afterGoLive)
	after.Sweep(ctx)
	if f.reconciles != 1 {
		t.Fatalf("after go-live: reconciles = %d, want 1", f.reconciles)
	}
}

// The screens carry the go-live instant and whether it is enforced; before it, with everything installed, the
// feature is active (notActive false) but not enforcing.
func TestGoLive_PreviewSummaryAndApprovalsCarryTheInstant(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		now  time.Time
		want bool
	}{{beforeGoLive, false}, {afterGoLive, true}} {
		f := newBudgetFake()
		f.goLive = "2027-01-01T00:00:00Z"
		bs := svcAt(f, c.now)
		sum, err := bs.Summary(ctx, budgetAdminPerms(), 2027)
		if err != nil || sum.EffectiveFrom == nil || *sum.EffectiveFrom != "2027-01-01T00:00:00Z" || sum.Enforcing != c.want {
			t.Errorf("%s summary: %+v %v", c.now, sum.BudgetGoLive, err)
		}
		pg, err := bs.Approvals(ctx, budgetAdminPerms(), false, "", 10, 0)
		if err != nil || pg.NotActive || pg.Enforcing != c.want || pg.EffectiveFrom == nil || len(pg.Items) != 0 {
			t.Errorf("%s approvals: %+v %v", c.now, pg, err)
		}
		pv, err := bs.Preview(ctx,
			BudgetPreviewQuery{EngagementID: "E07201", StartDate: "2027-02-01",
				EndDate: "2027-02-05"})
		if err != nil || pv.NotActive || pv.Enforcing != c.want || pv.EffectiveFrom == nil {
			t.Errorf("%s preview: notActive=%v enforcing=%v from=%v err=%v", c.now, pv.NotActive, pv.Enforcing,
				pv.EffectiveFrom, err)
		}
	}
}

// Tables not installed (a deployment ahead of the DDL): notActive, nothing swept, nothing enforced.
func TestGoLive_WithoutTablesNothingChanges(t *testing.T) {
	ctx := context.Background()
	f := newBudgetFake()
	f.noTables = true
	bs := svcAt(f, afterGoLive)
	bs.Sweep(ctx)
	pg, _ := bs.Approvals(ctx, budgetAdminPerms(), false, "", 10, 0)
	if f.reconciles != 0 || !pg.NotActive || pg.Enforcing {
		t.Fatalf("reconciles = %d, approvals = %+v", f.reconciles, pg)
	}
}

// --- readiness ---

func TestReadiness_ListsTheGapsAndIsForBudgetAdminsOnly(t *testing.T) {
	ctx := context.Background()
	f := newBudgetFake()
	f.goLive = "2027-01-01T00:00:00Z"
	f.types = []engagemententity.AllocationType{{ID: 12, AllocationTypeName: "Consulting", Status: "Active"},
		{ID: 13, AllocationTypeName: "Training", Status: "Active"}}
	f.rules = nil // no type maps to a line
	f.lines[0].ApprovalRequired, f.lines[0].HolderEmails = true, nil
	f.leaders = nil
	bs := svcAt(f, beforeGoLive)
	bs.opts.LineRecipients = nil
	if _, err := bs.Readiness(ctx, ownerPerms("owner1@wso2.com")); !isForbidden(err) {
		t.Fatalf("a non admin: %v", err)
	}
	r, err := bs.Readiness(ctx, budgetAdminPerms())
	if err != nil || !r.Installed || r.Ready {
		t.Fatalf("r = %+v err = %v", r, err)
	}
	failed := map[string]domain.BudgetReadinessCheck{}
	for _, c := range r.Checks {
		if !c.OK {
			failed[c.Code] = c
		}
	}
	if failed["types_without_line"].Count != 2 || failed["lines_without_owner"].Count != 1 || failed["leadership_empty"].Count != 1 || failed["line_recipients_empty"].Count != 1 {
		t.Fatalf("failed checks = %+v", failed)
	}
	// Everything in place: ready.
	f2 := newBudgetFake()
	f2.goLive = "2027-01-01T00:00:00Z"
	f2.types = []engagemententity.AllocationType{{ID: 12, AllocationTypeName: "Consulting", Status: "Active"}}
	f2.leaders = []string{"lead@wso2.com"}
	f2.lines[0].HolderEmails, f2.lines[1].HolderEmails = []string{"a@wso2.com"}, []string{"b@wso2.com"}
	if r, err = svcAt(f2, beforeGoLive).Readiness(ctx, budgetAdminPerms()); err != nil || !r.Ready {
		t.Fatalf("ready: %+v %v", r, err)
	}
	// The go-live year has no budget lines.
	f3 := newBudgetFake()
	f3.goLive = "2031-01-01T00:00:00Z"
	if r, _ = svcAt(f3, beforeGoLive).Readiness(ctx, budgetAdminPerms()); r.Ready || r.Checks[0].Code != "budget_year" || r.Checks[0].OK ||
		!strings.Contains(r.Checks[0].Message, "no budget lines exist for 2031. Add them.") {
		t.Fatalf("no lines for the year: %+v", r)
	}
	// Once go-live has passed the current year is checked, not the go-live year: lines exist for 2027 only, so
	// in 2028 the year check fails; before go-live it still reads the go-live year.
	f5 := newBudgetFake()
	f5.goLive = "2027-01-01T00:00:00Z"
	in2028 := time.Date(2028, 3, 1, 0, 0, 0, 0, time.UTC)
	if r, _ = svcAt(f5, in2028).Readiness(ctx, budgetAdminPerms()); r.Ready || r.Checks[0].Code != "budget_year" || r.Checks[0].OK ||
		!strings.Contains(r.Checks[0].Message, "no budget lines exist for 2028. Add them.") {
		t.Fatalf("after go-live the current year: %+v", r)
	}
	if r, _ = svcAt(f5, afterGoLive).Readiness(ctx, budgetAdminPerms()); !r.Checks[0].OK || !strings.Contains(r.Checks[0].Message, "for 2027.") {
		t.Fatalf("at go-live the go-live year: %+v", r.Checks[0])
	}
	// Not installed: no checks, Installed false.
	f4 := newBudgetFake()
	f4.failYears = &apierror.UpstreamError{Service: "e", StatusCode: 503, Reason: budgetTablesMissingReason}
	if r, err = svcAt(f4, beforeGoLive).Readiness(ctx, budgetAdminPerms()); err != nil || r.Installed || r.Ready {
		t.Fatalf("not installed: %+v %v", r, err)
	}
}

// The engagement page's allocations carry the same budget view as GET /allocations (one implementation), and the
// trip's budget approval: an allocation awaiting approval no longer reads as not raised.
func TestEngagementDetail_AllocationsCarryTheBudgetView(t *testing.T) {
	ctx := context.Background()
	bf := newBudgetFake()
	bs := newBudgetSvc(bf, nil, &allocFakeSender{}, 0)
	entity := engagementTestEntity()
	year, line := 2027, 2
	why := "over the limit"
	entity.roster["E1"] = []engagemententity.EngagementRosterAllocation{
		{ID: "A1", Email: "jane@wso2.com", StartDate: engagementP("2027-02-01"), EndDate: engagementP("2027-02-05"),
			ClearanceStatus:  engagementP("Confirmed"),
			IsTravelRequired: engagementP("Yes"), Budget: &engagemententity.AllocationBudgetRef{Status: "Pending",
				BudgetLineID: &line, BudgetYear: &year, AddedBy: "mgr@wso2.com"}},
		{ID: "A2", Email: "joe@wso2.com", StartDate: engagementP("2027-02-01"), EndDate: engagementP("2027-02-05"),
			ClearanceStatus:  engagementP("Confirmed"),
			IsTravelRequired: engagementP("Yes"), Budget: &engagemententity.AllocationBudgetRef{Status: "Rejected",
				BudgetLineID: &line, BudgetYear: &year, Reason: &why, AddedBy: "mgr@wso2.com"}},
		{ID: "A3", Email: "kim@wso2.com", StartDate: engagementP("2027-02-01"), EndDate: engagementP("2027-02-05"),
			ClearanceStatus:  engagementP("Confirmed"),
			IsTravelRequired: engagementP("Yes"), TravelRequests: []engagemententity.EngagementTravelRef{{JobNumber: "TRV-9",
				Status: engagementP("New")}}},
		{ID: "A4", Email: "lee@wso2.com", StartDate: engagementP("2027-02-01"), EndDate: engagementP("2027-02-05"),
			ClearanceStatus:  engagementP("Confirmed"),
			IsTravelRequired: engagementP("Yes"), Budget: &engagemententity.AllocationBudgetRef{Status: "Preparing",
				AddedBy: "mgr@wso2.com"}},
	}
	refs := NewReferenceService(entity, engagementFakeSales{}, engagementFakeHR{})
	svc := NewEngagementService(entity, refs, engagementFakeSales{}, engagementFakeHR{}, &engagementFakeMail{},
		config.EmailConfig{AppBaseURL: "https://one.wso2.com"},
		func() time.Time { return budgetNow }, WithEngagementBudgets(bs))
	d, err := svc.Get(ctx, engagementPerms("a@wso2.com", engagementAdmin, []int{2}), "E1")
	if err != nil || len(d.Allocations) != 4 {
		t.Fatalf("detail = %+v err = %v", d, err)
	}
	a := d.Allocations
	if a[0].Budget == nil || a[0].Budget.State != domain.BudgetStatePendingApproval || a[0].Budget.Year == nil || *a[0].Budget.Year != 2027 {
		t.Errorf("pending row: %+v", a[0].Budget)
	}
	if a[1].Budget == nil || a[1].Budget.State != domain.BudgetStateRejected || a[1].Budget.Reason != nil {
		t.Errorf("rejected row, a caller who may not see the reason: %+v", a[1].Budget)
	}
	if a[2].Budget != nil || a[2].TravelRequest == nil {
		t.Errorf("trip row: budget %+v travelRequest %+v", a[2].Budget, a[2].TravelRequest)
	}
	if a[3].Budget == nil || a[3].Budget.State != domain.BudgetStatePreparing {
		t.Errorf("preparing row: %+v", a[3].Budget)
	}
	// The same record gives the same view on the allocation list and on the engagement page.
	rb := bs.RowBudget(ctx, engagementPerms("a@wso2.com", engagementAdmin, []int{2}),
		engagemententity.AllocationRecord{Email: "jane@wso2.com", Budget: entity.roster["E1"][0].Budget})
	if rb == nil || rb.State != a[0].Budget.State || rb.Message != a[0].Budget.Message {
		t.Errorf("RowBudget differs from the engagement view: %+v vs %+v", rb, a[0].Budget)
	}
	// Budgets off: no budget fields on the page.
	off := engagementTestService(entity, &engagementFakeMail{})
	d, _ = off.Get(ctx, engagementPerms("a@wso2.com", engagementAdmin, []int{2}), "E1")
	for _, x := range d.Allocations {
		if x.Budget != nil {
			t.Errorf("budgets off but %+v", x)
		}
	}
}

// --- latency: the request answers when the outcome is known ---

// A decision does not wait for its notification (claim, figures, send, done): with the claim blocked the request
// still returns, and the entity calls it awaited are exactly: the record, the line's year (one read, shared with the
// figures), the leadership list (beside it), the ledger once, and the decision. Years, lines and owners stay warm.
func TestLatency_ADecisionDoesNotWaitForItsNotificationOrRereadWhatItHas(t *testing.T) {
	flowBudgetTTL = time.Hour // a running pod: reference data and typical costs are cached
	t.Cleanup(func() { flowBudgetTTL = 0 })
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	f.bf.claimGate = make(chan struct{})
	ctx := context.Background()
	if _, err := f.bs.allLines(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.bs.typical(ctx); err != nil {
		t.Fatal(err)
	}
	f.bf.calls = nil
	v, err := f.bs.DecideAllocation(ctx, ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"})
	if err != nil || v.State != "Approved" {
		t.Fatalf("v = %+v err = %v", v, err)
	}
	f.bf.mu.Lock()
	calls := map[string]int{}
	for k, n := range f.bf.calls {
		calls[k] = n
	}
	f.bf.mu.Unlock()
	if calls["BudgetLines"] != 1 || calls["LeadershipApprovers"] != 1 || calls["BudgetLedger"] != 1 || calls["BudgetYears"] != 0 {
		t.Errorf("entity calls awaited by the request = %+v", calls)
	}
	close(f.bf.claimGate) // the notification proceeds in the background
	f.bs.wait()
	if len(f.budget.sent) != 2 { // the decision mail and the traveller copy
		t.Errorf("notification mails = %d", len(f.budget.sent))
	}
}

// Creating an allocation: the budget view reads nothing when the reference data is warm, and the notification is
// not awaited.
func TestLatency_CreatingAnAllocationDoesNotWaitForItsNotification(t *testing.T) {
	flowBudgetTTL = time.Hour
	t.Cleanup(func() { flowBudgetTTL = 0 })
	f := newFlow(true, true)
	f.bf.claimGate = make(chan struct{})
	if _, err := f.bs.allLines(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.bf.calls = nil
	done := make(chan domain.AllocationCreated, 1)
	go func() {
		out, _ := f.alloc.Create(context.Background(), allocPerms(16), "E07201", domain.AllocationCreateRequest{
			ConsultantEmail: sp("jane@wso2.com"), StartDate: sp("2027-02-01"), EndDate: sp("2027-02-05"), TravelRequired: bp(true), ClearanceStatus: sp("Confirmed")})
		done <- out
	}()
	select {
	case out := <-done:
		if b, ok := out.Budget.Value, out.Budget.Set; !ok || b == nil || b.State != domain.BudgetStatePendingApproval {
			t.Errorf("budget = %+v", out.Budget)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request waited for the notification")
	}
	f.bf.mu.Lock()
	lines, years := f.bf.calls["BudgetLines"], f.bf.calls["BudgetYears"]
	f.bf.mu.Unlock()
	if lines != 0 || years != 0 {
		t.Errorf("the budget view re-read reference data: lines %d, years %d", lines, years)
	}
	close(f.bf.claimGate)
	f.bs.wait()
}

// The held confirmation of an approved trip is addressed exactly like the upstream confirmation of a non-budget
// allocation (same function, same groups): To is the travel team when travel is required.
func TestConfirmation_RecipientsAreTheSameWithAndWithoutBudgets(t *testing.T) {
	off := newFlow(false, false)
	off.create(t)
	on := newFlow(true, false) // a line with no approval: the trip is created at once, the confirmation follows
	on.create(t)
	if len(off.mail.sent) != 1 || len(on.mail.sent) != 1 {
		t.Fatalf("confirmations: off %d, on %d", len(off.mail.sent), len(on.mail.sent))
	}
	a, b := off.mail.sent[0], on.mail.sent[0]
	if strings.Join(a.To, ",") != strings.Join(b.To, ",") || strings.Join(a.CC, ",") != strings.Join(b.CC,
		",") || len(a.To) == 0 {
		t.Errorf("recipients differ: off To=%v CC=%v, on To=%v CC=%v", a.To, a.CC, b.To, b.CC)
	}
}

// --- /user-info: the budgets object, learned from the backend alone ---

// Present with enforcing false before the go-live instant, true from it (the clock decides at each call, so
// it flips exactly at the instant); left out while the state is unknown, when the entity is not applying
// budgets, and when the tables are missing.
func TestUserInfoBudgets_FollowsTheEntityAndTheClock(t *testing.T) {
	ctx := context.Background()
	f := newBudgetFake()
	f.goLive = "2027-01-01T00:00:00Z"
	now := beforeGoLive
	bs := NewBudgetService(f, nil, &allocFakeSender{}, NewRateCache(nil, func() time.Time { return now }),
		BudgetOptions{DocsURL: "https://docs.example/budgets", Now: func() time.Time { return now }})
	if bs.UserInfoBudgets(ctx) != nil {
		t.Fatal("unknown state: the object must be left out")
	}
	bs.Sweep(ctx) // the first read of the entity's state
	b := bs.UserInfoBudgets(ctx)
	if b == nil || !b.Enabled || b.Enforcing || b.EffectiveFrom != "2027-01-01T00:00:00Z" || b.DocsURL != "https://docs.example/budgets" {
		t.Fatalf("before go-live: %+v", b)
	}
	now = afterGoLive // no new read: the clock alone flips it
	if b = bs.UserInfoBudgets(ctx); b == nil || !b.Enforcing {
		t.Fatalf("after go-live: %+v", b)
	}
	f.notApplying = true
	bs.Sweep(ctx)
	if bs.UserInfoBudgets(ctx) != nil {
		t.Error("the entity is not applying budgets: left out")
	}
	f.notApplying, f.noTables = false, true
	bs.Sweep(ctx)
	if bs.UserInfoBudgets(ctx) != nil {
		t.Error("tables missing: left out")
	}
	f.noTables = false
	bs.Sweep(ctx)
	if bs.UserInfoBudgets(ctx) == nil {
		t.Error("applying again: present")
	}
	// A failing read keeps what was last known and never fails the call.
	f.stateErr = errors.New("down")
	bs.Sweep(ctx)
	if bs.UserInfoBudgets(ctx) == nil {
		t.Error("a failed read must keep the last known state")
	}
}

// --- the shared rate resolver (main's): what "pending" means for the budgets ---

type outageConv struct{}

func (outageConv) Rates(context.Context, string, string) (map[string]float64, error) {
	return nil, errors.New("rate service down")
}

type okConv struct{ rates map[string]float64 }

func (c okConv) Rates(_ context.Context, base, _ string) (map[string]float64, error) {
	if r, ok := c.rates[base]; ok {
		return map[string]float64{"USD": 1 / r}, nil // units of base for 1 USD is r
	}
	return nil, nil
}

// A failed lookup (an outage) is unsettled: the pair is pending, so figures that need it are "not ready" and
// retryable, never a partial total. A rate that was found is settled and converts. Without a converter nothing is
// fetchable (the amounts stay unconverted and the line counts as over budget, with the note).
func TestRates_UnsettledMeansNotReadyAndSettledMeansConverted(t *testing.T) {
	ctx := context.Background()
	pair := ratePair{"EUR", "2026-01-31"}
	down := NewRateCache(outageConv{}, func() time.Time { return budgetNow })
	rs, unsettled := down.resolve(ctx, []ratePair{pair})
	if !unsettled || len(rs) != 0 || !down.fetchable([]ratePair{pair}) || !down.isPending(pair) {
		t.Fatalf("outage: unsettled=%v rs=%v fetchable=%v", unsettled, rs, down.fetchable([]ratePair{pair}))
	}
	up := NewRateCache(okConv{map[string]float64{"EUR": 0.5}}, func() time.Time { return budgetNow })
	rs, unsettled = up.resolve(ctx, []ratePair{pair})
	if unsettled || up.fetchable([]ratePair{pair}) {
		t.Fatalf("settled: unsettled=%v", unsettled)
	}
	if usd, ok := rs.usdOn("EUR", 10, pair.Date); !ok || usd <= 0 {
		t.Errorf("usdOn = %v %v", usd, ok)
	}
	if NewRateCache(nil, nil).fetchable([]ratePair{pair}) {
		t.Error("without a converter nothing is fetchable")
	}
}

// A backend with budgets off against an entity that enforces them behaves as upstream: the held confirmation is not
// suppressed (nothing would ever send it), and the mismatch is logged as an error once.
func TestAllocationFlow_ABackendWithBudgetsOffStillSendsTheConfirmation(t *testing.T) {
	flowBackendBudgetsOff = true
	t.Cleanup(func() { flowBackendBudgetsOff = false })
	f := newFlow(true, true) // the entity holds the allocation for approval
	out := f.create(t)
	if !out.EmailsSent || len(f.mail.sent) == 0 {
		t.Errorf("the confirmation must go out as upstream: emailsSent = %v, mails = %d", out.EmailsSent, len(f.mail.sent))
	}
	if out.Budget.Set {
		t.Error("budgets are off in this backend: no budget field in the response")
	}
}

// A stored address that was not cleaned (spaces, mixed case) still matches the user's.
func TestContainsFold_IgnoresSpacesAndCase(t *testing.T) {
	if !containsFold([]string{" Lead@wso2.com "}, "lead@WSO2.com") || containsFold([]string{"other@wso2.com"}, "lead@wso2.com") {
		t.Error("containsFold must trim and fold case")
	}
}
