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
	"math"
	"net/mail"
	"sort"
	"strings"
	"time"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/repository"
)

// BudgetService is the travel budget area: lines, the rules that suggest a
// line, the line of an engagement and of a trip, and the cost ledger. Every
// method answers 503 until the budget tables exist.
type BudgetService interface {
	Years(ctx context.Context) (domain.BudgetYearsResponse, error)
	Lines(ctx context.Context, year int, includeRetired bool) (domain.BudgetLinesResponse, error)
	EnsureYear(ctx context.Context, year int) error
	CreateLine(ctx context.Context, in domain.BudgetLineCreateRequest) (domain.BudgetLine, error)
	UpdateLine(ctx context.Context, id int, in domain.BudgetLineUpdateRequest) (domain.BudgetLine, error)
	RetireLine(ctx context.Context, id int, actor string) error
	AllocationTypeRules(ctx context.Context) (domain.BudgetAllocationTypeRulesResponse, error)
	SaveAllocationTypeRule(ctx context.Context, id int,
		in domain.BudgetAllocationTypeRuleRequest) (domain.BudgetAllocationTypeRule, error)
	Trip(ctx context.Context, jobNumber string) (domain.BudgetTrip, error)
	Ledger(ctx context.Context, f domain.BudgetLedgerFilter) (domain.BudgetLedger, error)
}

// budgetService is the budget lines, years, rules, trip view and ledger, over the repository.
type budgetService struct{ repo repository.BudgetRepository }

// NewBudgetService constructs a BudgetService.
func NewBudgetService(repo repository.BudgetRepository) BudgetService {
	return &budgetService{repo: repo}
}

// budgetBad is a 400 with msg.
func budgetBad(msg string) error { return &apierror.ValidationError{Msg: msg} }

// ready refuses a call before the DDL has run.
func budgetReady() error {
	if !repository.HasBudgetTables() {
		return repository.ErrBudgetNoTables
	}
	return nil
}

// budgetHolders validates the holder emails of a request: trimmed, lower-cased,
// deduplicated, sorted, at most domain.BudgetHoldersMax. nil stays nil (leave as is).
func budgetHolders(in *[]string) (*[]string, error) {
	if in == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, raw := range *in {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" {
			continue
		}
		if a, err := mail.ParseAddress(e); err != nil || a.Address != e || len(e) > 255 {
			return nil, budgetBad("holderEmails must be valid email addresses.")
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	if len(out) > domain.BudgetHoldersMax {
		return nil, budgetBad("A line has 10 holders at most.")
	}
	sort.Strings(out)
	return &out, nil
}

// budgetApprovalNeedsOwner is the one rule of approval_required.
const budgetApprovalNeedsOwner = repository.BudgetApprovalNeedsOwner

// budgetApprovalOK checks that a line that requires approval keeps an owner.
func budgetApprovalOK(required bool, owners int) error {
	if required && owners == 0 {
		return budgetBad(budgetApprovalNeedsOwner)
	}
	return nil
}

// budgetBlank is nil for a blank string, else the trimmed value.
func budgetBlank(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.TrimSpace(*s)
	if v == "" {
		return nil
	}
	return &v
}

// budgetMoney rounds an amount to cents.
func budgetMoney(v float64) (float64, error) {
	if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, budgetBad("amountUsd must be 0 or more.")
	}
	return math.Round(v*100) / 100, nil
}

// budgetNotFound is a 404 for what.
func budgetNotFound(what string) error { return &apierror.NotFoundError{Msg: what + " not found."} }

// EnsureYear gives a year with no lines the lines of the latest earlier year (see the repository).
func (s *budgetService) EnsureYear(ctx context.Context, year int) error {
	if err := budgetReady(); err != nil {
		return err
	}
	return s.repo.EnsureYear(ctx, year)
}

// Years lists the budget years.
func (s *budgetService) Years(ctx context.Context) (domain.BudgetYearsResponse, error) {
	if err := budgetReady(); err != nil {
		return domain.BudgetYearsResponse{}, err
	}
	y, err := s.repo.Years(ctx)
	return domain.BudgetYearsResponse{Years: y}, err
}

