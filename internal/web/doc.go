// Package web provides tgshelf's built-in administration dashboard using only the Go
// standard library (net/http, embed, encoding/json).
//
// The dashboard exposes:
//   - Overview & statistics (runtime status, task counts, disk capacity, per-tag storage)
//   - Download task monitoring (live progress, speed, filtering, cancel, history purge)
//   - Download directory browser (SafeJoin-guarded browsing, inline media preview, Range download, delete)
//   - System info & recent log viewer (strictly redacted, never exposing secrets)
package web
