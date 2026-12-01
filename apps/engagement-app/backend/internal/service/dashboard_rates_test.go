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
	"testing"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
)

func TestDashboardRateDate(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		month string
		today time.Time
		want  string
	}{
		{"2026-10", at("2026-11-05 09:00"), "2026-10-31"},
		{"2026-09", at("2026-11-05 09:00"), "2026-09-30"},
		{"2028-02", at("2028-05-01 00:00"), "2028-02-29"}, // leap year
		{"2027-02", at("2027-05-01 00:00"), "2027-02-28"},
		{"2026-11", at("2026-11-05 09:00"), "2026-11-05"}, // current month: today
		{"2026-10", at("2026-11-30 23:59"), "2026-10-31"}, // last day of the current month, 23:59 UTC
		{"2026-11", at("2026-11-30 23:59"), "2026-11-30"},
		{"2026-12", at("2026-12-01 00:00"), "2026-12-01"},
	}
	for _, c := range cases {
		if got := dashboardRateDate(c.month, c.today); got != c.want {
			t.Errorf("dashboardRateDate(%s, %s) = %s, want %s", c.month, c.today.Format(time.RFC3339), got, c.want)
		}
	}
}

func TestDashboardRates_CachesAcrossResolves(t *testing.T) {
	f := &fakeRates{rates: map[string]float64{"LKR": 300, "EUR": 0.9}}
	r := newDashboardRates(f, dashboardNow)
	pairs := []ratePair{{"LKR", "2026-10-31"}, {"EUR", "2026-10-31"}, {"LKR", "2026-10-31"}, {"USD", "2026-10-31"}, {"", "2026-10-31"}}
	got, _ := r.resolve(context.Background(), pairs)
	if len(got) != 2 || got[ratePair{"LKR", "2026-10-31"}] != 300 || f.count() != 2 {
		t.Fatalf("first resolve = %v after %d calls", got, f.count())
	}
	got, _ = r.resolve(context.Background(), pairs)
	if len(got) != 2 || f.count() != 2 {
		t.Errorf("second resolve = %v after %d calls, want no new call", got, f.count())
	}
}

func TestDashboardRates_FailureIsRemembered(t *testing.T) {
	f := &fakeRates{err: errors.New("down")}
	r := newDashboardRates(f, dashboardNow)
	p := []ratePair{{"LKR", "2026-10-31"}}
	if got, _ := r.resolve(context.Background(), p); len(got) != 0 {
		t.Fatalf("resolve = %v", got)
	}
	_, _ = r.resolve(context.Background(), p)
	if f.count() != 1 {
		t.Errorf("calls = %d, want 1 (the failure is remembered for 2 minutes)", f.count())
	}
}

func TestDashboardRates_BadRatesAreUnresolved(t *testing.T) {
	f := &fakeRates{rates: map[string]float64{"LKR": 0, "EUR": -2, "GBP": 0}}
	r := newDashboardRates(f, dashboardNow)
	got, _ := r.resolve(context.Background(), []ratePair{{"LKR", "2026-10-31"}, {"EUR", "2026-10-31"}, {"JPY", "2026-10-31"}})
	if len(got) != 0 {
		t.Errorf("resolve = %v, want none", got)
	}
}

func TestDashboardRates_BudgetLeavesSlowPairsUnresolved(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	f := &fakeRates{rates: map[string]float64{"LKR": 300}, gate: gate}
	r := newDashboardRates(f, dashboardNow)
	r.budget = 50 * time.Millisecond
	start := time.Now()
	got, _ := r.resolve(context.Background(), []ratePair{{"LKR", "2026-10-31"}})
	if len(got) != 0 || time.Since(start) > 2*time.Second {
		t.Errorf("resolve = %v after %v, want empty and quick", got, time.Since(start))
	}
}

func TestDashboardRates_SlowLookupFillsCachePastBudget(t *testing.T) {
	gate := make(chan struct{})
	f := &fakeRates{rates: map[string]float64{"LKR": 300}, gate: gate}
	r := newDashboardRates(f, dashboardNow)
	r.budget = 20 * time.Millisecond
	p := []ratePair{{"LKR", "2026-10-31"}}
	got, pending := r.resolve(context.Background(), p)
	if len(got) != 0 || !pending {
		t.Fatalf("resolve = %v pending=%v, want none and pending", got, pending)
	}
	if !r.isPending(p[0]) {
		t.Error("a pair still being looked up is pending")
	}
	close(gate)
	waitFor(t, func() bool { return !r.isPending(p[0]) })
	got, pending = r.resolve(context.Background(), p)
	if got[p[0]] != 300 || pending || f.count() != 1 {
		t.Errorf("resolve = %v pending=%v after %d calls, want 300 from cache, one call", got, pending, f.count())
	}
}

