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

package repository

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// FxRate is one exchange rate: units of Currency for 1 USD on RateDate.
type FxRate struct {
	Currency string  `json:"currency"`
	RateDate string  `json:"rateDate"`
	Rate     float64 `json:"rate"`
}

// FxRateRepository keeps the dashboard's exchange rates (travelapp.dashboard_fx_rate).
type FxRateRepository interface {
	// List returns every kept rate.
	List(ctx context.Context) ([]FxRate, error)
	// Save keeps the rates; one already kept for a currency and date is left as is.
	Save(ctx context.Context, rates []FxRate) error
}

type fxRateRepo struct{ travel *sql.DB }

// NewFxRateRepository constructs a FxRateRepository over the travelapp pool.
func NewFxRateRepository(travel *sql.DB) FxRateRepository { return &fxRateRepo{travel: travel} }

func (r *fxRateRepo) List(ctx context.Context) ([]FxRate, error) {
	rows, err := r.travel.QueryContext(ctx,
		`SELECT currency, DATE_FORMAT(rate_date, '%Y-%m-%d'), rate FROM dashboard_fx_rate`)
	if err != nil {
		return nil, fmt.Errorf("fxRate.List: %w", err)
	}
	defer rows.Close()
	out := []FxRate{}
	for rows.Next() {
		var f FxRate
		if err := rows.Scan(&f.Currency, &f.RateDate, &f.Rate); err != nil {
			return nil, fmt.Errorf("fxRate.List scan: %w", err)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fxRate.List rows: %w", err)
	}
	return out, nil
}

func (r *fxRateRepo) Save(ctx context.Context, rates []FxRate) error {
	if len(rates) == 0 {
		return nil
	}
	// A fixed order keeps two replicas saving overlapping batches from locking rows in opposite orders.
	rates = slices.Clone(rates)
	slices.SortFunc(rates, func(a, b FxRate) int {
		return cmp.Or(strings.Compare(a.Currency, b.Currency), strings.Compare(a.RateDate, b.RateDate))
	})
	args := make([]any, 0, len(rates)*3)
	for _, f := range rates {
		args = append(args, f.Currency, f.RateDate, f.Rate)
	}
	q := `INSERT INTO dashboard_fx_rate (currency, rate_date, rate) VALUES ` +
		strings.TrimSuffix(strings.Repeat("(?, ?, ?), ", len(rates)), ", ") +
		` ON DUPLICATE KEY UPDATE rate = rate`
	if _, err := r.travel.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("fxRate.Save: %w", err)
	}
	return nil
}
