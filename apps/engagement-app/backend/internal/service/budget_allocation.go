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
	"math"
	"net/http"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/email"
)

// The budget of an allocation. The allocation type decides the line. A trip
// (and its job number) is created only after the budget is approved: by the
// owners of the line and, when the line has nothing left, by leadership too.

// budgetTablesMissingReason is the stable `reason` field of the entity's 503 that means "the budget tables do
// not exist". Only it means "not installed"; any other failure is an error.
const budgetTablesMissingReason = "budget_tables_missing"

// budgetUnavailable: the entity says the budget tables are not there.
func budgetUnavailable(err error) bool {
	var up *apierror.UpstreamError
	return errors.As(err, &up) && up.StatusCode == http.StatusServiceUnavailable && up.Reason == budgetTablesMissingReason
}

// Settle runs after the entity answered an allocation write. The entity decided
// from its database (a trip now, Pending, NoLine, Rejected): nothing computed
// here can change that, so this only makes sure the email of the state the row is
// in goes out (exactly once: the entity's notification claim lets one sender
// through, however many pods, retries or sweeps see the state) and answers the
// allocation's budget. It returns nil when budgets did not apply.
func (s *BudgetService) Settle(ctx context.Context, p domain.Perms, res TripResult) *domain.AllocationBudgetView {
	if res.Budget == nil {
		return nil
	}
	s.dropFigures()
	s.notifyRow(ctx, res.Budget.Record)
	v := s.viewOfRecord(ctx, res.Budget.Record)
	if res.JobNumber != nil {
		v.JobNumber = *res.JobNumber
		if res.Budget.Record.OwnerDecidedBy == nil && res.Budget.Record.LeadershipDecidedBy == nil {
			v.State, v.Message = domain.BudgetStateNotRequired, ""
		}
	}
	return &v
}

// holdState maps the entity's row status to the state the screens show.
func holdState(status string) string {
	switch status {
	case engagemententity.AllocationBudgetPreparing:
		return domain.BudgetStatePreparing
	case engagemententity.AllocationBudgetNoLine:
		return domain.BudgetStateNoLine
	case engagemententity.AllocationBudgetPendingLeadership:
		return domain.BudgetStatePendingLeadership
	case engagemententity.AllocationBudgetRejected:
		return domain.BudgetStateRejected
	case engagemententity.AllocationBudgetApproved:
		return domain.BudgetStateApproved
	case engagemententity.AllocationBudgetWithdrawn:
		return domain.BudgetStateWithdrawn
	}
	return domain.BudgetStatePendingApproval
}

// stateMessage is the sentence a screen shows for a state, empty for the ones that need none.
func stateMessage(state string) string {
	switch state {
	case domain.BudgetStatePreparing:
		return "Preparing the budget check"
	case domain.BudgetStateNoLine:
		return domain.BudgetLineToBeDecided
	case domain.BudgetStatePendingApproval:
		return "Waiting for budget approval"
	case domain.BudgetStatePendingLeadership:
		return "Waiting for special approval"
	case domain.BudgetStateRejected:
		return "The travel budget was not approved"
	}
	return ""
}

// lineRecipients are told that an allocation needs a budget line: BUDGET_LINE_RECIPIENTS when set, else the Travel Team.
func (s *BudgetService) lineRecipients() []string {
	if len(s.opts.LineRecipients) > 0 || s.opts.TravelGroup == "" {
		return s.opts.LineRecipients
	}
	return []string{s.opts.TravelGroup}
}

// sendLineNeeded emails the line recipients (allocator in CC), once the caller
// holds the notification claim. No recipients is not an error: there
// is nobody to send to, and the state is then recorded as notified.
func (s *BudgetService) sendLineNeeded(ctx context.Context, trip email.BudgetLineTrip) error {
	to := s.lineRecipients()
	if len(to) == 0 {
		slog.InfoContext(ctx, "budget line email skipped: nobody to tell", "allocation", trip.AllocationID)
		return nil
	}
	if s.people != nil {
		trip.TravellerName = engagementVal(s.people.get(ctx, trip.TravellerEmail).Name)
	}
	m := email.BudgetLineNeededMessage(email.BudgetSettings{Recipients: to,
		AppBaseURL: s.opts.AppBaseURL}, trip)
	if err := s.mail.Send(ctx, m); err != nil {
		slog.ErrorContext(ctx, "budget line email not sent", "allocation", trip.AllocationID, "errType",
			fmt.Sprintf("%T", err))
		return err
	}
	return nil
}

// TypeLine is the line of an allocation type in the default year, nil when none.
func (s *BudgetService) TypeLine(ctx context.Context, allocationTypeID int) *domain.EngagementBudgetLine {
	y, err := s.pickYear(ctx, 0)
	if err != nil {
		return nil
	}
	rules, err := s.typeRules(ctx)
	if err != nil {
		return nil
	}
	lines, err := s.lines(ctx, y.Year)
	if err != nil {
		return nil
	}
	l := budgetLineOf(rules[allocationTypeID], lines)
	if l == nil {
		return nil
	}
	return &domain.EngagementBudgetLine{Code: l.Code, Name: budgetLineName(*l)}
}

// RowBudget is the budget state of an allocation row that has a decision.
func (s *BudgetService) RowBudget(ctx context.Context, p domain.Perms,
	a engagemententity.AllocationRecord) *domain.AllocationRowBudget {
	return s.RowBudgetFunc(ctx, p)(a)
}

// RowBudgetFunc returns the row budget view for a page of allocations: the lines and the leadership list are
// read once, on the first row that needs them, and every row of the page is answered from them. This is the
// one implementation of the view; every endpoint that returns allocation rows uses it.
func (s *BudgetService) RowBudgetFunc(ctx context.Context,
	p domain.Perms) func(a engagemententity.AllocationRecord) *domain.AllocationRowBudget {
	var (
		lines       []engagemententity.BudgetLine
		haveLines   bool
		leader      bool
		haveLeaders bool
	)
	return func(a engagemententity.AllocationRecord) *domain.AllocationRowBudget {
		if a.Budget == nil || a.Budget.Status == engagemententity.AllocationBudgetWithdrawn {
			return nil
		}
		v := &domain.AllocationRowBudget{State: holdState(a.Budget.Status), Year: a.Budget.BudgetYear}
		v.Message = stateMessage(v.State)
		reasonVisible := budgetView(p) || strings.EqualFold(p.Email, a.Email) || strings.EqualFold(p.Email, a.Budget.AddedBy)
		if !reasonVisible {
			if !haveLeaders {
				leader, haveLeaders = s.isLeader(ctx, p.Email), true
			}
			reasonVisible = leader
		}
		if a.Budget.BudgetLineID != nil {
			if !haveLines {
				if ls, err := s.allLines(ctx); err == nil {
					lines = ls
				}
				haveLines = true
			}
			for _, l := range lines {
				if l.ID == *a.Budget.BudgetLineID {
					if budgetView(p) {
						v.Line = &domain.BudgetLineRef{LineID: l.ID, Name: budgetLineName(l)}
					}
					reasonVisible = reasonVisible || budgetOwns(l, p.Email)
				}
			}
		}
		if reasonVisible {
			v.Reason = a.Budget.Reason
			if v.State == domain.BudgetStateRejected {
				v.DecidedBy, v.DecidedAt = a.Budget.DecidedBy, a.Budget.DecidedAt
				if st := a.Budget.RejectedStage; st != nil {
					v.Stage = map[string]string{domain.BudgetStageOwner: "owner", domain.BudgetStageLeadership: "special"}[*st]
				}
			}
		}
		return v
	}
}

