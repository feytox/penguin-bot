package registry

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/feytox/penguin-bot/internal/llm"
	"github.com/feytox/penguin-bot/internal/llm/gemini"
	"github.com/feytox/penguin-bot/internal/llm/openai"
	"github.com/feytox/penguin-bot/internal/secrets"
)

type ProviderKind string

const (
	ProviderOpenAI     ProviderKind = "openai"
	ProviderOpenRouter ProviderKind = "openrouter"
	ProviderGemini     ProviderKind = "gemini"
)

func (k ProviderKind) Valid() bool {
	switch k {
	case ProviderOpenAI, ProviderOpenRouter, ProviderGemini:
		return true
	default:
		return false
	}
}

type Provider struct {
	ID      string
	Kind    ProviderKind
	BaseURL string
	APIKey  secrets.Secret
}

type Registry struct {
	httpClient *http.Client

	mu      sync.Mutex
	clients map[string]llm.Client
}

func New() *Registry {
	return &Registry{
		httpClient: &http.Client{Timeout: 2 * time.Minute},
		clients:    make(map[string]llm.Client),
	}
}

func (r *Registry) Client(ctx context.Context, p Provider) (llm.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if c, ok := r.clients[p.ID]; ok {
		return c, nil
	}

	c, err := NewClient(ctx, p, r.httpClient)
	if err != nil {
		return nil, err
	}

	r.clients[p.ID] = c

	return c, nil
}

func (r *Registry) Invalidate(providerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	delete(r.clients, providerID)
}

func NewClient(ctx context.Context, p Provider, httpClient *http.Client) (llm.Client, error) {
	cfg := openai.Config{
		APIKey:     p.APIKey.Reveal(),
		BaseURL:    p.BaseURL,
		HTTPClient: httpClient,
	}

	var c llm.Client

	switch p.Kind {
	case ProviderOpenAI:
		c = openai.New(cfg)
	case ProviderOpenRouter:
		c = openai.NewOpenRouter(cfg)
	case ProviderGemini:
		g, err := gemini.New(ctx, p.APIKey.Reveal(), p.BaseURL, httpClient)
		if err != nil {
			return nil, err
		}

		c = g
	default:
		return nil, fmt.Errorf("unknown provider kind %q", p.Kind)
	}

	return llm.WithRetry(c), nil
}
