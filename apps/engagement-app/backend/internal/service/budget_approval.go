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
	"log/slog"
	"net/http"
	"strings"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/email"
)

// Budget owner approval. A trip on a line that requires approval needs the
// approval of any one owner of the line (its holderEmails). A line never
// requires approval without an owner.

const (
	budgetApprovalOwnerFirst = "Add an owner before turning approval on."
	budgetApprovalKeepOwner  = "Add another owner or turn off approval first."
	budgetReasonMax          = 500
)

// budgetListStates validates the Budget filter of the Travel Requests and
// Allocations lists. It applies only while travel budgets are on and to a
// caller who may view budgets, else it is ignored (old clients unaffected).
func budgetListStates(p domain.Perms, on bool, in []string) ([]string, error) {
	if !on || len(in) == 0 || !budgetView(p) {
		return nil, nil
	}
	var out []string
	for _, v := range in {
		switch v {
		case "notSet", "pending", "approved", "rejected", "noApproval":
			out = append(out, v)
		default:
			return nil, budgetBad("budget must be notSet, pending, approved, rejected or noApproval.")
		}
	}
	return out, nil
}

// budgetHoldMessage is what a travel agent is told while a trip is held. It is neutral on purpose: no budget
// terms and no figures, whatever the hold (the agent has no business with the budget).
func budgetHoldMessage(string) string {
	return "This travel request cannot be updated yet."
}

// budgetAssignMessage is what the Travel Team is told when assigning a Travel
// Agent to a held trip.
func budgetAssignMessage(hold string) string {
	if hold == domain.BudgetHoldNoLine {
		return "This trip has no budget line yet. Set its budget line first."
	}
	if hold == domain.BudgetApprovalRejected {
		return "This trip's budget was rejected. Choose another budget line first."
	}
	return "This trip is waiting for budget approval. Assign a Travel Agent once it is approved."
}

// budgetOwns reports whether addr is one of the line's owners.
func budgetOwns(l engagemententity.BudgetLine, addr string) bool {
	for _, e := range l.HolderEmails {
		if strings.EqualFold(e, addr) {
			return true
		}
	}
	return false
}

// requiresApproval is the line's switch. A line that requires approval but has
// no owner still does: nobody can be asked, so the budget line recipients are
// told and super admins of both apps decide (logged). It is never read as "no
// approval needed", which would let trips through unchecked.
func requiresApproval(ctx context.Context, l engagemententity.BudgetLine) bool {
	if l.ApprovalRequired && len(l.HolderEmails) == 0 {
		slog.WarnContext(ctx, "budget line requires approval but has no owner: super admins decide", "line", l.Code)
	}
	return l.ApprovalRequired
}

// checkApprovalOwners is the one rule: the switch needs at least one owner.
func checkApprovalOwners(required bool, owners int, removing bool) error {
	if !required || owners > 0 {
		return nil
	}
	if removing {
		return budgetBad(budgetApprovalKeepOwner)
	}
	return budgetBad(budgetApprovalOwnerFirst)
}

// allLines is every line of every year, retired ones too.
func (s *BudgetService) allLines(ctx context.Context) ([]engagemententity.BudgetLine, error) {
	years, err := s.years(ctx)
	if err != nil {
		return nil, err
	}
	var out []engagemententity.BudgetLine
	for _, y := range years {
		ls, err := s.lines(ctx, y.Year)
		if err != nil {
			return nil, err
		}
		out = append(out, ls...)
	}
	return out, nil
}

// IsOwner reports whether email owns an Active budget line (false when the
// lines cannot be read).
func (s *BudgetService) IsOwner(ctx context.Context, addr string) bool {
	lines, err := s.allLines(ctx)
	if err != nil {
		slog.WarnContext(ctx, "budget owner check failed", "err", err)
		return false
	}
	for _, l := range lines {
		if l.Status == domain.BudgetLineActive && budgetOwns(l, addr) {
			return true
		}
	}
	return false
}

// canDecide: an owner of the line, or a person in both super admin groups.
func canDecide(p domain.Perms, l engagemententity.BudgetLine) bool {
	return bothSuperAdmins(p) || budgetOwns(l, p.Email)
}