// Lines lists the lines of a year, retired ones only when asked.
func (s *budgetService) Lines(ctx context.Context, year int, includeRetired bool) (domain.BudgetLinesResponse, error) {
	if err := budgetReady(); err != nil {
		return domain.BudgetLinesResponse{}, err
	}
	if year < 0 {
		return domain.BudgetLinesResponse{}, budgetBad("year must be a positive integer")
	}
	l, err := s.repo.Lines(ctx, year, includeRetired)
	return domain.BudgetLinesResponse{Lines: l}, err
}

// budgetLineFields checks the fields a create and an update share.
func budgetLineFields(function, sub *string, amount *float64) error {
	*function, *sub = strings.TrimSpace(*function), strings.TrimSpace(*sub)
	if *function == "" || len(*function) > 100 {
		return budgetBad("functionName is required (100 characters at most).")
	}
	if *sub == "" || len(*sub) > 150 {
		return budgetBad("subFunction is required (150 characters at most).")
	}
	v, err := budgetMoney(*amount)
	*amount = v
	return err
}

// CreateLine validates and creates a line in a year.
func (s *budgetService) CreateLine(ctx context.Context, in domain.BudgetLineCreateRequest) (domain.BudgetLine, error) {
	if err := budgetReady(); err != nil {
		return domain.BudgetLine{}, err
	}
	in.Code = strings.TrimSpace(in.Code)
	if in.Code == "" || len(in.Code) > 40 {
		return domain.BudgetLine{}, budgetBad("code is required (40 characters at most).")
	}
	if err := budgetLineFields(&in.FunctionName, &in.SubFunction, &in.AmountUSD); err != nil {
		return domain.BudgetLine{}, err
	}
	holders, err := budgetHolders(in.HolderEmails)
	if err != nil {
		return domain.BudgetLine{}, err
	}
	in.HolderEmails = holders
	owners := 0
	if holders != nil {
		owners = len(*holders)
	}
	if err := budgetApprovalOK(in.ApprovalRequired != nil && *in.ApprovalRequired, owners); err != nil {
		return domain.BudgetLine{}, err
	}
	if in.Year < 2000 || in.Year > time.Now().UTC().Year()+repository.BudgetYearMaxAhead {
		return domain.BudgetLine{}, budgetBad("Unknown budget year.")
	}
	id, err := s.repo.CreateLine(ctx, in)
	if err != nil {
		return domain.BudgetLine{}, err
	}
	return s.repo.Line(ctx, id)
}

// line reads one line, mapping not found to a 404.
func (s *budgetService) line(ctx context.Context, id int) (domain.BudgetLine, error) {
	l, err := s.repo.Line(ctx, id)
	if errors.Is(err, repository.ErrBudgetNotFound) {
		return l, budgetNotFound("Budget line")
	}
	return l, err
}

// UpdateLine validates and saves a line's amount, status, holders and approval switch.
func (s *budgetService) UpdateLine(ctx context.Context, id int, in domain.BudgetLineUpdateRequest) (domain.BudgetLine,
	error) {
	if err := budgetReady(); err != nil {
		return domain.BudgetLine{}, err
	}
	if err := budgetLineFields(&in.FunctionName, &in.SubFunction, &in.AmountUSD); err != nil {
		return domain.BudgetLine{}, err
	}
	st, ok := canonical(strings.TrimSpace(in.Status), domain.BudgetLineActive, domain.BudgetLineRetired)
	if !ok {
		return domain.BudgetLine{}, budgetBad("status must be Active or Retired.")
	}
	in.Status = st
	holders, err := budgetHolders(in.HolderEmails)
	if err != nil {
		return domain.BudgetLine{}, err
	}
	in.HolderEmails = holders
	cur, err := s.line(ctx, id)
	if err != nil {
		return domain.BudgetLine{}, err
	}
	// What the line will be after the update: the owners and switch sent, else the current ones.
	owners, required := len(cur.HolderEmails), cur.ApprovalRequired
	if holders != nil {
		owners = len(*holders)
	}
	if in.ApprovalRequired != nil {
		required = *in.ApprovalRequired
	}
	if err := budgetApprovalOK(required, owners); err != nil {
		return domain.BudgetLine{}, err
	}
	if err := s.repo.UpdateLine(ctx, id, in); err != nil {
		return domain.BudgetLine{}, err
	}
	return s.line(ctx, id)
}

