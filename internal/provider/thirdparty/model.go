package thirdparty

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
)

func (r *monitorResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var contacts types.Set
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("assigned_alert_contacts"), &contacts)...)
	validateContactIDs(contacts, &resp.Diagnostics)
}

func validateContactIDs(contacts types.Set, diags *diag.Diagnostics) {
	seen := make(map[string]bool)
	for _, item := range contacts.Elements() {
		object, ok := item.(types.Object)
		if !ok || object.IsUnknown() || object.IsNull() {
			continue
		}
		id, ok := object.Attributes()["alert_contact_id"].(types.String)
		if !ok || id.IsUnknown() || id.IsNull() {
			continue
		}
		key := id.ValueString()
		if _, err := parseID(key); err != nil {
			diags.AddAttributeError(path.Root("assigned_alert_contacts"), "Invalid alert contact ID", err.Error())
		} else if seen[key] {
			diags.AddAttributeError(path.Root("assigned_alert_contacts"), "Duplicate alert contact", fmt.Sprintf("Assign contact %s only once.", key))
		}
		seen[key] = true
	}
}

func parseID(value string) (int64, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 1 || id > maxID || strconv.FormatInt(id, 10) != value {
		return 0, fmt.Errorf("expected a positive decimal ID without leading zeros, got %q", value)
	}
	return id, nil
}

// Keep only the settings managed by config. Apply this to the plan to respect
// lifecycle.ignore_changes and to API results when checking convergence.
func (plan monitorModel) requested(config monitorModel) monitorModel {
	if config.GroupID.IsNull() {
		plan.GroupID = config.GroupID
	}
	if config.ComponentIDs.IsNull() {
		plan.ComponentIDs = config.ComponentIDs
	}
	if config.AssignedAlertContacts.IsNull() {
		plan.AssignedAlertContacts = config.AssignedAlertContacts
	}
	if config.Notify.IsNull() {
		plan.Notify = config.Notify
	}
	if config.MaintenanceNotificationsEnabled.IsNull() {
		plan.MaintenanceNotificationsEnabled = config.MaintenanceNotificationsEnabled
	}
	return plan
}

func (plan monitorModel) changes(ctx context.Context, prior monitorModel, diags *diag.Diagnostics) client.ThirdPartyChanges {
	var changes client.ThirdPartyChanges
	if plan.ProviderID.ValueInt64() < 1 || plan.ProviderID.ValueInt64() > maxID {
		diags.AddAttributeError(path.Root("provider_id"), "Invalid provider ID", "A known positive catalog ID is required before applying.")
	}
	if plan.GroupID.IsUnknown() || plan.GroupID.ValueInt64() < 0 || plan.GroupID.ValueInt64() > maxID {
		diags.AddAttributeError(path.Root("group_id"), "Invalid monitor group", "A configured group ID must be known and non-negative before applying.")
	} else if !plan.GroupID.IsNull() && !plan.GroupID.Equal(prior.GroupID) {
		changes.GroupID = plan.GroupID.ValueInt64Pointer()
	}
	if !plan.ComponentIDs.IsNull() && !plan.ComponentIDs.Equal(prior.ComponentIDs) {
		ids := []int64{}
		diags.Append(plan.ComponentIDs.ElementsAs(ctx, &ids, false)...)
		slices.Sort(ids)
		changes.ComponentIDs = &ids
	}
	if !plan.AssignedAlertContacts.IsNull() && !plan.AssignedAlertContacts.Equal(prior.AssignedAlertContacts) {
		validateContactIDs(plan.AssignedAlertContacts, diags)
		var contacts []alertContact
		diags.Append(plan.AssignedAlertContacts.ElementsAs(ctx, &contacts, false)...)
		assignments := make([]client.AlertContactRequest, 0, len(contacts))
		for _, c := range contacts {
			assignments = append(assignments, client.AlertContactRequest{AlertContactID: c.ID, Threshold: &c.Threshold, Recurrence: &c.Recurrence})
		}
		changes.AssignedAlertContacts = &assignments
	}
	if !plan.Notify.IsNull() && !plan.Notify.Equal(prior.Notify) {
		var notify notificationSettings
		diags.Append(plan.Notify.As(ctx, &notify, basetypes.ObjectAsOptions{})...)
		changes.Notify = &client.ThirdPartyNotify{Severity: notify.Severity, IncrementalUpdates: notify.IncrementalUpdates}
	}
	maintenance := plan.MaintenanceNotificationsEnabled
	if maintenance.IsUnknown() {
		diags.AddAttributeError(path.Root("maintenance_notifications_enabled"), "Unknown maintenance setting", "The maintenance notification setting must be known before applying.")
	} else if !maintenance.IsNull() && !maintenance.Equal(prior.MaintenanceNotificationsEnabled) {
		changes.MaintenanceNotificationsEnabled = maintenance.ValueBoolPointer()
	}
	return changes
}

