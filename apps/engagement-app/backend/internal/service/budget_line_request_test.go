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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

func isLineMissing(err error) bool {
	var ce *apierror.ConflictError
	return errors.As(err, &ce) && ce.Reason == BudgetLineMissingReason &&
		ce.Msg == "This allocation type has no budget line yet. Inform the Travel Team so they can set one."
}

func createWith(f *flow, travel bool, clearance string) (domain.AllocationCreated, error) {
	return f.alloc.Create(context.Background(), allocPerms(16), "E07201", domain.AllocationCreateRequest{
		ConsultantEmail: sp("jane@wso2.com"), StartDate: sp("2027-02-01"), EndDate: sp("2027-02-05"), TravelRequired: bp(travel),
		ClearanceStatus: sp(clearance)})
}

// An allocation that gets its trip now is refused before anything is saved when its type has no line; one that
// needs no travel, one that is not confirmed yet and one before go-live are not.
func TestRequireLine_RefusesCreatingAConfirmedAllocationWithoutALine(t *testing.T) {
	f := newFlow(true, false)
	f.bf.rules = nil
	before := len(f.ent.allocations)
	if _, err := createWith(f, true, "Confirmed"); !isLineMissing(err) {
		t.Fatalf("err = %v, want the budget_line_missing conflict", err)
	}
	if len(f.ent.allocations) != before || len(f.bf.allocs) != 0 || len(f.budget.sent) != 0 {
		t.Errorf("something was saved or sent: %d allocations, %d rows, %d mails", len(f.ent.allocations), len(f.bf.allocs), len(f.budget.sent))
	}
	if _, err := createWith(f, false, "Confirmed"); err != nil {
		t.Errorf("no travel needed: %v", err)
	}
	if _, err := createWith(f, true, "Tentative"); err != nil {
		t.Errorf("not confirmed, no trip yet: %v", err)
	}
	f.bf.goLive = "2099-01-01T00:00:00Z"
	if _, _, err := f.bs.entityState(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := createWith(f, true, "Confirmed"); err != nil {
		t.Errorf("before go-live nothing is refused: %v", err)
	}
}

// Confirming an allocation that needs travel is refused the same way, and it stays as it was.
func TestRequireLine_RefusesConfirmingWithoutALine(t *testing.T) {
	f := newFlow(true, false)
	f.bf.rules = nil
	f.ent.allocations["A0000000099"] = engagemententity.AllocationRecord{ID: "A0000000099", Email: "jane@wso2.com",
		StartDate: "2027-02-01", EndDate: "2027-02-05", ClearanceStatus: sp("Accepted by Consultant"), IsTravelRequired: sp("Yes"),
		AddedBy: sp("mgr@wso2.com"), AllocationTypeID: ip(12), EngagementID: sp("E07201"),
		Engagement: &engagemententity.AllocationEngagementRef{ID: "E07201", EngagementTypeID: 1}}
	_, err := f.alloc.UpdateStatus(context.Background(), allocPerms(6, 16, 20, 21, 32, 33), "A0000000099",
		domain.AllocationStatusUpdate{ClearanceStatus: sp("Confirmed")})
	if !isLineMissing(err) || *f.ent.allocations["A0000000099"].ClearanceStatus != "Accepted by Consultant" {
		t.Fatalf("err = %v, record %+v", err, f.ent.allocations["A0000000099"])
	}
	// An allocation added before go-live is never refused.
	rec := f.ent.allocations["A0000000099"]
	rec.AddedDate = sp("2025-06-01 10:00:00")
	f.ent.allocations["A0000000099"] = rec
	if _, err := f.alloc.UpdateStatus(context.Background(), allocPerms(6, 16, 20, 21, 32, 33), "A0000000099",
		domain.AllocationStatusUpdate{ClearanceStatus: sp("Confirmed")}); err != nil {
		t.Errorf("added before go-live: %v", err)
	}
}

// A year that will be rolled over when it is needed counts as having its lines.
func TestRequireLine_UsesTheSameYearRolloverAsThePreview(t *testing.T) {
	f := summaryFake()
	svc := newBudgetSvc(f, &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
	svc.now = func() time.Time { return time.Date(2027, 12, 1, 0, 0, 0, 0, time.UTC) }
	if err := svc.RequireLine(context.Background(), 12, "2028-03-01", ""); err != nil || f.calls["EnsureBudgetYear"] != 1 {
		t.Fatalf("2028 is rolled over from 2027: %v (ensure calls %d)", err, f.calls["EnsureBudgetYear"])
	}
	if err := svc.RequireLine(context.Background(), 12, "2031-03-01", ""); err != nil {
		t.Errorf("out of bounds is not refused: %v", err)
	}
	if err := svc.RequireLine(context.Background(), 99, "2027-03-01", ""); !isLineMissing(err) {
		t.Errorf("a type with no line: %v", err)
	}
}

func lineRequestSvc(t *testing.T, recipients ...string) (*BudgetService, *budgetFake, *allocFakeSender) {
	t.Helper()
	f := summaryFake()
	f.types = []engagemententity.AllocationType{{ID: 12, AllocationTypeName: "Consulting", Status: "Active", EngagementTypeID: 1, EngagementTypeName: "Customer"},
		{ID: 99, AllocationTypeName: "Training", Status: "Active", EngagementTypeID: 1, EngagementTypeName: "Customer"}}
	f.engagement = engagemententity.AllocationEngagement{ID: "E06409", EngagementTypeID: 1, AllocationTypeID: ip(99), Title: sp("Rollout")}
	snd := &allocFakeSender{}
	svc := newBudgetSvc(f, &budgetRates{rate: 300}, snd, time.Minute)
	svc.opts.LineRecipients, svc.opts.AppBaseURL, svc.opts.TravelGroup = recipients, "https://one.example", ""
	now := time.Date(2027, 3, 1, 9, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	return svc, f, snd
}

// POST /budgets/line-requests: the email, the limit, a type that has a line, unknown ones, nobody to tell, a failed send.
func TestRequestLine_Outcomes(t *testing.T) {
	ctx := context.Background()
	caller := allocPerms(16)
	caller.Email = "asker@wso2.com"
	svc, _, snd := lineRequestSvc(t, "owner@example.com")
	in := domain.BudgetLineRequestInput{AllocationTypeID: 99, EngagementID: "E06409"}
	if r, err := svc.RequestLine(ctx, caller, in); err != nil || !r.Sent || r.Message != "" {
		t.Fatalf("first request: %+v %v", r, err)
	}
	m := snd.sent[0]
	if m.Subject != "[Engagement App] Travel Budget Line Needed: 99 Training" || joined(m.To) != "owner@example.com" || joined(m.CC) != "asker@wso2.com" ||
		m.Content["action_label"] != "Set Budget Line" ||
		m.Content["action_link"] != "https://one.example/finance/engagement-app/settings/allocation-types?type=99" ||
		!strings.Contains(m.Content["description"], "Training") || !strings.Contains(m.Content["description"], "cannot be added until a budget line is set") ||
		!strings.Contains(m.Content["description"], "is copied on this email") ||
		!strings.Contains(m.Content["details_html"], "E06409") || !strings.Contains(m.Content["details_html"], "Rollout") ||
		strings.Contains(strings.ToLower(m.Content["description"]+m.Content["details_html"]), "super admin") {
		t.Errorf("email = %+v", m)
	}
	if r, err := svc.RequestLine(ctx, caller, in); err != nil || r.Sent || r.Message != "The Travel Team was already informed about this allocation type." || len(snd.sent) != 1 {
		t.Fatalf("repeat: %+v %v (%d mails)", r, err, len(snd.sent))
	}
	now := svc.now()
	svc.now = func() time.Time { return now.Add(11 * time.Minute) }
	if r, err := svc.RequestLine(ctx, caller, in); err != nil || !r.Sent || len(snd.sent) != 2 {
		t.Fatalf("after the limit: %+v %v", r, err)
	}
	var ce *apierror.ConflictError
	if _, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 12}); !errors.As(err, &ce) || ce.Msg != "This allocation type already has a budget line." {
		t.Errorf("a type with a line: %v", err)
	}
	if _, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 5}); !isForbidden(err) {
		t.Errorf("an unknown type answers like a forbidden one: %v", err)
	}
	if _, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{}); !isAllocValidation(err, "Choose the allocation type.") {
		t.Errorf("no type: %v", err)
	}
}

