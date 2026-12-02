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

package config

import (
	"strings"
	"testing"
	"time"
)

// BUDGETS_ENABLED defaults to true, parses as a bool and refuses anything else.
func TestBudgetsEnabledDefaultsToOn(t *testing.T) {
	for _, c := range []struct {
		env  string
		want bool
	}{{"", true}, {"true", true}, {"false", false}, {"FALSE", false}, {"0", false}, {"1", true}} {
		t.Setenv("BUDGETS_ENABLED", c.env)
		if got, err := budgetsEnabledFromEnv(); err != nil || got != c.want {
			t.Errorf("BUDGETS_ENABLED=%q: %v %v, want %v", c.env, got, err, c.want)
		}
	}
	for _, bad := range []string{"no", "off", "yes please"} {
		t.Setenv("BUDGETS_ENABLED", bad)
		if _, err := budgetsEnabledFromEnv(); err == nil || err.Error() != "BUDGETS_ENABLED must be true or false" {
			t.Errorf("BUDGETS_ENABLED=%q: err = %v, want a startup error", bad, err)
		}
	}
}

// BUDGETS_EFFECTIVE_FROM defaults to 2027-01-01T00:00:00Z, an explicit value overrides it (and is kept in UTC), and a
// value that is set but unusable fails Load with a message that names the setting: it never turns the feature off
// silently.
func TestLoadBudgetsEffectiveFrom(t *testing.T) {
	clearEnv(t)
	t.Setenv("BUDGETS_EFFECTIVE_FROM", "")
	c, err := Load()
	if err != nil || !c.BudgetsEffectiveFrom.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("default: %v %v", c, err)
	}
	t.Setenv("BUDGETS_EFFECTIVE_FROM", " 2026-12-15T05:30:00+05:30 ")
	c, err = Load()
	if err != nil || !c.BudgetsEffectiveFrom.Equal(time.Date(2026, 12, 15, 0, 0, 0, 0,
		time.UTC)) || c.BudgetsEffectiveFrom.Location() != time.UTC {
		t.Fatalf("explicit: %v %v", c.BudgetsEffectiveFrom, err)
	}
	for _, bad := range []string{"15 Dec 2026", "2026-12-15", "tomorrow"} {
		t.Setenv("BUDGETS_EFFECTIVE_FROM", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "BUDGETS_EFFECTIVE_FROM") {
			t.Errorf("%q: err = %v, want a startup error naming the setting", bad, err)
		}
	}
}
