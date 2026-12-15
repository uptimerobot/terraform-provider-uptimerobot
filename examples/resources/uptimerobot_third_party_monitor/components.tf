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
