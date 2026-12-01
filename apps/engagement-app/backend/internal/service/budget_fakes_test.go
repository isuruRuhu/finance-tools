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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

// budgetFake is an in-memory entity implementing section 2 of the design.
type budgetFake struct {
	engagemententity.Client
	audits      []domain.AuditEvent
	mu          sync.Mutex
	years       []engagemententity.BudgetYear
	lines       []engagemententity.BudgetLine
	rules       []engagemententity.BudgetAllocationTypeRule
	regionRules []engagemententity.BudgetRegionRule
	teamRules   []engagemententity.BudgetTeamRule
	engLine     map[string]string
	trips       map[string]engagemententity.BudgetTrip
	ledger      engagemententity.BudgetLedger
	ledgerCalls int
	needs       engagemententity.BudgetNeedsLinePage
	types       []engagemententity.AllocationType
	engagement  engagemententity.AllocationEngagement
	failLines   error
	failRules   error
	setTrip     []*int
	decisions   []engagemententity.BudgetApprovalDecision
	needsFilter engagemententity.NeedsLineFilter

	// Allocation budget decisions, as the entity keeps them.
	allocs    map[string]engagemententity.AllocationBudget
	leaders   []string
	alDecided []engagemententity.AllocationBudgetDecisionRequest
	resolved  []string
	nextJob   int
	// failYears makes BudgetYears fail (an outage or the tables-missing marker).
	failYears error
	// failResolve makes the first n resolves fail. staleOnDecide answers a decision with the 409 of an
	// allocation that changed and leaves the record restarted (NoLine), as the entity does.
	failResolve   int
	staleOnDecide bool
	// failReconcile makes the first n reconciliation calls fail with reconcileErr; unensured are the
	// confirmed allocations whose budget step was lost (the process died after the commit).
	failReconcile int
	reconcileErr  error
	unensured     []ensureTarget
	reconciles    int
	// Durable notifications as the entity keeps them: the state sequence of each row, the state whose
	// email was sent and the open claims. claimCalls counts claim calls (the notification tests assert it).
	seq        map[string]int
	notified   map[string]string
	confirmed  map[string]string
	claims     map[string]string
	claimCalls int
	// notApplying makes the fake entity report that it does not apply budgets; stateErr fails the state read.
	notApplying bool
	stateErr    error
	// expenseDown makes the ledger say the expense app could not be read.
	expenseDown bool
	// beforeGoLive makes ensure treat the allocation as older than BUDGETS_EFFECTIVE_FROM.
	beforeGoLive bool
	// calls counts the entity calls by name; claimGate, when set, blocks the notification claim until it is closed.
	calls     map[string]int
	claimGate chan struct{}
	// goLive overrides the go-live instant the fake entity reports; noTables says the budget DDL has not run.
	goLive        string
	noTables      bool
	lastReconcile engagemententity.BudgetReconcileRequest
}

// put stores a row as the entity does: its state sequence moves on every write and the row carries its
// state key and the state whose email was sent. Callers hold f.mu (or are single threaded).
func (f *budgetFake) put(a *engagemententity.AllocationBudget) {
	if f.allocs == nil {
		f.allocs = map[string]engagemententity.AllocationBudget{}
	}
	if f.seq == nil {
		f.seq, f.notified, f.claims, f.confirmed = map[string]int{}, map[string]string{}, map[string]string{}, map[string]string{}
	}
	f.seq[a.AllocationID]++
	a.StateKey = fmt.Sprintf("%s#%d", a.Status, f.seq[a.AllocationID])
	a.NotifiedKey, a.ConfirmNotifiedKey = f.notified[a.AllocationID], f.confirmed[a.AllocationID]
	f.allocs[a.AllocationID] = *a
}

// current is the stored row with what was notified so far.
func (f *budgetFake) current(id string) (engagemententity.AllocationBudget, bool) {
	a, ok := f.allocs[id]
	a.NotifiedKey, a.ConfirmNotifiedKey = f.notified[id], f.confirmed[id]
	return a, ok
}

