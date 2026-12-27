variable "zone_name" {
  description = "Cloudflare zone that holds every Settlequill hostname."
  type        = string
  default     = "anthonytomas.com"
}

variable "app_subdomain" {
  description = "Subdomain under the zone used by Settlequill (api., status., mail. live below it)."
  type        = string
  default     = "settlequill"
}

variable "render_core_host" {
  description = "Render hostname of the Go core service."
  type        = string
  default     = "settlequill-core.onrender.com"
}

variable "github_pages_host" {
  description = "GitHub Pages host that serves the Upptime status site."
  type        = string
  default     = "aanthonytomas.github.io"
}

variable "brevo_code" {
  description = "Brevo domain verification code (public; it is published in DNS)."
  type        = string
  default     = "brevo-code:fbbe38b34636a2a183bab14e19c0298f"
}
