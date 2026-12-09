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
          { app_name = "Google Chrome" },
          {
            app_name = "Slack"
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

Computers need macOS 14 or later. When the blueprint's scope includes a computer on macOS 26.1 or earlier, add only one app per blueprint. Jamf Pro does not enforce that limit when you save, and the provider cannot see the operating systems in scope, so it does not check it either. See Jamf's [App Catalog app management limitations](https://learn.jamf.com/r/en-US/jamf-pro-blueprints-configuration-guide/Jamf_App_Catalog_App_Management_Limitations).

An app already distributed with an MDM install command comes under the blueprint's management once the blueprint deploys, and those commands then fail for it. Removing the app from the blueprint, or from scope, returns it to MDM management and deletes it from the computer.

## Naming an app

An app is named, never numbered. Write `app_name` exactly as the catalog lists it, including case. The provider finds the app's ID and reports it as `app_id`. Two names that differ only in case are different names, and `Google chrome` is refused.

The [`jamfplatform_pro_app_installer_titles`](../data-sources/pro_app_installer_titles) data source lists the names.

Reading the names needs read access to **App Installers**, listed under the resource's conditional permissions. Without it the plan warns and the apply fails.

## Immediate and scheduled

Omit `maintenance_windows` for **Immediate**: a computer starts downloading the app as soon as a new version is available.

Declare one to ten windows for **Scheduled**: downloads start only while a window is open. When a window opens, every computer in scope becomes eligible at once, and each waits a random delay of up to 15 minutes before it starts. Each window has a `recurrence`.

A window gates the start of a download, not the install. An app that is open installs when the user quits it, even after the window has closed, and an update stays pending for as long as the app stays open. No setting limits that wait.

| `recurrence` | Also set | Not allowed |
|---|---|---|
| `daily` | | `repeat_every_weeks`, `week_days`, `month_days` |
| `weekly` | `repeat_every_weeks` (1–4), `week_days` | `month_days` |
| `monthly` | `month_days` (1–31) | `repeat_every_weeks`, `week_days` |

Times are `HH:mm:ss` on a 24-hour clock, for example `22:00:00`. An `end_time` earlier than `start_time` closes the window the next day. Omit `time_zone` for **Local computer time**, where each computer uses its own clock, or name an IANA zone such as `Europe/London` so every computer opens the window at the same moment. That moment is worked out from each computer's own time and time zone setting, so a computer with a wrong clock opens the window at the wrong time. After an `end_date`, apps receive no updates until the schedule changes. The plan checks each rule above, and that `end_date` is not before `start_date`.

## Apps Jamf Pro lists but the catalog lacks

App Installers lists more titles than the Jamf App Catalog carries, and nothing on a title says which are in it. A name can therefore resolve and still be one a blueprint cannot install.

During `terraform plan` the provider asks the blueprints service about every app in a component the plan adds or changes. It sends one request that cannot create anything, and reports an app the catalog lacks against that app's `app_name`:

```text
Error: App is not in the Jamf App Catalog

  with jamfplatform_blueprints_blueprint.apps,
  on main.tf line 14, in resource "jamfplatform_blueprints_blueprint" "apps":
  14:           { app_name = "Example App" },

"Example App" is a title Jamf Pro lists for App Installers, but the Jamf App
Catalog does not carry it, so a blueprint cannot install it.
```

The check:

- Runs only for a create, or an update that changes that block's `app_catalog`. A plan that changes nothing, a refresh and a destroy never run it, so a title that later leaves the catalog does not fail a plan that changes nothing.
- Skips an `app_name` Terraform cannot know until apply.
- Turns an unreadable answer into a warning. The apply reports the same errors.
- Is on by default. Set `validate_app_catalog = false` in the provider block, or `JAMFPLATFORM_VALIDATE_APP_CATALOG=false`, to stop it. The apply still refuses an app the catalog lacks.

A title two catalog entries share a name for cannot be named. Declare the component as a `raw_component` and use the title ID.

## Importing

An imported blueprint reads each app's name back from the titles list. An app the list no longer names is reported with a warning and its `app_name` left empty, so the next plan proposes the configured name.
