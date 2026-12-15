variable "provider_id" {
  description = "Numeric catalog ID returned by uptimerobot_third_party_services."
  type        = number
}

resource "uptimerobot_third_party_monitor" "example" {
  provider_id = var.provider_id
}
