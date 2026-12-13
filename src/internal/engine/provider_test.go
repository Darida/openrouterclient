package engine

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Darida/openrouterclient/src/model"
)

// Only e/cheapest can serve providerRequest at the lowest cost: a lacks
// structured outputs, b caps output below 1,000 tokens, c is above the prompt
// price cap, d costs more, and f's per-request fee outweighs its token prices.
const cheapModelEndpoints = `{"data":{"id":"cheap/model","endpoints":[
	{"tag":"a/no-schema","provider_name":"A","context_length":100000,"supported_parameters":["response_format","max_tokens"],"pricing":{"prompt":"0.00000001","completion":"0.00000001"}},
	{"tag":"b/short-output","provider_name":"B","context_length":100000,"max_completion_tokens":100,"supported_parameters":["structured_outputs","response_format","max_tokens"],"pricing":{"prompt":"0.00000002","completion":"0.00000002"}},
	{"tag":"c/over-cap","provider_name":"C","context_length":100000,"supported_parameters":["structured_outputs","response_format","max_tokens"],"pricing":{"prompt":"0.00001","completion":"0.00000001"}},
	{"tag":"d/mid","provider_name":"D","context_length":100000,"supported_parameters":["structured_outputs","response_format","max_tokens"],"pricing":{"prompt":"0.0000005","completion":"0.0000005"}},
	{"tag":"e/cheapest","provider_name":"E","context_length":100000,"max_completion_tokens":null,"supported_parameters":["structured_outputs","response_format","max_tokens"],"pricing":{"prompt":"0.0000003","completion":"0.0000003","discount":0}},
	{"tag":"f/request-fee","provider_name":"F","context_length":100000,"supported_parameters":["structured_outputs","response_format","max_tokens"],"pricing":{"prompt":"0.0000001","completion":"0.0000001","request":"0.01"}}
]}}`

var providerRequest = model.ProviderRequest{Model: "cheap/model", InputTokens: 1_000, OutputTokens: 1_000}

func newProviderEngine(t *testing.T, endpoints map[string]string) *Engine {
	fake := &fakeOpenRouter{endpoints: endpoints}
	_, settings := fake.serve(t)
	engine, _ := newEngine(t, settings)
	return engine
}

func TestEnginePickProvider_whenSeveralServable_thenPicksTheCheapest(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})

	// Act
	choice, err := engine.PickProvider(context.Background(), providerRequest)

	// Assert
	if err != nil || choice.Provider != "e/cheapest" {
		t.Fatalf("choice=%+v, %v; want e/cheapest", choice, err)
	}
}

func TestEnginePickProvider_whenPicked_thenCostIsTokensTimesPrices(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	const want = 1_000*0.0000003 + 1_000*0.0000003

	// Act
	choice, err := engine.PickProvider(context.Background(), providerRequest)

	// Assert
	if err != nil || math.Abs(choice.CostUSD-want) > 1e-12 {
		t.Fatalf("choice=%+v, %v; want CostUSD %v", choice, err, want)
	}
}

func TestEnginePickProvider_whenRequestFeeOutweighsTokens_thenCostIncludesIt(t *testing.T) {
	// Arrange
	onlyFee := `{"data":{"endpoints":[{"tag":"f/request-fee","context_length":100000,"supported_parameters":["structured_outputs","response_format","max_tokens"],"pricing":{"prompt":"0.0000001","completion":"0.0000001","request":"0.01"}}]}}`
	engine := newProviderEngine(t, map[string]string{"cheap/model": onlyFee})
	const want = 1_000*0.0000001 + 1_000*0.0000001 + 0.01

	// Act
	choice, err := engine.PickProvider(context.Background(), providerRequest)

	// Assert
	if err != nil || math.Abs(choice.CostUSD-want) > 1e-12 {
		t.Fatalf("choice=%+v, %v; want CostUSD %v", choice, err, want)
	}
}

func TestEnginePickProvider_whenCostsTie_thenPicksTheLowerTag(t *testing.T) {
	// Arrange
	tied := `{"data":{"endpoints":[
		{"tag":"z/same","context_length":100000,"supported_parameters":["structured_outputs","response_format","max_tokens"],"pricing":{"prompt":"0.0000001","completion":"0.0000001"}},
		{"tag":"m/same","context_length":100000,"supported_parameters":["structured_outputs","response_format","max_tokens"],"pricing":{"prompt":"0.0000001","completion":"0.0000001"}}
	]}}`
	engine := newProviderEngine(t, map[string]string{"cheap/model": tied})

	// Act
	choice, err := engine.PickProvider(context.Background(), providerRequest)

	// Assert
	if err != nil || choice.Provider != "m/same" {
		t.Fatalf("choice=%+v, %v; want m/same", choice, err)
	}
}

