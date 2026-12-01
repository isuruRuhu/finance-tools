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

package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/config"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/oidc"
)

// budgetRouteEntity serves empty budget data: the routes' gates are what is tested.
type budgetRouteEntity struct{ engagemententity.Client }

func (budgetRouteEntity) RecordAuditEvent(context.Context, domain.AuditEvent) error { return nil }

func (budgetRouteEntity) RolePrivileges(_ context.Context, app domain.App) (map[string][]int, error) {
	if app == domain.AppAllocations {
		return map[string][]int{"wso2-employees": {1}, "allocator": {16}, "app-allocations-admin-super": {23}}, nil
	}
	return map[string][]int{"travel-finance": {35}, "travel-team": {1, 5}, "travel-agent": {4, 6}, "app-travel-admin-super": {29}}, nil
}

func (budgetRouteEntity) LeadershipApprovers(context.Context) ([]string, error) { return nil, nil }

func (budgetRouteEntity) SaveLeadershipApprovers(_ context.Context, e []string, _ string) ([]string, error) {
	return e, nil
}

func (budgetRouteEntity) AllocationBudgets(context.Context, engagemententity.AllocationBudgetFilter) (engagemententity.AllocationBudgetPage, error) {
	return engagemententity.AllocationBudgetPage{}, nil
}

func (budgetRouteEntity) AllocationBudget(context.Context, string) (engagemententity.AllocationBudget, error) {
	y, l := 2027, 1
	return engagemententity.AllocationBudget{AllocationID: "A1", Status: "Pending", BudgetYear: &y, BudgetLineID: &l}, nil
}

func (budgetRouteEntity) RetireBudgetLine(context.Context, int, string) error { return nil }

func (budgetRouteEntity) BudgetsState(context.Context) (engagemententity.BudgetsState, error) {
	from := "2027-01-01T00:00:00Z"
	return engagemententity.BudgetsState{Enabled: true, EffectiveFrom: &from, TablesPresent: true, Applying: true}, nil
}

func (budgetRouteEntity) BudgetYears(context.Context) ([]engagemententity.BudgetYear, error) {
	return []engagemententity.BudgetYear{{Year: 2027, StartDate: "2027-01-01", EndDate: "2027-12-31", IsActive: true}}, nil
}

func (budgetRouteEntity) BudgetLines(context.Context, int, bool) ([]engagemententity.BudgetLine, error) {
	return nil, nil
}

func (budgetRouteEntity) BudgetLedger(context.Context, string, string, bool) (engagemententity.BudgetLedger, error) {
	return engagemententity.BudgetLedger{}, nil
}

func (budgetRouteEntity) BudgetNeedsLineFiltered(context.Context, int, int, int, engagemententity.NeedsLineFilter) (engagemententity.BudgetNeedsLinePage, error) {
	return engagemententity.BudgetNeedsLinePage{}, nil
}

func (budgetRouteEntity) BudgetNeedsLine(context.Context, int, int, int) (engagemententity.BudgetNeedsLinePage, error) {
	return engagemententity.BudgetNeedsLinePage{}, nil
}

func (budgetRouteEntity) BudgetAllocationTypeRules(context.Context) ([]engagemententity.BudgetAllocationTypeRule, error) {
	return nil, nil
}

func (budgetRouteEntity) BudgetRegionRules(context.Context) ([]engagemententity.BudgetRegionRule, error) {
	return []engagemententity.BudgetRegionRule{{Region: "EU"}}, nil
}

func (budgetRouteEntity) BudgetEngagementLine(context.Context, string) (*string, error) {
	return nil, nil
}

func (budgetRouteEntity) AllocationTypes(context.Context, engagemententity.AllocationTypeFilter) ([]engagemententity.AllocationType, error) {
	return nil, nil
}

func (budgetRouteEntity) AllocationEngagement(context.Context, string) (engagemententity.AllocationEngagement, error) {
	return engagemententity.AllocationEngagement{}, nil
}

func (budgetRouteEntity) BudgetTrip(_ context.Context, job string) (engagemententity.BudgetTrip, error) {
	return engagemententity.BudgetTrip{JobNumber: job}, nil
}

func (budgetRouteEntity) BudgetApprovals(context.Context, bool, []int, int, int) (engagemententity.BudgetNeedsLinePage, error) {
	return engagemententity.BudgetNeedsLinePage{}, nil
}

