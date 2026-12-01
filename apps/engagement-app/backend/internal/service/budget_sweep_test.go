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

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

func reconcileCount(f *budgetFake) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reconciles
}

// RunSweep runs a pass at start and then on every tick, a panic in a pass is recovered and the loop goes on, and
// cancelling the context stops it.
func TestRunSweep_RunsEveryIntervalSurvivesAPanicAndStopsWithItsContext(t *testing.T) {
	f := newBudgetFake()
	f.panicState = 1 // the first pass's state read explodes
	bs := svcAt(f, afterGoLive)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bs.RunSweep(ctx, 20*time.Millisecond)
	deadline := time.Now().Add(3 * time.Second)
	for reconcileCount(f) < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if reconcileCount(f) < 3 {
		t.Fatalf("the loop did not go on after a panic: %d passes", reconcileCount(f))
	}
	cancel()
	time.Sleep(60 * time.Millisecond)
	n := reconcileCount(f)
	time.Sleep(100 * time.Millisecond)
	if reconcileCount(f) != n {
		t.Errorf("the loop kept running after its context ended: %d then %d", n, reconcileCount(f))
	}
}

// While the entity has no budget tables a decision answers a clear 409 (nothing was changed), never a raw 503.
func TestDecideAllocation_WhileTheEntityHasNoTablesIsAConflict(t *testing.T) {
	f := newFlow(true, true)
	f.bf.failAllocBudget = &apierror.UpstreamError{Service: "e", StatusCode: 503, Reason: budgetTablesMissingReason}
	_, err := f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"})
	if !isConflict(err) {
		t.Fatalf("err = %v, want the 409 budgets are not active", err)
	}
	// Any other failure of the entity stays what it is.
	f.bf.failAllocBudget = upstream(500)
	if _, err = f.bs.DecideAllocation(context.Background(), ownerPerms("owner1@wso2.com"), "A0000000099",
		domain.BudgetApprovalDecide{Decision: "approved"}); isConflict(err) {
		t.Errorf("a 500 must not look like not active: %v", err)
	}
}

// The dashboard and the budgets share ONE rate resolver: the instance given with WithRateCache is the one the
// dashboard service uses (so a rate looked up for one is not looked up again for the other).
func TestWithRateCache_TheDashboardUsesTheSharedResolver(t *testing.T) {
	shared := NewRateCache(nil, nil)
	svc := NewDashboardService(nil, nil, nil, nil, WithRateCache(shared))
	if got := svc.(*dashboardService).rates; got != shared {
		t.Errorf("the dashboard built its own resolver instead of using the shared one")
	}
	if own := NewDashboardService(nil, nil, nil, nil).(*dashboardService).rates; own == shared {
		t.Errorf("without the option each dashboard service has its own")
	}
}
