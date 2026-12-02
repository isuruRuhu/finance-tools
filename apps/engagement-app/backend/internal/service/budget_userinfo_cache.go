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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

// userSnapshotTTL is how long the owners and leadership snapshot behind /user-info is used before it is refreshed.
const userSnapshotTTL = 10 * time.Minute

// userSnapshot is who owns an Active line and who is a leadership approver, as of at.
type userSnapshot struct {
	owners  map[string]bool
	leaders map[string]bool
	at      time.Time
}

// userInfoState holds the snapshot and the flag that stops two refreshes running at once.
type userInfoState struct {
	mu         sync.Mutex
	snap       *userSnapshot
	refreshing atomic.Bool
}

// RefreshUserSnapshot reads the lines and the leadership list and keeps who owns and who leads in memory. The sweep
// calls it every pass and a request that finds the snapshot cold or old starts it in the background; /user-info never
// waits for it.
func (s *BudgetService) RefreshUserSnapshot(ctx context.Context) {
	lines, err := s.currentLines(ctx) // read from the entity, not the reference cache: this snapshot is itself a cache
	if err == nil {
		var leaders []string
		if leaders, err = s.entity.LeadershipApprovers(ctx); err == nil {
			s.storeSnapshot(lines, leaders)
			return
		}
	}
	if !budgetUnavailable(err) { // tables not installed yet is an expected state, said elsewhere
		slog.WarnContext(ctx, "user-info snapshot not refreshed", "err", err.Error())
	}
}

// storeSnapshot keeps who owns an Active line and who leads, as of now.
func (s *BudgetService) storeSnapshot(lines []engagemententity.BudgetLine, leaders []string) {
	snap := &userSnapshot{owners: map[string]bool{}, leaders: map[string]bool{}, at: s.now()}
	for _, l := range lines {
		if l.Status != domain.BudgetLineActive {
			continue
		}
		for _, e := range l.HolderEmails {
			snap.owners[strings.ToLower(strings.TrimSpace(e))] = true
		}
	}
	for _, e := range leaders {
		snap.leaders[strings.ToLower(strings.TrimSpace(e))] = true
	}
	s.userInfo.mu.Lock()
	s.userInfo.snap = snap
	s.userInfo.mu.Unlock()
}

// userSnapshotFor returns the snapshot, and starts a refresh behind the request when it is missing or old. It never
// reads the entity itself.
func (s *BudgetService) userSnapshotFor(ctx context.Context) *userSnapshot {
	s.userInfo.mu.Lock()
	snap := s.userInfo.snap
	s.userInfo.mu.Unlock()
	if (snap == nil || s.now().Sub(snap.at) > userSnapshotTTL) && s.userInfo.refreshing.CompareAndSwap(false, true) {
		goSafe(ctx, &s.bg, nil, func() {
			defer s.userInfo.refreshing.Store(false)
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			s.RefreshUserSnapshot(rctx)
		})
	}
	return snap
}

// IsOwnerFromMemory reports whether addr owns an Active line, from the snapshot only: false while it is cold.
func (s *BudgetService) IsOwnerFromMemory(ctx context.Context, addr string) bool {
	snap := s.userSnapshotFor(ctx)
	return snap != nil && snap.owners[strings.ToLower(strings.TrimSpace(addr))]
}

// IsLeaderFromMemory reports whether addr is a leadership approver, from the snapshot only: false while it is cold.
func (s *BudgetService) IsLeaderFromMemory(ctx context.Context, addr string) bool {
	snap := s.userSnapshotFor(ctx)
	return snap != nil && snap.leaders[strings.ToLower(strings.TrimSpace(addr))]
}
