# Changelog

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
