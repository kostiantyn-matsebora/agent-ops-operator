// Package httptransport is the inbound HTTP transport of the shared CQRS
// library: it serves registered commands and queries over HTTP. It is a
// separate module — the processors stay transport-agnostic.
//
// It owns the mechanics every route shares: decode the request, call the
// processor (Send/Post/Execute), encode the response, map a refusal code to
// an HTTP status, answer an async command 202 Accepted with a Location link
// to its status, and serve the execution-status tracking endpoint.
//
// Each route declares a wire-shape-preserving binding (method, path, request
// decoder, response encoder). The transport supplies the mechanics; the
// binding supplies the shape. Auth stays the component's own.
package httptransport
