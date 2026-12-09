package provider

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/eaze/terraform-provider-expo/internal/client"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigureDoesNotInitializeClientEagerly(t *testing.T) {
	t.Setenv("EXPO_TOKEN", "")
	t.Setenv("EXPO_ACCOUNT_NAME", "")

	var calls atomic.Int32
	p := newProvider(func(token, accountName string) (*client.EASClient, error) {
		calls.Add(1)
		return &client.EASClient{AccountName: accountName}, nil
	})

	diags := p.Configure(context.Background(), terraform.NewResourceConfigRaw(map[string]any{}))
	assert.False(t, diags.HasError(), "Configure should succeed even without token/account_name when no resources are used")
	assert.Equal(t, int32(0), calls.Load(), "factory must not be invoked during Configure")
}

func TestLazyClientInitializesOnceConcurrently(t *testing.T) {
	var calls atomic.Int32
	expected := &client.EASClient{AccountId: "acc-1", AccountName: "ios-eaze-prod"}

	lc := newLazyClient("tok", "ios-eaze-prod", func(token, accountName string) (*client.EASClient, error) {
		calls.Add(1)
		assert.Equal(t, "tok", token)
		assert.Equal(t, "ios-eaze-prod", accountName)
		return expected, nil
	})

	const goroutines = 16
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for range goroutines {
		go func() {
			defer wg.Done()
			got, diags := resolveClient(lc)
			assert.False(t, diags.HasError())
			assert.Same(t, expected, got)
		}()
	}
	wg.Wait()

	assert.Equal(t, int32(1), calls.Load(), "factory must be called exactly once")
}

func TestLazyClientValidatesMissingCredentialsOnFirstUse(t *testing.T) {
	var calls atomic.Int32
	lc := newLazyClient("", "", func(token, accountName string) (*client.EASClient, error) {
		calls.Add(1)
		return &client.EASClient{}, nil
	})

	got, diags := resolveClient(lc)
	assert.Nil(t, got)
	require.Len(t, diags, 2)
	assert.Equal(t, "token value cannot be an empty string", diags[0].Summary)
	assert.Equal(t, "account_name value cannot be an empty string", diags[1].Summary)
	assert.Equal(t, int32(0), calls.Load())
}

func TestLazyClientPropagatesFactoryError(t *testing.T) {
	var calls atomic.Int32
	lc := newLazyClient("bad", "ios-eaze-prod", func(token, accountName string) (*client.EASClient, error) {
		calls.Add(1)
		return nil, errors.New("token is invalid")
	})

	got, diags := resolveClient(lc)
	assert.Nil(t, got)
	require.True(t, diags.HasError())
	assert.Equal(t, "Failed to initialize EAS client", diags[0].Summary)
	assert.Contains(t, diags[0].Detail, "token is invalid")

	// Memoized error should not re-invoke the factory.
	got2, diags2 := resolveClient(lc)
	assert.Nil(t, got2)
	assert.Equal(t, diags, diags2)
	assert.Equal(t, int32(1), calls.Load())
}

func TestWrapResourcePassesResolvedClientToCRUDAndImporter(t *testing.T) {
	expected := &client.EASClient{AccountId: "acc-1", AccountName: "ios-eaze-prod"}
	lc := newLazyClient("tok", "ios-eaze-prod", func(token, accountName string) (*client.EASClient, error) {
		return expected, nil
	})

	var seen []*client.EASClient
	r := &schema.Resource{
		CreateContext: func(_ context.Context, _ *schema.ResourceData, m any) diag.Diagnostics {
			seen = append(seen, m.(*client.EASClient))
			return nil
		},
		ReadContext: func(_ context.Context, _ *schema.ResourceData, m any) diag.Diagnostics {
			seen = append(seen, m.(*client.EASClient))
			return nil
		},
		UpdateContext: func(_ context.Context, _ *schema.ResourceData, m any) diag.Diagnostics {
			seen = append(seen, m.(*client.EASClient))
			return nil
		},
		DeleteContext: func(_ context.Context, _ *schema.ResourceData, m any) diag.Diagnostics {
			seen = append(seen, m.(*client.EASClient))
			return nil
		},
		Importer: &schema.ResourceImporter{
			StateContext: func(_ context.Context, d *schema.ResourceData, m any) ([]*schema.ResourceData, error) {
				seen = append(seen, m.(*client.EASClient))
				return []*schema.ResourceData{d}, nil
			},
		},
	}
	wrapResource(r)

	ctx := context.Background()
	assert.False(t, r.CreateContext(ctx, nil, lc).HasError())
	assert.False(t, r.ReadContext(ctx, nil, lc).HasError())
	assert.False(t, r.UpdateContext(ctx, nil, lc).HasError())
	assert.False(t, r.DeleteContext(ctx, nil, lc).HasError())
	_, err := r.Importer.StateContext(ctx, nil, lc)
	require.NoError(t, err)

	require.Len(t, seen, 5)
	for _, c := range seen {
		assert.Same(t, expected, c)
	}
}

func TestWrapImporterReturnsErrorOnMissingCredentials(t *testing.T) {
	lc := newLazyClient("", "ios-eaze-prod", func(token, accountName string) (*client.EASClient, error) {
		t.Fatal("factory should not be called when token is empty")
		return nil, nil
	})

	importer := wrapImporter(func(_ context.Context, d *schema.ResourceData, _ any) ([]*schema.ResourceData, error) {
		t.Fatal("inner importer should not run when client init fails")
		return []*schema.ResourceData{d}, nil
	})

	_, err := importer(context.Background(), nil, lc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "token value cannot be an empty string")
}

func TestProviderValidatesInternalSchema(t *testing.T) {
	require.NoError(t, Provider().InternalValidate())
}
