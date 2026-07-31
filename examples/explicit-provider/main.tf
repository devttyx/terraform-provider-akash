# Pins the deployment to one provider and caps what it will pay for the lease.
#
# Without provider_address the cheapest bid wins, which can land on a different
# provider — and therefore different endpoints — every time the deployment is
# replaced.

terraform {
  required_providers {
    akash = {
      source = "devttyx/akash"
    }
  }
}

provider "akash" {}

# Providers advertise their own region metadata and many advertise none, so a
# region filter can legitimately match nothing. Only online providers are
# returned unless you set online = false.
data "akash_providers" "west" {
  region = "us-west"
}

resource "akash_deployment" "web" {
  deposit = "5"
  sdl     = file("${path.module}/deploy.yaml")

  provider_address = data.akash_providers.west.providers[0].address

  # An amount and a denom, compared literally against the bid's own denom.
  # Bids settle in uact even though the SDL prices in uakt: a mismatched denom
  # is a hard error, never a conversion.
  max_bid_price = "1.5uact"

  bid_timeout = "10m"
}

output "provider_address" {
  value = akash_deployment.web.selected_provider
}
