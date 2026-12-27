output "neon_project_id" {
  description = "Neon project ID."
  value       = neon_project.settlequill.id
}

output "neon_database_host_pooler" {
  description = "Pooled Postgres host for application connections."
  value       = neon_project.settlequill.database_host_pooler
}

output "dns_records" {
  description = "Managed DNS records, by key."
  value       = { for k, r in cloudflare_dns_record.settlequill : k => "${r.type} ${r.name} -> ${r.content}" }
}
