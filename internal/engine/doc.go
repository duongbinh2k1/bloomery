// Package engine implements the workflow engine: pure reconcile, apply, workers, timers, sweeper (DESIGN §9).
//
// Files named reconcile*.go must not perform I/O; they receive now as a parameter.
package engine