func (budgetRouteEntity) SetBudgetTrip(_ context.Context, job string, _ *int, _ string) (engagemententity.BudgetTrip, error) {
	return engagemententity.BudgetTrip{JobNumber: job}, nil
}

func newBudgetRouter(enabled bool, groups ...string) http.Handler {
	return NewRouter(Deps{
		Verifier: fakeVerifier{claims: oidc.Claims{Email: "mgr@wso2.com", Groups: groups, GroupsPresent: true}},
		Entity:   budgetRouteEntity{},
		Budgets:  config.BudgetConfig{Enabled: enabled, CacheTTL: time.Minute},
		Now:      func() time.Time { return time.Date(2027, 3, 10, 0, 0, 0, 0, time.UTC) },
	})
}

var budgetRoutes = []struct{ method, path, body string }{
	{http.MethodGet, "/budgets/preview?engagementId=E1&travellerEmail=a@wso2.com&startDate=2027-02-01&endDate=2027-02-02", ""},
	{http.MethodGet, "/budgets/summary?year=2027", ""},
	{http.MethodGet, "/budgets/lines?year=2027", ""},
	{http.MethodPost, "/budgets/lines", `{}`},
	{http.MethodPut, "/budgets/lines/1", `{}`},
	{http.MethodDelete, "/budgets/lines/1", ""},
	{http.MethodGet, "/budgets/allocation-type-rules", ""},
	{http.MethodPut, "/budgets/allocation-type-rules/12", `{"ruleKind":"NONE"}`},
	{http.MethodGet, "/budgets/needs-line?year=2027", ""},
	{http.MethodPut, "/travel-requests/TRV-2027-01-0001/budget-line", `{"budgetLineId":1}`},
	{http.MethodGet, "/budgets/approvals", ""},
	{http.MethodPost, "/budgets/trips/TRV-2027-01-0001/approval", `{"decision":"Approved"}`},
	{http.MethodGet, "/budgets/region-rules", ""},
	{http.MethodPost, "/budgets/allocations/A1/approval", `{"decision":"Approved"}`},
	{http.MethodPut, "/budgets/allocations/A1/line", `{"budgetLineId":1}`},
	{http.MethodGet, "/budgets/readiness", ""},
	{http.MethodGet, "/budgets/leadership-approvers", ""},
	{http.MethodPut, "/budgets/leadership-approvers", `{"emails":["l@wso2.com"]}`},
}

func TestBudgetRoutes_OffRegistersNothing(t *testing.T) {
	h := newBudgetRouter(false, "wso2-employees", "app-allocations-admin-super", "app-travel-admin-super", "travel-team")
	for _, c := range budgetRoutes {
		if rec := allocDo(h, c.method, c.path, c.body); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: status = %d, want 404", c.method, c.path, rec.Code)
		}
	}
}

