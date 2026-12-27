# Terraform

Manages the parts of Settlequill that have a free, stable Terraform provider:

| File | What it manages |
| --- | --- |
| `neon.tf` | The Neon project (Postgres 18, `aws-us-east-2`, 6-hour restore window). `prevent_destroy` is on. |
| `dns.tf` | The six `settlequill` records in the `anthonytomas.com` Cloudflare zone: `api`, `status`, and the four Brevo records under `mail.settlequill`. |

Render, Vercel and Upptime are set up through `render.yaml`, Vercel's Git integration and the `settlequill-status` repo, not here.

State is kept in Neon itself, in the `terraform_remote_state` schema (`pg` backend), so there is no state bucket to pay for. The backend takes a lock while running, so two applies can't overlap.

## Credentials

All of them come from environment variables. None go in this folder.

| Variable | What it is | Scope |
| --- | --- | --- |
| `NEON_API_KEY` | Neon API key | Account settings → API keys |
| `CLOUDFLARE_API_TOKEN` | Cloudflare API token | Zone → Zone → Read and Zone → DNS → Edit, limited to `anthonytomas.com` |
| `PG_CONN_STR` | Postgres connection string for state | The Neon **direct** (not pooled) URL with `sslmode=require` |

In CI they're secrets in the `production` GitHub environment.

The `pg` backend's driver doesn't send SNI, which Neon needs to route the connection. CI adds `options=endpoint%3D<endpoint-id>` to `PG_CONN_STR` for you. When running locally, add it yourself; the endpoint ID is the first part of the host (`ep-...`).

## Running

From GitHub: **Actions → terraform → Run workflow**, choose `plan` first, read the output, then run again with `apply`.

Locally (Linux or macOS; Windows Smart App Control blocks the provider binaries):

```sh
cd deploy/terraform
terraform init
terraform plan
```

## First run

Everything already exists, so the first plan **imports** the Neon project and the six DNS records instead of creating them. The import blocks look up each record's ID by type and name, so nothing has to be copied by hand.

Expected changes on that first plan:

- `comment` added to each DNS record ("Managed by Terraform ...").
- TXT values are written with surrounding quotes (`"\"...\""`) because that is how Cloudflare stores them; without the quotes every plan would show a change.

Anything else, especially a replace (`-/+`) on the Neon project, means the code and the real setup differ. Stop and fix the code before applying.

After the first apply the import blocks do nothing and can stay as a record of how the resources were adopted.

## Provider lock

`.terraform.lock.hcl` pins provider checksums for `linux_amd64`, `windows_amd64` and `darwin_arm64`. CI runs with `-lockfile=readonly`, so a provider upgrade has to be a reviewed change:

```sh
terraform providers lock -platform=linux_amd64 -platform=windows_amd64 -platform=darwin_arm64
```
