# Closed deployments are excluded by the API and never appear here.
data "akash_deployments" "mine" {
  limit = 50
}