func TestRequestLine_NobodyToTellAndAFailedSendIsNotRecorded(t *testing.T) {
	ctx := context.Background()
	caller := allocPerms(16)
	caller.Email = "asker@wso2.com"
	nobody, _, _ := lineRequestSvc(t)
	var su *apierror.ServiceUnavailableError
	if _, err := nobody.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 99}); !errors.As(err, &su) || su.Msg != "There is nobody set to receive this request." {
		t.Errorf("nobody to tell: %v", err)
	}
	svc, _, snd := lineRequestSvc(t, "owner@example.com")
	snd.fail = 1
	if _, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 99}); err == nil {
		t.Fatal("a failed send must be an error")
	}
	if r, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 99}); err != nil || !r.Sent {
		t.Errorf("the failed send was recorded as sent: %+v %v", r, err)
	}
}

// The allocation types of the engagement form carry the line while approval is enforced, and nothing otherwise.
func TestTypeLines_OnlyWhileEnforced(t *testing.T) {
	ctx := context.Background()
	svc, f, _ := lineRequestSvc(t, "owner@example.com")
	lookup, ok := svc.TypeLines(ctx)
	if !ok || lookup(12) == nil || lookup(12).Code != "SALES_APAC" || lookup(99) != nil {
		t.Fatalf("enforced: %v", ok)
	}
	f.goLive = "2099-01-01T00:00:00Z"
	if _, _, err := svc.entityState(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.TypeLines(ctx); ok {
		t.Error("before go-live the types carry no line")
	}
}

// The reference list of the engagement form: budgetLine ({code, name} or null) only while approval is enforced, and
// absent otherwise, so the response is what it was with budgets off.
func TestReferenceData_BudgetLineOfEachAllocationType(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := lineRequestSvc(t, "owner@example.com")
	entity := engagementRefTypes{engagementTestEntity()}
	body := func(opts ...ReferenceOption) string {
		d, err := NewReferenceService(entity, engagementFakeSales{}, engagementFakeHR{}, opts...).ReferenceData(ctx)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(d.AllocationTypes)
		return string(b)
	}
	if strings.Contains(body(), "budgetLine") {
		t.Fatal("without budgets the types carry no budgetLine")
	}
	got := body(WithReferenceTypeLines(svc.TypeLines))
	if !strings.Contains(got, `"budgetLine":{"code":"SALES_APAC","name":`) || !strings.Contains(got, `"budgetLine":null`) {
		t.Errorf("types = %s", got)
	}
}

// engagementRefTypes serves two allocation types, one of which (12) has a line.
type engagementRefTypes struct{ *engagementFakeEntity }

func (engagementRefTypes) ReferenceData(context.Context) (engagemententity.ReferenceLists, error) {
	ref := engagementTestRef()
	ref.AllocationTypes = []engagemententity.AllocationType{{ID: 12, AllocationTypeName: "Consulting", Status: "Active", EngagementTypeID: 1},
		{ID: 99, AllocationTypeName: "Training", Status: "Active", EngagementTypeID: 1}}
	return ref, nil
}

// What an email carries about the engagement: nothing, unless the caller may act on it and it uses the type.
func lineRequestBody(t *testing.T, svc *BudgetService, snd *allocFakeSender, p domain.Perms, in domain.BudgetLineRequestInput) string {
	t.Helper()
	before := len(snd.sent)
	r, err := svc.RequestLine(context.Background(), p, in)
	if err != nil || !r.Sent || len(snd.sent) != before+1 {
		t.Fatalf("%+v: %+v %v", in, r, err)
	}
	m := snd.sent[before]
	return m.Content["description"] + m.Content["details_html"] + m.Subject
}

// An unknown, a wrong-type and a forbidden engagement all answer the same (sent, without the engagement), and
// only an engagement the caller may act on shows its details.
func TestRequestLine_TheEngagementOnlyAddsDetailsTheCallerMaySee(t *testing.T) {
	caller := allocPerms(16) // internal engagements only (engagement type 1)
	caller.Email = "asker@wso2.com"
	svc, f, snd := lineRequestSvc(t, "owner@example.com")
	f.types = append(f.types, engagemententity.AllocationType{ID: 77, AllocationTypeName: "Support", Status: "Active", EngagementTypeID: 1})
	mine := lineRequestBody(t, svc, snd, caller, domain.BudgetLineRequestInput{AllocationTypeID: 99, EngagementID: "E06409"})
	if !strings.Contains(mine, "E06409") || !strings.Contains(mine, "Rollout") {
		t.Fatalf("an engagement the caller may act on: %s", mine)
	}
	// The engagement is of an engagement type the caller holds nothing for.
	f.engagement.EngagementTypeID = 6
	svc.lineAsked = nil
	forbidden := lineRequestBody(t, svc, snd, caller, domain.BudgetLineRequestInput{AllocationTypeID: 99, EngagementID: "E06409"})
	svc.lineAsked = nil
	unknown := lineRequestBody(t, svc, snd, caller, domain.BudgetLineRequestInput{AllocationTypeID: 99, EngagementID: "NOPE"})
	svc.lineAsked = nil
	f.engagement.EngagementTypeID, f.engagement.AllocationTypeID = 1, ip(77) // an engagement of another allocation type
	wrong := lineRequestBody(t, svc, snd, caller, domain.BudgetLineRequestInput{AllocationTypeID: 99, EngagementID: "E06409"})
	for name, body := range map[string]string{"forbidden": forbidden, "unknown": unknown, "wrong type": wrong} {
		if strings.Contains(body, "E06409") || strings.Contains(body, "Rollout") || body != unknown {
			t.Errorf("%s engagement: %q, want the same as unknown (%q)", name, body, unknown)
		}
	}
}

// A caller who holds nothing for the engagement type of an allocation type is refused (403, the same as for an
// unknown type), and the refusal does not touch the limit, so it cannot be used to probe it.
func TestRequestLine_AnAllocationTypeOfAnotherEngagementTypeIsForbiddenAndLeavesTheLimitAlone(t *testing.T) {
	ctx := context.Background()
	svc, f, snd := lineRequestSvc(t, "owner@example.com")
	f.types = append(f.types, engagemententity.AllocationType{ID: 66, AllocationTypeName: "Post Sale", Status: "Active", EngagementTypeID: 6})
	internal := allocPerms(16)
	internal.Email = "a@wso2.com"
	postSale := allocPerms(6, 32)
	postSale.Email = "b@wso2.com"
	for _, id := range []int{66, 5} { // exists but not theirs, and unknown
		if _, err := svc.RequestLine(ctx, internal, domain.BudgetLineRequestInput{AllocationTypeID: id}); !isForbidden(err) {
			t.Errorf("type %d: %v", id, err)
		}
	}
	if len(snd.sent) != 0 || len(svc.lineAsked) != 0 {
		t.Fatalf("an unauthorised call sent %d mails and set the limit %v", len(snd.sent), svc.lineAsked)
	}
	if r, err := svc.RequestLine(ctx, postSale, domain.BudgetLineRequestInput{AllocationTypeID: 66}); err != nil || !r.Sent {
		t.Fatalf("an authorised caller is not told it was already asked: %+v %v", r, err)
	}
}

func rejectedAllocation(f *flow, travel, clearance string) {
	f.ent.allocations["A0000000099"] = engagemententity.AllocationRecord{ID: "A0000000099", Email: "jane@wso2.com",
		StartDate: "2027-02-01", EndDate: "2027-02-05", ClearanceStatus: sp(clearance), IsTravelRequired: sp(travel),
		AddedBy: sp("mgr@wso2.com"), AllocationTypeID: ip(12), EngagementID: sp("E07201"),
		Engagement: &engagemententity.AllocationEngagementRef{ID: "E07201", EngagementTypeID: 1}}
}

func isBudgetRejected(err error) bool {
	var ce *apierror.ConflictError
	return errors.As(err, &ce) && ce.Reason == BudgetRejectedReason &&
		ce.Msg == "The travel budget for this allocation was not approved. Add the person to the engagement again to request a new approval."
}

// An allocation whose travel budget was rejected cannot be moved back to a status that needs a trip (it would never
// get one); other changes stay allowed, and allocations without travel or without a rejected budget are not affected.
func TestUpdateStatus_ARejectedBudgetCannotBeReconfirmed(t *testing.T) {
	ctx := context.Background()
	perms := allocPerms(6, 16, 20, 21, 32, 33)
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Rejected", 2))
	rejectedAllocation(f, "Yes", "Rejected - Other")
	for _, to := range []string{"Confirmed", "Confirmed - Visa Pending"} {
		if _, err := f.alloc.UpdateStatus(ctx, perms, "A0000000099", domain.AllocationStatusUpdate{ClearanceStatus: sp(to)}); !isBudgetRejected(err) {
			t.Errorf("to %s: %v", to, err)
		}
	}
	if _, err := f.alloc.UpdateStatus(ctx, perms, "A0000000099", domain.AllocationStatusUpdate{ClearanceStatus: sp("Allocation Cancelled")}); err != nil {
		t.Errorf("cancelling stays allowed: %v", err)
	}
	f = newFlow(true, true)
	f.bf.addAlloc(rec("Rejected", 2))
	rejectedAllocation(f, "No", "Rejected - Other")
	if _, err := f.alloc.UpdateStatus(ctx, perms, "A0000000099", domain.AllocationStatusUpdate{ClearanceStatus: sp("Confirmed")}); err != nil {
		t.Errorf("no travel needed: %v", err)
	}
	f = newFlow(true, true) // rejected for a non-budget reason: no budget row at all
	rejectedAllocation(f, "Yes", "Rejected - Other")
	if _, err := f.alloc.UpdateStatus(ctx, perms, "A0000000099", domain.AllocationStatusUpdate{ClearanceStatus: sp("Confirmed")}); isBudgetRejected(err) {
		t.Errorf("a non-budget rejection is not final: %v", err)
	}
}

// The allocation's budget object says who rejected it and when, under the names the webapp reads.
func TestRowBudget_SaysWhoRejectedAndWhen(t *testing.T) {
	svc, _, _ := lineRequestSvc(t, "owner@example.com")
	line := 2
	rec := engagemententity.AllocationRecord{Email: "jane@wso2.com", Budget: &engagemententity.AllocationBudgetRef{Status: "Rejected",
		BudgetLineID: &line, BudgetYear: ip(2027), Reason: sp("No"), AddedBy: "mgr@wso2.com", RejectedStage: sp("LEADERSHIP"),
		DecidedBy: sp("lead@wso2.com"), DecidedAt: sp("2027-01-05T10:00:00")}}
	v := svc.RowBudget(context.Background(), budgetAdminPerms(), rec)
	b, _ := json.Marshal(v)
	if v == nil || v.Stage != "special" || !strings.Contains(string(b), `"stage":"special"`) ||
		!strings.Contains(string(b), `"decidedBy":"lead@wso2.com"`) || !strings.Contains(string(b), `"decidedAt":"2027-01-05T10:00:00"`) {
		t.Errorf("rejected row = %s", b)
	}
	rec.Budget.RejectedStage = sp("OWNER")
	if v = svc.RowBudget(context.Background(), budgetAdminPerms(), rec); v.Stage != "owner" {
		t.Errorf("owner stage = %q", v.Stage)
	}
	rec.Budget.Status = "Pending"
	b, _ = json.Marshal(svc.RowBudget(context.Background(), budgetAdminPerms(), rec))
	if strings.Contains(string(b), "stage") || strings.Contains(string(b), "decidedBy") {
		t.Errorf("a row that is not rejected carries no decision: %s", b)
	}
}

// The approvals list is scoped by the owners as the entity has them now: an owner removed meanwhile (on another pod,
// while this one holds the old owners in its cache) no longer sees the allocations of the line.
func TestApprovals_AFormerOwnerLosesTheListAtOnce(t *testing.T) {
	flowBudgetTTL = time.Hour
	t.Cleanup(func() { flowBudgetTTL = 0 })
	ctx := context.Background()
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	if pg, err := f.bs.Approvals(ctx, ownerPerms("owner1@wso2.com"), false, "", 50, 0); err != nil || len(pg.Items) != 1 {
		t.Fatalf("the owner sees it: %+v %v", pg, err)
	}
	f.bf.lines[1].HolderEmails = []string{"owner2@wso2.com"} // owner1 was removed elsewhere
	if pg, err := f.bs.Approvals(ctx, ownerPerms("owner1@wso2.com"), false, "", 50, 0); err != nil || pg.Approver || len(pg.Items) != 0 {
		t.Errorf("a former owner: %+v %v", pg, err)
	}
}

// A request for a line is still allowed when the type has one in some year but not in another year that has lines
// (a trip of that year is refused); it is refused only when the type has a line in every year.
func TestRequestLine_AllowedWhenAYearLacksTheLine(t *testing.T) {
	ctx := context.Background()
	caller := allocPerms(16)
	caller.Email = "asker@wso2.com"
	svc, f, _ := lineRequestSvc(t, "owner@example.com")
	f.years = append(f.years, engagemententity.BudgetYear{Year: 2028, StartDate: "2028-01-01", EndDate: "2028-12-31", IsActive: true})
	if r, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 12}); err != nil || !r.Sent {
		t.Fatalf("a line in 2027 only: %+v %v", r, err)
	}
	f.lines = append(f.lines, engagemententity.BudgetLine{ID: 9, Year: 2028, Code: "SALES_APAC", FunctionName: "Sales", SubFunction: "APAC",
		Status: "Active", AmountUSD: 1})
	svc.dropCache()
	var ce *apierror.ConflictError
	if _, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 12}); !errors.As(err, &ce) {
		t.Errorf("a line in every year: %v", err)
	}
}

