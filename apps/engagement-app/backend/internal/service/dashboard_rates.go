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
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/apierror"
	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/clients/engagemententity"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/wso2-open-operations/finance-tools/apps/engagement-app/backend/internal/cache"
)

// How long a resolved rate is remembered, and how long a failed lookup is
// remembered so a broken rate service is not called on every page load.
const (
	// A month-end rate of a past month does not change, so it is kept for as
	// long as the pod lives (and in the rate store, see dashboardRateStore):
	// asking again only costs time and risks a failure.
	dashboardRatePastTTL = 365 * 24 * time.Hour
	// A rate date this recent may still be entered or corrected in NetSuite,
	// so its rate is treated like the current month's: kept for an hour, not stored.
	dashboardRateSettleDays = 3
	// How long to wait before asking the rate store again after it could not be read.
	dashboardRateStoreRetry  = time.Minute
	dashboardRateStoreBudget = 10 * time.Second
	dashboardRateCurrentTTL  = time.Hour
	dashboardRateFailedTTL   = 30 * time.Second
	// The rate service answers some currencies with an error every time (it
	// has no rate for them). After this many such answers in a row, while it
	// is answering other currencies, the pair is taken as having no rate and
	// is not waited for; it is asked again after dashboardRateRefusedTTL.
	dashboardRateRefusedAfter = 3
	dashboardRateRefusedTTL   = 6 * time.Hour
	dashboardRateBudget       = 8 * time.Second
	dashboardRateParallel     = 8
	// A lookup runs past the request budget: at most this long for the call,
	// and at most this long waiting for a free slot.
	dashboardRateLookupTimeout = 30 * time.Second
	dashboardRateQueueTimeout  = 3 * time.Minute
)

// Where a USD amount came from.
const (
	rateSourceRecorded = "recorded"  // the original currency is USD
	rateSourceCard     = "card"      // the card was billed in USD, its own amount is used
	rateSourceMonthEnd = "month-end" // NetSuite's rate on the last day of the line's month
	rateSourceToday    = "today"     // NetSuite's rate today, for a line of the current month
)

// ratePair is one rate lookup: units of Currency for 1 USD on Date.
type ratePair struct{ Currency, Date string }

// rateSet holds the USD rates resolved for one request. A pair that could not
// be resolved is absent.
type rateSet map[ratePair]float64

// dashboardRateDate is the date whose NetSuite rate converts a line of month
// (YYYY-MM): the last day of the month when it is before today's month, else
// today (UTC).
func dashboardRateDate(month string, today time.Time) string {
	today = today.UTC()
	cur := today.Format("2006-01")
	t, err := time.Parse("2006-01", month)
	if err != nil || month >= cur {
		return today.Format(dashboardDateLayout)
	}
	return t.AddDate(0, 1, -1).Format(dashboardDateLayout)
}

// dashboardRateStore keeps the settled rates of past months outside the pod
// (the Engagement Entity, travelapp.dashboard_fx_rate). With it a rate is asked
// of NetSuite once, ever: a restarted pod reads the kept rates in one call
// instead of looking hundreds up again over several minutes, and every pod
// converts with exactly the same numbers. Without it (nil, an older entity, or
// the table not created yet) the rates live in the pod's memory only.
type dashboardRateStore interface {
	DashboardFxRates(ctx context.Context) ([]engagemententity.DashboardFxRate, error)
	SaveDashboardFxRates(ctx context.Context, rates []engagemententity.DashboardFxRate) error
}

// dashboardRates resolves and caches NetSuite's USD rate per (currency, rate
// date). One instance lives for the process; it is safe for concurrent use.
type dashboardRates struct {
	conv     FinanceCurrencyConverter
	now      func() time.Time
	budget   time.Duration
	past     *cache.Cache[string, float64]
	current  *cache.Cache[string, float64]
	failed   *cache.Cache[string, struct{}]
	refused  *cache.Cache[string, struct{}] // pairs the service keeps refusing: settled, no rate
	mu       sync.Mutex
	refusals map[string]int       // refusals in a row per pair
	firstBad map[string]time.Time // when each pair was first refused
	lastGood time.Time            // when the service last gave any rate

	store       dashboardRateStore
	storeMu     sync.Mutex
	storeLoaded bool      // the kept rates were read into past
	storeTried  time.Time // when the store was last asked and failed
	inflight    map[string]chan struct{}
	queued      map[string]chan struct{} // background lookups, closed when each ends
	sem         chan struct{}            // bounds lookups running at once
}