// ensureTarget is an allocation the fake reconciliation can ensure.
type ensureTarget struct {
	ID, Traveller, Engagement, Start string
	TypeID                           int
}

func (f *budgetFake) count(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[name]++
}

func (f *budgetFake) BudgetYears(context.Context) ([]engagemententity.BudgetYear, error) {
	f.count("BudgetYears")
	return f.years, f.failYears
}

func (f *budgetFake) BudgetLines(_ context.Context, year int, _ bool) ([]engagemententity.BudgetLine, error) {
	f.count("BudgetLines")
	if f.failLines != nil {
		return nil, f.failLines
	}
	var out []engagemententity.BudgetLine
	for _, l := range f.lines {
		if l.Year == year {
			out = append(out, l)
		}
	}
	return out, nil
}

func (f *budgetFake) CreateBudgetLine(_ context.Context, in engagemententity.BudgetLineCreate) (engagemententity.BudgetLine, error) {
	l := engagemententity.BudgetLine{ID: len(f.lines) + 1, Year: in.Year, Code: in.Code, FunctionName: in.FunctionName,
		SubFunction: in.SubFunction, AmountUSD: in.AmountUSD, Status: "Active"}
	f.lines = append(f.lines, l)
	return l, nil
}

func (f *budgetFake) UpdateBudgetLine(_ context.Context, id int, in engagemententity.BudgetLineUpdate) (engagemententity.BudgetLine, error) {
	for i := range f.lines {
		if f.lines[i].ID == id {
			f.lines[i].AmountUSD, f.lines[i].Status = in.AmountUSD, in.Status
			return f.lines[i], nil
		}
	}
	return engagemententity.BudgetLine{}, &apierror.UpstreamError{Service: "e", StatusCode: 404, Msg: "not found"}
}

func (f *budgetFake) RetireBudgetLine(_ context.Context, id int, _ string) error {
	for i := range f.lines {
		if f.lines[i].ID == id {
			f.lines[i].Status = "Retired"
		}
	}
	return nil
}

func (f *budgetFake) BudgetAllocationTypeRules(context.Context) ([]engagemententity.BudgetAllocationTypeRule, error) {
	return f.rules, f.failRules
}

func (f *budgetFake) SaveBudgetAllocationTypeRule(_ context.Context, id int, in engagemententity.BudgetRuleSave) (engagemententity.BudgetAllocationTypeRule, error) {
	r := engagemententity.BudgetAllocationTypeRule{AllocationTypeID: id, RuleKind: in.RuleKind, LineCode: in.LineCode}
	f.rules = append(f.rules, r)
	return r, nil
}

func (f *budgetFake) BudgetRegionRules(context.Context) ([]engagemententity.BudgetRegionRule, error) {
	return f.regionRules, nil
}

func (f *budgetFake) BudgetTeamRules(context.Context) ([]engagemententity.BudgetTeamRule, error) {
	return f.teamRules, nil
}

func (f *budgetFake) BudgetEngagementLine(_ context.Context, id string) (*string, error) {
	if c, ok := f.engLine[id]; ok {
		return &c, nil
	}
	return nil, nil
}

func (f *budgetFake) SetBudgetEngagementLine(_ context.Context, id string, code *string, _ string) (*string, error) {
	if f.engLine == nil {
		f.engLine = map[string]string{}
	}
	if code == nil {
		delete(f.engLine, id)
	} else {
		f.engLine[id] = *code
	}
	return code, nil
}

func (f *budgetFake) BudgetTrip(_ context.Context, job string) (engagemententity.BudgetTrip, error) {
	t, ok := f.trips[job]
	if !ok {
		return t, &apierror.UpstreamError{Service: "e", StatusCode: 404, Msg: "not found"}
	}
	return t, nil
}