func approvalView(tb engagemententity.BudgetTrip) *domain.BudgetApprovalView {
	if tb.ApprovalStatus == nil || *tb.ApprovalStatus == "" {
		return nil
	}
	return &domain.BudgetApprovalView{Status: *tb.ApprovalStatus, Reason: tb.ApprovalReason, DecidedBy: tb.ApprovalDecidedBy, DecidedAt: tb.ApprovalDecidedAt}
}

// teamOf is the traveller's department and team from HR, "" when unknown.
func (s *BudgetService) teamOf(ctx context.Context, addr string) string {
	h := s.travellerTeam(ctx, addr)
	if h == nil {
		return ""
	}
	return strings.Join(nonEmpty(h.Department, h.Team), " / ")
}

func nonEmpty(v ...string) []string {
	var out []string
	for _, x := range v {
		if strings.TrimSpace(x) != "" {
			out = append(out, x)
		}
	}
	return out
}

// nameOrEmail is a person's name from the people directory, else their email.
func (s *BudgetService) nameOrEmail(ctx context.Context, addr string) string {
	if n := engagementVal(s.people.get(ctx, addr).Name); n != "" {
		return n
	}
	return addr
}

// ApprovalHold is Pending or Rejected while the trip's budget approval stops a
// travel agent from acting on it, and NoLine while a trip in a budget year has
// no budget line (no line, no booking). Else "". A trip outside every budget
// year, or a record that cannot be read, holds nothing.
func (s *BudgetService) ApprovalHold(ctx context.Context, jobNumber string) string {
	tb, err := s.entity.BudgetTrip(ctx, jobNumber)
	if err != nil {
		if !allocUpstreamNotFound(err) {
			slog.WarnContext(ctx, "budget approval hold not read", "job", jobNumber, "err", err)
		}
		return ""
	}
	if st := allocStr(tb.ApprovalStatus); st == domain.BudgetApprovalPending || st == domain.BudgetApprovalRejected {
		return st
	}
	if tb.BudgetLineID == nil && s.inBudgetYear(ctx, tb) {
		return domain.BudgetHoldNoLine
	}
	return ""
}

// inBudgetYear reports whether the trip has, or should have, a budget row: it
// carries a budget year, or its start date falls in one. Unreadable years fail open.
func (s *BudgetService) inBudgetYear(ctx context.Context, tb engagemententity.BudgetTrip) bool {
	if tb.BudgetYear != nil {
		return true
	}
	if tb.StartDate == nil {
		return false
	}
	years, err := s.years(ctx)
	if err != nil {
		slog.WarnContext(ctx, "budget hold: years not read", "job", tb.JobNumber, "err", err)
		return false
	}
	_, ok := budgetYearFor(years, *tb.StartDate)
	return ok
}

// ownedSummary is the summary cut down to the lines the caller owns, for
// owners without the Travel Team or Finance privileges. Unassigned spend and
// the Needs a Budget Line count are not theirs to see.
func ownedSummary(v *domain.BudgetSummary, email string) (domain.BudgetSummary, bool) {
	out := *v
	out.Lines = []domain.BudgetSummaryLine{}
	var tot domain.BudgetTotals
	for _, l := range v.Lines {
		for _, e := range l.HolderEmails {
			if strings.EqualFold(e, email) {
				out.Lines = append(out.Lines, l)
				tot.BudgetUSD += l.BudgetUSD
				tot.SpentUSD += l.SpentUSD
				tot.CommittedUSD += l.CommittedUSD
				tot.UpcomingUSD += l.UpcomingUSD
				tot.AwaitingApprovalUSD += l.AwaitingApprovalUSD
				tot.AwaitingApprovalCount += l.AwaitingApprovalCount
				break
			}
		}
	}
	tot.BudgetUSD, tot.SpentUSD, tot.CommittedUSD = dashboardRound(tot.BudgetUSD), dashboardRound(tot.SpentUSD), dashboardRound(tot.CommittedUSD)
	tot.UpcomingUSD, tot.AwaitingApprovalUSD = dashboardRound(tot.UpcomingUSD), dashboardRound(tot.AwaitingApprovalUSD)
	tot.LeftUSD = dashboardRound(tot.BudgetUSD - tot.SpentUSD - tot.CommittedUSD)
	tot.UsedPercent = budgetPercent(tot.SpentUSD, tot.CommittedUSD, tot.BudgetUSD)
	out.Totals, out.Unassigned, out.NeedsLineCount = tot, domain.BudgetUnassigned{}, 0
	return out, len(out.Lines) > 0
}