func TestBudgetRoutes_Gates(t *testing.T) {
	employee := newBudgetRouter(true, "wso2-employees")
	for _, c := range budgetRoutes {
		// Every employee passes the owner routes: the service says who owns a line.
		want := http.StatusForbidden
		switch {
		case c.path == "/budgets/approvals":
			want = http.StatusOK
		case strings.HasSuffix(c.path, "/approval"):
			want = http.StatusConflict // the trip or allocation is not waiting (the line is unknown to this fake)
		case c.path == "/travel-requests/TRV-2027-01-0001/budget-line":
			want = http.StatusForbidden // the route gate, 410 once past it
		}
		if rec := allocDo(employee, c.method, c.path, c.body); rec.Code != want {
			t.Errorf("employee %s %s: status = %d, want %d", c.method, c.path, rec.Code, want)
		}
	}
	status := func(h http.Handler, method, path, body string) int { return allocDo(h, method, path, body).Code }

	// Travel 35 sees the summary, the list and the pickers, and cannot write.
	viewer := newBudgetRouter(true, "travel-finance")
	for _, p := range []string{"/budgets/summary?year=2027", "/budgets/needs-line?year=2027", "/budgets/lines?year=2027"} {
		if got := status(viewer, http.MethodGet, p, ""); got != http.StatusOK {
			t.Errorf("viewer %s = %d", p, got)
		}
	}
	for _, c := range budgetRoutes[3:5] {
		if got := status(viewer, c.method, c.path, c.body); got != http.StatusForbidden {
			t.Errorf("viewer %s %s = %d", c.method, c.path, got)
		}
	}
	// Only a super admin of both apps changes a line, and on a travel request only a pre-existing rejected one:
	// the gate is the budget admin's, the service refuses any trip that is not rejected (409).
	for _, who := range []string{"travel-team", "allocator"} {
		h := newBudgetRouter(true, who)
		if rec := allocDo(h, http.MethodPut, "/travel-requests/TRV-1/budget-line", `{"budgetLineId":1}`); rec.Code != http.StatusForbidden {
			t.Errorf("%s set line = %d", who, rec.Code)
		}
	}
	admin := newBudgetRouter(true, "app-travel-admin-super", "app-allocations-admin-super")
	if rec := allocDo(admin, http.MethodPut, "/travel-requests/TRV-1/budget-line", `{"budgetLineId":1}`); rec.Code != http.StatusConflict {
		t.Errorf("super admin, a trip that is not rejected = %d", rec.Code)
	}
	if got := status(viewer, http.MethodPut, "/travel-requests/TRV-1/budget-line", `{"budgetLineId":1}`); got != http.StatusForbidden {
		t.Errorf("viewer set line = %d", got)
	}
	// An allocator gets the preview and the picker only.
	allocator := newBudgetRouter(true, "allocator")
	if got := status(allocator, http.MethodGet, budgetRoutes[0].path, ""); got != http.StatusOK {
		t.Errorf("allocator preview = %d", got)
	}
	if got := status(allocator, http.MethodGet, "/budgets/lines", ""); got != http.StatusOK {
		t.Errorf("allocator lines = %d", got)
	}
	if got := status(allocator, http.MethodGet, "/budgets/summary", ""); got != http.StatusForbidden {
		t.Errorf("allocator summary = %d", got)
	}
	// Nobody but a super admin of both apps changes a line on an allocation: the creator, the Travel Team, an owner.
	for _, who := range []string{"allocator", "travel-team", "travel-agent", "wso2-employees"} {
		if got := status(newBudgetRouter(true, who), http.MethodPut, "/budgets/allocations/A1/line", `{"budgetLineId":1}`); got != http.StatusForbidden {
			t.Errorf("%s change allocation line = %d", who, got)
		}
	}
	// Travel Agents neither see budgets nor decide.
	agent := newBudgetRouter(true, "travel-agent")
	if got := status(agent, http.MethodGet, "/budgets/summary", ""); got != http.StatusForbidden {
		t.Errorf("agent summary = %d", got)
	}
	if got := status(agent, http.MethodPost, "/budgets/allocations/A1/approval", `{"decision":"Approved"}`); got != http.StatusForbidden {
		t.Errorf("agent decision = %d", got)
	}
	one := newBudgetRouter(true, "app-travel-admin-super")
	if got := status(one, http.MethodDelete, "/budgets/lines/1", ""); got != http.StatusForbidden {
		t.Errorf("one group delete = %d, want the service 403", got)
	}
	both := newBudgetRouter(true, "app-travel-admin-super", "app-allocations-admin-super")
	if got := status(both, http.MethodDelete, "/budgets/lines/1", ""); got != http.StatusNoContent {
		t.Errorf("admin delete = %d", got)
	}
	if got := status(both, http.MethodGet, "/budgets/allocation-type-rules", ""); got != http.StatusOK {
		t.Errorf("admin rules = %d", got)
	}
	if got := status(both, http.MethodPut, "/budgets/leadership-approvers", `{"emails":["l@wso2.com"]}`); got != http.StatusOK {
		t.Errorf("admin leadership = %d", got)
	}
	if got := status(newBudgetRouter(true, "wso2-employees"), http.MethodGet, "/budgets/leadership-approvers", ""); got != http.StatusForbidden {
		t.Errorf("employee leadership = %d", got)
	}
	if got := status(newBudgetRouter(true, "wso2-employees"), http.MethodGet, "/budgets/readiness", ""); got != http.StatusForbidden {
		t.Errorf("employee readiness = %d", got)
	}
	if rec := allocDo(both, http.MethodPost, "/budgets/lines", `{"bogus":1}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Unknown field") {
		t.Errorf("unknown field = %d %s", rec.Code, rec.Body)
	}
}
