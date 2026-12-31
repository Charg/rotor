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
// AddDetached: it holds no slot and runs no setup) to the commit, runs build with the environment
// Env names, its $ROTOR_ARTIFACTS a fresh, empty StagingDir renamed to ArtifactsDir
// (config.ShipArtifacts/<sha>) only once the build passed, so a failed rebuild of a kept commit
// leaves that build whole. It fails on an empty artifacts directory, keeps the newest
// config.Ship.Keep builds (deleting older ones' directories) and queues their delivery, replacing
// any pending one. A build of the branch's head always becomes Shipped, whatever its history (a
// force-push included); a pinned build (Attempt.Pinned: a Request naming that commit, rotor ship
// --sha) is kept and delivered first (Delivery.Requested) without moving Shipped. Shipper.Deliver runs deliver
// over a kept build; a failure sets the next try with Backoff (1m doubling to a 15m cap). Both
// run inside a ship terminal: rotor ship run --repo <repo> (--sha <sha> | --deliver <sha>).
//
// Hook is the reconciler's ship hook (reconcile.ShipHook). Observe reads a repo's Facts: its
// record and default branch head (<remote>/<default>, fetched at most every DefaultFetchEvery, or
// the local default branch without a remote or under merge_policy local without local_push).
// Start claims the build (Attempt building) or delivery (Delivery.Started) in the record first,
// refusing with ErrBusy while the lane is taken or a ship terminal of the repo is live, closes the
// repo's finished ship terminals, then opens tab Tab (ship-<repo>): a plain terminal running rotor
// ship run in the repo's main checkout, labelled hc.RoleShipper and hc.LabelRepo, never
// hc.LabelJob. A failed start puts the record back. The claim leaves a Request in place: the build
// clears it once it runs (Attempt.Ran). MarkLost ends a build or delivery whose process went
// without a result: a build that ran fails, a claim that never ran is cleared so the next pass
// tries it again (no ship-failed for a build that never ran), and the delivery counts a failed try.
//
// A person asks for work through RequestBuild (rotor ship, the board's S: a Request that Next
// builds next, even a commit that failed) and Redeliver (rotor ship deliver, the board's L: the
// pending delivery replaced by a kept build's, refused with ErrDelivering while a try runs). Both
// only write the record; the reconciler starts the work.
//
// Previews ([preview], config.Preview; the record, environment and teardown in the leaf package
// internal/ship/preview) build a merging job's branch head in the job's own worktree through the
// same lane, ship going first. NextPreview is the pure decision for one job: nothing, a build of
// the head (entered merging, a new head, back in merging after a failed build was sent back, or a
// person's request), or a skip when the job's diff against its base matches no when glob.
// Hook.ObservePreview reads a job's PreviewFacts (its head, record and, with when set, its diff);
// Hook.StartPreview claims a build or delivery in the job's preview record and opens tab
// PreviewTab (preview-<NNNNN>), a plain terminal running rotor ship run --job <NNNNN> in the main
// checkout, labelled hc.RolePreviewer, hc.LabelRepo and hc.LabelPreview, never hc.LabelJob (it is
// neither the job's worker nor a judge). Previewer.Build runs [preview] build in the worktree with
// preview.Env, into a fresh preview.StagingDir renamed over preview.ArtifactsDir once it passed
// (only the current head's build is kept), and queues its delivery; a worktree no longer at the
// head asked for is ErrHeadMoved and clears the claim. Previewer.Deliver retries with Backoff like
// a ship delivery. MarkPreviewLost retries a build whose process went without a result until
// MaxLostStarts in a row fail it; SkipPreview records a skipped head. Preview events are logged on
// the job's own key (preview.Log).
//
// Every outcome is logged as "ship: ..." on the repo's event key (EventKey, ship:<repo>): a build
// started (by the reconciler), built, failed, skipped, delivering, delivered and a failed delivery.
package ship
