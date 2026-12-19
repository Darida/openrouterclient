package catalog

import (
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"
)

// Override keys that are conditions rather than prices.
const (
	minPromptTokensKey = "min_prompt_tokens"
	utcStartKey        = "utc_start"
	utcEndKey          = "utc_end"
	utcDaysKey         = "utc_days"
)

var weekdaysByName = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
	"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday,
}

// endpointsCache holds each model's endpoints, fetched at most once per
// cacheTTL; it is keyed by model ID.
type endpointsCache struct {
	mu      sync.Mutex
	entries map[string]cachedEndpoints
}

type cachedEndpoints struct {
	fetchedAt time.Time
	endpoints []Endpoint
}

// Endpoints lists every provider endpoint OpenRouter offers for modelID, which
// may be none. It errors on an endpoint without a tag or context length, with
// an invalid price, or with a price override it can't apply.
func (c *Catalog) Endpoints(modelID string) ([]Endpoint, error) {
	c.endpoints.mu.Lock()
	defer c.endpoints.mu.Unlock()
	if cached, ok := c.endpoints.entries[modelID]; ok && time.Since(cached.fetchedAt) < cacheTTL {
		return cached.endpoints, nil
	}
	body, err := c.fetch(c.URL + "/" + modelID + "/endpoints")
	if err != nil {
		return nil, err
	}
	endpoints, err := c.parseEndpoints(modelID, body)
	if err != nil {
		return nil, err
	}
	if c.endpoints.entries == nil {
		c.endpoints.entries = map[string]cachedEndpoints{}
	}
	c.endpoints.entries[modelID] = cachedEndpoints{fetchedAt: time.Now(), endpoints: endpoints}
	return endpoints, nil
}

// ForgetEndpoints drops modelID's cached endpoints, so the next Endpoints
// fetches them again.
func (c *Catalog) ForgetEndpoints(modelID string) {
	c.endpoints.mu.Lock()
	defer c.endpoints.mu.Unlock()
	delete(c.endpoints.entries, modelID)
}