func TestDashboardRates_SettledAnswersAreNotPending(t *testing.T) {
	f := &fakeRates{err: errors.New("down")}
	r := newDashboardRates(f, dashboardNow)
	// A failed lookup stays unsettled.
	for i := 0; i < 2; i++ {
		if _, unsettled := r.resolve(context.Background(), []ratePair{{"LKR", "2026-10-31"}}); !unsettled {
			t.Errorf("call %d: a failed lookup must stay unsettled", i)
		}
	}
	if f.count() != 1 {
		t.Errorf("rate service called %d times, want 1 (a failure is not asked again at once)", f.count())
	}
	f2 := &fakeRates{rates: map[string]float64{"LKR": 0}}
	r2 := newDashboardRates(f2, dashboardNow)
	if _, pending := r2.resolve(context.Background(), []ratePair{{"LKR", "2026-10-31"}}); pending {
		t.Error("an answer with no USD rate is not pending")
	}
}

func TestDashboardRates_JoinsLookupInProgress(t *testing.T) {
	f := &fakeRates{rates: map[string]float64{"LKR": 300}, delay: 100 * time.Millisecond}
	r := newDashboardRates(f, dashboardNow)
	r.budget = 10 * time.Millisecond
	p := []ratePair{{"LKR", "2026-10-31"}}
	r.resolve(context.Background(), p)
	r.budget = time.Second
	got, pending := r.resolve(context.Background(), p)
	if got[p[0]] != 300 || pending || f.count() != 1 {
		t.Errorf("resolve = %v pending=%v after %d calls, want the one lookup shared", got, pending, f.count())
	}
}

func TestDashboardRates_NilConverter(t *testing.T) {
	r := newDashboardRates(nil, dashboardNow)
	if got, _ := r.resolve(context.Background(), []ratePair{{"LKR", "2026-10-31"}}); len(got) != 0 {
		t.Errorf("resolve = %v", got)
	}
}

func TestDashboardRates_ConcurrentRequestsShareACall(t *testing.T) {
	f := &fakeRates{rates: map[string]float64{"LKR": 300}, delay: 50 * time.Millisecond}
	r := newDashboardRates(f, dashboardNow)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got, _ := r.resolve(context.Background(), []ratePair{{"LKR", "2026-10-31"}}); got[ratePair{"LKR", "2026-10-31"}] != 300 {
				t.Errorf("resolve = %v", got)
			}
		}()
	}
	wg.Wait()
	if f.count() != 1 {
		t.Errorf("calls = %d, want 1", f.count())
	}
}

func TestRateSetUSD(t *testing.T) {
	today := dashboardNow()
	rs := rateSet{{"LKR", "2026-10-31"}: 300, {"LKR", "2026-11-05"}: 310}
	u, ok := rs.usd("usd", 12.5, "", 0, "2026-10", today)
	if !ok || u.USD != 12.5 || u.Rate != 1 || u.Source != rateSourceRecorded || u.RateDate != "" {
		t.Errorf("usd original = %+v %v", u, ok)
	}
	u, ok = rs.usd("LKR", 15000, "USD", 48.2, "2026-10", today)
	if !ok || u.USD != 48.2 || u.Source != rateSourceCard {
		t.Errorf("card billed in USD = %+v %v", u, ok)
	}
	u, ok = rs.usd("LKR", 90000, "", 0, "2026-10", today)
	if !ok || u.USD != 300 || u.Rate != 300 || u.RateDate != "2026-10-31" || u.Source != rateSourceMonthEnd {
		t.Errorf("month end = %+v %v", u, ok)
	}
	u, ok = rs.usd("LKR", 3100, "", 0, "2026-11", today)
	if !ok || u.USD != 10 || u.RateDate != "2026-11-05" || u.Source != rateSourceToday {
		t.Errorf("current month = %+v %v", u, ok)
	}
	if _, ok = rs.usd("EUR", 1, "", 0, "2026-10", today); ok {
		t.Error("a currency without a rate converted")
	}
	if _, ok = rs.usd(" ", 1, "", 0, "2026-10", today); ok {
		t.Error("a blank currency converted")
	}
}