// newDashboardRates returns the rate cache over conv, which may be nil (then
// nothing resolves).
func newDashboardRates(conv FinanceCurrencyConverter, now func() time.Time) *dashboardRates {
	if now == nil {
		now = time.Now
	}
	return &dashboardRates{
		conv: conv, now: now, budget: dashboardRateBudget,
		past:     cache.New[string, float64](dashboardRatePastTTL),
		current:  cache.New[string, float64](dashboardRateCurrentTTL),
		failed:   cache.New[string, struct{}](dashboardRateFailedTTL),
		refused:  cache.New[string, struct{}](dashboardRateRefusedTTL),
		refusals: map[string]int{}, firstBad: map[string]time.Time{},
		inflight: map[string]chan struct{}{},
		queued:   map[string]chan struct{}{},
		sem:      make(chan struct{}, dashboardRateParallel),
	}
}

func (r *dashboardRates) key(p ratePair) string { return p.Currency + "|" + p.Date }

// answer is the settled answer for p, if there is one: its rate, or 0 when
// the service has no rate for it (it said so, or keeps refusing the pair).
func (r *dashboardRates) answer(p ratePair) (float64, bool) {
	if v, ok := r.cacheFor(p).Get(r.key(p)); ok {
		return v, true
	}
	if _, no := r.refused.Get(r.key(p)); no {
		return 0, true
	}
	return 0, false
}

// rateRefusal reports whether err is the rate service itself rejecting the
// lookup (as it does for a currency it has no rate for), as opposed to an
// outage: no response, a gateway or sign-in failure, or throttling.
func rateRefusal(err error) bool {
	var up *apierror.UpstreamError
	if !errors.As(err, &up) {
		return false
	}
	switch up.StatusCode {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusInternalServerError:
		return true
	}
	return false
}

// cacheFor is the cache for p: the short one for the current month.
func (r *dashboardRates) cacheFor(p ratePair) *cache.Cache[string, float64] {
	if r.final(p) {
		return r.past
	}
	return r.current
}

// final is whether the rate of p can no longer change: its date is in a past
// month and at least dashboardRateSettleDays old. Only such rates are kept for
// good and stored.
func (r *dashboardRates) final(p ratePair) bool {
	now := r.now().UTC()
	if len(p.Date) < 10 || p.Date[:7] >= now.Format("2006-01") {
		return false
	}
	return p.Date <= now.AddDate(0, 0, -dashboardRateSettleDays).Format(dashboardDateLayout)
}

// loadStored reads the kept rates into the past cache, once. A failed read is
// tried again after dashboardRateStoreRetry; until it succeeds the rates come
// from NetSuite as before.
func (r *dashboardRates) loadStored(ctx context.Context) {
	if r.store == nil {
		return
	}
	r.storeMu.Lock()
	defer r.storeMu.Unlock()
	if r.storeLoaded || (!r.storeTried.IsZero() && time.Since(r.storeTried) < dashboardRateStoreRetry) {
		return
	}
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dashboardRateStoreBudget)
	defer cancel()
	kept, err := r.store.DashboardFxRates(lctx)
	if err != nil {
		r.storeTried = time.Now()
		slog.WarnContext(ctx, "dashboard rates: the kept rates could not be read, asking NetSuite instead", "err", err)
		return
	}
	n := 0
	for _, k := range kept {
		p := ratePair{strings.ToUpper(strings.TrimSpace(k.Currency)), k.RateDate}
		if p.Currency == "" || !r.final(p) || k.Rate < 0 || math.IsNaN(k.Rate) || math.IsInf(k.Rate, 0) {
			continue
		}
		if _, ok := r.past.Get(r.key(p)); !ok {
			r.past.Set(r.key(p), k.Rate)
			n++
		}
	}
	r.storeLoaded = true
	slog.InfoContext(ctx, "dashboard rates: kept rates loaded", "rates", n)
}

// keep stores one settled rate of a past month (v is 0 when NetSuite has none).
// A failure only means the rate is asked of NetSuite again after a restart.
func (r *dashboardRates) keep(ctx context.Context, p ratePair, v float64) {
	if r.store == nil || !r.final(p) {
		return
	}
	// While the store cannot be read (the table is not there yet), it cannot be written either.
	r.storeMu.Lock()
	ready := r.storeLoaded
	r.storeMu.Unlock()
	if !ready {
		return
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dashboardRateStoreBudget)
	defer cancel()
	if err := r.store.SaveDashboardFxRates(sctx, []engagemententity.DashboardFxRate{{Currency: p.Currency, RateDate: p.Date, Rate: v}}); err != nil {
		slog.WarnContext(ctx, "dashboard rates: a rate could not be kept", "currency", p.Currency, "date", p.Date, "err", err)
	}
}

