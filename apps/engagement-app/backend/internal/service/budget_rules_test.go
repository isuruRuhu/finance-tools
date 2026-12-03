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

package service

import (
	"testing"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
)

func TestBudgetLineName(t *testing.T) {
	for _, c := range []struct{ fn, sub, want string }{
		{"Sales", "EU", "Sales: EU"},
		{"Research and Development", "IAM Product", "R&D: IAM Product"},
		{"General Administration", "Board meeting travel", "G&A: Board meeting travel"},
		{"Marketing", "Marketing travel", "Marketing travel"},
	} {
		if got := budgetLineName(engagemententity.BudgetLine{FunctionName: c.fn, SubFunction: c.sub}); got != c.want {
			t.Errorf("%s %s = %q, want %q", c.fn, c.sub, got, c.want)
		}
	}
}

// One rule only: the allocation type decides the line. Anything else, or a
// line that is not Active in the year, is no line.
func TestBudgetLineOf(t *testing.T) {
	lines := []engagemententity.BudgetLine{
		{ID: 1, Code: "SALES_EU", Status: "Active"},
		{ID: 2, Code: "OLD", Status: "Retired"},
	}
	for name, c := range map[string]struct {
		rule budgetRule
		want int
	}{
		"line rule":           {budgetRule{"LINE", "SALES_EU"}, 1},
		"line not in year":    {budgetRule{"LINE", "GA_BOARD"}, 0},
		"retired line":        {budgetRule{"LINE", "OLD"}, 0},
		"line without a code": {budgetRule{"LINE", ""}, 0},
		"region is not read":  {budgetRule{"REGION", "SALES_EU"}, 0},
		"team is not read":    {budgetRule{"TEAM", "SALES_EU"}, 0},
		"engagement kind":     {budgetRule{"ENGAGEMENT", ""}, 0},
		"no rule":             {budgetRule{}, 0},
	} {
		got := budgetLineOf(c.rule, lines)
		switch {
		case c.want == 0 && got != nil:
			t.Errorf("%s: got line %d, want none", name, got.ID)
		case c.want != 0 && (got == nil || got.ID != c.want):
			t.Errorf("%s: got %v, want line %d", name, got, c.want)
		}
	}
}

func TestBudgetMedian(t *testing.T) {
	if got := budgetMedian([]float64{3, 1, 2}); got != 2 {
		t.Errorf("odd = %v", got)
	}
	if got := budgetMedian([]float64{4, 1, 2, 3}); got != 2.5 {
		t.Errorf("even = %v", got)
	}
	if got := budgetMedian(nil); got != 0 {
		t.Errorf("empty = %v", got)
	}
}
