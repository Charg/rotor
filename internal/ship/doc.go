// Package ship builds a repo's default branch at its newest commit after it moves, keeps what the
// build made, and delivers it ([ship] in rotor.toml, config.Ship).
//
// A repo's state is its Record, <data>/state/ship/<repo>.json (Path): the commit last shipped, the
// last build attempt and its outcome (building, built, failed with the output's tail), the kept
// builds, the pending delivery with its retry state, and a person's request for a build. Only this
// package writes it (Update: under the ticket lock, and only when its content changes, since any
// write under state/ wakes the reconciler).
//
// Next is the pure decision of what a repo needs: nothing, a build of the head, or a skip (with
// when set, a move that changes no matching file is recorded as shipped without a build). A
// failed attempt at the head is never retried on its own; a newer head or a Request (rotor ship)
// tries again. DeliveryDue says when the pending delivery is due.
//
// One build or delivery runs at a time across the project: the lane, a flock on
// <data>/state/ship/lane held by the process running it (TryLane, LaneBusy), so a restart of the
// reconciler never starts a second one while the first runs.
//
// Shipper.Build moves the repo's persistent ship worktree (config.ShipWorktree, made on the
// first build with gitx's AddDetached and moved with CheckoutDetached, never through dispatch's
// AddDetached: it holds no slot and runs no setup) to the commit, makes a fresh, empty
// $ROTOR_ARTIFACTS (config.ShipArtifacts/<sha>), runs build with the environment Env names, fails
// on an empty artifacts directory, keeps the newest config.Ship.Keep builds (deleting older ones'
// directories) and queues their delivery, replacing any pending one. Shipper.Deliver runs deliver
// over a kept build; a failure sets the next try with Backoff (1m doubling to a 15m cap).
package ship