// Each approval item names the line's owners, read from the entity now (not from the pod's cache), always as an array.
func TestApprovals_TheItemLineNamesTheCurrentOwners(t *testing.T) {
	flowBudgetTTL = time.Hour
	t.Cleanup(func() { flowBudgetTTL = 0 })
	ctx := context.Background()
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	pg, err := f.bs.Approvals(ctx, ownerPerms("owner1@wso2.com"), false, "", 50, 0)
	if err != nil || len(pg.Items) != 1 || pg.Items[0].Line == nil || len(pg.Items[0].Line.HolderEmails) != 2 {
		t.Fatalf("owners of the line: %+v %v", pg, err)
	}
	f.bf.lines[1].HolderEmails = []string{"owner1@wso2.com", "new@wso2.com"} // changed elsewhere
	pg, _ = f.bs.Approvals(ctx, ownerPerms("owner1@wso2.com"), false, "", 50, 0)
	if got := pg.Items[0].Line.HolderEmails; len(got) != 2 || got[1] != "new@wso2.com" {
		t.Errorf("owners = %v, want the current ones", got)
	}
	b, _ := json.Marshal(pg.Items[0].Line)
	if !strings.Contains(string(b), `"holderEmails":["owner1@wso2.com","new@wso2.com"]`) {
		t.Errorf("line json = %s", b)
	}
	f.bf.lines[1].HolderEmails, f.bf.lines[1].ApprovalRequired = nil, false
	if pg, _ = f.bs.Approvals(ctx, budgetAdminPerms(), false, "", 50, 0); pg.Items[0].Line.HolderEmails == nil {
		t.Error("holderEmails is an array even with no owner")
	}
}

