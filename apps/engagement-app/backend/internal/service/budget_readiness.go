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
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

// budgetReadinessItems is how many names a check lists.
const budgetReadinessItems = 20

// Readiness is the budget admins' view of what is still missing before approval is enforced.
func (s *BudgetService) Readiness(ctx context.Context, p domain.Perms) (domain.BudgetReadiness, error) {
	if !budgetAdmin(p) {
		return domain.BudgetReadiness{}, engagementForbidden()
	}
	return s.readiness(ctx)
}

// readiness runs the checks. The tables not being installed is a state, not an error: Installed is false.
func (s *BudgetService) readiness(ctx context.Context) (domain.BudgetReadiness, error) {
	out := domain.BudgetReadiness{BudgetGoLive: s.goLive(ctx), Checks: []domain.BudgetReadinessCheck{}}
	add := func(code string, count int, ok bool, msg string, items []string) {
		out.Checks = append(out.Checks,
			domain.BudgetReadinessCheck{Code: code, OK: ok, Count: count, Message: msg, Items: items})
	}
	if _, err := s.years(ctx); err != nil {
		if budgetUnavailable(err) {
			return out, nil
		}
		return out, err
	}
	out.Installed = true
	// The year that holds the go-live instant (today when it is not known).
	day := s.now().UTC().Format("2006-01-02")
	if out.EffectiveFrom != nil {
		if t, perr := time.Parse(time.RFC3339, *out.EffectiveFrom); perr == nil {
			day = t.UTC().Format("2006-01-02")
		}
	}
	year, _ := strconv.Atoi(day[:4])
	lines, err := s.lines(ctx, year)
	if err != nil {
		return out, err
	}
	haveLines := false
	for _, l := range lines {
		haveLines = haveLines || l.Status == domain.BudgetLineActive
	}
	if !haveLines {
		starts := "starts on"
		if out.Enforcing {
			starts = "started on"
		}
		add("budget_year", 1, false, fmt.Sprintf("Budget approval %s %s, but no budget lines exist for %d. Add them.", starts, day, year), nil)
	} else {
		add("budget_year", 0, true, fmt.Sprintf("Budget lines exist for %d.", year), nil)
		rules, err := s.typeRules(ctx)
		if err != nil {
			return out, err
		}
		types, err := s.entity.AllocationTypes(ctx, engagemententity.AllocationTypeFilter{Status: "Active"})
		if err != nil {
			return out, err
		}
		var noLine []string
		for _, t := range types {
			if budgetLineOf(rules[t.ID], lines) == nil {
				noLine = append(noLine, t.AllocationTypeName)
			}
		}
		sort.Strings(noLine)
		add("types_without_line", len(noLine), len(noLine) == 0,
			fmt.Sprintf("%d active allocation type(s) have no budget line: every allocation of such a type waits for a line and emails the budget line recipients.", len(noLine)), firstN(noLine))
		var noOwner []string
		for _, l := range lines {
			if l.Status == domain.BudgetLineActive && l.ApprovalRequired && len(l.HolderEmails) == 0 {
				noOwner = append(noOwner, budgetLineName(l))
			}
		}
		sort.Strings(noOwner)
		add("lines_without_owner", len(noOwner), len(noOwner) == 0,
			fmt.Sprintf("%d line(s) require approval but have no owner. Add an owner to each.",
				len(noOwner)), firstN(noOwner))
	}
	leaders, err := s.entity.LeadershipApprovers(ctx)
	if err != nil {
		return out, err
	}
	add("leadership_empty", boolCount(len(leaders) == 0), len(leaders) > 0,
		"Leadership approvers: "+fmt.Sprint(len(leaders))+". With none, a trip that takes its line over budget cannot be approved.", nil)
	add("line_recipients_empty", boolCount(len(s.opts.LineRecipients) == 0), len(s.opts.LineRecipients) > 0,
		"BUDGET_LINE_RECIPIENTS has "+fmt.Sprint(len(s.opts.LineRecipients))+" address(es). With none, nobody is told that an allocation needs a line.", nil)
	out.Ready = true
	for _, c := range out.Checks {
		out.Ready = out.Ready && c.OK
	}
	return out, nil
}

// boolCount is 1 for true and 0 for false, the count of a yes or no check.
func boolCount(b bool) int {
	if b {
		return 1
	}
	return 0
}

// firstN is the first few names of a readiness check.
func firstN(v []string) []string {
	if len(v) > budgetReadinessItems {
		return v[:budgetReadinessItems]
	}
	return v
}

// logReadiness writes the readiness gaps to the log: at start, and once more when approval starts being enforced.
// Gaps are warnings (they are visible before the day); nothing here is an error of the process.
func (s *BudgetService) logReadiness(ctx context.Context, when string) {
	r, err := s.readiness(ctx)
	if err != nil {
		slog.InfoContext(ctx, "travel budgets readiness could not be checked", "when", when, "err", err.Error())
		return
	}
	if !r.Installed {
		slog.InfoContext(ctx, "travel budgets readiness: the budget DDL has not run yet", "when", when)
		return
	}
	from := ""
	if r.EffectiveFrom != nil {
		from = *r.EffectiveFrom
	}
	if r.Ready {
		slog.InfoContext(ctx, "travel budgets readiness: ready", "when", when, "effectiveFrom", from, "enforcing",
			r.Enforcing)
		return
	}
	for _, c := range r.Checks {
		if !c.OK {
			slog.WarnContext(ctx, "travel budgets readiness gap", "message", strings.TrimSpace(c.Message), "when", when,
				"check", c.Code,
				"count", c.Count, "effectiveFrom", from)
		}
	}
}