// legacyTrips lists the pre-existing trips that are still Pending on a row of
// the first version (the first page). The entity answers 503 before its
// approval columns exist, which is an empty list.
func (s *BudgetService) legacyTrips(ctx context.Context, p domain.Perms, admin bool, ids []int, byID map[int]engagemententity.BudgetLine) []domain.BudgetApprovalItem {
	out := []domain.BudgetApprovalItem{}
	lineIDs := ids
	if admin {
		lineIDs = nil
	}
	page, err := s.entity.BudgetApprovals(ctx, false, lineIDs, 50, 0)
	if err != nil {
		return out
	}
	for _, t := range page.Items {
		v := approvalView(t)
		if v == nil || t.BudgetLineID == nil {
			continue
		}
		l := byID[*t.BudgetLineID]
		job := t.JobNumber
		out = append(out, domain.BudgetApprovalItem{JobNumber: &job, TravellerEmail: t.TravellerEmail, Country: t.Country,
			StartDate: t.StartDate, EndDate: t.EndDate, AllocationType: t.EngagementType, CustomerName: t.CustomerName,
			Line: &domain.BudgetLineRef{LineID: l.ID, Name: budgetLineName(l)}, AllocatorEmail: t.AddedBy, Stage: domain.BudgetStageOwner,
			Approval: *v})
		it := &out[len(out)-1]
		it.CanDecide = v.Status == domain.BudgetApprovalPending && canDecide(p, l)
	}
	return out
}

// DecideApproval decides a trip that was created before the allocation flow
// and is still Pending on its own row (deprecated). The owner or a super admin
// of both apps decides once.
func (s *BudgetService) DecideApproval(ctx context.Context, p domain.Perms, jobNumber string, in domain.BudgetApprovalDecide) (domain.TripBudgetView, error) {
	none := domain.TripBudgetView{}
	decision, ok := map[string]string{"approved": domain.BudgetApprovalApproved, "rejected": domain.BudgetApprovalRejected}[strings.ToLower(strings.TrimSpace(in.Decision))]
	if !ok {
		return none, budgetBad("The decision must be Approved or Rejected.")
	}
	reason := strings.TrimSpace(in.Reason)
	if len([]rune(reason)) > budgetReasonMax {
		return none, budgetBad("The reason can have at most 500 characters.")
	}
	tb, err := s.entity.BudgetTrip(ctx, jobNumber)
	if allocUpstreamNotFound(err) {
		return none, &apierror.NotFoundError{Msg: "Travel request " + jobNumber + " was not found."}
	}
	if err != nil {
		return none, err
	}
	notPending := &apierror.ConflictError{Msg: "This travel request is not waiting for budget approval."}
	if tb.BudgetLineID == nil || allocStr(tb.ApprovalStatus) != domain.BudgetApprovalPending {
		return none, notPending
	}
	// The owners are read from the entity now, never from this pod's cache. The trip-keyed
	// approval has no leadership stage by design: it only serves trips of the first version.
	var lines []engagemententity.BudgetLine
	var err2 error
	if tb.BudgetYear != nil {
		lines, err2 = s.entity.BudgetLines(ctx, *tb.BudgetYear, true)
	} else {
		lines, err2 = s.allLines(ctx)
	}
	if err2 != nil {
		return none, err2
	}
	var line *engagemententity.BudgetLine
	for i := range lines {
		if lines[i].ID == *tb.BudgetLineID {
			line = &lines[i]
		}
	}
	if line == nil || !canDecide(p, *line) {
		return none, engagementForbidden()
	}
	d := engagemententity.BudgetApprovalDecision{Decision: decision, BudgetLineID: line.ID, DecidedBy: p.Email}
	if reason != "" {
		d.Reason = &reason
	}
	after, err := s.entity.DecideBudgetApproval(ctx, jobNumber, d)
	var up *apierror.UpstreamError
	if errors.As(err, &up) && up.StatusCode == http.StatusConflict {
		return none, notPending
	}
	if err != nil {
		return none, err
	}
	s.dropCache()
	t := email.BudgetApprovalTrip{BudgetLineTrip: email.BudgetLineTrip{JobNumber: after.JobNumber, Year: line.Year, TravellerEmail: allocStr(after.TravellerEmail),
		Country: allocStr(after.Country), StartDate: allocStr(after.StartDate), EndDate: allocStr(after.EndDate), AllocationType: allocStr(after.EngagementType)},
		Line: budgetLineName(*line), Owners: line.HolderEmails, Allocator: allocStr(after.AddedBy), Decider: p.Email, Stage: domain.BudgetStageOwner, Reason: reason}
	kind := email.BudgetRejected
	if decision == domain.BudgetApprovalApproved {
		kind = email.BudgetApproved
	}
	s.sendMail(ctx, kind, t, nil)
	if v := s.viewOf(ctx, p, after); v != nil {
		return *v, nil
	}
	return domain.TripBudgetView{JobNumber: jobNumber, Source: domain.BudgetSourceNone, Approval: approvalView(after)}, nil
}