func TestEnginePickProvider_whenModelNotInCatalog_thenReturnsUnexpectedError(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	unknown := providerRequest
	unknown.Model = "nobody/model"

	// Act
	_, err := engine.PickProvider(context.Background(), unknown)

	// Assert
	var unexpected *model.UnexpectedError
	if !errors.As(err, &unexpected) {
		t.Fatalf("err=%v; want *model.UnexpectedError", err)
	}
}

func TestEnginePickProvider_whenNoEndpointListed_thenReturnsNoProviderAtNoneListed(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": `{"data":{"endpoints":[]}}`})

	// Act
	_, err := engine.PickProvider(context.Background(), providerRequest)

	// Assert
	if noProvider, ok := errors.AsType[*model.NoProviderError](err); !ok || noProvider.Step != model.ProviderStepNoneListed {
		t.Fatalf("err=%v; want *model.NoProviderError at ProviderStepNoneListed", err)
	}
}

func TestEnginePickProvider_whenNoEndpointSupportsChatParameters_thenReturnsNoProviderAtUnsupported(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": `{"data":{"endpoints":[
		{"tag":"a/no-schema","provider_name":"A","context_length":100000,"supported_parameters":["response_format","max_tokens"],"pricing":{"prompt":"0.00000001","completion":"0.00000001"}}
	]}}`})

	// Act
	_, err := engine.PickProvider(context.Background(), providerRequest)

	// Assert
	if noProvider, ok := errors.AsType[*model.NoProviderError](err); !ok || noProvider.Step != model.ProviderStepUnsupported {
		t.Fatalf("err=%v; want *model.NoProviderError at ProviderStepUnsupported", err)
	}
}

func TestEnginePickProvider_whenNoEndpointFitsOutput_thenReturnsNoProviderAtNoRoom(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	huge := providerRequest
	huge.OutputTokens = 200_000

	// Act
	_, err := engine.PickProvider(context.Background(), huge)

	// Assert
	if noProvider, ok := errors.AsType[*model.NoProviderError](err); !ok || noProvider.Step != model.ProviderStepNoRoom {
		t.Fatalf("err=%v; want *model.NoProviderError at ProviderStepNoRoom", err)
	}
}

func TestEnginePickProvider_whenInputTokensZero_thenReturnsUnexpectedError(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	empty := providerRequest
	empty.InputTokens = 0

	// Act
	_, err := engine.PickProvider(context.Background(), empty)

	// Assert
	var unexpected *model.UnexpectedError
	if !errors.As(err, &unexpected) {
		t.Fatalf("err=%v; want *model.UnexpectedError", err)
	}
}

func TestEnginePickProvider_whenCheapestProviderDenied_thenPicksTheCheapestLeft(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	req := providerRequest
	req.Denied = []string{"e"}

	// Act
	choice, err := engine.PickProvider(context.Background(), req)

	// Assert
	if err != nil || choice.Provider != "d/mid" {
		t.Fatalf("choice=%+v, %v; want d/mid", choice, err)
	}
}

func TestEnginePickProvider_whenDeniedSlugEqualsWholeTag_thenSkipsThatEndpoint(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	req := providerRequest
	req.Denied = []string{"e/cheapest"}

	// Act
	choice, err := engine.PickProvider(context.Background(), req)

	// Assert
	if err != nil || choice.Provider != "d/mid" {
		t.Fatalf("choice=%+v, %v; want d/mid", choice, err)
	}
}

func TestEnginePickProvider_whenDeniedSlugOnlyPrefixesTagText_thenKeepsThatEndpoint(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	req := providerRequest
	req.Denied = []string{"e/cheap"}

	// Act
	choice, err := engine.PickProvider(context.Background(), req)

	// Assert
	if err != nil || choice.Provider != "e/cheapest" {
		t.Fatalf("choice=%+v, %v; want e/cheapest", choice, err)
	}
}

func TestEnginePickProvider_whenDeniedChangesBetweenCalls_thenNextCallUsesTheNewList(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	if _, err := engine.PickProvider(context.Background(), providerRequest); err != nil {
		t.Fatalf("first call: %v", err)
	}
	req := providerRequest
	req.Denied = []string{"e"}

	// Act
	choice, err := engine.PickProvider(context.Background(), req)

	// Assert
	if err != nil || choice.Provider != "d/mid" {
		t.Fatalf("choice=%+v, %v; want d/mid", choice, err)
	}
}

func TestEnginePickProvider_whenEveryProviderDenied_thenReturnsNoProviderAtDenied(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	req := providerRequest
	req.Denied = []string{"a", "b", "c", "d", "e", "f"}

	// Act
	_, err := engine.PickProvider(context.Background(), req)

	// Assert
	if noProvider, ok := errors.AsType[*model.NoProviderError](err); !ok || noProvider.Step != model.ProviderStepDenied {
		t.Fatalf("err=%v; want *model.NoProviderError at ProviderStepDenied", err)
	}
}

func TestEnginePickProvider_whenMaxPriceAboveFixedCaps_thenAllowsPricierEndpoint(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	req := providerRequest
	req.Denied = []string{"d", "e", "f"}
	req.MaxPrice = &model.ProviderPriceCap{PromptUSDPerMillion: 20, CompletionUSDPerMillion: 20}

	// Act
	choice, err := engine.PickProvider(context.Background(), req)

	// Assert
	if err != nil || choice.Provider != "c/over-cap" {
		t.Fatalf("choice=%+v, %v; want c/over-cap", choice, err)
	}
}

func TestEnginePickProvider_whenMaxPriceBelowCheapest_thenPicksTheCheapestUnderIt(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	req := providerRequest
	req.MaxPrice = &model.ProviderPriceCap{PromptUSDPerMillion: 0.2, CompletionUSDPerMillion: 0.2}

	// Act
	choice, err := engine.PickProvider(context.Background(), req)

	// Assert
	if err != nil || choice.Provider != "f/request-fee" {
		t.Fatalf("choice=%+v, %v; want f/request-fee", choice, err)
	}
}

func TestEnginePickProvider_whenMaxPriceBelowEveryEndpoint_thenReturnsNoProviderAtPriceCap(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	req := providerRequest
	req.MaxPrice = &model.ProviderPriceCap{PromptUSDPerMillion: 0.01, CompletionUSDPerMillion: 0.01}

	// Act
	_, err := engine.PickProvider(context.Background(), req)

	// Assert
	if noProvider, ok := errors.AsType[*model.NoProviderError](err); !ok || noProvider.Step != model.ProviderStepPriceCap {
		t.Fatalf("err=%v; want *model.NoProviderError at ProviderStepPriceCap", err)
	}
}

func TestEnginePickProvider_whenDeniedHasEmptySlug_thenReturnsUnexpectedError(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	req := providerRequest
	req.Denied = []string{""}

	// Act
	_, err := engine.PickProvider(context.Background(), req)

	// Assert
	var unexpected *model.UnexpectedError
	if !errors.As(err, &unexpected) {
		t.Fatalf("err=%v; want *model.UnexpectedError", err)
	}
}

func TestEnginePickProvider_whenMaxPriceCompletionZero_thenReturnsUnexpectedError(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": cheapModelEndpoints})
	req := providerRequest
	req.MaxPrice = &model.ProviderPriceCap{PromptUSDPerMillion: 1}

	// Act
	_, err := engine.PickProvider(context.Background(), req)

	// Assert
	var unexpected *model.UnexpectedError
	if !errors.As(err, &unexpected) {
		t.Fatalf("err=%v; want *model.UnexpectedError", err)
	}
}

// p/peak undercuts q/flat except 01:00–04:00 UTC on weekdays, when it costs
// double.
const peakModelEndpoints = `{"data":{"endpoints":[
	{"tag":"p/peak","provider_name":"P","context_length":100000,"supported_parameters":["structured_outputs","response_format","max_tokens"],"pricing":{"prompt":"0.0000001","completion":"0.0000001","overrides":[
		{"utc_start":100,"utc_end":400,"utc_days":["monday","tuesday","wednesday","thursday","friday"],"prompt":"0.0000002","completion":"0.0000002"}
	]}},
	{"tag":"q/flat","provider_name":"Q","context_length":100000,"supported_parameters":["structured_outputs","response_format","max_tokens"],"pricing":{"prompt":"0.00000015","completion":"0.00000015"}}
]}}`

func TestEnginePickProvider_whenInsidePeakWindow_thenPricesAtTheOverride(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": peakModelEndpoints})
	engine.now = func() time.Time { return time.Date(2026, 12, 14, 2, 30, 0, 0, time.UTC) }

	// Act
	choice, err := engine.PickProvider(context.Background(), providerRequest)

	// Assert
	if err != nil || choice.Provider != "q/flat" {
		t.Fatalf("choice=%+v, %v; want q/flat on a Monday at 02:30", choice, err)
	}
}

func TestEnginePickProvider_whenOutsidePeakWindow_thenPricesAtTheListPrice(t *testing.T) {
	// Arrange
	engine := newProviderEngine(t, map[string]string{"cheap/model": peakModelEndpoints})
	engine.now = func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }

	// Act
	choice, err := engine.PickProvider(context.Background(), providerRequest)

	// Assert
	if err != nil || choice.Provider != "p/peak" {
		t.Fatalf("choice=%+v, %v; want p/peak on a Monday at 12:00", choice, err)
	}
}