func (f *budgetFake) SetBudgetTrip(_ context.Context, job string, id *int, _ string) (engagemententity.BudgetTrip, error) {
	f.setTrip = append(f.setTrip, id)
	t := f.trips[job]
	changed := (t.BudgetLineID == nil) != (id == nil) || t.BudgetLineID != nil && id != nil && *t.BudgetLineID != *id
	if changed {
		// The entity starts a new approval when the line changes.
		t.ApprovalStatus, t.ApprovalReason, t.ApprovalDecidedBy = nil, nil, nil
		for _, l := range f.lines {
			if id != nil && l.ID == *id && l.ApprovalRequired && len(l.HolderEmails) > 0 {
				pending := "Pending"
				t.ApprovalStatus = &pending
			}
		}
	}
	t.JobNumber, t.BudgetLineID, t.HasRow = job, id, true
	by := "USER"
	t.ChosenBy = &by
	if f.trips == nil {
		f.trips = map[string]engagemententity.BudgetTrip{}
	}
	f.trips[job] = t
	return t, nil
}

func (f *budgetFake) BudgetNeedsLineFiltered(_ context.Context, _, _, _ int, nf engagemententity.NeedsLineFilter) (engagemententity.BudgetNeedsLinePage, error) {
	f.needsFilter = nf
	return f.needs, nil
}

func (f *budgetFake) BudgetApprovals(_ context.Context, decided bool, lineIDs []int, _, _ int) (engagemententity.BudgetNeedsLinePage, error) {
	page := engagemententity.BudgetNeedsLinePage{Items: []engagemententity.BudgetTrip{}}
	for _, t := range f.trips {
		st := ""
		if t.ApprovalStatus != nil {
			st = *t.ApprovalStatus
		}
		if (decided && (st == "Approved" || st == "Rejected") || !decided && st == "Pending") && t.BudgetLineID != nil {
			for _, id := range lineIDs {
				if id == *t.BudgetLineID {
					page.Items = append(page.Items, t)
				}
			}
			if lineIDs == nil {
				page.Items = append(page.Items, t)
			}
		}
	}
	page.Total = len(page.Items)
	return page, nil
}

// DecideBudgetApproval answers 409 unless the trip is Pending on the line, as the entity does.
func (f *budgetFake) DecideBudgetApproval(_ context.Context, job string, in engagemententity.BudgetApprovalDecision) (engagemententity.BudgetTrip, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.trips[job]
	if t.ApprovalStatus == nil || *t.ApprovalStatus != "Pending" || t.BudgetLineID == nil || *t.BudgetLineID != in.BudgetLineID {
		return t, &apierror.UpstreamError{Service: "e", StatusCode: 409, Msg: "not pending"}
	}
	f.decisions = append(f.decisions, in)
	st, by := in.Decision, in.DecidedBy
	t.ApprovalStatus, t.ApprovalDecidedBy, t.ApprovalReason = &st, &by, in.Reason
	f.trips[job] = t
	return t, nil
}

func (f *budgetFake) BudgetLedger(context.Context, string, string, bool) (engagemententity.BudgetLedger, error) {
	f.count("BudgetLedger")
	f.mu.Lock()
	f.ledgerCalls++
	f.mu.Unlock()
	l := f.ledger
	l.ExpenseAvailable = !f.expenseDown // the expense app is readable unless a test says it is not
	return l, nil
}

func (f *budgetFake) BudgetNeedsLine(context.Context, int, int, int) (engagemententity.BudgetNeedsLinePage, error) {
	return f.needs, nil
}

func (f *budgetFake) AllocationEngagement(_ context.Context, id string) (engagemententity.AllocationEngagement, error) {
	if f.engagement.ID != id {
		return engagemententity.AllocationEngagement{}, allocNotFound()
	}
	return f.engagement, nil
}

func (f *budgetFake) AllocationTypes(context.Context, engagemententity.AllocationTypeFilter) ([]engagemententity.AllocationType, error) {
	return f.types, nil
}

// budgetRates answers every currency at a fixed rate, or fails when fail is set.
type budgetRates struct {
	rate  float64
	fail  bool
	calls int
	mu    sync.Mutex
}

func (r *budgetRates) Rates(_ context.Context, base, date string) (map[string]float64, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	if r.fail {
		return nil, errors.New("down")
	}
	return map[string]float64{"USD": r.rate}, nil
}

var budgetNow = time.Date(2027, 3, 10, 9, 0, 0, 0, time.UTC)

