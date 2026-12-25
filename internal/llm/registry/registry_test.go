package registry

import (
	"context"
	"testing"

	"github.com/feytox/penguin-bot/internal/secrets"
)

func TestRegistryCachesAndInvalidates(t *testing.T) {
	t.Parallel()

	reg := New()
	ctx := context.Background()

	p := Provider{
		ID:     "prov-1",
		Kind:   ProviderOpenRouter,
		APIKey: secrets.Secret("sk-test-key"),
	}

	c1, err := reg.Client(ctx, p)
	if err != nil {
		t.Fatalf("Client() error = %v", err)
	}

	c2, err := reg.Client(ctx, p)
	if err != nil {
		t.Fatalf("Client() second call error = %v", err)
	}

	if c1 != c2 {
		t.Fatalf("expected cached client instance")
	}

	reg.Invalidate(p.ID)

	c3, err := reg.Client(ctx, p)
	if err != nil {
		t.Fatalf("Client() after invalidate error = %v", err)
	}

	if c3 == c1 {
		t.Fatalf("expected new client instance after Invalidate")
	}
}

func TestRegistryRejectsUnknownKind(t *testing.T) {
	t.Parallel()

	reg := New()

	_, err := reg.Client(context.Background(), Provider{
		ID:   "prov-bad",
		Kind: ProviderKind("unknown"),
	})
	if err == nil {
		t.Fatalf("expected error for unknown provider kind")
	}
}
