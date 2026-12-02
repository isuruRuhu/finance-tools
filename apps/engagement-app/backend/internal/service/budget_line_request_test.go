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
	f.engagement = engagemententity.AllocationEngagement{ID: "E06409", AllocationTypeID: ip(99), Title: sp("Rollout")}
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
	if m.Subject != "[Engagement App] Budget Line Needed: Training" || joined(m.To) != "owner@example.com" || joined(m.CC) != "asker@wso2.com" ||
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
	var nf *apierror.NotFoundError
	if _, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 5}); !errors.As(err, &nf) {
		t.Errorf("unknown type: %v", err)
	}
	if _, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 99, EngagementID: "NOPE"}); !errors.As(err, &nf) {
		t.Errorf("unknown engagement: %v", err)
	}
	if _, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 99, EngagementID: "E06409"}); err != nil {
		t.Errorf("an engagement of the type is accepted: %v", err)
	}
	svc.entity.(*budgetFake).engagement.AllocationTypeID = ip(12)
	if _, err := svc.RequestLine(ctx, caller, domain.BudgetLineRequestInput{AllocationTypeID: 99, EngagementID: "E06409"}); !isAllocValidation(err, "That engagement does not use this allocation type.") {
		t.Errorf("an engagement of another type: %v", err)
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
