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
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/config"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/domain"
)

func callCount(f *fakeDashboardEntity, name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == name {
			n++
		}
	}
	return n
}

func twoCostLines() []engagemententity.DashboardCostEntry {
	return []engagemententity.DashboardCostEntry{
		entry("INV-1", "invoice", "TRV-1", "2026-10-14", "USD", 100),
		entry("PD-1", "perDiem", "TRV-1", "2026-10-15", "USD", 40),
	}
}

func TestDashboardCache_TTLFromConfig(t *testing.T) {
	f := &fakeDashboardEntity{}
	if s := NewDashboardService(f, nil, nil, dashboardNow).(*dashboardService); s.cacheTTL != config.DefaultDashboardCacheTTL || config.DefaultDashboardCacheTTL != 12*time.Hour {
		t.Errorf("default TTL = %v, want 12h", s.cacheTTL)
	}
	if s := NewDashboardService(f, nil, nil, dashboardNow, WithCacheTTL(30*time.Minute)).(*dashboardService); s.cacheTTL != 30*time.Minute || s.costCache.ttl != 30*time.Minute || s.aggCache.ttl != 30*time.Minute {
		t.Errorf("override TTL = %v", s.cacheTTL)
	}

	// 0 disables: every request reads the entity again.
	off := NewDashboardService(f, nil, nil, dashboardNow, WithCacheTTL(0))
	p := dashboardPerms("tt@wso2.com", dashboardEmployeeAlloc, dashboardEmployeeAlloc, append([]int{1}, dashboardEmployeeTravel...), append([]int{1}, dashboardEmployeeTravel...))
	for i := 0; i < 2; i++ {
		if _, err := off.Dashboard(context.Background(), p, []string{"travelTeam"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := callCount(f, "travelTeam"); n != 2 {
		t.Errorf("entity calls with TTL 0 = %d, want 2", n)
	}
	cf := &fakeDashboardEntity{costResp: &engagemententity.DashboardCostLines{Items: twoCostLines()}}
	offCost := NewDashboardService(cf, nil, nil, dashboardNow, WithCacheTTL(0))
	mustSummary(t, offCost, tsaPerms(), cq)
	mustSummary(t, offCost, tsaPerms(), cq)
	if cf.costCalls != 4 { // current + previous range, twice
		t.Errorf("cost reads with TTL 0 = %d, want 4", cf.costCalls)
	}
}

// Two callers with different privileges share one cost read and still get
// different answers, because the privilege filter runs after the cache.
func TestDashboardCache_CostSetSharedButFilteredPerCaller(t *testing.T) {
	svc, f := costService(twoCostLines(), nil)
	full := mustSummary(t, svc, tsaPerms(), cq)
	reads := f.costCalls
	// Travel 39 only: invoices, no per diem section (41, 42).
	limited := mustSummary(t, svc, finPerms(39), cq)
	if f.costCalls != reads {
		t.Errorf("second caller read the entity again: %d -> %d", reads, f.costCalls)
	}
	if full.Kpis.Total.Value != 140 {
		t.Errorf("full total = %v, want 140", full.Kpis.Total.Value)
	}
	if limited.Kpis.Total.Value == full.Kpis.Total.Value {
		t.Errorf("limited caller got the full total %v: the cache shared a filtered answer", limited.Kpis.Total.Value)
	}
	// And the full caller is unchanged by the limited caller's read.
	if again := mustSummary(t, svc, tsaPerms(), cq); again.Kpis.Total.Value != 140 {
		t.Errorf("full total after = %v", again.Kpis.Total.Value)
	}
}

// Data As Of is when the cached data was loaded, not when it was asked for.
func TestDashboardCache_DataAsOfIsLoadTime(t *testing.T) {
	now := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	f := &fakeDashboardEntity{costResp: &engagemententity.DashboardCostLines{Items: twoCostLines()}}
	svc := NewDashboardService(f, nil, nil, func() time.Time { return now })
	first := mustSummary(t, svc, tsaPerms(), cq)
	now = now.Add(30 * time.Minute)
	second := mustSummary(t, svc, finPerms(39, 41), cq)
	if first.DataAsOf != "2026-11-05T09:00:00Z" || second.DataAsOf != first.DataAsOf {
		t.Errorf("dataAsOf = %s then %s, want the 09:00 load time both times", first.DataAsOf, second.DataAsOf)
	}
}

// A failed read is not kept; a partial set is kept for a minute at most; a
// complete set for the full TTL.
func TestDashboardCache_FailuresAndPartialSetsAreNotKeptLong(t *testing.T) {
	f := &fakeDashboardEntity{costResp: &engagemententity.DashboardCostLines{Items: twoCostLines()}, fail: errors.New("down")}
	svcClock := dashboardNow()
	svc := NewDashboardService(f, nil, nil, func() time.Time { return svcClock })
	svc.(*dashboardService).costCache.now = func() time.Time { return svcClock }
	if _, err := svc.TravelCosts(context.Background(), tsaPerms(), cq); err == nil {
		t.Fatal("want an error")
	}
	f.fail = nil
	svcClock = svcClock.Add(cacheIncompleteTTL) // the failure is remembered for a minute, not longer
	if s := mustSummary(t, svc, tsaPerms(), cq); s.Kpis.Total.Value != 140 {
		t.Errorf("after recovery total = %v: the failure was kept", s.Kpis.Total.Value)
	}

	var mu sync.Mutex
	clock := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	at := func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	c := newCostSetCache(4, time.Hour, at)
	ctx := context.Background()
	var loads atomic.Int32
	load := func(set *costSet) func() (*costSet, error) {
		return func() (*costSet, error) { loads.Add(1); return set, nil }
	}
	_, _ = c.get(ctx, "partial", load(&costSet{failed: []string{"card"}}))
	_, _ = c.get(ctx, "partial", load(&costSet{failed: []string{"card"}}))
	if loads.Load() != 2 || c.has("partial") {
		t.Errorf("partial set: loads = %d kept = %v, want 2 loads and nothing kept", loads.Load(), c.has("partial"))
	}
	loads.Store(0)
	first := &costSet{asOf: at()}
	_, _ = c.get(ctx, "ok", load(first))
	advance(59 * time.Minute)
	if got, _ := c.get(ctx, "ok", load(&costSet{})); got != first || loads.Load() != 1 {
		t.Errorf("within the hour: loads = %d, want the kept set", loads.Load())
	}
	advance(2 * time.Minute)
	second := &costSet{asOf: at()}
	if got, _ := c.get(ctx, "ok", load(second)); got != first {
		t.Error("after the hour: want the kept set served while the new one loads")
	}
	waitFor(t, func() bool { got, _ := c.get(ctx, "ok", load(second)); return got == second })
}

// A set stored mid-hour expires at the next hour boundary, so every pod refreshes together.
func TestDashboardCache_ExpiryIsAlignedToTheClock(t *testing.T) {
	var mu sync.Mutex
	clock := time.Date(2026, 11, 5, 9, 30, 0, 0, time.UTC)
	at := func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	set := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	c := newCostSetCache(4, time.Hour, at)
	ctx := context.Background()
	first := &costSet{}
	_, _ = c.get(ctx, "k", func() (*costSet, error) { return first, nil })
	set(29 * time.Minute) // 09:59
	if got, _ := c.get(ctx, "k", func() (*costSet, error) { return &costSet{}, nil }); got != first {
		t.Fatal("09:59: want the set stored at 09:30")
	}
	set(2 * time.Minute) // 10:01
	second := &costSet{}
	if got, _ := c.get(ctx, "k", func() (*costSet, error) { return second, nil }); got != first {
		t.Fatal("10:01: want the old set served while the new one loads")
	}
	waitFor(t, func() bool {
		got, _ := c.get(ctx, "k", func() (*costSet, error) { return second, nil })
		return got == second
	})
}

// While a source is down, a range is read once a minute, not once per request.
func TestDashboardCache_SourceOutageIsNotReadOnEveryRequest(t *testing.T) {
	f := &fakeDashboardEntity{costResp: &engagemententity.DashboardCostLines{
		Items: twoCostLines(), Unavailable: []string{"card"},
	}}
	clock := dashboardNow()
	svc := NewDashboardService(f, nil, nil, func() time.Time { return clock })
	svc.(*dashboardService).costCache.now = func() time.Time { return clock }
	for i := 0; i < 20; i++ {
		if _, err := svc.TravelCosts(context.Background(), tsaPerms(), cq); err == nil {
			t.Fatal("want an error while a source is down")
		}
	}
	// Each page view asks for the current and the compare range: one read each, not twenty.
	if f.costCalls != 2 {
		t.Fatalf("cost lines read %d times, want 2 (one per range)", f.costCalls)
	}
	f.costResp.Unavailable = nil
	clock = clock.Add(cacheIncompleteTTL)
	if s := mustSummary(t, svc, tsaPerms(), cq); s.Kpis.Total.Value != 140 {
		t.Errorf("after the marker ran out: total = %v, want 140", s.Kpis.Total.Value)
	}
}

// A load that panics gives its slot back and leaves no call behind, so the key can be loaded again.
func TestDashboardCache_PanickingLoadReleasesTheSlotAndTheKey(t *testing.T) {
	c := newCostSetCache(4, time.Hour, nil)
	ctx := context.Background()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic must reach the caller")
			}
		}()
		_, _ = c.get(ctx, "k", func() (*costSet, error) { panic("boom") })
	}()
	if len(c.loads) != 0 || len(c.inflight) != 0 {
		t.Fatalf("slots in use = %d, calls in flight = %d, want none", len(c.loads), len(c.inflight))
	}
	if got, err := c.get(ctx, "k", func() (*costSet, error) { return &costSet{}, nil }); err != nil || got == nil {
		t.Errorf("get after the panic = %v, %v", got, err)
	}
}

