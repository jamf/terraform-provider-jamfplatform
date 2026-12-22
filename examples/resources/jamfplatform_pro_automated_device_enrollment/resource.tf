# Manages a Jamf Pro Automated Device Enrollment (ADE) instance.
#
# `server_token` is `WriteOnly`. The contents of the `.p7m` server token
# downloaded from Apple School Manager / Apple Business are sent to
# Jamf Pro on writes but never persisted in Terraform state. `file()` reads the
# file as downloaded; `filebase64()` is accepted too.
# Creating the instance needs both `server_token` and `server_token_wo_version`.
# Bump `server_token_wo_version` to rotate the stored token on the next apply,
# or remove both to keep the token Jamf Pro already holds.
#
# The token is generated against a tenant-specific MDM public key. Pull the
# tenant's key with the companion data source
# `jamfplatform_pro_automated_device_enrollment_public_key`, upload it to
# Apple School Manager / Apple Business, then download the `.p7m` Apple generates.
resource "jamfplatform_pro_automated_device_enrollment" "prod" {
  name                    = "ade-prod"
  server_token            = file("${path.module}/tokens/ade-prod.p7m")
  server_token_wo_version = 1
  token_file_name         = "ade-prod.p7m"

  # site_id and supervision_identity_id are optional. Omit to let Jamf Pro
  # decide; it emits the sentinel "-1" when unset.
  # site_id                 = "1"
  # supervision_identity_id = "1"
}

output "ade_prod_id" {
  value = jamfplatform_pro_automated_device_enrollment.prod.id
}

output "ade_prod_token_expiration" {
  value = jamfplatform_pro_automated_device_enrollment.prod.token_expiration_date
}
