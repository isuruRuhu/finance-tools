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

package domain

// BudgetRegionRule maps a funding region (a trailing * is a prefix) and an
// optional sub region to the code of a Sales line. LineCode is nil for no line.
type BudgetRegionRule struct {
	Region    string  `json:"region"`
	SubRegion *string `json:"subRegion"`
	LineCode  *string `json:"lineCode"`
}

// BudgetRegionRules is GET /budgets/region-rules.
type BudgetRegionRules struct {
	Rules []BudgetRegionRule `json:"rules"`
}
