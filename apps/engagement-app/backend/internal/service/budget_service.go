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
	"log/slog"
	"net/mail"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/hrentity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/email"
)

// BudgetEntityAPI is what the Travel Budgets service reads and writes in the
// Engagement Entity.
type BudgetEntityAPI interface {
	engagemententity.BudgetAPI
	engagemententity.AuditAPI
	AllocationEngagement(ctx context.Context, id string) (engagemententity.AllocationEngagement, error)
	AllocationTypes(ctx context.Context, f engagemententity.AllocationTypeFilter) ([]engagemententity.AllocationType,
		error)
}

// BudgetOptions configure the Travel Budgets service.
type BudgetOptions struct {
	// LineRecipients get the "needs a budget line" email.
	LineRecipients []string
	// DocsURL is the budget guide the webapp links to. Empty shows no link.
	DocsURL    string
	AppBaseURL string
	// TravelGroup and AllocationsGroup are the Travel Team and allocations team
	// addresses copied on a budget decision (the allocation email's groups).
	TravelGroup      string
	AllocationsGroup string
	// CacheTTL is how long the summary and reference data are kept; 0 keeps nothing.
	CacheTTL time.Duration
	// RateWarmWithin is how long the background warm-up of missing rates keeps retrying (default one minute).
	RateWarmWithin time.Duration
	Now            func() time.Time
}

// BudgetScreen is the Travel Budgets screens and settings (the handler).
type BudgetScreen interface {
	Preview(ctx context.Context, q BudgetPreviewQuery) (domain.BudgetPreview, error)
	Summary(ctx context.Context, p domain.Perms, year int) (domain.BudgetSummary, error)
	Years(ctx context.Context, p domain.Perms) (domain.BudgetYearsResponse, error)
	RequestLine(ctx context.Context, p domain.Perms, in domain.BudgetLineRequestInput) (domain.BudgetLineRequestResult, error)
	// StartYear copies the latest earlier year into a year (budget admins); created is false when it already had lines.
	StartYear(ctx context.Context, p domain.Perms, year int) (y domain.BudgetYear, created bool, err error)
	Lines(ctx context.Context, p domain.Perms, year int, includeRetired bool) ([]domain.BudgetLine, error)
	CreateLine(ctx context.Context, p domain.Perms, in domain.BudgetLineInput) (domain.BudgetLine, error)
	UpdateLine(ctx context.Context, p domain.Perms, id int, in domain.BudgetLineInput) (domain.BudgetLine, error)
	RetireLine(ctx context.Context, p domain.Perms, id int) error
	AllocationTypeRules(ctx context.Context) ([]domain.BudgetAllocationTypeRule, error)
	SaveAllocationTypeRule(ctx context.Context, p domain.Perms, allocationTypeID int,
		in domain.BudgetRuleInput) (domain.BudgetAllocationTypeRule, error)
	Approvals(ctx context.Context, p domain.Perms, decided bool, allocationID string, limit, offset int) (domain.BudgetApprovalPage, error)
	DecideAllocation(ctx context.Context, p domain.Perms, allocationID string,
		in domain.BudgetApprovalDecide) (domain.AllocationBudgetView, error)
	// Readiness lists what is missing before approval is enforced (budget admins only).
	Readiness(ctx context.Context, p domain.Perms) (domain.BudgetReadiness, error)
	LeadershipApprovers(ctx context.Context, p domain.Perms) ([]string, error)
	SaveLeadershipApprovers(ctx context.Context, p domain.Perms, emails []string) ([]string, error)
}

// TripResult is what the entity answered to a write that confirms an allocation.
type TripResult struct {
	// JobNumber is the trip created now (by the original path, or by the entity's budget step).
	JobNumber *string
	// Budget is what the entity decided for a budgeted allocation, nil when budgets did not apply.
	Budget *engagemententity.AllocationBudgetDecision
}

// BudgetHooks is what the allocation, engagement and travel services call
// when Travel Budgets are on. They hold nil when the feature is off and then
// do nothing budget related.
type BudgetHooks interface {
	// Settle runs after the entity answered an allocation write: it sends the
	// email of the state the entity just entered (once) and returns the
	// allocation's budget for the response (nil when budgets did not apply).
	// The entity decides; nothing computed here can change the outcome.
	Settle(ctx context.Context, p domain.Perms, res TripResult) *domain.AllocationBudgetView
	// RowBudget is the budget state of an allocation row that has a decision.
	RowBudget(ctx context.Context, p domain.Perms, a engagemententity.AllocationRecord) *domain.AllocationRowBudget
	// RowBudgetFunc is RowBudget for a page of rows: shared reads, one per page.
	RowBudgetFunc(ctx context.Context,
		p domain.Perms) func(a engagemententity.AllocationRecord) *domain.AllocationRowBudget
	// TripView is the budget of an existing trip for the caller, nil when none.
	TripView(ctx context.Context, p domain.Perms, jobNumber string) *domain.TripBudgetView
	// TypeLine is the line of an allocation type, nil when it has none.
	TypeLine(ctx context.Context, allocationTypeID int) *domain.EngagementBudgetLine
	// RequireLine refuses (409, reason budget_line_missing) an allocation that needs travel when budgets are
	// enforced and its allocation type has no line for the year of startDate. added is when the allocation was
	// added ("" for one being added now); one added before go-live is never refused.
	RequireLine(ctx context.Context, allocationTypeID int, startDate, added string) error
	// BudgetRejected reports whether the allocation's travel budget was rejected (final): such an allocation cannot be
	// moved back to a status that needs a trip. A failed lookup is an error, never "not rejected".
	BudgetRejected(ctx context.Context, allocationID string) (bool, error)
	// SetTripCreatedHook sets what sends the allocation's own email once its trip exists
	// (the confirmation). It is the ONLY place that email is sent for a budgeted trip, and
	// it returns an error when it could not (the state is then retried).
	SetTripCreatedHook(f func(ctx context.Context, allocationID string) error)
}

