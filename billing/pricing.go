package billing

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
)

// Price is the cost of a model in US dollars per one million tokens, split
// between input (prompt) and output (completion). LLM vendors bill these two
// rates separately, so the cost of a turn is:
//
//	cost = in*prompt/1e6 + out*completion/1e6
type Price struct {
	In  float64 `json:"in"`  // USD per 1M prompt tokens
	Out float64 `json:"out"` // USD per 1M completion tokens
	// CacheRead and CacheWrite price the prompt tokens read from and written to the provider's cache; zero takes the usual share of In.
	CacheRead  float64 `json:"cache_read,omitempty"`
	CacheWrite float64 `json:"cache_write,omitempty"`
	// CacheWriteHour prices the tokens written to be kept for an hour in place of the usual five minutes; zero takes twice In.
	CacheWriteHour float64 `json:"cache_write_hour,omitempty"`
	// Long prices the whole of a request whose prompt is longer than LongPrompt tokens; nil when one price covers every length.
	LongPrompt int    `json:"long_prompt,omitempty"`
	Long       *Price `json:"long,omitempty"`
}

// Limits are a model's token limits as the price source lists them: what it reads at most and what it writes at most.
type Limits struct {
	Context int
	Output  int
}

// defaultPriceSourceURL is the single source of truth synced on boot and daily:
// LiteLLM's community price file (USD per token, input/output). Override with
// PRICE_SOURCE_URL, or set it empty to rely solely on LLM_PRICE_OVERRIDES.
const defaultPriceSourceURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

var (
	pricesMu sync.RWMutex
	// overrideKeys are looked up before the fetched names, so an override wins over a longer fetched name.
	overrideKeys = sortedKeys(priceOverrides())
	prices       = mergePrices(nil)
	// priceKeys holds the keys of prices ordered longest first, so the
	// longest-substring lookup in PriceFor is a single scan. Rebuilt with the
	// table rather than on every call: the feed carries thousands of models and
	// PriceFor runs once per recorded turn.
	priceKeys   = sortedKeys(prices)
	limits      map[string]Limits
	priceSrcURL string
	priceSrcAt  time.Time
	priceSrcErr string
)

func sortedKeys(m map[string]Price) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	return keys
}

