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
	"log/slog"
	"strings"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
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

// approvalView is the approval of a trip row for the trip screens, nil when it has none.
func approvalView(tb engagemententity.BudgetTrip) *domain.BudgetApprovalView {
	if tb.ApprovalStatus == nil || *tb.ApprovalStatus == "" {
		return nil
	}
	return &domain.BudgetApprovalView{Status: *tb.ApprovalStatus, Reason: tb.ApprovalReason,
		DecidedBy: tb.ApprovalDecidedBy, DecidedAt: tb.ApprovalDecidedAt}
}

// teamOf is the traveller's department and team from HR, "" when unknown.
func (s *BudgetService) teamOf(ctx context.Context, addr string) string {
	h := s.travellerTeam(ctx, addr)
	if h == nil {
		return ""
	}
	return strings.Join(nonEmpty(h.Department, h.Team), " / ")
}

// nonEmpty returns the values that are not blank.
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
				tot.UpcomingUSD += l.UpcomingUSD
				tot.AwaitingApprovalUSD += l.AwaitingApprovalUSD
				tot.AwaitingApprovalCount += l.AwaitingApprovalCount
				break
			}
		}
	}
	tot.BudgetUSD, tot.SpentUSD = dashboardRound(tot.BudgetUSD), dashboardRound(tot.SpentUSD)
	tot.UpcomingUSD, tot.AwaitingApprovalUSD = dashboardRound(tot.UpcomingUSD), dashboardRound(tot.AwaitingApprovalUSD)
	tot.LeftUSD = dashboardRound(tot.BudgetUSD - tot.SpentUSD - tot.UpcomingUSD)
	tot.UsedPercent = budgetPercent(tot.SpentUSD, tot.UpcomingUSD, tot.BudgetUSD)
	out.Totals, out.Unassigned = tot, domain.BudgetUnassigned{}
	return out, len(out.Lines) > 0
}
