package thirdparty

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/provider/apiretry"
)

func (r *monitorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	// Terraform prepopulates the response with the plan. No object is owned
	// until the API confirms creation and the requested identity matches.
	resp.State.RemoveResource(ctx)
	var config, plan monitorModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	desired := plan.requested(config)
	changes := desired.changes(ctx, monitorModel{}, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	providerID := plan.ProviderID.ValueInt64()
	created, err := r.client.CreateThirdPartyMonitor(ctx, providerID, changes)
	if err != nil {
		message := err.Error()
		if apiErr, ok := client.AsAPIError(err); ok && apiErr.StatusCode == http.StatusConflict && apiErr.Code == "026-022" {
			var conflict struct {
				ExistingMonitorID int64 `json:"existingMonitorId"`
			}
			if json.Unmarshal([]byte(apiErr.Body), &conflict) == nil && conflict.ExistingMonitorID > 0 {
				message += fmt.Sprintf(" To manage it, import monitor %d into the intended Terraform address.", conflict.ExistingMonitorID)
			} else {
				message += " Import the existing monitor by monitor ID to manage it here."
			}
		}
		resp.Diagnostics.AddError("Error creating third-party monitor", message)
		return
	}
	if err := verifyMonitor(created, created.ID, providerID); err != nil {
		resp.Diagnostics.AddError("Unexpected third-party monitor response", err.Error())
		return
	}
	// Retain a confirmed new ID if the read replica does not catch up.
	resp.Diagnostics.Append(resp.State.Set(ctx, stateFromAPI(created))...)
	if resp.Diagnostics.HasError() {
		return
	}
	// v3 only accepts maintenanceNotificationsEnabled on PATCH. Confirm
	// all POST settings and the monitor identity before issuing another write.
	initial := desired
	initial.MaintenanceNotificationsEnabled = types.BoolNull()
	current, err := r.wait(ctx, created.ID, providerID, &initial)
	if err != nil {
		resp.Diagnostics.AddError("Cannot confirm new third-party monitor", fmt.Sprintf("Monitor %d was created. %s", created.ID, err))
		return
	}
	actual := stateFromAPI(current)
	maintenance := desired.MaintenanceNotificationsEnabled
	if maintenance.IsNull() || maintenance.Equal(actual.MaintenanceNotificationsEnabled) {
		saveState(ctx, actual, &resp.State, &resp.Diagnostics)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, actual)...)
	if resp.Diagnostics.HasError() {
		return
	}
	patched, err := r.patch(ctx, current.ID, desired, client.ThirdPartyChanges{MaintenanceNotificationsEnabled: changes.MaintenanceNotificationsEnabled})
	if err != nil {
		resp.Diagnostics.AddError("Cannot confirm maintenance notification settings", fmt.Sprintf("Monitor %d was created and retained in state. Review its settings and the next plan before applying again. %s", current.ID, err))
		return
	}
	saveState(ctx, stateFromAPI(patched), &resp.State, &resp.Diagnostics)
}

func (r *monitorResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := parseID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid third-party monitor ID", err.Error())
		return
	}
	monitor, err := r.client.GetThirdPartyMonitor(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Error importing third-party monitor", err.Error())
		return
	}
	if err := verifyMonitor(monitor, id, monitor.Config.Service.ProviderID); err != nil {
		resp.Diagnostics.AddError("Cannot import third-party monitor", err.Error())
		return
	}
	saveState(ctx, stateFromAPI(monitor), &resp.State, &resp.Diagnostics)
}

func (r *monitorResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state monitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.current(ctx, state)
	if monitorMissing(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading third-party monitor", err.Error())
		return
	}
	confirmed, err := r.confirmSettings(ctx, state, stateFromAPI(current))
	if err != nil {
		resp.Diagnostics.AddError("Cannot confirm third-party monitor settings", err.Error())
		return
	}
	saveState(ctx, confirmed, &resp.State, &resp.Diagnostics)
}

