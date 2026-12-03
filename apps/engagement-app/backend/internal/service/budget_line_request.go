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
	"strings"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/email"
)

// BudgetLineMissingReason is the `reason` of the 409 that refuses an allocation whose type has no budget line.
const BudgetLineMissingReason = "budget_line_missing"

const budgetLineMissingMsg = "This allocation type has no budget line yet. Inform the Travel Team so they can set one."

// budgetLineAskEvery is how long a request for the line of one allocation type is not repeated (per pod).
const budgetLineAskEvery = 10 * time.Minute

// addedBeforeGoLive reports whether an allocation added at the given time pre-dates the go-live instant. An
// unreadable time or instant says no: the entity's own rule decides then.
func (s *BudgetService) addedBeforeGoLive(ctx context.Context, added string) bool {
	st, ok, _ := s.entityState(ctx, false)
	from := goLiveOf(st)
	if !ok || from == nil || added == "" {
		return false
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, added); err == nil {
			return t.Before(*from)
		}
	}
	return false
}

// RequireLine is the up-front refusal (see BudgetHooks). Anything it cannot read lets the allocation through: the
// entity still decides, and holds it as NoLine.
func (s *BudgetService) RequireLine(ctx context.Context, allocationTypeID int, startDate, added string) error {
	if s.EntityNotApplying() || !s.goLive(ctx).Enforcing || s.addedBeforeGoLive(ctx, added) {
		return nil
	}
	years, err := s.years(ctx)
	if err != nil {
		return nil
	}
	year, ok := s.yearToEnsure(years, startDate)
	if !ok {
		return nil
	}
	if err := s.ensureYear(ctx, year); err != nil {
		return nil
	}
	rules, err := s.typeRules(ctx)
	if err != nil {
		return nil
	}
	lines, err := s.lines(ctx, year)
	if err != nil {
		return nil
	}
	if budgetLineOf(rules[allocationTypeID], lines) == nil {
		return &apierror.ConflictError{Msg: budgetLineMissingMsg, Reason: BudgetLineMissingReason}
	}
	return nil
}

// BudgetRejectedReason is the `reason` of the 409 that refuses to confirm an allocation whose budget was rejected.
const BudgetRejectedReason = "budget_rejected"

// BudgetRejected is the check behind that refusal (see BudgetHooks).
func (s *BudgetService) BudgetRejected(ctx context.Context, allocationID string) (bool, error) {
	rec, err := s.entity.AllocationBudget(ctx, allocationID)
	if allocUpstreamNotFound(err) || budgetUnavailable(err) {
		return false, nil // no budget row, or budgets not active: nothing was rejected
	}
	return err == nil && rec.Status == engagemententity.AllocationBudgetRejected, err
}

// TypeLines answers the line of an allocation type for the lists that carry it, from the cached lines and rules:
// ok is false (and the lists carry nothing) unless approval is enforced now.
func (s *BudgetService) TypeLines(ctx context.Context) (lookup func(allocationTypeID int) *domain.EngagementBudgetLine, ok bool) {
	if s.EntityNotApplying() || !s.goLive(ctx).Enforcing {
		return nil, false
	}
	y, err := s.pickYear(ctx, 0)
	if err != nil {
		return nil, false
	}
	rules, err := s.typeRules(ctx)
	if err != nil {
		return nil, false
	}
	lines, err := s.lines(ctx, y.Year)
	if err != nil {
		return nil, false
	}
	return func(id int) *domain.EngagementBudgetLine {
		if l := budgetLineOf(rules[id], lines); l != nil {
			return &domain.EngagementBudgetLine{Code: l.Code, Name: budgetLineName(*l)}
		}
		return nil
	}, true
}

// lineRequestAllowed is whether the caller meets an engagement type on the forms: adds allocations to it, or creates
// or edits engagements of it (the existing checks of those paths).
func lineRequestAllowed(p domain.Perms, engagementTypeID int) bool {
	return allocCanAllocate(p, engagementTypeID) || p.Alloc.Has(engagementCreatePrivilege(engagementTypeID)) ||
		engagementCanEdit(p, engagementState{typeID: engagementTypeID})
}

