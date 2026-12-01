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
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/repository"
)

type fakeFxRepo struct{ kept []repository.FxRate }

func (f *fakeFxRepo) List(context.Context) ([]repository.FxRate, error) { return f.kept, nil }
func (f *fakeFxRepo) Save(_ context.Context, r []repository.FxRate) error {
	f.kept = append(f.kept, r...)
	return nil
}

// fxHandler is a handler whose clock reads 5 Nov 2026.
func fxHandler(repo *fakeFxRepo) *FxRateHandler {
	h := NewFxRateHandler(repo)
	h.now = func() time.Time { return time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC) }
	return h
}

func TestFxRates_SaveThenList(t *testing.T) {
	repo := &fakeFxRepo{}
	h := fxHandler(repo)
	w := httptest.NewRecorder()
	h.Save(w, httptest.NewRequest(http.MethodPost, "/dashboard/fx-rates", strings.NewReader(
		`{"items":[{"currency":" lkr ","rateDate":"2026-10-31","rate":332.663},`+
			`{"currency":"EUR","rateDate":"2026-09-30","rate":0.9}]}`)))
	if w.Code != http.StatusNoContent {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	if len(repo.kept) != 2 || repo.kept[0] != (repository.FxRate{Currency: "LKR", RateDate: "2026-10-31", Rate: 332.663}) {
		t.Fatalf("kept = %+v", repo.kept)
	}
	w = httptest.NewRecorder()
	h.List(w, httptest.NewRequest(http.MethodGet, "/dashboard/fx-rates", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"rate":332.663`) {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
}

func TestFxRates_SaveRejectsBadRates(t *testing.T) {
	for _, body := range []string{
		`{"items":[]}`,
		`{"items":[{"currency":"LKR","rateDate":"31-10-2026","rate":1}]}`,
		`{"items":[{"currency":"L","rateDate":"2026-10-31","rate":1}]}`,
		`{"items":[{"currency":"LKR","rateDate":"2026-10-31","rate":-1}]}`,
		`{"items":[{"currency":"LKR","rateDate":"2026-10-31","rate":0}]}`,
		`{"items":[{"currency":"LKR","rateDate":"2026-10-31"}]}`,             // no rate
		`{"items":[{"currency":"LKR","rateDate":"2026-10-31","rate":null}]}`, // null rate
		`{"items":[{"currency":"LKR","rateDate":"2026-10-30","rate":1}]}`,    // not a month end
		`{"items":[{"currency":"LKR","rateDate":"2026-11-30","rate":1}]}`,    // the current month
		`{"items":[{"currency":"LKR","rateDate":"2026-12-31","rate":1}]}`,    // a later month
	} {
		repo := &fakeFxRepo{}
		w := httptest.NewRecorder()
		fxHandler(repo).Save(w, httptest.NewRequest(http.MethodPost, "/dashboard/fx-rates", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest || len(repo.kept) != 0 {
			t.Errorf("%s: %d, kept %d; want 400 and nothing kept", body, w.Code, len(repo.kept))
		}
	}
}
