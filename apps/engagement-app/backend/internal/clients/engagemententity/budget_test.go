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

package engagemententity

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// budgetServer answers every call with body and records the last request.
func budgetServer(t *testing.T, body string) (*HTTPClient, *struct{ method, uri, body string }) {
	t.Helper()
	got := &struct{ method, uri, body string }{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.uri, got.body = r.Method, r.URL.RequestURI(), string(b)
		w.Header().Set("Content-Type", "application/json")
		if body == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, srv.Client()), got
}

func TestBudgetClient(t *testing.T) {
	ctx := context.Background()
	c, got := budgetServer(t, `{"years":[{"year":2027,"startDate":"2027-01-01","endDate":"2027-12-31","isActive":true}]}`)
	if ys, err := c.BudgetYears(ctx); err != nil || len(ys) != 1 || ys[0].Year != 2027 || !ys[0].IsActive || got.uri != "/budgets/years" {
		t.Errorf("years %+v %v %s", ys, err, got.uri)
	}
	c, got = budgetServer(t, `{"lines":[{"id":7,"year":2027,"code":"SALES_EU","functionName":"Sales","subFunction":"EU","holderEmails":["a@wso2.com"],"amountUsd":75000.5,"status":"Active","sortOrder":30}]}`)
	ls, err := c.BudgetLines(ctx, 2027, true)
	if err != nil || len(ls) != 1 || ls[0].AmountUSD != 75000.5 || len(ls[0].HolderEmails) != 1 || got.uri != "/budgets/lines?includeRetired=true&year=2027" {
		t.Errorf("lines %+v %v %s", ls, err, got.uri)
	}

	c, got = budgetServer(t, `{"id":8,"year":2027,"code":"X","functionName":"a","subFunction":"b","amountUsd":1,"status":"Active","sortOrder":0}`)
	if _, err := c.CreateBudgetLine(ctx, BudgetLineCreate{Year: 2027, Code: "X", FunctionName: "a", SubFunction: "b", AmountUSD: 1, CreatedBy: "a@wso2.com"}); err != nil ||
		got.method != "POST" || got.uri != "/budgets/lines" {
		t.Errorf("create %v %s %s", err, got.method, got.uri)
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(got.body), &sent)
	if sent["createdBy"] != "a@wso2.com" || sent["amountUsd"] != 1.0 || sent["code"] != "X" {
		t.Errorf("body = %s", got.body)
	}
	if _, err := c.UpdateBudgetLine(ctx, 8, BudgetLineUpdate{Status: "Active", UpdatedBy: "a@wso2.com"}); err != nil || got.method != "PUT" || got.uri != "/budgets/lines/8" {
		t.Errorf("update %v %s %s", err, got.method, got.uri)
	}

	c, got = budgetServer(t, "")
	if err := c.RetireBudgetLine(ctx, 8, "a@wso2.com"); err != nil || got.method != "DELETE" || got.uri != "/budgets/lines/8?updatedBy=a%40wso2.com" {
		t.Errorf("retire %v %s %s", err, got.method, got.uri)
	}

	c, got = budgetServer(t, `{"engagementId":"E1","lineCode":"GA_BOARD"}`)
	if code, err := c.BudgetEngagementLine(ctx, "E1"); err != nil || code == nil || *code != "GA_BOARD" || got.uri != "/budgets/engagements/E1/line" {
		t.Errorf("engagement line %v %v %s", code, err, got.uri)
	}
	if _, err := c.SetBudgetEngagementLine(ctx, "E1", nil, "a@wso2.com"); err != nil || got.method != "PUT" || got.body != `{"lineCode":null,"updatedBy":"a@wso2.com"}` {
		t.Errorf("clear line %v %s", err, got.body)
	}

	c, got = budgetServer(t, `{"jobNumber":"TRV-1","budgetLineId":null,"suggestionSource":null,"hasRow":false}`)
	if tb, err := c.BudgetTrip(ctx, "TRV-1"); err != nil || tb.HasRow || tb.BudgetLineID != nil || tb.SuggestionSource != nil {
		t.Errorf("trip %+v %v", tb, err)
	}
	if _, err := c.SetBudgetTrip(ctx, "TRV-1", nil, "a@wso2.com"); err != nil || got.method != "PUT" || got.body != `{"budgetLineId":null,"updatedBy":"a@wso2.com"}` {
		t.Errorf("set trip %v %s", err, got.body)
	}

	c, got = budgetServer(t, `{"from":"2027-01-01","to":"2027-12-31","expenseAvailable":true,"truncated":false,"trips":[{"jobNumber":"T","budgetLineId":3,"status":"New","country":"Germany","startDate":"2027-01-18","endDate":"2027-01-22","rateDate":"2026-12-10"}],`+
		`"costs":[{"jobNumber":"T","source":"invoice","currency":"LKR","amount":412000}],"unassigned":[{"source":"card","month":"2027-03","currency":"USD","amount":812.4}]}`)
	l, err := c.BudgetLedger(ctx, "2027-01-01", "2027-12-31", true)
	if err != nil || len(l.Trips) != 1 || *l.Trips[0].BudgetLineID != 3 || l.Costs[0].Amount != 412000 || l.Unassigned[0].Month != "2027-03" ||
		got.uri != "/budgets/ledger?from=2027-01-01&to=2027-12-31&unassigned=true" {
		t.Errorf("ledger %+v %v %s", l, err, got.uri)
	}
	c, got = budgetServer(t, `{"items":[{"jobNumber":"T"}],"total":9}`)
	if p, err := c.BudgetNeedsLine(ctx, 2027, 50, 0); err != nil || p.Total != 9 || got.uri != "/budgets/needs-line?limit=50&offset=0&year=2027" {
		t.Errorf("needs %+v %v %s", p, err, got.uri)
	}
	c, got = budgetServer(t, `{"rules":[{"allocationTypeId":12,"ruleKind":"LINE","lineCode":"SALES_APAC"}]}`)
	if rs, err := c.BudgetAllocationTypeRules(ctx); err != nil || *rs[0].LineCode != "SALES_APAC" {
		t.Errorf("rules %+v %v", rs, err)
	}
	if _, err := c.SaveBudgetAllocationTypeRule(ctx, 12, BudgetRuleSave{RuleKind: "NONE", UpdatedBy: "a"}); err != nil || got.uri != "/budgets/allocation-type-rules/12" {
		t.Errorf("save rule %v %s", err, got.uri)
	}
}