func stateFromAPI(m *client.ThirdPartyMonitor) monitorModel {
	svc := m.Config.Service
	componentIDs := make([]attr.Value, 0, len(svc.ComponentIDs))
	seen := make(map[int64]bool)
	for _, id := range svc.ComponentIDs {
		if !seen[id] {
			componentIDs = append(componentIDs, types.Int64Value(id))
			seen[id] = true
		}
	}
	contacts := make([]attr.Value, 0, len(m.AssignedAlertContacts))
	for _, c := range m.AssignedAlertContacts {
		contacts = append(contacts, types.ObjectValueMust(contactType.AttrTypes, map[string]attr.Value{
			"alert_contact_id": types.StringValue(string(c.AlertContactID)),
			"threshold":        types.Int64PointerValue(c.Threshold),
			"recurrence":       types.Int64PointerValue(c.Recurrence),
		}))
	}
	return monitorModel{
		ID: types.StringValue(strconv.FormatInt(m.ID, 10)), ProviderID: types.Int64Value(svc.ProviderID),
		GroupID: types.Int64PointerValue(m.GroupID),
		Name:    types.StringValue(m.Name), StatusPageURL: types.StringValue(m.URL),
		CurrentState: types.StringValue(svc.CurrentState), NeedsReview: types.BoolPointerValue(svc.NeedsReview),
		MaintenanceNotificationsEnabled: types.BoolValue(svc.MaintenanceNotificationsEnabled == nil || *svc.MaintenanceNotificationsEnabled),
		Notify: types.ObjectValueMust(notifyTypes, map[string]attr.Value{
			"severity":            types.StringValue(svc.Notify.Severity),
			"incremental_updates": types.BoolPointerValue(svc.Notify.IncrementalUpdates),
		}),
		ComponentIDs:          types.SetValueMust(types.Int64Type, componentIDs),
		AssignedAlertContacts: types.SetValueMust(contactType, contacts),
	}
}

func (config monitorModel) differences(actual monitorModel) []string {
	return changedSettings(config, actual.requested(config))
}

// Compare snapshots without treating null as an omitted setting. In particular,
// a monitor with no group in state may have joined one since planning.
func changedSettings(before, after monitorModel) []string {
	var fields []string
	if !before.GroupID.Equal(after.GroupID) {
		fields = append(fields, "group_id")
	}
	if !before.ComponentIDs.Equal(after.ComponentIDs) {
		fields = append(fields, "component_ids")
	}
	if !before.AssignedAlertContacts.Equal(after.AssignedAlertContacts) {
		fields = append(fields, "assigned_alert_contacts")
	}
	if !before.Notify.Equal(after.Notify) {
		fields = append(fields, "notify")
	}
	if !before.MaintenanceNotificationsEnabled.Equal(after.MaintenanceNotificationsEnabled) {
		fields = append(fields, "maintenance_notifications_enabled")
	}
	return fields
}

// An omitted computed nested object can make the framework mark every
// computed attribute unknown even when no requested setting has changed.
// Keep the refreshed state for that no-op case only. Configured unknown
// values, including unknown set elements, must still be resolved at apply.
func (r *monitorResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var config, state, plan monitorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.ProviderID.Equal(state.ProviderID) && len(plan.requested(config).differences(state)) == 0 {
		resp.Plan.Raw = req.State.Raw
	}
}