// resolve returns the USD rate of every pair it can, and whether any pair is
// unsettled: it has no answer from the rate service yet, because its lookup is
// still running or because it failed and will be tried again. Missing pairs
// are fetched in the background, at most dashboardRateParallel at a time
// across the process. resolve waits for them only for the budget; a lookup
// that finishes later still fills the cache, so the next call has it. A pair
// the service answered with no usable rate is settled: absent, and not asked
// again. Blank and USD currencies are skipped. Without a converter the result
// is empty and settled.
//
// A caller must not publish a total while any pair is unsettled: the amounts
// that need those rates are missing from it, and it would change once they
// arrive.
func (r *dashboardRates) resolve(ctx context.Context, pairs []ratePair) (rateSet, bool) {
	return r.resolveWithin(ctx, pairs, r.budget)
}

// resolveWithin is resolve with its own wait budget.
func (r *dashboardRates) resolveWithin(ctx context.Context, pairs []ratePair, budget time.Duration) (rateSet, bool) {
	out := rateSet{}
	if r == nil || r.conv == nil {
		return out, false
	}
	r.loadStored(ctx)
	var todo []ratePair
	unsettled := false
	seen := map[ratePair]bool{}
	for _, p := range pairs {
		if p.Currency == "" || p.Currency == "USD" || seen[p] {
			continue
		}
		seen[p] = true
		if v, ok := r.answer(p); ok {
			if v > 0 {
				out[p] = v
			}
			continue
		}
		if _, bad := r.failed.Get(r.key(p)); bad {
			// Failed a moment ago: not asked again until the failure is
			// forgotten, but still without an answer.
			unsettled = true
			continue
		}
		todo = append(todo, p)
	}
	if len(todo) == 0 {
		return out, unsettled
	}

	start := time.Now()
	waits := make([]chan struct{}, len(todo))
	for i, p := range todo {
		waits[i] = r.start(ctx, p)
	}
	bctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
wait:
	for _, ch := range waits {
		select {
		case <-ch:
		case <-bctx.Done():
			break wait
		}
	}

	missing := 0
	for _, p := range todo {
		if v, ok := r.answer(p); ok {
			if v > 0 {
				out[p] = v
			}
		} else {
			missing++
		}
	}
	if missing > 0 {
		unsettled = true
	}
	slog.InfoContext(ctx, "dashboard rates resolved", "requested", len(todo), "resolved", len(out), "unsettled", missing, "duration", time.Since(start).String())
	return out, unsettled
}

// settle waits until every pair has an answer from the rate service, trying
// failed lookups again, for at most within. It reports whether all settled.
func (r *dashboardRates) settle(ctx context.Context, pairs []ratePair, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return false
		}
		if _, unsettled := r.resolveWithin(ctx, pairs, left); !unsettled {
			return true
		}
		// What is left failed (or the budget ended): wait for the failures to
		// be forgotten, then ask again.
		select {
		case <-time.After(min(dashboardRateFailedTTL+time.Second, max(time.Until(deadline), time.Millisecond))):
		case <-ctx.Done():
			return false
		}
	}
}

// isPending is whether p has no answer from the rate service yet.
func (r *dashboardRates) isPending(p ratePair) bool {
	if r == nil || r.conv == nil || p.Currency == "" || p.Currency == "USD" {
		return false
	}
	_, ok := r.answer(p)
	return !ok
}

// start makes sure p is being looked up and returns a channel that closes when
// that lookup ends. A lookup already running for p is joined. The lookup is
// detached from ctx, so it outlives the request that asked and still fills the
// cache; it is bounded by dashboardRateQueueTimeout (waiting for a slot) and
// dashboardRateLookupTimeout (the call itself).
func (r *dashboardRates) start(ctx context.Context, p ratePair) chan struct{} {
	k := r.key(p)
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.queued[k]; ok {
		return ch
	}
	ch := make(chan struct{})
	r.queued[k] = ch
	lctx := context.WithoutCancel(ctx)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				slog.ErrorContext(lctx, "dashboard rate lookup panicked", "currency", p.Currency, "date", p.Date, "panic", rec)
			}
			r.mu.Lock()
			delete(r.queued, k)
			r.mu.Unlock()
			close(ch)
		}()
		qctx, qcancel := context.WithTimeout(lctx, dashboardRateQueueTimeout)
		defer qcancel()
		select {
		case r.sem <- struct{}{}:
			defer func() { <-r.sem }()
		case <-qctx.Done():
			return
		}
		fctx, fcancel := context.WithTimeout(lctx, dashboardRateLookupTimeout)
		defer fcancel()
		r.fetch(fctx, p)
	}()
	return ch
}

