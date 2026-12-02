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
package handler

import (
	"errors"
	"net/http"
	"strings"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/repository"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/service"
)

// BudgetHandler serves the /budgets endpoints.
type BudgetHandler struct{ svc service.BudgetService }

// NewBudgetHandler constructs a BudgetHandler.
func NewBudgetHandler(svc service.BudgetService) *BudgetHandler { return &BudgetHandler{svc: svc} }

// fail maps an error to its response. The missing-tables refusal keeps its
// message (run the DDL), unlike other 503s.
func (h *BudgetHandler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, repository.ErrBudgetNoTables) {
		writeBudgetTablesMissing(w, repository.ErrBudgetNoTables.Msg)
		return
	}
	writeServiceError(w, r, err)
}

// reply writes v as JSON, or the error through fail.
func (h *BudgetHandler) reply(w http.ResponseWriter, r *http.Request, v any, err error) {
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, v)
}

// budgetPathText reads a non-empty path value of at most 255 characters, writing the 400 itself.
func budgetPathText(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	v := strings.TrimSpace(r.PathValue(name))
	if v == "" || len(v) > 255 {
		writeServiceError(w, r, &apierror.ValidationError{Msg: "invalid " + name})
		return "", false
	}
	return v, true
}

// Years handles GET /budgets/years.
func (h *BudgetHandler) Years(w http.ResponseWriter, r *http.Request) {
	resp, err := h.svc.Years(r.Context())
	h.reply(w, r, resp, err)
}

// Lines handles GET /budgets/lines?year=&includeRetired=&ensureYear=. ensureYear=true first rolls the year over when
// it has no lines (the budget preview and the decisions need it; a plain read never writes).
func (h *BudgetHandler) Lines(w http.ResponseWriter, r *http.Request) {
	year, err := dashboardInt(r.URL.Query(), "year")
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	retired, err := dashboardBool(r.URL.Query(), "includeRetired")
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	ensure, err := dashboardBool(r.URL.Query(), "ensureYear")
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if ensure && year > 0 {
		if err := h.svc.EnsureYear(r.Context(), year); err != nil {
			h.fail(w, r, err)
			return
		}
	}
	resp, err := h.svc.Lines(r.Context(), year, retired)
	h.reply(w, r, resp, err)
}

// CreateLine handles POST /budgets/lines.
func (h *BudgetHandler) CreateLine(w http.ResponseWriter, r *http.Request) {
	var req domain.BudgetLineCreateRequest
	if !decodeRequest(w, r, &req) {
		return
	}
	resp, err := h.svc.CreateLine(r.Context(), req)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	engagementWriteCreated(w, resp)
}

// UpdateLine handles PUT /budgets/lines/{id}.
func (h *BudgetHandler) UpdateLine(w http.ResponseWriter, r *http.Request) {
	id, ok := referencePathInt(w, r, "id")
	if !ok {
		return
	}
	var req domain.BudgetLineUpdateRequest
	if !decodeRequest(w, r, &req) {
		return
	}
	resp, err := h.svc.UpdateLine(r.Context(), id, req)
	h.reply(w, r, resp, err)
}

// RetireLine handles DELETE /budgets/lines/{id}.
func (h *BudgetHandler) RetireLine(w http.ResponseWriter, r *http.Request) {
	id, ok := referencePathInt(w, r, "id")
	if !ok {
		return
	}
	var req domain.BudgetLineRetireRequest
	if !decodeRequest(w, r, &req) {
		return
	}
	if err := h.svc.RetireLine(r.Context(), id, req.UpdatedBy); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// AllocationTypeRules handles GET /budgets/allocation-type-rules.
func (h *BudgetHandler) AllocationTypeRules(w http.ResponseWriter, r *http.Request) {
	resp, err := h.svc.AllocationTypeRules(r.Context())
	h.reply(w, r, resp, err)
}

// SaveAllocationTypeRule handles PUT /budgets/allocation-type-rules/{allocationTypeId}.
func (h *BudgetHandler) SaveAllocationTypeRule(w http.ResponseWriter, r *http.Request) {
	id, ok := referencePathInt(w, r, "allocationTypeId")
	if !ok {
		return
	}
	var req domain.BudgetAllocationTypeRuleRequest
	if !decodeRequest(w, r, &req) {
		return
	}
	resp, err := h.svc.SaveAllocationTypeRule(r.Context(), id, req)
	h.reply(w, r, resp, err)
}

// Trip handles GET /budgets/trips/{jobNumber}.
func (h *BudgetHandler) Trip(w http.ResponseWriter, r *http.Request) {
	job, ok := budgetPathText(w, r, "jobNumber")
	if !ok {
		return
	}
	resp, err := h.svc.Trip(r.Context(), job)
	h.reply(w, r, resp, err)
}

// Ledger handles GET /budgets/ledger?from=&to=&unassigned=.
func (h *BudgetHandler) Ledger(w http.ResponseWriter, r *http.Request) {
	un, err := dashboardBool(r.URL.Query(), "unassigned")
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	q := r.URL.Query()
	resp, err := h.svc.Ledger(r.Context(), domain.BudgetLedgerFilter{From: q.Get("from"), To: q.Get("to"), Unassigned: un})
	h.reply(w, r, resp, err)
}

// writeBudgetTablesMissing answers the 503 "the budget tables are not installed", with the reason field callers switch on.
func writeBudgetTablesMissing(w http.ResponseWriter, msg string) {
	apierror.WriteReason(w, http.StatusServiceUnavailable, msg, repository.BudgetTablesMissingReason)
}