// BudgetService serves the Travel Budgets.
type BudgetService struct {
	entity BudgetEntityAPI
	people *travelPeople
	mail   email.Sender
	rates  *RateCache
	opts   BudgetOptions
	now    func() time.Time

	// ref holds lines, years and rules, summary the per-year figures. Both are
	// dropped by every budget write and by a trip being created.
	ref      *loadCache[any]
	summary  *loadCache[*domain.BudgetSummary]
	typicals *loadCache[*budgetTypical]
	// held serves the last result while its rates are being fetched, so a
	// preview does not rebuild it.
	held struct {
		summary *staleHold[*domain.BudgetSummary]
		typical *staleHold[*budgetTypical]
	}
	// bg tracks the background work (emails, rate warm-up, continuation).
	bg sync.WaitGroup
	// tripCreated runs when a decision created an allocation's trip.
	tripCreated func(ctx context.Context, allocationID string) error
	// entityApplying is what the last check of the entity's budget state found (see EntityNotApplying).
	entityApplying atomic.Int32
	// failed counts the consecutive failed sends of each notification (see unit).
	failMu sync.Mutex
	failed map[string]int
	// lineAsked is when a budget line was last requested for each allocation type (see RequestLine).
	askedMu   sync.Mutex
	lineAsked map[int]time.Time
	// stateVal is the last read of the entity's budget state (see entityState).
	stateMu  sync.Mutex
	stateVal engagemententity.BudgetsState
	stateAt  time.Time
	stateOK  bool
	// enforceSeen is whether the last successful read of the entity's state found approval enforced, so the go-live
	// log fires only when it changes from not enforced to enforced.
	enforceSeen atomic.Int32
	// mismatchOnce makes the flag mismatch error appear once.
	mismatchOnce sync.Once
	// userInfo is the owners and leadership snapshot behind /user-info.
	userInfo userInfoState
	// noTablesOnce makes the sweep say once that the budget tables are not installed.
	noTablesOnce sync.Once
}

// SetTripCreatedHook sets the callback for a trip created by a budget decision.
func (s *BudgetService) SetTripCreatedHook(f func(ctx context.Context, allocationID string) error) {
	s.tripCreated = f
}

// NewBudgetService constructs the service. hr may be nil (no traveller names,
// no team suggestions). rates may be nil (nothing in another currency than
// USD converts).
func NewBudgetService(entity BudgetEntityAPI, hr hrentity.Client, mail email.Sender, rates *RateCache,
	o BudgetOptions) *BudgetService {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	if rates == nil {
		rates = newDashboardRates(nil, now)
	}
	s := &BudgetService{entity: entity, mail: mail, rates: rates, opts: o, now: now}
	if hr != nil {
		s.people = newTravelPeople(hr)
	}
	s.ref = newLoadCache[any](64, o.CacheTTL, 4, now)
	s.summary = newLoadCache[*domain.BudgetSummary](8, o.CacheTTL, 2, now)
	s.summary.ttlFor = func(v *domain.BudgetSummary) time.Duration {
		if v.RatesPending {
			return 0 // not kept, so the next call keeps warming the rate cache
		}
		return o.CacheTTL
	}
	s.held.summary, s.held.typical = newStaleHold[*domain.BudgetSummary](), newStaleHold[*budgetTypical]()
	s.typicals = newLoadCache[*budgetTypical](2, budgetTypicalTTL, 1, now)
	s.typicals.ttlFor = func(v *budgetTypical) time.Duration {
		if v.pending {
			return 0
		}
		return budgetTypicalTTL
	}
	return s
}

var (
	_ BudgetScreen = (*BudgetService)(nil)
	_ BudgetHooks  = (*BudgetService)(nil)
)

// wait blocks until the background work (emails, rate warm-up) is done.
func (s *BudgetService) wait() { s.bg.Wait() }

// ── Access ──────────────────────────────────────────────────────────────────

// budgetAdmin is the person in both super admin groups who holds Allocations
// 23 and Travel 29: Budget Lines and the allocation type rules.
func budgetAdmin(p domain.Perms) bool {
	return bothSuperAdmins(p) && p.Alloc.Has(23) && p.Travel.Has(29)
}

// budgetView may see the summary and the Needs a Budget Line list. Travel 29
// is included: the owner picks lines from the email link.
// Travel Agents (Travel 4 and 6 only) neither see budgets nor set lines.
func budgetView(p domain.Perms) bool { return budgetAdmin(p) || p.Travel.Any(1, 5, 29, 35) }

// budgetBad is a 400 with msg.
func budgetBad(msg string) error { return &apierror.ValidationError{Msg: msg} }

// ── Reference data (cached) ─────────────────────────────────────────────────

// budgetRef loads reference data through the pod's cache.
func budgetRef[T any](ctx context.Context, s *BudgetService, key string, load func() (T, error)) (T, error) {
	v, err := s.ref.get(ctx, key, func() (any, error) { return load() })
	if err != nil {
		var zero T
		return zero, err
	}
	return v.(T), nil
}

// dropCache forgets the lines, rules and summaries after a write.
func (s *BudgetService) dropCache() {
	s.ref.clear()
	s.summary.clear()
	s.held.summary.clear()
}

// dropFigures drops what an allocation's budget state changes: the year summaries (a row that waits or is
// decided moves the awaiting and upcoming figures). The reference data (years, lines, owners, leadership,
// rules) did not change, so it stays warm and the request does not read it again.
func (s *BudgetService) dropFigures() {
	s.summary.clear()
	s.held.summary.clear()
}

// DropFigures drops the cached year summaries, for callers outside the package: the finance area calls it after an
// invoice or payment changes what a trip costs. The reference data (years, lines, owners, leadership, rules) did not
// change, so it stays warm.
func (s *BudgetService) DropFigures() { s.dropFigures() }

// years lists the budget years through the reference cache.
func (s *BudgetService) years(ctx context.Context) ([]engagemententity.BudgetYear, error) {
	return budgetRef(ctx, s, "years", func() ([]engagemententity.BudgetYear, error) { return s.entity.BudgetYears(ctx) })
}

