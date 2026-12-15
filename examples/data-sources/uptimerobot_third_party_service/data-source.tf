variable "provider_id" {
  description = "Numeric catalog ID returned by uptimerobot_third_party_services."
  type        = number
}

data "uptimerobot_third_party_service" "vendor" {
  provider_id = var.provider_id
}

output "available_components" {
  value = data.uptimerobot_third_party_service.vendor.components
}
