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

package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A top-level null must not reach a mutation as an empty request: it would clear the leadership list or
// start an unscoped reconcile.
func TestBudgetMutationsRejectANullBody(t *testing.T) {
	h := NewAllocationBudgetHandler(nil)
	for name, call := range map[string]func(http.ResponseWriter, *http.Request){
		"leadership": h.SaveLeadershipApprovers,
		"reconcile":  h.Reconcile,
	} {
		w := httptest.NewRecorder()
		call(w, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(" null ")))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: null body = %d %s", name, w.Code, w.Body)
		}
	}
}