// lines are every line of the year, retired ones too.
func (s *BudgetService) lines(ctx context.Context, year int) ([]engagemententity.BudgetLine, error) {
	return budgetRef(ctx, s, fmt.Sprint("lines:", year), func() ([]engagemententity.BudgetLine, error) {
		return s.entity.BudgetLines(ctx, year, true)
	})
}

// typeRules maps each allocation type to its line rule through the reference cache.
func (s *BudgetService) typeRules(ctx context.Context) (map[int]budgetRule, error) {
	return budgetRef(ctx, s, "type-rules", func() (map[int]budgetRule, error) {
		rs, err := s.entity.BudgetAllocationTypeRules(ctx)
		if err != nil {
			return nil, err
		}
		m := make(map[int]budgetRule, len(rs))
		for _, r := range rs {
			m[r.AllocationTypeID] = budgetRule{Kind: r.RuleKind, LineCode: engagementVal(r.LineCode)}
		}
		return m, nil
	})
}

// Years lists the years that have lines and, for a budget admin, the years that can be started now: this year and
// next, each only when it has no lines and an earlier year has lines to copy from.
func (s *BudgetService) Years(ctx context.Context, p domain.Perms) (domain.BudgetYearsResponse, error) {
	years, err := s.years(ctx)
	if err != nil {
		return domain.BudgetYearsResponse{}, err
	}
	out := domain.BudgetYearsResponse{Years: []domain.BudgetYear{}, Startable: []int{}}
	have, earliest := map[int]bool{}, 0
	for _, y := range years {
		out.Years = append(out.Years, domain.BudgetYear(y))
		have[y.Year] = true
		if earliest == 0 || y.Year < earliest {
			earliest = y.Year
		}
	}
	if budgetAdmin(p) {
		for _, y := range s.startCandidates() {
			if !have[y] && earliest != 0 && earliest < y {
				out.Startable = append(out.Startable, y)
			}
		}
	}
	return out, nil
}

// startCandidates are the years a budget admin may start: the current UTC year and the next.
func (s *BudgetService) startCandidates() []int {
	y := s.now().UTC().Year()
	return []int{y, y + 1}
}

// StartYear starts a budget year from the latest earlier one. A year that already has lines is returned as it is
// (created false); a year that cannot be started is a 400.
func (s *BudgetService) StartYear(ctx context.Context, p domain.Perms, year int) (domain.BudgetYear, bool, error) {
	none := domain.BudgetYear{}
	if !budgetAdmin(p) {
		return none, false, engagementForbidden()
	}
	find := func() (domain.BudgetYearsResponse, domain.BudgetYear, bool, error) {
		r, err := s.Years(ctx, p)
		for _, y := range r.Years {
			if y.Year == year {
				return r, y, true, err
			}
		}
		return r, none, false, err
	}
	r, y, ok, err := find()
	if err != nil || ok {
		return y, false, err
	}
	if !slices.Contains(s.startCandidates(), year) {
		return none, false, budgetBad("Only this year or next year can be started.")
	}
	if !slices.Contains(r.Startable, year) {
		return none, false, budgetBad("There is no earlier year with budget lines to copy from.")
	}
	if err := s.entity.EnsureBudgetYear(ctx, year); err != nil {
		return none, false, err
	}
	s.dropCache()
	if _, y, ok, err = find(); err != nil || !ok {
		if err == nil {
			err = budgetBad("There is no earlier year with budget lines to copy from.")
		}
		return none, false, err
	}
	return y, true, nil
}

// yearToEnsure is the budget year of a start date for the preview of a trip about to be allocated: its calendar year
// when that is not before the earliest year that has lines and not after the current UTC year plus 2 (the bounds of
// the entity's roll-over, which creates the year when a trip needs it).
func (s *BudgetService) yearToEnsure(years []engagemententity.BudgetYear, date string) (int, bool) {
	y, err := strconv.Atoi(date[:min(4, len(date))])
	if err != nil || len(years) == 0 || y > s.now().UTC().Year()+2 {
		return 0, false
	}
	for _, x := range years {
		if x.Year <= y {
			return y, true
		}
	}
	return 0, false
}

// ensureYear asks the entity to create a year that has no lines yet (a no-op for one that has), and forgets what
// was cached about years and lines when it may have.
func (s *BudgetService) ensureYear(ctx context.Context, year int) error {
	if ls, err := s.lines(ctx, year); err != nil || len(ls) > 0 {
		return err
	}
	if err := s.entity.EnsureBudgetYear(ctx, year); err != nil {
		return err
	}
	s.dropCache()
	return nil
}

// budgetYearFor is the active year whose bounds hold date.
func budgetYearFor(years []engagemententity.BudgetYear, date string) (engagemententity.BudgetYear, bool) {
	for _, y := range years {
		if y.IsActive && y.StartDate <= date && date <= y.EndDate {
			return y, true
		}
	}
	return engagemententity.BudgetYear{}, false
}

// budgetDefaultYear is the year holding today, else the nearest upcoming year, else the latest past one.
func budgetDefaultYear(years []engagemententity.BudgetYear, today string) (engagemententity.BudgetYear, bool) {
	if y, ok := budgetYearFor(years, today); ok {
		return y, true
	}
	var next, last engagemententity.BudgetYear
	haveNext, haveLast := false, false
	for _, y := range years {
		if y.StartDate > today && (!haveNext || y.Year < next.Year) {
			next, haveNext = y, true
		}
		if !haveLast || y.Year > last.Year {
			last, haveLast = y, true
		}
	}
	if haveNext {
		return next, true
	}
	return last, haveLast
}

// pickYear resolves a requested year (0 is the default year).
func (s *BudgetService) pickYear(ctx context.Context, year int) (engagemententity.BudgetYear, error) {
	years, err := s.years(ctx)
	if err != nil {
		return engagemententity.BudgetYear{}, err
	}
	if year == 0 {
		if y, ok := budgetDefaultYear(years, s.now().UTC().Format(dashboardDateLayout)); ok {
			return y, nil
		}
		return engagemententity.BudgetYear{}, &apierror.NotFoundError{Msg: "No budget year is set up yet."}
	}
	for _, y := range years {
		if y.Year == year {
			return y, nil
		}
	}
	return engagemententity.BudgetYear{}, &apierror.NotFoundError{Msg: "That budget year was not found."}
}

