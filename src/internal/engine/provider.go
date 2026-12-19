package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Darida/openrouterclient/src/internal/catalog"
	"github.com/Darida/openrouterclient/src/internal/chat"
	"github.com/Darida/openrouterclient/src/internal/cost"
	"github.com/Darida/openrouterclient/src/model"
)

// PickProvider returns the cheapest of req.Model's endpoints that can serve a
// chat request of req's size, reading only OpenRouter's public listings.
func (e *Engine) PickProvider(ctx context.Context, req model.ProviderRequest) (model.ProviderChoice, error) {
	choice, err := e.pickProvider(req)
	if noProvider, ok := errors.AsType[*model.NoProviderError](err); ok {
		return choice, noProvider
	}
	return choice, publicError(ctx, nil, err)
}

// ForgetEndpoints drops modelID's cached endpoint listing, so the next
// PickProvider of it reads the listing again.
func (e *Engine) ForgetEndpoints(modelID string) {
	e.catalog.ForgetEndpoints(modelID)
}

type pricedEndpoint struct {
	endpoint catalog.Endpoint
	price    catalog.Price
	costUSD  float64
}

func (e *Engine) pickProvider(req model.ProviderRequest) (model.ProviderChoice, error) {
	if err := validateProviderRequest(req); err != nil {
		return model.ProviderChoice{}, err
	}
	all, err := e.catalog.AllCandidates()
	if err != nil {
		return model.ProviderChoice{}, err
	}
	if !slices.ContainsFunc(all, func(m catalog.Model) bool { return m.ID == req.Model }) {
		return model.ProviderChoice{}, fmt.Errorf("engine: %q is not a structured-output model in OpenRouter's catalog", req.Model)
	}
	endpoints, err := e.catalog.Endpoints(req.Model)
	if err != nil {
		return model.ProviderChoice{}, err
	}
	servable, err := servableEndpoints(req, endpoints, e.now())
	if err != nil {
		return model.ProviderChoice{}, err
	}
	// Ties go to the lower tag, so the same listing always yields the same pick.
	cheapest := slices.MinFunc(servable, func(a, b pricedEndpoint) int {
		return cmp.Or(cmp.Compare(a.costUSD, b.costUSD), cmp.Compare(a.endpoint.Tag, b.endpoint.Tag))
	})
	e.logger.Info("openrouter: provider picked", "model", req.Model, "provider", cheapest.endpoint.Tag, "of", len(servable), "costUSD", cheapest.costUSD)
	return model.ProviderChoice{
		Model:                 req.Model,
		Provider:              cheapest.endpoint.Tag,
		ProviderName:          cheapest.endpoint.ProviderName,
		CostUSD:               cheapest.costUSD,
		PromptUSDPerToken:     cheapest.price.Prompt,
		CompletionUSDPerToken: cheapest.price.Completion,
		RequestUSD:            cheapest.price.Request,
	}, nil
}

// servableEndpoints keeps, step by step, the endpoints whose provider isn't
// denied, that support every parameter a chat request sends, fit its tokens,
// and price within req's caps, and returns a *model.NoProviderError naming
// the first step that leaves none. It runs on every call, so req's settings
// never wait on the cache, and prices each endpoint as of at.
func servableEndpoints(req model.ProviderRequest, endpoints []catalog.Endpoint, at time.Time) ([]pricedEndpoint, error) {
	if len(endpoints) == 0 {
		return nil, &model.NoProviderError{Model: req.Model, Step: model.ProviderStepNoneListed, Reason: "OpenRouter lists no endpoint"}
	}
	allowed := slices.DeleteFunc(slices.Clone(endpoints), func(ep catalog.Endpoint) bool {
		return isDenied(ep.Tag, req.Denied)
	})
	if len(allowed) == 0 {
		return nil, &model.NoProviderError{Model: req.Model, Step: model.ProviderStepDenied, Reason: fmt.Sprintf("every endpoint is from a denied provider %v", req.Denied)}
	}
	supporting := slices.DeleteFunc(allowed, func(ep catalog.Endpoint) bool {
		return !supportsAll(ep, chat.RequiredParameters)
	})
	if len(supporting) == 0 {
		return nil, &model.NoProviderError{Model: req.Model, Step: model.ProviderStepUnsupported, Reason: fmt.Sprintf("no endpoint supports all of %v", chat.RequiredParameters)}
	}
	fitting := slices.DeleteFunc(supporting, func(ep catalog.Endpoint) bool { return !fits(ep, req) })
	if len(fitting) == 0 {
		return nil, &model.NoProviderError{Model: req.Model, Step: model.ProviderStepNoRoom, Reason: fmt.Sprintf("no endpoint has room for %d prompt + %d output tokens", req.InputTokens, req.OutputTokens)}
	}
	maxPrice := priceCap(req)
	var capped []pricedEndpoint
	for _, ep := range fitting {
		price := cost.EndpointPrice(ep, req.InputTokens, at)
		if price.Prompt*1e6 > maxPrice.PromptUSDPerMillion || price.Completion*1e6 > maxPrice.CompletionUSDPerMillion {
			continue
		}
		capped = append(capped, pricedEndpoint{endpoint: ep, price: price, costUSD: cost.EndpointEstimate(price, req.InputTokens, req.OutputTokens)})
	}
	if len(capped) == 0 {
		return nil, &model.NoProviderError{Model: req.Model, Step: model.ProviderStepPriceCap, Reason: fmt.Sprintf("every endpoint able to serve the request is priced above $%g / $%g per 1M prompt / completion tokens", maxPrice.PromptUSDPerMillion, maxPrice.CompletionUSDPerMillion)}
	}
	return capped, nil
}

// priceCap is req.MaxPrice when set, else the caps every chat request sends.
func priceCap(req model.ProviderRequest) model.ProviderPriceCap {
	if req.MaxPrice != nil {
		return *req.MaxPrice
	}
	return model.ProviderPriceCap{PromptUSDPerMillion: chat.MaxPromptUSDPerMillion, CompletionUSDPerMillion: chat.MaxCompletionUSDPerMillion}
}

func isDenied(tag string, denied []string) bool {
	return slices.ContainsFunc(denied, func(slug string) bool {
		return tag == slug || strings.HasPrefix(tag, slug+"/")
	})
}

func supportsAll(ep catalog.Endpoint, parameters []string) bool {
	for _, p := range parameters {
		if !slices.Contains(ep.SupportedParameters, p) {
			return false
		}
	}
	return true
}

func fits(ep catalog.Endpoint, req model.ProviderRequest) bool {
	if req.InputTokens+req.OutputTokens > ep.ContextTokens {
		return false
	}
	if ep.MaxPromptTokens != nil && req.InputTokens > *ep.MaxPromptTokens {
		return false
	}
	return ep.MaxCompletionTokens == nil || req.OutputTokens <= *ep.MaxCompletionTokens
}
