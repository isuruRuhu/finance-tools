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
	"strconv"
	"strings"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/repository"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/service"
)

// AllocationBudgetHandler serves the /budgets/allocations and
// /budgets/leadership-approvers endpoints.
type AllocationBudgetHandler struct {
	svc service.AllocationBudgetService
}

// NewAllocationBudgetHandler constructs an AllocationBudgetHandler.
func NewAllocationBudgetHandler(svc service.AllocationBudgetService) *AllocationBudgetHandler {
	return &AllocationBudgetHandler{svc: svc}
}

// reply writes v as JSON, or the error through the budget error mapping (the missing-tables 503 keeps its message).
func (h *AllocationBudgetHandler) reply(w http.ResponseWriter, r *http.Request, v any, err error) {
	switch {
	case errors.Is(err, repository.ErrBudgetNoTables):
		writeBudgetTablesMissing(w, repository.ErrBudgetNoTables.Msg)
	case errors.Is(err, repository.ErrBudgetNoAllocation):
		writeBudgetTablesMissing(w, repository.ErrBudgetNoAllocation.Msg)
	case err != nil:
		writeServiceError(w, r, err)
	default:
		writeJSON(w, v)
	}
}

// allocationIDParam reads and validates the allocationId path value, writing the 400 itself.
func allocationIDParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	v := strings.TrimSpace(r.PathValue("allocationId"))
	if v == "" || len(v) > 255 {
		writeServiceError(w, r, &apierror.ValidationError{Msg: "invalid allocationId"})
		return "", false
	}
	return v, true
}

// List handles GET /budgets/allocations?status=&lineIds=&allocationTypeId=&limit=&offset=.
// status is a comma list of row statuses; "decided" adds the Approved and
// Rejected rows of the last 90 days.
func (h *AllocationBudgetHandler) List(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := parsePagination(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	f := domain.AllocationBudgetFilter{Limit: limit, Offset: offset}
	for _, st := range strings.Split(q.Get("status"), ",") {
		switch st = strings.TrimSpace(st); {
		case st == "":
		case strings.EqualFold(st, "decided"):
			f.Decided = true
		default:
			f.Statuses = append(f.Statuses, st)
		}
	}
	if s := q.Get("allocationTypeId"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v <= 0 {
			writeServiceError(w, r, &apierror.ValidationError{Msg: "allocationTypeId must be a positive integer"})
			return
		}
		f.AllocationTypeID = v
	}
	f.AllocationID = strings.TrimSpace(q.Get("allocationId"))
	if raw, present := q["lineIds"]; present {
		f.LineIDs = []int{}
		for _, part := range strings.Split(strings.Join(raw, ","), ",") {
			if part = strings.TrimSpace(part); part == "" {
				continue
			}
			id, err := strconv.Atoi(part)
			if err != nil || id <= 0 {
				writeServiceError(w, r, &apierror.ValidationError{Msg: "lineIds must be positive integers"})
				return
			}
			f.LineIDs = append(f.LineIDs, id)
		}
	}
	resp, err := h.svc.List(r.Context(), f)
	h.reply(w, r, resp, err)
}

// Get handles GET /budgets/allocations/{allocationId}.
func (h *AllocationBudgetHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := allocationIDParam(w, r)
	if !ok {
		return
	}
	resp, err := h.svc.Get(r.Context(), id)
	h.reply(w, r, resp, err)
}

// Decide handles POST /budgets/allocations/{allocationId}/decision.
func (h *AllocationBudgetHandler) Decide(w http.ResponseWriter, r *http.Request) {
	id, ok := allocationIDParam(w, r)
	if !ok {
		return
	}
	var req domain.AllocationBudgetDecisionRequest
	if !decodeRequest(w, r, &req) {
		return
	}
	resp, err := h.svc.Decide(r.Context(), id, req)
	h.reply(w, r, resp, err)
}

// ChangeLine handles PUT /budgets/allocations/{allocationId}/line (a super admin sets another line on a Rejected allocation).
func (h *AllocationBudgetHandler) ChangeLine(w http.ResponseWriter, r *http.Request) {
	id, ok := allocationIDParam(w, r)
	if !ok {
		return
	}
	var req domain.AllocationBudgetLineRequest
	if !decodeRequest(w, r, &req) {
		return
	}
	resp, err := h.svc.ChangeLine(r.Context(), id, req)
	h.reply(w, r, resp, err)
}

// LeadershipApprovers handles GET /budgets/leadership-approvers.
func (h *AllocationBudgetHandler) LeadershipApprovers(w http.ResponseWriter, r *http.Request) {
	resp, err := h.svc.LeadershipApprovers(r.Context())
	h.reply(w, r, resp, err)
}

// SaveLeadershipApprovers handles PUT /budgets/leadership-approvers.
func (h *AllocationBudgetHandler) SaveLeadershipApprovers(w http.ResponseWriter, r *http.Request) {
	var req domain.BudgetLeadershipRequest
	if !decodeObject(w, r, &req) {
		return
	}
	resp, err := h.svc.SaveLeadershipApprovers(r.Context(), req)
	h.reply(w, r, resp, err)
}

// Reconcile handles POST /budgets/reconcile.
func (h *AllocationBudgetHandler) Reconcile(w http.ResponseWriter, r *http.Request) {
	var req domain.BudgetReconcileRequest
	if !decodeObject(w, r, &req) {
		return
	}
	resp, err := h.svc.Reconcile(r.Context(), req)
	h.reply(w, r, resp, err)
}

// State handles GET /budgets/state.
func (h *AllocationBudgetHandler) State(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, h.svc.State())
}