func budgetLine(id int, code, fn, sub string, amount float64) engagemententity.BudgetLine {
	return engagemententity.BudgetLine{ID: id, Year: 2027, Code: code, FunctionName: fn, SubFunction: sub, AmountUSD: amount, Status: "Active", SortOrder: id * 10}
}

// newBudgetFake has year 2027, three lines and the seed-like rules.
func newBudgetFake() *budgetFake {
	return &budgetFake{
		years: []engagemententity.BudgetYear{{Year: 2027, StartDate: "2027-01-01", EndDate: "2027-12-31", IsActive: true}},
		lines: []engagemententity.BudgetLine{
			budgetLine(1, "SALES_EU", "Sales", "EU", 10000),
			budgetLine(2, "SALES_APAC", "Sales", "APAC", 5000),
			budgetLine(3, "GA_BOARD", "General Administration", "Board meeting travel", 0),
		},
		rules: []engagemententity.BudgetAllocationTypeRule{
			{AllocationTypeID: 12, RuleKind: "LINE", LineCode: sp("SALES_APAC")},
			{AllocationTypeID: 13, RuleKind: "REGION"},
			{AllocationTypeID: 14, RuleKind: "ENGAGEMENT"},
		},
		regionRules: []engagemententity.BudgetRegionRule{{Region: "EU", LineCode: sp("SALES_EU")}},
		engagement:  allocTestEngagement(2),
		types: []engagemententity.AllocationType{{ID: 12, AllocationTypeName: "Consulting", EngagementTypeID: 2, EngagementTypeName: "Paid"},
			{ID: 14, AllocationTypeName: "Board", EngagementTypeID: 1, EngagementTypeName: "Internal"}},
	}
}

func newBudgetSvc(f *budgetFake, rates *budgetRates, snd *allocFakeSender, ttl time.Duration) *BudgetService {
	var conv FinanceCurrencyConverter
	if rates != nil {
		conv = rates
	}
	return NewBudgetService(f, nil, snd, NewRateCache(conv, func() time.Time { return budgetNow }),
		BudgetOptions{LineRecipients: []string{"owner@example.com"}, AppBaseURL: "https://one.example", CacheTTL: ttl,
			TravelGroup: "travel@example.com", AllocationsGroup: "allocations@example.com",
			Now: func() time.Time { return budgetNow }})
}

func budgetPerms(travel ...int) domain.Perms {
	return domain.Perms{Email: "u@wso2.com", Alloc: domain.NewPrivilegeSet(nil), Travel: domain.NewPrivilegeSet(travel)}
}

func budgetAdminPerms() domain.Perms {
	return domain.Perms{Email: "admin@wso2.com", Alloc: domain.NewPrivilegeSet([]int{23, 25}), Travel: domain.NewPrivilegeSet([]int{29}),
		AllocRoles: []string{domain.AllocationsSuperAdminGroup}, TravelRoles: []string{domain.TravelSuperAdminGroup}}
}

func (f *budgetFake) RecordAuditEvent(_ context.Context, e domain.AuditEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audits = append(f.audits, e)
	return nil
}

func (f *budgetFake) addAlloc(a engagemententity.AllocationBudget) {
	f.put(&a)
}

func upstream(code int) error {
	return &apierror.UpstreamError{Service: "e", StatusCode: code, Msg: "refused"}
}

func (f *budgetFake) AllocationBudgets(_ context.Context, flt engagemententity.AllocationBudgetFilter) (engagemententity.AllocationBudgetPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	page := engagemententity.AllocationBudgetPage{Items: []engagemententity.AllocationBudget{}}
	ids := make([]string, 0, len(f.allocs))
	for id := range f.allocs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		a, _ := f.current(id)
		okStatus := len(flt.Statuses) == 0 && !flt.Decided
		for _, st := range flt.Statuses {
			okStatus = okStatus || st == a.Status
		}
		if flt.Decided && (a.Status == "Approved" || a.Status == "Rejected") {
			okStatus = true
		}
		okLine := flt.LineIDs == nil
		for _, l := range flt.LineIDs {
			okLine = okLine || a.BudgetLineID != nil && *a.BudgetLineID == l
		}
		if okStatus && okLine && (flt.AllocationTypeID == 0 || a.AllocationTypeID != nil && *a.AllocationTypeID == flt.AllocationTypeID) {
			page.Items = append(page.Items, a)
		}
	}
	page.Total = len(page.Items)
	// Real paging, with the total of the whole match.
	if flt.Limit > 0 {
		lo := min(flt.Offset, len(page.Items))
		page.Items = page.Items[lo:min(lo+flt.Limit, len(page.Items))]
	}
	return page, nil
}