// The same in a background refresh of an expired value.
func TestDashboardCache_PanickingRefreshReleasesTheSlot(t *testing.T) {
	var mu sync.Mutex
	clock := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	c := newCostSetCache(4, time.Hour, func() time.Time { mu.Lock(); defer mu.Unlock(); return clock })
	ctx := context.Background()
	good := &costSet{}
	_, _ = c.get(ctx, "k", func() (*costSet, error) { return good, nil })
	mu.Lock()
	clock = clock.Add(2 * time.Hour)
	mu.Unlock()
	if got, _ := c.get(ctx, "k", func() (*costSet, error) { panic("boom") }); got != good {
		t.Fatal("want the old set served while the refresh runs")
	}
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.inflight) == 0 })
	if len(c.loads) != 0 {
		t.Errorf("slots in use = %d, want none", len(c.loads))
	}
}

// waitFor polls cond for up to two seconds.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

func TestDashboardCache_KeepsCompleteSetWhenTheNewLoadIsNot(t *testing.T) {
	var mu sync.Mutex
	clock := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	at := func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	c := newCostSetCache(4, time.Hour, at)
	ctx := context.Background()
	good := &costSet{}
	_, _ = c.get(ctx, "k", func() (*costSet, error) { return good, nil })
	mu.Lock()
	clock = clock.Add(2 * time.Hour)
	mu.Unlock()
	var tried atomic.Int32
	for _, bad := range []func() (*costSet, error){
		func() (*costSet, error) { tried.Add(1); return nil, errors.New("down") },
		func() (*costSet, error) { tried.Add(1); return &costSet{ratesPending: true}, nil },
		func() (*costSet, error) { tried.Add(1); return &costSet{failed: []string{"card"}}, nil },
	} {
		before := tried.Load()
		if got, err := c.get(ctx, "k", bad); err != nil || got != good {
			t.Fatalf("get = %v, %v; want the complete set", got, err)
		}
		waitFor(t, func() bool { return tried.Load() > before })
		waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.inflight) == 0 })
		if got, _ := c.get(ctx, "k", func() (*costSet, error) { return good, nil }); got != good {
			t.Fatal("the complete set was replaced by an incomplete one")
		}
		waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.inflight) == 0 })
		mu.Lock()
		clock = clock.Add(2 * time.Hour)
		mu.Unlock()
	}
}

