data "uptimerobot_third_party_services" "all" {}

output "catalog" {
  value = {
    for service in data.uptimerobot_third_party_services.all.services :
    service.provider_id => service.name
  }
}