func (f *budgetFake) AllocationBudget(_ context.Context, id string) (engagemententity.AllocationBudget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.current(id)
	if !ok {
		return a, upstream(404)
	}
	return a, nil
}

// DecideAllocationBudget answers 409 unless the record is in the status the stage expects on the line, as the entity does.
func (f *budgetFake) DecideAllocationBudget(_ context.Context, id string, in engagemententity.AllocationBudgetDecisionRequest) (engagemententity.AllocationBudgetDecision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.allocs[id]
	if f.staleOnDecide {
		// The entity refuses and decides the row afresh in the same transaction.
		a.Status = "Pending"
		f.put(&a)
		return engagemententity.AllocationBudgetDecision{Record: a, Created: true, Refused: "The allocation changed after the budget decision was asked for."}, nil
	}
	expect := "Pending"
	if in.Stage == "LEADERSHIP" {
		expect = "PendingLeadership"
	}
	if a.Status != expect || a.BudgetLineID == nil || *a.BudgetLineID != in.BudgetLineID {
		return engagemententity.AllocationBudgetDecision{}, upstream(409)
	}
	f.alDecided = append(f.alDecided, in)
	by := in.DecidedBy
	res := engagemententity.AllocationBudgetDecision{}
	switch {
	case in.Decision == "Rejected":
		a.Status, a.Reason = "Rejected", in.Reason
	case in.Stage == "OWNER" && in.OverBudget:
		a.Status, a.OverBudget = "PendingLeadership", true
	default:
		job := "TRV-2027-02-0001"
		a.Status, a.JobNumber = "Approved", &job
		res.JobNumber, res.TripCreated = &job, true
	}
	if in.Stage == "OWNER" {
		a.OwnerDecidedBy = &by
	} else {
		a.LeadershipDecidedBy = &by
	}
	a.Breakdown = in.Breakdown
	f.put(&a)
	res.Record = a
	return res, nil
}

func (f *budgetFake) ChangeAllocationBudgetLine(_ context.Context, id string, lineID int, _ string) (engagemententity.AllocationBudgetDecision, error) {
	return f.restart(id, lineID, "Rejected")
}

func (f *budgetFake) ResolveAllocationBudget(_ context.Context, id string, lineID int, _ string) (engagemententity.AllocationBudgetDecision, error) {
	return f.restart(id, lineID, "NoLine")
}

func (f *budgetFake) restart(id string, lineID int, from string) (engagemententity.AllocationBudgetDecision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failResolve > 0 {
		f.failResolve--
		return engagemententity.AllocationBudgetDecision{}, upstream(500)
	}
	a := f.allocs[id]
	if a.Status != from {
		return engagemententity.AllocationBudgetDecision{}, upstream(409)
	}
	f.resolved = append(f.resolved, id)
	a.BudgetLineID, a.Reason, a.OwnerDecidedBy, a.OverBudget = &lineID, nil, nil, false
	res := engagemententity.AllocationBudgetDecision{}
	a.Status = "Approved"
	for _, l := range f.lines {
		if l.ID == lineID && l.ApprovalRequired && len(l.HolderEmails) > 0 {
			a.Status = "Pending"
		}
	}
	if a.Status == "Approved" {
		job := "TRV-2027-02-0002"
		a.JobNumber = &job
		res.JobNumber, res.TripCreated = &job, true
	}
	f.put(&a)
	res.Record = a
	return res, nil
}

func (f *budgetFake) LeadershipApprovers(context.Context) ([]string, error) {
	f.count("LeadershipApprovers")
	return f.leaders, nil
}