// RetireLine retires a line.
func (s *budgetService) RetireLine(ctx context.Context, id int, actor string) error {
	if err := budgetReady(); err != nil {
		return err
	}
	if _, err := s.line(ctx, id); err != nil {
		return err
	}
	return s.repo.RetireLine(ctx, id, actor)
}

// AllocationTypeRules lists the allocation type to line rules.
func (s *budgetService) AllocationTypeRules(ctx context.Context) (domain.BudgetAllocationTypeRulesResponse, error) {
	if err := budgetReady(); err != nil {
		return domain.BudgetAllocationTypeRulesResponse{}, err
	}
	r, err := s.repo.AllocationTypeRules(ctx)
	return domain.BudgetAllocationTypeRulesResponse{Rules: r}, err
}

// lineCode checks that a code names a budget line (of any year).
func (s *budgetService) lineCode(ctx context.Context, code *string) (*string, error) {
	code = budgetBlank(code)
	if code == nil {
		return nil, nil
	}
	ok, err := s.repo.LineCodeExists(ctx, *code)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, budgetBad("Unknown budget line code.")
	}
	return code, nil
}

// SaveAllocationTypeRule validates and saves the line rule of an allocation type (LINE with a known line code, or NONE).
func (s *budgetService) SaveAllocationTypeRule(ctx context.Context, id int,
	in domain.BudgetAllocationTypeRuleRequest) (domain.BudgetAllocationTypeRule, error) {
	if err := budgetReady(); err != nil {
		return domain.BudgetAllocationTypeRule{}, err
	}
	kind, ok := canonical(strings.TrimSpace(in.RuleKind), domain.BudgetRuleLine, domain.BudgetRuleNone)
	if !ok {
		return domain.BudgetAllocationTypeRule{}, budgetBad("ruleKind must be LINE or NONE.")
	}
	code, err := s.lineCode(ctx, in.LineCode)
	if err != nil {
		return domain.BudgetAllocationTypeRule{}, err
	}
	if kind == domain.BudgetRuleLine && code == nil {
		return domain.BudgetAllocationTypeRule{}, budgetBad("A LINE rule needs a lineCode.")
	}
	if kind != domain.BudgetRuleLine && code != nil {
		return domain.BudgetAllocationTypeRule{}, budgetBad("Only a LINE rule takes a lineCode.")
	}
	in.RuleKind, in.LineCode = kind, code
	if err := s.repo.SaveAllocationTypeRule(ctx, id, in); err != nil {
		return domain.BudgetAllocationTypeRule{}, err
	}
	return domain.BudgetAllocationTypeRule{AllocationTypeID: id, RuleKind: kind, LineCode: code}, nil
}

// Trip returns a trip with its budget row, a 404 when there is no such trip.
func (s *budgetService) Trip(ctx context.Context, jobNumber string) (domain.BudgetTrip, error) {
	if err := budgetReady(); err != nil {
		return domain.BudgetTrip{}, err
	}
	t, err := s.repo.Trip(ctx, jobNumber)
	if errors.Is(err, repository.ErrBudgetNotFound) {
		return t, budgetNotFound("Travel request")
	}
	return t, err
}

// budgetLedgerMaxDays bounds a ledger range (two years).
const budgetLedgerMaxDays = 731

// Ledger validates the range and returns the costs and awaiting approvals of a year's trips.
func (s *budgetService) Ledger(ctx context.Context, f domain.BudgetLedgerFilter) (domain.BudgetLedger, error) {
	if err := budgetReady(); err != nil {
		return domain.BudgetLedger{}, err
	}
	from, err := time.Parse(time.DateOnly, f.From)
	if err != nil {
		return domain.BudgetLedger{}, budgetBad("from must be a date (YYYY-MM-DD)")
	}
	to, err := time.Parse(time.DateOnly, f.To)
	if err != nil {
		return domain.BudgetLedger{}, budgetBad("to must be a date (YYYY-MM-DD)")
	}
	if to.Before(from) {
		return domain.BudgetLedger{}, budgetBad("to must not be before from")
	}
	if to.Sub(from) > budgetLedgerMaxDays*24*time.Hour {
		return domain.BudgetLedger{}, budgetBad("the range is at most 731 days")
	}
	return s.repo.Ledger(ctx, f)
}
