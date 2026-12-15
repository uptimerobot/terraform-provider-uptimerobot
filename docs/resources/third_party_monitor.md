---
page_title: "uptimerobot_third_party_monitor Resource - uptimerobot"
subcategory: ""
description: |-
  Tracks a third-party service or selected components and manages its group, alert contacts and notification settings.
---

# uptimerobot_third_party_monitor (Resource)

Tracks a third-party service or selected components and manages its group, alert contacts and notification settings.

Use `uptimerobot_third_party_services` to find the numeric catalog ID and `uptimerobot_third_party_service` to list its components. UptimeRobot supplies the name and status page URL.

## API requirements

The account must have third-party monitoring enabled and room in its separate third-party monitor allowance. Use an API v3 version that supports `config.thirdPartyService.createOnly` and preserves omitted settings on PATCH. Confirm both capabilities before enabling writes on a custom endpoint.

UptimeRobot allows one monitor per service in an account. Creation requires an explicit `created: true` response. If the service is already tracked, the API reports a conflict and Terraform leaves the existing monitor unmanaged. If creation times out or the API omits confirmation, check the account and import any monitor that was created before trying again.

## Example Usage

### Track a whole service

```terraform
variable "provider_id" {
  description = "Numeric catalog ID returned by uptimerobot_third_party_services."
  type        = number
}

resource "uptimerobot_third_party_monitor" "example" {
  provider_id = var.provider_id
}
```

### Track selected components in a group

Check the catalog names for your service and component. The precondition prevents an empty search result from silently expanding monitoring to the whole service.

```terraform
variable "alert_contact_id" {
  type = string
}

data "uptimerobot_third_party_services" "search" {
  search = "GitHub"
}

data "uptimerobot_third_party_service" "github" {
  provider_id = one([
    for service in data.uptimerobot_third_party_services.search.services :
    service.provider_id if service.name == "GitHub"
  ])
}

locals {
  actions_ids = [
    for component in data.uptimerobot_third_party_service.github.components :
    component.component_id if component.name == "Actions"
  ]
}

resource "uptimerobot_monitor_group" "vendors" {
  name = "External services"
}

resource "uptimerobot_third_party_monitor" "actions" {
  group_id      = tonumber(uptimerobot_monitor_group.vendors.id)
  provider_id   = data.uptimerobot_third_party_service.github.provider_id
  component_ids = local.actions_ids

  assigned_alert_contacts = [
    { alert_contact_id = var.alert_contact_id, threshold = 0, recurrence = 0 }
  ]

  maintenance_notifications_enabled = false

  notify = {
    severity            = "major"
    incremental_updates = true
  }

  lifecycle {
    precondition {
      condition     = length(local.actions_ids) == 1
      error_message = "Select exactly one Actions component from the service catalog."
    }
  }
}
```

## Updating settings

- Changing `provider_id` replaces the monitor. Terraform updates group membership, component IDs, alert contacts and notification settings in place.
- Use `group_id` with an API v3 endpoint that supports group assignment for third-party monitors. A nonzero `group_id` requires a plan with monitor groups and access to that group in the same account. Omit the attribute to use the default group on creation or keep the current membership on updates and after import. Use `group_id = 0` to return to the default group, even on a plan without monitor groups.
- Third-party monitors cannot be paused. A bulk pause or start request targeting a group containing one of these monitors will fail for the whole selection.
- Omit `component_ids`, `assigned_alert_contacts`, `notify` or `maintenance_notifications_enabled` to preserve that setting on an existing monitor. Set `component_ids = []` to track the whole service or `assigned_alert_contacts = []` to detach every contact.
- When creating a monitor without `notify`, UptimeRobot defaults to `major` when tracking a whole service with more than 100 active leaf components and `all` otherwise. An explicit list excludes future components.
- Nonzero contact thresholds and recurrence intervals require a plan with advanced notifications. On other plans use zero for both values.
- If `needs_review` is true, review the available component IDs and replace any retired selections. If your desired selection already matches the remote scope, Terraform sends no scope update. Confirm the selection in UptimeRobot or through API v3 to clear the review flag.