// ── Figures of one decision ─────────────────────────────────────────────────

// errFiguresNotReady is the retryable answer (the shared PreparingError: 503, reason preparing, Retry-After) while the figures a decision rests
// on are not complete: nothing changes, the caller tries again.
var errFiguresNotReady = &apierror.PreparingError{Msg: "The budget figures are not complete yet (exchange rates are still being fetched or the cost ledger is too large to read in full). Nothing was changed, try again in a minute."}

// errBudgetsNotActive is the answer of a budget action while the entity has no budget tables installed.
var errBudgetsNotActive = &apierror.ConflictError{Msg: "Travel budgets are not active yet. Nothing was changed."}

// breakdown is the breakdown of a line from this pod's cached summary, for
// display (the approvals list). A decision uses freshBreakdown.
func (s *BudgetService) breakdown(ctx context.Context, year, lineID int, country *string) (*domain.BudgetBreakdown,
	error) {
	sum, err := s.yearSummary(ctx, year)
	if err != nil {
		return nil, err
	}
	return s.breakdownFrom(ctx, sum, year, lineID, country)
}

// freshBreakdown is the breakdown a decision rests on: the line's budget and the
// ledger are read from the entity now, and no shared cache is cleared or written
// (caches are dropped only after the decision succeeded).
func (s *BudgetService) freshBreakdown(ctx context.Context, year, lineID int,
	country *string) (*domain.BudgetBreakdown, error) {
	lines, err := s.entity.BudgetLines(ctx, year, true)
	if err != nil {
		return nil, err
	}
	return s.freshBreakdownWith(ctx, year, lines, lineID, country)
}

// freshBreakdownWith is freshBreakdown over lines the caller has just read (no second read of them).
func (s *BudgetService) freshBreakdownWith(ctx context.Context, year int, lines []engagemententity.BudgetLine,
	lineID int, country *string) (*domain.BudgetBreakdown, error) {
	y, err := s.pickYear(ctx, year)
	if err != nil {
		return nil, err
	}
	sum, err := s.buildSummaryWith(ctx, y, lines)
	if err != nil {
		return nil, err
	}
	return s.breakdownFrom(ctx, sum, year, lineID, country)
}

// breakdownFrom is what an approver sees and what is recorded with a decision.
// The line is over budget when nothing is left before this trip: the trip's own
// typical cost is an estimate and is shown, never counted. Incomplete figures
// never pass as "under budget": while the ledger is truncated, rates this line
// needs (or the typical cost's) are still being fetched, it answers
// errFiguresNotReady (retryable); costs in a currency with no rate at all
// cannot improve, so the line is treated as over budget and the breakdown says so.
func (s *BudgetService) breakdownFrom(ctx context.Context, sum *domain.BudgetSummary, year, lineID int,
	country *string) (*domain.BudgetBreakdown, error) {
	if sum.Truncated {
		return nil, errFiguresNotReady
	}
	if !sum.ExpenseAvailable {
		// Spent counts processed costs from the expense app. Without it the figure is too low
		// and a decision would rest on it: retryable, nothing changes.
		return nil, errFiguresNotReady
	}
	b := &domain.BudgetBreakdown{}
	found, unconverted := false, 0
	for _, l := range sum.Lines {
		if l.LineID == lineID {
			if l.RatesPending {
				return nil, errFiguresNotReady // scoped to this line: another line's pending rate does not matter
			}
			b.LineBudgetUSD, b.SpentUSD, b.UpcomingUSD, b.AwaitingApprovalUSD, b.LeftUSD =
				l.BudgetUSD, l.SpentUSD, l.UpcomingUSD, l.AwaitingApprovalUSD, l.LeftUSD
			found, unconverted = true, l.UnconvertedCount
		}
	}
	if !found {
		lines, err := s.lines(ctx, year)
		if err != nil {
			return nil, err
		}
		for _, l := range lines {
			if l.ID == lineID {
				b.LineBudgetUSD, b.LeftUSD = l.AmountUSD, l.AmountUSD
			}
		}
	}
	if typ, err := s.typical(ctx); err == nil {
		if typ.pending {
			return nil, errFiguresNotReady
		}
		if usd, basis, _ := typ.forCountry(budgetCountry(country)); basis != budgetBasisNone {
			b.TypicalCostUSD = &usd
		}
	}
	b.OverBudget = b.LeftUSD <= 0
	if unconverted > 0 {
		note := "Some costs could not be converted to USD, so the figures may be too low. Treated as over budget."
		b.IncompleteFigures, b.OverBudget, b.Note = true, true, &note
	}
	if b.OverBudget && b.TypicalCostUSD != nil && !b.IncompleteFigures {
		b.OverByUSD = *b.TypicalCostUSD - b.LeftUSD
	}
	return b, nil
}

// entityBreakdown converts the figures of a decision to the entity's type, nil when there are none.
func entityBreakdown(b *domain.BudgetBreakdown) *engagemententity.BudgetBreakdown {
	if b == nil {
		return nil
	}
	e := engagemententity.BudgetBreakdown(*b)
	return &e
}

// domainBreakdown converts the stored figures of a decision to the screen's type, nil when there are none.
func domainBreakdown(b *engagemententity.BudgetBreakdown) *domain.BudgetBreakdown {
	if b == nil {
		return nil
	}
	d := domain.BudgetBreakdown(*b)
	return &d
}

// ── Mail ────────────────────────────────────────────────────────────────────

