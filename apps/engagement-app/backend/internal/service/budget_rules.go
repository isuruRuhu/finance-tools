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
	"sort"
	"strings"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

// The pure logic of Travel Budgets: line names and the one rule that decides a
// trip's line. No I/O here, so every rule is table tested.

// budgetLineName is a line's name everywhere: "Sales: EU", "R&D: IAM Product"
// and "G&A: Board meeting travel", the bare sub-function for the rest.
func budgetLineName(l engagemententity.BudgetLine) string {
	switch strings.TrimSpace(l.FunctionName) {
	case "Sales":
		return "Sales: " + l.SubFunction
	case "Research and Development":
		return "R&D: " + l.SubFunction
	case "General Administration":
		return "G&A: " + l.SubFunction
	}
	return l.SubFunction
}

// budgetNorm trims and lower-cases a value for matching.
func budgetNorm(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// budgetRule is the rule of an allocation type. Only kind LINE decides a
// line: the region, team and engagement kinds of the first version are no
// longer read, so a type that still has one has no line until a super admin
// maps it.
type budgetRule struct {
	Kind     string
	LineCode string
}

// budgetLineOf is the Active line of the year that the allocation type's rule
// points at, nil when the type has none (no rule, an old kind, or a line that
// is retired or not of the year).
func budgetLineOf(r budgetRule, lines []engagemententity.BudgetLine) *engagemententity.BudgetLine {
	if r.Kind != domain.BudgetRuleLine || r.LineCode == "" {
		return nil
	}
	for i := range lines {
		if lines[i].Code == r.LineCode && lines[i].Status == domain.BudgetLineActive {
			return &lines[i]
		}
	}
	return nil
}

// budgetCountry is a country as a grouping key; "" for a blank one.
func budgetCountry(c *string) string {
	if c == nil {
		return ""
	}
	return budgetNorm(*c)
}

// budgetMedian is the median of v (v is sorted in place), rounded to cents.
func budgetMedian(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	mid := len(v) / 2
	if len(v)%2 == 1 {
		return dashboardRound(v[mid])
	}
	return dashboardRound((v[mid-1] + v[mid]) / 2)
}
