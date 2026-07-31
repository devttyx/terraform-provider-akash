# terraform-provider-akash

Terraform provider for managing Akash Network deployments through the Akash
Console API and its managed wallet.

This provider can create real Akash deployments, fund escrow from Console
credits, accept bids, create leases, read deployment status, and close
deployments on destroy.

## Important Safety Notes

This project controls paid infrastructure.

- `terraform apply` can spend real money by funding an Akash deployment escrow.
- `terraform destroy` is what closes the lease and stops billing.
- If an apply fails partway through, check the Akash Console before assuming
  nothing was created. Provider diagnostics should include the deployment
  `dseq` when a live deployment may need attention.
- SDL is stored in Terraform state. Do not put secrets in SDL environment
  variables unless your state backend is protected accordingly.
- The Console API does not return SDL, so out-of-band SDL changes are invisible
  to Terraform plans.
- Changing `deposit` replaces the deployment. There is no Terraform-managed
  top-up path.

## Installation

Use the provider from the Terraform Registry:

```hcl
terraform {
  required_providers {
    akash = {
      source = "devttyx/akash"
    }
  }
}
```

Authenticate with an Akash Console API key. The recommended path is the
environment variable, so the key stays out of configuration files:

```sh
export AKASH_CONSOLE_API_KEY="..."
```

Then configure the provider:

```hcl
provider "akash" {}
```

## Quick Start

```hcl
resource "akash_deployment" "web" {
  deposit = "5"
  sdl     = file("${path.module}/deploy.yaml")
}

output "url" {
  value = "https://${akash_deployment.web.endpoint}"
}
```

Endpoints returned by Akash are bare hostnames, so add the scheme yourself when
building URLs.

Working examples are available in:

- `examples/basic`
- `examples/explicit-provider`
- `examples/resources/akash_deployment`
- `examples/data-sources`

## Provider Features

- `akash_deployment` resource for create, read, update, delete, and import.
- `akash_deployment` data source for reading one existing deployment.
- `akash_deployments` data source for listing deployments owned by the API key.
- `akash_providers` data source for filtering provider addresses before
  pinning a deployment to one provider.
- Bid selection by provider address and maximum bid price.
- Readiness polling for reported service replica counts.

Generated Terraform Registry documentation lives in `docs/`.

## Local Development

Prerequisites:

- Go version from `go.mod`
- Terraform CLI

Common commands:

```sh
go test ./...
go vet ./...
go build ./...
gofmt -w .
go mod tidy
go tool tfplugindocs generate --provider-name akash
```

Before opening a pull request, run:

```sh
gofmt -w .
go mod tidy
go vet ./...
go test ./...
go build ./...
go tool tfplugindocs generate --provider-name akash
```

Generated docs must be committed when schemas, examples, resources, or data
sources change.

## Acceptance Tests

The normal test suite is free:

```sh
go test ./...
```

Paid acceptance tests are intentionally gated because they create real Akash
deployments:

```sh
TF_ACC=1 \
AKASH_ACC_RUN_PAID_TESTS=1 \
AKASH_CONSOLE_API_KEY="..." \
go test ./internal/provider/ -run TestAcc -v -timeout 25m -count=1
```

Only run the paid suite when you are prepared to spend real credits and verify
afterwards that no deployment is left running.

## Contributing

Contributions are welcome. Good contributions for this project are usually
small, tested, and explicit about user-visible behavior.

When contributing:

- Open an issue or discussion before large design changes.
- Keep pull requests focused on one feature, fix, or documentation improvement.
- Include tests for behavior changes and regression fixes.
- Update generated docs with `go tool tfplugindocs generate --provider-name akash`
  when provider schema or examples change.
- Do not commit credentials, Terraform state, private SDL values, or real API
  responses containing account data.
- Prefer clear diagnostics over silent fallback behavior, especially for paths
  that can leave paid deployments running.
- Preserve safety gates around paid tests and live-network actions.
- Keep generated files reproducible and avoid unrelated formatting churn.

## Collaborator Guidelines

Maintainers and regular collaborators should aim for a predictable, welcoming
project workflow:

- Be respectful and assume good intent.
- Review for correctness, safety, tests, and user impact before style.
- Ask for reproduction steps on bugs and provide them when reporting bugs.
- Call out any change that can spend money, leak credentials, alter state, or
  leave infrastructure running.
- Do not merge changes that make the paid acceptance suite run automatically.
- Do not publish releases casually. Terraform Registry provider versions cannot
  be replaced once published.
- Prefer documenting sharp edges in `docs/` and examples rather than relying on
  tribal knowledge.
- If a conversation becomes unclear or heated, slow down and restate the
  technical decision being made.

## Reporting Security Issues

Please do not open a public issue for API key leaks, credential handling bugs,
or vulnerabilities that could spend user funds. Contact the maintainers
privately through the repository owner channels, and include enough detail to
reproduce the issue safely.

## Releases

Release instructions are documented in `RELEASING.md`. Releases are built with
GoReleaser and signed for Terraform Registry publication.

Only tag a release after CI passes and the release checklist has been followed.

## License

This project is licensed under the MIT License. See `LICENSE`.
