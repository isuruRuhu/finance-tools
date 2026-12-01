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

// fxRatesMax is the most rates one POST may carry.
const fxRatesMax = 500

var fxCurrency = regexp.MustCompile(`^[A-Z]{3,8}$`)

// FxRateHandler serves the exchange rates the Travel Costs dashboard keeps.
type FxRateHandler struct {
	repo repository.FxRateRepository
	now  func() time.Time
}

// NewFxRateHandler constructs a FxRateHandler.
func NewFxRateHandler(repo repository.FxRateRepository) *FxRateHandler {
	return &FxRateHandler{repo: repo, now: time.Now}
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

// Save handles POST /dashboard/fx-rates: keeps month-end rates of past months; a rate already kept is not replaced.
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
		d, err := time.Parse("2006-01-02", f.RateDate)
		if err != nil || !fxCurrency.MatchString(f.Currency) || !(f.Rate > 0) || math.IsInf(f.Rate, 0) {
			writeServiceError(w, r, &apierror.ValidationError{
				Msg: "each rate needs a currency code, a rateDate (YYYY-MM-DD) and a rate above 0"})
			return
		}
		if d.AddDate(0, 0, 1).Day() != 1 || d.Format("2006-01") >= h.now().UTC().Format("2006-01") {
			writeServiceError(w, r, &apierror.ValidationError{
				Msg: "rateDate must be the last day of a month before the current month"})
			return
		}
	}
	if err := h.repo.Save(r.Context(), body.Items); err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