// The cache is bounded by entries and by lines.
func TestDashboardCache_MemoryBound(t *testing.T) {
	c := newCostSetCache(3, time.Hour, nil)
	ctx := context.Background()
	for _, k := range []string{"a", "b", "c", "d"} {
		_, _ = c.get(ctx, k, func() (*costSet, error) { return &costSet{}, nil })
	}
	if len(c.items) != 3 || c.items["a"] != nil {
		t.Errorf("entries = %d, want the oldest dropped at 3", len(c.items))
	}
	big := func() (*costSet, error) { return &costSet{lines: make([]costLine, costSetMaxLines/2+1)}, nil }
	_, _ = c.get(ctx, "big1", big)
	_, _ = c.get(ctx, "big2", big) // together over the line budget: big1 goes
	if c.total > costSetMaxLines || c.items["big1"] != nil || c.items["big2"] == nil {
		t.Errorf("total lines = %d, big1 kept = %v", c.total, c.items["big1"] != nil)
	}
	_, _ = c.get(ctx, "huge", func() (*costSet, error) { return &costSet{lines: make([]costLine, costSetMaxLines+1)}, nil })
	if c.items["huge"] != nil {
		t.Error("a set over the whole budget must be served, not kept")
	}
}

// Role sections are shared per query; "mine" sections stay live.
func TestDashboardCache_SharedSectionsCachedMineStaysLive(t *testing.T) {
	f := &fakeDashboardEntity{}
	svc := NewDashboardService(f, nil, nil, dashboardNow)
	travel := append([]int{1, 32}, dashboardEmployeeTravel...)
	a := dashboardPerms("a@wso2.com", dashboardEmployeeAlloc, dashboardEmployeeAlloc, travel, travel)
	b := dashboardPerms("b@wso2.com", dashboardEmployeeAlloc, dashboardEmployeeAlloc, append([]int{1}, dashboardEmployeeTravel...), append([]int{1}, dashboardEmployeeTravel...))
	ga, err := svc.Dashboard(context.Background(), a, []string{"travelTeam"})
	if err != nil {
		t.Fatal(err)
	}
	gb, err := svc.Dashboard(context.Background(), b, []string{"travelTeam"})
	if err != nil {
		t.Fatal(err)
	}
	if n := callCount(f, "travelTeam"); n != 1 {
		t.Errorf("travelTeam entity reads = %d, want 1 shared", n)
	}
	// Same cached data, different widgets: only a (Travel 32) gets the PO age buckets.
	if len(ga.TravelTeam.PoQueue.ByAge) != 4 || gb.TravelTeam.PoQueue.ByAge != nil {
		t.Errorf("byAge a=%v b=%v: privileges must be applied after the cache", ga.TravelTeam.PoQueue.ByAge, gb.TravelTeam.PoQueue.ByAge)
	}

	// Waiting on You and Account Manager are personal: read every time.
	poOwn := append(dashboardRange(1, 17), 25, 26, 27, 28, 30, 32, 41, 42, 45, 46)
	q := dashboardPerms("q@wso2.com", dashboardRange(1, 33), []int{1}, dashboardRange(1, 49), poOwn, "app-travel-admin-super-stg")
	f.queuesResp = &engagemententity.DashboardQueues{NewTravelRequests: 4}
	first, _ := svc.Dashboard(context.Background(), q, nil)
	f.mu.Lock()
	f.queuesResp = &engagemententity.DashboardQueues{NewTravelRequests: 9}
	f.mu.Unlock()
	second, _ := svc.Dashboard(context.Background(), q, nil)
	if first.WaitingOnYou[0].Count != 4 || second.WaitingOnYou[0].Count != 9 {
		t.Errorf("queue counts %d then %d: Waiting on You must stay live", first.WaitingOnYou[0].Count, second.WaitingOnYou[0].Count)
	}
	svc2 := NewDashboardService(f, nil, nil, dashboardNow)
	am := dashboardPerms("am@wso2.com", dashboardRange(1, 33), dashboardRange(1, 33), dashboardEmployeeTravel, dashboardEmployeeTravel)
	for i := 0; i < 2; i++ {
		_, _ = svc2.Dashboard(context.Background(), am, []string{"accountManager"})
	}
	if n := callCount(f, "accountManager"); n != 2 {
		t.Errorf("accountManager reads = %d, want 2: every request live", n)
	}
}