// recordTrip is the trip an email names, from the allocation's decision record.
func (s *BudgetService) recordTrip(rec engagemententity.AllocationBudget, l engagemententity.BudgetLine,
	job string) email.BudgetApprovalTrip {
	t := email.BudgetApprovalTrip{BudgetLineTrip: email.BudgetLineTrip{JobNumber: job, AllocationID: rec.AllocationID,
		Year:           l.Year,
		TravellerEmail: rec.TravellerEmail, Country: allocStr(rec.Country), StartDate: rec.StartDate, EndDate: rec.EndDate,
		Engagement: strings.TrimSpace(rec.EngagementID + " " + allocStr(rec.CustomerName)), AllocationType: allocStr(rec.AllocationType)},
		Line: budgetLineName(l), Owners: l.HolderEmails, Allocator: rec.AddedBy, EngagementID: rec.EngagementID, Customer: allocStr(rec.CustomerName)}
	return t
}

// sendMailSync builds and sends one approval email and returns the send error.
// Nothing to send (no owner and no line recipients) is not an error.
func (s *BudgetService) sendMailSync(mctx context.Context, kind string, t email.BudgetApprovalTrip,
	bd *domain.BudgetBreakdown) error {
	if kind != email.BudgetOverApprovalNeeded && len(t.Owners) == 0 {
		// A line that requires approval but has no owner: nobody to ask, so the
		// budget line recipients are (super admins of both apps can decide).
		t.Owners = append([]string{}, s.lineRecipients()...)
		if len(t.Owners) == 0 {
			slog.WarnContext(mctx, "budget email skipped: the line has no owner and BUDGET_LINE_RECIPIENTS is empty",
				"allocation", t.AllocationID, "kind", kind)
			return nil
		}
	}
	if bd == nil && t.Year > 0 && kind != email.BudgetRejected { // a rejection shows no figures and is never held for them
		country := t.Country
		lineID, lerr := s.lineIDOf(mctx, t.Year, t.Line)
		if lerr != nil {
			slog.WarnContext(mctx, "budget email not sent: its line could not be read", "allocation", t.AllocationID, "err", lerr)
			return lerr
		}
		if lineID > 0 {
			var berr error
			if bd, berr = s.breakdown(mctx, t.Year, lineID, &country); berr != nil {
				// An approval email is not sent without its figures: the failed send is released and the sweep tries
				// again (figures that cannot be read also stop approvals, so nobody could act on it meanwhile).
				slog.WarnContext(mctx, "budget email not sent: its figures could not be read", "allocation", t.AllocationID, "err", berr)
				return berr
			}
		}
	}
	if bd != nil {
		t.BudgetUSD, t.SpentUSD, t.UpcomingUSD, t.AwaitingUSD, t.LeftUSD, t.TypicalUSD = &bd.LineBudgetUSD, &bd.SpentUSD,
			&bd.UpcomingUSD, &bd.AwaitingApprovalUSD, &bd.LeftUSD, bd.TypicalCostUSD
		t.OverBudget, t.OverByUSD = bd.OverBudget, bd.OverByUSD
		if bd.Note != nil {
			t.Note = *bd.Note
		}
	}
	if s.people != nil && t.TravellerName == "" {
		t.TravellerName = engagementVal(s.people.get(mctx, t.TravellerEmail).Name)
	}
	if t.TravellerTeam == "" {
		t.TravellerTeam = s.teamOf(mctx, t.TravellerEmail)
	}
	if t.EngagementID != "" && t.EngagementName == "" {
		if eng, err := s.entity.AllocationEngagement(mctx, t.EngagementID); err == nil {
			t.EngagementName = allocStr(eng.Title)
		}
	}
	if s.people != nil && t.AllocatedBy == "" && t.Allocator != "" {
		t.AllocatedBy = s.nameOrEmail(mctx, t.Allocator)
	}
	if s.people != nil && t.Allocator != "" {
		t.AllocatorName = engagementVal(s.people.get(mctx, t.Allocator).Name)
	}
	set := email.BudgetApprovalSettings{AppBaseURL: s.opts.AppBaseURL, TravelGroup: s.opts.TravelGroup,
		AllocationsGroup: s.opts.AllocationsGroup}
	var m email.Message
	switch kind {
	case email.BudgetApprovalNeeded:
		m = email.BudgetApprovalNeededMessage(set, t)
	case email.BudgetOverApprovalNeeded:
		m = email.BudgetOverApprovalNeededMessage(set, t)
	default:
		m = email.BudgetDecisionMessage(set, t, kind == email.BudgetApproved)
	}
	if err := s.mail.Send(mctx, m); err != nil {
		// The SMTP error may carry an address: log the kind and the allocation only.
		slog.ErrorContext(mctx, "budget email not sent", "allocation", t.AllocationID, "kind", kind, "errType",
			fmt.Sprintf("%T", err))
		return err
	}
	// The traveller is told the outcome in a message of its own, without the line's figures. It is sent after the
	// first one and its failure is only logged: returning it would make the retry send the first one twice.
	if kind == email.BudgetApproved || kind == email.BudgetRejected {
		if tm := email.BudgetDecisionTravellerMessage(set, t, kind == email.BudgetApproved); len(tm.To) > 0 &&
			!containsFold(m.To, tm.To[0]) && !containsFold(m.CC, tm.To[0]) {
			if err := s.mail.Send(mctx, tm); err != nil {
				slog.ErrorContext(mctx, "budget email to the traveller not sent", "allocation", t.AllocationID, "kind", kind,
					"errType", fmt.Sprintf("%T", err))
			}
		}
	}
	return nil
}

// lineIDOf finds a line of the year by the name emails carry. It is 0 when no line has that name, and an error when
// the lines cannot be read.
func (s *BudgetService) lineIDOf(ctx context.Context, year int, name string) (int, error) {
	lines, err := s.lines(ctx, year)
	if err != nil {
		return 0, err
	}
	for _, l := range lines {
		if budgetLineName(l) == name {
			return l.ID, nil
		}
	}
	return 0, nil
}

// ── Leadership ──────────────────────────────────────────────────────────────

// leadership returns the leadership approvers' emails through the reference cache.
func (s *BudgetService) leadership(ctx context.Context) ([]string, error) {
	return budgetRef(ctx, s, "leadership", func() ([]string, error) { return s.entity.LeadershipApprovers(ctx) })
}

// isLeader reports whether addr is a leadership approver, false when the list cannot be read.
func (s *BudgetService) isLeader(ctx context.Context, addr string) bool {
	emails, err := s.leadership(ctx)
	if err != nil {
		slog.WarnContext(ctx, "budget leadership check failed", "err", err)
		return false
	}
	for _, e := range emails {
		if strings.EqualFold(e, addr) {
			return true
		}
	}
	return false
}

