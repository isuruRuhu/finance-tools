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

package domain

import (
	"encoding/json"
	"testing"
)

// A field that exists only while budgets are on is left out when it was never set (so the response with budgets off
// is what it always was), written as null when set to nothing, and as the value when set.
func TestOptional_LeftOutWhenNeverSetNullWhenEmptyTheValueWhenPresent(t *testing.T) {
	type body struct {
		ID     int                            `json:"id"`
		Budget Optional[AllocationBudgetView] `json:"budget,omitzero"`
	}
	for name, c := range map[string]struct {
		in   body
		want string
	}{
		"never set": {body{ID: 1}, `{"id":1}`},
		"null":      {body{ID: 1, Budget: Present[AllocationBudgetView](nil)}, `{"id":1,"budget":null}`},
		"value":     {body{ID: 1, Budget: Present(&AllocationBudgetView{AllocationID: "A1", State: "Approved"})}, ""},
	} {
		b, err := json.Marshal(c.in)
		if err != nil {
			t.Fatal(err)
		}
		if c.want != "" && string(b) != c.want {
			t.Errorf("%s: %s, want %s", name, b, c.want)
		}
		if c.want == "" && !json.Valid(b) {
			t.Errorf("%s: %s", name, b)
		}
	}
	var withValue body
	withValue.Budget = Present(&AllocationBudgetView{AllocationID: "A1"})
	if b, _ := json.Marshal(withValue); string(b) == `{"id":0}` || string(b) == `{"id":0,"budget":null}` {
		t.Errorf("a present value must be written: %s", b)
	}
}
