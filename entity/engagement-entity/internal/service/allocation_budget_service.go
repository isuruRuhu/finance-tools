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
	"net/mail"
	"sort"
	"strings"
	"time"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/repository"
)

// AllocationBudgetService is the budget decision of an allocation and the
// leadership approvers. Every method answers 503 until v1.2.3 has run.
type AllocationBudgetService interface {
	List(ctx context.Context, f domain.AllocationBudgetFilter) (domain.AllocationBudgetsResponse, error)
	Get(ctx context.Context, allocationID string) (domain.AllocationBudget, error)
	Decide(ctx context.Context, allocationID string,
		in domain.AllocationBudgetDecisionRequest) (domain.AllocationBudgetDecision, error)
	ChangeLine(ctx context.Context, allocationID string,
		in domain.AllocationBudgetLineRequest) (domain.AllocationBudgetDecision, error)
	Reconcile(ctx context.Context, in domain.BudgetReconcileRequest) (domain.BudgetReconcile, error)
	LeadershipApprovers(ctx context.Context) (domain.BudgetLeadershipApprovers, error)
	State() domain.BudgetsState
	PendingNotifications(ctx context.Context, limit int) (domain.BudgetNotificationsPending, error)
	ClaimNotification(ctx context.Context, allocationID string,
		in domain.BudgetNotificationClaim) (domain.BudgetNotificationClaimResult, error)
	NotificationDone(ctx context.Context, allocationID string, in domain.BudgetNotificationClaim) error
	ReleaseNotification(ctx context.Context, allocationID string, in domain.BudgetNotificationClaim) error
	SaveLeadershipApprovers(ctx context.Context, in domain.BudgetLeadershipRequest) (domain.BudgetLeadershipApprovers,
		error)
}

// allocationBudgetService is the budget decision of an allocation and the leadership approvers, over the repository.
type allocationBudgetService struct {
	repo repository.AllocationBudgetRepository
}

// NewAllocationBudgetService constructs an AllocationBudgetService.
func NewAllocationBudgetService(repo repository.AllocationBudgetRepository) AllocationBudgetService {
	return &allocationBudgetService{repo: repo}
}

// allocationBudgetReady refuses with a 503 until the budget tables and the allocation budget tables exist.
func allocationBudgetReady() error {
	if err := budgetReady(); err != nil {
		return err
	}
	if !repository.HasAllocationBudget() {
		return repository.ErrBudgetNoAllocation
	}
	return nil
}

var allocationBudgetStatuses = []string{domain.AllocationBudgetNoLine, domain.AllocationBudgetPending,
	domain.AllocationBudgetPendingLeadership, domain.AllocationBudgetApproved, domain.AllocationBudgetRejected,
	domain.AllocationBudgetWithdrawn}

// List validates the filter and pages through the budget rows.
func (s *allocationBudgetService) List(ctx context.Context,
	f domain.AllocationBudgetFilter) (domain.AllocationBudgetsResponse, error) {
	none := domain.AllocationBudgetsResponse{Items: []domain.AllocationBudget{}}
	if err := allocationBudgetReady(); err != nil {
		return none, err
	}
	for i, st := range f.Statuses {
		c, ok := canonical(strings.TrimSpace(st), allocationBudgetStatuses...)
		if !ok {
			return none, budgetBad("status must be NoLine, Pending, PendingLeadership, Approved, Rejected, Withdrawn or decided.")
		}
		f.Statuses[i] = c
	}
	if f.Limit <= 0 {
		f.Limit = domain.BudgetListDefault
	}
	if f.Limit > domain.BudgetListMax {
		f.Limit = domain.BudgetListMax
	}
	if f.Offset < 0 {
		return none, budgetBad("offset must be 0 or more")
	}
	items, total, err := s.repo.List(ctx, f)
	return domain.AllocationBudgetsResponse{Items: items, Total: total}, err
}

// Get returns the budget row of an allocation, a 404 when there is none.
func (s *allocationBudgetService) Get(ctx context.Context, id string) (domain.AllocationBudget, error) {
	if err := allocationBudgetReady(); err != nil {
		return domain.AllocationBudget{}, err
	}
	b, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.AllocationBudget{}, err
	}
	if b == nil {
		return domain.AllocationBudget{}, budgetNotFound("Allocation budget")
	}
	return *b, nil
}

