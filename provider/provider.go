package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/eaze/terraform-provider-expo/internal/client"
	"github.com/eaze/terraform-provider-expo/provider/accountvariable"
	androidappcredentials "github.com/eaze/terraform-provider-expo/provider/android/appcredentials"
	"github.com/eaze/terraform-provider-expo/provider/android/googleserviceaccountkey"
	"github.com/eaze/terraform-provider-expo/provider/app"
	"github.com/eaze/terraform-provider-expo/provider/appvariable"
	iosappcredentials "github.com/eaze/terraform-provider-expo/provider/ios/appcredentials"
	"github.com/eaze/terraform-provider-expo/provider/ios/appidentifier"
	"github.com/eaze/terraform-provider-expo/provider/ios/appstoreapikey"
	"github.com/eaze/terraform-provider-expo/provider/ios/certificate"
	"github.com/eaze/terraform-provider-expo/provider/ios/provisioningprofile"
	"github.com/eaze/terraform-provider-expo/provider/ios/pushkey"
	"github.com/eaze/terraform-provider-expo/provider/updatebranch"
	"github.com/eaze/terraform-provider-expo/provider/updatechannel"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

type clientFactory func(token, accountName string) (*client.EASClient, error)

// lazyClient defers EAS token validation and account lookup until the first
// resource or data source operation runs, so workspaces with no expo resources
// never contact expo.dev or require EXPO_TOKEN.
type lazyClient struct {
	get func() (*client.EASClient, diag.Diagnostics)
}

func newLazyClient(token, accountName string, factory clientFactory) *lazyClient {
	return &lazyClient{
		get: sync.OnceValues(func() (*client.EASClient, diag.Diagnostics) {
			var diags diag.Diagnostics

			if token == "" {
				diags = append(diags, diag.Diagnostic{
					Severity: diag.Error,
					Summary:  "token value cannot be an empty string",
					Detail:   "set the token value in the provider configuration or via the EXPO_TOKEN environment variable",
				})
			}

			if accountName == "" {
				diags = append(diags, diag.Diagnostic{
					Severity: diag.Error,
					Summary:  "account_name value cannot be an empty string",
					Detail:   "set the account_name value in the provider configuration or via the EXPO_ACCOUNT_NAME environment variable",
				})
			}

			if len(diags) > 0 {
				return nil, diags
			}

			c, err := factory(token, accountName)
			if err != nil {
				return nil, diag.Diagnostics{
					{
						Severity: diag.Error,
						Summary:  "Failed to initialize EAS client",
						Detail:   fmt.Sprintf("Error: %v", err),
					},
				}
			}

			return c, nil
		}),
	}
}

func resolveClient(m any) (*client.EASClient, diag.Diagnostics) {
	switch v := m.(type) {
	case *client.EASClient:
		return v, nil
	case *lazyClient:
		return v.get()
	default:
		return nil, diag.Diagnostics{
			{
				Severity: diag.Error,
				Summary:  "Unexpected provider client type",
				Detail:   fmt.Sprintf("expected *client.EASClient or *lazyClient, got %T", m),
			},
		}
	}
}

func wrapOp(fn func(context.Context, *schema.ResourceData, any) diag.Diagnostics) func(context.Context, *schema.ResourceData, any) diag.Diagnostics {
	if fn == nil {
		return nil
	}
	return func(ctx context.Context, d *schema.ResourceData, m any) diag.Diagnostics {
		c, diags := resolveClient(m)
		if diags.HasError() {
			return diags
		}
		return fn(ctx, d, c)
	}
}

func wrapImporter(fn schema.StateContextFunc) schema.StateContextFunc {
	if fn == nil {
		return nil
	}
	return func(ctx context.Context, d *schema.ResourceData, m any) ([]*schema.ResourceData, error) {
		c, diags := resolveClient(m)
		if diags.HasError() {
			msgs := make([]string, 0, len(diags))
			for _, dg := range diags {
				if dg.Detail != "" {
					msgs = append(msgs, fmt.Sprintf("%s: %s", dg.Summary, dg.Detail))
				} else {
					msgs = append(msgs, dg.Summary)
				}
			}
			return nil, fmt.Errorf("%s", strings.Join(msgs, "; "))
		}
		return fn(ctx, d, c)
	}
}

func wrapResource(r *schema.Resource) {
	r.CreateContext = wrapOp(r.CreateContext)
	r.ReadContext = wrapOp(r.ReadContext)
	r.UpdateContext = wrapOp(r.UpdateContext)
	r.DeleteContext = wrapOp(r.DeleteContext)
	if r.Importer != nil {
		r.Importer.StateContext = wrapImporter(r.Importer.StateContext)
	}
}

func Provider() *schema.Provider {
	return newProvider(client.NewEASClient)
}

func newProvider(factory clientFactory) *schema.Provider {
	p := &schema.Provider{
		Schema: map[string]*schema.Schema{
			"token": {
				Description: "Expo personal access token or robot access token. You can set this via `EXPO TOKEN` environment variable.",
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.EnvDefaultFunc("EXPO_TOKEN", ""),
			},
			"account_name": {
				Description: "Expo user/organization account name. You can set this via `EXPO_ACCOUNT_NAME` environment variable.",
				Type:        schema.TypeString,
				Optional:    true,
				DefaultFunc: schema.EnvDefaultFunc("EXPO_ACCOUNT_NAME", ""),
			},
		},
		DataSourcesMap: map[string]*schema.Resource{
			"expo_app_store_api_key":          appstoreapikey.DataSource(),
			"expo_ios_certificate":            certificate.DataSource(),
			"expo_ios_push_key":               pushkey.DataSource(),
			"expo_google_service_account_key": googleserviceaccountkey.DataSource(),
		},
		ResourcesMap: map[string]*schema.Resource{
			"expo_android_app_credentials":      androidappcredentials.Resource(),
			"expo_app":                          app.Resource(),
			"expo_app_variable":                 appvariable.Resource(),
			"expo_account_variable":             accountvariable.Resource(),
			"expo_ios_app_provisioning_profile": provisioningprofile.Resource(),
			"expo_ios_app_identifier":           appidentifier.Resource(),
			"expo_ios_app_credentials":          iosappcredentials.Resource(),
			"expo_update_branch":                updatebranch.Resource(),
			"expo_update_channel":               updatechannel.Resource(),
		},
		ConfigureContextFunc: func(ctx context.Context, d *schema.ResourceData) (any, diag.Diagnostics) {
			token := d.Get("token").(string)
			accountName := d.Get("account_name").(string)
			return newLazyClient(token, accountName, factory), nil
		},
	}

	for _, r := range p.DataSourcesMap {
		wrapResource(r)
	}
	for _, r := range p.ResourcesMap {
		wrapResource(r)
	}

	return p
}
