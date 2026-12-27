data "cloudflare_zone" "main" {
  filter = {
    name = var.zone_name
  }
}

locals {
  zone_id = data.cloudflare_zone.main.id
  base    = "${var.app_subdomain}.${var.zone_name}"

  # Every Settlequill DNS record. All are DNS-only: Render and GitHub Pages issue their
  # own certificates, and DKIM/verification records must never be proxied.
  dns_records = {
    api = {
      name    = "api.${local.base}"
      type    = "CNAME"
      content = var.render_core_host
    }
    status = {
      name    = "status.${local.base}"
      type    = "CNAME"
      content = var.github_pages_host
    }
    mail_verification = {
      name    = "mail.${local.base}"
      type    = "TXT"
      content = "\"${var.brevo_code}\""
    }
    mail_dkim1 = {
      name    = "brevo1._domainkey.mail.${local.base}"
      type    = "CNAME"
      content = "b1.mail-${replace(local.base, ".", "-")}.dkim.brevo.com"
    }
    mail_dkim2 = {
      name    = "brevo2._domainkey.mail.${local.base}"
      type    = "CNAME"
      content = "b2.mail-${replace(local.base, ".", "-")}.dkim.brevo.com"
    }
    mail_dmarc = {
      name    = "_dmarc.mail.${local.base}"
      type    = "TXT"
      content = "\"v=DMARC1; p=none; rua=mailto:rua@dmarc.brevo.com\""
    }
  }
}

# The records were created by hand in Phase 1. Look up their IDs so the import blocks
# below adopt them instead of creating duplicates. Once imported, these lookups and
# imports are no-ops.
data "cloudflare_dns_records" "existing" {
  for_each = local.dns_records

  zone_id = local.zone_id
  type    = each.value.type
  name = {
    exact = each.value.name
  }
}

import {
  for_each = local.dns_records

  to = cloudflare_dns_record.settlequill[each.key]
  id = "${local.zone_id}/${one(data.cloudflare_dns_records.existing[each.key].result).id}"
}

resource "cloudflare_dns_record" "settlequill" {
  for_each = local.dns_records

  zone_id = local.zone_id
  name    = each.value.name
  type    = each.value.type
  content = each.value.content
  ttl     = 1 # automatic
  proxied = false
  comment = "Managed by Terraform (settlequill/deploy/terraform)"
}
