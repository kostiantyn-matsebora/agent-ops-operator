// Package httpmux is the manager's HTTP edge mechanics, kept apart from any
// domain (manager-modulith design D9): building the mux, the bearer-token
// auth wrappers and the leader proxy.
//
// It knows no route and no module. A caller hands it the routes to register,
// the token settings to check and the two questions the leader proxy asks
// (am I the leader, where is the leader), and it holds nothing between
// requests.
package httpmux