// allocationBudgetMapErr turns the repository's not found into a 404.
func allocationBudgetMapErr(err error) error {
	if errors.Is(err, repository.ErrBudgetNotFound) {
		return budgetNotFound("Allocation budget")
	}
	return err
}

// Decide validates one owner or leadership decision and applies it through the repository.
func (s *allocationBudgetService) Decide(ctx context.Context, id string,
	in domain.AllocationBudgetDecisionRequest) (domain.AllocationBudgetDecision, error) {
	none := domain.AllocationBudgetDecision{}
	if err := allocationBudgetReady(); err != nil {
		return none, err
	}
	stage, ok := canonical(strings.TrimSpace(strings.ToUpper(in.Stage)), domain.BudgetStageOwner,
		domain.BudgetStageLeadership)
	if !ok {
		return none, budgetBad("stage must be OWNER or LEADERSHIP.")
	}
	d, ok := canonical(strings.TrimSpace(in.Decision), domain.BudgetApprovalApproved, domain.BudgetApprovalRejected)
	if !ok {
		return none, budgetBad("decision must be Approved or Rejected.")
	}
	in.Stage, in.Decision, in.Reason = stage, d, budgetBlank(in.Reason)
	if in.Reason != nil && len([]rune(*in.Reason)) > 500 {
		return none, budgetBad("The reason can have at most 500 characters.")
	}
	if in.BudgetLineID <= 0 {
		return none, budgetBad("budgetLineId is required.")
	}
	if strings.TrimSpace(in.DecidedBy) == "" {
		return none, budgetBad("decidedBy is required.")
	}
	if stage == domain.BudgetStageLeadership {
		in.OverBudget = false // only the owner stage sends a trip to leadership
	}
	out, err := s.repo.Decide(ctx, id, in)
	return out, allocationBudgetMapErr(err)
}

// ChangeLine validates the line and restarts a Rejected allocation on it (a super admin's act, checked by the backend).
func (s *allocationBudgetService) ChangeLine(ctx context.Context, id string,
	in domain.AllocationBudgetLineRequest) (domain.AllocationBudgetDecision, error) {
	if err := allocationBudgetReady(); err != nil {
		return domain.AllocationBudgetDecision{}, err
	}
	if in.BudgetLineID <= 0 {
		return domain.AllocationBudgetDecision{}, budgetBad("budgetLineId is required.")
	}
	out, err := s.repo.ChangeLine(ctx, id, in.BudgetLineID, in.UpdatedBy)
	return out, allocationBudgetMapErr(err)
}

// LeadershipApprovers returns the leadership approvers' emails.
func (s *allocationBudgetService) LeadershipApprovers(ctx context.Context) (domain.BudgetLeadershipApprovers, error) {
	if err := allocationBudgetReady(); err != nil {
		return domain.BudgetLeadershipApprovers{Emails: []string{}}, err
	}
	e, err := s.repo.LeadershipApprovers(ctx)
	return domain.BudgetLeadershipApprovers{Emails: e}, err
}

// SaveLeadershipApprovers validates, sorts and saves the leadership approvers.
func (s *allocationBudgetService) SaveLeadershipApprovers(ctx context.Context,
	in domain.BudgetLeadershipRequest) (domain.BudgetLeadershipApprovers, error) {
	none := domain.BudgetLeadershipApprovers{Emails: []string{}}
	if err := allocationBudgetReady(); err != nil {
		return none, err
	}
	seen, emails := map[string]bool{}, []string{}
	for _, raw := range in.Emails {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" {
			continue
		}
		if a, err := mail.ParseAddress(e); err != nil || a.Address != e || len(e) > 255 {
			return none, budgetBad("emails must be valid email addresses.")
		}
		if !seen[e] {
			seen[e] = true
			emails = append(emails, e)
		}
	}
	if len(emails) > domain.BudgetLeadershipMax {
		return none, budgetBad(fmt.Sprintf("There can be %d leadership approvers at most.", domain.BudgetLeadershipMax))
	}
	sort.Strings(emails)
	if err := s.repo.SaveLeadershipApprovers(ctx, emails, in.UpdatedBy); err != nil {
		return none, err
	}
	return domain.BudgetLeadershipApprovers{Emails: emails}, nil
}