func TestDashboardRates_AnswerWithNoUsableRateIsRefusedNotKept(t *testing.T) {
	f := &fakeRates{rates: map[string]float64{"LKR": 0}}
	r := newDashboardRates(f, dashboardNow)
	p := ratePair{"LKR", "2026-10-31"}
	if got, _ := r.resolve(context.Background(), []ratePair{p}); len(got) != 0 {
		t.Fatalf("resolve = %v, want none", got)
	}
	_, _ = r.resolve(context.Background(), []ratePair{p})
	if f.count() != 1 {
		t.Errorf("calls = %d, want 1", f.count())
	}
	if _, short := r.failed.Get(r.key(p)); short {
		t.Error("a settled answer must not sit in the 2 minute failure cache")
	}
	if _, kept := r.past.Get(r.key(p)); kept {
		t.Error("no rate must not sit in the long-lived rate cache")
	}
	if _, no := r.refused.Get(r.key(p)); !no {
		t.Error("no rate must be remembered in the refused cache, so it is asked again later")
	}
}

func TestDashboardRates_FetchLooksAgainBeforeCallingOut(t *testing.T) {
	f := &fakeRates{rates: map[string]float64{"LKR": 300}}
	r := newDashboardRates(f, dashboardNow)
	p := ratePair{"LKR", "2026-10-31"}
	// A request that finished between resolve's check and fetch's lock leaves the pair cached.
	r.past.Set(r.key(p), 310)
	if v, ok := r.fetch(context.Background(), p); !ok || v != 310 || f.count() != 0 {
		t.Errorf("fetch = %v, %v after %d calls, want the cached 310 and no call", v, ok, f.count())
	}
}

var jpyRefusal = &apierror.UpstreamError{
	Service: "currency-convert-service", StatusCode: 500, Msg: "Internal Server Error"}

// refuseRounds asks for p n times, as the retries after the failure memory do; it returns each unsettled flag.
func refuseRounds(r *dashboardRates, p ratePair, n int, each func()) []bool {
	var out []bool
	for i := 0; i < n; i++ {
		_, unsettled := r.resolve(context.Background(), []ratePair{p})
		out = append(out, unsettled)
		r.failed.Delete(r.key(p))
		if each != nil {
			each()
		}
	}
	return out
}

// A currency with no known rate that the service refuses, while it answers a known-good one, settles after 3.
func TestDashboardRates_UnsupportedCurrencySettlesAfterThreeConfirmedRefusals(t *testing.T) {
	f := &fakeRates{rates: map[string]float64{"EUR": 0.9}, errFor: map[string]error{"JPY": jpyRefusal}}
	r := newDashboardRates(f, dashboardNow)
	jpy := ratePair{"JPY", "2026-10-31"}
	got := refuseRounds(r, jpy, dashboardRateRefusedAfter, nil)
	if want := []bool{true, true, false}; !equalBools(got, want) {
		t.Fatalf("unsettled per refusal = %v, want %v", got, want)
	}
	if r.isPending(jpy) {
		t.Error("JPY must be settled with no rate")
	}
}

