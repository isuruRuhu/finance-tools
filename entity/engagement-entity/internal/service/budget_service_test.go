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
	"testing"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/repository"
)

type fakeBudgetRepo struct {
	repository.BudgetRepository
	lines     map[int]domain.BudgetLine
	trip      domain.BudgetTrip
	tripErr   error
	codes     map[string]bool
	saved     *domain.BudgetAllocationTypeRuleRequest
	tripLine  *int
	tripSaved bool
}

func (f *fakeBudgetRepo) Years(context.Context) ([]domain.BudgetYear, error) {
	return []domain.BudgetYear{{Year: 2027}}, nil
}

func (f *fakeBudgetRepo) Line(_ context.Context, id int) (domain.BudgetLine, error) {
	l, ok := f.lines[id]
	if !ok {
		return l, repository.ErrBudgetNotFound
	}
	return l, nil
}

func (f *fakeBudgetRepo) LineCodeExists(_ context.Context, c string) (bool, error) {
	return f.codes[c], nil
}

func (f *fakeBudgetRepo) Trip(context.Context, string) (domain.BudgetTrip, error) {
	return f.trip, f.tripErr
}

func (f *fakeBudgetRepo) SetTripLine(_ context.Context, _ string, _, line *int, _ string) error {
	f.tripLine, f.tripSaved = line, true
	return nil
}

func (f *fakeBudgetRepo) SaveAllocationTypeRule(_ context.Context, _ int,
	in domain.BudgetAllocationTypeRuleRequest) error {
	f.saved = &in
	return nil
}

func (f *fakeBudgetRepo) CreateLine(context.Context, domain.BudgetLineCreateRequest) (int, error) {
	return 1, nil
}

func withTables(t *testing.T, present bool) {
	t.Helper()
	was := repository.HasBudgetTables()
	repository.SetBudgetTables(present)
	t.Cleanup(func() { repository.SetBudgetTables(was) })
}

func isBad(err error) bool {
	var ve *apierror.ValidationError
	return errors.As(err, &ve)
}

func TestBudgetService_WithoutTablesEveryCallIs503(t *testing.T) {
	withTables(t, false)
	s := NewBudgetService(&fakeBudgetRepo{})
	ctx := context.Background()
	_, e1 := s.Years(ctx)
	_, e2 := s.Lines(ctx, 2027, false)
	_, e3 := s.Trip(ctx, "TRV-1")
	_, e4 := s.Ledger(ctx, domain.BudgetLedgerFilter{})
	for i, e := range []error{e1, e2, e3, e4} {
		if !errors.Is(e, repository.ErrBudgetNoTables) {
			t.Errorf("call %d: err = %v, want ErrBudgetNoTables", i, e)
		}
	}
}

func TestBudgetService_RuleValidation(t *testing.T) {
	withTables(t, true)
	f := &fakeBudgetRepo{codes: map[string]bool{"SALES_EU": true}}
	s := NewBudgetService(f)
	ctx := context.Background()
	eu, bogus := "SALES_EU", "NOPE"
	for name, in := range map[string]domain.BudgetAllocationTypeRuleRequest{
		"unknown kind":                      {RuleKind: "MAYBE"},
		"LINE without code":                 {RuleKind: "LINE"},
		"a rule kind that no longer exists": {RuleKind: "REGION"},
		"code with NONE":                    {RuleKind: "NONE", LineCode: &eu},
		"unknown code":                      {RuleKind: "LINE", LineCode: &bogus},
	} {
		if _, err := s.SaveAllocationTypeRule(ctx, 12, in); !isBad(err) {
			t.Errorf("%s: err = %v, want 400", name, err)
		}
	}
	if f.saved != nil {
		t.Error("an invalid rule was saved")
	}
	r, err := s.SaveAllocationTypeRule(ctx, 12, domain.BudgetAllocationTypeRuleRequest{RuleKind: "line", LineCode: &eu})
	if err != nil || r.RuleKind != "LINE" || f.saved == nil {
		t.Fatalf("valid LINE: %+v, %v", r, err)
	}
	if _, err := s.SaveAllocationTypeRule(ctx, 12, domain.BudgetAllocationTypeRuleRequest{RuleKind: "NONE"}); err != nil {
		t.Errorf("NONE without code: %v", err)
	}
}