// IsLeader reports whether addr is a leadership approver.
func (s *BudgetService) IsLeader(ctx context.Context, addr string) bool { return s.isLeader(ctx, addr) }

// LeadershipApprovers lists the leadership approvers, for the super admins.
func (s *BudgetService) LeadershipApprovers(ctx context.Context, p domain.Perms) ([]string, error) {
	if !budgetAdmin(p) {
		return nil, engagementForbidden()
	}
	e, err := s.leadership(ctx)
	return budgetEmails(e), err
}

// SaveLeadershipApprovers replaces the leadership approvers.
func (s *BudgetService) SaveLeadershipApprovers(ctx context.Context, p domain.Perms, emails []string) ([]string,
	error) {
	if !budgetAdmin(p) {
		return nil, engagementForbidden()
	}
	emails, err := budgetEmailList(emails, budgetLeadershipMax, "Every special approver must have a valid email address.",
		fmt.Sprintf("There can be at most %d special approvers.", budgetLeadershipMax))
	if err != nil {
		return nil, err
	}
	out, err := s.entity.SaveLeadershipApprovers(ctx, emails, p.Email)
	if err != nil {
		return nil, err
	}
	s.dropCache()
	return budgetEmails(out), nil
}

// ── Decisions ───────────────────────────────────────────────────────────────

// lineOfRecord finds the row's line among the cached lines, nil when it has none or it is unknown.
func (s *BudgetService) lineOfRecord(ctx context.Context,
	rec engagemententity.AllocationBudget) (*engagemententity.BudgetLine, error) {
	if rec.BudgetLineID == nil {
		return nil, nil
	}
	lines, err := s.allLines(ctx)
	if err != nil {
		return nil, err
	}
	for i := range lines {
		if lines[i].ID == *rec.BudgetLineID {
			return &lines[i], nil
		}
	}
	return nil, nil
}

// viewOfRecord is the budget of an allocation for the response of a decision.
func (s *BudgetService) viewOfRecord(ctx context.Context,
	rec engagemententity.AllocationBudget) domain.AllocationBudgetView {
	return s.viewOfRecordWith(ctx, rec, nil)
}

// viewOfRecordWith is viewOfRecord with the line when the caller already has it (no lookup).
func (s *BudgetService) viewOfRecordWith(ctx context.Context, rec engagemententity.AllocationBudget,
	known *engagemententity.BudgetLine) domain.AllocationBudgetView {
	v := domain.AllocationBudgetView{AllocationID: rec.AllocationID, State: holdState(rec.Status),
		Message: stateMessage(holdState(rec.Status))}
	v.Year = rec.BudgetYear
	if rec.JobNumber != nil {
		v.JobNumber = *rec.JobNumber
	}
	l := known
	if l == nil {
		l, _ = s.lineOfRecord(ctx, rec)
	}
	if l != nil {
		v.Line = &domain.BudgetLineRef{LineID: l.ID, Name: budgetLineName(*l)}
	}
	if rec.Status != engagemententity.AllocationBudgetPending && rec.Status != engagemententity.AllocationBudgetPendingLeadership &&
		rec.Status != engagemententity.AllocationBudgetNoLine {
		v.Approval = &domain.BudgetApprovalView{Status: rec.Status, Reason: rec.Reason}
		if rec.Status == engagemententity.AllocationBudgetRejected {
			v.Approval.DecidedBy = rec.OwnerDecidedBy
			if rec.LeadershipDecidedBy != nil {
				v.Approval.DecidedBy = rec.LeadershipDecidedBy
			}
		}
	}
	return v
}

// DecideAllocation records the owner's or leadership's decision on an
// allocation. The stage comes from the record. The server computes the
// breakdown at that moment and records it with the decision; a client never
// sends figures. The entity applies a decision once and refuses it when the
// allocation changed since it was asked about.
func (s *BudgetService) DecideAllocation(ctx context.Context, p domain.Perms, allocationID string,
	in domain.BudgetApprovalDecide) (domain.AllocationBudgetView, error) {
	none := domain.AllocationBudgetView{}
	decision, ok := map[string]string{"approved": domain.BudgetApprovalApproved,
		"rejected": domain.BudgetApprovalRejected}[strings.ToLower(strings.TrimSpace(in.Decision))]
	if !ok {
		return none, budgetBad("The decision must be Approved or Rejected.")
	}
	reason := strings.TrimSpace(in.Reason)
	if len([]rune(reason)) > budgetReasonMax {
		return none, budgetBad("The reason can have at most 500 characters.")
	}
	rec, err := s.entity.AllocationBudget(ctx, allocationID)
	if allocUpstreamNotFound(err) {
		return none, &apierror.NotFoundError{Msg: "No budget decision was found for allocation " + allocationID + "."}
	}
	if budgetUnavailable(err) {
		return none, errBudgetsNotActive
	}
	if err != nil {
		return none, err
	}
	notWaiting := &apierror.ConflictError{Msg: "This allocation is not waiting for a budget decision."}
	stage := ""
	switch rec.Status {
	case engagemententity.AllocationBudgetPending:
		stage = domain.BudgetStageOwner
	case engagemententity.AllocationBudgetPendingLeadership:
		stage = domain.BudgetStageLeadership
	default:
		return none, notWaiting
	}
	// Who may decide is read from the entity now, never from this pod's cache (owners and the
	// leadership list can change on another pod). Authorising touches no shared cache: they are
	// dropped only after the decision succeeded.
	if rec.BudgetYear == nil {
		return none, notWaiting
	}
	// The leadership list and the line are independent reads: they run together, and the owner stage does
	// not wait for the list at all (it is needed only for the leadership stage and the over-budget check).
	started := s.now()
	var leadersWG sync.WaitGroup
	var lr leadersRead
	goSafe(ctx, &leadersWG, &lr.err, func() { lr.emails, lr.err = s.entity.LeadershipApprovers(ctx) })
	getLeaders := func() ([]string, error) {
		leadersWG.Wait()
		return lr.emails, lr.err
	}
	lines, err := s.entity.BudgetLines(ctx, *rec.BudgetYear, true)
	if err != nil {
		return none, err
	}
	var line *engagemententity.BudgetLine
	for i := range lines {
		if rec.BudgetLineID != nil && lines[i].ID == *rec.BudgetLineID {
			line = &lines[i]
		}
	}
	if line == nil {
		return none, notWaiting
	}
	if stage == domain.BudgetStageOwner && !canDecide(p, *line) {
		return none, engagementForbidden()
	}
	if stage == domain.BudgetStageLeadership {
		leaders, lerr := getLeaders()
		if lerr != nil {
			return none, lerr
		}
		if !containsFold(leaders, p.Email) {
			return none, engagementForbidden()
		}
	}
	// The approver decides on what they were shown: a row that moved on (edited, another line) is refused.
	changed := &apierror.ConflictError{Msg: "This allocation changed. Review it again."}
	if in.StateKey != "" && in.StateKey != rec.StateKey {
		return none, changed
	}
	// Figures as they are now. A rejection never depends on them: it is recorded
	// with the breakdown when there is one and goes ahead without it otherwise.
	bd, err := s.freshBreakdownWith(ctx, *rec.BudgetYear, lines, line.ID, rec.Country)
	slog.DebugContext(ctx, "budget decision: figures read", "allocation", allocationID, "elapsed",
		s.now().Sub(started).String())
	if err != nil {
		if decision != domain.BudgetApprovalRejected {
			return none, err
		}
		slog.WarnContext(ctx, "budget rejection recorded without its breakdown", "allocation", allocationID, "err", err)
		bd = nil
	}
	d := engagemententity.AllocationBudgetDecisionRequest{Stage: stage, Decision: decision, BudgetLineID: line.ID,
		DecidedBy: p.Email, StateKey: in.StateKey,
		Breakdown: entityBreakdown(bd)}
	if reason != "" {
		d.Reason = &reason
	}
	if stage == domain.BudgetStageOwner && decision == domain.BudgetApprovalApproved && bd != nil && bd.OverBudget {
		// Nothing is left on the line: leadership must approve too. With nobody
		// to ask the approval is refused, never let through.
		leaders, lerr := getLeaders()
		if lerr != nil {
			return none, lerr
		}
		if len(leaders) == 0 {
			return none, budgetBad("This trip needs special approval because the line has nothing left, and no special approver is set yet. Contact the Travel Team.")
		}
		d.OverBudget = true
	}
	res, err := s.entity.DecideAllocationBudget(ctx, allocationID, d)
	var up *apierror.UpstreamError
	if errors.As(err, &up) && up.StatusCode == http.StatusConflict {
		return none, &apierror.ConflictError{Msg: up.Msg}
	}
	if err != nil {
		return none, err
	}
	s.dropFigures() // only now: the decision succeeded. Lines, years and owners did not change: they stay warm.
	// The state the entity left the row in has its email sent once, whoever gets there first (this
	// call, a retry or the sweep). A refused decision leaves the row decided afresh, with a state of
	// its own: its emails (the owners asked again, or even the trip's) follow the same rule.
	s.notifyRow(ctx, res.Record)
	if res.Refused != "" {
		return none, &apierror.ConflictError{Msg: res.Refused}
	}
	return s.viewOfRecordWith(ctx, res.Record, line), nil
}

