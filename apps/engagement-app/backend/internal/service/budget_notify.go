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
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/email"
)

// Durable emails of a budget state. The entity keeps, with each allocation's row,
// a state key (status#sequence, it moves on every change) and the state whose
// email was sent. Whoever is about to send the email of a state first claims it
// (the entity lets one claimant through), sends, then marks it done; a failed
// send releases the claim. So an email is sent for every state the row reaches
// even when the request that moved it timed out, the process died between the
// commit and the send, or a refused decision left the row decided afresh, and a
// state's email is never sent by two senders at the same time. The sweep sends
// the stragglers. A send that succeeded but could not be marked done is sent
// again by a later pass: delivery is at least once, never concurrent.

// notifyHint is what only the request that moved the row knows.
type notifyHint struct {
	// before is the row as it was before a super admin gave a rejected allocation another line.
	before *engagemententity.AllocationBudget
}

// notifiable are the states that have an email.
func notifiable(status string) bool {
	switch status {
	case engagemententity.AllocationBudgetNoLine, engagemententity.AllocationBudgetPending, engagemententity.AllocationBudgetPendingLeadership,
		engagemententity.AllocationBudgetApproved, engagemententity.AllocationBudgetRejected:
		return true
	}
	return false
}

// newClaimID is a random identifier for one sender's claim.
func newClaimID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return time.Now().Format("20060102150405.000000000")
	}
	return hex.EncodeToString(b)
}

// budgetNotifyMaxFailures is how many failed sends of one (allocation, state email) a process makes before it
// gives up on it: with the sweep every ten minutes, about an hour. It logs one error and the sweep counts it.
const budgetNotifyMaxFailures = 6

// notifyRow sends the emails of the row's current state in the background.
func (s *BudgetService) notifyRow(ctx context.Context, rec engagemententity.AllocationBudget, hint notifyHint) {
	if !notifiable(rec.Status) || rec.StateKey == "" || (rec.NotifiedKey == rec.StateKey && !s.confirmDue(rec)) {
		return
	}
	goSafe(ctx, &s.bg, nil, func() {
		mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		defer cancel()
		s.notifyRowSync(mctx, rec, hint)
	})
}

// confirmDue: an Approved row with a trip whose allocation confirmation was not sent for this state.
func (s *BudgetService) confirmDue(rec engagemententity.AllocationBudget) bool {
	return rec.Status == engagemententity.AllocationBudgetApproved && rec.JobNumber != nil && s.tripCreated != nil &&
		rec.ConfirmNotifiedKey != rec.StateKey+confirmSuffix
}

// confirmSuffix names the second email of an Approved state (the allocation's confirmation), which the entity
// tracks apart from the decision email: one failing never makes the other repeat.
const confirmSuffix = ":confirm"

// failureCount and countFailure keep, per process, the consecutive failed sends of one email.
func (s *BudgetService) failures(key string) int {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	return s.failed[key]
}

// countFailure counts one more failed send of an email and returns the count.
func (s *BudgetService) countFailure(key string) int {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	if s.failed == nil {
		s.failed = map[string]int{}
	}
	s.failed[key]++
	return s.failed[key]
}

// clearFailures forgets the failed sends of an email after it was sent.
func (s *BudgetService) clearFailures(key string) {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	delete(s.failed, key)
}

// notifyResult is what one pass of notifications did.
type notifyResult struct{ sent, gaveUp int }

// unit claims one email of a state, sends it and marks it done; a failed send releases the claim, and after
// budgetNotifyMaxFailures of them the process stops trying that email and says so once.
func (s *BudgetService) unit(ctx context.Context, id, key string, send func() error) notifyResult {
	fk := id + "|" + key
	if s.failures(fk) >= budgetNotifyMaxFailures {
		return notifyResult{}
	}
	claim := newClaimID()
	ok, err := s.entity.ClaimAllocationNotification(ctx, id, claim, key)
	if err != nil {
		slog.ErrorContext(ctx, "budget email: the claim failed, the sweep will retry", "allocation", id, "state", key,
			"err", err.Error())
		return notifyResult{}
	}
	if !ok {
		return notifyResult{} // sent, or being sent, or the row moved on
	}
	if err := send(); err != nil {
		if rerr := s.entity.ReleaseAllocationNotification(ctx, id, claim, key); rerr != nil {
			slog.ErrorContext(ctx, "budget email claim not released: it expires on its own", "allocation", id, "err",
				rerr.Error())
		}
		if n := s.countFailure(fk); n >= budgetNotifyMaxFailures {
			slog.ErrorContext(ctx, "budget email given up after repeated failures: a person must look at it", "allocation", id,
				"state", key, "failures", n,
				"errType", fmt.Sprintf("%T", err))
			return notifyResult{gaveUp: 1}
		}
		slog.ErrorContext(ctx, "budget email not sent, released for the sweep", "allocation", id, "state", key, "errType",
			fmt.Sprintf("%T", err))
		return notifyResult{}
	}
	s.clearFailures(fk)
	if err := s.entity.AllocationNotificationDone(ctx, id, claim, key); err != nil {
		slog.ErrorContext(ctx, "budget email sent but not marked done: it may be sent again", "allocation", id, "state",
			key, "err", err.Error())
	}
	return notifyResult{sent: 1}
}

