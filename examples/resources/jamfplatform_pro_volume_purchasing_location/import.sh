# Copyright Jamf Software LLC 2026
# SPDX-License-Identifier: MPL-2.0

# Import an existing Volume Purchasing location by its Jamf Pro ID.
#
# An import cannot restore the service token, because Jamf Pro never returns
# it. Omit `service_token` and `service_token_wo_version` to keep the token
# the location already has. The first plan after the import is then
# empty, and no apply sends the token or reclaims the location until you add
# both. Generated configuration (`-generate-config-out`) writes `null` for the
# two attributes, which keeps the stored token too.
terraform import jamfplatform_pro_volume_purchasing_location.example "1"