// leadersRead is the answer of the leadership list read that runs beside the line read.
type leadersRead struct {
	emails []string
	err    error
}

// containsFold reports whether list holds addr, ignoring case and surrounding spaces (a stored address that was
// not cleaned still matches).
func containsFold(list []string, addr string) bool {
	addr = strings.TrimSpace(addr)
	for _, e := range list {
		if strings.EqualFold(strings.TrimSpace(e), addr) {
			return true
		}
	}
	return false
}

// ── Continuation and reconciliation ─────────────────────────────────────────

// resumeNoLine continues, in the background, the allocations of a type that
// waited for a line, now that the type has one: the entity evaluates each of
// them again from its database (and the sweep repeats it if this fails).
func (s *BudgetService) resumeNoLine(ctx context.Context, allocationTypeID int, actor string) {
	goSafe(ctx, &s.bg, nil, func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		if _, err := s.reconcileNow(rctx, allocationTypeID, actor); err != nil {
			slog.ErrorContext(rctx, "budget continuation failed: allocations still wait for their line", "type",
				allocationTypeID, "err", err.Error())
		}
	})
}

// reconcileNow asks the entity to repair what a crash or a failure left behind
// (allocationTypeID 0: everything, else only the NoLine rows of that type). The
// entity never cancels a trip here and never changes an Approved row. The emails
// of the states the pass moved allocations into are sent once each by the
// notification claim, which is also what the next sweep falls back on. The pass's
// counts are logged, every phase of them.
func (s *BudgetService) reconcileNow(ctx context.Context, allocationTypeID int,
	actor string) (engagemententity.BudgetReconcile, error) {
	res, err := s.entity.ReconcileAllocationBudgets(ctx,
		engagemententity.BudgetReconcileRequest{AllocationTypeID: allocationTypeID, UpdatedBy: actor})
	if err != nil {
		return res, err
	}
	for _, r := range res.Results {
		s.dropFigures()
		s.notifyRow(ctx, r.Record)
	}
	if res.Missing+res.Evaluated+res.Withdrawn+res.NeedsAttention+res.Failed > 0 || res.Capped || res.Aborted {
		slog.InfoContext(ctx, "budget reconciliation", "type", allocationTypeID, "missing", res.Missing, "evaluated",
			res.Evaluated,
			"withdrawn", res.Withdrawn, "needsAttention", res.NeedsAttention, "failed", res.Failed, "capped", res.Capped, "aborted", res.Aborted)
	}
	if res.Failed > 0 {
		slog.ErrorContext(ctx, "budget reconciliation: some allocations could not be handled", "failed", res.Failed)
	}
	if res.NeedsAttention > 0 {
		slog.ErrorContext(ctx,
			"budget reconciliation: approved trips of allocations that no longer qualify need a person's attention (see the entity log)", "count", res.NeedsAttention)
	}
	if res.Aborted {
		slog.ErrorContext(ctx, "budget reconciliation: the withdrawals were not made, too many orphan rows", "reason",
			res.AbortReason)
	}
	return res, nil
}

// budgetSweepActor is who the sweep acts as in the audit trail.
const budgetSweepActor = "budget-sweep"