// Reconcile validates the request and runs one reconciliation pass.
func (s *allocationBudgetService) Reconcile(ctx context.Context,
	in domain.BudgetReconcileRequest) (domain.BudgetReconcile, error) {
	if err := allocationBudgetReady(); err != nil {
		return domain.BudgetReconcile{Results: []domain.AllocationBudgetDecision{}}, err
	}
	if in.AllocationTypeID < 0 {
		return domain.BudgetReconcile{}, budgetBad("allocationTypeId must be 0 or more.")
	}
	if in.AllocationIDs != nil && len(in.AllocationIDs) == 0 {
		// An explicit empty list names nothing: it is not "everything".
		return domain.BudgetReconcile{Results: []domain.AllocationBudgetDecision{}, DryRun: in.DryRun}, nil
	}
	return s.repo.Reconcile(ctx, in)
}

// State reports whether this entity applies budgets. It never fails: it is the
// way to see that the tables are missing or the setting is wrong.
func (s *allocationBudgetService) State() domain.BudgetsState {
	st := domain.BudgetsState{Enabled: repository.BudgetsFlag(),
		TablesPresent: repository.HasBudgetTables() && repository.HasBudgetApproval() &&
			repository.HasAllocationBudget(), Applying: repository.BudgetsApply()}
	if t := repository.BudgetsEffectiveFrom(); t != nil {
		v := t.UTC().Format(time.RFC3339Nano) // keeps a fractional instant
		st.EffectiveFrom = &v
	}
	return st
}

// notificationClaim validates a claim body.
func notificationClaim(in domain.BudgetNotificationClaim) error {
	if strings.TrimSpace(in.ClaimID) == "" || len(in.ClaimID) > 36 || strings.TrimSpace(in.StateKey) == "" || len(in.StateKey) > 40 {
		return budgetBad("claimId (36 characters at most) and stateKey (40 at most) are required.")
	}
	return nil
}

// PendingNotifications lists the states whose email nobody sent, a page at a time.
func (s *allocationBudgetService) PendingNotifications(ctx context.Context,
	limit int) (domain.BudgetNotificationsPending, error) {
	none := domain.BudgetNotificationsPending{Items: []domain.AllocationBudget{}}
	if err := allocationBudgetReady(); err != nil {
		return none, err
	}
	if limit <= 0 || limit > domain.BudgetNotificationPageMax {
		limit = domain.BudgetNotificationPageDefault
	}
	items, err := s.repo.PendingNotifications(ctx, limit, domain.BudgetNotificationGraceSeconds)
	if err != nil {
		return none, err
	}
	return domain.BudgetNotificationsPending{Items: items}, nil
}

// ClaimNotification validates a claim and makes the caller the sender of that state's email if it is still unsent.
func (s *allocationBudgetService) ClaimNotification(ctx context.Context, id string,
	in domain.BudgetNotificationClaim) (domain.BudgetNotificationClaimResult, error) {
	if err := allocationBudgetReady(); err != nil {
		return domain.BudgetNotificationClaimResult{}, err
	}
	if err := notificationClaim(in); err != nil {
		return domain.BudgetNotificationClaimResult{}, err
	}
	ok, err := s.repo.ClaimNotification(ctx, id, in)
	return domain.BudgetNotificationClaimResult{Claimed: ok}, err
}

// NotificationDone validates and records that a claimed email was sent.
func (s *allocationBudgetService) NotificationDone(ctx context.Context, id string,
	in domain.BudgetNotificationClaim) error {
	if err := allocationBudgetReady(); err != nil {
		return err
	}
	if err := notificationClaim(in); err != nil {
		return err
	}
	return s.repo.NotificationDone(ctx, id, in)
}

// ReleaseNotification validates and releases a claim after a failed send.
func (s *allocationBudgetService) ReleaseNotification(ctx context.Context, id string,
	in domain.BudgetNotificationClaim) error {
	if err := allocationBudgetReady(); err != nil {
		return err
	}
	if err := notificationClaim(in); err != nil {
		return err
	}
	return s.repo.ReleaseNotification(ctx, id, in)
}
