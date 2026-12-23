# Terraform provider for innaticalOS

This provider manages an innaticalOS cluster from Terraform or OpenTofu. It needs Terraform 1.8 or OpenTofu 1.7 or newer, because the deploy file can be written in HCL with a provider function.

Make a developer token in Settings on the cluster, then give the provider the cluster's address and the token. Both also come from `INNOS_SERVER` and `INNOS_TOKEN`. To use a server's own address instead of its Cloud address, pass the certificate fingerprint from `sudo inn os fingerprint` as `fingerprint` or `INNOS_FINGERPRINT`.

```hcl
terraform {
  required_providers {
    innos = {
      source = "innatical.cloud/terraform/innos"
    }
  }
}

provider "innos" {
  server = "https://homelab.innatical.cloud"
}
```

Terraform downloads it through innatical.cloud, which serves the signed builds from this repo's GitHub releases.

`examples/main.tf` shows everything together.

## Resources

`innos_deployment` is the cluster's deploy file. A cluster has one, so use it once per cluster. Give it TOML with `file("innos.toml")`, or write it in HCL with `provider::innos::toml({ ... })`. `terraform plan` checks the file with the cluster and lists what it will change, and `apply` waits until the release is done unless you set `wait = false`. Applying it stops the cluster from deploying from git. Destroying it only stops Terraform from managing the file, and the services keep running unless you set `remove_on_destroy = true`. Import it with `terraform import innos_deployment.main deployment`.

`innos_service_secret` sets a secret in a service's own vault. If someone changes it in the Deploy app, the next plan sets it back. Import one as `service/NAME`.

`innos_tailnet_service` puts a service or database on your tailnet as its own device. Approve it in Tailscale with `login_url`. With `wait = true`, apply waits for the approval, so `host` is known afterwards.

`innos_project_token` makes a token that can only deploy one project's file, for a project declared under `[projects]` in the deploy file. Hand `token` to that repository's CI, for example with the GitHub provider's `github_actions_secret`. Destroying it revokes the token.

## Data sources

`innos_database_login` reads one of a database's own logins, with its password and a ready-made `url` once the database is on your tailnet.

## Developing

`go test ./...` runs the provider against a fake cluster with the real Terraform binary. To try a local build, run `go build` and point Terraform at it with a `dev_overrides` block for `innatical.cloud/terraform/innos` in your CLI config.

## Releasing

Push a tag like `v0.2.0` and the release workflow builds, signs and publishes it as a GitHub release. The Terraform and OpenTofu registries pick up new releases on their own.

## License

MPL-2.0