func (f *budgetFake) SaveLeadershipApprovers(_ context.Context, e []string, _ string) ([]string, error) {
	f.leaders = e
	return e, nil
}

// ensure mirrors the entity's ensureAllocationBudget (entity/engagement-entity/internal/repository/allocation_budget_ensure.go)
// rule by rule. The cases of entity/engagement-entity/internal/repository/testdata/ensure_cases.json drive both, see
// TestFakeEnsureFollowsTheEntityCases.
func (f *budgetFake) ensure(id string, typeID int, start, traveller, engagement, country string, flag, live, fpChanged bool) *engagemententity.AllocationBudgetDecision {
	f.mu.Lock()
	defer f.mu.Unlock()
	fp := fingerprintOf(traveller, start, engagement, country, typeID)
	var year *int
	if flag {
		if y, ok := budgetYearFor(f.years, start); ok {
			year = &y.Year
		}
	}
	if f.beforeGoLive {
		year = nil // older than the go-live instant: the feature never decides it
	}
	old, has := f.allocs[id]
	if !has {
		if year == nil || live {
			return nil // nothing applies, or a live trip made elsewhere is never given a row
		}
		old = engagemententity.AllocationBudget{AllocationID: id, Status: "Withdrawn", Fingerprint: fp}
	}
	if fpChanged {
		old.Fingerprint = "inputs changed"
	}
	same := old.Fingerprint == fp
	write := func(status string, line *int, created bool) *engagemententity.AllocationBudgetDecision {
		o := old
		o.AllocationID, o.Status, o.BudgetLineID, o.Fingerprint = id, status, line, fp
		o.BudgetYear, o.AllocationTypeID, o.EngagementID, o.TravellerEmail = year, &typeID, engagement, traveller
		o.StartDate, o.EndDate, o.Country, o.AddedBy = start, start, &country, "mgr@wso2.com"
		o.OwnerDecidedBy, o.LeadershipDecidedBy, o.Reason, o.JobNumber = nil, nil, nil, nil
		d := &engagemententity.AllocationBudgetDecision{Created: created}
		if status == "Approved" {
			job := "TRV-2027-02-0001"
			o.JobNumber, d.JobNumber, d.TripCreated = &job, &job, true
		}
		if f.allocs == nil {
			f.allocs = map[string]engagemententity.AllocationBudget{}
		}
		f.put(&o)
		d.Record = o
		return d
	}
	noop := func() *engagemententity.AllocationBudgetDecision {
		old.NotifiedKey, old.ConfirmNotifiedKey = f.notified[id], f.confirmed[id]
		return &engagemententity.AllocationBudgetDecision{Record: old}
	}
	switch old.Status {
	case "Rejected":
		return noop() // final: only the snapshot follows an edit
	case "Pending", "PendingLeadership":
		if same {
			return noop()
		}
	case "Approved":
		if live {
			return noop()
		}
	}
	if live && old.Status != "Approved" {
		return noop() // a live trip no Approved row stands behind is never given a new or advanced row
	}
	if year == nil {
		return noop() // budgets off for the entity: existing rows hold, nothing new is decided
	}
	var line *engagemententity.BudgetLine
	for _, r := range f.rules {
		if r.AllocationTypeID == typeID && r.RuleKind == "LINE" {
			for i := range f.lines {
				if f.lines[i].Code == engagementVal(r.LineCode) && f.lines[i].Year == *year && f.lines[i].Status == "Active" {
					line = &f.lines[i]
				}
			}
		}
	}
	switch {
	case line == nil:
		if old.Status == "NoLine" && same {
			return noop()
		}
		return write("NoLine", nil, true)
	case line.ApprovalRequired:
		return write("Pending", &line.ID, true)
	}
	return write("Approved", &line.ID, true)
}

