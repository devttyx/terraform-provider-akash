# Online providers only, by default.
data "akash_providers" "west" {
  region = "us-west"
}

resource "akash_deployment" "pinned" {
  deposit          = 5
  sdl              = file("${path.module}/deploy.yaml")
  provider_address = data.akash_providers.west.providers[0].address
}