// domainLine converts an entity line to the screen's type with its approval requirement.
func (s *BudgetService) domainLine(ctx context.Context, l engagemententity.BudgetLine) domain.BudgetLine {
	return domain.BudgetLine{ID: l.ID, Year: l.Year, Code: l.Code, FunctionName: l.FunctionName,
		SubFunction: l.SubFunction,
		Name:        budgetLineName(l), HolderEmails: budgetEmails(l.HolderEmails), AmountUSD: l.AmountUSD,
		ApprovalRequired: requiresApproval(l), Status: l.Status, SortOrder: l.SortOrder, UpdatedBy: l.UpdatedBy, UpdatedAt: l.UpdatedAt}
}

// budgetEmails is never nil, so JSON carries [] and not null.
func budgetEmails(e []string) []string {
	if e == nil {
		return []string{}
	}
	return e
}

// ── Lines and rules (settings) ──────────────────────────────────────────────

// Lines lists a year's lines for the pickers and the Settings tab. Retired
// lines are for the budget admin only; amounts and holders only for people who
// may view or set budget lines.
func (s *BudgetService) Lines(ctx context.Context, p domain.Perms, year int,
	includeRetired bool) ([]domain.BudgetLine, error) {
	y, err := s.pickYear(ctx, year)
	if err != nil {
		if year == 0 {
			var nf *apierror.NotFoundError
			if errors.As(err, &nf) {
				return []domain.BudgetLine{}, nil
			}
		}
		return nil, err
	}
	ls, err := s.lines(ctx, y.Year)
	if err != nil {
		return nil, err
	}
	includeRetired = includeRetired && budgetAdmin(p)
	full := budgetView(p)
	out := make([]domain.BudgetLine, 0, len(ls))
	for _, l := range ls {
		if l.Status != domain.BudgetLineActive && !includeRetired {
			continue
		}
		d := s.domainLine(ctx, l)
		if !full {
			// The picker only needs names: no amounts or holders (holderEmails stays empty).
			d = domain.BudgetLine{ID: d.ID, Year: d.Year, Code: d.Code, FunctionName: d.FunctionName,
				SubFunction: d.SubFunction, Name: d.Name, HolderEmails: []string{}, Status: d.Status, SortOrder: d.SortOrder}
		}
		out = append(out, d)
	}
	return out, nil
}

var (
	budgetCodeRE    = regexp.MustCompile(`^[A-Z0-9_]{1,40}$`)
	budgetNonCodeRE = regexp.MustCompile(`[^A-Z0-9]+`)
)

// budgetNormCode turns a code the settings form derived from the function
// and name ("Sales APAC", "sales-apac") into the stored form (SALES_APAC).
func budgetNormCode(c string) string {
	c = strings.Trim(budgetNonCodeRE.ReplaceAllString(strings.ToUpper(strings.TrimSpace(c)), "_"), "_")
	if len(c) > 40 {
		c = strings.Trim(c[:40], "_")
	}
	return c
}

// budgetCheckLine validates a line body. Year and code only count on create.
func budgetCheckLine(in domain.BudgetLineInput, create bool) error {
	if create {
		if in.Year <= 0 {
			return budgetBad("Choose the budget year.")
		}
		if !budgetCodeRE.MatchString(in.Code) {
			return budgetBad("The line code can have 1 to 40 capital letters, digits or underscores.")
		}
	} else if in.Status != domain.BudgetLineActive && in.Status != domain.BudgetLineRetired {
		return budgetBad("Status must be Active or Retired.")
	}
	switch {
	case strings.TrimSpace(in.FunctionName) == "":
		return budgetBad("Add the function.")
	case len([]rune(in.FunctionName)) > 100:
		return budgetBad("The function can have at most 100 characters.")
	case strings.TrimSpace(in.SubFunction) == "":
		return budgetBad("Add the budget line.")
	case len([]rune(in.SubFunction)) > 150:
		return budgetBad("The budget line can have at most 150 characters.")
	case in.AmountUSD < 0:
		return budgetBad("The budget must be 0 or more.")
	case in.AmountUSD > 1e11:
		return budgetBad("The budget can be at most 100 billion USD.")
	}
	return nil
}

// budgetHolders trims, lower-cases and de-duplicates the holder emails and
// checks them; nil (not sent) stays nil.
func budgetHolders(in *[]string) (*[]string, error) {
	if in == nil {
		return nil, nil
	}
	out, err := budgetEmailList(*in, 10, "Every budget holder must have a valid email address.",
		"A budget line can have at most 10 holders.")
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// budgetEmailList trims, lower-cases, de-duplicates, validates and sorts a list of addresses.
func budgetEmailList(in []string, max int, invalidMsg, tooManyMsg string) ([]string, error) {
	seen := map[string]bool{}
	out := []string{}
	for _, raw := range in {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" || seen[e] {
			continue
		}
		if a, err := mail.ParseAddress(e); err != nil || a.Address != e || len(e) > 255 {
			return nil, budgetBad(invalidMsg)
		}
		seen[e] = true
		out = append(out, e)
	}
	if len(out) > max {
		return nil, budgetBad(tooManyMsg)
	}
	sort.Strings(out)
	return out, nil
}