// A failed budget lookup is an error, not "not rejected": the allocation is not confirmed on a guess.
func TestUpdateStatus_AFailedBudgetLookupDoesNotConfirm(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Rejected", 2))
	rejectedAllocation(f, "Yes", "Rejected - Other")
	f.bf.failAllocBudget = errors.New("entity down")
	_, err := f.alloc.UpdateStatus(context.Background(), allocPerms(6, 16, 20, 21, 32, 33), "A0000000099",
		domain.AllocationStatusUpdate{ClearanceStatus: sp("Confirmed")})
	if err == nil || isBudgetRejected(err) {
		t.Fatalf("want the lookup error, got %v", err)
	}
	if got := *f.ent.allocations["A0000000099"].ClearanceStatus; got != "Rejected - Other" {
		t.Errorf("clearance moved to %q", got)
	}
}

// A rejection is already decided: its email goes out even while the figures cannot be read.
func TestFlow_RejectionMailDoesNotWaitForFigures(t *testing.T) {
	f := newFlow(true, true)
	f.bf.addAlloc(rec("Pending", 2))
	f.bf.ledgerErr = errors.New("ledger down")
	if _, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner2@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "rejected", Reason: "Not this quarter"}); err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	if len(f.budget.sent) != 2 || f.budget.sent[0].NotificationType != "travelBudgetRejected" || f.budget.sent[1].NotificationType != "travelBudgetRejected" {
		t.Errorf("sent %+v, want the rejection email", f.budget.sent)
	}
}

