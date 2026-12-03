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
	"slices"
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

func ltrip(job string, line *int, status, country, start string) engagemententity.BudgetLedgerTrip {
	rd := "2027-02-01"
	return engagemententity.BudgetLedgerTrip{JobNumber: job, BudgetLineID: line, Status: status, Country: sp(country),
		StartDate: start, RateDate: &rd}
}

func lcost(job, cur string, amount float64) engagemententity.BudgetLedgerCost {
	return engagemententity.BudgetLedgerCost{JobNumber: job, Source: "invoice", Currency: cur, Amount: amount}
}

// summaryFake: line 1 has a costed Completed trip (USD 1000 plus LKR 300 at
// 300/USD, all processed) and an open trip with no cost. Line 2 has nothing.
// The entity leaves Cancelled and On Hold trips out of the ledger.
// One trip has no line. One spend row names no trip.
func summaryFake() *budgetFake {
	f := newBudgetFake()
	one := 1
	f.ledger = engagemententity.BudgetLedger{ExpenseAvailable: true,
		Trips: []engagemententity.BudgetLedgerTrip{
			ltrip("T1", &one, "Completed", "Germany", "2027-02-10"),
			ltrip("T3", &one, "New", "Germany", "2027-04-01"),
			ltrip("T4", nil, "In Progress", "Germany", "2027-05-01"),
		},
		Costs: []engagemententity.BudgetLedgerCost{lcost("T1", "USD", 1000), lcost("T1", "LKR", 300),
			lcost("T4", "USD", 200)},
		Unassigned: []engagemententity.BudgetLedgerUnassigned{{Source: "card", Month: "2027-03", Currency: "USD",
			Amount: 12.5}}}
	return f
}