// CreateLine validates and creates a budget line (super admins of both apps only).
func (s *BudgetService) CreateLine(ctx context.Context, p domain.Perms, in domain.BudgetLineInput) (domain.BudgetLine,
	error) {
	if !budgetAdmin(p) {
		return domain.BudgetLine{}, engagementForbidden()
	}
	in.FunctionName, in.SubFunction = strings.TrimSpace(in.FunctionName), strings.TrimSpace(in.SubFunction)
	in.Code = budgetNormCode(in.Code)
	if err := budgetCheckLine(in, true); err != nil {
		return domain.BudgetLine{}, err
	}
	holders, err := budgetHolders(in.HolderEmails)
	if err != nil {
		return domain.BudgetLine{}, err
	}
	owners, required := 0, in.ApprovalRequired != nil && *in.ApprovalRequired
	if holders != nil {
		owners = len(*holders)
	}
	if err := checkApprovalOwners(required, owners, false); err != nil {
		return domain.BudgetLine{}, err
	}
	l, err := s.entity.CreateBudgetLine(ctx, engagemententity.BudgetLineCreate{Year: in.Year, Code: in.Code,
		FunctionName: in.FunctionName, SubFunction: in.SubFunction, HolderEmails: holders, ApprovalRequired: in.ApprovalRequired,
		AmountUSD: in.AmountUSD, SortOrder: in.SortOrder, CreatedBy: p.Email})
	if err != nil {
		return domain.BudgetLine{}, err
	}
	s.dropCache()
	return s.domainLine(ctx, l), nil
}

// UpdateLine validates and saves a line's amount, status, owners and approval switch (super admins of both apps only).
func (s *BudgetService) UpdateLine(ctx context.Context, p domain.Perms, id int,
	in domain.BudgetLineInput) (domain.BudgetLine, error) {
	if !budgetAdmin(p) {
		return domain.BudgetLine{}, engagementForbidden()
	}
	in.FunctionName, in.SubFunction = strings.TrimSpace(in.FunctionName), strings.TrimSpace(in.SubFunction)
	if err := budgetCheckLine(in, false); err != nil {
		return domain.BudgetLine{}, err
	}
	holders, err := budgetHolders(in.HolderEmails)
	if err != nil {
		return domain.BudgetLine{}, err
	}
	// The line as it will be: the owners and switch sent, else the ones it has.
	lines, err := s.allLines(ctx)
	if err != nil {
		return domain.BudgetLine{}, err
	}
	cur := engagemententity.BudgetLine{}
	for _, l := range lines {
		if l.ID == id {
			cur = l
		}
	}
	owners, required := len(cur.HolderEmails), requiresApproval(cur)
	if holders != nil {
		owners = len(*holders)
	}
	if in.ApprovalRequired != nil {
		required = *in.ApprovalRequired
	}
	if err := checkApprovalOwners(required, owners, in.ApprovalRequired == nil && holders != nil); err != nil {
		return domain.BudgetLine{}, err
	}
	l, err := s.entity.UpdateBudgetLine(ctx, id, engagemententity.BudgetLineUpdate{FunctionName: in.FunctionName,
		SubFunction: in.SubFunction, HolderEmails: holders, ApprovalRequired: in.ApprovalRequired, AmountUSD: in.AmountUSD,
		SortOrder: in.SortOrder, Status: in.Status, UpdatedBy: p.Email})
	if err != nil {
		return domain.BudgetLine{}, err
	}
	s.dropCache()
	return s.domainLine(ctx, l), nil
}

// RetireLine retires a line: trips already on it keep it.
func (s *BudgetService) RetireLine(ctx context.Context, p domain.Perms, id int) error {
	if !budgetAdmin(p) {
		return engagementForbidden()
	}
	if err := s.entity.RetireBudgetLine(ctx, id, p.Email); err != nil {
		return err
	}
	s.dropCache()
	return nil
}

// knownCode reports whether code is the code of a line of any year, and
// returns that line's name (newest year first).
func (s *BudgetService) knownCode(ctx context.Context, code string) (name string, ok bool, err error) {
	years, err := s.years(ctx)
	if err != nil {
		return "", false, err
	}
	years = append([]engagemententity.BudgetYear(nil), years...) // the cache owns the slice: sort a copy
	sort.Slice(years, func(i, j int) bool { return years[i].Year > years[j].Year })
	for _, y := range years {
		ls, err := s.lines(ctx, y.Year)
		if err != nil {
			return "", false, err
		}
		for _, l := range ls {
			if l.Code == code && l.Status == domain.BudgetLineActive {
				return budgetLineName(l), true, nil
			}
		}
	}
	return "", false, nil
}

// AllocationTypeRules lists every Active allocation type with its rule (NONE
// when it has none), for the Allocation Types settings.
func (s *BudgetService) AllocationTypeRules(ctx context.Context) ([]domain.BudgetAllocationTypeRule, error) {
	types, err := s.entity.AllocationTypes(ctx, engagemententity.AllocationTypeFilter{Status: "Active"})
	if err != nil {
		return nil, err
	}
	rules, err := s.typeRules(ctx)
	if err != nil {
		return nil, err
	}
	names := s.codeNames(ctx)
	out := make([]domain.BudgetAllocationTypeRule, 0, len(types))
	for _, t := range types {
		out = append(out,
			budgetRuleView(t.ID, t.AllocationTypeName, t.EngagementTypeID, t.EngagementTypeName, rules[t.ID], names))
	}
	return out, nil
}

// budgetRuleView converts the entity's rule of an allocation type to the screen's type.
func budgetRuleView(id int, name string, engTypeID int, engType string, r budgetRule,
	names map[string]string) domain.BudgetAllocationTypeRule {
	v := domain.BudgetAllocationTypeRule{AllocationTypeID: id, AllocationTypeName: name, EngagementTypeID: engTypeID,
		EngagementTypeName: engType, RuleKind: domain.BudgetRuleNone}
	// Only a LINE rule decides a line. The old kinds read as no line.
	if r.Kind == domain.BudgetRuleLine && r.LineCode != "" {
		v.RuleKind = domain.BudgetRuleLine
		code := r.LineCode
		v.LineCode = &code
		n := names[code]
		if n == "" {
			n = code
		}
		v.LineName = &n
	}
	return v
}

// codeNames maps line codes to names, from the default year's lines. A
// failure leaves the names empty (the code is shown instead).
func (s *BudgetService) codeNames(ctx context.Context) map[string]string {
	out := map[string]string{}
	y, err := s.pickYear(ctx, 0)
	if err != nil {
		return out
	}
	ls, err := s.lines(ctx, y.Year)
	if err != nil {
		slog.WarnContext(ctx, "budget line names not read", "err", err)
		return out
	}
	for _, l := range ls {
		out[l.Code] = budgetLineName(l)
	}
	return out
}

