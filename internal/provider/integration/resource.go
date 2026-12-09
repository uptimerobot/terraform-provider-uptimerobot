package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/provider/apiretry"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/provider/maputil"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/provider/providerclient"
)

var webhookHeaderNameRegexp = regexp.MustCompile(`^[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]+$`)

// convertNotificationsForToString converts integer to API string format.
func convertNotificationsForToString(value int64) string {
	switch value {
	case 1:
		return "UpAndDown"
	case 2:
		return "Down"
	case 3:
		return "Up"
	case 4:
		return "None"
	default:
		return "UpAndDown"
	}
}

// convertNotificationsForFromString converts API string format to integer.
func convertNotificationsForFromString(value string) int64 {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "upanddown":
		return 1
	case "down":
		return 2
	case "up":
		return 3
	case "none":
		return 4
	default:
		return 1
	}
}

// webhookConfig represents the webhook configuration stored in customValue.
type webhookConfig struct {
	PostValue json.RawMessage `json:"postValue,omitempty"`
	SendJSON  json.RawMessage `json:"sendJSON,omitempty"`
	SendQuery json.RawMessage `json:"sendQuery,omitempty"`
	SendPost  json.RawMessage `json:"sendPost,omitempty"`
}

type integrationSettleExpectations struct {
	name                   string
	customHeaders          *map[string]string
	enableNotificationsFor string
	sslExpirationReminder  *bool
}

func (e integrationSettleExpectations) matches(integration *client.Integration) bool {
	if integration == nil {
		return false
	}
	if e.name != "" && integration.Name != e.name {
		return false
	}
	if e.customHeaders != nil && !maputil.EqualStringMap(integration.CustomHeaders, *e.customHeaders) {
		return false
	}
	if e.enableNotificationsFor != "" &&
		!strings.EqualFold(strings.TrimSpace(integration.EnableNotificationsFor), e.enableNotificationsFor) {
		return false
	}
	return e.sslExpirationReminder == nil || integration.SSLExpirationReminder == *e.sslExpirationReminder
}

func integrationSettingsMatch(integration *client.Integration, enableNotificationsFor string, sslExpirationReminder bool) bool {
	return integrationSettleExpectations{
		enableNotificationsFor: enableNotificationsFor,
		sslExpirationReminder:  &sslExpirationReminder,
	}.matches(integration)
}

// waitIntegrationSettled polls integration until expected values are visible
// in repeated reads. This reduces stale read-after-write drift.
func (r *integrationResource) waitIntegrationSettled(
	ctx context.Context,
	id int64,
	expected integrationSettleExpectations,
	timeout time.Duration,
) (*client.Integration, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 0 && rem < timeout {
			timeout = rem
		}
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var last *client.Integration
	backoff := 500 * time.Millisecond
	const maxBackoff = 3 * time.Second
	const requiredConsecutiveMatches = 4
	consecutiveMatches := 0

	for {
		integration, err := r.client.GetIntegration(ctx, id)
		if err == nil {
			last = integration
			if expected.matches(integration) {
				consecutiveMatches++
				if consecutiveMatches >= requiredConsecutiveMatches {
					return integration, nil
				}
			} else {
				consecutiveMatches = 0
			}
		} else {
			consecutiveMatches = 0
		}

		select {
		case <-ctx.Done():
			if last != nil {
				return last, fmt.Errorf(
					"timeout waiting for integration to settle; last name=%q custom_header_count=%d enable_notifications_for=%q ssl_expiration_reminder=%t: %w",
					last.Name,
					len(last.CustomHeaders),
					last.EnableNotificationsFor,
					last.SSLExpirationReminder,
					ctx.Err(),
				)
			}
			return nil, fmt.Errorf("timeout waiting for integration to settle: %w", ctx.Err())
		case <-time.After(backoff):
		}

		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

func (r *integrationResource) updateIntegrationWithRetry(
	ctx context.Context,
	id int64,
	req *client.UpdateIntegrationRequest,
) (*client.Integration, error) {
	backoffs := []time.Duration{
		500 * time.Millisecond, 1 * time.Second, 2 * time.Second, 3 * time.Second, 5 * time.Second,
	}

	var updated *client.Integration
	var err error
	for i := 0; i < len(backoffs); i++ {
		updated, err = r.client.UpdateIntegration(ctx, id, req)
		if err == nil {
			return updated, nil
		}
		if !apiretry.IsTempServerErr(err) || i == len(backoffs)-1 {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoffs[i]):
		}
	}

	return nil, err
}

func rollbackIntegrationAfterCreateFailure(
	ctx context.Context,
	apiClient *client.Client,
	id int64,
	cause error,
	diags interface{ AddError(string, string) },
) {
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()

	rollbackErr := apiClient.DeleteIntegration(rollbackCtx, id)
	if rollbackErr != nil {
		diags.AddError(
			"Error finalizing integration after create",
			fmt.Sprintf("The integration was created (id=%d), reconciliation failed, and rollback delete also failed: reconciliation=%v rollback=%v", id, cause, rollbackErr),
		)
		return
	}

	if waitErr := apiClient.WaitIntegrationDeleted(rollbackCtx, id, 30*time.Second); waitErr != nil {
		diags.AddError(
			"Error finalizing integration after create",
			fmt.Sprintf("The integration was created (id=%d), reconciliation failed, rollback delete was requested, but deletion was not confirmed: reconciliation=%v rollback_wait=%v", id, cause, waitErr),
		)
		return
	}

	diags.AddError(
		"Error finalizing integration after create",
		"The integration was created but its settings could not be reconciled; the provider rolled it back by deleting it: "+cause.Error(),
	)
}

// jsonEquivalentPlanModifier is a custom plan modifier that ignores JSON formatting differences.
type jsonEquivalentPlanModifier struct{}

func (m jsonEquivalentPlanModifier) Description(context.Context) string {
	return "Ignores JSON formatting differences"
}

func (m jsonEquivalentPlanModifier) MarkdownDescription(context.Context) string {
	return "Ignores JSON formatting differences"
}

func (m jsonEquivalentPlanModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	// If either value is null or unknown, use default behavior
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		return
	}

	configValue := req.ConfigValue.ValueString()
	stateValue := req.StateValue.ValueString()

	// If both are empty, they're equal
	if configValue == "" && stateValue == "" {
		return
	}

	// Try to parse both as JSON and compare the parsed objects
	var configObj, stateObj interface{}
	configErr := json.Unmarshal([]byte(configValue), &configObj)
	stateErr := json.Unmarshal([]byte(stateValue), &stateObj)

	// If both parse successfully and are equal, keep the state value
	if configErr == nil && stateErr == nil && reflect.DeepEqual(configObj, stateObj) {
		resp.PlanValue = req.StateValue
		return
	}

	// Otherwise, use default behavior
}