func TestBudgetSummary(t *testing.T) {
	f := summaryFake()
	svc := newBudgetSvc(f, &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
	sum, err := svc.Summary(context.Background(), budgetPerms(35), 0)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Year != 2027 || sum.RatesPending || !sum.ExpenseAvailable || len(sum.Lines) != 3 {
		t.Fatalf("summary = %+v", sum)
	}
	eu := sum.Lines[0]
	// Spent is processed: 1000 + 300/300. Upcoming: the open trip at the global
	// median of the sample (trips of 1001 and 200 USD, median 600.50). The
	// Completed trip is fully processed, so it adds nothing upcoming.
	if eu.SpentUSD != 1001 || eu.UpcomingUSD != 600.5 || eu.LeftUSD != 8398.5 || eu.UsedPercent != 16 ||
		eu.Trips != 2 || eu.OpenTripsWithoutCost != 1 || eu.AwaitingApprovalCount != 0 {
		t.Errorf("line = %+v", eu)
	}
	if sum.Unassigned.SpentUSD != 212.5 || sum.Unassigned.TripsWithoutLine != 1 || sum.Unassigned.NoTripSpendUSD != 12.5 {
		t.Errorf("unassigned = %+v", sum.Unassigned)
	}
	if sum.Totals.BudgetUSD != 15000 || sum.Totals.SpentUSD != 1213.5 || sum.Totals.UpcomingUSD != 600.5 || sum.Totals.LeftUSD != 13186 {
		t.Errorf("totals = %+v", sum.Totals)
	}
	// A second call is served from the cache: the ledger is read once for the
	// year and once for the typical costs.
	calls := f.ledgerCalls
	if _, err := svc.Summary(context.Background(), budgetPerms(35), 2027); err != nil || f.ledgerCalls != calls {
		t.Errorf("not cached: %v %d %d", err, f.ledgerCalls, calls)
	}
	// A write drops it.
	if _, err := svc.UpdateLine(context.Background(), budgetAdminPerms(), 1,
		domain.BudgetLineInput{FunctionName: "Sales", SubFunction: "EU", AmountUSD: 20000, Status: "Active"}); err != nil {
		t.Fatal(err)
	}
	sum, _ = svc.Summary(context.Background(), budgetPerms(35), 2027)
	if sum.Lines[0].BudgetUSD != 20000 || f.ledgerCalls == calls {
		t.Errorf("cache kept after a write: %+v", sum.Lines[0])
	}
}

// Upcoming is the typical cost less what is processed, never below zero, only
// for trips that are not Completed. Allocations awaiting approval
// are reported apart, with their estimate, and are not in upcoming.
func TestBudgetSummary_UpcomingLessProcessedAndAwaitingApart(t *testing.T) {
	f := summaryFake()
	one := 1
	// T3 (no cost) is upcoming at 600.50. T5 is part processed (USD 100): 500.50 left.
	// T6 is processed past the typical cost: never below zero. T8 is not started: upcoming.
	t5, t6, t8 := ltrip("T5", &one, "In Progress", "Germany", "2027-05-01"), ltrip("T6", &one, "In Progress",
		"Germany", "2027-05-02"), ltrip("T8", &one, "New", "Germany", "2027-06-02")
	f.ledger.Trips = append(f.ledger.Trips, t5, t6, t8)
	f.ledger.Costs = append(f.ledger.Costs, lcost("T5", "USD", 100), lcost("T6", "USD", 900))
	f.ledger.Awaiting = []engagemententity.BudgetLedgerAwaiting{
		{AllocationID: "A1", BudgetLineID: &one, Country: sp("Germany"), StartDate: "2027-07-01", Status: "Pending"},
		{AllocationID: "A2", BudgetLineID: &one, Country: sp("Germany"), StartDate: "2027-07-02",
			Status: "PendingLeadership"},
	}
	svc := newBudgetSvc(f, &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
	sum, err := svc.Summary(context.Background(), budgetPerms(1), 2027)
	if err != nil {
		t.Fatal(err)
	}
	eu := sum.Lines[0]
	// The typical median moves with the extra costed trips; read it from the preview of the sample.
	typ, _ := svc.typical(context.Background())
	usd, _, _ := typ.forCountry("germany")
	want := dashboardRound((usd) + (usd - 100) + 0 + usd) // T3, T5, T6 (floored), T8
	if eu.UpcomingUSD != want || eu.OpenTripsWithoutCost != 3 {
		t.Errorf("upcoming = %v (open %d), want %v from typical %v", eu.UpcomingUSD, eu.OpenTripsWithoutCost, want, usd)
	}
	if eu.AwaitingApprovalCount != 2 || eu.AwaitingApprovalUSD != dashboardRound(2*usd) {
		t.Errorf("awaiting = %d / %v, want 2 / %v", eu.AwaitingApprovalCount, eu.AwaitingApprovalUSD, 2*usd)
	}
	if eu.LeftUSD != dashboardRound(10000-eu.SpentUSD-eu.UpcomingUSD) {
		t.Errorf("left must not subtract awaiting: %+v", eu)
	}
	if sum.Totals.AwaitingApprovalCount != 2 {
		t.Errorf("totals = %+v", sum.Totals)
	}
}

func TestBudgetSummary_UnresolvedRatesArePendingAndNotCached(t *testing.T) {
	f := summaryFake()
	rates := &budgetRates{fail: true}
	svc := newBudgetSvc(f, rates, &allocFakeSender{}, time.Minute)
	sum, err := svc.Summary(context.Background(), budgetPerms(1), 2027)
	if err != nil {
		t.Fatal(err)
	}
	if !sum.RatesPending || sum.Unconverted.Count != 1 || len(sum.Unconverted.Currencies) != 1 || sum.Unconverted.Currencies[0] != "LKR" || sum.Lines[0].SpentUSD != 1000 {
		t.Errorf("summary = %+v", sum)
	}
	svc.wait()
	calls := f.ledgerCalls
	if _, err := svc.Summary(context.Background(), budgetPerms(1), 2027); err != nil || f.ledgerCalls == calls {
		t.Error("a pending summary must not be cached")
	}
	// Without any converter nothing can be fetched: the LKR cost is reported
	// as unconverted, not pending.
	svc = newBudgetSvc(summaryFake(), nil, &allocFakeSender{}, time.Minute)
	if sum, _ = svc.Summary(context.Background(), budgetPerms(1), 2027); sum.RatesPending || sum.Unconverted.Count != 1 {
		t.Errorf("no converter: %+v", sum)
	}
}

// A blank currency, or one NetSuite has no rate for, never arrives: the
// summary reports it as unconverted and is cached as usual.
func TestBudgetSummary_UnconvertibleRowsDoNotMarkPending(t *testing.T) {
	f := summaryFake()
	f.ledger.Costs = []engagemententity.BudgetLedgerCost{lcost("T1", "USD", 1000), lcost("T1", "", 40),
		lcost("T1", "XYZ", 5)}
	rates := &budgetRates{rate: 0} // answers, but with no usable USD rate
	svc := newBudgetSvc(f, rates, &allocFakeSender{}, time.Minute)
	sum, err := svc.Summary(context.Background(), budgetPerms(1), 2027)
	if err != nil {
		t.Fatal(err)
	}
	if sum.RatesPending || sum.Unconverted.Count != 2 || sum.Lines[0].SpentUSD != 1000 {
		t.Fatalf("summary = %+v", sum)
	}
	svc.wait()
	calls := f.ledgerCalls
	if _, err := svc.Summary(context.Background(), budgetPerms(1), 2027); err != nil || f.ledgerCalls != calls {
		t.Errorf("an unconvertible summary should be cached: %v %d %d", err, f.ledgerCalls, calls)
	}
	typ, err := svc.typical(context.Background())
	if err != nil || typ.pending {
		t.Errorf("typical pending = %+v %v", typ, err)
	}
}

// While rates are being fetched the last summary is served, not rebuilt.
func TestBudgetSummary_ServesTheLastSummaryWhileRatesWarm(t *testing.T) {
	f := summaryFake()
	rates := &budgetRates{fail: true}
	svc := newBudgetSvc(f, rates, &allocFakeSender{}, time.Minute)
	svc.held.summary.set("2027", &domain.BudgetSummary{Year: 2027, RatesPending: true})
	calls := f.ledgerCalls
	sum, err := svc.Summary(context.Background(), budgetPerms(1), 2027)
	if err != nil || !sum.RatesPending || f.ledgerCalls != calls {
		t.Errorf("held summary not served: %+v %v %d %d", sum, err, f.ledgerCalls, calls)
	}
	// A write drops it.
	svc.dropCache()
	if sum, _ = svc.Summary(context.Background(), budgetPerms(1), 2027); len(sum.Lines) == 0 || f.ledgerCalls == calls {
		t.Errorf("held summary kept after a write: %+v", sum)
	}
	svc.wait()
	// After the warm-up the hold is gone, so a pending build sets it once and
	// the next call finds the rates cached.
	if _, ok := svc.held.summary.get("2027"); ok {
		t.Error("hold should end with the warm-up")
	}
}

// Card and claim rows may spell the job number in another case.
func TestBudgetSummary_CostsMatchTheTripJobNumberIgnoringCase(t *testing.T) {
	f := summaryFake()
	f.ledger.Costs = []engagemententity.BudgetLedgerCost{lcost(" t1 ", "USD", 700)}
	svc := newBudgetSvc(f, &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
	sum, err := svc.Summary(context.Background(), budgetPerms(1), 2027)
	if err != nil || sum.Lines[0].SpentUSD != 700 {
		t.Errorf("summary = %+v %v", sum.Lines[0], err)
	}
}

func TestBudgetLines_NamesOnlyWithoutBudgetAccess(t *testing.T) {
	f := summaryFake()
	f.lines[0].HolderEmails = []string{"r@wso2.com"}
	svc := newBudgetSvc(f, nil, &allocFakeSender{}, 0)
	picker := domain.Perms{Email: "e@wso2.com", Alloc: domain.NewPrivilegeSet([]int{12}),
		Travel: domain.NewPrivilegeSet(nil)}
	ls, err := svc.Lines(context.Background(), picker, 2027, false)
	if err != nil || len(ls) == 0 {
		t.Fatalf("lines = %v %v", ls, err)
	}
	for _, l := range ls {
		if l.AmountUSD != 0 || len(l.HolderEmails) != 0 || l.UpdatedBy != nil || l.Name == "" || l.Code == "" {
			t.Errorf("picker line = %+v", l)
		}
	}
	if ls, _ = svc.Lines(context.Background(), budgetPerms(35), 2027,
		false); ls[0].AmountUSD == 0 || len(ls[0].HolderEmails) != 1 {
		t.Errorf("viewer line = %+v", ls[0])
	}
}

func TestBudgetAccessMatrix(t *testing.T) {
	both := func(a, tr []int, allocRole, travelRole bool) domain.Perms {
		p := domain.Perms{Alloc: domain.NewPrivilegeSet(a), Travel: domain.NewPrivilegeSet(tr)}
		if allocRole {
			p.AllocRoles = []string{domain.AllocationsSuperAdminGroup}
		}
		if travelRole {
			p.TravelRoles = []string{domain.TravelSuperAdminGroup + "-stg"}
		}
		return p
	}
	admin := both([]int{23}, []int{29}, true, true)
	cases := []struct {
		name        string
		p           domain.Perms
		admin, view bool
	}{
		{"admin", admin, true, true},
		{"only the allocations group", both([]int{23}, []int{29}, true, false), false, true},
		{"only the travel group", both([]int{23}, []int{29}, false, true), false, true},
		{"groups without 23", both(nil, []int{29}, true, true), false, true},
		{"groups without 29", both([]int{23}, nil, true, true), false, false},
		{"travel 35 views only", both(nil, []int{35}, false, false), false, true},
		{"travel 5 views and sets", both(nil, []int{5}, false, false), false, true},
		{"travel agents (4, 6) neither view nor set", both(nil, []int{4, 6}, false, false), false, false},
		{"travel 29 views and sets", both(nil, []int{29}, false, false), false, true},
		{"allocations 23 alone", both([]int{23}, nil, false, false), false, false},
		{"nothing", both(nil, nil, false, false), false, false},
	}
	for _, c := range cases {
		if got := budgetAdmin(c.p); got != c.admin {
			t.Errorf("%s: admin = %v", c.name, got)
		}
		if got := budgetView(c.p); got != c.view {
			t.Errorf("%s: view = %v", c.name, got)
		}
	}
	fk := summaryFake()
	fk.trips = map[string]engagemententity.BudgetTrip{"TRV-1": {JobNumber: "TRV-1"}}
	svc := newBudgetSvc(fk, nil, &allocFakeSender{}, 0)
	if _, err := svc.Summary(context.Background(), budgetPerms(29), 0); err != nil {
		t.Errorf("travel 29 summary: %v", err)
	}
	if _, err := svc.CreateLine(context.Background(), budgetPerms(29), domain.BudgetLineInput{}); !errorsIsForbidden(err) {
		t.Errorf("create without admin: %v", err)
	}
	// Retired lines are listed for the admin only.
	f := summaryFake()
	f.lines[2].Status = "Retired"
	svc = newBudgetSvc(f, nil, &allocFakeSender{}, 0)
	if ls, _ := svc.Lines(context.Background(), budgetPerms(1), 2027, true); len(ls) != 2 {
		t.Errorf("non-admin lines = %d", len(ls))
	}
	if ls, _ := svc.Lines(context.Background(), admin, 2027, true); len(ls) != 3 {
		t.Errorf("admin lines = %d", len(ls))
	}
}

func TestBudgetLineValidation(t *testing.T) {
	svc := newBudgetSvc(newBudgetFake(), nil, &allocFakeSender{}, 0)
	ok := domain.BudgetLineInput{Year: 2027, Code: "NEW_LINE", FunctionName: "Sales", SubFunction: "X", AmountUSD: 5}
	l, err := svc.CreateLine(context.Background(), budgetAdminPerms(), ok)
	if err != nil || l.Name != "Sales: X" {
		t.Fatalf("create = %+v %v", l, err)
	}
	for _, mut := range []func(*domain.BudgetLineInput){
		func(i *domain.BudgetLineInput) { i.Code = "!!!" }, func(i *domain.BudgetLineInput) { i.Year = 0 },
		func(i *domain.BudgetLineInput) { i.AmountUSD = -1 }, func(i *domain.BudgetLineInput) { i.FunctionName = " " },
		func(i *domain.BudgetLineInput) { i.HolderEmails = &[]string{"not an email"} },
	} {
		in := ok
		mut(&in)
		if _, err := svc.CreateLine(context.Background(), budgetAdminPerms(), in); !isAllocValidation(err, "") {
			t.Errorf("%+v accepted: %v", in, err)
		}
	}
	if _, err := svc.UpdateLine(context.Background(), budgetAdminPerms(), 1,
		domain.BudgetLineInput{FunctionName: "a", SubFunction: "b",
			Status: "Gone"}); !isAllocValidation(err, "Status must be Active or Retired.") {
		t.Errorf("status: %v", err)
	}
	// Holders: trimmed, lower-cased, de-duplicated, sorted, 10 at most.
	if got, err := budgetHolders(&[]string{" B@wso2.com", "a@wso2.com",
		"b@WSO2.com"}); err != nil || len(*got) != 2 || (*got)[0] != "a@wso2.com" {
		t.Errorf("holders = %v, %v", got, err)
	}
	many := []string{}
	for i := 0; i < 11; i++ {
		many = append(many, string(rune('a'+i))+"@wso2.com")
	}
	if _, err := budgetHolders(&many); err == nil {
		t.Error("11 holders accepted")
	}
	// One rule only: LINE with a code. Old kinds and unknown lines are refused.
	for _, in := range []domain.BudgetRuleInput{{RuleKind: "LINE"}, {RuleKind: "TEAM", LineCode: sp("SALES_EU")},
		{RuleKind: "REGION"},
		{RuleKind: "ENGAGEMENT"}, {RuleKind: "NONE"}, {RuleKind: "X"}, {RuleKind: "LINE", LineCode: sp("NOPE")}} {
		if _, err := svc.SaveAllocationTypeRule(context.Background(), budgetAdminPerms(), 12, in); !isAllocValidation(err,
			"") {
			t.Errorf("rule %+v accepted: %v", in, err)
		}
	}
	r, err := svc.SaveAllocationTypeRule(context.Background(), budgetAdminPerms(), 12,
		domain.BudgetRuleInput{RuleKind: "LINE", LineCode: sp("SALES_EU")})
	if err != nil || r.LineName == nil || *r.LineName != "Sales: EU" {
		t.Errorf("rule = %+v %v", r, err)
	}
	svc.wait()
	// Old kinds read as no line.
	rs, err := svc.AllocationTypeRules(context.Background())
	if err != nil || len(rs) != 2 || rs[1].RuleKind != "NONE" || rs[1].LineCode != nil {
		t.Errorf("rules = %+v %v", rs, err)
	}
}

// The preview shows the line the allocation type decides, read-only: no alternatives to pick.
func TestBudgetPreview(t *testing.T) {
	f := summaryFake()
	for i, c := range []float64{3000, 3000, 3000, 3000, 3000} {
		job := "P" + string(rune('A'+i))
		f.ledger.Trips = append(f.ledger.Trips, ltrip(job, nil, "Completed", "Germany", "2026-06-10"))
		f.ledger.Costs = append(f.ledger.Costs, lcost(job, "USD", c))
	}
	f.lines[1].HolderEmails, f.lines[1].ApprovalRequired, f.lines[1].AmountUSD = []string{"o@wso2.com"}, true, 2000 // SALES_APAC, the line of type 12
	svc := newBudgetSvc(f, &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
	q := BudgetPreviewQuery{EngagementID: "E07201", StartDate: "2027-02-01",
		EndDate: "2027-02-05", Country: "Germany"}
	pv, err := svc.Preview(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if !pv.InScope || pv.Year != 2027 || pv.Line == nil || pv.Line.LineID != 2 || len(pv.Line.HolderEmails) != 1 || pv.Line.HolderEmails[0] != "o@wso2.com" || !pv.ApprovalRequired || pv.NoLine {
		t.Fatalf("preview = %+v", pv)
	}
	if pv.TypicalCost.Basis != "country" || pv.TypicalCost.USD == nil || *pv.TypicalCost.USD != 3000 {
		t.Errorf("typical = %+v", pv.TypicalCost)
	}
	if !pv.Warning {
		t.Errorf("typical cost 3000 is over the 5000 line? left=%v", pv.Line.LeftUSD)
	}
	// A type with no line says so.
	q.AllocationTypeID = 13
	if pv, _ = svc.Preview(context.Background(), q); !pv.NoLine || pv.Line != nil {
		t.Errorf("no line: %+v", pv)
	}
	// Outside every budget year only inScope and the go-live fields are written.
	q.StartDate, q.EndDate = "2026-02-01", "2026-02-05"
	out, _ := svc.Preview(context.Background(), q)
	if b, _ := out.MarshalJSON(); string(b) != `{"inScope":false,"effectiveFrom":"2026-01-01T00:00:00Z","enforcing":true}` {
		t.Errorf("out of scope = %s", b)
	}
	if _, err := svc.Preview(context.Background(), BudgetPreviewQuery{EngagementID: "E1"}); !isAllocValidation(err, "") {
		t.Errorf("missing params: %v", err)
	}
}

func fp(v float64) *float64 { return &v }

func TestBudgetRateDate(t *testing.T) {
	today := time.Date(2027, 3, 10, 0, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{"2027-02-01": "2027-02-01", "2027-09-01": "2027-03-10", "": "2027-03-10"} {
		if got := budgetRateDate(in, today); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}

func TestRateSetUsdOn(t *testing.T) {
	rs := rateSet{{"LKR", "2027-02-01"}: 300}
	if v, ok := rs.usdOn("lkr", 600, "2027-02-01"); !ok || v != 2 {
		t.Errorf("lkr = %v %v", v, ok)
	}
	if v, ok := rs.usdOn("USD", 10.456, "x"); !ok || v != 10.46 {
		t.Errorf("usd = %v %v", v, ok)
	}
	if _, ok := rs.usdOn("EUR", 1, "2027-02-01"); ok {
		t.Error("no rate should fail")
	}
}

// A year is created only for a trip that needs it: the preview of an allocation in a year with no lines asks the
// entity to roll it over (within the bounds), a year that has lines and a year out of bounds never do, and looking
// at the summary or the lines never creates anything.
func TestBudgetPreview_CreatesAYearOnlyWhenATripNeedsIt(t *testing.T) {
	ctx := context.Background()
	f := summaryFake()
	svc := newBudgetSvc(f, &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
	svc.now = func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) }
	q := BudgetPreviewQuery{EngagementID: "E07201", StartDate: "2027-02-01",
		EndDate: "2027-02-05", Country: "Germany"}
	if pv, err := svc.Preview(ctx, q); err != nil || !pv.InScope || f.calls["EnsureBudgetYear"] != 0 {
		t.Fatalf("a year that has lines: %+v %v calls %d", pv, err, f.calls["EnsureBudgetYear"])
	}
	if _, err := svc.Summary(ctx, budgetAdminPerms(), 0); err != nil || f.calls["EnsureBudgetYear"] != 0 {
		t.Fatalf("the summary must not create a year: %v", err)
	}
	q.StartDate, q.EndDate = "2028-03-01", "2028-03-05"
	if pv, err := svc.Preview(ctx, q); err != nil || !pv.InScope || f.calls["EnsureBudgetYear"] != 1 {
		t.Fatalf("a year that needs rolling over: %+v %v calls %d", pv, err, f.calls["EnsureBudgetYear"])
	}
	for _, d := range []string{"2026-03-01", "2030-03-01"} { // before the earliest year, past the current year plus 2
		q.StartDate, q.EndDate = d, d
		if pv, err := svc.Preview(ctx, q); err != nil || pv.InScope || f.calls["EnsureBudgetYear"] != 1 {
			t.Fatalf("%s: %+v %v calls %d", d, pv, err, f.calls["EnsureBudgetYear"])
		}
	}
}

// The default year is the one holding today, else the nearest upcoming one, else the latest past one.
func TestBudgetDefaultYear(t *testing.T) {
	years := []engagemententity.BudgetYear{
		{Year: 2027, StartDate: "2027-01-01", EndDate: "2027-12-31", IsActive: true},
		{Year: 2028, StartDate: "2028-01-01", EndDate: "2028-12-31", IsActive: true},
	}
	for today, want := range map[string]int{"2026-12-02": 2027, "2027-06-15": 2027, "2028-03-01": 2028, "2030-01-01": 2028} {
		if got, ok := budgetDefaultYear(years, today); !ok || got.Year != want {
			t.Errorf("today %s: %d %v, want %d", today, got.Year, ok, want)
		}
	}
	if _, ok := budgetDefaultYear(nil, "2027-01-01"); ok {
		t.Error("no years, no default")
	}
}

func yearsOf(r domain.BudgetYearsResponse) []int {
	out := []int{}
	for _, y := range r.Years {
		out = append(out, y.Year)
	}
	return out
}

// A budget admin can start this year and next, each only when it has no lines and an earlier year has some to copy.
func TestBudgetYears_StartableOnlyForAdminsAndOnlyWhenThereIsSomethingToCopy(t *testing.T) {
	ctx := context.Background()
	at := func(f *budgetFake, now time.Time) *BudgetService {
		svc := newBudgetSvc(f, &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
		svc.now = func() time.Time { return now }
		return svc
	}
	f := summaryFake() // lines of 2027 only
	r, err := at(f, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)).Years(ctx, budgetAdminPerms())
	if err != nil || !slices.Equal(yearsOf(r), []int{2027}) || len(r.Startable) != 0 || r.Startable == nil {
		t.Fatalf("2026: %+v %v (startable is an empty array)", r, err)
	}
	svc := at(f, time.Date(2027, 12, 1, 0, 0, 0, 0, time.UTC))
	if r, _ = svc.Years(ctx, budgetAdminPerms()); !slices.Equal(r.Startable, []int{2028}) {
		t.Fatalf("2027: %+v", r)
	}
	if r, _ = svc.Years(ctx, ownerPerms("owner1@wso2.com")); len(r.Startable) != 0 || r.Startable == nil || len(r.Years) != 1 {
		t.Fatalf("a caller who is not a budget admin: %+v", r)
	}
	f2 := summaryFake()
	f2.years = append(f2.years, engagemententity.BudgetYear{Year: 2028, StartDate: "2028-01-01", EndDate: "2028-12-31", IsActive: true})
	if r, _ = at(f2, time.Date(2027, 12, 1, 0, 0, 0, 0, time.UTC)).Years(ctx, budgetAdminPerms()); len(r.Startable) != 0 {
		t.Fatalf("2028 already exists: %+v", r)
	}
}

// POST /budgets/years: 201 when it started the year, 200 when it already had lines, 400 outside the rule, 403 for others.
func TestBudgetStartYear_Outcomes(t *testing.T) {
	ctx := context.Background()
	f := summaryFake()
	svc := newBudgetSvc(f, &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
	svc.now = func() time.Time { return time.Date(2027, 12, 1, 0, 0, 0, 0, time.UTC) }
	if _, _, err := svc.StartYear(ctx, ownerPerms("owner1@wso2.com"), 2028); !isForbidden(err) {
		t.Fatalf("not a budget admin: %v", err)
	}
	if _, _, err := svc.StartYear(ctx, budgetAdminPerms(), 2030); !isAllocValidation(err, "Only this year or next year can be started.") {
		t.Fatalf("out of bounds: %v", err)
	}
	if _, _, err := svc.StartYear(ctx, budgetAdminPerms(), 2026); !isAllocValidation(err, "Only this year or next year can be started.") {
		t.Fatalf("a past year: %v", err)
	}
	if _, err := svc.Years(ctx, budgetAdminPerms()); err != nil { // warm the cache: it must be dropped by the start
		t.Fatal(err)
	}
	y, created, err := svc.StartYear(ctx, budgetAdminPerms(), 2028)
	if err != nil || !created || y.Year != 2028 || y.StartDate != "2028-01-01" || y.EndDate != "2028-12-31" || !y.IsActive {
		t.Fatalf("start 2028: %+v %v %v", y, created, err)
	}
	if ls, err := svc.lines(ctx, 2028); err != nil || len(ls) == 0 {
		t.Fatalf("the next read shows the copied lines: %v %v", ls, err)
	}
	if y, created, err = svc.StartYear(ctx, budgetAdminPerms(), 2028); err != nil || created || y.Year != 2028 {
		t.Fatalf("repeat: %+v %v %v", y, created, err)
	}
	empty := newBudgetFake() // no lines anywhere: nothing to copy from
	empty.years = nil
	svc2 := newBudgetSvc(empty, &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
	svc2.now = svc.now
	if _, _, err := svc2.StartYear(ctx, budgetAdminPerms(), 2027); !isAllocValidation(err, "There is no earlier year with budget lines to copy from.") {
		t.Fatalf("nothing to copy: %v", err)
	}
}

// A Cancelled or On Hold trip keeps what was processed on it as spent (on its line, or unassigned) and adds nothing
// upcoming, no trip to the count, and nothing to the typical cost. An entity without closedTrips behaves as before.
func TestBudgetSummary_ClosedTripsKeepOnlyTheirProcessedCosts(t *testing.T) {
	ctx := context.Background()
	base := newBudgetSvc(summaryFake(), &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
	was, err := base.Summary(ctx, budgetPerms(35), 2027)
	if err != nil {
		t.Fatal(err)
	}
	wasTyp, _ := base.typical(ctx)
	wasUSD, _, _ := wasTyp.forCountry("germany")

	f := summaryFake()
	one := 1
	f.ledger.ClosedTrips = []engagemententity.BudgetLedgerTrip{
		ltrip("C1", &one, "Cancelled", "Germany", "2027-03-01"), // a non-refundable ticket (USD 500) and LKR 3000
		ltrip("C2", nil, "On Hold", "Germany", "2027-03-02"),    // no line: unassigned
		ltrip("C3", &one, "Cancelled", "Germany", "2027-03-03"), // nothing processed: nothing at all
	}
	f.ledger.Costs = append(f.ledger.Costs, lcost("C1", "USD", 500), lcost("C1", "LKR", 3000), lcost("C2", "USD", 40))
	svc := newBudgetSvc(f, &budgetRates{rate: 300}, &allocFakeSender{}, time.Minute)
	sum, err := svc.Summary(ctx, budgetPerms(35), 2027)
	if err != nil {
		t.Fatal(err)
	}
	eu, was0 := sum.Lines[0], was.Lines[0]
	if eu.SpentUSD != was0.SpentUSD+510 || eu.UpcomingUSD != was0.UpcomingUSD || eu.Trips != was0.Trips ||
		eu.OpenTripsWithoutCost != was0.OpenTripsWithoutCost || eu.AwaitingApprovalUSD != was0.AwaitingApprovalUSD {
		t.Errorf("line = %+v, before %+v", eu, was0)
	}
	if sum.Unassigned.SpentUSD != was.Unassigned.SpentUSD+40 || sum.Unassigned.TripsWithoutLine != was.Unassigned.TripsWithoutLine {
		t.Errorf("unassigned = %+v, before %+v", sum.Unassigned, was.Unassigned)
	}
	// The typical cost is the same: the closed trips' costs are in the ledger but belong to no live trip.
	typ, _ := svc.typical(ctx)
	if usd, _, _ := typ.forCountry("germany"); usd != wasUSD {
		t.Errorf("typical = %v, was %v", usd, wasUSD)
	}
}