// The travelBudget of an allocation write is left out unless set, so the
// payload of an app with budgets off is what it always was.
// The backend sends the entity nothing budget related: the entity decides from its database.
func TestAllocationWritesCarryNoBudgetFields(t *testing.T) {
	for _, v := range []any{AllocationBulkRequest{}, AllocationUpdateRequest{}} {
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), "travelBudget") || strings.Contains(string(b), "hold") {
			t.Errorf("%T = %s", v, b)
		}
	}
}

func TestAllocationBudgetClient(t *testing.T) {
	ctx := context.Background()
	rec := `{"allocationId":"A1","status":"Pending","budgetYear":2027,"budgetLineId":7,"engagementId":"E1","travellerEmail":"a@wso2.com",` +
		`"startDate":"2027-02-01","endDate":"2027-02-05","addedBy":"m@wso2.com","overBudget":false,"createdAt":"2027-01-01T00:00:00"}`
	c, got := budgetServer(t, `{"items":[`+rec+`],"total":1}`)
	page, err := c.AllocationBudgets(ctx, AllocationBudgetFilter{Statuses: []string{"Pending", "NoLine"}, Decided: true, LineIDs: []int{7, 8},
		AllocationTypeID: 12, Limit: 50, Offset: 5})
	if err != nil || page.Total != 1 || page.Items[0].AllocationID != "A1" || *page.Items[0].BudgetLineID != 7 ||
		got.uri != "/budgets/allocations?allocationTypeId=12&limit=50&lineIds=7%2C8&offset=5&status=Pending%2CNoLine%2Cdecided" {
		t.Errorf("list %+v %v %s", page, err, got.uri)
	}
	c, got = budgetServer(t, rec)
	if a, err := c.AllocationBudget(ctx, "A1"); err != nil || a.Status != "Pending" || got.uri != "/budgets/allocations/A1" {
		t.Errorf("get %+v %v %s", a, err, got.uri)
	}
	c, got = budgetServer(t, `{"record":`+rec+`,"jobNumber":"TRV-1","tripCreated":true}`)
	reason := "No"
	d, err := c.DecideAllocationBudget(ctx, "A1", AllocationBudgetDecisionRequest{Stage: "OWNER", Decision: "Approved", BudgetLineID: 7,
		Reason: &reason, DecidedBy: "o@wso2.com", OverBudget: true, Breakdown: &BudgetBreakdown{LeftUSD: 0, OverBudget: true}})
	if err != nil || !d.TripCreated || *d.JobNumber != "TRV-1" || got.method != "POST" || got.uri != "/budgets/allocations/A1/decision" {
		t.Errorf("decide %+v %v %s %s", d, err, got.method, got.uri)
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(got.body), &sent)
	if sent["stage"] != "OWNER" || sent["overBudget"] != true || sent["breakdown"] == nil || sent["decidedBy"] != "o@wso2.com" {
		t.Errorf("decision body = %s", got.body)
	}
	if _, err := c.ChangeAllocationBudgetLine(ctx, "A1", 9, "sa@wso2.com"); err != nil || got.method != "PUT" || got.uri != "/budgets/allocations/A1/line" {
		t.Errorf("change line %v %s %s", err, got.method, got.uri)
	}
	if _, err := c.ResolveAllocationBudget(ctx, "A1", 9, "sa@wso2.com"); err != nil || got.method != "POST" || got.uri != "/budgets/allocations/A1/resolve" {
		t.Errorf("resolve %v %s %s", err, got.method, got.uri)
	}
	c, got = budgetServer(t, `{"emails":["l@wso2.com"]}`)
	if e, err := c.SaveLeadershipApprovers(ctx, []string{"l@wso2.com"}, "sa@wso2.com"); err != nil || len(e) != 1 || got.method != "PUT" || got.uri != "/budgets/leadership-approvers" {
		t.Errorf("save leadership %v %v %s", e, err, got.uri)
	}
	if e, err := c.LeadershipApprovers(ctx); err != nil || e[0] != "l@wso2.com" || got.method != "GET" {
		t.Errorf("leadership %v %v", e, err)
	}
}