## Maintenance notifications

The API enables maintenance notifications by default. Older monitors with no stored setting also report `true`. API v3 accepts changes to this setting only on PATCH. When you set `maintenance_notifications_enabled = false` on creation, Terraform first confirms the new monitor and its initial settings, then sends a separate update for maintenance notifications. Notifications can be enabled briefly between those requests.

If the update fails, Terraform keeps the confirmed monitor ID in state and reports the error. Check the monitor and review the next plan before applying again. Terraform may propose replacement after a failed create.

## Import

Use the numeric **monitor ID** from UptimeRobot. Set `provider_id` in your configuration to the service's **catalog ID**. Begin with the minimal configuration above and run `terraform plan` after import to review the settings.

```shell
terraform import uptimerobot_third_party_monitor.example 123456
```

### Migrate a previous third-party import

If an older provider imported a third-party monitor as `uptimerobot_monitor`, first verify the monitor ID and the exact instance address in the correct workspace. Use the full address, including any module paths, indices and `for_each` keys. Substitute your monitor ID and addresses in these examples.

```shell
terraform state list -id=800123456
```

Remove just this instance from its old configuration, keeping sibling addresses stable. Add the `uptimerobot_third_party_monitor` block with the service's catalog ID. Preview the state removal and confirm that it selects only the intended instance.

```shell
terraform state rm -dry-run 'module.status["prod"].uptimerobot_monitor.monitors["vendor"]'
```

Remove the old binding and import the monitor at its new address before applying any changes. Verify that the plan keeps the remote monitor and its siblings intact.

```shell
terraform state rm 'module.status["prod"].uptimerobot_monitor.monitors["vendor"]'
terraform import uptimerobot_third_party_monitor.example 800123456
terraform plan
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `provider_id` (Number) Numeric catalog ID from `uptimerobot_third_party_services`. Changing the provider replaces this monitor.

### Optional

- `assigned_alert_contacts` (Attributes Set) Alert contacts or integrations. Omission inherits the account default on creation and preserves assignments on update. Use `[]` to remove every assignment. (see [below for nested schema](#nestedatt--assigned_alert_contacts))
- `component_ids` (Set of Number) Component IDs from `uptimerobot_third_party_service`. Use `[]` for the whole service. Omission tracks the whole service on creation and preserves the existing selection on updates.
- `group_id` (Number) Monitor group ID. Use `0` for the default group. Omission uses the default group on creation and preserves the existing group on update.
- `maintenance_notifications_enabled` (Boolean) Notify on scheduled maintenance and updates. Defaults to enabled on creation. Omit to keep the current setting. Explicit changes on creation require a follow-up update.
- `notify` (Attributes) Incident notification settings. Omission uses the service defaults on creation and preserves current settings on updates. (see [below for nested schema](#nestedatt--notify))

### Read-Only

- `current_state` (String) Current service state reported by UptimeRobot.
- `id` (String) Monitor ID used for import.
- `name` (String) Service name from the catalog.
- `needs_review` (Boolean) An archived component changed the tracked selection. Review the current scope.
- `status_page_url` (String) Provider status page URL, empty if unavailable.

<a id="nestedatt--assigned_alert_contacts"></a>
### Nested Schema for `assigned_alert_contacts`

Required:

- `alert_contact_id` (String) Numeric ID of an alert contact or integration. Each ID can appear once.
- `recurrence` (Number) Minutes between repeated alerts. Zero disables repeats.
- `threshold` (Number) Minutes before the first alert. Zero sends it immediately.


<a id="nestedatt--notify"></a>
### Nested Schema for `notify`

Required:

- `incremental_updates` (Boolean) Send follow-up notifications for incident updates.
- `severity` (String) Incidents to notify about. Use `all`, `major` or `none`.