// Sweep is the reconciliation pass: confirmed allocations that lost their
// budget step (the process died after the allocation was saved) get it, open
// rows of allocations that are gone are closed, NoLine rows whose type now has a
// line continue, and the emails nobody sent are sent. It first compares this
// backend's flag with the entity's. Safe on several pods at once.
func (s *BudgetService) Sweep(ctx context.Context) SweepResult {
	var out SweepResult
	s.RefreshUserSnapshot(ctx)
	if !s.checkEntityState(ctx) {
		return out
	}
	res, err := s.reconcileNow(ctx, 0, budgetSweepActor)
	out.Reconcile = res
	if err != nil {
		if budgetUnavailable(err) {
			// The tables are not installed: nothing to repair, say so once.
			s.noTablesOnce.Do(func() {
				slog.WarnContext(ctx,
					"budget sweep skipped: the entity's budget tables do not exist yet")
			})
			return out
		}
		slog.ErrorContext(ctx, "budget sweep failed", "err", err.Error())
	}
	n, err := s.notifyPending(ctx)
	out.EmailsSent, out.EmailsGivenUp = n.sent, n.gaveUp
	if err != nil {
		if !budgetUnavailable(err) {
			slog.ErrorContext(ctx, "budget sweep: the unsent emails could not be listed", "err", err.Error())
		}
	} else if n.sent > 0 || n.gaveUp > 0 {
		slog.InfoContext(ctx, "budget sweep emails", "sent", n.sent, "gaveUp", n.gaveUp)
	}
	return out
}

// SweepResult is what one sweep did: the entity's reconciliation counts and the emails sent or given up on.
type SweepResult struct {
	Reconcile     engagemententity.BudgetReconcile
	EmailsSent    int
	EmailsGivenUp int
}

// entityStateTTL is how long a read of the entity's budget state is reused by the screens.
const entityStateTTL = 10 * time.Minute

// entityState is the entity's budget state, read at most every entityStateTTL (the sweep forces a read). ok is
// false when it has never been read.
func (s *BudgetService) entityState(ctx context.Context, force bool) (st engagemententity.BudgetsState, ok bool,
	err error) {
	s.stateMu.Lock()
	cached, at, have := s.stateVal, s.stateAt, s.stateOK
	s.stateMu.Unlock()
	if have && !force && s.now().Sub(at) < entityStateTTL {
		return cached, true, nil
	}
	st, err = s.entity.BudgetsState(ctx)
	if err != nil {
		return cached, have, err // keep what was last known
	}
	s.stateMu.Lock()
	s.stateVal, s.stateAt, s.stateOK = st, s.now(), true
	s.stateMu.Unlock()
	return st, true, nil
}

// goLiveOf is the go-live instant of a state, nil when none.
func goLiveOf(st engagemententity.BudgetsState) *time.Time {
	if st.EffectiveFrom == nil {
		return nil
	}
	t, err := time.Parse(time.RFC3339, *st.EffectiveFrom)
	if err != nil {
		return nil
	}
	return &t
}

// goLive is what the screens need to say when approval starts: the entity's instant and whether it is
// enforced now (the clock has reached it and the entity is applying budgets).
func (s *BudgetService) goLive(ctx context.Context) domain.BudgetGoLive {
	st, ok, _ := s.entityState(ctx, false)
	if !ok || !st.Applying {
		return domain.BudgetGoLive{}
	}
	out := domain.BudgetGoLive{EffectiveFrom: st.EffectiveFrom}
	if t := goLiveOf(st); t != nil && !s.now().Before(*t) {
		out.Enforcing = true
	}
	return out
}

// checkEntityState reads the entity's budget state and compares it with this backend's flag (on, or this service
// would not run). It returns false when the sweep has nothing to do: the entity does not apply budgets, or the
// go-live instant has not been reached (no row can exist before it, so nothing is repaired and nothing is logged).
// Tables not installed yet is an expected state after a deployment ahead of the DDL: said once, at info level. An
// entity that is switched off, or cannot use its settings, while this backend is on is a misconfiguration: one error.
func (s *BudgetService) checkEntityState(ctx context.Context) bool {
	st, _, err := s.entityState(ctx, true)
	if err != nil {
		var up *apierror.UpstreamError
		if errors.As(err, &up) && up.StatusCode == http.StatusNotFound {
			s.mismatchOnce.Do(func() {
				slog.ErrorContext(ctx,
					"this backend has budgets on but the Engagement Entity does not know GET /budgets/state: deploy the entity first")
			})
			s.entityApplying.Store(stateNotApplying)
			return false
		}
		slog.WarnContext(ctx, "budget sweep: the entity's budget state could not be read", "err", err.Error())
		return true // unknown: keep what was last known and carry on (the go-live log neither fires nor resets)
	}
	switch {
	case !st.TablesPresent:
		s.enforceSeen.Store(enforceNot)
		s.entityApplying.Store(stateNotApplying)
		s.noTablesOnce.Do(func() {
			slog.InfoContext(ctx,
				"travel budgets are not installed in the entity yet (the budget DDL has not run): nothing is held and nothing is swept")
		})
		return false
	case !st.Applying:
		s.enforceSeen.Store(enforceNot)
		s.entityApplying.Store(stateNotApplying)
		s.mismatchOnce.Do(func() {
			slog.ErrorContext(ctx,
				"this backend has budgets on but the Engagement Entity is not applying them (its BUDGETS_ENABLED is false or its BUDGETS_EFFECTIVE_FROM is unusable): trips are created at once and nothing waits for approval",
				"entityEnabled", st.Enabled, "entityHasEffectiveFrom", st.EffectiveFrom != nil)
		})
		return false
	}
	s.entityApplying.Store(stateApplying)
	if t := goLiveOf(st); t != nil && s.now().Before(*t) {
		s.enforceSeen.Store(enforceNot)
		return false // before go-live: nothing exists to sweep, say nothing
	}
	// Logged when this process saw approval not enforced and now sees it enforced, not on every start past go-live.
	if s.enforceSeen.Swap(enforceYes) == enforceNot {
		s.logReadiness(ctx, "go-live")
	}
	return true
}

// What the sweep last read about enforcement; enforceUnread until the entity's state has been read.
const (
	enforceUnread int32 = iota
	enforceNot
	enforceYes
)

// Entity states as this backend last saw them.
const (
	stateUnknown int32 = iota
	stateApplying
	stateNotApplying
)

// EntityNotApplying reports whether the last check found the entity not applying
// budgets at all (switched off, or its tables missing): the screens say "not active" then.
func (s *BudgetService) EntityNotApplying() bool { return s.entityApplying.Load() == stateNotApplying }

// RunSweep runs Sweep now and then every interval until ctx ends. Each pod runs
// its own; the entity's steps are conditional, so they do not clash.
func (s *BudgetService) RunSweep(ctx context.Context, every time.Duration) {
	go func() {
		s.sweepSafely(ctx, func() { s.logReadiness(ctx, "start") })
		s.sweepSafely(ctx, func() { s.Sweep(ctx) })
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.sweepSafely(ctx, func() { s.Sweep(ctx) })
			}
		}
	}()
}

