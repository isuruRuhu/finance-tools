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

package service

import (
	"context"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

// RegionRules are the region to Sales line rules, for the customer engagement
// form's suggestion. The rows are reference data, so they come from the cache.
func (s *BudgetService) RegionRules(ctx context.Context) ([]domain.BudgetRegionRule, error) {
	rules, err := s.regionRules(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.BudgetRegionRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, domain.BudgetRegionRule{Region: r.Region, SubRegion: r.SubRegion, LineCode: r.LineCode})
	}
	return out, nil
}
