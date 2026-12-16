# Changelog

## [0.29.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.28.0...v0.29.0) (2026-12-16)


### Features

* hrk main list and resume under the session's Claude config folder ([#201](https://github.com/khuebt/herdr-runner-kit/issues/201)) ([f464038](https://github.com/khuebt/herdr-runner-kit/commit/f464038168f3d6acb40b2cb7c6c6f86125e18aa9))


### Bug Fixes

* milestone done --external ignores the release branch tip ([#199](https://github.com/khuebt/herdr-runner-kit/issues/199)) ([6eee917](https://github.com/khuebt/herdr-runner-kit/commit/6eee9176b77fc9d31a702792836e7a36933e9192))

## [0.28.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.27.1...v0.28.0) (2026-12-16)


### Features

* several mains per repository with hrk main --name ([#193](https://github.com/khuebt/herdr-runner-kit/issues/193)) ([5ef4005](https://github.com/khuebt/herdr-runner-kit/commit/5ef4005edeb36604c760fefd8c0b422f6c5fe3cb))


### Bug Fixes

* wake an idle main for a runner started outside its own turns ([#196](https://github.com/khuebt/herdr-runner-kit/issues/196)) ([ac15f47](https://github.com/khuebt/herdr-runner-kit/commit/ac15f476ecf6e53452177b66cb31e4cffe2a08fe))


### Documentation

* add the [#185](https://github.com/khuebt/herdr-runner-kit/issues/185) entry to the 0.27.0 changelog ([#191](https://github.com/khuebt/herdr-runner-kit/issues/191)) ([24c0fe5](https://github.com/khuebt/herdr-runner-kit/commit/24c0fe5b99b7c57e83a723cac72bd5682549bedd))

## [0.27.1](https://github.com/khuebt/herdr-runner-kit/compare/v0.27.0...v0.27.1) (2026-12-14)


### Bug Fixes

* keep a main session registered across /clear ([#188](https://github.com/khuebt/herdr-runner-kit/issues/188)) ([aee5506](https://github.com/khuebt/herdr-runner-kit/commit/aee55067379842fe00f886563d469108b23cb6e7))

## [0.27.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.26.3...v0.27.0) (2026-12-14)


### Features

* warn in hrk main when the ak secrets pin no longer matches the claude binary ([#184](https://github.com/khuebt/herdr-runner-kit/issues/184)) ([ddc6b6d](https://github.com/khuebt/herdr-runner-kit/commit/ddc6b6d7830640aa716f77e370ba31158e69e847))
* close a milestone delivered outside the runner chain ([#185](https://github.com/khuebt/herdr-runner-kit/issues/185)) ([8b0725e](https://github.com/khuebt/herdr-runner-kit/commit/8b0725e6f3f3203efe4b1fd7a5c294d07cc6a4d1))

## [0.26.3](https://github.com/khuebt/herdr-runner-kit/compare/v0.26.2...v0.26.3) (2026-12-14)


### Bug Fixes

* a parked main job no longer reports under the task id of the runner that started the daemon ([#180](https://github.com/khuebt/herdr-runner-kit/issues/180)) ([1c2adf6](https://github.com/khuebt/herdr-runner-kit/commit/1c2adf655d538ad751d226726316a4639f21877f))

## [0.26.2](https://github.com/khuebt/herdr-runner-kit/compare/v0.26.1...v0.26.2) (2026-12-13)


### Bug Fixes

* a main parked as a background job keeps receiving news ([#175](https://github.com/khuebt/herdr-runner-kit/issues/175)) ([dd625ca](https://github.com/khuebt/herdr-runner-kit/commit/dd625caaea20e37c5b7645ff0e106d63f4b1ffd9)), closes [#174](https://github.com/khuebt/herdr-runner-kit/issues/174)

## [0.26.1](https://github.com/khuebt/herdr-runner-kit/compare/v0.26.0...v0.26.1) (2026-12-13)


### Bug Fixes

* the Stop hook offers a news line once after the main received it ([#172](https://github.com/khuebt/herdr-runner-kit/issues/172)) ([8de60f6](https://github.com/khuebt/herdr-runner-kit/commit/8de60f6602ab6475f95082bdc83958aa249e3a9c))

## [0.26.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.25.1...v0.26.0) (2026-12-13)


### Features

* answer Codex's hooks review from config (codex.hooksReview) ([#169](https://github.com/khuebt/herdr-runner-kit/issues/169)) ([abae7e4](https://github.com/khuebt/herdr-runner-kit/commit/abae7e43b7a37b9f32f22b964edfd3e512b79bb1))
* deliver quiet news with the user's next message in the main session ([#168](https://github.com/khuebt/herdr-runner-kit/issues/168)) ([24196a6](https://github.com/khuebt/herdr-runner-kit/commit/24196a6cbde52f77c243a1fd6d0c33e5aed59527))

## [0.25.1](https://github.com/khuebt/herdr-runner-kit/compare/v0.25.0...v0.25.1) (2026-12-12)


### Bug Fixes

* news is not marked delivered until a turn received it ([#165](https://github.com/khuebt/herdr-runner-kit/issues/165)) ([edbbd89](https://github.com/khuebt/herdr-runner-kit/commit/edbbd89294f9d918d1b184282c2a74cb6a9afb9e))

## [0.25.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.24.0...v0.25.0) (2026-12-12)


### Features

* choose who owns each rendered record file and edit milestones in the record ([#161](https://github.com/khuebt/herdr-runner-kit/issues/161)) ([32b570e](https://github.com/khuebt/herdr-runner-kit/commit/32b570ee9a4f354c87b91c396acd1a85d5d81d0b))


### Bug Fixes

* request cards follow files.requests ([#163](https://github.com/khuebt/herdr-runner-kit/issues/163)) ([1ebc464](https://github.com/khuebt/herdr-runner-kit/commit/1ebc464625ccfe0d2c60acc1c06a9a1b8f72fdc5))

## [0.24.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.23.0...v0.24.0) (2026-12-12)


### Features

* per-phase agents in initiative run and a stop cascade warning ([#157](https://github.com/khuebt/herdr-runner-kit/issues/157)) ([2dcf713](https://github.com/khuebt/herdr-runner-kit/commit/2dcf7132f8c0a0da7bfdf178b628118fefa9377a))


### Bug Fixes

* a waiting heavy command reads heavySlots again on each pass ([#158](https://github.com/khuebt/herdr-runner-kit/issues/158)) ([03112c3](https://github.com/khuebt/herdr-runner-kit/commit/03112c3388d632f03ad4ed5483065a5dd0971d16))
* the news hook only serves the main it really runs in ([#154](https://github.com/khuebt/herdr-runner-kit/issues/154)) ([173a89f](https://github.com/khuebt/herdr-runner-kit/commit/173a89f3229bc095fc947b5538fefa9cbd8d322f))

## [0.23.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.22.0...v0.23.0) (2026-12-11)


### Features

* configurable initiative pack folder (files.initiatives) ([#151](https://github.com/khuebt/herdr-runner-kit/issues/151)) ([e956d1f](https://github.com/khuebt/herdr-runner-kit/commit/e956d1fed9104c8e40eaa94d408caff1a9e4d14f))


### Bug Fixes

* adopt always works on the latest git and fixes from the real runs ([#148](https://github.com/khuebt/herdr-runner-kit/issues/148)) ([cf3aeee](https://github.com/khuebt/herdr-runner-kit/commit/cf3aeee93e7c2dd8728688739cad6cd0e990fecf))
* keep hand-written handbook files that the kit did not generate ([#150](https://github.com/khuebt/herdr-runner-kit/issues/150)) ([87e22a3](https://github.com/khuebt/herdr-runner-kit/commit/87e22a390b2f1a484a81f22adcf4f8e35d63c2cd))

## [0.22.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.21.1...v0.22.0) (2026-12-11)


### Features

* tool-neutral committed project files ([#144](https://github.com/khuebt/herdr-runner-kit/issues/144)) ([ac78956](https://github.com/khuebt/herdr-runner-kit/commit/ac789568fa1a805f82b5335638b0588d0e26c9c4))

## [0.21.1](https://github.com/khuebt/herdr-runner-kit/compare/v0.21.0...v0.21.1) (2026-12-11)


### Bug Fixes

* live-project flow findings from the end-to-end dry run ([#141](https://github.com/khuebt/herdr-runner-kit/issues/141)) ([85070a7](https://github.com/khuebt/herdr-runner-kit/commit/85070a7e5ffc3eda03fdea65afd49fa4cb9a19c0))

## [0.21.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.20.0...v0.21.0) (2026-12-11)


### Features

* adopt apply, reverse docs and baseline for live projects ([#138](https://github.com/khuebt/herdr-runner-kit/issues/138)) ([499fe8f](https://github.com/khuebt/herdr-runner-kit/commit/499fe8f928448870802693b80e25c82e34aff2c1))
* adopt audit stage and adopt decide for live repositories ([#134](https://github.com/khuebt/herdr-runner-kit/issues/134)) ([d5d1c01](https://github.com/khuebt/herdr-runner-kit/commit/d5d1c01c96de9add237ddf58076ba166eccb012c))
* backlog and changelog writers for live projects ([#139](https://github.com/khuebt/herdr-runner-kit/issues/139)) ([25fe670](https://github.com/khuebt/herdr-runner-kit/commit/25fe670dafe1063933b7e4a826379340475116a4))
* delta pack and initiative gate for live projects ([#136](https://github.com/khuebt/herdr-runner-kit/issues/136)) ([65f383e](https://github.com/khuebt/herdr-runner-kit/commit/65f383e9d62139c9af4a00bc278bbaaf247cacf9))
* initiative run and close for live projects ([#140](https://github.com/khuebt/herdr-runner-kit/issues/140)) ([34c97a4](https://github.com/khuebt/herdr-runner-kit/commit/34c97a46bd194737008492235d663de17b33299c))
* project request intake for live projects ([#135](https://github.com/khuebt/herdr-runner-kit/issues/135)) ([28d4b96](https://github.com/khuebt/herdr-runner-kit/commit/28d4b963410c68e3c2f556d2fbc7f6d5845c5dea))
* request start, status moves and merged detection for live projects ([#137](https://github.com/khuebt/herdr-runner-kit/issues/137)) ([643df19](https://github.com/khuebt/herdr-runner-kit/commit/643df19ab415d87aae40ebc132eca4f22912e071))
* write rules for runners on a live project ([#132](https://github.com/khuebt/herdr-runner-kit/issues/132)) ([eba43d1](https://github.com/khuebt/herdr-runner-kit/commit/eba43d16341b67cd350f3eb8a6bac38a24e3e9dd))

## [0.20.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.19.0...v0.20.0) (2026-12-11)


### Features

* live mode for projects adopted from a running repository ([#131](https://github.com/khuebt/herdr-runner-kit/issues/131)) ([36fc686](https://github.com/khuebt/herdr-runner-kit/commit/36fc686a944696a9abc37607da1b623b428a9844))
* process standard items for live projects ([#130](https://github.com/khuebt/herdr-runner-kit/issues/130)) ([a633e35](https://github.com/khuebt/herdr-runner-kit/commit/a633e35c7d1f3f349bc366743f6f0b00df9c1097))
* project adopt facts, a read-only survey of a repository before adoption ([#129](https://github.com/khuebt/herdr-runner-kit/issues/129)) ([36155f2](https://github.com/khuebt/herdr-runner-kit/commit/36155f21e27092deb0faaa5dfa5f4ddb012bef2b))


### Bug Fixes

* a task carries the ticket it was spawned for, and none by default ([#127](https://github.com/khuebt/herdr-runner-kit/issues/127)) ([3963b68](https://github.com/khuebt/herdr-runner-kit/commit/3963b6895361869d383bd9a407610e151e6c4b2f))

## [0.19.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.18.0...v0.19.0) (2026-12-09)


### Features

* carry the Jira ticket key in the kit's own commits ([#125](https://github.com/khuebt/herdr-runner-kit/issues/125)) ([cc97c8b](https://github.com/khuebt/herdr-runner-kit/commit/cc97c8b97f5503e8bc9172c4b535c04e1906c082))

## [0.18.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.17.0...v0.18.0) (2026-12-08)


### Features

* standard handbook layout, applied to new projects and opt-in for running ones ([#121](https://github.com/khuebt/herdr-runner-kit/issues/121)) ([5e41ca0](https://github.com/khuebt/herdr-runner-kit/commit/5e41ca0d4256d156bafc78fe3574c1185f54a41e))

## [0.17.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.16.1...v0.17.0) (2026-12-08)


### Features

* **project:** process standard checklist scaled by team size ([#119](https://github.com/khuebt/herdr-runner-kit/issues/119)) ([e98a709](https://github.com/khuebt/herdr-runner-kit/commit/e98a70933d6ec41ded9cfb8d0ab6ce60544e5efd))


### Bug Fixes

* **project:** tolerate unknown plan node fields and add paths ([#116](https://github.com/khuebt/herdr-runner-kit/issues/116)) ([#117](https://github.com/khuebt/herdr-runner-kit/issues/117)) ([650788f](https://github.com/khuebt/herdr-runner-kit/commit/650788f2fc573fd0beb3d746985b1669c6ca8756))
* switch or report usage limit on an idle runner instead of nudging it ([#118](https://github.com/khuebt/herdr-runner-kit/issues/118)) ([fc5c1a6](https://github.com/khuebt/herdr-runner-kit/commit/fc5c1a6360fc7a1f6bf8cd6792e8baadb60204f7))

## [0.16.1](https://github.com/khuebt/herdr-runner-kit/compare/v0.16.0...v0.16.1) (2026-11-11)


### Bug Fixes

* confirm the first prompt was taken before saying it was ([#114](https://github.com/khuebt/herdr-runner-kit/issues/114)) ([6d5c293](https://github.com/khuebt/herdr-runner-kit/commit/6d5c29337848c467130d7489438247ed035b1657))

## [0.16.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.11...v0.16.0) (2026-11-07)


### Features

* durable main session news for pi and omp ([#112](https://github.com/khuebt/herdr-runner-kit/issues/112)) ([0d51637](https://github.com/khuebt/herdr-runner-kit/commit/0d51637d51362aac5093e463ffd7b07ca89ea711))

## [0.15.11](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.10...v0.15.11) (2026-11-05)


### Bug Fixes

* keep each folder's newest main sessions listed ([#110](https://github.com/khuebt/herdr-runner-kit/issues/110)) ([2fdced0](https://github.com/khuebt/herdr-runner-kit/commit/2fdced0e141562c16d244df973320fc31beef25a))

## [0.15.10](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.9...v0.15.10) (2026-11-05)


### Bug Fixes

* harden runner routing, handoffs, stall checks and Codex input ([#108](https://github.com/khuebt/herdr-runner-kit/issues/108)) ([36d2a4f](https://github.com/khuebt/herdr-runner-kit/commit/36d2a4f22518723e09c4ea87393e79e114f34251))

## [0.15.9](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.8...v0.15.9) (2026-10-26)


### Bug Fixes

* keep restored main sessions and spawn from the repository's default branch ([#106](https://github.com/khuebt/herdr-runner-kit/issues/106)) ([b719b27](https://github.com/khuebt/herdr-runner-kit/commit/b719b27532cdaeb197d1c568d589de15889cd963))

## [0.15.8](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.7...v0.15.8) (2026-10-22)


### Bug Fixes

* **runner:** nudge idle runners, stop agents on startup dialogs, and let live checks turn Telegram off ([#104](https://github.com/khuebt/herdr-runner-kit/issues/104)) ([627025d](https://github.com/khuebt/herdr-runner-kit/commit/627025d331e26b24058f75ab955b6d1ccaa754dd))

## [0.15.7](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.6...v0.15.7) (2026-10-22)


### Bug Fixes

* harden task, chain and project lifecycle state ([#102](https://github.com/khuebt/herdr-runner-kit/issues/102)) ([460c2f5](https://github.com/khuebt/herdr-runner-kit/commit/460c2f55344cfd8c738cce7ce867991ed0fd0b13))

## [0.15.6](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.5...v0.15.6) (2026-10-22)


### Bug Fixes

* **project:** give project tasks the code write rule of their kind ([#100](https://github.com/khuebt/herdr-runner-kit/issues/100)) ([f5a7cf4](https://github.com/khuebt/herdr-runner-kit/commit/f5a7cf476bcf301e93426a9dbddcaf043f303d36))

## [0.15.5](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.4...v0.15.5) (2026-10-21)


### Bug Fixes

* **project:** respawn failed chain nodes while siblings run and serialize Claude trust ([#98](https://github.com/khuebt/herdr-runner-kit/issues/98)) ([98ec9a2](https://github.com/khuebt/herdr-runner-kit/commit/98ec9a26d6d2f2d1b751ed1e96846dcad635a6dc))

## [0.15.4](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.3...v0.15.4) (2026-10-21)


### Bug Fixes

* **cleanup:** remember tips of branches verified as merged ([#95](https://github.com/khuebt/herdr-runner-kit/issues/95)) ([82fcde5](https://github.com/khuebt/herdr-runner-kit/commit/82fcde55c24715eae0214fedb9d98b76bbea4728))
* **wait:** give a main session only the news of its own projects ([#94](https://github.com/khuebt/herdr-runner-kit/issues/94)) ([ead745c](https://github.com/khuebt/herdr-runner-kit/commit/ead745cc61f1198a934a668e9df41df4bc939b4c))

## [0.15.3](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.2...v0.15.3) (2026-10-21)


### Bug Fixes

* count branches stacked under a squash-merged release as merged in cleanup ([#91](https://github.com/khuebt/herdr-runner-kit/issues/91)) ([fa6998a](https://github.com/khuebt/herdr-runner-kit/commit/fa6998a62d3f7a072161fc2d87f74360a282c9f3))
* **project:** let a roadmap block leave out done milestones ([#93](https://github.com/khuebt/herdr-runner-kit/issues/93)) ([36c16bb](https://github.com/khuebt/herdr-runner-kit/commit/36c16bbf435dea40a49abde8d2e6ef17956e685a))
* **project:** warn in status when an approved spec or pack changed since its approval ([#90](https://github.com/khuebt/herdr-runner-kit/issues/90)) ([9515cbf](https://github.com/khuebt/herdr-runner-kit/commit/9515cbf47d46ef1319539d60ddc12a67d1e1b409))

## [0.15.2](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.1...v0.15.2) (2026-10-21)


### Bug Fixes

* let a milestone's done take its delivered features from its roadmap update ([#88](https://github.com/khuebt/herdr-runner-kit/issues/88)) ([ff21cfc](https://github.com/khuebt/herdr-runner-kit/commit/ff21cfc31182134fd69617c889683acf527ab1af))

## [0.15.1](https://github.com/khuebt/herdr-runner-kit/compare/v0.15.0...v0.15.1) (2026-10-20)


### Bug Fixes

* wait for herdr to release a quit session's agent name before a relaunch ([#86](https://github.com/khuebt/herdr-runner-kit/issues/86)) ([da240ff](https://github.com/khuebt/herdr-runner-kit/commit/da240ff95d3e5e5012fafd715235f5ee6ee828b5))

## [0.15.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.14.0...v0.15.0) (2026-10-20)


### Features

* hold a Claude done for background subagents, shared-service rule, readable news lines ([#83](https://github.com/khuebt/herdr-runner-kit/issues/83)) ([f15515a](https://github.com/khuebt/herdr-runner-kit/commit/f15515ab677a01e0fdf140c2d423d0228d997e1d))


### Bug Fixes

* finish a held done after an interrupted turn, and only the done the watcher judged ([#85](https://github.com/khuebt/herdr-runner-kit/issues/85)) ([46f8b55](https://github.com/khuebt/herdr-runner-kit/commit/46f8b55e5d1278be9be74988e1e1948e007917b4))

## [0.14.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.13.0...v0.14.0) (2026-10-17)


### Features

* chain an independent read-only review runner for plan run and spawn ([#78](https://github.com/khuebt/herdr-runner-kit/issues/78)) ([2e7c331](https://github.com/khuebt/herdr-runner-kit/commit/2e7c331a2cb59a4d2f9d39bdcf570d186c356f0b))
* continue a claude runner once after a transient api error and report api-error news ([#77](https://github.com/khuebt/herdr-runner-kit/issues/77)) ([2e7c331](https://github.com/khuebt/herdr-runner-kit/commit/2e7c331a2cb59a4d2f9d39bdcf570d186c356f0b))


### Bug Fixes

* give wait --task its own cursor so it never moves the main session's ([#76](https://github.com/khuebt/herdr-runner-kit/issues/76)) ([2e7c331](https://github.com/khuebt/herdr-runner-kit/commit/2e7c331a2cb59a4d2f9d39bdcf570d186c356f0b))
* keep user text out of kit prompts in locked tabs and record a heavy command's pid before it runs ([#63](https://github.com/khuebt/herdr-runner-kit/issues/63)) ([2e7c331](https://github.com/khuebt/herdr-runner-kit/commit/2e7c331a2cb59a4d2f9d39bdcf570d186c356f0b))
* record when a runner started on the task instead of scanning the event log ([#62](https://github.com/khuebt/herdr-runner-kit/issues/62)) ([2e7c331](https://github.com/khuebt/herdr-runner-kit/commit/2e7c331a2cb59a4d2f9d39bdcf570d186c356f0b))

## [0.13.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.12.0...v0.13.0) (2026-10-17)


### ⚠ BREAKING CHANGES

* default kinds research and report to claude sonnet at medium effort ([#66](https://github.com/khuebt/herdr-runner-kit/issues/66))

### Features

* default kinds research and report to claude sonnet at medium effort ([#66](https://github.com/khuebt/herdr-runner-kit/issues/66)) ([f44f314](https://github.com/khuebt/herdr-runner-kit/commit/f44f3143c0c4a93104883bac536d5f9aef2896d8))
* record token usage per claude task and add hrk usage ([#69](https://github.com/khuebt/herdr-runner-kit/issues/69)) ([f44f314](https://github.com/khuebt/herdr-runner-kit/commit/f44f3143c0c4a93104883bac536d5f9aef2896d8))
* start claude runners without unused tools or mcp servers, and keep mcp with spawn --mcp ([#67](https://github.com/khuebt/herdr-runner-kit/issues/67)) ([f44f314](https://github.com/khuebt/herdr-runner-kit/commit/f44f3143c0c4a93104883bac536d5f9aef2896d8))
* wake the main session only for news that needs it and bring the rest with the next wake ([#68](https://github.com/khuebt/herdr-runner-kit/issues/68)) ([f44f314](https://github.com/khuebt/herdr-runner-kit/commit/f44f3143c0c4a93104883bac536d5f9aef2896d8))


### Bug Fixes

* count Workflow agents in Claude token usage ([8e8d91a](https://github.com/khuebt/herdr-runner-kit/commit/8e8d91a3c2d4b71075a9ddc67913310b16f39f8d))
* record a session's transcript when it starts ([8e8d91a](https://github.com/khuebt/herdr-runner-kit/commit/8e8d91a3c2d4b71075a9ddc67913310b16f39f8d))
* say on a kept worktree workspace that it is kept and how it goes away ([#65](https://github.com/khuebt/herdr-runner-kit/issues/65)) ([f44f314](https://github.com/khuebt/herdr-runner-kit/commit/f44f3143c0c4a93104883bac536d5f9aef2896d8))
* wake the main session for a reopened plan phase's done ([8e8d91a](https://github.com/khuebt/herdr-runner-kit/commit/8e8d91a3c2d4b71075a9ddc67913310b16f39f8d))


### Documentation

* say when quiet news waits and where the re-arm hook runs ([8e8d91a](https://github.com/khuebt/herdr-runner-kit/commit/8e8d91a3c2d4b71075a9ddc67913310b16f39f8d))
* tell the main agent to delegate lookups and never poll runners, and runners to use a light read-only agent ([#70](https://github.com/khuebt/herdr-runner-kit/issues/70)) ([f44f314](https://github.com/khuebt/herdr-runner-kit/commit/f44f3143c0c4a93104883bac536d5f9aef2896d8))

## [0.12.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.11.0...v0.12.0) (2026-10-16)


### ⚠ BREAKING CHANGES

* default kind code to claude sonnet at medium effort ([#56](https://github.com/khuebt/herdr-runner-kit/issues/56))

### Features

* default kind code to claude sonnet at medium effort ([#56](https://github.com/khuebt/herdr-runner-kit/issues/56)) ([f0183cd](https://github.com/khuebt/herdr-runner-kit/commit/f0183cd36d47c787779e19d49c34d8031c14e8d4))
* lock runner tabs so prompts come only from the kit ([#58](https://github.com/khuebt/herdr-runner-kit/issues/58)) ([f0183cd](https://github.com/khuebt/herdr-runner-kit/commit/f0183cd36d47c787779e19d49c34d8031c14e8d4))
* run a per-repository setup step in new runner worktrees and name the checks in done reports ([#57](https://github.com/khuebt/herdr-runner-kit/issues/57)) ([f0183cd](https://github.com/khuebt/herdr-runner-kit/commit/f0183cd36d47c787779e19d49c34d8031c14e8d4))
* share heavy command slots between runners with hrk heavy ([#55](https://github.com/khuebt/herdr-runner-kit/issues/55)) ([f0183cd](https://github.com/khuebt/herdr-runner-kit/commit/f0183cd36d47c787779e19d49c34d8031c14e8d4))
* warn in doctor when herdr's systemd unit has no oomd preference ([#53](https://github.com/khuebt/herdr-runner-kit/issues/53)) ([f0183cd](https://github.com/khuebt/herdr-runner-kit/commit/f0183cd36d47c787779e19d49c34d8031c14e8d4))


### Bug Fixes

* count a codex runner's done once its turn ends ([#54](https://github.com/khuebt/herdr-runner-kit/issues/54)) ([f0183cd](https://github.com/khuebt/herdr-runner-kit/commit/f0183cd36d47c787779e19d49c34d8031c14e8d4))
* retry the agent start when a new pane is busy and remove the empty worktree of a runner that never started ([#51](https://github.com/khuebt/herdr-runner-kit/issues/51)) ([f0183cd](https://github.com/khuebt/herdr-runner-kit/commit/f0183cd36d47c787779e19d49c34d8031c14e8d4))
* skip codex's update prompt and ask the user before trusting new hooks ([#52](https://github.com/khuebt/herdr-runner-kit/issues/52)) ([f0183cd](https://github.com/khuebt/herdr-runner-kit/commit/f0183cd36d47c787779e19d49c34d8031c14e8d4))

## [0.11.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.10.0...v0.11.0) (2026-10-16)


### Features

* run runners on pi and omp ([#39](https://github.com/khuebt/herdr-runner-kit/issues/39)) ([3a8bd61](https://github.com/khuebt/herdr-runner-kit/commit/3a8bd6140fafeaad943387a372aed3340e73f2ca))


### Bug Fixes

* close a runner's workspace once its worktree is gone ([#46](https://github.com/khuebt/herdr-runner-kit/issues/46)) ([4c42d7e](https://github.com/khuebt/herdr-runner-kit/commit/4c42d7e78c6579291a7de8dc815d9ec49f69e8ff))
* fail a runner whose agent exited back to its shell after a herdr restart ([#44](https://github.com/khuebt/herdr-runner-kit/issues/44)) ([4c42d7e](https://github.com/khuebt/herdr-runner-kit/commit/4c42d7e78c6579291a7de8dc815d9ec49f69e8ff))
* limit gc to the current main session and project runners by default ([#45](https://github.com/khuebt/herdr-runner-kit/issues/45)) ([4c42d7e](https://github.com/khuebt/herdr-runner-kit/commit/4c42d7e78c6579291a7de8dc815d9ec49f69e8ff))
* publish release candidates with notes ([#47](https://github.com/khuebt/herdr-runner-kit/issues/47)) ([4c42d7e](https://github.com/khuebt/herdr-runner-kit/commit/4c42d7e78c6579291a7de8dc815d9ec49f69e8ff))
* resubmit a first prompt whose Enter was lost ([#49](https://github.com/khuebt/herdr-runner-kit/issues/49)) ([4c42d7e](https://github.com/khuebt/herdr-runner-kit/commit/4c42d7e78c6579291a7de8dc815d9ec49f69e8ff))
* run each runner's agent in its own memory-capped systemd scope on Linux ([#43](https://github.com/khuebt/herdr-runner-kit/issues/43)) ([4c42d7e](https://github.com/khuebt/herdr-runner-kit/commit/4c42d7e78c6579291a7de8dc815d9ec49f69e8ff))
* show the shared plan-run worktree in show and list ([#48](https://github.com/khuebt/herdr-runner-kit/issues/48)) ([4c42d7e](https://github.com/khuebt/herdr-runner-kit/commit/4c42d7e78c6579291a7de8dc815d9ec49f69e8ff))
* wake the main session again after herdr restores it with claude --resume ([#42](https://github.com/khuebt/herdr-runner-kit/issues/42)) ([4c42d7e](https://github.com/khuebt/herdr-runner-kit/commit/4c42d7e78c6579291a7de8dc815d9ec49f69e8ff))

## [0.10.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.9.0...v0.10.0) (2026-10-15)


### Features

* shorten the command to hrk and keep herdr-runner-kit as an alias ([#37](https://github.com/khuebt/herdr-runner-kit/issues/37)) ([a14ef07](https://github.com/khuebt/herdr-runner-kit/commit/a14ef07ea91fbbcd24c8b0c94ca442345056d00e))

## [0.9.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.8.0...v0.9.0) (2026-10-15)


### ⚠ BREAKING CHANGES

* close kept runners on time, quieter stalls, squash-aware cleanup and compact show ([#32](https://github.com/khuebt/herdr-runner-kit/issues/32))

### Features

* close kept runners on time, quieter stalls, squash-aware cleanup and compact show ([#32](https://github.com/khuebt/herdr-runner-kit/issues/32)) ([841acaa](https://github.com/khuebt/herdr-runner-kit/commit/841acaa18b7d253ec61c80d6b6f2c8cb9ea3cff1))
* hand a runner near its context limit to a fresh session once ([#35](https://github.com/khuebt/herdr-runner-kit/issues/35)) ([99be511](https://github.com/khuebt/herdr-runner-kit/commit/99be511150a7735fa93fb9dc35c9d990f2bf428c))
* run an AgentKit plan one fresh runner per phase ([#34](https://github.com/khuebt/herdr-runner-kit/issues/34)) ([390bbed](https://github.com/khuebt/herdr-runner-kit/commit/390bbedd1a40def0923de70693541e0b2f333354))

## [0.8.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.7.2...v0.8.0) (2026-10-14)


### Features

* **project:** ask a direction round before full ux wireframes and design prototype ([#30](https://github.com/khuebt/herdr-runner-kit/issues/30)) ([9ac01c1](https://github.com/khuebt/herdr-runner-kit/commit/9ac01c195a1e60c4859f669991bc2733c79066db))

## [0.7.2](https://github.com/khuebt/herdr-runner-kit/compare/v0.7.1...v0.7.2) (2026-10-14)


### Bug Fixes

* **project:** keep local paths, credentials and feedback out of committed project files ([#28](https://github.com/khuebt/herdr-runner-kit/issues/28)) ([168b8a9](https://github.com/khuebt/herdr-runner-kit/commit/168b8a984c45c351bde4ad1893111d43896c88e6))

## [0.7.1](https://github.com/khuebt/herdr-runner-kit/compare/v0.7.0...v0.7.1) (2026-10-13)


### Bug Fixes

* remove the empty repository folder after the last worktree goes ([#26](https://github.com/khuebt/herdr-runner-kit/issues/26)) ([bae141b](https://github.com/khuebt/herdr-runner-kit/commit/bae141b213577cb5fa853c6343afca2daa249037))

## [0.7.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.6.0...v0.7.0) (2026-10-13)


### Features

* discovery stages, two hard gates and change control for projects ([#23](https://github.com/khuebt/herdr-runner-kit/issues/23)) ([428890e](https://github.com/khuebt/herdr-runner-kit/commit/428890e7063130f291c8bac5b12a452d40ff7d4f))
* milestone loop, release detection and graduation for projects ([#25](https://github.com/khuebt/herdr-runner-kit/issues/25)) ([57140c9](https://github.com/khuebt/herdr-runner-kit/commit/57140c998967f387df93e4b7161fbd12aa84cebf))

## [0.6.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.5.0...v0.6.0) (2026-10-13)


### Features

* start projects with new, a project record and status ([#21](https://github.com/khuebt/herdr-runner-kit/issues/21)) ([0272c1b](https://github.com/khuebt/herdr-runner-kit/commit/0272c1bc12bccb5f0d9744a43adf89f609bce39d))

## [0.5.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.4.0...v0.5.0) (2026-10-13)


### Features

* usage-limit fallback, branch sync and learning numbers ([#19](https://github.com/khuebt/herdr-runner-kit/issues/19)) ([edf9c1d](https://github.com/khuebt/herdr-runner-kit/commit/edf9c1d338866caacd9d051724c415dfb03b59c6))

## [0.4.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.3.0...v0.4.0) (2026-10-13)


### Features

* safer cleanup, git state in reports and runner keep ([#17](https://github.com/khuebt/herdr-runner-kit/issues/17)) ([860af5a](https://github.com/khuebt/herdr-runner-kit/commit/860af5a3e70c8310797f9f4e41603490ed51e717))

## [0.3.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.2.0...v0.3.0) (2026-10-13)


### Features

* brief before runners, named branches and worktree cleanup ([#15](https://github.com/khuebt/herdr-runner-kit/issues/15)) ([25b7349](https://github.com/khuebt/herdr-runner-kit/commit/25b73497dec4dd46f2bf581b9e128fd8f8ce1d4b))

## [0.2.0](https://github.com/khuebt/herdr-runner-kit/compare/v0.1.1...v0.2.0) (2026-10-13)


### Features

* pick a Claude config folder per runner ([#12](https://github.com/khuebt/herdr-runner-kit/issues/12)) ([e4261fa](https://github.com/khuebt/herdr-runner-kit/commit/e4261facb0d7c6df02ef56cd69949d21c5f6743d))

## [0.1.1](https://github.com/khuebt/herdr-runner-kit/compare/v0.1.0...v0.1.1) (2026-10-12)


### Bug Fixes

* release notes heading and closing runners in use ([#10](https://github.com/khuebt/herdr-runner-kit/issues/10)) ([dc456f7](https://github.com/khuebt/herdr-runner-kit/commit/dc456f715b227087b8fd6551ca068e948ceb4f8f))

## 0.1.0 (2026-10-12)


### Features

* add CLI skeleton with version command ([e3768b5](https://github.com/khuebt/herdr-runner-kit/commit/e3768b5b7a584e72a853f5322137134fc637e97b))
* add install script and upgrade ([#8](https://github.com/khuebt/herdr-runner-kit/issues/8)) ([6f77118](https://github.com/khuebt/herdr-runner-kit/commit/6f771186aa88b4975c20b60477de810ec9c74d81))
* add setup, doctor and the main-agent skill ([#7](https://github.com/khuebt/herdr-runner-kit/issues/7)) ([bf80301](https://github.com/khuebt/herdr-runner-kit/commit/bf80301faa2b6c41e3f87169221c265cb9d04c5b))
* add task model, config, state store and agent adapters ([#3](https://github.com/khuebt/herdr-runner-kit/issues/3)) ([281fb6f](https://github.com/khuebt/herdr-runner-kit/commit/281fb6f620d6f5c32fb63a41041880bba4b0cc6f))
* launch runners in herdr tabs ([#4](https://github.com/khuebt/herdr-runner-kit/issues/4)) ([bf419b4](https://github.com/khuebt/herdr-runner-kit/commit/bf419b4aab4051df3bba563d704c2603f478e936))
* report results, wait for news and chain tasks ([#5](https://github.com/khuebt/herdr-runner-kit/issues/5)) ([533868f](https://github.com/khuebt/herdr-runner-kit/commit/533868fd95a1ab6299fe2104f7371b171934a28b))
* send runner news to Telegram and route replies ([#6](https://github.com/khuebt/herdr-runner-kit/issues/6)) ([b96c36e](https://github.com/khuebt/herdr-runner-kit/commit/b96c36ebb95bc288edcdcde90b82a6e6744d6fae))


### Bug Fixes

* acceptance fixes for v0.1.0 ([#9](https://github.com/khuebt/herdr-runner-kit/issues/9)) ([3b1bc8f](https://github.com/khuebt/herdr-runner-kit/commit/3b1bc8fe7e1cea0fd47c6e42e821b5f4bdacc663))

## Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

This file is generated by release-please from Conventional Commit messages.
Do not edit it by hand.