func equalBools(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A currency that has had rates, answering 500 now and then, is not taken as having none: 3 refusals are not enough,
// and 10 need to span 10 minutes.
func TestDashboardRates_KnownCurrencyNeedsManyRefusalsOverTime(t *testing.T) {
	f := &fakeRates{rates: map[string]float64{"EUR": 0.9, "GBP": 0.8}}
	clock := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	r := newDashboardRates(f, func() time.Time { return clock })
	ctx := context.Background()
	if got, _ := r.resolve(ctx, []ratePair{{"EUR", "2026-09-30"}}); got[ratePair{"EUR", "2026-09-30"}] != 0.9 {
		t.Fatal("EUR must resolve once, so it is a known currency")
	}
	f.mu.Lock()
	f.errFor = map[string]error{"EUR": jpyRefusal}
	f.mu.Unlock()
	eur := ratePair{"EUR", "2026-10-31"}
	// Ten refusals in 15 seconds: enough in number, not in time.
	tick := func() { clock = clock.Add(time.Second) }
	for i, unsettled := range refuseRounds(r, eur, dashboardRateRefusedAfterKnown, tick) {
		if !unsettled {
			t.Fatalf("refusal %d: settled a known currency too early", i+1)
		}
	}
	// More, once the span has passed.
	clock = clock.Add(dashboardRateRefusedSpan)
	if got := refuseRounds(r, eur, 1, nil); got[0] {
		t.Error("after 10 refusals over 10 minutes the pair must settle")
	}
}

// After a restart with the rate table warm, the only pair missing is one the service always refuses.
func TestDashboardRates_RefusedPairSettlesAfterAWarmStoreLoad(t *testing.T) {
	f := &fakeRates{rates: map[string]float64{"LKR": 300}, errFor: map[string]error{"JPY": jpyRefusal}}
	r := newDashboardRates(f, dashboardNow)
	r.store = &fakeRateStore{kept: []engagemententity.DashboardFxRate{lkrStored}}
	jpy := ratePair{"JPY", "2026-10-31"}
	if got := refuseRounds(r, jpy, dashboardRateRefusedAfter, nil); got[2] {
		t.Fatalf("unsettled per refusal = %v, want settled by the third", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	probed := false
	for _, c := range f.calls {
		probed = probed || c == "LKR|2026-10-31"
	}
	if !probed {
		t.Errorf("calls = %v, want a probe of a stored currency for the same rate date", f.calls)
	}
}

// A refusal with a failed probe is an outage: it counts for nothing and never settles.
func TestDashboardRates_RefusalWithFailedProbeNeverSettles(t *testing.T) {
	f := &fakeRates{errFor: map[string]error{"JPY": jpyRefusal, "EUR": errors.New("dial tcp: timeout")}}
	r := newDashboardRates(f, dashboardNow)
	jpy := ratePair{"JPY", "2026-10-31"}
	forget := func() { r.probes = map[string]probeAnswer{} }
	for i, unsettled := range refuseRounds(r, jpy, dashboardRateRefusedAfter+3, forget) {
		if !unsettled {
			t.Fatalf("refusal %d: settled although the probe failed", i+1)
		}
	}
	if r.refusals[r.key(jpy)] != 0 {
		t.Error("an unconfirmed refusal must not be counted")
	}
}

// When the service is down for everything, nothing is settled however often it fails.
func TestDashboardRates_OutageIsNeverSettled(t *testing.T) {
	for _, down := range []error{
		&apierror.UpstreamError{Service: "currency-convert-service", StatusCode: 500, Msg: "Internal Server Error"},
		&apierror.UpstreamError{Service: "currency-convert-service", StatusCode: 503, Msg: "unavailable"},
		errors.New("dial tcp: timeout"),
	} {
		r := newDashboardRates(&fakeRates{err: down}, dashboardNow)
		p := []ratePair{{"JPY", "2026-10-31"}, {"LKR", "2026-10-31"}}
		for i := 0; i < dashboardRateRefusedAfter+2; i++ {
			if _, unsettled := r.resolve(context.Background(), p); !unsettled {
				t.Fatalf("%v, try %d: settled during an outage", down, i+1)
			}
			r.failed.Flush()
		}
	}
}

type fakeRateStore struct {
	mu    sync.Mutex
	kept  []engagemententity.DashboardFxRate
	saved []engagemententity.DashboardFxRate
	err   error
	reads int
}

func (f *fakeRateStore) DashboardFxRates(context.Context) ([]engagemententity.DashboardFxRate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.kept, f.err
}

func (f *fakeRateStore) SaveDashboardFxRates(_ context.Context, rates []engagemententity.DashboardFxRate) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.saved = append(f.saved, rates...)
	return nil
}

// A kept rate of a past month is used as it is.
func TestDashboardRates_KeptRatesAreUsedWithoutAskingNetSuite(t *testing.T) {
	ns := &fakeRates{rates: map[string]float64{"LKR": 999, "EUR": 0.9}}
	st := &fakeRateStore{kept: []engagemententity.DashboardFxRate{
		{Currency: "LKR", RateDate: "2026-10-31", Rate: 300},
		{Currency: "XXX", RateDate: "2026-10-31", Rate: 0},   // not a usable rate: ignored
		{Currency: "LKR", RateDate: "2026-11-05", Rate: 111}, // not final (this month): ignored
	}}
	r := newDashboardRates(ns, dashboardNow)
	r.store = st
	lkr, xxx := ratePair{"LKR", "2026-10-31"}, ratePair{"XXX", "2026-10-31"}
	eur, today := ratePair{"EUR", "2026-09-30"}, ratePair{"LKR", "2026-11-05"}
	got, unsettled := r.resolve(context.Background(), []ratePair{lkr})
	if unsettled || got[lkr] != 300 || len(got) != 1 || ns.count() != 0 {
		t.Fatalf("kept rates: %v unsettled=%v after %d calls, want LKR 300 only and no calls", got, unsettled, ns.count())
	}
	if r.isPending(xxx) != true {
		t.Error("a stored 0 must be ignored, so XXX is asked again")
	}
	// A rate not kept yet is asked once and then kept; this month's is asked but never kept.
	got, unsettled = r.resolve(context.Background(), []ratePair{eur, today})
	if unsettled || got[eur] != 0.9 || got[today] != 999 {
		t.Fatalf("new rates: %v unsettled=%v", got, unsettled)
	}
	waitFor(t, func() bool { st.mu.Lock(); defer st.mu.Unlock(); return len(st.saved) > 0 })
	st.mu.Lock()
	defer st.mu.Unlock()
	wantSaved := engagemententity.DashboardFxRate{Currency: "EUR", RateDate: "2026-09-30", Rate: 0.9}
	if len(st.saved) != 1 || st.saved[0] != wantSaved {
		t.Errorf("saved = %+v, want only the past month-end EUR rate", st.saved)
	}
	if st.reads != 1 {
		t.Errorf("store read %d times, want 1", st.reads)
	}
}

// Without the table (or with an older entity) the rates come from NetSuite as before.
func TestDashboardRates_StoreDownFallsBackToNetSuite(t *testing.T) {
	ns := &fakeRates{rates: map[string]float64{"LKR": 300}}
	r := newDashboardRates(ns, dashboardNow)
	r.store = &fakeRateStore{err: errors.New("table missing")}
	p := ratePair{"LKR", "2026-10-31"}
	got, unsettled := r.resolve(context.Background(), []ratePair{p})
	if unsettled || got[p] != 300 || ns.count() != 1 {
		t.Fatalf("resolve = %v unsettled=%v calls=%d, want 300 from NetSuite", got, unsettled, ns.count())
	}
}

// A month-end only a day or two old may still be corrected, so it is not kept for good.
func TestDashboardRates_FreshMonthEndIsNotFinal(t *testing.T) {
	now := func() time.Time { return time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC) }
	r := newDashboardRates(nil, now)
	if r.final(ratePair{"LKR", "2026-11-30"}) {
		t.Error("30 Nov must not be final on 1 Dec")
	}
	if !r.final(ratePair{"LKR", "2026-10-31"}) {
		t.Error("31 Oct must be final on 1 Dec")
	}
}

var lkrStored = engagemententity.DashboardFxRate{Currency: "LKR", RateDate: "2026-10-31", Rate: 300}

// A slow rate store holds nobody past their budget; the lookups go to NetSuite meanwhile.
func TestDashboardRates_SlowStoreDoesNotExceedTheBudget(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	r := newDashboardRates(&fakeRates{rates: map[string]float64{"LKR": 300}}, dashboardNow)
	r.store = &blockingRateStore{release: release}
	r.budget = 50 * time.Millisecond
	p := ratePair{"LKR", "2026-10-31"}
	start := time.Now()
	got, unsettled := r.resolve(context.Background(), []ratePair{p})
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("resolve took %v with the store blocked, want about the budget", d)
	}
	if unsettled && got[p] == 0 {
		waitFor(t, func() bool { return !r.isPending(p) })
	}
	if v, _ := r.answer(p); v != 300 {
		t.Errorf("rate = %v, want 300 from NetSuite", v)
	}
	r.storeMu.Lock()
	running := r.storeDone != nil
	r.storeMu.Unlock()
	if !running {
		t.Error("the store read must still be running in the background")
	}
}

type blockingRateStore struct{ release chan struct{} }

func (b *blockingRateStore) DashboardFxRates(context.Context) ([]engagemententity.DashboardFxRate, error) {
	<-b.release
	return nil, nil
}

func (b *blockingRateStore) SaveDashboardFxRates(context.Context, []engagemententity.DashboardFxRate) error {
	return nil
}
