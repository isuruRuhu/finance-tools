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
	"os"
	"strings"
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/email"
)

// The fake entity must decide like the real one. Both read the same cases
// (entity/engagement-entity/internal/repository/testdata/ensure_cases.json): the entity asserts the SQL it runs
// for each, this test asserts the fake's outcome, so the two cannot drift.
func TestFakeEnsureFollowsTheEntityCases(t *testing.T) {
	raw, err := os.ReadFile("../../../../../entity/engagement-entity/internal/repository/testdata/ensure_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string `json:"name"`
		Flag     bool   `json:"flag"`
		Year     bool   `json:"year"`
		Row      string `json:"row"`
		FPMatch  bool   `json:"fpMatch"`
		Live     bool   `json:"live"`
		Old      bool   `json:"old"`
		Rule     bool   `json:"rule"`
		Approval bool   `json:"approval"`
		Want     struct {
			Status  string `json:"status"`
			Created bool   `json:"created"`
			Trip    bool   `json:"trip"`
		} `json:"want"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 15 {
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			f := newBudgetFake()
			f.beforeGoLive = c.Old
			f.rules = nil
			if c.Rule {
				f.rules = []engagemententity.BudgetAllocationTypeRule{{AllocationTypeID: 12, RuleKind: "LINE",
					LineCode: sp("SALES_APAC")}}
				f.lines[1].ApprovalRequired = c.Approval
			}
			start := "2027-02-01"
			if !c.Year {
				start = "2031-02-01"
			}
			if c.Row != "" {
				r := rec(c.Row, 2)
				fp := "x"
				if c.FPMatch {
					fp = "jane@wso2.com|" + start
				}
				r.Fingerprint = fp
				f.addAlloc(r)
				// The fake keys its fingerprint on its own formula: use it for a matching row.
				if c.FPMatch {
					r.Fingerprint = fingerprintOf("jane@wso2.com", start, "E07201", "Sri Lanka", 12)
					f.addAlloc(r)
				}
			}
			out := f.ensure("A0000000099", 12, start, "jane@wso2.com", "E07201", "Sri Lanka", c.Flag, c.Live, false)
			if c.Want.Status == "" {
				if out != nil {
					t.Fatalf("outcome = %+v, want none", out)
				}
				return
			}
			if out == nil || out.Record.Status != c.Want.Status || out.Created != c.Want.Created || out.TripCreated != c.Want.Trip {
				t.Fatalf("outcome = %+v, want %+v", out, c.Want)
			}
		})
	}
}

// --- S1: the deprecated trip-keyed approval follows the same duties and reads owners fresh ---

// --- S2: the list says whether the caller can decide; there is no separation of duties ---

func TestStructure_ApprovalsListHasNoSeparationOfDuties(t *testing.T) {
	f := newFlow(true, true)
	f.bf.lines[1].HolderEmails = []string{"owner1@wso2.com", "jane@wso2.com"}
	f.bf.addAlloc(rec("Pending", 2))
	ctx := context.Background()
	// The traveller owns the line: they may decide their own trip, and no reason is ever given.
	pg, err := f.bs.Approvals(ctx, ownerPerms("jane@wso2.com"), false, "", 50, 0)
	if err != nil || len(pg.Items) != 1 || !pg.Items[0].CanDecide {
		t.Fatalf("traveller view: %+v %v", pg.Items, err)
	}
	// Leadership who approved as owner may decide the leadership stage too.
	f.bf.leaders = []string{"owner1@wso2.com"}
	r := rec("PendingLeadership", 2)
	r.AllocationID, r.OwnerDecidedBy = "A2", sp("owner1@wso2.com")
	f.bf.addAlloc(r)
	pg, _ = f.bs.Approvals(ctx, ownerPerms("owner1@wso2.com"), false, "", 50, 0)
	for _, it := range pg.Items {
		if !it.CanDecide {
			t.Errorf("item %+v: whoever holds the privilege may decide", it)
		}
	}
}

// --- S3: authorising reads fresh and touches no shared cache; caches drop only after a successful decision ---

func TestStructure_AuthorisingTouchesNoCacheAndADecisionDropsThemAfterwards(t *testing.T) {
	f := newFlow(true, true)
	f.bs = newBudgetSvc(f.bf, nil, f.budget, time.Hour)
	ctx := context.Background()
	if _, err := f.bs.yearSummary(ctx, 2027); err != nil { // the cache is warm
		t.Fatal(err)
	}
	calls := f.bf.ledgerCalls
	f.bf.addAlloc(rec("Pending", 2))
	if _, err := f.bs.DecideAllocation(ctx, ownerPerms("stranger@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); !isForbidden(err) {
		t.Fatalf("stranger: %v", err)
	}
	if _, err := f.bs.yearSummary(ctx, 2027); err != nil || f.bf.ledgerCalls != calls {
		t.Errorf("a refused decision cleared the shared cache (ledger calls %d -> %d)", calls, f.bf.ledgerCalls)
	}
	if _, err := f.bs.DecideAllocation(ctx, ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); err != nil {
		t.Fatal(err)
	}
	after := f.bf.ledgerCalls
	if _, err := f.bs.yearSummary(ctx, 2027); err != nil || f.bf.ledgerCalls == after {
		t.Error("a successful decision must drop the caches")
	}
}

// --- S5 and N7: typical-cost rates pending are "not ready", a pending rate is scoped to the line decided ---

func TestStructure_PendingRatesAreScopedToTheLineAndTypicalRatesCountToo(t *testing.T) {
	f := newFlow(true, true)
	ctx := context.Background()
	sum := &domain.BudgetSummary{Lines: []domain.BudgetSummaryLine{
		{LineID: 1, BudgetUSD: 100, LeftUSD: 100, UnconvertedCount: 1, RatesPending: true},
		{LineID: 2, BudgetUSD: 100, LeftUSD: 100}}, ExpenseAvailable: true}
	if _, err := f.bs.breakdownFrom(ctx, sum, 2027, 2, nil); err != nil {
		t.Errorf("another line's pending rate blocked this line: %v", err)
	}
	if _, err := f.bs.breakdownFrom(ctx, sum, 2027, 1, nil); !isUnavailable(err) {
		t.Errorf("this line's pending rate: %v", err)
	}
	// The typical cost's rates: a cost in a currency that can still be fetched, on a trip without a line.
	f.bs.typicals.clear() // the first part cached an empty typical cost
	spentOn(f.bf, 100, "LKR")
	f.bf.ledger.Trips[0].BudgetLineID = nil
	f.bs.rates = newDashboardRates(&budgetRates{fail: true}, func() time.Time { return budgetNow })
	f.bf.addAlloc(rec("Pending", 2))
	if _, err := f.bs.DecideAllocation(ctx, ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); !isUnavailable(err) {
		t.Errorf("typical rates pending: %v", err)
	}
}

// --- N3: more awaiting than the ledger returns is incomplete figures ---

func TestStructure_TruncatedAwaitingBlocksDecisions(t *testing.T) {
	f := newFlow(true, true)
	spentOn(f.bf, 10, "USD")
	f.bf.ledger.AwaitingTruncated = true
	f.bf.addAlloc(rec("Pending", 2))
	if _, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); !isUnavailable(err) {
		t.Errorf("err = %v", err)
	}
}

// --- N5: a mail failure is logged without the address the SMTP error may carry ---

type failingSender struct{}

func (failingSender) Send(context.Context, email.Message) error {
	return errors.New("550 mailbox secret.person@example.com unavailable")
}

func TestStructure_MailFailureLogsNoAddress(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	f := newFlow(true, true)
	f.bs.mail = failingSender{}
	f.bf.addAlloc(rec("Pending", 2))
	if _, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "rejected"}); err != nil {
		t.Fatal(err)
	}
	f.bs.wait()
	if out := buf.String(); !strings.Contains(out, "budget email not sent") || strings.Contains(out, "secret.person") {
		t.Errorf("log = %q", out)
	}
}

// --- (a): the row's budget carries year and reason, the reason only for people who may see it ---

func TestStructure_RowBudgetCarriesYearAndReasonForTheRightPeople(t *testing.T) {
	f := newFlow(true, true)
	f.bf.lines[1].HolderEmails = []string{"owner1@wso2.com"}
	f.bf.leaders = []string{"lead1@wso2.com"}
	y := 2027
	a := engagemententity.AllocationRecord{ID: "A1", Email: "jane@wso2.com",
		Budget: &engagemententity.AllocationBudgetRef{Status: "Rejected",
			BudgetLineID: ip(2), BudgetYear: &y, Reason: sp("Not this quarter"), AddedBy: "mgr@wso2.com"}}
	ctx := context.Background()
	for name, c := range map[string]struct {
		p    domain.Perms
		want bool
	}{
		"traveller":     {ownerPerms("jane@wso2.com"), true},
		"allocator":     {ownerPerms("mgr@wso2.com"), true},
		"line owner":    {ownerPerms("owner1@wso2.com"), true},
		"leadership":    {ownerPerms("lead1@wso2.com"), true},
		"budget viewer": {budgetPerms(35), true},
		"stranger":      {ownerPerms("stranger@wso2.com"), false},
	} {
		v := f.bs.RowBudget(ctx, c.p, a)
		if v == nil || v.Year == nil || *v.Year != 2027 || v.State != "Rejected" || (v.Reason != nil) != c.want {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

var two = 2

// --- S7: allocation type saves ---

func TestStructure_AllocationTypeSaves(t *testing.T) {
	f := newFlow(true, false)
	ctx := context.Background()
	ent := &settingsFake{}
	on := &settingsService{entity: ent, refs: noRefs{}, typeLines: f.bs}
	in := domain.SettingsAllocationTypeInput{EngagementTypeID: 1, AllocationTypeName: "Consulting"}
	nonAdmin := domain.Perms{Email: "x@wso2.com", Alloc: domain.NewPrivilegeSet([]int{25}),
		Travel: domain.NewPrivilegeSet(nil)}
	// Editing other fields without a code is never refused to a caller who cannot set a line.
	if _, err := on.UpdateAllocationType(ctx, nonAdmin, 13, in); err != nil {
		t.Errorf("non-admin edit without a code: %v", err)
	}
	// A code equal to the current one is unchanged: no authorisation, no save.
	in.BudgetLineCode = sp("SALES_APAC")
	if _, err := on.UpdateAllocationType(ctx, nonAdmin, 12, in); err != nil {
		t.Errorf("non-admin, unchanged code: %v", err)
	}
	// A different code needs a super admin.
	in.BudgetLineCode = sp("SALES_EU")
	if _, err := on.UpdateAllocationType(ctx, nonAdmin, 12, in); !isForbidden(err) {
		t.Errorf("non-admin, other code: %v", err)
	}
	// Creating a type whose line cannot be saved does not leave a line-less type behind.
	in.BudgetLineCode = sp("SALES_EU")
	if _, err := on.CreateAllocationType(ctx, budgetAdminPerms(), in); err == nil || ent.created != 1 || ent.deleted != 1 {
		t.Errorf("create with a failing line save: err = %v created = %d deleted = %d", err, ent.created, ent.deleted)
	}
}

// A type change whose line cannot be saved is undone: the type is put back as it was.
func TestStructure_AFailedLineSaveRestoresTheType(t *testing.T) {
	f := newFlow(true, false)
	col := "blue"
	ent := &settingsFake{types: []engagemententity.AllocationType{{ID: 77, EngagementTypeID: 1, AllocationTypeName: "Consulting", Color: &col}}}
	on := &settingsService{entity: ent, refs: noRefs{}, typeLines: f.bs}
	in := domain.SettingsAllocationTypeInput{EngagementTypeID: 1, AllocationTypeName: "Consulting Plus", Color: "red", BudgetLineCode: sp("SALES_EU")}
	if _, err := on.UpdateAllocationType(context.Background(), budgetAdminPerms(), 77, in); err == nil {
		t.Fatal("the line save should fail")
	}
	if ent.updated != 2 || ent.lastFields.AllocationTypeName != "Consulting" || ent.lastFields.Color != "blue" {
		t.Errorf("updated %d times, last fields %+v: want the type restored", ent.updated, ent.lastFields)
	}
}

// The entity stores the type normalised (here the department upper-cased): that is not someone else's edit, so a
// change whose line cannot be saved is still undone.
func TestStructure_ANormalisedSaveIsStillRestored(t *testing.T) {
	f := newFlow(true, false)
	dep := "ENGINEERING"
	ent := &settingsFake{types: []engagemententity.AllocationType{{ID: 77, EngagementTypeID: 1, AllocationTypeName: "Consulting",
		Department: &dep}}}
	on := &settingsService{entity: ent, refs: noRefs{}, typeLines: f.bs}
	in := domain.SettingsAllocationTypeInput{EngagementTypeID: 1, AllocationTypeName: "Consulting Plus", Department: "Sales",
		BudgetLineCode: sp("SALES_EU")}
	if _, err := on.UpdateAllocationType(context.Background(), budgetAdminPerms(), 77, in); err == nil {
		t.Fatal("the line save should fail")
	}
	if ent.updated != 2 || ent.lastFields.AllocationTypeName != "Consulting" || ent.lastFields.Department != "ENGINEERING" {
		t.Errorf("updated %d times, last fields %+v: want the type restored", ent.updated, ent.lastFields)
	}
}

// A type another request edited after this call's save is not put back over that edit.
func TestStructure_ARestoreKeepsAConcurrentEdit(t *testing.T) {
	f := newFlow(true, false)
	ent := &settingsFake{types: []engagemententity.AllocationType{{ID: 77, EngagementTypeID: 1, AllocationTypeName: "Consulting"}}}
	ent.afterUpdate = func(n int) {
		if n == 1 {
			g := "green"
			ent.types[0].Color = &g // someone else saves the type between the two writes
		}
	}
	on := &settingsService{entity: ent, refs: noRefs{}, typeLines: f.bs}
	in := domain.SettingsAllocationTypeInput{EngagementTypeID: 1, AllocationTypeName: "Consulting Plus", BudgetLineCode: sp("SALES_EU")}
	_, err := on.UpdateAllocationType(context.Background(), budgetAdminPerms(), 77, in)
	var c *apierror.ConflictError
	if !errors.As(err, &c) || ent.updated != 1 {
		t.Errorf("err = %v, updated %d times: want no restore over the other edit", err, ent.updated)
	}
}

// When the type cannot be put back either, the admin is told the type was saved without its line.
func TestStructure_AFailedRestoreSaysTheLineWasNotSaved(t *testing.T) {
	f := newFlow(true, false)
	ent := &settingsFake{failUpdate: 2, types: []engagemententity.AllocationType{{ID: 77, EngagementTypeID: 1, AllocationTypeName: "Consulting"}}}
	on := &settingsService{entity: ent, refs: noRefs{}, typeLines: f.bs}
	in := domain.SettingsAllocationTypeInput{EngagementTypeID: 1, AllocationTypeName: "Consulting Plus", BudgetLineCode: sp("SALES_EU")}
	_, err := on.UpdateAllocationType(context.Background(), budgetAdminPerms(), 77, in)
	var c *apierror.ConflictError
	if !errors.As(err, &c) || c.Msg != "The allocation type was saved but its budget line was not. Set the line again." {
		t.Errorf("err = %v", err)
	}
}
