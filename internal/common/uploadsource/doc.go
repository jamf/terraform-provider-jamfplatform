// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

// Package uploadsource is what a resource that uploads a file needs to read it
// from a local path, an http(s) URL or cloud storage, and to tell at plan time
// whether it has changed. It sits above internal/common/files, which owns local
// paths and plain URLs, and internal/common/filesources, which owns s3:// and
// azblob://, and it holds the parts that do not depend on what the file is for.
//
// jamfplatform_pro_package and jamfplatform_pro_mobile_device_app are its
// consumers. What each does with the bytes differs and stays in the resource:
// a package compares them with the hashes Jamf Pro holds, and an app has no
// read-back and compares them with a checksum or a marker alone.
//
//   - Open and Preflight read a source and refuse one that cannot be read, with
//     the dispatch over the five kinds of source in one place.
//   - Problem turns a read failure into a diagnostic naming what the user can
//     act on, worded for the consumer through Labels.
//   - PlanMarkerVerdict and Examine decide, for a cloud storage source, what the
//     plan says about the object's ETag marker, so two resources cannot disagree
//     about when an unchanged object counts as unchanged.
package uploadsource
