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
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func TestEnsure_TheEntityDecidesFromTheDatabase(t *testing.T) {
	for _, c := range loadEnsureCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			withAllocationBudget(t, true)
			withBudgetsEnabled(t, c.Flag)
			if c.Old {
				later := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) // the allocation (added 2026-11-01) pre-dates it
				SetBudgetsEffectiveFrom(&later)
			}
			m := newAllocationMocks(t)
			expectEnsure(m, c)
			out, err := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "mgr@example.com")
			if err != nil {
				t.Fatal(err)
			}
			if c.Want.Status == "" {
				if out != nil {
					t.Fatalf("outcome = %+v, want none", out)
				}
				return
			}
			if out == nil || out.Record.Status != c.Want.Status || out.Created != c.Want.Created || out.TripCreated != c.Want.Trip {
				t.Fatalf("outcome = %+v, want %+v", out, c.Want)
			}
		})
	}
}

func TestEnsure_IsIdempotent(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	first := ensureCase{Flag: true, Year: true, Rule: true, Approval: true, FPMatch: true}
	second := ensureCase{Flag: true, Year: true, Row: "Pending", Rule: true, Approval: true, FPMatch: true}
	m := newAllocationMocks(t)
	expectEnsure(m, first)
	expectEnsure(m, second)
	a, err := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "m@x.com")
	b, err2 := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "m@x.com")
	if err != nil || err2 != nil || !a.Created || b.Created || b.Record.Status != "Pending" {
		t.Fatalf("first = %+v second = %+v (%v %v)", a, b, err, err2)
	}
}

func TestEnsure_ACancelledAllocationClosesItsRow(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	expectAllocationRead(m, "Tentative", "Yes") // the pre-read: it no longer qualifies, so no year is rolled over
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("Pending", nil))
	expectAllocationRead(m, "Tentative", "Yes")
	m.travel.ExpectExec(re("UPDATE allocation_budget SET status = ?, state_seq = state_seq + 1, updated_by = ?, updated_at = NOW() WHERE allocation_id = ? AND status IN (")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectQuery(re("FROM allocation_budget WHERE allocation_id = ?")).
		WillReturnRows(sqlmock.NewRows(allocationBudgetTestCols).AddRow(abRow("Withdrawn", nil)...))
	m.travel.ExpectCommit()
	if out, err := m.repo.ensureAllocationBudget(ctx(), "A0000000001",
		"m@x.com"); err != nil || out == nil || out.Record.Status != "Withdrawn" || out.Created {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}

// --- allocation writes: the non-budget path is the upstream one, the budgeted path commits first ---

func TestEnsure_ThePlaceholderIsDroppedWhenTheAllocationIsNotGoverned(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	expectRollOver(m, true)
	m.travel.ExpectBegin()
	expectLockedRow(m, nil)
	expectAllocationRead(m, "Confirmed", "Yes") // pre-read: inside the go-live window
	expectBudgetYear(m, 2027)
	expectLive(m, 0)
	m.travel.ExpectExec(re("INSERT IGNORE INTO allocation_budget (")).WillReturnResult(sqlmock.NewResult(0, 1))
	expectLockedRow(m, abRow("Withdrawn", nil))
	// The post-lock read: the allocation was re-saved with no budget year holding its dates.
	expectAllocationRead(m, "Confirmed", "Yes")
	expectBudgetYear(m, nil)
	m.travel.ExpectExec(re("DELETE FROM allocation_budget WHERE allocation_id = ? AND status = ? AND job_number IS NULL")).WillReturnResult(sqlmock.NewResult(0, 1))
	m.travel.ExpectCommit()
	if out, err := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "m@x.com"); err != nil || out != nil {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	m.verify(t)
}

// --- go-live by default: 1 January 2027, with the clock before and after it ---

// Reconcile picks a row as NoLine; if it moved on before the lock (approved, a trip made), ensure leaves it alone.
func TestEnsure_ARowThatMovedOnFromTheExpectedStateIsLeftAlone(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	m := newAllocationMocks(t)
	expectAllocationRead(m, "Tentative", "Yes")
	m.travel.ExpectBegin()
	expectLockedRow(m, abRow("Approved", "TRV-2027-02-0001"))
	m.travel.ExpectCommit()
	if out, err := m.repo.ensureAllocationBudget(ctx(), "A0000000001", "budget-sweep", "NoLine"); err != nil || out != nil {
		t.Fatalf("out = %+v err = %v", out, err)
	}
}
