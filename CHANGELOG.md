# Changelog

## [0.7.1](https://github.com/Charg/rotor/compare/v0.7.0...v0.7.1) (2027-01-02)


### Bug Fixes

* **deps:** update module github.com/charmbracelet/x/ansi to v0.12.1 ([#152](https://github.com/Charg/rotor/issues/152)) ([3da49fc](https://github.com/Charg/rotor/commit/3da49fce8ebecb070eb1b00a6674518d51169791))

## [0.7.0](https://github.com/Charg/rotor/compare/v0.6.0...v0.7.0) (2027-01-02)


### Features

* **board-json:** Shared board logic package and rotor board --json ([#160](https://github.com/Charg/rotor/issues/160)) ([ac3d04c](https://github.com/Charg/rotor/commit/ac3d04cfc3895dd0cc5882f72c6af2bc27db975b))
* **director-authority:** Goal director 2/6: what a director may do to jobs ([#144](https://github.com/Charg/rotor/issues/144)) ([e468a72](https://github.com/Charg/rotor/commit/e468a72967617f25cf13c3e7a9a89b6cff1ad5ca))
* **director-ticks:** Goal director 5/6: director ticks ([#147](https://github.com/Charg/rotor/issues/147)) ([c4454c1](https://github.com/Charg/rotor/commit/c4454c11351008d40f31df5649f496676c7dde47))
* **failed-pr-merged:** A failed job whose PR was merged moves to done by itself ([#158](https://github.com/Charg/rotor/issues/158)) ([8f7bf91](https://github.com/Charg/rotor/commit/8f7bf91b63861c4d228f9eafe97aff0ecd716202))
* **goal-shares:** Goal director 3/6: weighted worker shares and goal holds ([#145](https://github.com/Charg/rotor/issues/145)) ([1fdc2ed](https://github.com/Charg/rotor/commit/1fdc2ed228b8af04c97d4c3b351a93c147a1fc26))
* **goal-spend-measure:** Goal director 4/6: live goal spend and the measure runner ([#146](https://github.com/Charg/rotor/issues/146)) ([bed1c6e](https://github.com/Charg/rotor/commit/bed1c6ea0bd8eaf9d4941b8becdeaddf4f61aa6d))
* **goals-board:** Goal director 6/6: the Goals view on the board ([#148](https://github.com/Charg/rotor/issues/148)) ([7d407fd](https://github.com/Charg/rotor/commit/7d407fd341bbe687341fe8884e5a075ae37a5619))
* **goals-model:** Goal director 1/6: goals, their state machine and rotor goal commands ([#142](https://github.com/Charg/rotor/issues/142)) ([17a30af](https://github.com/Charg/rotor/commit/17a30aff66bde4ab20b508d1c7c94c3341801bc4))
* **herdr-mod-polish:** Polish the herdr-app mod: list, detail and header ([#163](https://github.com/Charg/rotor/issues/163)) ([8013c91](https://github.com/Charg/rotor/commit/8013c919e658cac92ae03493ef5e4548aadab305))
* **herdr-mod:** A herdr-app mod for the rotor board ([#161](https://github.com/Charg/rotor/issues/161)) ([c007ae5](https://github.com/Charg/rotor/commit/c007ae546fc31f46b74b7ff642c4ecbb73505bae))
* **mod-uninstall:** Add rotor mod uninstall ([#164](https://github.com/Charg/rotor/issues/164)) ([3396280](https://github.com/Charg/rotor/commit/3396280d1c63e6f412a630cb3b5733cf6df31412))
* **park-failed:** Park a failed job that was never dispatched back to draft ([#159](https://github.com/Charg/rotor/issues/159)) ([913b0eb](https://github.com/Charg/rotor/commit/913b0eb0581e0b41c3dcf3508ebc5812a8ac03df))
* **preview:** Build and deliver a per-job preview before it lands ([preview]) ([#156](https://github.com/Charg/rotor/issues/156)) ([48310ff](https://github.com/Charg/rotor/commit/48310ffef5938e9c817c04e13e9215d0f0015c8e))
* **reviewer-when:** Reviewers run only where the diff touches their paths; kept results go stale when their config changes ([#157](https://github.com/Charg/rotor/issues/157)) ([e8490fe](https://github.com/Charg/rotor/commit/e8490fef4f12e9b6791d96887166c49b14b3a744))
* **ship:** Build and deliver the latest default branch after it moves ([ship]) ([#155](https://github.com/Charg/rotor/issues/155)) ([625c13a](https://github.com/Charg/rotor/commit/625c13ad598776f13a3e31f80890cbc283a19eb5))
* **spike-proposals:** Spikes return proposals, triaged with the planner ([#149](https://github.com/Charg/rotor/issues/149)) ([7e39bdc](https://github.com/Charg/rotor/commit/7e39bdce9eed281e073346b5a076fcf4ed48107d))
* **tui-copy:** Select and copy text in the board's right-hand pane ([#139](https://github.com/Charg/rotor/issues/139)) ([74b41fc](https://github.com/Charg/rotor/commit/74b41fc49adeb995e897a9734e384803457ac425))


### Performance Improvements

* **cost-find-fast:** Find a session's transcript without globbing every Claude project dir ([#141](https://github.com/Charg/rotor/issues/141)) ([3fa62e8](https://github.com/Charg/rotor/commit/3fa62e8d3a2ccf642688202ceae2e54f9a067a76))

## [0.6.0](https://github.com/Charg/rotor/compare/v0.5.0...v0.6.0) (2026-12-17)


### Features

* **agent-inbox:** Messages reach a working agent at its next tool call ([#128](https://github.com/Charg/rotor/issues/128)) ([4da0aad](https://github.com/Charg/rotor/commit/4da0aad4ed6b839c95c44a2a3c7354788a9e0740))
* **behind-prs:** Bring every open PR up to date as soon as another job lands ([#129](https://github.com/Charg/rotor/issues/129)) ([6777579](https://github.com/Charg/rotor/commit/6777579a04cd2ba0471c41a2f0c944e1de1f6b9a))
* **cancelled-checks:** Re-run cancelled checks without spending a worker attempt ([#125](https://github.com/Charg/rotor/issues/125)) ([5122db9](https://github.com/Charg/rotor/commit/5122db93d4ebcbc09ad2e18502349d3770b6dc96))
* **doctor-versions:** doctor says which tools are behind their latest release ([#131](https://github.com/Charg/rotor/issues/131)) ([766c97a](https://github.com/Charg/rotor/commit/766c97ad38d5b3934698d22689a35a87bbbb9405))
* **local-auto-accept:** Auto-accept for local squash-and-push ([#133](https://github.com/Charg/rotor/issues/133)) ([6528872](https://github.com/Charg/rotor/commit/65288729d3af34bfb2d4eee7ee0d02d1d0d12967))
* **local-squash-push:** Squash-merge and push for merge_policy local ([#132](https://github.com/Charg/rotor/issues/132)) ([23835a3](https://github.com/Charg/rotor/commit/23835a38a33ac20b44bda4211c9cd34c6b417159))
* **park-ready:** Park a ready job back to draft ([#135](https://github.com/Charg/rotor/issues/135)) ([044ccea](https://github.com/Charg/rotor/commit/044ccea43350922e27949f2a52ea865cede320d7))
* **reap-delete-branch:** rotor reap --delete-branch, separate from --force ([#124](https://github.com/Charg/rotor/issues/124)) ([09a9850](https://github.com/Charg/rotor/commit/09a98507d3fa4eb4c18f32ae3d7dd1eeaf2089f8))
* **retry-resume:** A retried job resumes on its own branch and worktree ([#120](https://github.com/Charg/rotor/issues/120)) ([bacb1fa](https://github.com/Charg/rotor/commit/bacb1faf81b29c9b716470e372217ea1cbf60cac))
* **usage-limit-hold:** Hold every agent while the account is over its usage limit ([#122](https://github.com/Charg/rotor/issues/122)) ([30282d4](https://github.com/Charg/rotor/commit/30282d461be723541a24a36fd0c96880990ec41f))
* **worktree-slots:** Give each worktree a numbered slot for its services ([#130](https://github.com/Charg/rotor/issues/130)) ([aaed1ad](https://github.com/Charg/rotor/commit/aaed1adf80372be908240a16f33244f74cb607a3))


### Bug Fixes

* **shaper-primary-checkout:** A shaping session for a job in a non-primary repo gets no SessionStart hook ([#134](https://github.com/Charg/rotor/issues/134)) ([c15dedc](https://github.com/Charg/rotor/commit/c15dedc0144073a5684c395db9b2161ea128859b))

## [0.5.0](https://github.com/Charg/rotor/compare/v0.4.0...v0.5.0) (2026-12-15)


### Features

* **diff-holds:** Release touches holds by a merging job's real diff ([#111](https://github.com/Charg/rotor/issues/111)) ([291a834](https://github.com/Charg/rotor/commit/291a834c6e6556ee3dc44e274584a2d171c89c9e))
* **managed-skills:** rotor owns its installed skills and keeps them current ([#112](https://github.com/Charg/rotor/issues/112)) ([fbbdbc5](https://github.com/Charg/rotor/commit/fbbdbc54b5888f1de97b5e0a79c1d05ccc426e7e))
* **shared-touches:** Shared paths that never hold a job ([#109](https://github.com/Charg/rotor/issues/109)) ([7a99df9](https://github.com/Charg/rotor/commit/7a99df92a629d334b46b3ba1070f6ec58b3f34da))
* **stale-worktrees:** Find and reap worktrees rotor left behind ([#113](https://github.com/Charg/rotor/issues/113)) ([3a3e596](https://github.com/Charg/rotor/commit/3a3e596b3ed2d2d356625df4851cb83ea1bcc2d9))
* **tracker-refs:** Link jobs to external tracker issues (Jira, Linear) ([#114](https://github.com/Charg/rotor/issues/114)) ([96dab1e](https://github.com/Charg/rotor/commit/96dab1e813e99d1d4b95a817398f0417bf18562b))


### Bug Fixes

* **breaking-title:** Breaking PR titles put `!` before the scope ([#115](https://github.com/Charg/rotor/issues/115)) ([ce81165](https://github.com/Charg/rotor/commit/ce811654221da21e524f2a1680866eaed38bdb37))

## [0.4.0](https://github.com/Charg/rotor/compare/v0.3.0...v0.4.0) (2026-12-14)


### Features

* **draft-session:** Shape a draft job in its own planner session ([#108](https://github.com/Charg/rotor/issues/108)) ([1a20c69](https://github.com/Charg/rotor/commit/1a20c6988043a4aacc46cb8b539141bcee8e295c))
* **merges-after:** Work dependent jobs together, merge them in order ([#105](https://github.com/Charg/rotor/issues/105)) ([5f13edf](https://github.com/Charg/rotor/commit/5f13edfb978db52cad48dc05cde36c0d6239f7a2))
* **multi-repo:** Projects that span several repositories ([#104](https://github.com/Charg/rotor/issues/104)) ([e75e540](https://github.com/Charg/rotor/commit/e75e54059fd5a1ade6168c62a0cd860e608b5ddd))
* **pr-review-replies:** Triage and answer PR reviews while merging ([#102](https://github.com/Charg/rotor/issues/102)) ([40aa92d](https://github.com/Charg/rotor/commit/40aa92d090838d10197c46063aaca08c6e4c3f55))
* **state-home:** Keep rotor's tracker and state outside the repository ([#103](https://github.com/Charg/rotor/issues/103)) ([9f3fb4f](https://github.com/Charg/rotor/commit/9f3fb4f36fb6bbba96bcfa276d4d1de2b5c3b0c0))


### Bug Fixes

* **deps:** update module go.yaml.in/yaml/v3 to v3.0.6 ([#106](https://github.com/Charg/rotor/issues/106)) ([d249de9](https://github.com/Charg/rotor/commit/d249de96b8381f1700904b929c232c855bfa9348))
* **deps:** update module go.yaml.in/yaml/v3 to v4 ([#13](https://github.com/Charg/rotor/issues/13)) ([9fb49bb](https://github.com/Charg/rotor/commit/9fb49bbbfcc14cc1c6ad1b0ea71adf29eeed7fa7))
* **gh-host:** rotor assumes github.com, so doctor and `gh api` fail on GitHub Enterprise Server ([#100](https://github.com/Charg/rotor/issues/100)) ([b253eb0](https://github.com/Charg/rotor/commit/b253eb0823d55ea7a5614e0b5ab89f6bef5872bb))

## [0.3.0](https://github.com/Charg/rotor/compare/v0.2.0...v0.3.0) (2026-12-08)


### Features

* **claude-grader-default:** Claude grades by default, and doctor warns when the grader matches the worker ([#94](https://github.com/Charg/rotor/issues/94)) ([83bc2b0](https://github.com/Charg/rotor/commit/83bc2b05ebc2fdf4ba2933a7cb904d3f086996eb))
* **init-reuse-space:** rotor init reuses the space and role tabs it finds ([#83](https://github.com/Charg/rotor/issues/83)) ([059e271](https://github.com/Charg/rotor/commit/059e271af5c54c2399b6c92573b0496f55479a13))
* **planner-ticket-requests:** The planner picks up "create a ticket" requests ([#93](https://github.com/Charg/rotor/issues/93)) ([4bec7de](https://github.com/Charg/rotor/commit/4bec7de48a28f8c0955fd68df630f71e9a865cb9))
* **regrade-touched:** Regrade only the tickets a resubmission touches ([#89](https://github.com/Charg/rotor/issues/89)) ([8141dd5](https://github.com/Charg/rotor/commit/8141dd5be43ffcb1ad53a338a893acf99fd90318))
* **resume-roles:** Resume the mgmt and planner sessions when rotor init restarts them ([#92](https://github.com/Charg/rotor/issues/92)) ([8e168ed](https://github.com/Charg/rotor/commit/8e168ed4e8bdba91c7c4a5fb730c2107444c2a08))
* **review-board:** Review on the board, and waiving it ([#98](https://github.com/Charg/rotor/issues/98)) ([09569eb](https://github.com/Charg/rotor/commit/09569ebacd4f2cfa19ae4ce7c9f8db1ebf8346ca))
* **review-stage:** Review the whole change before the PR opens ([#97](https://github.com/Charg/rotor/issues/97)) ([d1e2c01](https://github.com/Charg/rotor/commit/d1e2c01f2737c98ea94495bc0baa88132a7959b5))
* **tui-attention:** An attention list instead of the kanban, with the detail on the right ([#81](https://github.com/Charg/rotor/issues/81)) ([188d57e](https://github.com/Charg/rotor/commit/188d57ebd55fd63e5894df7988b21b13e9e31680))
* **tui-header:** A quieter header: core and mail on the right, version in the status bar ([#91](https://github.com/Charg/rotor/issues/91)) ([6fdb248](https://github.com/Charg/rotor/commit/6fdb248c7a44a63975ba565d2f717012b3148e38))
* **tui-section-rails:** Section rails and a pane divider on the attention list ([#88](https://github.com/Charg/rotor/issues/88)) ([24c3e9a](https://github.com/Charg/rotor/commit/24c3e9aa9ecb94a1cd08a8b7062723880b8b1d0b))
* **verdict-history:** Keep every grading round's verdict, not just the last ([#90](https://github.com/Charg/rotor/issues/90)) ([2b62058](https://github.com/Charg/rotor/commit/2b620582f910a4bd3343d3d4ff0bf95fd1cf409f))
* **verify-check:** doctor and init notice verify commands that won't run ([#85](https://github.com/Charg/rotor/issues/85)) ([f3b602b](https://github.com/Charg/rotor/commit/f3b602b6ba8ff82405b7a2578a890a5d5a03a070))
* **worktree-hooks:** Run a project's setup and teardown commands on job worktrees ([#95](https://github.com/Charg/rotor/issues/95)) ([ec54bc8](https://github.com/Charg/rotor/commit/ec54bc81f56954e8963560e8b1c418a18342ac7d))


### Bug Fixes

* **markdown-tab-width:** Markdown code blocks with tabs overflow the pane under hex themes ([#86](https://github.com/Charg/rotor/issues/86)) ([2fe626a](https://github.com/Charg/rotor/commit/2fe626a94973c5f0bc8115c506879622fba1c104))
* **needs-input-escalation:** mgmt isn't told when a worker asks a question ([#80](https://github.com/Charg/rotor/issues/80)) ([5bb314c](https://github.com/Charg/rotor/commit/5bb314c7f74e96af8a749f668e5ac6af999ea0b9))
* rotor needs to run inside the dev env ([1652638](https://github.com/Charg/rotor/commit/165263855b3d2b467e15bf3eceb73123e1625066))

## [0.2.0](https://github.com/Charg/rotor/compare/v0.1.0...v0.2.0) (2026-12-05)


### Features

* **agents-md-in-feature:** Workers record the conventions their feature creates in AGENTS.md ([#54](https://github.com/Charg/rotor/issues/54)) ([5cdc3a7](https://github.com/Charg/rotor/commit/5cdc3a76f4a6c7c040a080fb358e915ea5d8cebb))
* **bug-kind:** A bug kind: reproduce first, fix, and judge the whole fix at once ([#47](https://github.com/Charg/rotor/issues/47)) ([14d3620](https://github.com/Charg/rotor/commit/14d3620cc874531c4edfdc0965e77ae93c9e953f))
* **chore-kind:** A chore kind graded by verify alone, with no grader agent ([#49](https://github.com/Charg/rotor/issues/49)) ([84eecd3](https://github.com/Charg/rotor/commit/84eecd3ead4daf7122ddb68315804ec301b448e0))
* **cost-digest:** Per-job cost digest at reap, and rotor stats ([#73](https://github.com/Charg/rotor/issues/73)) ([3e345f9](https://github.com/Charg/rotor/commit/3e345f9b8756d88ada9faa72ede7705b3de2f8ff))
* **go-hint:** The board footer advertises the g (go to) keys ([#58](https://github.com/Charg/rotor/issues/58)) ([f23861c](https://github.com/Charg/rotor/commit/f23861ca9354c3716614a76307b71f4978cf994e))
* **init-tab-order:** `rotor init` keeps the role tabs in the order mgmt, planner, board ([#64](https://github.com/Charg/rotor/issues/64)) ([fac4ab2](https://github.com/Charg/rotor/commit/fac4ab24e3d5080cbf9b01a330fc44c144ebc152))
* **job-rename:** Rename the unit of work from feature to job ([#62](https://github.com/Charg/rotor/issues/62)) ([322ab05](https://github.com/Charg/rotor/commit/322ab05bb08a6c97f9642219d440c1dab5f55229))
* **planner-ready:** Planner readies the features it writes unless told they are draft work ([#52](https://github.com/Charg/rotor/issues/52)) ([448df4b](https://github.com/Charg/rotor/commit/448df4bd9d3c6ac9300763f1451474042e2f57b0))
* **session-ids:** rotor records the agent session id of every worker and grader ([#72](https://github.com/Charg/rotor/issues/72)) ([4e77378](https://github.com/Charg/rotor/commit/4e7737850da73541d517abbf3936cea097276fed))
* **spec-touches:** Ticketless features declare touches in their spec ([#60](https://github.com/Charg/rotor/issues/60)) ([1482b4e](https://github.com/Charg/rotor/commit/1482b4e6fce2aee050731663374df769d5f69c24))
* **spike-kind:** A spike kind that answers questions with a report, not a PR ([#51](https://github.com/Charg/rotor/issues/51)) ([0ff82b8](https://github.com/Charg/rotor/commit/0ff82b863c7b2f8e8e70c84fddde98f4f8b04f20))
* **spike-prototypes:** A done spike keeps its prototypes next to its report ([#71](https://github.com/Charg/rotor/issues/71)) ([f0219e9](https://github.com/Charg/rotor/commit/f0219e9ae284b5416eb7e9d0aaa40dc284e0a6ed))
* **spike-report-cmd:** `rotor feature report` opens a done spike's report ([#57](https://github.com/Charg/rotor/issues/57)) ([1331924](https://github.com/Charg/rotor/commit/1331924bde2d27eaf14d0e287b468ae5b936f64f))
* **sync-main:** Fast-forward the local default branch when features merge ([#53](https://github.com/Charg/rotor/issues/53)) ([d14d8db](https://github.com/Charg/rotor/commit/d14d8db2dc686912a04f945474c8ba1ba7d101dd))
* **tui-detail:** Two-line cards and a detail pane that leads with what needs you ([#77](https://github.com/Charg/rotor/issues/77)) ([ca50375](https://github.com/Charg/rotor/commit/ca503751be89ebc6a629a3adae80d02c1f2a1d7f))
* **tui-layout:** Board layout: global state in the header and status bar, inbox out of the pipeline, contextual keys ([#76](https://github.com/Charg/rotor/issues/76)) ([b8b5632](https://github.com/Charg/rotor/commit/b8b5632b6b266214cde9195a116a1918a1257283))
* **tui-themes:** Semantic palette and themes for the board (Dracula, Catppuccin) ([#75](https://github.com/Charg/rotor/issues/75)) ([3bfe5e3](https://github.com/Charg/rotor/commit/3bfe5e35119662be0ddfed22c96d7b8b6fb1d4a3))


### Bug Fixes

* **ci:** skip release PR CI dispatch cleanly when no PR was opened ([#56](https://github.com/Charg/rotor/issues/56)) ([eb34d17](https://github.com/Charg/rotor/commit/eb34d1712f116bdcac1732cc0f2f3722714ba8a3))
* **core-socket:** rotor can't find the herdr-core socket outside an hc terminal on macOS ([#68](https://github.com/Charg/rotor/issues/68)) ([8c88c52](https://github.com/Charg/rotor/commit/8c88c52cc0fef11fc60fc706270ed948f3808aa2))
* **reap-symlink-worktree:** Reap doesn't report a worktree whose path goes through a symlink ([#74](https://github.com/Charg/rotor/issues/74)) ([71bae6a](https://github.com/Charg/rotor/commit/71bae6a443a60d674a9c3db3faee1396fe9c4219))
* **verify-grader-exit:** A verify grader that exits quickly is retried forever and its verdict is lost ([#63](https://github.com/Charg/rotor/issues/63)) ([e54f2d2](https://github.com/Charg/rotor/commit/e54f2d2ba41496b66b1b6e72efdcf3ea42923655))

## 0.1.0 (2026-12-04)


### ⚠ BREAKING CHANGES

* remove the per-ticket lifecycle ([#34](https://github.com/Charg/rotor/issues/34))

### Features

* board actions ([#16](https://github.com/Charg/rotor/issues/16)) ([693c4d0](https://github.com/Charg/rotor/commit/693c4d0de61508dcc6d11aa09af19c0119cf4211))
* **concern:** agents raise concerns into an inbox ([#35](https://github.com/Charg/rotor/issues/35)) ([6696f02](https://github.com/Charg/rotor/commit/6696f02bab2ff5b899252c0cdd059fa6e52838e9))
* **dispatch:** dispatch a whole feature to one worker ([#30](https://github.com/Charg/rotor/issues/30)) ([f88bc3a](https://github.com/Charg/rotor/commit/f88bc3ac4f4c7108b399885981dadad0080079b5))
* **dispatch:** refuse dispatch under unsafe merge_policy auto ([#23](https://github.com/Charg/rotor/issues/23)) ([0b3e85e](https://github.com/Charg/rotor/commit/0b3e85ee681b37f37827bb67eed14b8c88adaa3a))
* escalations to mgmt ([#19](https://github.com/Charg/rotor/issues/19)) ([21a5193](https://github.com/Charg/rotor/commit/21a5193115f25269ac2372ec548f5f6b36c3b3a6))
* **feature:** feature record, state machine and rotor feature ls/show ([#28](https://github.com/Charg/rotor/issues/28)) ([a3af924](https://github.com/Charg/rotor/commit/a3af92432d2afaa3dc10ac4a7cc8e83ee326f61d))
* **feature:** questions and answers on a feature ([#31](https://github.com/Charg/rotor/issues/31)) ([6a5b939](https://github.com/Charg/rotor/commit/6a5b939f4626f22cbf37f61089c08a7a1809b634))
* **feature:** ready a whole feature from the board and the CLI ([#29](https://github.com/Charg/rotor/issues/29)) ([7318e91](https://github.com/Charg/rotor/commit/7318e9108a3cce7edf1a8c8e5726c1cb72fdc183))
* **grade:** grade and review a whole feature ([#33](https://github.com/Charg/rotor/issues/33)) ([e52ad4c](https://github.com/Charg/rotor/commit/e52ad4c7e2575a274a6b3712cdfd0200a4c2156f))
* grading loop ([#15](https://github.com/Charg/rotor/issues/15)) ([484bbca](https://github.com/Charg/rotor/commit/484bbca202850b52dbc7bd60dc1278e80a9d792c))
* hc client for herdr-core and herdr-app wrapper ([#7](https://github.com/Charg/rotor/issues/7)) ([43becc5](https://github.com/Charg/rotor/commit/43becc5d960acd741fcdcc2ebcaa668f71749490))
* herdr socket client, fake, and rotor debug herdr ([#3](https://github.com/Charg/rotor/issues/3)) ([eabdfb9](https://github.com/Charg/rotor/commit/eabdfb9ae0b3aa74d69ce5cc43be799c7038e780))
* init project from template ([c5928c9](https://github.com/Charg/rotor/commit/c5928c992d315c07f064cafe8a457a06208ad654))
* merge policy and review ([#18](https://github.com/Charg/rotor/issues/18)) ([8b0fce0](https://github.com/Charg/rotor/commit/8b0fce0ec778ab03122e2cbfcacceea432975b3d))
* **planner:** A planner tab for feature discussions, separate from mgmt ([#41](https://github.com/Charg/rotor/issues/41)) ([d6f7fcd](https://github.com/Charg/rotor/commit/d6f7fcdcf25869a31dab083bf5980ac3046a0f38))
* read-only board TUI ([#8](https://github.com/Charg/rotor/issues/8)) ([bcef47e](https://github.com/Charg/rotor/commit/bcef47ece99b3f7c766d4e0a917ea93530a61b57))
* reconciler ([#14](https://github.com/Charg/rotor/issues/14)) ([d62f0a8](https://github.com/Charg/rotor/commit/d62f0a8775f9dc87ea28356370b3fc35efcba41b))
* **review:** send failing PR checks back to the worker ([#26](https://github.com/Charg/rotor/issues/26)) ([4724566](https://github.com/Charg/rotor/commit/4724566a7443a8613dc2a850f843e82ff12693c0))
* rotor dispatch and reap ([#10](https://github.com/Charg/rotor/issues/10)) ([7dfedd9](https://github.com/Charg/rotor/commit/7dfedd9e5837b73f4a54c2452ea808e944e4ee5f))
* rotor init and rotor doctor ([#9](https://github.com/Charg/rotor/issues/9)) ([1072d2e](https://github.com/Charg/rotor/commit/1072d2e43c0b525cda605031393a551fda518ff9))
* set rotor policy to auto merge ([8ed5c69](https://github.com/Charg/rotor/commit/8ed5c698a927e4fc3cace9c65f1f14feaa15ff7b))
* ticket model and rotor ticket ls ([#1](https://github.com/Charg/rotor/issues/1)) ([eb0e1bd](https://github.com/Charg/rotor/commit/eb0e1bdf21df930860e64b9324bd047794bf653a))
* ticket state machine, transitions and event log ([#2](https://github.com/Charg/rotor/issues/2)) ([302ecf6](https://github.com/Charg/rotor/commit/302ecf6c5502dbfa6eb3a785421848c5aa6a44c1))
* **tui:** board shows features as the unit of work ([#32](https://github.com/Charg/rotor/issues/32)) ([7ae3efc](https://github.com/Charg/rotor/commit/7ae3efc97d372738d4726909f64bd79973fbd384))


### Bug Fixes

* **app:** retry space.new and tab.new without focus on older apps ([#20](https://github.com/Charg/rotor/issues/20)) ([3e9d907](https://github.com/Charg/rotor/commit/3e9d907dbf96406e6b1451ce3d43033ce23e550e))
* **cli:** dispatch, grade and reap respect the board lock ([#24](https://github.com/Charg/rotor/issues/24)) ([1443c1e](https://github.com/Charg/rotor/commit/1443c1ef2d69f3d21961b06b97457ea85c23b600))
* deliver carried-over answers and feedback exactly once ([#25](https://github.com/Charg/rotor/issues/25)) ([e8d363f](https://github.com/Charg/rotor/commit/e8d363f3ae7610f8bee70840fcd3ca0f7ef19ead))


### Code Refactoring

* remove the per-ticket lifecycle ([#34](https://github.com/Charg/rotor/issues/34)) ([661db76](https://github.com/Charg/rotor/commit/661db76d7660d5c44869c9d9da14afcdb9699690))

## Changelog
