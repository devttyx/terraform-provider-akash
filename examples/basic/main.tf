# The smallest useful deployment: one public nginx, the cheapest bid wins.
#
# Costs real money. `terraform apply` funds an escrow from your Console credits
# and bills against it until `terraform destroy` closes the lease.

terraform {
  required_providers {
    akash = {
      source = "devttyx/akash"
    }
  }
}

# api_key comes from AKASH_CONSOLE_API_KEY.
provider "akash" {}

resource "akash_deployment" "web" {
  deposit = "5"
  sdl     = file("${path.module}/deploy.yaml")
}

output "url" {
  # endpoint is a bare hostname, so the scheme is yours to add.
  value = "https://${akash_deployment.web.endpoint}"
}
