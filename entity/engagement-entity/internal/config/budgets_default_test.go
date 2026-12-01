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
	"os"
	"testing"
	"time"
)

// BUDGETS_ENABLED defaults to true in the entity and "false" is the off switch; BUDGETS_EFFECTIVE_FROM defaults
// (in main) to the named constant, which must be 2027-01-01T00:00:00Z.
func TestBudgetsDefaults(t *testing.T) {
	if tm, err := time.Parse(time.RFC3339, DefaultBudgetsEffectiveFrom); err != nil || !tm.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("default go-live = %q (%v)", DefaultBudgetsEffectiveFrom, err)
	}
	for _, c := range []struct {
		env  string
		want bool
	}{{"", true}, {"true", true}, {"false", false}, {"FALSE", false}} {
		os.Setenv("BUDGETS_ENABLED", c.env)
		cfg, err := budgetsEnabledFromEnv(), error(nil)
		if err != nil || cfg != c.want {
			t.Errorf("BUDGETS_ENABLED=%q: %v (%v), want %v", c.env, cfg, err, c.want)
		}
	}
	os.Unsetenv("BUDGETS_ENABLED")
}
