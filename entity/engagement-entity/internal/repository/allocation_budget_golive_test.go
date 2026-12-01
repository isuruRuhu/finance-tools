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
)

// --- updates ---

func TestGoLive_OnlyAllocationsAddedAtOrAfterItAreInside(t *testing.T) {
	from := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	was := BudgetsEffectiveFrom()
	SetBudgetsEffectiveFrom(&from)
	t.Cleanup(func() { SetBudgetsEffectiveFrom(was) })
	for added, want := range map[string]bool{"2026-12-14 23:59:59": false, "2026-12-15 00:00:00": true, "2026-12-16": true,
		"2026-12-14T23:59:59Z": false, "garbage": false, "": false} {
		a := added
		if got := allocatedAfterGoLive(&a); got != want {
			t.Errorf("%q: got %v, want %v", added, got, want)
		}
	}
	if allocatedAfterGoLive(nil) {
		t.Error("an allocation without an added date is outside")
	}
	SetBudgetsEffectiveFrom(nil)
	a := "2030-01-01 00:00:00"
	if allocatedAfterGoLive(&a) {
		t.Error("without a go-live instant nothing is inside")
	}
}

func TestGoLive_TheFlagNeedsTheInstant(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	if !BudgetsApply() {
		t.Fatal("flag, cutoff and tables: budgets apply")
	}
	SetBudgetsEffectiveFrom(nil)
	if BudgetsApply() {
		t.Error("without the go-live instant the budgets stay off")
	}
}

// --- the upstream path with budgets off, and what holds an allocation ---

func TestBudgetsState_SaysWhatTheEntityApplies(t *testing.T) {
	withAllocationBudget(t, true)
	withBudgetsEnabled(t, true)
	if !BudgetsApply() || !BudgetsFlag() || BudgetsEffectiveFrom() == nil {
		t.Fatal("budgets must apply with the flag, the instant and the tables")
	}
	withBudgetsEnabled(t, false)
	if BudgetsApply() || BudgetsFlag() {
		t.Fatal("budgets must not apply with the flag off")
	}
}

func TestGoLive_AnAllocationAddedBeforeItIsNeverGoverned(t *testing.T) {
	from := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	was := BudgetsEffectiveFrom()
	SetBudgetsEffectiveFrom(&from)
	t.Cleanup(func() { SetBudgetsEffectiveFrom(was) })
	for added, want := range map[string]bool{"2026-12-31 23:59:59": false, "2027-01-01 00:00:00": true} {
		a := added
		if got := allocatedAfterGoLive(&a); got != want {
			t.Errorf("%s: %v", added, got)
		}
	}
}

func TestCalendarYear(t *testing.T) {
	for date, want := range map[string]int{"2027-01-01": 2027, "2027-12-31": 2027, "2028-01-01 00:00:00": 2028} {
		if got, ok := calendarYear(date); !ok || got != want {
			t.Errorf("%s = %d %v, want %d", date, got, ok, want)
		}
	}
	for _, bad := range []string{"", "20", "abcd-01-01"} {
		if _, ok := calendarYear(bad); ok {
			t.Errorf("%q should not be a date", bad)
		}
	}
}
