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

variable "api_key" {
  type      = string
  sensitive = true
}

resource "innos_service_secret" "api_key" {
  service = "api"
  name    = "API_KEY"
  value   = var.api_key
}

resource "innos_deployment" "main" {
  source = provider::innos::toml({
    services = {
      api = {
        image     = "ghcr.io/acme/api:3"
        port      = 8080
        copies    = 2
        secrets   = ["API_KEY"]
        databases = { main = "shop" }
      }
    }
    databases = {
      main = {
        engine      = "postgres"
        version     = "18"
        copies      = 2
        synchronous = true
        logins      = { analyst = { name = "shop", access = "read" } }
      }
    }
    jobs = {
      migrate = { from = "api", command = ["bin/migrate"], before = ["api"] }
    }
  })

  depends_on = [innos_service_secret.api_key]
}

resource "innos_tailnet_service" "main" {
  service    = "main"
  depends_on = [innos_deployment.main]
}

data "innos_database_login" "analyst" {
  database   = "main"
  login      = "analyst"
  depends_on = [innos_tailnet_service.main]
}

output "analyst_url" {
  value     = data.innos_database_login.analyst.url
  sensitive = true
}

output "approve_on_tailscale" {
  value     = innos_tailnet_service.main.login_url
  sensitive = true
}
