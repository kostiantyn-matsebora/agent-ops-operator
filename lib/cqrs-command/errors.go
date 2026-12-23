package command

import "errors"

// ErrNotFound is returned by GetTask for a UID no backend ever issued or
// that has since been swept out of retention.
var ErrNotFound = errors.New("command: task not found")

// ErrLeaseLost is returned by Settle and Fail when leaseToken does not match
// the task's current lease: already settled, reclaimed as lapsed and handed
// to another consumer, or never leased at all. A duplicate, at-least-once
// completion of already-finished work is exactly this error, and a caller
// treats it as a no-op rather than a failure.
var ErrLeaseLost = errors.New("command: lease lost")

// ErrUnknownQueue is returned by Submit and Claim for a (Queue, Kind) pair
// Resolve does not find in DefaultInventory.
var ErrUnknownQueue = errors.New("command: unknown queue")

// ErrNotOffered is returned by Acknowledge for a message the queue holds but is
// not offering: blocked behind an unfinished message of its key, backing off, or
// already finished.
var ErrNotOffered = errors.New("command: message not offered")

// ErrInvalidRequest is returned by Submit for a request missing a field the
// contract requires (CommandID, Key).
var ErrInvalidRequest = errors.New("command: invalid request")
