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
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/reqcontext"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/service"
)

// failingScreen answers the decision with a fixed error.
type failingScreen struct {
	service.BudgetScreen
	err error
}

func (f failingScreen) DecideAllocation(context.Context, domain.Perms, string,
	domain.BudgetApprovalDecide) (domain.AllocationBudgetView, error) {
	return domain.AllocationBudgetView{}, f.err
}

// Each error a decision can end in has its own status, and the figures-not-ready one is retryable.
func TestBudgetHandler_DecisionStatusMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		retry  string
	}{
		{"bad input", &apierror.ValidationError{Msg: "x"}, http.StatusBadRequest, ""},
		{"not allowed", &apierror.ForbiddenError{Msg: "x"}, http.StatusForbidden, ""},
		{"unknown allocation", &apierror.NotFoundError{Msg: "x"}, http.StatusNotFound, ""},
		{"already decided or not active", &apierror.ConflictError{Msg: "x"}, http.StatusConflict, ""},
		{"figures not ready", &apierror.PreparingError{Msg: "x"}, http.StatusServiceUnavailable, "5"},
		{"entity down", &apierror.ServiceUnavailableError{Msg: "x"}, http.StatusServiceUnavailable, ""},
		{"unexpected", errors.New("boom"), http.StatusInternalServerError, ""},
	}
	for _, c := range cases {
		h := NewBudgetHandler(failingScreen{err: c.err})
		req := httptest.NewRequest(http.MethodPost, "/budgets/allocations/a1/approval",
			strings.NewReader(`{"decision":"Rejected"}`))
		req = req.WithContext(reqcontext.WithPerms(req.Context(), domain.Perms{}))
		req.SetPathValue("allocationId", "a1")
		rec := httptest.NewRecorder()
		h.DecideAllocation(rec, req)
		if rec.Code != c.status || rec.Header().Get("Retry-After") != c.retry {
			t.Errorf("%s: status %d Retry-After %q, want %d %q", c.name, rec.Code, rec.Header().Get("Retry-After"), c.status, c.retry)
		}
	}
	// A body that is not a decision never reaches the service.
	h := NewBudgetHandler(failingScreen{err: errors.New("must not be called")})
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"nope":1}`))
	req = req.WithContext(reqcontext.WithPerms(req.Context(), domain.Perms{}))
	rec := httptest.NewRecorder()
	h.DecideAllocation(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unknown field: %d", rec.Code)
	}
}
