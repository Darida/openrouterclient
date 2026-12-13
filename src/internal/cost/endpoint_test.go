package cost

import (
	"testing"
	"time"

	"github.com/Darida/openrouterclient/src/internal/catalog"
)

func ptr(v float64) *float64 { return &v }

// anyTime is for endpoints whose overrides don't depend on the time.
var anyTime = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

// Weekday peak pricing: 01:00–04:00 UTC costs double on weekdays, and
// weekends always cost the base price.
var peakEndpoint = catalog.Endpoint{
	Price: catalog.Price{Prompt: 1, Completion: 10},
	Overrides: []catalog.PriceOverride{
		{Days: []time.Weekday{time.Saturday, time.Sunday}, Prompt: ptr(1)},
		{Window: &catalog.TimeWindow{Start: 60, End: 240}, Days: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}, Prompt: ptr(2)},
	},
}

// Off-peak pricing that wraps past midnight: 22:00–02:00 UTC costs half.
var overnightEndpoint = catalog.Endpoint{
	Price:     catalog.Price{Prompt: 1},
	Overrides: []catalog.PriceOverride{{Window: &catalog.TimeWindow{Start: 22 * 60, End: 2 * 60}, Prompt: ptr(0.5)}},
}

// Gemini-style tiering: prompts of 200k tokens or more pay double.
var tieredEndpoint = catalog.Endpoint{
	Tag:       "google-ai-studio",
	Price:     catalog.Price{Prompt: 1, Completion: 10},
	Overrides: []catalog.PriceOverride{{MinPromptTokens: 200_000, Prompt: ptr(2), Completion: ptr(20)}},
}

func TestEndpointPrice_whenPromptBelowOverrideMinimum_thenKeepsBasePrice(t *testing.T) {
	// Act
	got := EndpointPrice(tieredEndpoint, 199_999, anyTime)

	// Assert
	if got != (catalog.Price{Prompt: 1, Completion: 10}) {
		t.Fatalf("got %+v; want the base price", got)
	}
}

func TestEndpointPrice_whenPromptReachesOverrideMinimum_thenAppliesOverride(t *testing.T) {
	// Act
	got := EndpointPrice(tieredEndpoint, 200_000, anyTime)

	// Assert
	if got != (catalog.Price{Prompt: 2, Completion: 20}) {
		t.Fatalf("got %+v; want the override price", got)
	}
}

func TestEndpointPrice_whenOverrideOmitsAPrice_thenKeepsThatBasePrice(t *testing.T) {
	// Arrange
	promptOnly := catalog.Endpoint{
		Price:     catalog.Price{Prompt: 1, Completion: 10},
		Overrides: []catalog.PriceOverride{{MinPromptTokens: 0, Prompt: ptr(3)}},
	}

	// Act
	got := EndpointPrice(promptOnly, 5, anyTime)

	// Assert
	if got.Completion != 10 {
		t.Fatalf("got %+v; want completion 10 kept", got)
	}
}

func TestEndpointPrice_whenTwoOverridesMatch_thenTheLaterWins(t *testing.T) {
	// Arrange
	twoTiers := catalog.Endpoint{
		Price: catalog.Price{Prompt: 1},
		Overrides: []catalog.PriceOverride{
			{MinPromptTokens: 100, Prompt: ptr(2)},
			{MinPromptTokens: 1_000, Prompt: ptr(3)},
		},
	}

	// Act
	got := EndpointPrice(twoTiers, 5_000, anyTime)

	// Assert
	if got.Prompt != 3 {
		t.Fatalf("got %+v; want prompt 3", got)
	}
}

func TestEndpointEstimate_whenRequestFeeSet_thenAddsItOnce(t *testing.T) {
	// Act
	got := EndpointEstimate(catalog.Price{Prompt: 0.5, Completion: 1, Request: 7}, 2, 3)

	// Assert
	if got != 0.5*2+1*3+7 {
		t.Fatalf("got %v; want 11", got)
	}
}

func TestEndpointPrice_whenWeekdayInsideWindow_thenAppliesOverride(t *testing.T) {
	// Act
	got := EndpointPrice(peakEndpoint, 5, time.Date(2026, 12, 14, 2, 30, 0, 0, time.UTC))

	// Assert
	if got.Prompt != 2 {
		t.Fatalf("got %+v; want prompt 2 on a Monday at 02:30", got)
	}
}

func TestEndpointPrice_whenAtWindowEnd_thenKeepsBasePrice(t *testing.T) {
	// Act
	got := EndpointPrice(peakEndpoint, 5, time.Date(2026, 12, 14, 4, 0, 0, 0, time.UTC))

	// Assert
	if got.Prompt != 1 {
		t.Fatalf("got %+v; want prompt 1 at 04:00, where the window ends", got)
	}
}

func TestEndpointPrice_whenWeekendInsideWindowHours_thenKeepsWeekendPrice(t *testing.T) {
	// Act
	got := EndpointPrice(peakEndpoint, 5, time.Date(2026, 12, 13, 2, 30, 0, 0, time.UTC))

	// Assert
	if got.Prompt != 1 {
		t.Fatalf("got %+v; want prompt 1 on a Sunday at 02:30", got)
	}
}

func TestEndpointPrice_whenTimeInNonUTCZone_thenUsesUTC(t *testing.T) {
	// Arrange
	plusThree := time.FixedZone("UTC+3", 3*60*60)

	// Act
	got := EndpointPrice(peakEndpoint, 5, time.Date(2026, 12, 14, 5, 30, 0, 0, plusThree))

	// Assert
	if got.Prompt != 2 {
		t.Fatalf("got %+v; want prompt 2 at 05:30 UTC+3, which is 02:30 UTC", got)
	}
}

func TestEndpointPrice_whenAfterMidnightInWrappingWindow_thenAppliesOverride(t *testing.T) {
	// Act
	got := EndpointPrice(overnightEndpoint, 5, time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC))

	// Assert
	if got.Prompt != 0.5 {
		t.Fatalf("got %+v; want prompt 0.5 at 01:00", got)
	}
}

func TestEndpointPrice_whenOutsideWrappingWindow_thenKeepsBasePrice(t *testing.T) {
	// Act
	got := EndpointPrice(overnightEndpoint, 5, time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))

	// Assert
	if got.Prompt != 1 {
		t.Fatalf("got %+v; want prompt 1 at 12:00", got)
	}
}
