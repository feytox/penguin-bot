package openai

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"github.com/feytox/penguin-bot/internal/llm"
)

const OpenRouterBaseURL = "https://openrouter.ai/api/v1"

type Config struct {
	Name       string
	APIKey     string
	BaseURL    string
	Headers    map[string]string
	HTTPClient *http.Client
}

type Client struct {
	api  openai.Client
	name string
}

var _ llm.Client = (*Client)(nil)

func New(cfg Config) *Client {
	opts := []option.RequestOption{
		option.WithAPIKey(cfg.APIKey),
		option.WithMaxRetries(0),
	}

	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}

	if cfg.HTTPClient != nil {
		opts = append(opts, option.WithHTTPClient(cfg.HTTPClient))
	}

	for k, v := range cfg.Headers {
		opts = append(opts, option.WithHeader(k, v))
	}

	name := cfg.Name
	if name == "" {
		name = "OpenAI"
	}

	return &Client{
		api:  openai.NewClient(opts...),
		name: name,
	}
}

func NewOpenRouter(cfg Config) *Client {
	if cfg.BaseURL == "" {
		cfg.BaseURL = OpenRouterBaseURL
	}

	cfg.Name = "OpenRouter"
	cfg.Headers = map[string]string{
		"HTTP-Referer": "https://github.com/feytox/penguin-bot",
		"X-Title":      "penguin-bot",
	}

	return New(cfg)
}

func (c *Client) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	resp, err := c.api.Chat.Completions.New(ctx, buildParams(req))
	if err != nil {
		return llm.Response{}, c.wrapError(err)
	}

	if len(resp.Choices) == 0 || strings.TrimSpace(resp.Choices[0].Message.Content) == "" {
		return llm.Response{}, errors.New("openai: empty response")
	}

	return llm.Response{
		Text: resp.Choices[0].Message.Content,
		Usage: llm.Usage{
			InputTokens:  resp.Usage.PromptTokens,
			OutputTokens: resp.Usage.CompletionTokens,
		},
	}, nil
}

func buildParams(req llm.Request) openai.ChatCompletionNewParams {
	msgs := make([]openai.ChatCompletionMessageParamUnion, 0, len(req.Messages)+1)

	if req.System != "" {
		msgs = append(msgs, openai.SystemMessage(req.System))
	}

	for _, m := range req.Messages {
		if m.Role == llm.RoleAssistant {
			msgs = append(msgs, openai.AssistantMessage(m.Content))

			continue
		}

		if len(m.Images) == 0 {
			msgs = append(msgs, openai.UserMessage(m.Content))

			continue
		}

		parts := make([]openai.ChatCompletionContentPartUnionParam, 0, len(m.Images)+1)

		if m.Content != "" {
			parts = append(parts, openai.TextContentPart(m.Content))
		}

		for _, img := range m.Images {
			dataURL := fmt.Sprintf("data:%s;base64,%s", img.MIMEType, base64.StdEncoding.EncodeToString(img.Data))
			parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
				URL: dataURL,
			}))
		}

		msgs = append(msgs, openai.UserMessage(parts))
	}

	p := openai.ChatCompletionNewParams{
		Model:    req.Model,
		Messages: msgs,
	}

	if req.Temperature != nil {
		p.Temperature = openai.Float(*req.Temperature)
	}

	if req.MaxTokens > 0 {
		p.MaxTokens = openai.Int(req.MaxTokens)
	}

	return p
}

func (c *Client) wrapError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}

	if apiErr, ok := errors.AsType[*openai.Error](err); ok {
		out := &llm.Error{
			Provider: c.name,
			Status:   apiErr.StatusCode,
			Message:  apiErr.Message,
			Err:      err,
		}

		if resp := apiErr.Response; resp != nil {
			out.RetryAfter = llm.ParseRetryAfter(resp.Header)
			if out.Message == "" {
				out.Message = resp.Status
			}
		}

		return out
	}

	if _, ok := errors.AsType[*url.Error](err); ok {
		return &llm.Error{Provider: c.name, Err: err}
	}

	return fmt.Errorf("openai: chat completion: %w", err)
}
