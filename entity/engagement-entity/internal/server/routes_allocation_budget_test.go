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
	"net/http"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/repository"
)

func withAllocationBudgetTables(t *testing.T, present bool) {
	t.Helper()
	was := repository.HasAllocationBudget()
	repository.SetAllocationBudget(present)
	t.Cleanup(func() { repository.SetAllocationBudget(was) })
	withBudgetTables(t, true)
}

// Before v1.2.3 every allocation budget endpoint answers 503 with the script to run.
func TestAllocationBudgetRoutes_WithoutTablesAnswer503(t *testing.T) {
	withAllocationBudgetTables(t, false)
	h, _, _ := newTestRouter(t)
	for _, c := range []struct{ method, target, body string }{
		{"GET", "/budgets/allocations?status=Pending", ""},
		{"GET", "/budgets/allocations/A1", ""},
		{"POST", "/budgets/allocations/A1/decision", `{"stage":"OWNER","decision":"Approved","budgetLineId":7,"decidedBy":"o@example.com"}`},
		{"PUT", "/budgets/allocations/A1/line", `{"budgetLineId":7,"updatedBy":"a@example.com"}`},
		{"POST", "/budgets/reconcile", `{"updatedBy":"a@example.com"}`},
		{"GET", "/budgets/notifications/pending", ""},
		{"POST", "/budgets/allocations/A1/notification/claim", `{"claimId":"c1","stateKey":"Pending#1"}`},
		{"POST", "/budgets/allocations/A1/notification/done", `{"claimId":"c1","stateKey":"Pending#1"}`},
		{"POST", "/budgets/allocations/A1/notification/release", `{"claimId":"c1","stateKey":"Pending#1"}`},
		{"GET", "/budgets/leadership-approvers", ""},
		{"PUT", "/budgets/leadership-approvers", `{"emails":["l@example.com"],"updatedBy":"a@example.com"}`},
	} {
		rec := engagementServe(h, c.method, c.target, c.body)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(),
			"travelapp_table_update_v1.2.3.sql") {
			t.Errorf("%s %s: status %d, body %s", c.method, c.target, rec.Code, rec.Body)
		}
	}
}

func TestAllocationBudgetRoutes_Validation(t *testing.T) {
	withAllocationBudgetTables(t, true)
	h, _, _ := newTestRouter(t)
	for _, c := range []struct {
		method, target, body string
		want                 int
	}{
		{"GET", "/budgets/allocations?status=Bogus", "", 400},
		{"GET", "/budgets/allocations?allocationTypeId=x", "", 400},
		{"GET", "/budgets/allocations?lineIds=a", "", 400},
		{"GET", "/budgets/notifications/pending?limit=x", "", 400},
		{"POST", "/budgets/allocations/A1/decision", `{"stage":"BOSS","decision":"Approved","budgetLineId":7,"decidedBy":"o@example.com"}`, 400},
		{"POST", "/budgets/allocations/A1/decision", `{"stage":"OWNER","decision":"Maybe","budgetLineId":7,"decidedBy":"o@example.com"}`, 400},
		{"POST", "/budgets/allocations/A1/decision", `{"stage":"OWNER","decision":"Approved","decidedBy":"o@example.com"}`, 400},
		{"PUT", "/budgets/allocations/A1/line", `{}`, 400},
		{"PUT", "/budgets/leadership-approvers", `{"emails":["not an email"]}`, 400},
		{"POST", "/budgets/allocations/A1/notification/claim", `{"claimId":"","stateKey":"Pending#1"}`, 400},
		{"POST", "/budgets/allocations/A1/notification/done", `{"claimId":"c1"}`, 400},
	} {
		if rec := engagementServe(h, c.method, c.target, c.body); rec.Code != c.want {
			t.Errorf("%s %s: status %d, want %d (%s)", c.method, c.target, rec.Code, c.want, rec.Body)
		}
	}
}

func TestAllocationBudgetRoutes_ReadAndSaveLeadership(t *testing.T) {
	withAllocationBudgetTables(t, true)
	h, _, tm := newTestRouter(t)
	tm.ExpectBegin()
	tm.ExpectExec("DELETE FROM budget_leadership_approver").WillReturnResult(sqlmock.NewResult(0, 0))
	tm.ExpectExec("INSERT INTO budget_leadership_approver").WithArgs("a@example.com",
		"sa@example.com").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectExec("INSERT INTO budget_leadership_approver").WithArgs("b@example.com",
		"sa@example.com").WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	rec := engagementServe(h, "PUT", "/budgets/leadership-approvers", `{"emails":["B@example.com"," a@example.com","b@example.com"],"updatedBy":"sa@example.com"}`)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"emails":["a@example.com","b@example.com"]}` {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	tm.ExpectQuery("SELECT email FROM budget_leadership_approver").WillReturnRows(sqlmock.NewRows([]string{"e"}).AddRow("a@example.com"))
	if rec = engagementServe(h, "GET", "/budgets/leadership-approvers", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"emails":["a@example.com"]`) {
		t.Fatalf("read: %d %s", rec.Code, rec.Body)
	}
	// An unknown allocation is a 404, a missing row of a decision too.
	tm.ExpectQuery("FROM allocation_budget WHERE allocation_id").WillReturnRows(sqlmock.NewRows([]string{"a"}))
	if rec = engagementServe(h, "GET", "/budgets/allocations/A9", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
}

// GET /budgets/state answers even before the tables exist: it is how a mismatch is seen.
func TestBudgetsState_AnswersWithoutTables(t *testing.T) {
	withAllocationBudgetTables(t, false)
	h, _, _ := newTestRouter(t)
	rec := engagementServe(h, "GET", "/budgets/state", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"applying":false`) || !strings.Contains(rec.Body.String(), `"effectiveFrom":null`) {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
}

// Done and release answer 204 No Content (nothing to say), once the claim is marked.
func TestNotificationDoneAndRelease_Answer204(t *testing.T) {
	withAllocationBudgetTables(t, true)
	h, _, tm := newTestRouter(t)
	for _, step := range []string{"done", "release"} {
		tm.ExpectExec("UPDATE allocation_budget").WillReturnResult(sqlmock.NewResult(0, 1))
		rec := engagementServe(h, "POST", "/budgets/allocations/A1/notification/"+step, `{"claimId":"c1","stateKey":"Pending#1"}`)
		if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
			t.Errorf("%s: status %d body %q", step, rec.Code, rec.Body)
		}
	}
}
