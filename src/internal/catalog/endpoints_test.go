package catalog

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Darida/openrouterclient/src/internal/replyfile"
)

const endpointsBody = `{"data":{"id":"meta-llama/llama-3.3-70b-instruct","endpoints":[
  {"tag":"deepinfra/turbo","provider_name":"DeepInfra","context_length":131072,"max_completion_tokens":16384,"max_prompt_tokens":null,"supported_parameters":["structured_outputs"],"pricing":{"prompt":"0.0000001","completion":"0.00000032","discount":0}},
  {"tag":"google-ai-studio","provider_name":"Google AI Studio","context_length":1048576,"supported_parameters":["structured_outputs"],"pricing":{"prompt":"0.00000125","completion":"0.00001","web_search":"0.014","overrides":[{"min_prompt_tokens":200000,"prompt":"0.0000025","completion":"0.000015","audio":"0.0000025"}]}}
]}}`

// newEndpointsCatalog serves body for every endpoints request and counts them.
func newEndpointsCatalog(t *testing.T, body string) (*Catalog, *atomic.Int32) {
	var fetches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return &Catalog{URL: server.URL, HTTP: server.Client(), Replies: replyfile.Disabled()}, &fetches
}

func TestCatalogEndpoints_whenListed_thenParsesTagsAndPrices(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, endpointsBody)

	// Act
	endpoints, err := c.Endpoints("meta-llama/llama-3.3-70b-instruct")

	// Assert
	if err != nil || len(endpoints) != 2 || endpoints[0].Tag != "deepinfra/turbo" || endpoints[0].Price != (Price{Prompt: 0.0000001, Completion: 0.00000032}) {
		t.Fatalf("endpoints=%+v, %v", endpoints, err)
	}
}

func TestCatalogEndpoints_whenOverrideListed_thenKeepsItsMinimumAndPrices(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, endpointsBody)

	// Act
	endpoints, err := c.Endpoints("meta-llama/llama-3.3-70b-instruct")

	// Assert
	if err != nil || len(endpoints[1].Overrides) != 1 || endpoints[1].Overrides[0].MinPromptTokens != 200_000 || *endpoints[1].Overrides[0].Completion != 0.000015 {
		t.Fatalf("endpoints=%+v, %v", endpoints, err)
	}
}

func TestCatalogEndpoints_whenAskedTwice_thenFetchesOnce(t *testing.T) {
	// Arrange
	c, fetches := newEndpointsCatalog(t, endpointsBody)

	// Act
	for range 2 {
		if _, err := c.Endpoints("meta-llama/llama-3.3-70b-instruct"); err != nil {
			t.Fatal(err)
		}
	}

	// Assert
	if fetches.Load() != 1 {
		t.Fatalf("fetches=%d; want 1", fetches.Load())
	}
}

func TestCatalogForgetEndpoints_whenForgotten_thenFetchesAgain(t *testing.T) {
	// Arrange
	c, fetches := newEndpointsCatalog(t, endpointsBody)
	if _, err := c.Endpoints("meta-llama/llama-3.3-70b-instruct"); err != nil {
		t.Fatal(err)
	}

	// Act
	c.ForgetEndpoints("meta-llama/llama-3.3-70b-instruct")
	if _, err := c.Endpoints("meta-llama/llama-3.3-70b-instruct"); err != nil {
		t.Fatal(err)
	}

	// Assert
	if fetches.Load() != 2 {
		t.Fatalf("fetches=%d; want 2", fetches.Load())
	}
}

func TestCatalogEndpoints_whenTagMissing_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"context_length":1000,"pricing":{"prompt":"0","completion":"0"}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

// Shaped like Pareto Inference's DeepSeek listing: weekends at the base
// price, weekdays split into windows, the last running to midnight.
const timeWindowBody = `{"data":{"endpoints":[{"tag":"pareto-inference/fp8","context_length":1000,"pricing":{"prompt":"0.000000075","completion":"0.0000003","input_cache_read":"0.0000000015","overrides":[
	{"utc_days":["saturday","sunday"],"prompt":"0.000000075","completion":"0.0000003","input_cache_read":"0.0000000015"},
	{"utc_start":100,"utc_end":400,"utc_days":["monday","tuesday","wednesday","thursday","friday"],"prompt":"0.00000015","completion":"0.0000006","input_cache_read":"0.000000003"},
	{"utc_start":1000,"utc_end":0,"utc_days":["monday","tuesday","wednesday","thursday","friday"],"prompt":"0.000000075","completion":"0.0000003","input_cache_read":"0.0000000015"}
]}}]}}`

