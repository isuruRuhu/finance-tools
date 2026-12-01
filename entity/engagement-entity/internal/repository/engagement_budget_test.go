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
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/domain"
)

func TestEngagementRoster_CarriesTheBudgetState(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	allocMock, travelMock, repo := engagementMocks(t)
	added := time.Date(2026, 10, 4, 16, 20, 0, 0, time.UTC)
	row := func(id string) []driver.Value {
		return []driver.Value{id, id + "@example.com", 3, "2027-02-01", "2027-02-05", nil, "Confirmed", "Yes",
			"mgr@example.com", added, nil, nil, nil, nil, "Active"}
	}
	allocMock.ExpectQuery(re(`FROM allocation AS a WHERE a.engagement_id = ? AND a.status = 'Active' ORDER BY a.id`)).WithArgs("E1").
		WillReturnRows(sqlmock.NewRows(engagementAllocCols).AddRow(row("A1")...).AddRow(row("A2")...).AddRow(row("A3")...))
	travelMock.ExpectQuery(re(`FROM travel AS t LEFT JOIN travel_budget AS b ON b.job_number = t.job_number WHERE t.allocation_id IN (?, ?, ?)`)).
		WillReturnRows(sqlmock.NewRows([]string{"job", "alloc", "email", "status", "approval"}).AddRow("TRV-1", "A1",
			"A1@example.com", "New", "Pending"))
	travelMock.ExpectQuery(re(`FROM allocation_budget WHERE allocation_id IN (?, ?, ?) AND status != ?`)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status", "line", "year", "reason", "by"}).AddRow("A2", "Pending", 7,
			2027, nil, "mgr@example.com"))
	expectBudgetYearOn(travelMock, 2027) // A3: no row, no trip
	allocs, err := repo.Allocations(context.Background(), "E1", true)
	if err != nil || len(allocs) != 3 {
		t.Fatalf("allocs %v err %v", allocs, err)
	}
	if a := allocs[0]; a.TravelRequests[0].ApprovalStatus == nil || *a.TravelRequests[0].ApprovalStatus != "Pending" || a.Budget != nil {
		t.Errorf("A1 = %+v", a)
	}
	if allocs[1].Budget == nil || allocs[1].Budget.Status != "Pending" || *allocs[1].Budget.BudgetLineID != 7 {
		t.Errorf("A2 = %+v", allocs[1].Budget)
	}
	if allocs[2].Budget == nil || allocs[2].Budget.Status != "Preparing" {
		t.Errorf("A3 = %+v", allocs[2].Budget)
	}
	if err := travelMock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}

func TestEngagementRoster_AFailedBudgetReadFailsOnlyWhileBudgetsApply(t *testing.T) {
	withAllocationBudget(t, true)
	for _, on := range []bool{true, false} {
		withBudgetsEnabled(t, on)
		_, travelMock, repo := engagementMocks(t)
		travelMock.ExpectQuery(re(`FROM allocation_budget WHERE allocation_id IN (?)`)).WillReturnError(errors.New("boom"))
		allocs := []domain.EngagementAllocation{{ID: "A1", Email: "a@example.com"}}
		err := repo.fillBudget(context.Background(), "E1", allocs)
		if (err != nil) != on || allocs[0].Budget != nil {
			t.Errorf("budgets applying = %v: err = %v budget = %+v", on, err, allocs[0].Budget)
		}
	}
}

func TestEngagementCancel_ClosesTheBudgetRowsAtomicallyWhileBudgetsApply(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	allocMock, travelMock, repo := expectCascadeOf(t)
	travelMock.ExpectExec(re(`UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1`)).WillReturnResult(sqlmock.NewResult(0, 1))
	travelMock.ExpectCommit()
	allocMock.ExpectCommit()
	if _, err := repo.Update(context.Background(), "E1", cascadeRequest); err != nil {
		t.Fatal(err)
	}
	if err := travelMock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}

func TestEngagementCancel_WithBudgetsOffTheBudgetRowIsClosedAfterTheCommitBestEffort(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, false)
	allocMock, travelMock, repo := expectCascadeOf(t)
	travelMock.ExpectCommit()
	allocMock.ExpectCommit()
	travelMock.ExpectBegin()
	travelMock.ExpectExec(re(`UPDATE allocation_budget SET status = ?`)).WillReturnError(errors.New("deadlock"))
	travelMock.ExpectRollback()
	if _, err := repo.Update(context.Background(), "E1", cascadeRequest); err != nil {
		t.Fatalf("a failing budget close must not fail the cancellation: %v", err)
	}
	if err := travelMock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}
