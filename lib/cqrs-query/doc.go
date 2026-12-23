// Package query is the query processor of the shared CQRS library.
//
// A QueryProcessor runs a typed query's one registered handler and returns
// its data. It changes no state, is not delivered through the async
// transport, and is not recorded as a task. This module requires cqrs and
// never cqrs-command, so a query handler cannot reach the command processor.
package query