// parseWebhookConfig parses webhook configuration from the customValue JSON.
func parseWebhookConfig(customValue string) (*webhookConfig, error) {
	if customValue == "" {
		return &webhookConfig{}, nil
	}

	var config webhookConfig
	if err := json.Unmarshal([]byte(customValue), &config); err != nil {
		return nil, err
	}

	return &config, nil
}

// webhookStateFields represents the parsed webhook fields for the state.
type webhookStateFields struct {
	SendAsJSON           types.Bool
	SendAsQueryString    types.Bool
	SendAsPostParameters types.Bool
	PostValue            types.String
	CustomValue          types.String
	SendAsJSONKnown      bool
	SendAsQueryKnown     bool
	SendAsPostKnown      bool
	PostValueKnown       bool
}

// parseWebhookStateFields parses webhook configuration and returns the state fields.
func parseWebhookStateFields(customValue string) (*webhookStateFields, error) {
	// Parse webhook configuration from customValue JSON
	webhookConfig, err := parseWebhookConfig(customValue)
	if err != nil {
		return nil, fmt.Errorf("could not parse webhook configuration from API response: %w", err)
	}

	sendAsJSON, sendAsJSONKnown, err := webhookFlagFromRaw(webhookConfig.SendJSON)
	if err != nil {
		return nil, fmt.Errorf("could not parse sendJSON from webhook configuration: %w", err)
	}
	sendAsQuery, sendAsQueryKnown, err := webhookFlagFromRaw(webhookConfig.SendQuery)
	if err != nil {
		return nil, fmt.Errorf("could not parse sendQuery from webhook configuration: %w", err)
	}
	sendAsPost, sendAsPostKnown, err := webhookFlagFromRaw(webhookConfig.SendPost)
	if err != nil {
		return nil, fmt.Errorf("could not parse sendPost from webhook configuration: %w", err)
	}
	postValue, postValueKnown, err := webhookPostValueFromRaw(webhookConfig.PostValue)
	if err != nil {
		return nil, fmt.Errorf("could not parse postValue from webhook configuration: %w", err)
	}

	fields := &webhookStateFields{
		SendAsJSON:           sendAsJSON,
		SendAsQueryString:    sendAsQuery,
		SendAsPostParameters: sendAsPost,
		PostValue:            postValue,
		CustomValue:          types.StringNull(), // Webhook integrations don't use custom_value
		SendAsJSONKnown:      sendAsJSONKnown,
		SendAsQueryKnown:     sendAsQueryKnown,
		SendAsPostKnown:      sendAsPostKnown,
		PostValueKnown:       postValueKnown,
	}

	return fields, nil
}

func webhookFlagFromRaw(raw json.RawMessage) (types.Bool, bool, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return types.BoolValue(false), false, nil
	}

	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return types.BoolValue(b), true, nil
	}

	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "1", "true":
			return types.BoolValue(true), true, nil
		case "0", "false", "":
			return types.BoolValue(false), true, nil
		default:
			return types.BoolValue(false), true, fmt.Errorf("unsupported boolean value %q", s)
		}
	}

	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		switch n {
		case 1:
			return types.BoolValue(true), true, nil
		case 0:
			return types.BoolValue(false), true, nil
		default:
			return types.BoolValue(false), true, fmt.Errorf("unsupported boolean value %d", n)
		}
	}

	return types.BoolValue(false), true, fmt.Errorf("unsupported boolean JSON %s", string(raw))
}

func webhookPostValueFromRaw(raw json.RawMessage) (types.String, bool, error) {
	if len(raw) == 0 {
		return types.StringNull(), false, nil
	}
	if string(raw) == "null" {
		return types.StringNull(), true, nil
	}

	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return normalizeWebhookPostValueString(s)
	}

	var v interface{}
	if err := json.Unmarshal(raw, &v); err != nil {
		return types.StringNull(), true, err
	}

	normalized, err := json.Marshal(v)
	if err != nil {
		return types.StringNull(), true, err
	}
	return types.StringValue(string(normalized)), true, nil
}

func normalizeWebhookPostValueString(value string) (types.String, bool, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return types.StringNull(), true, nil
	}

	var v interface{}
	if err := json.Unmarshal([]byte(trimmed), &v); err == nil {
		normalized, err := json.Marshal(v)
		if err != nil {
			return types.StringNull(), true, err
		}
		return types.StringValue(string(normalized)), true, nil
	}

	return types.StringValue(value), true, nil
}

func webhookDeliveryFlag(value types.Bool) *bool {
	if value.IsUnknown() {
		return nil
	}
	return value.ValueBoolPointer()
}

func webhookBoolState(parsed types.Bool, known bool, prev types.Bool, topLevel *bool) types.Bool {
	if known {
		return parsed
	}
	if topLevel != nil {
		return types.BoolValue(*topLevel)
	}
	if !prev.IsNull() && !prev.IsUnknown() {
		return prev
	}
	return types.BoolValue(false)
}