// SaveAllocationTypeRule saves the line rule of an allocation type, a LINE rule or none (super admins of both apps only).
func (s *BudgetService) SaveAllocationTypeRule(ctx context.Context, p domain.Perms, allocationTypeID int,
	in domain.BudgetRuleInput) (domain.BudgetAllocationTypeRule, error) {
	var none domain.BudgetAllocationTypeRule
	if !budgetAdmin(p) {
		return none, engagementForbidden()
	}
	// One rule only: the allocation type decides the line.
	if in.RuleKind == "" {
		in.RuleKind = domain.BudgetRuleLine
	}
	if in.RuleKind != domain.BudgetRuleLine {
		return none, budgetBad("The rule must be LINE: every allocation type has exactly one budget line.")
	}
	code := ""
	if in.LineCode != nil {
		code = strings.TrimSpace(*in.LineCode)
	}
	if code == "" {
		return none, budgetBad("Choose the budget line.")
	}
	_, ok, err := s.knownCode(ctx, code)
	if err != nil {
		return none, err
	}
	if !ok {
		return none, budgetBad("Choose a valid budget line.")
	}
	save := &code
	types, err := s.entity.AllocationTypes(ctx, engagemententity.AllocationTypeFilter{})
	if err != nil {
		return none, err
	}
	var typ *engagemententity.AllocationType
	for i := range types {
		if types[i].ID == allocationTypeID {
			typ = &types[i]
		}
	}
	if typ == nil {
		return none, &apierror.NotFoundError{Msg: "That allocation type was not found."}
	}
	r, err := s.entity.SaveBudgetAllocationTypeRule(ctx, allocationTypeID,
		engagemententity.BudgetRuleSave{RuleKind: in.RuleKind, LineCode: save, UpdatedBy: p.Email})
	if err != nil {
		return none, err
	}
	s.dropCache()
	// Allocations that waited for this line continue, in the background.
	s.resumeNoLine(ctx, allocationTypeID, p.Email)
	return budgetRuleView(typ.ID, typ.AllocationTypeName, typ.EngagementTypeID, typ.EngagementTypeName,
		budgetRule{Kind: r.RuleKind, LineCode: engagementVal(r.LineCode)}, s.codeNames(ctx)), nil
}

// ── Suggestion ──────────────────────────────────────────────────────────────

// budgetHR is the traveller's place in the organisation.
type budgetHR struct{ BusinessUnit, Department, Team string }

// travellerTeam reads the traveller's team from HR; nil when HR fails or does
// not know the person (the rule then finds no line).
func (s *BudgetService) travellerTeam(ctx context.Context, emailAddr string) *budgetHR {
	if s.people == nil {
		return nil
	}
	e, err := s.people.hr.Employee(ctx, strings.ToLower(strings.TrimSpace(emailAddr)))
	if err != nil {
		slog.WarnContext(ctx, "budget suggestion: HR lookup failed", "err", err)
		return nil
	}
	if e == nil {
		return nil
	}
	return &budgetHR{BusinessUnit: engagementVal(e.BusinessUnit), Department: engagementVal(e.Department),
		Team: engagementVal(e.Team)}
}

// ── Figures ─────────────────────────────────────────────────────────────────

// budgetRateDate is the date whose NetSuite rate converts a trip's costs: the
// day the trip was allocated, never later than today. To use the month-end
// rule of Travel Costs instead, return
// dashboardRateDate(rateDate[:7], today) here and nowhere else.
func budgetRateDate(rateDate string, today time.Time) string {
	d := today.UTC().Format(dashboardDateLayout)
	if len(rateDate) != len(dashboardDateLayout) || rateDate > d {
		return d
	}
	return rateDate
}

// budgetPercent is how much of a budget spent plus upcoming amounts use, in percent to one decimal.
func budgetPercent(spent, committed, budget float64) float64 {
	if budget <= 0 {
		return 0
	}
	return float64(int((spent+committed)/budget*1000+0.5)) / 10
}

// budgetAcc adds up one line.
type budgetAcc struct {
	spent, committed float64
	trips, open      int
	// awaiting is the count and the estimate of the allocations waiting for approval.
	awaiting    int
	awaitingUSD float64
	// unconverted counts the costs of the line's trips left out for want of a rate.
	unconverted int
	// pairs are the rates this line's unconverted costs are missing.
	pairs []ratePair
}

// Summary is the year's lines with spent, committed and left.
func (s *BudgetService) Summary(ctx context.Context, p domain.Perms, year int) (domain.BudgetSummary, error) {
	// Owners without the view privileges see their own lines only.
	v, err := s.yearSummary(ctx, year)
	if err != nil {
		return domain.BudgetSummary{}, err
	}
	gl := s.goLive(ctx)
	if budgetView(p) {
		out := *v
		out.BudgetGoLive = gl
		return out, nil
	}
	own, ok := ownedSummary(v, p.Email)
	if !ok {
		return domain.BudgetSummary{}, engagementForbidden()
	}
	own.BudgetGoLive = gl
	return own, nil
}

// yearSummary is the cached summary of a year (0 is the default year). The
// value is shared and read-only.
func (s *BudgetService) yearSummary(ctx context.Context, year int) (*domain.BudgetSummary, error) {
	y, err := s.pickYear(ctx, year)
	if err != nil {
		return nil, err
	}
	if v, ok := s.held.summary.get(fmt.Sprint(y.Year)); ok {
		return v, nil
	}
	return s.summary.get(ctx, fmt.Sprint(y.Year), func() (*domain.BudgetSummary, error) { return s.buildSummary(ctx, y) })
}

// buildSummary builds a year's summary, reading the lines itself.
func (s *BudgetService) buildSummary(ctx context.Context, y engagemententity.BudgetYear) (*domain.BudgetSummary,
	error) {
	return s.buildSummaryWith(ctx, y, nil)
}

