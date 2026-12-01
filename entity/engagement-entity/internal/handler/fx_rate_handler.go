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
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/entity/engagement-entity/internal/repository"
)

// fxRatesMax is the most rates one PUT may carry.
const fxRatesMax = 500

var fxCurrency = regexp.MustCompile(`^[A-Z]{3,8}$`)

// FxRateHandler serves the exchange rates the Travel Costs dashboard keeps.
type FxRateHandler struct{ repo repository.FxRateRepository }

// NewFxRateHandler constructs a FxRateHandler.
func NewFxRateHandler(repo repository.FxRateRepository) *FxRateHandler {
	return &FxRateHandler{repo: repo}
}

type fxRatesBody struct {
	Items []repository.FxRate `json:"items"`
}

// List handles GET /dashboard/fx-rates: every kept rate.
func (h *FxRateHandler) List(w http.ResponseWriter, r *http.Request) {
	items, err := h.repo.List(r.Context())
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, fxRatesBody{Items: items})
}

// Save handles PUT /dashboard/fx-rates: keeps the given rates. A rate already
// kept for a currency and date is not replaced.
func (h *FxRateHandler) Save(w http.ResponseWriter, r *http.Request) {
	var body fxRatesBody
	if !decodeRequest(w, r, &body) {
		return
	}
	if len(body.Items) == 0 || len(body.Items) > fxRatesMax {
		writeServiceError(w, r, &apierror.ValidationError{Msg: "items must hold between 1 and 500 rates"})
		return
	}
	for i := range body.Items {
		f := &body.Items[i]
		f.Currency = strings.ToUpper(strings.TrimSpace(f.Currency))
		if _, err := time.Parse("2006-01-02", f.RateDate); err != nil || !fxCurrency.MatchString(f.Currency) ||
			f.Rate < 0 || math.IsNaN(f.Rate) || math.IsInf(f.Rate, 0) {
			writeServiceError(w, r, &apierror.ValidationError{Msg: "each rate needs a currency code, a rateDate (YYYY-MM-DD) and a rate of 0 or more"})
			return
		}
	}
	if err := h.repo.Save(r.Context(), body.Items); err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