// SetLegacyTripLine sets another line on a pre-existing trip (one that exists
// since before the allocation flow) whose budget was rejected: its only way out,
// open to super admins of both apps only. The trip's approval starts again on
// the new line and its owners are asked. Any other trip is refused: a rejection
// is final and no one else changes a line.
func (s *BudgetService) SetLegacyTripLine(ctx context.Context, p domain.Perms, jobNumber string, lineID int) (domain.TripBudgetView, error) {
	none := domain.TripBudgetView{}
	if !budgetAdmin(p) {
		return none, engagementForbidden()
	}
	tb, err := s.entity.BudgetTrip(ctx, jobNumber)
	if allocUpstreamNotFound(err) {
		return none, &apierror.NotFoundError{Msg: "Travel request " + jobNumber + " was not found."}
	}
	if err != nil {
		return none, err
	}
	if allocStr(tb.ApprovalStatus) != domain.BudgetApprovalRejected {
		return none, &apierror.ConflictError{Msg: "Only a pre-existing travel request whose budget was rejected can change its budget line here."}
	}
	if tb.BudgetYear == nil {
		return none, &apierror.ConflictError{Msg: "This travel request has no budget year."}
	}
	lines, err := s.entity.BudgetLines(ctx, *tb.BudgetYear, true)
	if err != nil {
		return none, err
	}
	var line *engagemententity.BudgetLine
	for i := range lines {
		if lines[i].ID == lineID && lines[i].Status == domain.BudgetLineActive {
			line = &lines[i]
		}
	}
	if line == nil {
		return none, budgetBad("Choose an Active budget line of the travel request's year.")
	}
	after, err := s.entity.SetBudgetTrip(ctx, jobNumber, &lineID, p.Email)
	if err != nil {
		return none, err
	}
	s.dropCache()
	slog.InfoContext(ctx, "budget line set on a rejected pre-existing trip", "job", jobNumber, "line", lineID)
	if allocStr(after.ApprovalStatus) == domain.BudgetApprovalPending {
		t := email.BudgetApprovalTrip{BudgetLineTrip: email.BudgetLineTrip{JobNumber: after.JobNumber, Year: line.Year, TravellerEmail: allocStr(after.TravellerEmail),
			Country: allocStr(after.Country), StartDate: allocStr(after.StartDate), EndDate: allocStr(after.EndDate), AllocationType: allocStr(after.EngagementType)},
			Line: budgetLineName(*line), Owners: line.HolderEmails, Allocator: allocStr(after.AddedBy)}
		s.sendMail(ctx, email.BudgetApprovalNeeded, t, nil)
	}
	if v := s.viewOf(ctx, p, after); v != nil {
		return *v, nil
	}
	return domain.TripBudgetView{JobNumber: jobNumber, Source: domain.BudgetSourceNone, Approval: approvalView(after)}, nil
}