// hasLineInEveryYear reports whether the allocation type has an Active line in every budget year that has lines: a
// trip of a year without one is refused, so a request is still allowed then (not when it only has one in another year).
func (s *BudgetService) hasLineInEveryYear(ctx context.Context, allocationTypeID int) bool {
	years, err := s.years(ctx)
	if err != nil || len(years) == 0 {
		return false
	}
	rules, err := s.typeRules(ctx)
	if err != nil {
		return false
	}
	for _, y := range years {
		lines, err := s.lines(ctx, y.Year)
		if err != nil || budgetLineOf(rules[allocationTypeID], lines) == nil {
			return false
		}
	}
	return true
}

// RequestLine emails the line recipients (the caller copied) asking for the budget line of an allocation type.
// engagementID is optional. sent is false, with a message, when the same type was asked for recently.
func (s *BudgetService) RequestLine(ctx context.Context, p domain.Perms, in domain.BudgetLineRequestInput) (domain.BudgetLineRequestResult, error) {
	none := domain.BudgetLineRequestResult{}
	if in.AllocationTypeID <= 0 {
		return none, budgetBad("Choose the allocation type.")
	}
	types, err := s.entity.AllocationTypes(ctx, engagemententity.AllocationTypeFilter{})
	if err != nil {
		return none, err
	}
	var typ *engagemententity.AllocationType
	for i := range types {
		if types[i].ID == in.AllocationTypeID {
			typ = &types[i]
		}
	}
	// Authorise before anything can differ between an unknown, a forbidden and an existing one: a type the caller
	// may not meet on the forms is a 403 whether it exists or not.
	if typ == nil || !lineRequestAllowed(p, typ.EngagementTypeID) {
		return none, engagementForbidden()
	}
	req := email.BudgetLineRequest{RequesterEmail: p.Email, AllocationTypeID: typ.ID, AllocationType: typ.AllocationTypeName,
		EngagementType: typ.EngagementTypeName}
	// The engagement only adds context. One answer for an unknown, a wrong-type and a forbidden engagement: it is
	// left out of the email, silently, so nothing about it is learned from the response.
	if id := strings.TrimSpace(in.EngagementID); id != "" {
		eng, err := s.entity.AllocationEngagement(ctx, id)
		if err != nil && !allocUpstreamNotFound(err) {
			return none, err
		}
		if err == nil && eng.AllocationTypeID != nil && *eng.AllocationTypeID == typ.ID && lineRequestAllowed(p, eng.EngagementTypeID) {
			req.EngagementID, req.EngagementName = eng.ID, engagementVal(eng.Title)
			if req.EngagementName == "" {
				req.EngagementName = engagementVal(eng.CustomerName)
			}
		}
	}
	if s.hasLineInEveryYear(ctx, typ.ID) {
		return none, &apierror.ConflictError{Msg: "This allocation type already has a budget line."}
	}
	to := s.lineRecipients()
	if len(to) == 0 {
		return none, &apierror.ServiceUnavailableError{Msg: "There is nobody set to receive this request."}
	}
	// The slot is taken before sending, so two requests at once send one email, and freed if the send fails.
	now := s.now()
	s.askedMu.Lock()
	last, asked := s.lineAsked[typ.ID]
	if asked && now.Sub(last) < budgetLineAskEvery {
		s.askedMu.Unlock()
		return domain.BudgetLineRequestResult{Message: "The Travel Team was already informed about this allocation type."}, nil
	}
	if s.lineAsked == nil {
		s.lineAsked = map[int]time.Time{}
	}
	s.lineAsked[typ.ID] = now
	s.askedMu.Unlock()
	if s.people != nil {
		req.RequesterName = engagementVal(s.people.get(ctx, p.Email).Name)
	}
	if err := s.mail.Send(ctx, email.BudgetLineRequestMessage(email.BudgetSettings{Recipients: to, AppBaseURL: s.opts.AppBaseURL}, req)); err != nil {
		slog.ErrorContext(ctx, "budget line request not sent", "allocationType", typ.ID, "errType", fmt.Sprintf("%T", err))
		s.askedMu.Lock()
		if s.lineAsked[typ.ID].Equal(now) {
			delete(s.lineAsked, typ.ID)
		}
		s.askedMu.Unlock()
		return none, err
	}
	return domain.BudgetLineRequestResult{Sent: true}, nil
}
