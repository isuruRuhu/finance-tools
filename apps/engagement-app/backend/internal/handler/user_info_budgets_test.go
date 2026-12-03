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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/reqcontext"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/service"
)

type userInfoSvc struct{ service.AccessService }

func (userInfoSvc) UserInfo(_ context.Context, c reqcontext.Caller) (domain.UserInfoResponse, error) {
	return domain.UserInfoResponse{Email: c.Email}, nil
}

func userInfoBody(t *testing.T, h *UserInfoHandler) (string, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/user-info",
		nil).WithContext(reqcontext.WithCaller(context.Background(), reqcontext.Caller{Email: "a@wso2.com"}))
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	return rec.Body.String(), rec.Header()
}

// The budgets object is sent only when the hook gives one; the answer is never cached by a shared cache.
func TestUserInfo_BudgetsObject(t *testing.T) {
	h := &UserInfoHandler{svc: userInfoSvc{}}
	body, hdr := userInfoBody(t, h)
	if strings.Contains(body, `"budgets"`) || hdr.Get("Cache-Control") != "" {
		t.Errorf("budgets off: %s %v (the response must be what it always was, no header added)", body, hdr)
	}
	h.Budgets = func(context.Context) *domain.BudgetsInfo { return nil }
	if body, hdr = userInfoBody(t, h); strings.Contains(body, `"budgets"`) || hdr.Get("Cache-Control") != "private, no-cache" {
		t.Errorf("nil: %s %v", body, hdr)
	}
	h.Budgets = func(context.Context) *domain.BudgetsInfo {
		return &domain.BudgetsInfo{Enabled: true, Enforcing: false, EffectiveFrom: "2027-01-01T00:00:00Z"}
	}
	if body, _ = userInfoBody(t, h); !strings.Contains(body, `"budgets":{"enabled":true,"enforcing":false,"effectiveFrom":"2027-01-01T00:00:00Z"}`) {
		t.Errorf("present: %s", body)
	}
}