// buildSummaryWith builds the year's summary. fresh (not nil) are the lines to use instead of this pod's
// cached ones: a decision reads the line's budget from the entity, never from a cache.
func (s *BudgetService) buildSummaryWith(ctx context.Context, y engagemententity.BudgetYear,
	fresh []engagemententity.BudgetLine) (*domain.BudgetSummary, error) {
	var (
		wg                       sync.WaitGroup
		lines                    []engagemententity.BudgetLine
		ledger                   engagemententity.BudgetLedger
		typ                      *budgetTypical
		lineErr, ledgErr, typErr error
	)
	goSafe(ctx, &wg, &lineErr, func() {
		if fresh != nil {
			lines = fresh
			return
		}
		lines, lineErr = s.lines(ctx, y.Year)
	})
	goSafe(ctx, &wg, &ledgErr, func() { ledger, ledgErr = s.entity.BudgetLedger(ctx, y.StartDate, y.EndDate, true) })
	goSafe(ctx, &wg, &typErr, func() { typ, typErr = s.typical(ctx) })
	var years []engagemententity.BudgetYear
	var yearErr error
	goSafe(ctx, &wg, &yearErr, func() { years, yearErr = s.years(ctx) })
	wg.Wait()
	for _, err := range []error{yearErr, lineErr, ledgErr, typErr} {
		if err != nil {
			return nil, err
		}
	}
	if ledger.Truncated {
		slog.WarnContext(ctx, "budget summary: the ledger was truncated", "year", y.Year)
	}

	today := s.now().UTC()
	// Cancelled and On Hold trips are in the ledger apart: their processed costs are spent, so they are matched
	// like live trips, but they are never upcoming or awaiting.
	tripByJob := make(map[string]engagemententity.BudgetLedgerTrip, len(ledger.Trips)+len(ledger.ClosedTrips))
	rateDate := make(map[string]string, len(ledger.Trips)+len(ledger.ClosedTrips))
	for _, t := range append(append([]engagemententity.BudgetLedgerTrip{}, ledger.Trips...), ledger.ClosedTrips...) {
		tripByJob[budgetJobKey(t.JobNumber)] = t
		rd := t.StartDate
		if t.RateDate != nil && *t.RateDate != "" {
			rd = *t.RateDate
		}
		rateDate[budgetJobKey(t.JobNumber)] = budgetRateDate(rd, today)
	}
	var pairs []ratePair
	for _, c := range ledger.Costs {
		if job := budgetJobKey(c.JobNumber); tripByJob[job].JobNumber != "" {
			pairs = append(pairs, ratePair{budgetCurrency(c.Currency), rateDate[job]})
		}
	}
	for _, u := range ledger.Unassigned {
		pairs = append(pairs, ratePair{budgetCurrency(u.Currency), dashboardRateDate(u.Month, today)})
	}
	rs, _ := s.rates.resolve(ctx, pairs)

	out := &domain.BudgetSummary{Year: y.Year, StartDate: y.StartDate, EndDate: y.EndDate,
		AsOf:             today.Format(time.RFC3339),
		ExpenseAvailable: ledger.ExpenseAvailable, Truncated: ledger.Truncated || ledger.AwaitingTruncated, Lines: []domain.BudgetSummaryLine{},
		Unconverted: domain.BudgetUnconverted{Currencies: []string{}}, Years: []int{}}
	for _, yr := range years {
		out.Years = append(out.Years, yr.Year)
	}
	sort.Ints(out.Years)
	unconverted := map[string]bool{}
	unconvertedJobs := map[string]int{}
	unconvertedPairs := map[string][]ratePair{}
	skip := func(currency string) {
		out.Unconverted.Count++
		unconverted[budgetCurrency(currency)] = true
	}
	tripCost := map[string]float64{}
	hasCost := map[string]bool{}
	for _, c := range ledger.Costs {
		job := budgetJobKey(c.JobNumber)
		if tripByJob[job].JobNumber == "" {
			continue
		}
		hasCost[job] = true
		usd, ok := rs.usdOn(c.Currency, c.Amount, rateDate[job])
		if !ok {
			skip(c.Currency)
			unconvertedJobs[job]++
			unconvertedPairs[job] = append(unconvertedPairs[job], ratePair{budgetCurrency(c.Currency), rateDate[job]})
			continue
		}
		tripCost[job] += usd
	}
	noTrip := 0.0
	for _, u := range ledger.Unassigned {
		usd, ok := rs.usdOn(u.Currency, u.Amount, dashboardRateDate(u.Month, today))
		if !ok {
			skip(u.Currency)
			continue
		}
		noTrip += usd
	}

	lineByID := make(map[int]engagemententity.BudgetLine, len(lines))
	acc := make(map[int]*budgetAcc, len(lines))
	for _, l := range lines {
		lineByID[l.ID] = l
		acc[l.ID] = &budgetAcc{}
	}
	// Spent is what is processed. Upcoming is what an approved trip is still
	// expected to cost: the typical cost of its country less what is processed,
	// never below zero, until the trip is Completed. Cancelled and On Hold trips
	// (ClosedTrips) keep only their processed costs as spent. A trip still waiting for approval is not
	// upcoming: it is reported as awaiting approval.
	unassigned, withoutLine := 0.0, 0
	for _, t := range ledger.Trips {
		job := budgetJobKey(t.JobNumber)
		cost := tripCost[job]
		var a *budgetAcc
		if t.BudgetLineID != nil {
			a = acc[*t.BudgetLineID]
		}
		if a == nil {
			unassigned += cost
			withoutLine++
			continue
		}
		a.spent += cost
		a.trips++
		a.unconverted += unconvertedJobs[job]
		a.pairs = append(a.pairs, unconvertedPairs[job]...)
		if t.Status != domain.TravelStatusCompleted {
			usd, _, _ := typ.forCountry(budgetCountry(t.Country))
			if left := usd - cost; left > 0 {
				a.open++
				a.committed += left
			}
		}
	}
	// A closed trip adds what was processed on it to its line (or to the unassigned spend) and nothing else: it is
	// not counted as a trip, and nothing of it is upcoming.
	for _, t := range ledger.ClosedTrips {
		job := budgetJobKey(t.JobNumber)
		var a *budgetAcc
		if t.BudgetLineID != nil {
			a = acc[*t.BudgetLineID]
		}
		if a == nil {
			unassigned += tripCost[job]
			continue
		}
		a.spent += tripCost[job]
		a.unconverted += unconvertedJobs[job]
		a.pairs = append(a.pairs, unconvertedPairs[job]...)
	}
	for _, w := range ledger.Awaiting {
		if w.BudgetLineID == nil || acc[*w.BudgetLineID] == nil {
			continue
		}
		a := acc[*w.BudgetLineID]
		usd, _, _ := typ.forCountry(budgetCountry(w.Country))
		a.awaiting++
		a.awaitingUSD += usd
	}

	var tot budgetAcc
	totalBudget := 0.0
	for _, l := range lines {
		a := acc[l.ID]
		if l.Status != domain.BudgetLineActive && a.trips == 0 && a.spent == 0 {
			continue
		}
		spent, committed := dashboardRound(a.spent), dashboardRound(a.committed)
		out.Lines = append(out.Lines, domain.BudgetSummaryLine{LineID: l.ID, Code: l.Code, FunctionName: l.FunctionName,
			Name: l.SubFunction, HolderEmails: budgetEmails(l.HolderEmails), ApprovalRequired: requiresApproval(l), Status: l.Status, BudgetUSD: l.AmountUSD, SpentUSD: spent,
			UpcomingUSD: committed, AwaitingApprovalUSD: dashboardRound(a.awaitingUSD), AwaitingApprovalCount: a.awaiting,
			LeftUSD: dashboardRound(l.AmountUSD - spent - committed), UsedPercent: budgetPercent(spent, committed, l.AmountUSD),
			Trips: a.trips, OpenTripsWithoutCost: a.open, UnconvertedCount: a.unconverted,
			RatesPending: a.unconverted > 0 && s.rates.fetchable(missingPairs(a.pairs, rs))})
		totalBudget += l.AmountUSD
		tot.spent += spent
		tot.committed += committed
		tot.awaiting += a.awaiting
		tot.awaitingUSD += a.awaitingUSD
	}
	noTrip = dashboardRound(noTrip)
	out.Unassigned = domain.BudgetUnassigned{SpentUSD: dashboardRound(unassigned + noTrip),
		TripsWithoutLine: withoutLine, NoTripSpendUSD: noTrip}
	spent, committed := dashboardRound(tot.spent+out.Unassigned.SpentUSD), dashboardRound(tot.committed)
	out.Totals = domain.BudgetTotals{BudgetUSD: dashboardRound(totalBudget), SpentUSD: spent, UpcomingUSD: committed,
		AwaitingApprovalUSD: dashboardRound(tot.awaitingUSD), AwaitingApprovalCount: tot.awaiting,
		LeftUSD: dashboardRound(totalBudget - spent - committed), UsedPercent: budgetPercent(spent, committed, totalBudget)}
	for c := range unconverted {
		out.Unconverted.Currencies = append(out.Unconverted.Currencies, c)
	}
	sort.Strings(out.Unconverted.Currencies)
	// Pending only while a missing rate can still be fetched. A blank currency
	// or a rate NetSuite does not have stays in Unconverted and the summary is
	// cached as usual.
	missing := missingPairs(pairs, rs)
	out.RatesPending = out.Unconverted.Count > 0 && s.rates.fetchable(missing)
	if out.RatesPending {
		key := fmt.Sprint(y.Year)
		s.held.summary.set(key, out)
		s.warmRates(ctx, missing, func() { s.held.summary.del(key) })
	}
	return out, nil
}