func (c *Catalog) parseEndpoints(modelID string, body []byte) ([]Endpoint, error) {
	var parsed struct {
		Data *struct {
			Endpoints []endpointEntry `json:"endpoints"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.Data == nil {
		return nil, c.describedError(body, fmt.Sprintf("endpoints of %q are not an endpoint list: %v", modelID, err))
	}
	endpoints := make([]Endpoint, 0, len(parsed.Data.Endpoints))
	for _, raw := range parsed.Data.Endpoints {
		endpoint, problem := endpointFrom(raw)
		if problem != "" {
			return nil, c.describedError(body, fmt.Sprintf("endpoint %q of %q %s", raw.Tag, modelID, problem))
		}
		endpoints = append(endpoints, endpoint)
	}
	return endpoints, nil
}

// endpointFrom returns a non-empty problem describing why raw is unusable.
func endpointFrom(raw endpointEntry) (Endpoint, string) {
	if raw.Tag == "" {
		return Endpoint{}, "has no tag"
	}
	if raw.ContextLength <= 0 {
		return Endpoint{}, "has no context length"
	}
	price, problem := basePrice(raw)
	if problem != "" {
		return Endpoint{}, problem
	}
	overrides := make([]PriceOverride, 0, len(raw.Pricing.Overrides))
	for _, rawOverride := range raw.Pricing.Overrides {
		override, problem := priceOverride(rawOverride)
		if problem != "" {
			return Endpoint{}, problem
		}
		overrides = append(overrides, override)
	}
	return Endpoint{
		Tag:                 raw.Tag,
		ProviderName:        raw.ProviderName,
		ContextTokens:       raw.ContextLength,
		MaxPromptTokens:     raw.MaxPromptTokens,
		MaxCompletionTokens: raw.MaxCompletionTokens,
		SupportedParameters: raw.SupportedParameters,
		Price:               price,
		Overrides:           overrides,
	}, ""
}

func basePrice(raw endpointEntry) (Price, string) {
	prompt, ok := parsePrice(raw.Pricing.Prompt)
	if !ok {
		return Price{}, fmt.Sprintf("has an invalid prompt price %q", raw.Pricing.Prompt)
	}
	completion, ok := parsePrice(raw.Pricing.Completion)
	if !ok {
		return Price{}, fmt.Sprintf("has an invalid completion price %q", raw.Pricing.Completion)
	}
	price := Price{Prompt: prompt, Completion: completion}
	if raw.Pricing.Request != nil {
		if price.Request, ok = parsePrice(*raw.Pricing.Request); !ok {
			return Price{}, fmt.Sprintf("has an invalid request price %q", *raw.Pricing.Request)
		}
	}
	return price, ""
}

// priceOverride reads min_prompt_tokens, utc_start with utc_end, and
// utc_days as conditions, at least one of them set; every other key is a
// price, of which only prompt, completion, and request are kept.
func priceOverride(raw map[string]json.RawMessage) (PriceOverride, string) {
	var override PriceOverride
	_, hasMin := raw[minPromptTokensKey]
	if hasMin {
		if err := json.Unmarshal(raw[minPromptTokensKey], &override.MinPromptTokens); err != nil || override.MinPromptTokens < 0 {
			return PriceOverride{}, fmt.Sprintf("has a price override with invalid min_prompt_tokens %s", raw[minPromptTokensKey])
		}
	}
	window, problem := timeWindow(raw)
	if problem != "" {
		return PriceOverride{}, problem
	}
	override.Window = window
	days, problem := weekdays(raw)
	if problem != "" {
		return PriceOverride{}, problem
	}
	override.Days = days
	if !hasMin && window == nil && days == nil {
		return PriceOverride{}, "has a price override without min_prompt_tokens, utc_start, or utc_days"
	}
	// Which day's rule covers the hours past midnight is unknown.
	if window != nil && days != nil && window.End < window.Start {
		return PriceOverride{}, "has a price override with utc_days and a window wrapping past midnight"
	}
	for key, value := range raw {
		switch key {
		case minPromptTokensKey, utcStartKey, utcEndKey, utcDaysKey:
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return PriceOverride{}, fmt.Sprintf("has a price override with unknown non-price key %q", key)
		}
		usd, ok := parsePrice(text)
		if !ok {
			return PriceOverride{}, fmt.Sprintf("has a price override with an invalid %s price %q", key, text)
		}
		switch key {
		case "prompt":
			override.Prompt = &usd
		case "completion":
			override.Completion = &usd
		case "request":
			override.Request = &usd
		}
	}
	return override, ""
}

// timeWindow reads utc_start and utc_end, both HHMM integers and set together,
// with an end of 0 meaning midnight at the end of the day.
func timeWindow(raw map[string]json.RawMessage) (*TimeWindow, string) {
	startRaw, hasStart := raw[utcStartKey]
	endRaw, hasEnd := raw[utcEndKey]
	if !hasStart && !hasEnd {
		return nil, ""
	}
	if hasStart != hasEnd {
		return nil, "has a price override with only one of utc_start and utc_end"
	}
	start, ok := minuteOfDay(startRaw)
	if !ok {
		return nil, fmt.Sprintf("has a price override with invalid utc_start %s", startRaw)
	}
	end, ok := minuteOfDay(endRaw)
	if !ok {
		return nil, fmt.Sprintf("has a price override with invalid utc_end %s", endRaw)
	}
	if end == 0 {
		end = 24 * 60
	}
	if start == end {
		return nil, fmt.Sprintf("has a price override with utc_start %s equal to utc_end %s", startRaw, endRaw)
	}
	return &TimeWindow{Start: start, End: end}, ""
}

func minuteOfDay(raw json.RawMessage) (int, bool) {
	var hhmm int
	if err := json.Unmarshal(raw, &hhmm); err != nil {
		return 0, false
	}
	hour, minute := hhmm/100, hhmm%100
	return hour*60 + minute, hhmm >= 0 && hour < 24 && minute < 60
}

// weekdays reads utc_days, a non-empty list of lowercase English day names.
func weekdays(raw map[string]json.RawMessage) ([]time.Weekday, string) {
	daysRaw, ok := raw[utcDaysKey]
	if !ok {
		return nil, ""
	}
	var names []string
	if err := json.Unmarshal(daysRaw, &names); err != nil || len(names) == 0 {
		return nil, fmt.Sprintf("has a price override with invalid utc_days %s", daysRaw)
	}
	days := make([]time.Weekday, len(names))
	for i, name := range names {
		day, ok := weekdaysByName[name]
		if !ok {
			return nil, fmt.Sprintf("has a price override with unknown utc_days entry %q", name)
		}
		days[i] = day
	}
	return days, ""
}

func parsePrice(raw string) (float64, bool) {
	usd, err := strconv.ParseFloat(raw, 64)
	return usd, err == nil && usd >= 0
}
