package thirdparty

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/provider/providerclient"
)

var (
	_ resource.ResourceWithModifyPlan     = &monitorResource{}
	_ resource.ResourceWithConfigure      = &monitorResource{}
	_ resource.ResourceWithImportState    = &monitorResource{}
	_ resource.ResourceWithValidateConfig = &monitorResource{}
)

// The v3 API represents catalog IDs as JavaScript numbers.
const maxID = 1<<53 - 1

type monitorResource struct{ client *client.Client }

func NewResource() resource.Resource { return &monitorResource{} }

func (r *monitorResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = providerclient.FromResourceConfigure(req, resp)
}

func (r *monitorResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_third_party_monitor"
}

type monitorModel struct {
	ID                              types.String `tfsdk:"id"`
	ProviderID                      types.Int64  `tfsdk:"provider_id"`
	GroupID                         types.Int64  `tfsdk:"group_id"`
	ComponentIDs                    types.Set    `tfsdk:"component_ids"`
	AssignedAlertContacts           types.Set    `tfsdk:"assigned_alert_contacts"`
	Notify                          types.Object `tfsdk:"notify"`
	Name                            types.String `tfsdk:"name"`
	StatusPageURL                   types.String `tfsdk:"status_page_url"`
	CurrentState                    types.String `tfsdk:"current_state"`
	NeedsReview                     types.Bool   `tfsdk:"needs_review"`
	MaintenanceNotificationsEnabled types.Bool   `tfsdk:"maintenance_notifications_enabled"`
}

type alertContact struct {
	ID         string `tfsdk:"alert_contact_id"`
	Threshold  int64  `tfsdk:"threshold"`
	Recurrence int64  `tfsdk:"recurrence"`
}

type notificationSettings struct {
	Severity           string `tfsdk:"severity"`
	IncrementalUpdates bool   `tfsdk:"incremental_updates"`
}

var contactType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"alert_contact_id": types.StringType, "threshold": types.Int64Type, "recurrence": types.Int64Type,
}}

var notifyTypes = map[string]attr.Type{"severity": types.StringType, "incremental_updates": types.BoolType}

func (r *monitorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Tracks a third-party service or selected components and manages its group, alert contacts and notification settings.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, Description: "Monitor ID used for import."},
			"provider_id": schema.Int64Attribute{
				Required: true, MarkdownDescription: "Numeric catalog ID from `uptimerobot_third_party_services`. Changing the provider replaces this monitor.",
				Validators:    []validator.Int64{int64validator.Between(1, maxID)},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"group_id": schema.Int64Attribute{
				Optional: true, Computed: true, MarkdownDescription: "Monitor group ID. Use `0` for the default group. Omission uses the default group on creation and preserves the existing group on update.",
				Validators: []validator.Int64{int64validator.Between(0, maxID)},
			},
			"component_ids": schema.SetAttribute{
				Optional: true, Computed: true, ElementType: types.Int64Type,
				MarkdownDescription: "Component IDs from `uptimerobot_third_party_service`. Use `[]` for the whole service. Omission tracks the whole service on creation and preserves the existing selection on updates.",
				Validators:          []validator.Set{setvalidator.NoNullValues(), setvalidator.ValueInt64sAre(int64validator.Between(1, maxID))},
			},
			"assigned_alert_contacts": schema.SetNestedAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Alert contacts or integrations. Omission inherits the account default on creation and preserves assignments on update. Use `[]` to remove every assignment.",
				Validators:          []validator.Set{setvalidator.NoNullValues(), setvalidator.SizeAtMost(200)},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"alert_contact_id": schema.StringAttribute{
						Required: true, Description: "Numeric ID of an alert contact or integration. Each ID can appear once.",
						Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile("^[1-9][0-9]*$"), "Use a positive decimal contact ID without leading zeros.")},
					},
					"threshold":  schema.Int64Attribute{Required: true, Description: "Minutes before the first alert. Zero sends it immediately.", Validators: []validator.Int64{int64validator.AtLeast(0)}},
					"recurrence": schema.Int64Attribute{Required: true, Description: "Minutes between repeated alerts. Zero disables repeats.", Validators: []validator.Int64{int64validator.AtLeast(0)}},
				}},
			},
			"notify": schema.SingleNestedAttribute{
				Optional: true, Computed: true, Description: "Incident notification settings. Omission uses the service defaults on creation and preserves current settings on updates.",
				Attributes: map[string]schema.Attribute{
					"severity":            schema.StringAttribute{Required: true, MarkdownDescription: "Incidents to notify about. Use `all`, `major` or `none`.", Validators: []validator.String{stringvalidator.OneOf("all", "major", "none")}},
					"incremental_updates": schema.BoolAttribute{Required: true, Description: "Send follow-up notifications for incident updates."},
				},
			},
			"name":                              schema.StringAttribute{Computed: true, Description: "Service name from the catalog."},
			"status_page_url":                   schema.StringAttribute{Computed: true, Description: "Provider status page URL, empty if unavailable."},
			"current_state":                     schema.StringAttribute{Computed: true, Description: "Current service state reported by UptimeRobot."},
			"needs_review":                      schema.BoolAttribute{Computed: true, Description: "An archived component changed the tracked selection. Review the current scope."},
			"maintenance_notifications_enabled": schema.BoolAttribute{Optional: true, Computed: true, Description: "Notify on scheduled maintenance and updates. Defaults to enabled on creation. Omit to keep the current setting. Explicit changes on creation require a follow-up update."},
		},
	}
}
