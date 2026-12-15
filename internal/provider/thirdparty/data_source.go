package thirdparty

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/provider/providerclient"
)

type servicesDataSource struct{ client *client.Client }
type serviceDataSource struct{ client *client.Client }

var (
	_ datasource.DataSourceWithConfigure = &servicesDataSource{}
	_ datasource.DataSourceWithConfigure = &serviceDataSource{}
)

func NewListDataSource() datasource.DataSource { return &servicesDataSource{} }
func NewDataSource() datasource.DataSource     { return &serviceDataSource{} }

func (d *servicesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = providerclient.FromDataSourceConfigure(req, resp)
}
func (d *serviceDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = providerclient.FromDataSourceConfigure(req, resp)
}

func (d *servicesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_third_party_services"
}
func (d *serviceDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_third_party_service"
}

func (d *servicesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the third-party service catalog or searches by service or component name.",
		Attributes: map[string]schema.Attribute{
			"search": schema.StringAttribute{
				Optional: true, Description: "Search term, from 1 to 100 characters. Omit to list all eligible services.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 100),
					stringvalidator.RegexMatches(regexp.MustCompile(`^[^\p{Cc}]*[^\p{Cc}\p{Z}][^\p{Cc}]*$`), "Provide a nonblank search term without control characters."),
				},
			},
			"services": schema.ListNestedAttribute{
				Computed: true, Description: "All eligible services in ascending provider ID order, or matching services in API search order.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"provider_id":            schema.Int64Attribute{Computed: true, Description: "Numeric catalog ID for this service."},
					"name":                   schema.StringAttribute{Computed: true, Description: "Service name."},
					"status_page_url":        schema.StringAttribute{Computed: true, Description: "Service status page URL, available only for search results."},
					"state":                  schema.StringAttribute{Computed: true, Description: "Current service state, available only for search results."},
					"is_tracked":             schema.BoolAttribute{Computed: true, Description: "Whether this account already monitors the service. Search results can take up to a minute to reflect changes."},
					"matched_component_id":   schema.Int64Attribute{Computed: true, Description: "ID of the matching component, if any."},
					"matched_component_name": schema.StringAttribute{Computed: true, Description: "Name of the matching component, if any."},
				}},
			},
		},
	}
}

type searchResult struct {
	ProviderID           int64        `tfsdk:"provider_id"`
	Name                 string       `tfsdk:"name"`
	StatusPageURL        types.String `tfsdk:"status_page_url"`
	State                types.String `tfsdk:"state"`
	IsTracked            bool         `tfsdk:"is_tracked"`
	MatchedComponentID   types.Int64  `tfsdk:"matched_component_id"`
	MatchedComponentName types.String `tfsdk:"matched_component_name"`
}

func (d *servicesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var result struct {
		Search   types.String   `tfsdk:"search"`
		Services []searchResult `tfsdk:"services"`
	}
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("search"), &result.Search)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var matches []client.ThirdPartyProvider
	var err error
	if result.Search.IsNull() {
		matches, err = d.client.ListThirdPartyProviders(ctx)
	} else {
		matches, err = d.client.SearchThirdPartyProviders(ctx, strings.TrimSpace(result.Search.ValueString()))
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading third-party services", err.Error())
		return
	}
	result.Services = make([]searchResult, 0, len(matches))
	for _, p := range matches {
		item := searchResult{ProviderID: p.ID, Name: p.Name, IsTracked: *p.IsTracked}
		if !result.Search.IsNull() {
			item.StatusPageURL = types.StringValue(p.StatusPageURL)
			item.State = types.StringValue(p.State)
			if c := p.MatchedComponent; c != nil {
				item.MatchedComponentID = types.Int64Value(c.ID)
				item.MatchedComponentName = types.StringValue(c.Name)
			}
		}
		result.Services = append(result.Services, item)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, result)...)
}

func (d *serviceDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Looks up one third-party service and its available components by catalog ID.",
		Attributes: map[string]schema.Attribute{
			"provider_id":     schema.Int64Attribute{Required: true, MarkdownDescription: "Numeric catalog ID from `uptimerobot_third_party_services`.", Validators: []validator.Int64{int64validator.Between(1, maxID)}},
			"name":            schema.StringAttribute{Computed: true, Description: "Service name."},
			"status_page_url": schema.StringAttribute{Computed: true, Description: "Service status page URL."},
			"state":           schema.StringAttribute{Computed: true, Description: "Current service state."},
			"components": schema.ListNestedAttribute{
				Computed: true, Description: "Available components, including the children of each top-level component.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"component_id": schema.Int64Attribute{Computed: true, Description: "Numeric component ID to select in a monitor."},
					"name":         schema.StringAttribute{Computed: true, Description: "Component name."},
					"parent_id":    schema.Int64Attribute{Computed: true, Description: "Parent component ID, or null for a top-level component."},
					"status":       schema.StringAttribute{Computed: true, Description: "Component status."},
					"global":       schema.BoolAttribute{Computed: true, Description: "Whether this component is global."},
					"region_code":  schema.StringAttribute{Computed: true, Description: "Region code, if available."},
					"region_name":  schema.StringAttribute{Computed: true, Description: "Region name, if available."},
				}},
			},
		},
	}
}

type component struct {
	ID         int64        `tfsdk:"component_id"`
	Name       string       `tfsdk:"name"`
	ParentID   types.Int64  `tfsdk:"parent_id"`
	Status     string       `tfsdk:"status"`
	Global     bool         `tfsdk:"global"`
	RegionCode types.String `tfsdk:"region_code"`
	RegionName types.String `tfsdk:"region_name"`
}

func flattenComponents(components []client.ThirdPartyComponent) ([]component, error) {
	result := make([]component, 0, len(components))
	seen := make(map[int64]bool)
	var add func([]client.ThirdPartyComponent, types.Int64) error
	add = func(items []client.ThirdPartyComponent, parent types.Int64) error {
		for _, c := range items {
			if c.ID <= 0 || c.ID > maxID || c.Name == "" || seen[c.ID] {
				return fmt.Errorf("invalid or duplicate catalog component %d", c.ID)
			}
			seen[c.ID] = true
			item := component{ID: c.ID, Name: c.Name, ParentID: parent, Status: c.Status, Global: c.Global}
			if c.Region != nil {
				item.RegionCode = types.StringValue(c.Region.Code)
				item.RegionName = types.StringValue(c.Region.Name)
			}
			result = append(result, item)
			if err := add(c.Children, types.Int64Value(c.ID)); err != nil {
				return err
			}
		}
		return nil
	}
	err := add(components, types.Int64Null())
	return result, err
}

func (d *serviceDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var result struct {
		ProviderID    types.Int64 `tfsdk:"provider_id"`
		Name          string      `tfsdk:"name"`
		State         string      `tfsdk:"state"`
		StatusPageURL string      `tfsdk:"status_page_url"`
		Components    []component `tfsdk:"components"`
	}
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("provider_id"), &result.ProviderID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := d.client.GetThirdPartyProvider(ctx, result.ProviderID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Error reading third-party service", err.Error())
		return
	}
	result.Name = p.Name
	result.State = p.State
	result.StatusPageURL = p.StatusPageURL
	result.Components, err = flattenComponents(p.Components)
	if err != nil {
		resp.Diagnostics.AddError("Error reading third-party components", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, result)...)
}