// A special approver's decided list holds the decisions on their own lines and the rows that reached the special
// approval, not the owner-stage decisions of other lines. Owners and super admins of both apps are unchanged.
func TestApprovals_SpecialApproverSeesOnlyWhatReachedTheSpecialStage(t *testing.T) {
	ctx := context.Background()
	f := newFlow(true, true)
	f.bf.leaders = []string{"lead1@wso2.com"}
	ownerOnly, special := rec("Approved", 2), rec("Approved", 2)
	ownerOnly.AllocationID, special.AllocationID = "A0000000097", "A0000000098"
	ownerOnly.OwnerDecidedBy, special.LeadershipDecidedBy = sp("owner1@wso2.com"), sp("lead1@wso2.com")
	f.bf.addAlloc(ownerOnly)
	f.bf.addAlloc(special)
	pg, err := f.bs.Approvals(ctx, ownerPerms("lead1@wso2.com"), true, "", 50, 0)
	if err != nil || pg.Total != 1 || len(pg.Items) != 1 || pg.Items[0].AllocationID != "A0000000098" {
		t.Errorf("special approver: %+v %v", pg, err)
	}
	if pg, err = f.bs.Approvals(ctx, ownerPerms("owner1@wso2.com"), true, "", 50, 0); err != nil || pg.Total != 2 {
		t.Errorf("owner of the line: %+v %v", pg, err)
	}
	if pg, err = f.bs.Approvals(ctx, budgetAdminPerms(), true, "", 50, 0); err != nil || pg.Total != 2 {
		t.Errorf("super admin: %+v %v", pg, err)
	}
}

