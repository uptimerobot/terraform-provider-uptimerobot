data "uptimerobot_third_party_services" "search" {
  search = "GitHub"
}

output "matching_services" {
  value = data.uptimerobot_third_party_services.search.services
}