// budgetJobKey is a job number as the ledger maps it: trimmed and upper-cased.
func budgetJobKey(j string) string { return strings.ToUpper(strings.TrimSpace(j)) }

// warmRates resolves the rates a response had to leave out, after it was sent,
// so the next call finds them in the cache.
// done runs after, so the caller stops serving its stale copy.
func (s *BudgetService) warmRates(ctx context.Context, missing []ratePair, done func()) {
	if len(missing) == 0 {
		done()
		return
	}
	goSafe(ctx, &s.bg, nil, func() {
		defer done()
		within := s.opts.RateWarmWithin
		if within <= 0 {
			within = time.Minute
		}
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), within)
		defer cancel()
		// settle (not a single resolve): a lookup that failed is retried once the resolver allows it, within the time.
		s.rates.settle(wctx, missing, within)
	})
}

// ── Trips ───────────────────────────────────────────────────────────────────

// viewOf builds the budget of a trip from its entity row. It is nil when no
// budget year holds the trip.
func (s *BudgetService) viewOf(ctx context.Context, tb engagemententity.BudgetTrip) *domain.TripBudgetView {
	year := tb.BudgetYear
	if year == nil && tb.StartDate != nil {
		years, err := s.years(ctx)
		if err != nil {
			slog.WarnContext(ctx, "trip budget: years not read", "err", err)
			return nil
		}
		if y, ok := budgetYearFor(years, *tb.StartDate); ok {
			year = &y.Year
		}
	}
	if year == nil {
		return nil
	}
	names := map[int]string{}
	lines, err := s.lines(ctx, *year)
	if err != nil {
		slog.WarnContext(ctx, "trip budget: lines not read", "year", *year, "err", err)
	}
	for _, l := range lines {
		names[l.ID] = budgetLineName(l)
	}
	ref := func(id *int) *domain.BudgetLineRef {
		if id == nil {
			return nil
		}
		return &domain.BudgetLineRef{LineID: *id, Name: names[*id]}
	}
	return &domain.TripBudgetView{JobNumber: tb.JobNumber, Year: year, Line: ref(tb.BudgetLineID)}
}

// TripView is the budget of a trip for people who may see or set budget lines.
func (s *BudgetService) TripView(ctx context.Context, p domain.Perms, jobNumber string) *domain.TripBudgetView {
	if !budgetView(p) {
		return nil
	}
	tb, err := s.entity.BudgetTrip(ctx, jobNumber)
	if err != nil {
		if !allocUpstreamNotFound(err) {
			slog.WarnContext(ctx, "trip budget not read", "err", err)
		}
		return nil
	}
	return s.viewOf(ctx, tb)
}