func TestReconcileClient(t *testing.T) {
	c, got := budgetServer(t, `{"results":[{"record":{"allocationId":"A1","status":"Pending"},"created":true,"tripCreated":false}],"withdrawn":1,"needsAttention":2,"missing":3,"failed":0,"capped":true}`)
	out, err := c.ReconcileAllocationBudgets(context.Background(), BudgetReconcileRequest{AllocationTypeID: 12, UpdatedBy: "budget-sweep", DryRun: true, AllocationIDs: []string{"A1"}})
	if err != nil || len(out.Results) != 1 || !out.Results[0].Created || out.Withdrawn != 1 || out.NeedsAttention != 2 || !out.Capped || got.method != "POST" || got.uri != "/budgets/reconcile" {
		t.Errorf("reconcile %+v %v %s %s", out, err, got.method, got.uri)
	}
	for _, want := range []string{`"allocationTypeId":12`, `"dryRun":true`, `"allocationIds":["A1"]`} {
		if !strings.Contains(got.body, want) {
			t.Errorf("body = %s, want %s", got.body, want)
		}
	}
}

func TestNotificationAndStateClients(t *testing.T) {
	ctx := context.Background()
	c, got := budgetServer(t, `{"claimed":true}`)
	if ok, err := c.ClaimAllocationNotification(ctx, "A1", "c1", "Pending#2"); err != nil || !ok || got.method != "POST" || got.uri != "/budgets/allocations/A1/notification/claim" ||
		!strings.Contains(got.body, `"claimId":"c1"`) || !strings.Contains(got.body, `"stateKey":"Pending#2"`) {
		t.Errorf("claim %v %v %s %s", ok, err, got.uri, got.body)
	}
	if err := c.AllocationNotificationDone(ctx, "A1", "c1", "Pending#2"); err != nil || got.uri != "/budgets/allocations/A1/notification/done" {
		t.Errorf("done %v %s", err, got.uri)
	}
	if err := c.ReleaseAllocationNotification(ctx, "A1", "c1", "Pending#2"); err != nil || got.uri != "/budgets/allocations/A1/notification/release" {
		t.Errorf("release %v %s", err, got.uri)
	}
	c, got = budgetServer(t, `{"items":[{"allocationId":"A1","status":"Pending","stateKey":"Pending#2","notifiedKey":""}]}`)
	if items, err := c.PendingAllocationNotifications(ctx, 25); err != nil || len(items) != 1 || items[0].StateKey != "Pending#2" || got.uri != "/budgets/notifications/pending?limit=25" {
		t.Errorf("pending %v %v %s", items, err, got.uri)
	}
	c, got = budgetServer(t, `{"enabled":true,"effectiveFrom":"2026-12-15T00:00:00Z","tablesPresent":true,"applying":true}`)
	if st, err := c.BudgetsState(ctx); err != nil || !st.Applying || st.EffectiveFrom == nil || got.uri != "/budgets/state" {
		t.Errorf("state %+v %v %s", st, err, got.uri)
	}
}