// sweepSafely runs one pass of the sweep loop and recovers from a panic, so one bad pass is logged and the loop
// goes on instead of ending the process (a crash loop on every pod).
func (s *BudgetService) sweepSafely(ctx context.Context, pass func()) {
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "budget sweep pass panicked and was skipped", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	pass()
}

// ── Approvals list ──────────────────────────────────────────────────────────

// Approvals lists what waits for the caller: owners see the owner stage of
// their lines (super admins of both apps all), leadership approvers the
// leadership stage. Decided shows the last 90 days. A non-empty allocationID narrows the list to that
// allocation: it is returned only when it would be in the caller's list anyway.
func (s *BudgetService) Approvals(ctx context.Context, p domain.Perms, decided bool, allocationID string, limit,
	offset int) (domain.BudgetApprovalPage, error) {
	out := domain.BudgetApprovalPage{Items: []domain.BudgetApprovalItem{}, NotActive: s.EntityNotApplying(),
		BudgetGoLive: s.goLive(ctx)}
	// Who may see the list is read from the entity now, not from this pod's cache: an owner or special approver
	// removed on another pod must not keep seeing traveller details (a decision reads them fresh too).
	lines, err := s.currentLines(ctx)
	if err != nil {
		return out, err
	}
	admin := bothSuperAdmins(p)
	byID := make(map[int]engagemententity.BudgetLine, len(lines))
	ids := []int{}
	for _, l := range lines {
		byID[l.ID] = l
		if budgetOwns(l, p.Email) {
			ids = append(ids, l.ID)
		}
	}
	leaders, err := s.entity.LeadershipApprovers(ctx)
	if err != nil {
		return out, err
	}
	leader := containsFold(leaders, p.Email)
	out.Leadership = leader
	out.Approver = admin || len(ids) > 0 || leader
	if !out.Approver {
		return out, nil
	}
	ownerIDs := ids
	if admin {
		ownerIDs = nil
	}
	pending := engagemententity.AllocationBudgetPending
	var sources []engagemententity.AllocationBudgetFilter
	onlySpecial := false
	switch {
	case decided && admin:
		sources = []engagemententity.AllocationBudgetFilter{{Decided: true}}
	case decided && leader:
		// A special approver sees the decisions on their own lines and those that reached the special approval; the
		// entity cannot filter on that, so the (90 day) decided rows are read and narrowed here.
		sources = []engagemententity.AllocationBudgetFilter{{Decided: true}}
		onlySpecial = true
	case decided:
		sources = []engagemententity.AllocationBudgetFilter{{Decided: true, LineIDs: ownerIDs}}
	case admin && leader:
		sources = []engagemententity.AllocationBudgetFilter{{Statuses: []string{pending,
			engagemententity.AllocationBudgetPendingLeadership}}}
	default:
		if admin || len(ids) > 0 {
			sources = append(sources, engagemententity.AllocationBudgetFilter{Statuses: []string{pending}, LineIDs: ownerIDs})
		}
		if leader {
			sources = append(sources,
				engagemententity.AllocationBudgetFilter{Statuses: []string{engagemententity.AllocationBudgetPendingLeadership}})
		}
	}
	// One source pages in the entity with its real total. Two sources (an owner who
	// is also a leadership approver) are merged by start date: each is read up to the
	// page asked for and the totals add up.
	for i := range sources {
		sources[i].AllocationID = allocationID
	}
	var recs []engagemententity.AllocationBudget
	if onlySpecial {
		all, _, err := s.fetchUpTo(ctx, sources[0], math.MaxInt32)
		if err != nil {
			return out, err
		}
		mine := map[int]bool{}
		for _, id := range ids {
			mine[id] = true
		}
		for _, r := range all {
			if r.LeadershipDecidedBy != nil || (r.RejectedStage != nil && *r.RejectedStage == domain.BudgetStageLeadership) ||
				(r.BudgetLineID != nil && mine[*r.BudgetLineID]) {
				recs = append(recs, r)
			}
		}
		out.Total = len(recs)
		recs = recs[min(offset, len(recs)):min(offset+limit, len(recs))]
	} else if len(sources) == 1 {
		f := sources[0]
		f.Limit, f.Offset = min(limit, budgetApprovalPageMax), offset
		page, err := s.entity.AllocationBudgets(ctx, f)
		if err != nil {
			return out, err
		}
		recs, out.Total = page.Items, page.Total
	} else {
		want := offset + limit
		for _, f := range sources {
			got, total, err := s.fetchUpTo(ctx, f, want)
			if err != nil {
				return out, err
			}
			recs, out.Total = append(recs, got...), out.Total+total
		}
		sort.SliceStable(recs, func(i, j int) bool { return recs[i].StartDate < recs[j].StartDate })
		recs = recs[min(offset, len(recs)):min(offset+limit, len(recs))]
	}
	var addrs []string
	for _, r := range recs {
		addrs = append(addrs, r.TravellerEmail, r.AddedBy)
	}
	var people map[string]travelPerson
	if s.people != nil {
		people = s.people.many(ctx, addrs)
	}
	name := func(a string) *string { return people[strings.ToLower(strings.TrimSpace(a))].Name }
	for _, r := range recs {
		if r.BudgetLineID == nil {
			continue
		}
		l := byID[*r.BudgetLineID]
		stage := domain.BudgetStageOwner
		if r.Status == engagemententity.AllocationBudgetPendingLeadership || r.LeadershipDecidedBy != nil {
			stage = domain.BudgetStageLeadership
		}
		tr, al := r.TravellerEmail, r.AddedBy
		it := domain.BudgetApprovalItem{AllocationID: r.AllocationID, StateKey: r.StateKey, Stage: stage, JobNumber: r.JobNumber,
			TravellerEmail: &tr,
			TravellerName:  name(tr), Country: r.Country, StartDate: &r.StartDate, EndDate: &r.EndDate, AllocationType: r.AllocationType,
			CustomerName: r.CustomerName, Line: &domain.BudgetApprovalLine{LineID: l.ID,
				Name: budgetLineName(l), HolderEmails: budgetEmails(l.HolderEmails)}, AllocatorEmail: &al,
			AllocatorName: name(al), Approval: domain.BudgetApprovalView{Status: r.Status, Reason: r.Reason}}
		switch r.Status {
		case engagemententity.AllocationBudgetPending:
			it.CanDecide = canDecide(p, l)
		case engagemententity.AllocationBudgetPendingLeadership:
			it.CanDecide = leader
		}
		if decided {
			it.Breakdown = domainBreakdown(r.Breakdown)
		} else if r.BudgetYear != nil {
			if bd, err := s.breakdown(ctx, *r.BudgetYear, l.ID, r.Country); err == nil {
				it.Breakdown = bd
				if bd != nil {
					it.LeftUSD, it.TypicalCostUSD = &bd.LeftUSD, bd.TypicalCostUSD // the flat copies the list documents
				}
			}
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

// ── Preview ─────────────────────────────────────────────────────────────────

// BudgetPreviewQuery is GET /budgets/preview.
type BudgetPreviewQuery struct {
	EngagementID string
	StartDate    string
	EndDate      string
	// Country and AllocationTypeID default to the engagement's.
	Country          string
	AllocationTypeID int
}

// Preview shows the line the allocation type decides for a trip that is about
// to be allocated, its figures and the typical cost of the trip. Nothing can
// be chosen: the line is read-only.
func (s *BudgetService) Preview(ctx context.Context, q BudgetPreviewQuery) (domain.BudgetPreview, error) {
	none := domain.BudgetPreview{}
	if strings.TrimSpace(q.EngagementID) == "" {
		return none, budgetBad("engagementId is required.")
	}
	start, okS := allocParseDate(q.StartDate)
	end, okE := allocParseDate(q.EndDate)
	if !okS || !okE || end.Before(start) {
		return none, budgetBad("startDate and endDate must be dates (YYYY-MM-DD), startDate on or before endDate.")
	}
	if s.EntityNotApplying() {
		// The entity creates the trip at once whatever this says: do not promise an approval.
		return domain.BudgetPreview{NotActive: true}, nil
	}
	gl := s.goLive(ctx)
	years, err := s.years(ctx)
	if err != nil {
		return none, err
	}
	y, ok := s.yearToEnsure(years, q.StartDate)
	if !ok {
		return domain.BudgetPreview{InScope: false, BudgetGoLive: gl}, nil
	}
	if err := s.ensureYear(ctx, y); err != nil {
		return none, err
	}
	if ls, err := s.lines(ctx, y); err != nil {
		return none, err
	} else if len(ls) == 0 {
		return domain.BudgetPreview{InScope: false, BudgetGoLive: gl}, nil
	}
	eng, err := s.entity.AllocationEngagement(ctx, q.EngagementID)
	if allocUpstreamNotFound(err) {
		return none, &apierror.NotFoundError{Msg: "Engagement " + q.EngagementID + " was not found."}
	}
	if err != nil {
		return none, err
	}
	typeID, country := q.AllocationTypeID, strings.TrimSpace(q.Country)
	if typeID == 0 && eng.AllocationTypeID != nil {
		typeID = *eng.AllocationTypeID
	}
	if country == "" {
		country = allocStr(eng.Country)
	}
	lines, err := s.lines(ctx, y)
	if err != nil {
		return none, err
	}
	rules, err := s.typeRules(ctx)
	if err != nil {
		return none, err
	}
	typ, err := s.typical(ctx)
	if err != nil {
		return none, err
	}
	out := domain.BudgetPreview{InScope: true, BudgetGoLive: gl, Year: y, Country: country,
		RatesPending: typ.pending}
	line := budgetLineOf(rules[typeID], lines)
	usd, basis, n := typ.forCountry(budgetCountry(&country))
	out.TypicalCost = domain.BudgetTypicalCost{Basis: basis, SampleSize: n}
	if basis != budgetBasisNone {
		out.TypicalCost.USD = &usd
	}
	if line == nil {
		out.NoLine = true
		return out, nil
	}
	sum, err := s.yearSummary(ctx, y)
	if err != nil {
		return none, err
	}
	out.RatesPending = out.RatesPending || sum.RatesPending
	f := domain.BudgetSummaryLine{BudgetUSD: line.AmountUSD, LeftUSD: line.AmountUSD}
	for _, l := range sum.Lines {
		if l.LineID == line.ID {
			f = l
		}
	}
	out.Line = &domain.BudgetFigures{LineID: line.ID, Name: budgetLineName(*line),
		HolderEmails: budgetEmails(line.HolderEmails), BudgetUSD: line.AmountUSD, SpentUSD: f.SpentUSD, UpcomingUSD: f.UpcomingUSD, LeftUSD: f.LeftUSD, UsedPercent: f.UsedPercent}
	out.ApprovalRequired = requiresApproval(*line)
	if out.ApprovalRequired {
		bd, err := s.breakdownFrom(ctx, sum, y, line.ID, &country)
		out.NeedsSpecialApproval = err == nil && bd.OverBudget
	}
	out.Warning = out.TypicalCost.USD != nil && *out.TypicalCost.USD > f.LeftUSD
	return out, nil
}

// ── Allocation type settings ────────────────────────────────────────────────

// CheckTypeLine rejects a code that is not a budget line.
func (s *BudgetService) CheckTypeLine(ctx context.Context, code string) error {
	if strings.TrimSpace(code) == "" {
		return budgetBad("Choose the travel budget line of the allocation type.")
	}
	_, ok, err := s.knownCode(ctx, code)
	if err != nil {
		return err
	}
	if !ok {
		return budgetBad("Choose a valid travel budget line.")
	}
	return nil
}

// TypeLineCode is the code of the allocation type's line, "" when it has none (or it cannot be read).
func (s *BudgetService) TypeLineCode(ctx context.Context, allocationTypeID int) string {
	if l := s.TypeLine(ctx, allocationTypeID); l != nil {
		return l.Code
	}
	return ""
}

// SaveTypeLine maps the allocation type to the line (see SaveAllocationTypeRule).
func (s *BudgetService) SaveTypeLine(ctx context.Context, p domain.Perms, allocationTypeID int, code string) error {
	_, err := s.SaveAllocationTypeRule(ctx, p, allocationTypeID,
		domain.BudgetRuleInput{RuleKind: domain.BudgetRuleLine, LineCode: &code})
	return err
}

// budgetApprovalPageMax is the entity's page size limit.
const budgetApprovalPageMax = 200

// fetchUpTo reads decisions page by page until n are collected or none are left,
// and returns them with the entity's total.
func (s *BudgetService) fetchUpTo(ctx context.Context, f engagemententity.AllocationBudgetFilter,
	n int) ([]engagemententity.AllocationBudget, int, error) {
	var out []engagemententity.AllocationBudget
	total := 0
	for len(out) < n {
		f.Limit, f.Offset = min(budgetApprovalPageMax, n-len(out)), len(out)
		page, err := s.entity.AllocationBudgets(ctx, f)
		if err != nil {
			return nil, 0, err
		}
		total = page.Total
		out = append(out, page.Items...)
		if len(page.Items) == 0 || len(out) >= page.Total {
			break
		}
	}
	return out, total, nil
}
