---
page_title: "Blueprint App Catalog"
description: |-
  Install and update Jamf App Catalog apps from a blueprint, immediately or in maintenance windows.
---

# Blueprint App Catalog

The `app_catalog` attribute of a [`jamfplatform_blueprints_blueprint`](../resources/blueprints_blueprint) component block installs Jamf App Catalog apps on the computers the blueprint targets and keeps them up to date. It is the **Jamf App Catalog** component in the blueprint editor.

```hcl
resource "jamfplatform_blueprints_blueprint" "apps" {
  name          = "Managed apps"
  deployed      = true
  device_groups = [jamfplatform_device_group.engineering_macs.id]

  component_blocks = [
    {
      name = "Apps"
      app_catalog = {
        apps = [
          { app_id = "0BC" }, # Google Chrome
          {
            app_id = "0C9" # Slack
            maintenance_windows = [{
              start_time         = "22:00:00"
              end_time           = "06:00:00"
              recurrence         = "weekly"
              repeat_every_weeks = 1
              week_days          = ["saturday", "sunday"]
              start_date         = "2026-12-10"
            }]
          },
        ]
      }
    },
  ]
}
```

## Requirements

See Jamf's [App Catalog app management limitations](https://learn.jamf.com/r/en-US/jamf-pro-blueprints-configuration-guide/Jamf_App_Catalog_App_Management_Limitations) for operating system requirements and how the blueprint takes over apps installed another way.

## Naming an app

Set `app_id` to the app's ID, which is case-sensitive: `09C` is found and `09c` is not. The blueprint stores only the ID, so add a comment beside each one to keep the configuration readable.

There are two ways to find an ID.

### App Installers titles data source

The [`jamfplatform_pro_app_installer_titles`](../data-sources/pro_app_installer_titles) data source lists the ID of most titles. The App Installers titles and the Jamf App Catalog do not match exactly, so first check in Jamf Pro that the app is available in the blueprint editor's **Jamf App Catalog** component. The data source needs read access to **App Installers**.

```hcl
data "jamfplatform_pro_app_installer_titles" "all" {}

locals {
  app_ids = { for title in data.jamfplatform_pro_app_installer_titles.all.titles : title.title_name => title.id... }
}
```

Then write `app_id = one(local.app_ids["Google Chrome"])`. The `...` collects the IDs of titles that share a name into a list, and `one()` returns the single ID or fails if the name is shared.

### Direct lookup

This works for any app, including the ones the data source does not list, such as Workbrew. Add the app to a blueprint in Jamf Pro, then read the ID back from that blueprint.

With `jamf-cli`, using a Platform API profile:

```sh
jamf-cli pro blueprints get --name "My blueprint" | jq -r '.. | .appId? // empty'
```

Or with the `jamfplatform_blueprints_blueprint` data source and an `output`:

```hcl
data "jamfplatform_blueprints_blueprint" "ui" {
  name = "My blueprint"
}

output "app_catalog_ids" {
  value = flatten([
    for block in data.jamfplatform_blueprints_blueprint.ui.component_blocks : [
      for component in block.component : [for app in jsondecode(component.configuration["apps"]) : app.appId]
      if component.identifier == "com.jamf.alme"
    ]
  ])
}
```

Write the ID into `app_id`.

## Immediate and scheduled

Omit `maintenance_windows` for **Immediate**. Declare one to ten windows for **Scheduled**, each with a `recurrence`. For how the App Catalog applies these settings on a computer, see Jamf's [Blueprints configuration guide](https://learn.jamf.com/r/en-US/jamf-pro-blueprints-configuration-guide).

| `recurrence` | Also set | Not allowed |
|---|---|---|
| `daily` | | `repeat_every_weeks`, `week_days`, `month_days` |
| `weekly` | `repeat_every_weeks` (1–4), `week_days` | `month_days` |
| `monthly` | `month_days` (1–31) | `repeat_every_weeks`, `week_days` |

Times are `HH:mm:ss` on a 24-hour clock, for example `22:00:00`. An `end_time` earlier than `start_time` closes the window the next day. Omit `time_zone` for **Local computer time**, where each computer uses its own clock, or name an IANA zone such as `Europe/London` so every computer opens the window at the same moment.

## Checking an ID

During `terraform plan` the provider asks the blueprints service about every app in a component the plan adds or changes. It sends one request that cannot create anything, and reports an ID the catalog lacks against that app's `app_id`:

```text
Error: App is not in the Jamf App Catalog

  with jamfplatform_blueprints_blueprint.apps,
  on main.tf line 14, in resource "jamfplatform_blueprints_blueprint" "apps":
  14:           { app_id = "NOSUCHAPP1" },

The Jamf App Catalog carries no app with ID "NOSUCHAPP1", so a blueprint cannot
install it. IDs are case-sensitive.
```

The check:

- Runs for a create, or an update that changes that block's `app_catalog`.
- Skips an `app_id` Terraform cannot know until apply.
- Warns, and the plan continues, when it cannot get an answer.
- Is on by default. Set `validate_app_catalog = false` in the provider block, or `JAMFPLATFORM_VALIDATE_APP_CATALOG=false`, to stop it.

## Moving from App Installers

A [`jamfplatform_pro_app_installer`](../resources/pro_app_installer) deployment and an `app_catalog` entry use the same title IDs, so the `app_title_id` the deployment reports is the `app_id` to write. Two things can block a move.

- **The catalogs differ.** A title App Installers deploys may be absent from the Jamf App Catalog. The plan reports it, and that app stays on App Installers.
- **Self Service.** `app_catalog` does not offer Self Service delivery. An app users install on demand stays on App Installers until it does.

Do not leave the same app in both, and try the move on a small device group first. See Jamf's [App Catalog app management limitations](https://learn.jamf.com/r/en-US/jamf-pro-blueprints-configuration-guide/Jamf_App_Catalog_App_Management_Limitations) for what happens to an app another method installed.