// fetch gets one rate, sharing the call with any other request that asks for
// the same pair at the same time.
func (r *dashboardRates) fetch(ctx context.Context, p ratePair) (float64, bool) {
	k := r.key(p)
	r.mu.Lock()
	// Another request may have finished this pair between resolve's check and
	// this lock, so look again before registering as the one that calls out.
	if v, ok := r.cacheFor(p).Get(k); ok {
		r.mu.Unlock()
		return v, v > 0
	}
	if _, bad := r.failed.Get(k); bad {
		r.mu.Unlock()
		return 0, false
	}
	if ch, busy := r.inflight[k]; busy {
		r.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return 0, false
		}
		v, ok := r.cacheFor(p).Get(k)
		return v, ok && v > 0
	}
	ch := make(chan struct{})
	r.inflight[k] = ch
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.inflight, k)
		r.mu.Unlock()
		close(ch)
	}()

	rates, err := r.conv.Rates(ctx, p.Currency, p.Date)
	if err != nil {
		// A cancelled request or a spent budget says nothing about the rate
		// service, so only an answer from the service itself is remembered.
		if ctx.Err() != nil {
			return 0, false
		}
		slog.WarnContext(ctx, "dashboard rate lookup failed", "currency", p.Currency, "date", p.Date, "err", err)
		if rateRefusal(err) && r.refusedForGood(k) {
			slog.WarnContext(ctx, "dashboard rate: the rate service keeps refusing this currency; its amounts are listed as not converted", "currency", p.Currency, "date", p.Date)
			r.refused.Set(k, struct{}{})
			return 0, false
		}
		r.failed.Set(k, struct{}{})
		return 0, false
	}
	r.mu.Lock()
	r.lastGood = time.Now()
	delete(r.refusals, k)
	delete(r.firstBad, k)
	r.mu.Unlock()
	v, ok := rates["USD"]
	if !ok || v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		// The service answered and has no usable USD rate for this pair. That
		// is a settled answer, so it is kept as long as a rate would be
		// (stored as 0) instead of being asked again every two minutes.
		r.cacheFor(p).Set(k, 0)
		r.keep(ctx, p, 0)
		return 0, false
	}
	r.cacheFor(p).Set(k, v)
	r.keep(ctx, p, v)
	return v, true
}

// refusedForGood counts one more refusal of pair k and reports whether it is
// now taken as having no rate: refused dashboardRateRefusedAfter times in a
// row, with the service giving some other rate since the first refusal. That
// last part is what tells a currency the service cannot convert from the
// service being down, when every lookup fails and nothing may be settled.
func (r *dashboardRates) refusedForGood(k string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refusals[k] == 0 {
		r.firstBad[k] = time.Now()
	}
	r.refusals[k]++
	if r.refusals[k] < dashboardRateRefusedAfter || !r.lastGood.After(r.firstBad[k]) {
		return false
	}
	delete(r.refusals, k)
	delete(r.firstBad, k)
	return true
}

// dashboardUSD is one amount in USD with how it was got. USD is already
// rounded to cents (see usd), so sums of it are sums of cents.
type dashboardUSD struct {
	USD      float64
	Rate     float64 // units of the original currency for 1 USD; 1 when recorded
	RateDate string  // blank when no rate was used
	Source   string
}

// usdNeedsRate reports whether a line must be converted with a NetSuite rate:
// its currency is not USD and the card was not billed in USD.
func usdNeedsRate(currency, ccCurrency string) bool {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	return currency != "" && currency != "USD" && strings.ToUpper(strings.TrimSpace(ccCurrency)) != "USD"
}

// usd converts one amount per the rule: a USD original is used as it is; a
// card billed in USD uses the billed amount; anything else is divided by the
// rate of its currency on the rate date of its month. ok is false when the
// amount cannot be converted (blank currency, no rate).
func (rs rateSet) usd(currency string, amount float64, ccCurrency string, ccAmount float64, month string, today time.Time) (dashboardUSD, bool) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	switch {
	case currency == "USD":
		return dashboardUSD{USD: dashboardRound(amount), Rate: 1, Source: rateSourceRecorded}, true
	case strings.ToUpper(strings.TrimSpace(ccCurrency)) == "USD":
		return dashboardUSD{USD: dashboardRound(ccAmount), Rate: 1, Source: rateSourceCard}, true
	case currency == "":
		return dashboardUSD{}, false
	}
	date := dashboardRateDate(month, today)
	rate, ok := rs[ratePair{currency, date}]
	if !ok || rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return dashboardUSD{}, false
	}
	// Round each line to cents once, here, so every total (KPIs, breakdowns,
	// transactions header, CSVs) is the sum of the cent amounts shown on the
	// lines and never differs from them by accumulated rounding.
	v := dashboardRound(amount / rate)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return dashboardUSD{}, false
	}
	src := rateSourceMonthEnd
	if date == today.UTC().Format(dashboardDateLayout) {
		src = rateSourceToday
	}
	return dashboardUSD{USD: v, Rate: rate, RateDate: date, Source: src}, true
}
