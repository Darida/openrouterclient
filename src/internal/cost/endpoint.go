package cost

import (
	"slices"
	"time"

	"github.com/Darida/openrouterclient/src/internal/catalog"
)

// EndpointPrice is ep's price for a request whose prompt holds promptTokens,
// sent at: its base price with every override whose conditions it meets
// applied in order.
func EndpointPrice(ep catalog.Endpoint, promptTokens int, at time.Time) catalog.Price {
	price := ep.Price
	for _, override := range ep.Overrides {
		if !applies(override, promptTokens, at.UTC()) {
			continue
		}
		if override.Prompt != nil {
			price.Prompt = *override.Prompt
		}
		if override.Completion != nil {
			price.Completion = *override.Completion
		}
		if override.Request != nil {
			price.Request = *override.Request
		}
	}
	return price
}

// EndpointEstimate prices a request at price as if it used every one of
// maxOutputTokens.
func EndpointEstimate(price catalog.Price, promptTokens, maxOutputTokens int) float64 {
	return price.Prompt*float64(promptTokens) + price.Completion*float64(maxOutputTokens) + price.Request
}

func applies(override catalog.PriceOverride, promptTokens int, utc time.Time) bool {
	if promptTokens < override.MinPromptTokens {
		return false
	}
	if override.Days != nil && !slices.Contains(override.Days, utc.Weekday()) {
		return false
	}
	return override.Window == nil || inWindow(*override.Window, utc.Hour()*60+utc.Minute())
}

func inWindow(window catalog.TimeWindow, minute int) bool {
	if window.Start < window.End {
		return window.Start <= minute && minute < window.End
	}
	return minute >= window.Start || minute < window.End
}