// A read just after apply can return the previous settings even after several
// matching reads. Confirm a change against consecutive API snapshots, never
// against the desired configuration, so persistent external edits remain visible.
func (r *monitorResource) confirmSettings(ctx context.Context, state, previous monitorModel) (monitorModel, error) {
	if len(changedSettings(state, previous)) == 0 {
		return previous, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	delay := 500 * time.Millisecond
	for matches := 1; ; {
		select {
		case <-ctx.Done():
			return monitorModel{}, fmt.Errorf("monitor %s settings did not stabilize: %w", state.ID.ValueString(), ctx.Err())
		case <-time.After(delay):
		}
		current, err := r.current(ctx, state)
		if err != nil {
			return monitorModel{}, err
		}
		next := stateFromAPI(current)
		if len(changedSettings(previous, next)) == 0 {
			matches++
			if matches == 3 {
				return next, nil
			}
		} else {
			matches = 1
		}
		previous = next
		delay = min(3*time.Second, delay*2)
	}
}

func (r *monitorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Do not return the unconfirmed plan if preflight or PATCH fails.
	resp.State = req.State
	var config, plan, state monitorModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.ProviderID.Equal(state.ProviderID) {
		resp.Diagnostics.AddError("Cannot change third-party provider in place", "Changing provider_id requires replacing this monitor.")
		return
	}
	desired := plan.requested(config)
	current, err := r.current(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("Cannot verify third-party monitor before update", err.Error())
		return
	}
	observed := stateFromAPI(current)
	// Reject concurrent edits to managed fields instead of overwriting them
	// or polling for an unchanged field that was never part of the PATCH.
	pending := desired.differences(observed)
	for _, field := range changedSettings(state, observed) {
		if slices.Contains(pending, field) {
			resp.Diagnostics.AddError("Third-party monitor changed since planning", fmt.Sprintf("Monitor %d has a different %s setting. Refresh and review a new plan before applying.", current.ID, field))
			return
		}
	}
	// A stale preflight can also make a change look like a no-op. Never write
	// if the settings change again during confirmation.
	confirmed, err := r.confirmSettings(ctx, state, observed)
	if err != nil {
		resp.Diagnostics.AddError("Cannot confirm third-party monitor settings before update", err.Error())
		return
	}
	if len(changedSettings(observed, confirmed)) != 0 {
		resp.Diagnostics.AddError("Third-party monitor changed during update", "Refresh and review a new plan before applying again.")
		return
	}
	changes := desired.changes(ctx, confirmed, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if changes == (client.ThirdPartyChanges{}) {
		saveState(ctx, confirmed, &resp.State, &resp.Diagnostics)
		return
	}
	updated, err := r.patch(ctx, current.ID, desired, changes)
	if err != nil {
		resp.Diagnostics.AddError("Error updating third-party monitor", err.Error())
		return
	}
	saveState(ctx, stateFromAPI(updated), &resp.State, &resp.Diagnostics)
}

func (r *monitorResource) patch(ctx context.Context, id int64, desired monitorModel, changes client.ThirdPartyChanges) (*client.ThirdPartyMonitor, error) {
	updated, err := r.client.UpdateThirdPartyMonitor(ctx, id, changes)
	if err != nil {
		return nil, err
	}
	providerID := desired.ProviderID.ValueInt64()
	if err := verifyMonitor(updated, id, providerID); err != nil {
		return nil, err
	}
	return r.wait(ctx, id, providerID, &desired)
}

func (r *monitorResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state monitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.current(ctx, state)
	if monitorMissing(err) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot verify third-party monitor before deletion", err.Error())
		return
	}
	// The shared client treats DELETE 404/410 as success. The GET below
	// must independently confirm absence before Terraform forgets the ID.
	if err := r.client.DeleteMonitor(ctx, current.ID); err != nil {
		resp.Diagnostics.AddError("Error deleting third-party monitor", err.Error())
		return
	}
	if _, err := r.wait(ctx, current.ID, state.ProviderID.ValueInt64(), nil); err != nil {
		resp.Diagnostics.AddError("Error waiting for third-party monitor deletion", err.Error())
	}
}

func monitorMissing(err error) bool {
	e, ok := client.AsAPIError(err)
	return ok && (e.StatusCode == http.StatusGone || e.StatusCode == http.StatusNotFound) && e.Code == "000-004"
}

func (r *monitorResource) current(ctx context.Context, state monitorModel) (*client.ThirdPartyMonitor, error) {
	id, err := parseID(state.ID.ValueString())
	if err != nil {
		return nil, err
	}
	return r.get(ctx, id, state.ProviderID.ValueInt64())
}

func (r *monitorResource) get(ctx context.Context, id, providerID int64) (*client.ThirdPartyMonitor, error) {
	m, err := r.client.GetThirdPartyMonitor(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := verifyMonitor(m, id, providerID); err != nil {
		return nil, err
	}
	return m, nil
}

func verifyMonitor(m *client.ThirdPartyMonitor, id, providerID int64) error {
	if id < 1 || id > maxID || m.ID != id || m.Type != client.MonitorTypeThirdPartyService {
		return fmt.Errorf("expected a third-party service monitor with ID %d, received %q monitor %d", id, m.Type, m.ID)
	}
	if providerID < 1 || providerID > maxID || m.Config.Service.ProviderID != providerID {
		return fmt.Errorf("monitor %d has a missing or mismatched provider ID. Check the monitor and its catalog link before continuing", id)
	}
	if m.GroupID != nil && (*m.GroupID < 0 || *m.GroupID > maxID) {
		return fmt.Errorf("monitor %d has an invalid group ID", id)
	}
	svc := m.Config.Service
	if svc.Notify.Severity == "" || svc.Notify.IncrementalUpdates == nil || svc.NeedsReview == nil || svc.CurrentState == "" || m.AssignedAlertContacts == nil {
		return fmt.Errorf("monitor %d is missing service settings or alert contacts", id)
	}
	for _, componentID := range svc.ComponentIDs {
		if componentID < 1 || componentID > maxID {
			return fmt.Errorf("monitor %d has an invalid component ID", id)
		}
	}
	seen := make(map[int64]bool)
	for _, c := range m.AssignedAlertContacts {
		contactID, err := parseID(string(c.AlertContactID))
		if err != nil || seen[contactID] || c.Threshold == nil || *c.Threshold < 0 || c.Recurrence == nil || *c.Recurrence < 0 {
			return fmt.Errorf("monitor %d has an invalid or duplicate alert contact assignment", id)
		}
		seen[contactID] = true
	}
	return nil
}

func saveState(ctx context.Context, model monitorModel, state *tfsdk.State, diags *diag.Diagnostics) {
	diags.Append(state.Set(ctx, model)...)
	if model.NeedsReview.ValueBool() {
		diags.AddWarning("Review third-party monitor components", fmt.Sprintf("Monitor %s reports a changed component selection. Review component_ids and update retired IDs. An empty set tracks the entire service.", model.ID.ValueString()))
	}
}

// A nil desired configuration means deletion. Require a typed not-found
// response after DELETE, and consecutive matching reads after POST/PATCH.
func (r *monitorResource) wait(ctx context.Context, id, providerID int64, desired *monitorModel) (*client.ThirdPartyMonitor, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	delay := 500 * time.Millisecond
	matches := 0
	var reason string
	for {
		current, err := r.get(ctx, id, providerID)
		switch {
		case monitorMissing(err) && desired == nil:
			return nil, nil
		case err != nil:
			if !monitorMissing(err) && !apiretry.IsTempServerErr(err) {
				return nil, err
			}
			matches = 0
			reason = err.Error()
		case desired == nil:
			reason = "still present after deletion"
		default:
			diff := desired.differences(stateFromAPI(current))
			if len(diff) == 0 {
				matches++
				// Five reads span at least 6.5 seconds with the backoff below.
				if matches == 5 {
					return current, nil
				}
				reason = "waiting for consistent reads"
			} else {
				matches = 0
				reason = "different fields: " + strings.Join(diff, ", ")
				if slices.Contains(diff, "assigned_alert_contacts") {
					reason += ". Check contact access and whether your plan supports nonzero threshold and recurrence"
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("monitor %d did not settle (%s): %w", id, reason, ctx.Err())
		case <-time.After(delay):
		}
		delay = min(3*time.Second, 2*delay)
	}
}