func webhookPostValueState(parsed types.String, known bool, prev types.String, topLevel string) (types.String, error) {
	if known {
		return parsed, nil
	}
	if strings.TrimSpace(topLevel) != "" {
		value, _, err := normalizeWebhookPostValueString(topLevel)
		return value, err
	}
	if !prev.IsNull() && !prev.IsUnknown() {
		return prev, nil
	}
	return types.StringNull(), nil
}

func expandWebhookCustomHeaders(ctx context.Context, integrationType string, attr types.Map) (*map[string]string, diag.Diagnostics) {
	var diags diag.Diagnostics
	if attr.IsNull() || attr.IsUnknown() {
		return nil, diags
	}

	if strings.ToLower(strings.TrimSpace(integrationType)) != "webhook" {
		diags.AddError(
			"Invalid custom_headers for integration type",
			"`custom_headers` is only valid when type = \"webhook\".",
		)
		return nil, diags
	}

	headers, d := maputil.StringMapFromAttrPreserveEmpty(ctx, attr)
	diags.Append(d...)
	if diags.HasError() {
		return nil, diags
	}

	if err := validateWebhookCustomHeaders(headers); err != nil {
		diags.AddError("Invalid custom_headers", err.Error())
		return nil, diags
	}

	return &headers, diags
}

func validateWebhookCustomHeaders(headers map[string]string) error {
	seen := make(map[string]string, len(headers))
	for name := range headers {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return fmt.Errorf("header names must not be empty")
		}
		if trimmed != name {
			return fmt.Errorf("header name %q must not contain leading or trailing whitespace", name)
		}
		if !webhookHeaderNameRegexp.MatchString(name) {
			return fmt.Errorf("header name %q must be a valid HTTP field name", name)
		}
		folded := strings.ToLower(name)
		if previous, exists := seen[folded]; exists {
			return fmt.Errorf("header names %q and %q differ only by case", previous, name)
		}
		seen[folded] = name
	}
	return nil
}

func webhookCustomHeadersState(ctx context.Context, prev types.Map, api map[string]string) (types.Map, diag.Diagnostics) {
	if api != nil {
		return types.MapValueFrom(ctx, types.StringType, api)
	}
	if !prev.IsNull() && !prev.IsUnknown() {
		return prev, nil
	}
	return types.MapNull(types.StringType), nil
}

// Ensure the implementation satisfies the expected interfaces.
var (
	_ resource.Resource                = &integrationResource{}
	_ resource.ResourceWithConfigure   = &integrationResource{}
	_ resource.ResourceWithImportState = &integrationResource{}
)

// NewResource returns the integration resource.
func NewResource() resource.Resource {
	return &integrationResource{}
}

// integrationResource is the resource implementation.
type integrationResource struct {
	client *client.Client
}

// integrationResourceModel maps the resource schema data.
type integrationResourceModel struct {
	ID                     types.String `tfsdk:"id"`
	Name                   types.String `tfsdk:"name"`
	Type                   types.String `tfsdk:"type"`
	Value                  types.String `tfsdk:"value"`
	CustomValue            types.String `tfsdk:"custom_value"`
	EnableNotificationsFor types.Int64  `tfsdk:"enable_notifications_for"`
	SSLExpirationReminder  types.Bool   `tfsdk:"ssl_expiration_reminder"`
	SendAsJSON             types.Bool   `tfsdk:"send_as_json"`
	SendAsQueryString      types.Bool   `tfsdk:"send_as_query_string"`
	SendAsPostParameters   types.Bool   `tfsdk:"send_as_post_parameters"`
	PostValue              types.String `tfsdk:"post_value"`
	CustomHeaders          types.Map    `tfsdk:"custom_headers"`
	Priority               types.String `tfsdk:"priority"`
	Location               types.String `tfsdk:"location"`
	AutoResolve            types.Bool   `tfsdk:"auto_resolve"`
}

// Configure adds the provider configured client to the resource.
func (r *integrationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = providerclient.FromResourceConfigure(req, resp)
}

// Metadata returns the resource type name.
func (r *integrationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_integration"
}

