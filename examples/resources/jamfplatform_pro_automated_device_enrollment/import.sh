# Copyright Jamf Software LLC 2026
# SPDX-License-Identifier: MPL-2.0

# Import an existing Automated Device Enrollment instance by its Jamf Pro ID.
#
# Jamf Pro never returns the server token, so an import cannot restore
# `server_token` or `server_token_wo_version`. Leave both out of your
# configuration and Terraform keeps the token Jamf Pro already holds: the first
# plan after the import is empty and the first apply uploads nothing.
# Configuration written by `terraform plan -generate-config-out` sets both to
# `null`, which has the same effect.
#
# To replace the token later, add both attributes. That apply uploads the token
# and waits for a fresh Apple sync.
terraform import jamfplatform_pro_automated_device_enrollment.example "1"