// PendingNotifications handles GET /budgets/notifications/pending?limit=.
func (h *AllocationBudgetHandler) PendingNotifications(w http.ResponseWriter, r *http.Request) {
	limit, _, ok := parsePagination(w, r)
	if !ok {
		return
	}
	resp, err := h.svc.PendingNotifications(r.Context(), limit)
	h.reply(w, r, resp, err)
}

// notifyBody decodes the body of a notification call and the allocation id it is for.
func (h *AllocationBudgetHandler) notifyBody(w http.ResponseWriter, r *http.Request) (string,
	domain.BudgetNotificationClaim, bool) {
	id, ok := allocationIDParam(w, r)
	if !ok {
		return "", domain.BudgetNotificationClaim{}, false
	}
	var req domain.BudgetNotificationClaim
	if !decodeRequest(w, r, &req) {
		return "", req, false
	}
	return id, req, true
}

// ClaimNotification handles POST /budgets/allocations/{allocationId}/notification/claim.
func (h *AllocationBudgetHandler) ClaimNotification(w http.ResponseWriter, r *http.Request) {
	id, req, ok := h.notifyBody(w, r)
	if !ok {
		return
	}
	resp, err := h.svc.ClaimNotification(r.Context(), id, req)
	h.reply(w, r, resp, err)
}

// NotificationDone handles POST /budgets/allocations/{allocationId}/notification/done and answers 204.
func (h *AllocationBudgetHandler) NotificationDone(w http.ResponseWriter, r *http.Request) {
	id, req, ok := h.notifyBody(w, r)
	if !ok {
		return
	}
	h.noContent(w, r, h.svc.NotificationDone(r.Context(), id, req))
}

// ReleaseNotification handles POST /budgets/allocations/{allocationId}/notification/release and answers 204.
func (h *AllocationBudgetHandler) ReleaseNotification(w http.ResponseWriter, r *http.Request) {
	id, req, ok := h.notifyBody(w, r)
	if !ok {
		return
	}
	h.noContent(w, r, h.svc.ReleaseNotification(r.Context(), id, req))
}

// noContent answers 204 when err is nil and the usual error response otherwise.
func (h *AllocationBudgetHandler) noContent(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		h.reply(w, r, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