// Schema defines the schema for the resource.
func (r *integrationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages an integration in UptimeRobot.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The ID of this integration.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The name of the integration.",
			},
			"type": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The type of the integration (" + strings.Join(AllIntegrationTypes(), ", ") + ").",
				Validators: []validator.String{
					stringvalidator.OneOf(AllIntegrationTypes()...),
				},
			},
			"value": schema.StringAttribute{
				Required:            true,
				Sensitive:           true,
				MarkdownDescription: "The value for the integration (e.g. webhook URL).",
			},
			"custom_value": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The custom value for the integration. Only valid for slack (#channel), telegram (chat_id), and pushover (device name). Not used for webhook integrations (webhook settings are stored in dedicated fields).",
			},
			"enable_notifications_for": schema.Int64Attribute{
				Required:            true,
				MarkdownDescription: "Enable notifications for specific events (1 for up and down, 2 for down only, 3 for up only, 4 for none).",
				Validators: []validator.Int64{
					int64validator.Between(1, 4),
				},
			},
			"ssl_expiration_reminder": schema.BoolAttribute{
				Required:            true,
				MarkdownDescription: "Whether to enable SSL expiration reminders.",
			},
			"send_as_json": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Whether to send the webhook payload as JSON. Only valid for webhook integrations.",
			},
			"send_as_query_string": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Whether to send the webhook payload as query string. Only valid for webhook integrations. Set `false` to disable this option. Omit it or set it to `null` to leave it out of API requests.",
			},
			"send_as_post_parameters": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Whether to send the webhook payload as POST parameters. Only valid for webhook integrations. Set `false` to disable this option. Omit it or set it to `null` to leave it out of API requests.",
			},
			"post_value": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The POST value to send with the webhook. Only valid for webhook integrations.",
				PlanModifiers: []planmodifier.String{
					jsonEquivalentPlanModifier{},
				},
			},
			"custom_headers": schema.MapAttribute{
				Optional:            true,
				Computed:            true,
				Sensitive:           true,
				ElementType:         types.StringType,
				MarkdownDescription: "Custom HTTP headers to send with webhook notifications. Only valid for webhook integrations. Set `{}` to clear managed custom headers.",
				Validators: []validator.Map{
					mapvalidator.KeysAre(
						stringvalidator.LengthAtLeast(1),
						stringvalidator.RegexMatches(webhookHeaderNameRegexp, "must be a valid HTTP field name"),
					),
				},
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.UseStateForUnknown(),
				},
			},
			"priority": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Pushover priority (Lowest, Low, Normal, High, Emergency).",
				Validators: []validator.String{
					stringvalidator.OneOf("Lowest", "Low", "Normal", "High", "Emergency"),
				},
			},
			"location": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "PagerDuty service region. One of: `us`, `eu`.",
				Validators: []validator.String{
					stringvalidator.OneOf("us", "eu"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"auto_resolve": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "PagerDuty: auto-resolve incidents after up event.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

// Create creates the resource and sets the initial Terraform state.
func (r *integrationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	// Retrieve values from plan
	var plan integrationResourceModel
	diags := req.Plan.Get(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	var config integrationResourceModel
	diags = req.Config.Get(ctx, &config)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Create new integration with the new API format
	integrationTypeAPI := TransformIntegrationTypeToAPI(plan.Type.ValueString())

	var integrationData interface{}

	t := strings.ToLower(plan.Type.ValueString())
	if t != "pushover" && !plan.Priority.IsNull() && !plan.Priority.IsUnknown() && plan.Priority.ValueString() != "" {
		resp.Diagnostics.AddWarning(
			"Ignoring priority for non-pushover integration",
			"The 'priority' attribute only applies when type = 'pushover'. The provided value will be ignored.",
		)
	}

	if t != "pagerduty" {
		if !config.Location.IsNull() && !config.Location.IsUnknown() && config.Location.ValueString() != "" {
			resp.Diagnostics.AddWarning(
				"Ignoring `location` for non-PagerDuty integration",
				"The 'location' attribute only applies when type = 'pagerduty'. The provided value will be ignored.",
			)
		}
		if !config.AutoResolve.IsNull() && !config.AutoResolve.IsUnknown() {
			resp.Diagnostics.AddWarning(
				"Ignoring `auto_resolve` for non-PagerDuty integration",
				"The 'auto_resolve' attribute only applies when type = 'pagerduty'. The provided value will be ignored.",
			)
		}
	}

	customHeaders, diags := expandWebhookCustomHeaders(ctx, t, config.CustomHeaders)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	switch t {
	case "slack":
		integrationData = &client.SlackIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			WebhookURL:             plan.Value.ValueString(),
			CustomValue:            plan.CustomValue.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "msteams":
		integrationData = &client.MSTeamsIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			WebhookURL:             plan.Value.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "googlechat":
		integrationData = &client.GoogleChatIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			RoomURL:                plan.Value.ValueString(),
			CustomMessage:          plan.CustomValue.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "discord":
		integrationData = &client.DiscordIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			WebhookURL:             plan.Value.ValueString(),
			CustomValue:            plan.CustomValue.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "webhook":
		integrationData = &client.WebhookIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			URLToNotify:            plan.Value.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
			PostValue:              plan.PostValue.ValueString(),
			SendAsQueryString:      webhookDeliveryFlag(plan.SendAsQueryString),
			SendAsJSON:             plan.SendAsJSON.ValueBool(),
			SendAsPostParameters:   webhookDeliveryFlag(plan.SendAsPostParameters),
			CustomHeaders:          customHeaders,
		}
	case "zapier":
		integrationData = &client.ZapierIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			HookURL:                plan.Value.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "pushbullet":
		integrationData = &client.PushbulletIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			AccessToken:            plan.Value.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "mattermost":
		var cv *string
		if !plan.CustomValue.IsNull() && !plan.CustomValue.IsUnknown() {
			v := plan.CustomValue.ValueString() // may be "" to clear
			cv = &v
		}

		integrationData = &client.MattermostIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			WebhookURL:             plan.Value.ValueString(),
			CustomValue:            cv, // nil omit, "" clear, "text" set
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "splunk":
		integrationData = &client.SplunkIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			URLToNotify:            plan.Value.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "telegram":
		integrationData = &client.TelegramIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			CustomValue:            plan.CustomValue.ValueString(), // chat ID
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "pushover":
		var prio string
		if !plan.Priority.IsNull() && !plan.Priority.IsUnknown() {
			prio = plan.Priority.ValueString()
		}
		integrationData = &client.PushoverIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			UserKey:                plan.Value.ValueString(),
			Priority:               prio,
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "pagerduty":
		// guard for key length
		if len(plan.Value.ValueString()) < 32 {
			resp.Diagnostics.AddError(
				"Invalid PagerDuty integration key",
				"The `value` for PagerDuty must be at least 32 characters.",
			)
			return
		}

		var loc *string
		if !plan.Location.IsNull() && !plan.Location.IsUnknown() {
			v := strings.ToLower(plan.Location.ValueString())
			loc = &v
		}

		var ar *bool
		if !plan.AutoResolve.IsNull() && !plan.AutoResolve.IsUnknown() {
			b := plan.AutoResolve.ValueBool()
			ar = &b
		}

		integrationData = &client.PagerDutyIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			IntegrationKey:         plan.Value.ValueString(),
			Location:               loc,
			AutoResolve:            ar,
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	default:
		// For other integration types, use a generic structure
		integrationData = map[string]interface{}{
			"friendlyName":           plan.Name.ValueString(),
			"value":                  plan.Value.ValueString(),
			"customValue":            plan.CustomValue.ValueString(),
			"enableNotificationsFor": convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			"sslExpirationReminder":  plan.SSLExpirationReminder.ValueBool(),
		}
	}

	integration := &client.CreateIntegrationRequest{
		Type: integrationTypeAPI,
		Data: integrationData,
	}

	unlockCreate, lockErr := lockIntegrationCreate(ctx, integrationCreateLockKey(integrationTypeAPI, plan.Value.ValueString()))
	if lockErr != nil {
		resp.Diagnostics.AddError("Create cancelled", lockErr.Error())
		return
	}
	defer unlockCreate()

	var newIntegration *client.Integration
	backoffs := []time.Duration{
		500 * time.Millisecond, 1 * time.Second, 2 * time.Second, 3 * time.Second, 5 * time.Second,
	}
	var err error
	for i := 0; i < len(backoffs); i++ {
		newIntegration, err = r.client.CreateIntegration(ctx, integration)
		if err == nil {
			break
		}
		if !apiretry.IsTempServerErr(err) || i == len(backoffs)-1 {
			break
		}
		select {
		case <-ctx.Done():
			resp.Diagnostics.AddError("Create cancelled", ctx.Err().Error())
			return
		case <-time.After(backoffs[i]):
		}
	}
	if err != nil {
		if apiErr, ok := client.AsAPIError(err); ok && apiErr.StatusCode == http.StatusConflict {
			msg := strings.TrimSpace(apiErr.Message)
			if msg == "" {
				msg = "UptimeRobot reported the integration already exists"
			}
			msg = strings.TrimSuffix(msg, ".")
			if apiErr.Code != "" {
				msg = fmt.Sprintf("%s (code %s)", msg, apiErr.Code)
			}
			resp.Diagnostics.AddError(
				"Integration already exists",
				msg+". Import the existing integration or change the configuration to create a new one.",
			)
			return
		}
		resp.Diagnostics.AddError(
			"Error creating integration",
			"Could not create integration, unexpected error: "+err.Error(),
		)
		return
	}

	expectedNotifications := convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64())
	expectedSSLExpirationReminder := plan.SSLExpirationReminder.ValueBool()
	settingsCorrected := false
	if !integrationSettingsMatch(newIntegration, expectedNotifications, expectedSSLExpirationReminder) {
		updated, updateErr := r.updateIntegrationWithRetry(ctx, newIntegration.ID, &client.UpdateIntegrationRequest{
			Type: integrationTypeAPI,
			Data: integrationData,
		})
		if updateErr != nil {
			rollbackIntegrationAfterCreateFailure(ctx, r.client, newIntegration.ID, updateErr, &resp.Diagnostics)
			return
		}
		if updated != nil {
			newIntegration = updated
		}
		settingsCorrected = true
	}

	if settingsCorrected || (t == "webhook" && customHeaders != nil) {
		settled, settleErr := r.waitIntegrationSettled(ctx, newIntegration.ID, integrationSettleExpectations{
			name:                   plan.Name.ValueString(),
			customHeaders:          customHeaders,
			enableNotificationsFor: expectedNotifications,
			sslExpirationReminder:  &expectedSSLExpirationReminder,
		}, 90*time.Second)
		if settleErr != nil {
			rollbackIntegrationAfterCreateFailure(ctx, r.client, newIntegration.ID, settleErr, &resp.Diagnostics)
			return
		}
		if settled != nil {
			newIntegration = settled
		}
	}

	// Map response body to schema and populate Computed attribute values
	plan.ID = types.StringValue(strconv.FormatInt(newIntegration.ID, 10))
	plan.EnableNotificationsFor = types.Int64Value(convertNotificationsForFromString(newIntegration.EnableNotificationsFor))
	plan.SSLExpirationReminder = types.BoolValue(newIntegration.SSLExpirationReminder)
	if t == "webhook" {
		if plan.CustomHeaders.IsNull() || plan.CustomHeaders.IsUnknown() {
			customHeadersState, diags := webhookCustomHeadersState(ctx, plan.CustomHeaders, newIntegration.CustomHeaders)
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
			plan.CustomHeaders = customHeadersState
		}
	} else {
		plan.CustomHeaders = types.MapNull(types.StringType)
	}

	// Set state to fully populated data
	diags = resp.State.Set(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
}

// Read refreshes the Terraform state with the latest data.
func (r *integrationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	// Get current state
	var state integrationResourceModel
	diags := req.State.Get(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	prev := state

	// Get integration from API
	id, err := strconv.ParseInt(state.ID.ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error parsing integration ID",
			"Could not parse integration ID "+state.ID.String()+": "+err.Error(),
		)
		return
	}

	// integration, err := r.client.GetIntegration(ctx, id)
	// if client.IsNotFound(err) {
	// 	resp.State.RemoveResource(ctx)
	// 	return
	// }
	// if err != nil {
	// 	resp.Diagnostics.AddError(
	// 		"Error reading integration",
	// 		"Could not read integration ID "+state.ID.String()+": "+err.Error(),
	// 	)
	// 	return
	// }

	// Retry GetIntegration on transient 5xx errors to mitigate flaky API errors.
	var integration *client.Integration
	backoffs := []time.Duration{
		500 * time.Millisecond, 1 * time.Second, 2 * time.Second, 3 * time.Second, 5 * time.Second,
	}

	for i := 0; i < len(backoffs); i++ {
		integration, err = r.client.GetIntegration(ctx, id)
		if err == nil {
			break
		}
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		if apiretry.IsTempServerErr(err) {
			// final attempt -> degrade gracefully: keep prior state to let plan proceed
			if i == len(backoffs)-1 {
				resp.Diagnostics.AddWarning(
					"Temporary API error while reading integration",
					fmt.Sprintf("GET /integrations/%d returned 5xx after %d retries; keeping previous state for this plan. Error: %v", id, len(backoffs), err),
				)
				// do NOT modify resp.State; leaving it intact preserves prior state
				return
			}
			select {
			case <-ctx.Done():
				resp.Diagnostics.AddError("Read cancelled", ctx.Err().Error())
				return
			case <-time.After(backoffs[i]):
			}
			continue
		}

		// non-retryable error
		resp.Diagnostics.AddError(
			"Error reading integration",
			"Could not read integration ID "+state.ID.String()+": "+err.Error(),
		)
		return
	}

	if !state.Name.IsNull() && !state.Name.IsUnknown() {
		expectedName := state.Name.ValueString()
		if expectedName != "" && integration.Name != expectedName {
			if settled, err := r.waitIntegrationSettled(ctx, id, integrationSettleExpectations{name: expectedName}, 60*time.Second); err == nil && settled != nil {
				integration = settled
			} else if settled != nil {
				integration = settled
			}
		}
	}

	// Map response body to schema and populate Computed attribute values
	state.Name = types.StringValue(integration.Name)
	state.Type = types.StringValue(TransformIntegrationTypeFromAPI(integration.Type))
	intType := TransformIntegrationTypeFromAPI(integration.Type)

	if integrationEchoesValueFromAPI(intType) {
		if integration.WebhookURL != "" {
			state.Value = types.StringValue(integration.WebhookURL)
		} else if strings.TrimSpace(integration.Value) != "" {
			state.Value = types.StringValue(integration.Value)
		} else {
			state.Value = types.StringNull() // normalize empty. null on read
		}
	}

	// Handle integration-specific fields based on type
	switch TransformIntegrationTypeFromAPI(integration.Type) {
	case "webhook":
		// Parse webhook configuration using helper function
		webhookFields, err := parseWebhookStateFields(integration.CustomValue)
		if err != nil {
			resp.Diagnostics.AddError(
				"Error parsing webhook configuration",
				err.Error(),
			)
			return
		}

		// Set webhook-specific fields from parsed config
		state.SendAsJSON = webhookBoolState(webhookFields.SendAsJSON, webhookFields.SendAsJSONKnown, prev.SendAsJSON, integration.SendAsJSON)
		// Import starts with only an ID. On later reads, keep unmanaged delivery flags null.
		importing := prev.Type.IsNull()
		if importing || !prev.SendAsQueryString.IsNull() {
			state.SendAsQueryString = webhookBoolState(webhookFields.SendAsQueryString, webhookFields.SendAsQueryKnown, prev.SendAsQueryString, integration.SendAsQueryString)
		}
		if importing || !prev.SendAsPostParameters.IsNull() {
			state.SendAsPostParameters = webhookBoolState(webhookFields.SendAsPostParameters, webhookFields.SendAsPostKnown, prev.SendAsPostParameters, integration.SendAsPostParameters)
		}
		postValue, err := webhookPostValueState(webhookFields.PostValue, webhookFields.PostValueKnown, prev.PostValue, integration.PostValue)
		if err != nil {
			resp.Diagnostics.AddError(
				"Error parsing webhook configuration",
				err.Error(),
			)
			return
		}
		state.PostValue = postValue
		state.CustomValue = webhookFields.CustomValue

		if !prev.CustomHeaders.IsNull() && !prev.CustomHeaders.IsUnknown() {
			expectedHeaders, headerDiags := maputil.StringMapFromAttrPreserveEmpty(ctx, prev.CustomHeaders)
			resp.Diagnostics.Append(headerDiags...)
			if resp.Diagnostics.HasError() {
				return
			}
			if !maputil.EqualStringMap(integration.CustomHeaders, expectedHeaders) {
				expectedName := ""
				if !prev.Name.IsNull() && !prev.Name.IsUnknown() {
					expectedName = prev.Name.ValueString()
				}
				if settled, err := r.waitIntegrationSettled(ctx, id, integrationSettleExpectations{
					name:          expectedName,
					customHeaders: &expectedHeaders,
				}, 60*time.Second); err == nil && settled != nil {
					integration = settled
				} else if settled != nil {
					integration = settled
				}
			}
		}

		customHeaders, diags := webhookCustomHeadersState(ctx, prev.CustomHeaders, integration.CustomHeaders)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		state.CustomHeaders = customHeaders

		state.Priority = types.StringNull()
		state.Location = types.StringNull()
		state.AutoResolve = types.BoolNull()

	case "mattermost":
		// For Mattermost, keep "" as "" (do NOT normalize to null) to avoid perpetual diffs after clear.
		state.CustomValue = types.StringValue(integration.CustomValue) // may be ""

		state.SendAsJSON = types.BoolNull()
		state.SendAsQueryString = types.BoolNull()
		state.SendAsPostParameters = types.BoolNull()
		state.PostValue = types.StringNull()
		state.CustomHeaders = types.MapNull(types.StringType)
		state.Priority = types.StringNull()
		state.Location = types.StringNull()
		state.AutoResolve = types.BoolNull()

	case "pushover":
		if !state.Priority.IsNull() && !state.Priority.IsUnknown() {
			if strings.TrimSpace(integration.Priority) == "" {
				state.Priority = types.StringNull()
			} else {
				state.Priority = types.StringValue(integration.Priority)
			}
		} else {
			state.Priority = types.StringNull()
		}

		state.SendAsJSON = types.BoolNull()
		state.SendAsQueryString = types.BoolNull()
		state.SendAsPostParameters = types.BoolNull()
		state.PostValue = types.StringNull()
		state.CustomHeaders = types.MapNull(types.StringType)
		state.Location = types.StringNull()
		state.AutoResolve = types.BoolNull()

	case "pagerduty":
		if location, ok := pagerDutyLocationFromAPI(integration); ok {
			state.Location = stickyStringPreferPrevOnMismatch(prev.Location, location, strings.ToLower)
		} else {
			state.Location = stickyString(prev.Location, "", strings.ToLower)
		}

		if autoResolve, ok := pagerDutyAutoResolveFromAPI(integration); ok {
			state.AutoResolve = stickyBool(prev.AutoResolve, autoResolve, false)
		} else {
			state.AutoResolve = stickyBool(prev.AutoResolve, false, false)
		}

		state.Priority = types.StringNull()
		state.SendAsJSON = types.BoolNull()
		state.SendAsQueryString = types.BoolNull()
		state.SendAsPostParameters = types.BoolNull()
		state.PostValue = types.StringNull()
		state.CustomHeaders = types.MapNull(types.StringType)

	default:
		// For non-webhook integrations, normalize empty to null to avoid perpetual diffs
		if strings.TrimSpace(integration.CustomValue) == "" {
			state.CustomValue = types.StringNull()
		} else {
			state.CustomValue = types.StringValue(integration.CustomValue)
		}

		// Set webhook-specific fields to null for non-webhook integrations
		state.SendAsJSON = types.BoolNull()
		state.SendAsQueryString = types.BoolNull()
		state.SendAsPostParameters = types.BoolNull()
		state.PostValue = types.StringNull()
		state.CustomHeaders = types.MapNull(types.StringType)
		state.Priority = types.StringNull()
		state.Location = types.StringNull()
		state.AutoResolve = types.BoolNull()
	}

	state.SSLExpirationReminder = types.BoolValue(integration.SSLExpirationReminder)
	state.EnableNotificationsFor = stickyEF(prev.EnableNotificationsFor, integration.EnableNotificationsFor)

	// Set refreshed state
	diags = resp.State.Set(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
}

// Update updates the resource and sets the updated Terraform state on success.
func (r *integrationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Retrieve values from plan
	var plan integrationResourceModel
	diags := req.Plan.Get(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	var config integrationResourceModel
	diags = req.Config.Get(ctx, &config)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	id, err := strconv.ParseInt(plan.ID.ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error parsing integration ID",
			"Could not parse integration ID "+plan.ID.String()+": "+err.Error(),
		)
		return
	}

	// Create update request with same structure as create request
	integrationTypeAPI := TransformIntegrationTypeToAPI(plan.Type.ValueString())

	var integrationData interface{}

	t := strings.ToLower(plan.Type.ValueString())
	if t != "pushover" && !plan.Priority.IsNull() && !plan.Priority.IsUnknown() && plan.Priority.ValueString() != "" {
		resp.Diagnostics.AddWarning(
			"Ignoring priority for non-pushover integration",
			"The 'priority' attribute only applies when type = 'pushover'. The provided value will be ignored.",
		)
	}

	if t != "pagerduty" {
		if !config.Location.IsNull() && !config.Location.IsUnknown() && config.Location.ValueString() != "" {
			resp.Diagnostics.AddWarning(
				"Ignoring `location` for non-PagerDuty integration",
				"The 'location' attribute only applies when type = 'pagerduty'. The provided value will be ignored.",
			)
		}
		if !config.AutoResolve.IsNull() && !config.AutoResolve.IsUnknown() {
			resp.Diagnostics.AddWarning(
				"Ignoring `auto_resolve` for non-PagerDuty integration",
				"The 'auto_resolve' attribute only applies when type = 'pagerduty'. The provided value will be ignored.",
			)
		}
	}

	customHeaders, diags := expandWebhookCustomHeaders(ctx, t, config.CustomHeaders)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	switch t {
	case "slack":
		integrationData = &client.SlackIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			WebhookURL:             plan.Value.ValueString(),
			CustomValue:            plan.CustomValue.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "msteams":
		integrationData = &client.MSTeamsIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			WebhookURL:             plan.Value.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}

	case "googlechat":
		integrationData = &client.GoogleChatIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			RoomURL:                plan.Value.ValueString(),
			CustomMessage:          plan.CustomValue.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "discord":
		integrationData = &client.DiscordIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			WebhookURL:             plan.Value.ValueString(),
			CustomValue:            plan.CustomValue.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "webhook":
		integrationData = &client.WebhookIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			URLToNotify:            plan.Value.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
			PostValue:              plan.PostValue.ValueString(),
			SendAsQueryString:      webhookDeliveryFlag(plan.SendAsQueryString),
			SendAsJSON:             plan.SendAsJSON.ValueBool(),
			SendAsPostParameters:   webhookDeliveryFlag(plan.SendAsPostParameters),
			CustomHeaders:          customHeaders,
		}
	case "zapier":
		integrationData = &client.ZapierIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			HookURL:                plan.Value.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "pushbullet":
		integrationData = &client.PushbulletIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			AccessToken:            plan.Value.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "mattermost":
		var cv *string
		if !plan.CustomValue.IsNull() && !plan.CustomValue.IsUnknown() {
			v := plan.CustomValue.ValueString() // may be "" to clear
			cv = &v
		}

		integrationData = &client.MattermostIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			WebhookURL:             plan.Value.ValueString(),
			CustomValue:            cv, // nil omit, "" clear, "text" set
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "splunk":
		integrationData = &client.SplunkIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			URLToNotify:            plan.Value.ValueString(),
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "telegram":
		integrationData = &client.TelegramIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			CustomValue:            plan.CustomValue.ValueString(), // chat ID
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "pushover":
		var prio string
		if !plan.Priority.IsNull() && !plan.Priority.IsUnknown() {
			prio = plan.Priority.ValueString()
		}
		integrationData = &client.PushoverIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			UserKey:                plan.Value.ValueString(),
			Priority:               prio,
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	case "pagerduty":
		// guard for key length
		if len(plan.Value.ValueString()) < 32 {
			resp.Diagnostics.AddError(
				"Invalid PagerDuty integration key",
				"The `value` for PagerDuty must be at least 32 characters.",
			)
			return
		}

		var loc *string
		if !plan.Location.IsNull() && !plan.Location.IsUnknown() {
			v := strings.ToLower(plan.Location.ValueString())
			loc = &v
		}

		var ar *bool
		if !plan.AutoResolve.IsNull() && !plan.AutoResolve.IsUnknown() {
			b := plan.AutoResolve.ValueBool()
			ar = &b
		}

		integrationData = &client.PagerDutyIntegrationData{
			FriendlyName:           plan.Name.ValueString(),
			IntegrationKey:         plan.Value.ValueString(),
			Location:               loc,
			AutoResolve:            ar,
			EnableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			SSLExpirationReminder:  plan.SSLExpirationReminder.ValueBool(),
		}
	default:
		// For other integration types, use a generic structure
		integrationData = map[string]interface{}{
			"friendlyName":           plan.Name.ValueString(),
			"value":                  plan.Value.ValueString(),
			"customValue":            plan.CustomValue.ValueString(),
			"enableNotificationsFor": convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
			"sslExpirationReminder":  plan.SSLExpirationReminder.ValueBool(),
		}
	}

	integration := &client.UpdateIntegrationRequest{
		Type: integrationTypeAPI,
		Data: integrationData,
	}

	_, err = r.updateIntegrationWithRetry(ctx, id, integration)
	if err != nil {
		if ctx.Err() != nil {
			resp.Diagnostics.AddError("Update cancelled", ctx.Err().Error())
			return
		}
		resp.Diagnostics.AddError(
			"Error updating integration",
			"Could not update integration, unexpected error: "+err.Error(),
		)
		return
	}

	expectedSSLExpirationReminder := plan.SSLExpirationReminder.ValueBool()
	settled, err := r.waitIntegrationSettled(ctx, id, integrationSettleExpectations{
		name:                   plan.Name.ValueString(),
		customHeaders:          customHeaders,
		enableNotificationsFor: convertNotificationsForToString(plan.EnableNotificationsFor.ValueInt64()),
		sslExpirationReminder:  &expectedSSLExpirationReminder,
	}, 90*time.Second)
	if err != nil {
		resp.Diagnostics.AddError(
			"Integration update did not settle in time",
			err.Error(),
		)
		return
	}

	if t == "webhook" {
		if plan.CustomHeaders.IsNull() || plan.CustomHeaders.IsUnknown() {
			var apiHeaders map[string]string
			if settled != nil {
				apiHeaders = settled.CustomHeaders
			}
			customHeadersState, diags := webhookCustomHeadersState(ctx, plan.CustomHeaders, apiHeaders)
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
			plan.CustomHeaders = customHeadersState
		}
	} else {
		plan.CustomHeaders = types.MapNull(types.StringType)
	}

	// Set state to fully populated data
	diags = resp.State.Set(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
}

// Delete deletes the resource and removes the Terraform state on success.
func (r *integrationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state integrationResourceModel
	diags := req.State.Get(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Delete integration
	id, err := strconv.ParseInt(state.ID.ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error parsing integration ID",
			"Could not parse integration ID "+state.ID.String()+": "+err.Error(),
		)
		return
	}

	err = r.client.DeleteIntegration(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error deleting integration",
			"Could not delete integration, unexpected error: "+err.Error(),
		)
		return
	}

	err = r.client.WaitIntegrationDeleted(ctx, id, 2*time.Minute)
	if err != nil {
		resp.Diagnostics.AddError("Timed out waiting for deletion", err.Error())
		return // resource will be kept in state and self healed on read or via next apply
	}
}

// ImportState imports an existing resource into Terraform.
func (r *integrationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func stickyString(prev types.String, api string, norm func(string) string) types.String {
	api = strings.TrimSpace(api)
	if api != "" {
		if norm != nil {
			api = norm(api)
		}
		return types.StringValue(api)
	}
	if !prev.IsNull() && !prev.IsUnknown() {
		return prev
	}
	return types.StringNull()
}

func stickyStringPreferPrevOnMismatch(prev types.String, api string, norm func(string) string) types.String {
	api = strings.TrimSpace(api)
	if norm != nil && api != "" {
		api = norm(api)
	}
	if !prev.IsNull() && !prev.IsUnknown() {
		prevVal := strings.TrimSpace(prev.ValueString())
		if norm != nil && prevVal != "" {
			prevVal = norm(prevVal)
		}
		if api == "" || (prevVal != "" && api != prevVal) {
			return prev
		}
	}
	if api != "" {
		return types.StringValue(api)
	}
	return types.StringNull()
}

func stickyBool(prev types.Bool, api bool, emptyIsNull bool) types.Bool {
	// If we have a known previous value, prefer it to avoid transient flips
	if !prev.IsNull() && !prev.IsUnknown() {
		if prev.ValueBool() != api {
			return prev
		}
		return types.BoolValue(api)
	}

	// No previous value - initialize from API or null if allowed and api=false
	if emptyIsNull && !api {
		return types.BoolNull()
	}
	return types.BoolValue(api)
}

func stickyEF(prev types.Int64, api string) types.Int64 {
	a := strings.TrimSpace(api)
	if a == "" {
		if !prev.IsNull() && !prev.IsUnknown() {
			return prev
		}
		return types.Int64Value(1) // UpAndDown
	}
	return types.Int64Value(convertNotificationsForFromString(a))
}

func pagerDutyLocationFromAPI(integration *client.Integration) (string, bool) {
	if integration == nil {
		return "", false
	}
	if v := strings.TrimSpace(integration.CustomValue2); v != "" {
		return strings.ToLower(v), true
	}
	if v := strings.TrimSpace(integration.Location); v != "" {
		return strings.ToLower(v), true
	}
	return "", false
}

func pagerDutyAutoResolveFromAPI(integration *client.Integration) (bool, bool) {
	if integration == nil {
		return false, false
	}
	switch strings.ToLower(strings.TrimSpace(integration.CustomValue)) {
	case "1", "true":
		return true, true
	case "0", "false":
		return false, true
	}

	// Fallback to dedicated field when API returns it directly.
	return integration.AutoResolve, true
}
