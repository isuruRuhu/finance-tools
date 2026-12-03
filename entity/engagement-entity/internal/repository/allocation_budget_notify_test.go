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

package repository

import (
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

func TestNotification_OnlyOneCallerClaimsAState(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	claim := domain.BudgetNotificationClaim{ClaimID: "c1", StateKey: "Pending#3"}
	m.travel.ExpectExec(re("UPDATE allocation_budget SET notify_claim = ?, notify_claim_at = NOW() WHERE allocation_id = ? AND CONCAT(status, '#', state_seq) = ? AND COALESCE(notified_key, '') != ?")).
		WithArgs("c1", "A1", "Pending#3", "Pending#3", notifyClaimMinutes).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectExec(re("UPDATE allocation_budget SET notify_claim = ?")).WillReturnResult(sqlmock.NewResult(0,
		0)) // the other pod
	if ok, err := a.ClaimNotification(ctx(), "A1", claim); err != nil || !ok {
		t.Fatalf("first: ok = %v err = %v", ok, err)
	}
	claim.ClaimID = "c2"
	if ok, err := a.ClaimNotification(ctx(), "A1", claim); err != nil || ok {
		t.Fatalf("second: ok = %v err = %v", ok, err)
	}
	m.verify(t)
}

func TestNotification_DoneAndRelease(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	claim := domain.BudgetNotificationClaim{ClaimID: "c1", StateKey: "Pending#3"}
	m.travel.ExpectExec(re("SET notified_key = IF(CONCAT(status, '#', state_seq) = ?, ?, notified_key)")).
		WithArgs("Pending#3", "Pending#3", "Pending#3", "A1", "c1").WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectExec(re("SET notify_claim = NULL WHERE allocation_id = ? AND notify_claim = ?")).WithArgs("A1", "c1").WillReturnResult(sqlmock.NewResult(0, 1))
	if err := a.NotificationDone(ctx(), "A1", claim); err != nil {
		t.Fatal(err)
	}
	if err := a.ReleaseNotification(ctx(), "A1", claim); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}

func TestNotification_PendingListsUnsentStates(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	// Read-only: no write is expected, and sqlmock fails on one.
	m.travel.ExpectQuery(re("COALESCE(notified_key, '') != CONCAT(status, '#', state_seq) OR (status = ? AND job_number IS NOT NULL AND COALESCE(confirm_notified_key, '') != CONCAT(status, '#', state_seq, ':confirm'))")).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Pending", nil)...))
	items, err := a.PendingNotifications(ctx(), 50, 60)
	if err != nil || len(items) != 1 || items[0].StateKey != "Pending#1" || items[0].NotifiedKey != "" {
		t.Fatalf("items = %+v err = %v", items, err)
	}
}

// A row whose send keeps failing is released with its attempt time kept, and the list is oldest attempt first, so
// it queues behind the others instead of holding the front of every batch.
func TestNotification_AFailingRowQueuesBehindTheOthers(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectQuery(re("ORDER BY COALESCE(notify_claim_at, updated_at), allocation_id LIMIT ?")).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols))
	if _, err := a.PendingNotifications(ctx(), 50, 60); err != nil {
		t.Fatal(err)
	}
	m.travel.ExpectExec(re("UPDATE allocation_budget SET notify_claim = NULL WHERE allocation_id = ? AND notify_claim = ?")).
		WithArgs("A1", "c1").WillReturnResult(sqlmock.NewResult(0, 1))
	if err := a.ReleaseNotification(ctx(), "A1", domain.BudgetNotificationClaim{ClaimID: "c1", StateKey: "Pending#1"}); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}

func TestAllocationBudget_StateKeyAndNotifiedKey(t *testing.T) {
	row := abRow("Approved", "TRV-1")
	row[len(row)-2] = "Approved#1"
	m := newAllocationMocks(t)
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(row...))
	withAllocationBudget(t, true)
	b, err := (&allocationBudgetRepo{r: m.repo}).Get(ctx(), "A0000000001")
	if err != nil || b == nil || b.StateKey != "Approved#1" || b.NotifiedKey != "Approved#1" {
		t.Fatalf("b = %+v err = %v", b, err)
	}
}

// --- Preparing ---

func TestNotification_TheConfirmationHasItsOwnMarker(t *testing.T) {
	withAllocationBudget(t, true)
	a, m := newAllocationBudgetRepo(t)
	m.travel.ExpectExec(re("COALESCE(confirm_notified_key, '') != ?")).
		WithArgs("c1", "A1", "Approved#3", "Approved#3:confirm", notifyClaimMinutes).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectExec(re("SET confirm_notified_key = IF(CONCAT(status, '#', state_seq) = ?, ?, confirm_notified_key)")).
		WithArgs("Approved#3", "Approved#3:confirm", "Approved#3", "A1", "c1").WillReturnResult(sqlmock.NewResult(0, 1))
	claim := domain.BudgetNotificationClaim{ClaimID: "c1", StateKey: "Approved#3:confirm"}
	if ok, err := a.ClaimNotification(ctx(), "A1", claim); err != nil || !ok {
		t.Fatalf("ok = %v err = %v", ok, err)
	}
	if err := a.NotificationDone(ctx(), "A1", claim); err != nil {
		t.Fatal(err)
	}
	m.verify(t)
}