func (f *budgetFake) ReconcileAllocationBudgets(_ context.Context, in engagemententity.BudgetReconcileRequest) (engagemententity.BudgetReconcile, error) {
	typeID := in.AllocationTypeID
	f.mu.Lock()
	f.reconciles++
	f.lastReconcile = in
	if f.failReconcile > 0 {
		f.failReconcile--
		err := f.reconcileErr
		f.mu.Unlock()
		if err == nil {
			err = upstream(500)
		}
		return engagemententity.BudgetReconcile{}, err
	}
	targets := f.unensured
	f.unensured = nil
	ids := make([]string, 0, len(f.allocs))
	for id, a := range f.allocs {
		if a.Status == "NoLine" && (typeID == 0 || a.AllocationTypeID != nil && *a.AllocationTypeID == typeID) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	f.mu.Unlock()
	out := engagemententity.BudgetReconcile{Results: []engagemententity.AllocationBudgetDecision{}}
	for _, id := range ids {
		a := f.allocs[id]
		out.Evaluated++
		if r := f.ensure(id, *a.AllocationTypeID, a.StartDate, a.TravellerEmail, a.EngagementID, allocStr(a.Country), true, false, false); r != nil && r.Created {
			out.Results = append(out.Results, *r)
		}
	}
	if typeID == 0 {
		for _, t := range targets {
			out.Missing++
			if r := f.ensure(t.ID, t.TypeID, t.Start, t.Traveller, t.Engagement, "Sri Lanka", true, false, false); r != nil && r.Created {
				out.Results = append(out.Results, *r)
			}
		}
	}
	return out, nil
}

func (f *budgetFake) BudgetsState(context.Context) (engagemententity.BudgetsState, error) {
	if f.stateErr != nil {
		return engagemententity.BudgetsState{}, f.stateErr
	}
	from := "2026-01-01T00:00:00Z"
	if f.goLive != "" {
		from = f.goLive
	}
	if f.noTables {
		return engagemententity.BudgetsState{Enabled: true, EffectiveFrom: &from}, nil
	}
	return engagemententity.BudgetsState{Enabled: !f.notApplying, EffectiveFrom: &from, TablesPresent: true, Applying: !f.notApplying}, nil
}

func (f *budgetFake) PendingAllocationNotifications(context.Context, int) ([]engagemententity.AllocationBudget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.allocs))
	for id := range f.allocs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := []engagemententity.AllocationBudget{}
	for _, id := range ids {
		a, _ := f.current(id)
		switch a.Status {
		case "NoLine", "Pending", "PendingLeadership", "Approved", "Rejected":
			due := a.NotifiedKey != a.StateKey || a.Status == "Approved" && a.JobNumber != nil && a.ConfirmNotifiedKey != a.StateKey+":confirm"
			if due && f.claims[id] == "" {
				out = append(out, a)
			}
		}
	}
	return out, nil
}

// ClaimAllocationNotification lets one caller through per state, as the entity's conditional update does.
func (f *budgetFake) ClaimAllocationNotification(_ context.Context, id, claimID, stateKey string) (bool, error) {
	f.count("ClaimAllocationNotification")
	if f.claimGate != nil {
		<-f.claimGate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claimCalls++
	a, ok := f.current(id)
	state, sent := strings.TrimSuffix(stateKey, ":confirm"), f.notified
	if strings.HasSuffix(stateKey, ":confirm") {
		sent = f.confirmed
	}
	if !ok || a.StateKey != state || sent[id] == stateKey || f.claims[id] != "" {
		return false, nil
	}
	f.claims[id] = claimID
	return true, nil
}

func (f *budgetFake) AllocationNotificationDone(_ context.Context, id, claimID, stateKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claims[id] == claimID {
		if strings.HasSuffix(stateKey, ":confirm") {
			f.confirmed[id] = stateKey
		} else {
			f.notified[id] = stateKey
		}
		delete(f.claims, id)
	}
	return nil
}

func (f *budgetFake) ReleaseAllocationNotification(_ context.Context, id, claimID, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claims[id] == claimID {
		delete(f.claims, id)
	}
	return nil
}

// fingerprintOf is the fake's stand-in for the entity's trip fingerprint.
func fingerprintOf(traveller, start, engagement, country string, typeID int) string {
	return fmt.Sprint(strings.ToLower(traveller), start, engagement, country, typeID)
}
