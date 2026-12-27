# The Neon project already exists (created in the console during Phase 1), so it is
# imported, not created. Every attribute below matches the live project; a mismatch on
# pg_version, region or the default branch would force a replacement, which
# prevent_destroy turns into a plan error instead of a deleted database.
import {
  to = neon_project.settlequill
  id = "quiet-queen-39750378"
}

resource "neon_project" "settlequill" {
  name       = "settlequill"
  org_id     = "org-damp-sun-70867270"
  region_id  = "aws-us-east-2"
  pg_version = 18

  # Free plan restore window: 6 hours.
  history_retention_seconds = 21600

  branch {
    name          = "production"
    database_name = "neondb"
    role_name     = "neondb_owner"
  }

  lifecycle {
    prevent_destroy = true
  }
}