func TestBudgetHolders(t *testing.T) {
	got, err := budgetHolders(&[]string{" B@wso2.com", "a@wso2.com", "b@WSO2.com", ""})
	if err != nil || len(*got) != 2 || (*got)[0] != "a@wso2.com" || (*got)[1] != "b@wso2.com" {
		t.Fatalf("got %v, %v", got, err)
	}
	if got, err := budgetHolders(nil); got != nil || err != nil {
		t.Errorf("nil: %v, %v", got, err)
	}
	if _, err := budgetHolders(&[]string{"not an email"}); err == nil {
		t.Error("bad email accepted")
	}
	many := []string{}
	for i := 0; i < 11; i++ {
		many = append(many, fmt.Sprintf("u%d@wso2.com", i))
	}
	if _, err := budgetHolders(&many); err == nil {
		t.Error("11 holders accepted")
	}
}

func TestBudgetService_CreateLineValidation(t *testing.T) {
	withTables(t, true)
	s := NewBudgetService(&fakeBudgetRepo{lines: map[int]domain.BudgetLine{1: {ID: 1}}})
	ok := domain.BudgetLineCreateRequest{Year: 2027, Code: "X", FunctionName: "Sales", SubFunction: "X", AmountUSD: 10}
	if _, err := s.CreateLine(context.Background(), ok); err != nil {
		t.Fatalf("valid: %v", err)
	}
	for name, mut := range map[string]func(*domain.BudgetLineCreateRequest){
		"unknown year":    func(r *domain.BudgetLineCreateRequest) { r.Year = 1999 },
		"negative amount": func(r *domain.BudgetLineCreateRequest) { r.AmountUSD = -1 },
		"blank code":      func(r *domain.BudgetLineCreateRequest) { r.Code = " " },
		"blank function":  func(r *domain.BudgetLineCreateRequest) { r.FunctionName = "" },
	} {
		in := ok
		mut(&in)
		if _, err := s.CreateLine(context.Background(), in); !isBad(err) {
			t.Errorf("%s: err = %v, want 400", name, err)
		}
	}
}

func TestBudgetService_LedgerValidation(t *testing.T) {
	withTables(t, true)
	s := NewBudgetService(&fakeBudgetRepo{})
	ctx := context.Background()
	for _, f := range []domain.BudgetLedgerFilter{
		{}, {From: "2027-01-01"}, {From: "2027-02-01", To: "2027-01-01"}, {From: "2020-01-01", To: "2027-01-01"},
	} {
		if _, err := s.Ledger(ctx, f); !isBad(err) {
			t.Errorf("%+v: err = %v, want 400", f, err)
		}
	}
}

type approvalRepo struct {
	fakeBudgetRepo
	updated *domain.BudgetLineUpdateRequest
}

func (a *approvalRepo) UpdateLine(_ context.Context, _ int, in domain.BudgetLineUpdateRequest) error {
	a.updated = &in
	return nil
}

// A line can never require approval without an owner.
func TestBudgetService_ApprovalNeedsAnOwner(t *testing.T) {
	withTables(t, true)
	ctx := context.Background()
	yes, no := true, false
	owner, none := []string{"o@wso2.com"}, []string{}
	cur := domain.BudgetLine{ID: 7, Year: 2027, HolderEmails: owner, ApprovalRequired: true}
	r := &approvalRepo{fakeBudgetRepo: fakeBudgetRepo{lines: map[int]domain.BudgetLine{7: cur, 1: {ID: 1, Year: 2027}}}}
	s := NewBudgetService(r)
	upd := func(h *[]string, a *bool) error {
		_, err := s.UpdateLine(ctx, 7,
			domain.BudgetLineUpdateRequest{FunctionName: "Sales", SubFunction: "EU", Status: "Active", HolderEmails: h,
				ApprovalRequired: a})
		return err
	}
	if err := upd(&none, nil); !isBad(err) {
		t.Errorf("removing the last owner while approval is on: %v, want 400", err)
	}
	if err := upd(&none, &yes); !isBad(err) {
		t.Errorf("approval on without owners: %v, want 400", err)
	}
	if err := upd(&none, &no); err != nil {
		t.Errorf("owners removed with approval off: %v", err)
	}
	if err := upd(&owner, nil); err != nil {
		t.Errorf("owner kept: %v", err)
	}
	if _, err := s.CreateLine(ctx,
		domain.BudgetLineCreateRequest{Year: 2027, Code: "X", FunctionName: "Sales", SubFunction: "X",
			ApprovalRequired: &yes}); !isBad(err) {
		t.Errorf("create with approval and no owner: %v, want 400", err)
	}
	if _, err := s.CreateLine(ctx,
		domain.BudgetLineCreateRequest{Year: 2027, Code: "X", FunctionName: "Sales", SubFunction: "X",
			ApprovalRequired: &yes, HolderEmails: &owner}); err != nil {
		t.Errorf("create with approval and an owner: %v", err)
	}
}