// PriceSource is the live pricing-feed status surfaced in the billing UI.
type PriceSource struct {
	URL      string    `json:"url,omitempty"`
	Models   int       `json:"models"`
	LastSync time.Time `json:"last_sync,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// SourceInfo returns the current pricing-feed status (URL, model count, last
// successful sync, last error) for display.
func SourceInfo() PriceSource {
	pricesMu.RLock()
	defer pricesMu.RUnlock()
	return PriceSource{URL: priceSrcURL, Models: len(prices), LastSync: priceSrcAt, Error: priceSrcErr}
}

// mergePrices builds the table from the fetched source of truth, with
// LLM_PRICE_OVERRIDES layered on top so negotiated rates always win. Malformed
// override JSON is ignored so a bad value never blocks startup. Changing the
// table only affects future turns: Record() snapshots CostUSD at record time
// and persisted aggregates are never recomputed.
func mergePrices(fetched map[string]Price) map[string]Price {
	merged := make(map[string]Price, len(fetched))
	for k, v := range fetched {
		merged[strings.ToLower(k)] = v
	}
	maps.Copy(merged, priceOverrides())
	return merged
}

func priceOverrides() map[string]Price {
	out := map[string]Price{}
	var ov map[string]Price
	if json.Unmarshal([]byte(os.Getenv("LLM_PRICE_OVERRIDES")), &ov) != nil {
		return out
	}
	for k, v := range ov {
		out[strings.ToLower(k)] = v
	}
	return out
}

// StartPriceSync refreshes the price table from the source of truth now and
// every 24h until stop closes. Fetch failures keep the previous table and are
// surfaced via SourceInfo. Past spend is unaffected.
func StartPriceSync(stop <-chan struct{}) {
	url := defaultPriceSourceURL
	if v, ok := os.LookupEnv("PRICE_SOURCE_URL"); ok {
		url = strings.TrimSpace(v)
	}
	if url == "" {
		return // rely solely on LLM_PRICE_OVERRIDES
	}
	pricesMu.Lock()
	priceSrcURL = url
	pricesMu.Unlock()
	refresh := func() {
		f, l, err := fetchPrices(url)
		pricesMu.Lock()
		defer pricesMu.Unlock()
		if err != nil {
			priceSrcErr = err.Error()
			logger.Warn("model prices not synced, keeping the current rates", logs.ErrAttr(err))
			return
		}
		prices = mergePrices(f)
		priceKeys = sortedKeys(prices)
		limits = l
		priceSrcAt = time.Now().UTC()
		priceSrcErr = ""
		logger.Info("model prices synced", logs.CountAttr(len(f)), logs.URLAttr(url))
	}
	guarded := func() { safego.Run("billing: price sync", refresh) }
	safego.Go("billing: price sync loop", func() {
		guarded()
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				guarded()
			}
		}
	})
}

// fetchPrices pulls the source-of-truth file (per-token USD) and converts to
// per-1M-token rates. Only models exposing both input and output costs are
// priced; the token limits are kept for the models that list believable ones.
func fetchPrices(url string) (map[string]Price, map[string]Limits, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, errStatus(resp.StatusCode)
	}
	// Untyped: the file's own sample entry describes its fields in words.
	var raw map[string]map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&raw); err != nil {
		return nil, nil, err
	}
	out := make(map[string]Price, len(raw))
	limits := map[string]Limits{}
	for name, entry := range raw {
		name = strings.ToLower(name)
		if p, ok := feedPrice(entry); ok {
			out[name] = p
		}
		// An answer limit as large as the context window is a placeholder, not the model's.
		maxIn, _ := entry["max_input_tokens"].(float64)
		if maxOut, _ := entry["max_output_tokens"].(float64); maxOut >= 1 && maxOut < maxIn {
			limits[name] = Limits{Context: int(maxIn), Output: int(maxOut)}
		}
	}
	return out, limits, nil
}

// The feed's names for a model's rates, in US dollars per token; a long prompt's rates carry the prompt length in thousands after "above_".
const (
	feedIn         = "input_cost_per_token"
	feedOut        = "output_cost_per_token"
	feedCacheRead  = "cache_read_input_token_cost"
	feedCacheWrite = "cache_creation_input_token_cost"
	feedCacheHour  = feedCacheWrite + "_above_1hr"
)

// maxFeedRate is far above any real price: a rate outside of it is a mistake in the feed, and is left out.
const maxFeedRate = 1e6

var feedLongRe = regexp.MustCompile(`^` + feedIn + `(_above_(\d{1,6})k_tokens)$`)

func feedPrice(entry map[string]any) (Price, bool) {
	rate := func(key string) float64 {
		v, _ := entry[key].(float64)
		if v *= 1e6; v > 0 && v <= maxFeedRate {
			return v
		}
		return 0
	}
	_, hasIn := entry[feedIn].(float64)
	_, hasOut := entry[feedOut].(float64)
	if !hasIn || !hasOut {
		return Price{}, false
	}
	p := Price{In: rate(feedIn), Out: rate(feedOut), CacheRead: rate(feedCacheRead), CacheWrite: rate(feedCacheWrite), CacheWriteHour: rate(feedCacheHour)}
	above := ""
	for key := range entry {
		m := feedLongRe.FindStringSubmatch(key)
		if m == nil {
			continue
		}
		// Of several steps only the first is kept: it is the one a conversation is kept under.
		if n, _ := strconv.Atoi(m[2]); n > 0 && rate(key) > p.In && (p.LongPrompt == 0 || n*1000 < p.LongPrompt) {
			p.LongPrompt, above = n*1000, m[1]
		}
	}
	if p.LongPrompt == 0 {
		return p, true
	}
	long := Price{In: rate(feedIn + above), Out: cmp.Or(rate(feedOut+above), p.Out)}
	// A cache rate the feed leaves out for long prompts rises as the input rate does.
	risen := func(base float64) float64 {
		if v := base * long.In / p.In; base > 0 && v <= maxFeedRate {
			return v
		}
		return 0
	}
	long.CacheRead = cmp.Or(rate(feedCacheRead+above), risen(p.CacheRead))
	long.CacheWrite = cmp.Or(rate(feedCacheWrite+above), risen(p.CacheWrite))
	long.CacheWriteHour = cmp.Or(rate(feedCacheHour+above), risen(p.CacheWriteHour))
	p.Long = &long
	return p, true
}

// LimitsFor returns the token limits the price source lists under exactly this name.
func LimitsFor(model string) (Limits, bool) {
	pricesMu.RLock()
	defer pricesMu.RUnlock()
	l, ok := limits[strings.ToLower(strings.TrimSpace(model))]
	return l, ok
}

type errStatus int

func (e errStatus) Error() string {
	return "price source returned HTTP " + strings.TrimSpace(http.StatusText(int(e)))
}

// PriceFor returns the per-1M-token rate for a model and whether a rate is
// known. The longest matching substring wins so specific variants override
// their family default.
func PriceFor(model string) (Price, bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return Price{}, false
	}
	pricesMu.RLock()
	defer pricesMu.RUnlock()
	for _, keys := range [][]string{overrideKeys, priceKeys} {
		for _, k := range keys {
			if strings.Contains(m, k) {
				return prices[k], true
			}
		}
	}
	return Price{}, false
}

// LongPromptFor returns the prompt length above which a model's tokens cost more, or zero when none is known.
func LongPromptFor(model string) int {
	p, _ := PriceFor(model)
	if p.Long == nil {
		return 0
	}
	return p.LongPrompt
}

// cacheReadFactor is the fraction of the input rate charged for prompt tokens
// served from the provider's cache, for a model whose price names no rate of its own.
const cacheReadFactor = 0.1

// cacheWriteFactor and cacheWriteHourFactor are the multiples of the input rate
// charged for writing the cache, for a model whose price names no rate of its
// own: 1.25x for what is kept five minutes, 2x for what is kept an hour.
const (
	cacheWriteFactor     = 1.25
	cacheWriteHourFactor = 2
)

func (p Price) forPrompt(tokens int) Price {
	if p.Long != nil && p.LongPrompt > 0 && tokens > p.LongPrompt {
		return *p.Long
	}
	return p
}

// Tokens are the tokens of one model call, by the rate each kind is billed at.
type Tokens struct {
	Input      int
	CacheRead  int
	CacheWrite int
	// CacheWriteHour is the part of CacheWrite the provider keeps for an hour.
	CacheWriteHour int
	Output         int
}

// Cost returns the dollar cost of a turn and whether the model was priced.
// The input categories bill at different rates: Input at the input rate,
// CacheWrite above it, CacheRead far below it. All of them count towards the
// length of the prompt, which some models price by.
func Cost(model string, t Tokens) (float64, bool) {
	p, ok := PriceFor(model)
	if !ok {
		return 0, false
	}
	p = p.forPrompt(t.Input + t.CacheRead + t.CacheWrite)
	hour := min(t.CacheWriteHour, t.CacheWrite)
	c := p.In*float64(t.Input)/1e6 +
		cmp.Or(p.CacheWrite, p.In*cacheWriteFactor)*float64(t.CacheWrite-hour)/1e6 +
		cmp.Or(p.CacheWriteHour, p.In*cacheWriteHourFactor)*float64(hour)/1e6 +
		cmp.Or(p.CacheRead, p.In*cacheReadFactor)*float64(t.CacheRead)/1e6 +
		p.Out*float64(t.Output)/1e6
	return c, true
}
