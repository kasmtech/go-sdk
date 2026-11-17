// Package sdk is the Go SDK for the Kasm Workspaces API.
//
// New returns a Client whose fields follow kcli's command tree: the call
// for `kcli admin infrastructure zones list` is
// client.Admin.Infrastructure.Zones.List. Path parameters are positional,
// a request body is its model, and query parameters are a *...Params struct
// (nil for none). A method returns the decoded success body, or nothing for
// an operation that replies with none. A paged list also has All, an
// iterator over every page.
//
// Every non-2xx reply is an *Error with the RFC 9457 problem+json fields,
// checked with errors.Is against ErrNotFound, ErrConflict and the other
// status sentinels; a failure before any reply is a *ConnectionError.
//
// The typed methods and the model types (services.gen.go, models.gen.go)
// are generated from the OpenAPI spec and change with it; sdk/surface.txt in
// the source repository lists every method's signature. Do sends any
// operation by path, for what the typed methods do not cover. Package
// profile builds a Client from a kcli profile.
package sdk
