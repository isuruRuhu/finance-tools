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
	"context"
	"log/slog"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

// UserInfoBudgets is the budgets object of GET /user-info. It never reads the entity and never fails: it answers
// from the last read of the entity's budget state (the sweep forces one every ten minutes, the screens refresh it
// when it is older), and answers nil (the object is left out) while that state is unknown, the entity is not
// applying budgets, or its go-live instant is unusable. Enforcing is computed from the clock at each call, so
// it flips exactly at the instant, whatever the age of the cached state.
func (s *BudgetService) UserInfoBudgets(ctx context.Context) *domain.BudgetsInfo {
	s.stateMu.Lock()
	st, ok := s.stateVal, s.stateOK
	s.stateMu.Unlock()
	if !ok {
		slog.DebugContext(ctx, "user-info: budgets left out, the entity's budget state is not known yet")
		return nil
	}
	from := goLiveOf(st)
	if !st.Applying || from == nil {
		slog.DebugContext(ctx, "user-info: budgets left out, the entity is not applying budgets", "applying", st.Applying)
		return nil
	}
	return &domain.BudgetsInfo{Enabled: true, Enforcing: !s.now().Before(*from),
		EffectiveFrom: from.UTC().Format(time.RFC3339), DocsURL: s.opts.DocsURL}
}

// LinesAccepted says whether an allocation type save handles a line: only while the entity is applying budgets,
// the same condition that puts the budgets object in /user-info.
func (s *BudgetService) LinesAccepted(ctx context.Context) bool { return s.UserInfoBudgets(ctx) != nil }

// LinesRequired says whether an allocation type must have a line now: from the entity's go-live instant only.
// Before it a save without a line is accepted, so a webapp that has no line field keeps working.
func (s *BudgetService) LinesRequired(ctx context.Context) bool {
	b := s.UserInfoBudgets(ctx)
	return b != nil && b.Enforcing
}
