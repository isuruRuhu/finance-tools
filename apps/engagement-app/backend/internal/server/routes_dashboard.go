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

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/handler"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/service"
)

// registerDashboardRoutes registers the dashboard screen area's routes. The area
// owns this file: its dependency graph (service → handler) and its routes
// live here, each behind a.handle / a.handleIdem with its legacy gate.
func registerDashboardRoutes(a *area) {
	svc := service.NewDashboardService(a.Entity, a.HR, a.Converter, a.Now, service.WithNoValidVisaID(a.Travel.NoValidVisaID),
		service.WithCacheTTL(a.DashboardCacheTTL), service.WithRateCache(a.Rates))
	if inv, ok := svc.(service.CacheInvalidator); ok {
		a.invalidateDashboard = inv.InvalidateCache
	}
	if w, ok := svc.(interface{ WarmTravelCosts(context.Context) }); ok && a.Background != nil {
		w.WarmTravelCosts(a.Background)
	}
	h := handler.NewDashboardHandler(svc)

	// Dashboard: Allocations "Dashboard Page" (1, every employee) or a travel
	// agent (Travel 18). Each section is then gated on the caller's own
	// privileges in the service.
	a.handle("GET /dashboard", domain.Gate{domain.AppAllocations: {1}, domain.AppTravel: {18}}, h.Get)
	// The legacy Allocations dashboard: Dashboard Page (1).
	a.handle("GET /dashboard/allocations-today", domain.Gate{domain.AppAllocations: {1}}, h.AllocationsToday)
	// Me overview card: any employee (Allocations 1 or My Travel Requests 49).
	a.handle("GET /me/overview", domain.Gate{domain.AppAllocations: {1}, domain.AppTravel: {49}}, h.MeOverview)

	// Travel Costs (Release 2): finance groups and the Travel Super Admin. The
	// route gate is the effective Travel 1, 39 or 41 (a Travel Super Admin may not hold 39 or 41); the service then checks the
	// finance group or the Travel Super Admin and answers 403 otherwise.
	costGate := domain.Gate{domain.AppTravel: {1, 39, 41}}
	// Total cost so far of one travel request: the same gate as the request
	// itself, and the service applies its full / agency / own scope.
	a.handleAudited("GET /travel-requests/{jobNumber}/cost-summary", domain.Gate{domain.AppTravel: {1, 2, 5, 18, 36}},
		auditOne(domain.AuditView, "travel_cost", "jobNumber"), h.JobCostSummary)
	a.handleCSVReport("GET /dashboard/travel-costs", costGate, auditExport("travel_cost", "travel-costs"), h.TravelCosts)
	a.handleCSVReport("GET /dashboard/travel-costs/transactions", costGate, auditExport("travel_cost", "travel-cost-transactions"), h.CostTransactions)
}