// An agent is cached per agency: another agency never sees it.
func TestDashboardCache_AgentKeyedByAgency(t *testing.T) {
	f := &fakeDashboardEntity{}
	svc := NewDashboardService(f, nil, nil, dashboardNow)
	agent := func(id int, name string) domain.Perms {
		p := dashboardPerms(name+"@agency.com", nil, nil, []int{18}, []int{18})
		p.Agency = &domain.TravelAgency{ID: id, Name: name}
		return p
	}
	a1, err := svc.Dashboard(context.Background(), agent(1, "Classic"), nil)
	if err != nil {
		t.Fatal(err)
	}
	a2, err := svc.Dashboard(context.Background(), agent(2, "Other"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.agencyID != 2 {
		t.Errorf("second agency's read used agency %d, want 2: it was served agency 1's cache", f.agencyID)
	}
	if a1.Agent.Agency != "Classic" || a2.Agent.Agency != "Other" {
		t.Errorf("agencies = %q, %q", a1.Agent.Agency, a2.Agent.Agency)
	}
	if _, err := svc.Dashboard(context.Background(), agent(1, "Classic"), nil); err != nil || f.agencyID != 2 {
		t.Errorf("agency 1 again should be a cache hit (last read agency %d, err %v)", f.agencyID, err)
	}
}

func TestDashboardCache_InvalidateOnWrite(t *testing.T) {
	svc, f := costService(twoCostLines(), nil)
	mustSummary(t, svc, tsaPerms(), cq)
	reads := f.costCalls
	mustSummary(t, svc, tsaPerms(), cq)
	if f.costCalls != reads {
		t.Fatal("expected a cache hit before the write")
	}
	svc.(CacheInvalidator).InvalidateCache()
	mustSummary(t, svc, tsaPerms(), cq)
	if f.costCalls == reads {
		t.Error("InvalidateCache did not drop the cost sets")
	}

	// A load that began before the clear is returned but not kept.
	c := newLoadCache[string](4, time.Hour, 2, nil)
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		_, _ = c.get(context.Background(), "k", func() (string, error) { close(started); <-release; return "old", nil })
		close(done)
	}()
	<-started
	c.clear()
	close(release)
	<-done
	if len(c.items) != 0 {
		t.Error("a load that started before the clear was kept")
	}
}

// A panic while warming the default view is logged and the warm-up goes on.
func TestWarmTravelCosts_PanicDoesNotEscape(t *testing.T) {
	svc := NewDashboardService(nil, nil, nil, dashboardNow).(*dashboardService)
	if wait := svc.warmOnce(context.Background()); wait != time.Minute {
		t.Errorf("wait = %v, want a minute after a panic", wait)
	}
}