// notifyRowSync sends what the row's state still needs: the state's own email (marker notified_key) and, for an
// Approved state with a trip, the allocation confirmation (marker confirm_notified_key), each on its own.
func (s *BudgetService) notifyRowSync(ctx context.Context, rec engagemententity.AllocationBudget,
	hint notifyHint) notifyResult {
	var out notifyResult
	add := func(r notifyResult) { out.sent += r.sent; out.gaveUp += r.gaveUp }
	if rec.NotifiedKey != rec.StateKey {
		add(s.unit(ctx, rec.AllocationID, rec.StateKey, func() error { return s.sendState(ctx, rec, hint) }))
	}
	if s.confirmDue(rec) {
		add(s.unit(ctx, rec.AllocationID, rec.StateKey+confirmSuffix,
			func() error { return s.tripCreated(ctx, rec.AllocationID) }))
	}
	return out
}

// sendState sends the email a state needs, built from the row alone (so the sweep
// sends exactly what the request would have).
func (s *BudgetService) sendState(ctx context.Context, rec engagemententity.AllocationBudget, hint notifyHint) error {
	switch rec.Status {
	case engagemententity.AllocationBudgetNoLine:
		year := 0
		if rec.BudgetYear != nil {
			year = *rec.BudgetYear
		}
		return s.sendLineNeeded(ctx,
			email.BudgetLineTrip{AllocationID: rec.AllocationID, Year: year, TravellerEmail: rec.TravellerEmail,
				Country: allocStr(rec.Country), StartDate: rec.StartDate, EndDate: rec.EndDate, AllocationType: allocStr(rec.AllocationType),
				Engagement: strings.TrimSpace(rec.EngagementID + " " + allocStr(rec.CustomerName)), Allocator: rec.AddedBy})
	case engagemententity.AllocationBudgetPending, engagemententity.AllocationBudgetPendingLeadership:
		l, err := s.lineOfRecord(ctx, rec)
		if err != nil || l == nil {
			return errors.New("the line of the row is not known")
		}
		t := s.recordTrip(rec, *l, "")
		if rec.Status == engagemententity.AllocationBudgetPendingLeadership {
			leaders, err := s.leadership(ctx)
			if err != nil {
				return err
			}
			t.Leadership = leaders
			t.Decider, t.Stage = allocStr(rec.OwnerDecidedBy), domain.BudgetStageOwner
			return s.sendMailSync(ctx, email.BudgetOverApprovalNeeded, t, domainBreakdown(rec.Breakdown))
		}
		if b := hint.before; b != nil && b.Status == engagemententity.AllocationBudgetRejected {
			t.AfterRejection, t.RejectionReason = true, allocStr(b.Reason)
			if b.BudgetLineID != nil {
				t.PreviousLine = s.lineName(ctx, *b.BudgetLineID)
			}
		}
		return s.sendMailSync(ctx, email.BudgetApprovalNeeded, t, nil)
	case engagemententity.AllocationBudgetApproved:
		if rec.OwnerDecidedBy != nil || rec.LeadershipDecidedBy != nil {
			l, err := s.lineOfRecord(ctx, rec)
			if err != nil || l == nil {
				return errors.New("the line of the row is not known")
			}
			t := s.recordTrip(rec, *l, allocStr(rec.JobNumber))
			t.Decider, t.Stage = allocStr(rec.OwnerDecidedBy), domain.BudgetStageOwner
			if rec.LeadershipDecidedBy != nil {
				t.Decider, t.Stage = *rec.LeadershipDecidedBy, domain.BudgetStageLeadership
			}
			if err := s.sendMailSync(ctx, email.BudgetApproved, t, domainBreakdown(rec.Breakdown)); err != nil {
				return err
			}
		}
		// The allocation's confirmation is its own email with its own marker (see notifyRowSync).
	case engagemententity.AllocationBudgetRejected:
		l, err := s.lineOfRecord(ctx, rec)
		if err != nil || l == nil {
			return errors.New("the line of the row is not known")
		}
		t := s.recordTrip(rec, *l, "")
		t.Decider, t.Stage, t.Reason = allocStr(rec.OwnerDecidedBy), domain.BudgetStageOwner, allocStr(rec.Reason)
		if rec.RejectedStage != nil && *rec.RejectedStage == domain.BudgetStageLeadership && rec.LeadershipDecidedBy != nil {
			t.Decider, t.Stage = *rec.LeadershipDecidedBy, domain.BudgetStageLeadership
		}
		return s.sendMailSync(ctx, email.BudgetRejected, t, domainBreakdown(rec.Breakdown))
	}
	return nil
}

// budgetNotifyBatch is how many unsent states one sweep sends.
const budgetNotifyBatch = 50

// notifyPending sends the emails of states nobody has sent (and nobody is sending):
// a request that timed out, a process that died after the commit, a refused
// decision whose fresh state was never notified, a confirmation for a trip created
// later. It returns what it sent and what it gave up on.
func (s *BudgetService) notifyPending(ctx context.Context) (notifyResult, error) {
	rows, err := s.entity.PendingAllocationNotifications(ctx, budgetNotifyBatch)
	if err != nil {
		return notifyResult{}, err
	}
	var out notifyResult
	for _, r := range rows {
		x := s.notifyRowSync(ctx, r, notifyHint{})
		out.sent += x.sent
		out.gaveUp += x.gaveUp
	}
	return out, nil
}