func TestCatalogEndpoints_whenOverrideHasDaysOnly_thenKeepsThoseDays(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, timeWindowBody)

	// Act
	endpoints, err := c.Endpoints("a/model")

	// Assert
	if err != nil || !slices.Equal(endpoints[0].Overrides[0].Days, []time.Weekday{time.Saturday, time.Sunday}) || endpoints[0].Overrides[0].Window != nil {
		t.Fatalf("endpoints=%+v, %v", endpoints, err)
	}
}

func TestCatalogEndpoints_whenOverrideHasWindow_thenKeepsItInMinutes(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, timeWindowBody)

	// Act
	endpoints, err := c.Endpoints("a/model")

	// Assert
	if err != nil || *endpoints[0].Overrides[1].Window != (TimeWindow{Start: 60, End: 240}) {
		t.Fatalf("endpoints=%+v, %v", endpoints, err)
	}
}

func TestCatalogEndpoints_whenWindowEndsAtZero_thenEndsAtMidnight(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, timeWindowBody)

	// Act
	endpoints, err := c.Endpoints("a/model")

	// Assert
	if err != nil || *endpoints[0].Overrides[2].Window != (TimeWindow{Start: 600, End: 1440}) {
		t.Fatalf("endpoints=%+v, %v", endpoints, err)
	}
}

func TestCatalogEndpoints_whenWindowWrapsMidnight_thenKeepsEndBelowStart(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"0.1","completion":"0.1","overrides":[{"utc_start":2200,"utc_end":200,"prompt":"0.05"}]}}]}}`)

	// Act
	endpoints, err := c.Endpoints("a/model")

	// Assert
	if err != nil || *endpoints[0].Overrides[0].Window != (TimeWindow{Start: 1320, End: 120}) {
		t.Fatalf("endpoints=%+v, %v", endpoints, err)
	}
}

func TestCatalogEndpoints_whenOverrideHasNoCondition_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"0.1","completion":"0.1","overrides":[{"prompt":"0.05"}]}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestCatalogEndpoints_whenWindowHasStartOnly_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"0.1","completion":"0.1","overrides":[{"utc_start":100,"prompt":"0.05"}]}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestCatalogEndpoints_whenWindowStartEqualsEnd_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"0.1","completion":"0.1","overrides":[{"utc_start":100,"utc_end":100,"prompt":"0.05"}]}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestCatalogEndpoints_whenWindowMinuteOutOfRange_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"0.1","completion":"0.1","overrides":[{"utc_start":160,"utc_end":400,"prompt":"0.05"}]}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestCatalogEndpoints_whenWindowHourOutOfRange_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"0.1","completion":"0.1","overrides":[{"utc_start":100,"utc_end":2400,"prompt":"0.05"}]}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestCatalogEndpoints_whenWindowIsText_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"0.1","completion":"0.1","overrides":[{"utc_start":"0100","utc_end":"0500","prompt":"0.05"}]}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestCatalogEndpoints_whenDayUnknown_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"0.1","completion":"0.1","overrides":[{"utc_days":["funday"],"prompt":"0.05"}]}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestCatalogEndpoints_whenDaysEmpty_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"0.1","completion":"0.1","overrides":[{"utc_days":[],"prompt":"0.05"}]}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestCatalogEndpoints_whenWrappingWindowHasDays_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"0.1","completion":"0.1","overrides":[{"utc_start":2200,"utc_end":200,"utc_days":["monday"],"prompt":"0.05"}]}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestCatalogEndpoints_whenPriceNegative_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"data":{"endpoints":[{"tag":"x","context_length":1000,"pricing":{"prompt":"-1","completion":"0"}}]}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestCatalogEndpoints_whenBodyHasNoData_thenErrors(t *testing.T) {
	// Arrange
	c, _ := newEndpointsCatalog(t, `{"error":{"code":404,"message":"no such model"}}`)

	// Act
	_, err := c.Endpoints("a/model")

	// Assert
	if err == nil {
		t.Fatal("expected an error")
	}
}