// The go-live readiness log is for the moment approval starts: not on a restart past go-live, and not because the
// entity state could not be read.
func TestGoLive_TheReadinessLogFiresOnlyWhenEnforcementStarts(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	ctx := context.Background()
	f := newBudgetFake()
	f.goLive = "2027-01-01T00:00:00Z"
	now := beforeGoLive
	bs := NewBudgetService(f, nil, &allocFakeSender{}, NewRateCache(nil, func() time.Time { return now }),
		BudgetOptions{AppBaseURL: "https://one.example", Now: func() time.Time { return now }})
	count := func() int { return strings.Count(buf.String(), "when=go-live") }
	bs.Sweep(ctx)
	f.stateErr = errors.New("entity down")
	now = afterGoLive
	bs.Sweep(ctx) // unreadable state: no log
	if count() != 0 {
		t.Fatalf("logged for an unreadable state: %s", buf.String())
	}
	f.stateErr = nil
	bs.Sweep(ctx)
	first := count() // one line per readiness gap
	bs.Sweep(ctx)
	if first == 0 || count() != first {
		t.Errorf("go-live lines after the first sweep = %d, after the second = %d: want some, then no more", first, count())
	}
	restarted := NewBudgetService(f, nil, &allocFakeSender{}, NewRateCache(nil, func() time.Time { return now }),
		BudgetOptions{AppBaseURL: "https://one.example", Now: func() time.Time { return now }})
	restarted.Sweep(ctx)
	if count() != first {
		t.Errorf("a restart past go-live logged again: %d", count())
	}
}

// Too large an amount has its own message, apart from a negative one.
func TestBudgetCheckLine_TheAmountLimitsHaveTheirOwnMessages(t *testing.T) {
	in := domain.BudgetLineInput{Status: domain.BudgetLineActive, FunctionName: "Sales", SubFunction: "APAC"}
	for amount, want := range map[float64]string{-1: "The budget must be 0 or more.", 2e11: "The budget can be at most 100 billion USD.", 5e10: ""} {
		in.AmountUSD = amount
		err := budgetCheckLine(in, false)
		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("amount %v: err = %v, want %q", amount, err, want)
		}
	}
}
