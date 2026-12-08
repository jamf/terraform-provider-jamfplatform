---
page_title: "Importing existing objects"
description: |-
  Why the first plan after an import proposes removing blocks you never wrote, and what applying it does.
---

# Importing existing objects

Import an object Jamf Pro already holds and the first `terraform plan` afterwards often proposes
removing blocks your configuration never mentions:

```
  # jamfplatform_pro_mac_app_store_app.excel will be updated in-place
  # (imported from "2")
  ~ resource "jamfplatform_pro_mac_app_store_app" "excel" {
      - self_service = {
          - install_button_text  = "Install" -> null
          - notification_method  = "Self Service" -> null
        } -> null
      - vpp          = {
          - assign_vpp_device_based_licenses = true -> null
          - total_vpp_licenses               = 5000 -> null
        } -> null
    }

Plan: 1 to import, 0 to add, 1 to change, 0 to destroy.
```

Nothing has gone wrong. On most resources, applying that plan touches the state file and nothing
else: Jamf Pro keeps the values you see above. On [some](#where-the-removal-is-real) it wipes
them. This guide covers both cases and how to settle the plan in each.

## Import records everything Jamf Pro reports

Import reads the whole object and records every optional block Jamf Pro reports, whether or not
your configuration mentions it. An app you imported against a five-line `general` block arrives
with its scope, its Self Service settings and its volume purchasing details alongside.

That is the point of importing. A block left out of state would go unmanaged and unseen, and no
later plan would tell you it was missing.

So state can hold more than your configuration does.

## Terraform then plans towards your configuration

Terraform compares the two and offers to close the gap. Where state holds a block your
configuration does not, Terraform plans to remove it and renders `-> null` on every attribute
inside. That plan describes the state file. It tells you nothing about the object's health.

The same plan appears when you delete a block from a configuration you have been applying for
months. Import is the most common way to meet it, because import is the one operation that fills
state without your having written anything.

## What applying it does

What you do not declare, Terraform does not manage. It leaves an undeclared block out of the
request, Jamf Pro keeps whatever it holds, and the state file is the only thing that changes. The
plan cannot show you that, because a plan renders state.

`jamfplatform_pro_mac_app_store_app`, `jamfplatform_pro_policy` and
`jamfplatform_pro_restricted_software` each carry an acceptance test that drops a block, applies,
and then reads the object back from Jamf Pro. Every value the block held is still there.

This is what lets you split management of one object. Declare the scope and let the help desk own
the Self Service description. Declare a policy's packages and leave its icon to whoever chose it.
Anything you leave out is yours to change in the admin UI, and later plans stay quiet about it.
Anything you declare, Terraform owns: change it in the admin UI and the next plan reports drift.

Dropping a whole block is not always the same as dropping a field inside one. On several resources
Terraform writes an omitted field empty when you declare the block around it, which clears the
value, while omitting the block leaves everything in it alone. Each attribute's own description
says which applies, so check the field before you trust the block-level answer.

## Where the removal is real

!> **On the resources below, Terraform clears what you leave out instead of keeping it.** The plan
reads identically to the harmless one above. The outcome does not.

| Resource | What a proposed removal really removes |
|---|---|
| `jamfplatform_pro_app_installer` | Terraform writes the notification and Self Service settings whole, so Jamf Pro resets both blocks to their defaults. The description, the deadline and the notification messages go with them. |
| `jamfplatform_security_cloud_uem_connect` | Terraform writes the sync settings whole, so Jamf Security Cloud resets `user_data_field_mapping` and `group_membership_mapping` to their defaults. |
| `jamfplatform_pro_advanced_computer_search`, `jamfplatform_pro_advanced_user_search` | `criteria` and `display_fields`. Leave either out and the search has none. |
| `jamfplatform_pro_class` | `students` and `teachers`. Leave either out and the class has none. |
| `jamfplatform_pro_user_extension_attribute` | `description`. |
| `jamfplatform_pro_mobile_device_enrollment_profile` | `description`, and every field you leave out of a `location` or `purchasing` block you declare. |
| `jamfplatform_pro_printer` | Every optional text field: `cups_name`, `category`, `info`, `location`, `model`, `notes`, `os_requirements`, `ppd` and `uri`. |
| `jamfplatform_pro_network_segment` | `building`, `department` and their override settings. |
| `jamfplatform_pro_directory_binding` | `domain`, `username` and `computer_ou`. |
| `jamfplatform_security_cloud_ztna_app` | `hostnames`, `direct_ips_and_subnets` and `routing_overrides`. |

On these, declare what you want to keep before you apply. The plan lists the values at
stake.

## Seeing what an import will hold

Write the import block, run `terraform plan`, and read it before you write any more configuration.
The plan lists every value Jamf Pro holds for the object. Copy across what you want Terraform to
manage and leave the rest out.

`terraform plan -generate-config-out=<file>` writes a starting configuration for you. It declares
everything, so trim it rather than applying it as generated.

Generated configuration has two gaps to fill before you apply it:

- A value Jamf never returns, such as a token or password, comes out as `null` or as the masked
  text Jamf shows in its place. Replace it with the real value or remove it, as the resource's
  Import section describes.
- `jamfplatform_pro_patch_software_title` declares every assigned version in `version_packages`,
  which import does not record. The first plan shows them being added. Applying it changes nothing
  in Jamf Pro.

A whole tenant is a bigger job than one object.
[Jamformer](https://concepts.jamf.com/en/concepts/jamformer/) does that job: the CLI discovers what
your tenant holds across more than 100 resource types, writes the import blocks, generates the
configuration, and rewrites cross-resource references for you. Read and trim what it hands you
before you apply any of it. It is a first draft.

Everything on this page applies to that draft. Jamformer declares the optional blocks it found, so
trimming one is the same decision as leaving it out by hand.

## Settling the plan

Two ways, and which one is right depends on the resource.

Declare what you want to keep. Copy the values out of the plan output into your configuration, then
re-plan. The removal disappears, because state and configuration now agree, and Terraform manages
those blocks from then on. **This is the only safe route on the resources above.**

Or apply once and let state converge. The removal applies, state drops the blocks, and every later
plan is clean. Nothing in Jamf Pro moves. Choose this where you want the object co-managed, and
only on a resource that preserves an undeclared block.

Either way it is a one-time cost. A later read does not put the blocks back, so the plan settles
once and stays settled.

## Certificate blocks import differently

A block holding a certificate is its own case, because Jamf Pro reports no readable copy of a
keystore, a password, or the version counter that triggers a re-send. Each certificate-bearing
resource documents what its own import restores, and what the first apply afterwards sends, in its
Import section. Read that section before importing one.

Two resources never fill a certificate block on import. Both are deliberate.

`jamfplatform_pro_sso_settings` leaves `signing_certificate` unset even when your tenant holds a
certificate. Declaring that block is how you hand the certificate to Terraform to manage. If import
handed it over for you, later dropping the block would delete your tenant's signing certificate.
Omit the block and Jamf Pro keeps the stored certificate.

`jamfplatform_pro_user_initiated_enrollment_settings` leaves `mdm_signing_certificate` and
`developer_certificate` unset because nothing survives to restore them from. Jamf Pro reports
neither the keystore filename nor the rotation version for a stored signing identity. Omit a block
and the stored certificate stays put. To remove one, turn off the toggle that governs it.

## Configuration profiles the provider refuses to import

`jamfplatform_pro_macos_configuration_profile` and
`jamfplatform_pro_mobile_device_configuration_profile` refuse to import a profile if a Terraform
write would change its payload in Jamf Pro. The error reads "This profile cannot be managed by
Terraform". It names the profile and up to three of the values at fault, and shows each value as
Jamf Pro holds it now and as Jamf Pro would hold it after a write. The provider imports nothing
and changes nothing in Jamf Pro.

The cause is an `&`, a `<`, a line feed or a tab in a text value of the payload. You can build a
profile with those characters in the Jamf Pro admin UI. For most payload types, a write through
the API stores `&` as `&amp;` and `<` as `&lt;`, and deletes line feeds and tabs. Had the provider
imported the profile, your first apply to it, even a rename, would rewrite the payload that way.
Jamf Pro would then reject the original value through the API, and you could repair the profile
in the admin UI alone.

No setting overrides the refusal. You have two options:

- Remove the characters the error names in the Jamf Pro admin UI, then import again.
- Leave the profile out of Terraform and read it with the data source of the same name.

The provider runs this check for `terraform import` and for an `import` block. When you generate
configuration for many profiles with `terraform query`, the provider leaves out each profile it
would refuse, generates the rest, and prints one warning that lists up to twenty of the profiles
it skipped. Import a skipped profile on its own to see which value is at fault.

The check runs at import alone. The provider keeps refreshing a profile Terraform manages, so you
can still see drift in it and still remove it.
