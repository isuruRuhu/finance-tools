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
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/repository"
)

// saveBudgetSettings remembers every package-level budget setting a test may change and restores exactly those
// values (a nil go-live instant included) when the test ends.
func saveBudgetSettings(t *testing.T) {
	t.Helper()
	enabled, from := repository.BudgetsFlag(), repository.BudgetsEffectiveFrom()
	tables, approval, allocation := repository.HasBudgetTables(), repository.HasBudgetApproval(), repository.HasAllocationBudget()
	t.Cleanup(func() {
		repository.SetBudgetsEnabled(enabled)
		repository.SetBudgetsEffectiveFrom(from)
		repository.SetBudgetTables(tables)
		repository.SetBudgetApproval(approval)
		repository.SetAllocationBudget(allocation)
	})
}

// A configured go-live instant with a fraction of a second is reported as it is, so it round-trips.
func TestBudgetsState_KeepsAFractionalInstant(t *testing.T) {
	saveBudgetSettings(t)
	repository.ConfigureBudgets(true, time.Date(2027, 1, 1, 0, 0, 0, 500_000_000, time.UTC))
	st := NewAllocationBudgetService(nil).State()
	if st.EffectiveFrom == nil || *st.EffectiveFrom != "2027-01-01T00:00:00.5Z" {
		t.Fatalf("effectiveFrom = %v", st.EffectiveFrom)
	}
	got, err := time.Parse(time.RFC3339, *st.EffectiveFrom)
	if err != nil || got.Nanosecond() != 500_000_000 {
		t.Errorf("parse = %v %v", got, err)
	}
}

// An explicit empty allocationIds names nothing, so the repository (a full pass) is never reached.
func TestReconcile_AnEmptyAllocationIDsListDoesNothing(t *testing.T) {
	saveBudgetSettings(t)
	repository.SetBudgetTables(true)
	repository.SetAllocationBudget(true)
	out, err := NewAllocationBudgetService(nil).Reconcile(context.Background(),
		domain.BudgetReconcileRequest{UpdatedBy: "x", AllocationIDs: []string{}})
	if err != nil || out.Capped || len(out.Results) != 0 {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}
