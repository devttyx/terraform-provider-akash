# Publishing `devttyx/akash` to the Terraform Registry

Every step below has to be done by you. They need a GPG private key, a
registry account, and repository secrets — none of which can be created from a
development machine on your behalf.

Work through them in order. Steps 1–4 are reversible. **Step 6 is not**: a
version published to the Terraform Registry cannot be withdrawn or replaced,
only superseded by a higher version. Do not push the tag until step 5 passes.

---

## 1. Generate the signing key

The registry verifies every release against a GPG key you register once. Use a
key dedicated to this provider rather than your personal identity key, so that
revoking it later costs you nothing else.

```sh
gpg --full-generate-key
```

- Key type: **RSA and RSA**, size **4096**
- Expiry: your call — an expired key stops future releases verifying, so if you
  set one, put the date in your calendar
- Real name / email: whatever you want on the public key; it is visible on the
  registry
- **Set a passphrase.** It becomes the `PASSPHRASE` secret in step 3

Record the fingerprint — the long hex string on the `sec` line:

```sh
gpg --list-secret-keys --keyid-format=long
```

Back the key up somewhere you will still have it in a year. Losing it means
every future release has to be signed by a newly registered key.

## 2. Register the public key with the registry

1. Export the **public** half:

   ```sh
   gpg --armor --export <FINGERPRINT>
   ```

2. Sign in to <https://registry.terraform.io> with the GitHub account that owns
   `devttyx/terraform-provider-akash`.
3. Go to **User Settings → Signing Keys → New GPG Key** and paste the block,
   `-----BEGIN PGP PUBLIC KEY BLOCK-----` line included.

Only the public key goes here. The private key never leaves step 3.

## 3. Add the repository secrets

In the GitHub repository: **Settings → Secrets and variables → Actions → New
repository secret**. Three secrets, exact names:

| Secret | Value | Used by |
| --- | --- | --- |
| `GPG_PRIVATE_KEY` | Output of `gpg --armor --export-secret-keys <FINGERPRINT>` — the whole block, header and footer lines included | `release.yml`, to sign `SHA256SUMS` |
| `PASSPHRASE` | The passphrase from step 1 | `release.yml`, to unlock that key |
| `AKASH_CONSOLE_API_KEY` | An Akash Console API key | `acceptance.yml`, the paid test suite |

`GITHUB_TOKEN` is **not** on this list — Actions mints it per run.

`AKASH_CONSOLE_API_KEY` is only needed if you intend to run the paid acceptance
suite (step 5b). It is a live, spending credential: the workflow that reads it
has no trigger other than a human pressing **Run workflow**.

## 4. Connect the repository to the registry

At <https://registry.terraform.io>: **Publish → Provider**, pick
`devttyx/terraform-provider-akash`, and authorise the registry's GitHub app if
prompted.

The registry will report that the provider has no versions yet. That is
expected — it starts indexing from the next tag you push.

Prerequisites it checks, all of which this repository already satisfies:

- repository named `terraform-provider-<name>`
- a `terraform-registry-manifest.json` declaring the protocol version
- documentation under `docs/`

## 5. Prove the pipeline before tagging `v0.1.0`

### 5a. A throwaway tag (recommended)

Tag a pre-release version first and confirm the artifacts are complete. The
registry ignores nothing about `v0.1.0-rc1` — it will publish it — but a
pre-release version is a far cheaper thing to have permanently on record than a
broken `v0.1.0`.

```sh
git tag v0.1.0-rc1
git push origin v0.1.0-rc1
```

Watch the **Release** workflow. When it finishes, the GitHub release must
contain:

- 13 archives named `terraform-provider-akash_0.1.0-rc1_<os>_<arch>.zip`
- `terraform-provider-akash_0.1.0-rc1_SHA256SUMS`
- `terraform-provider-akash_0.1.0-rc1_SHA256SUMS.sig`
- `terraform-provider-akash_0.1.0-rc1_manifest.json`

Verify the signature against the key you registered:

```sh
gpg --verify terraform-provider-akash_0.1.0-rc1_SHA256SUMS.sig \
             terraform-provider-akash_0.1.0-rc1_SHA256SUMS
```

If `.sig` is missing, the signing step failed — check `GPG_PRIVATE_KEY` and
`PASSPHRASE` rather than re-tagging.

### 5b. The paid acceptance run (optional, costs real AKT)

**Actions → Paid acceptance tests → Run workflow.** It creates a real
deployment on a tiny public image with a 5 AKT deposit, reads it back, and
destroys it. Expect a few uAKT of lease settlement; the deposit is refunded
when the lease closes.

When it finishes, confirm no deployment is left running at
<https://console.akash.network>. On failure the log names the `dseq` to close by
hand — the suite sweeps after itself, but a sweep can fail too.

## 6. Tag `v0.1.0`

Only once step 5a produced a complete, signed artifact set:

```sh
git tag v0.1.0
git push origin v0.1.0
```

## 7. Confirm

Within a few minutes of the release completing, `devttyx/akash` should resolve:

```sh
cd $(mktemp -d) && cat > main.tf <<'EOF'
terraform {
  required_providers {
    akash = {
      source  = "devttyx/akash"
      version = "0.1.0"
    }
  }
}
EOF
terraform init
```

A successful `terraform init` that downloads and verifies the provider is the
acceptance criterion for this task. If the registry shows the version but
`init` fails on a signature check, the key in step 2 does not match the key in
step 3.
