terraform {
  required_version = ">= 1.9"

  required_providers {
    neon = {
      source  = "kislerdm/neon"
      version = "~> 0.18"
    }
    cloudflare = {
      source  = "cloudflare/cloudflare"
      version = "~> 5.30"
    }
  }

  # State lives in Postgres (Neon), so it costs nothing and needs no extra service.
  # Connection string comes from the PG_CONN_STR environment variable; never commit it.
  backend "pg" {
    schema_name = "terraform_remote_state"
  }
}

# Credentials come from the environment only:
#   NEON_API_KEY          Neon account API key
#   CLOUDFLARE_API_TOKEN  token limited to Zone:Read and DNS:Edit on the zone
provider "neon" {}

provider "cloudflare" {}
