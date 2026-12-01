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
	"time"
)

func TestBudgetTypicalFrom_FitsTheLedgerLimit(t *testing.T) {
	for _, d := range []string{"2026-11-29", "2026-12-31", "2028-02-29", "2027-03-31", "2026-01-01"} {
		now, _ := time.Parse(time.DateOnly, d)
		if days := now.Sub(budgetTypicalFrom(now)).Hours() / 24; days > 731 || days < 700 {
			t.Errorf("%s: window is %v days", d, days)
		}
	}
}
