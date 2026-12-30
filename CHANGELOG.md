# Changelog

## [3.29.0](https://github.com/onecli/onecli-cli/compare/v3.28.0...v3.29.0) (2026-12-30)


### Features

* **request:** add --another for one more account of an app ([#226](https://github.com/onecli/onecli-cli/issues/226)) ([fa79189](https://github.com/onecli/onecli-cli/commit/fa79189803b14dbe680f5a42ab84044932bd8a49))

## [3.28.0](https://github.com/onecli/onecli-cli/compare/v3.27.0...v3.28.0) (2026-12-29)


### Features

* **connect:** give Claude Code, Codex and jcode a stand-in login for the vault's model keys ([#223](https://github.com/onecli/onecli-cli/issues/223)) ([fcda4d5](https://github.com/onecli/onecli-cli/commit/fcda4d561bd4c1f518a28e3dbd525b180f095930))


### Bug Fixes

* **run:** keep gh's placeholder out of GH_TOKEN for jcode ([#224](https://github.com/onecli/onecli-cli/issues/224)) ([35c7784](https://github.com/onecli/onecli-cli/commit/35c77844f7ff55b73fd369c50cabfd3258338ac3))
* **skill:** read the skill again every hour, and say when an agent's copy is not kept up to date ([#222](https://github.com/onecli/onecli-cli/issues/222)) ([6a52fc4](https://github.com/onecli/onecli-cli/commit/6a52fc47619fed556f3522d4b4e2ba05412041dd))

## [3.27.0](https://github.com/onecli/onecli-cli/compare/v3.26.0...v3.27.0) (2026-12-24)


### Features

* see, collect and cancel the calls that wait for approval with onecli approvals ([#215](https://github.com/onecli/onecli-cli/issues/215)) ([ab02547](https://github.com/onecli/onecli-cli/commit/ab02547d7bc29685d4490263b28db836c6e95e2c))

## [3.26.0](https://github.com/onecli/onecli-cli/compare/v3.25.0...v3.26.0) (2026-12-24)


### Features

* **mcp:** onecli mcp apps, a vault's MCP address, and sessions a chat app started ([#218](https://github.com/onecli/onecli-cli/issues/218)) ([e20575c](https://github.com/onecli/onecli-cli/commit/e20575cf613d600f23a6cfd2271f6866999dd354))

## [3.25.0](https://github.com/onecli/onecli-cli/compare/v3.24.0...v3.25.0) (2026-12-23)


### Features

* **exec:** onecli exec works on Windows, without WSL ([#213](https://github.com/onecli/onecli-cli/issues/213)) ([d0d4923](https://github.com/onecli/onecli-cli/commit/d0d4923993ade74246099b578a464ddc5b7e56fd))
* **login:** ONECLI_CREDENTIALS_DIR and --device-name, for an app that signs in apart from the person ([#209](https://github.com/onecli/onecli-cli/issues/209)) ([377c62c](https://github.com/onecli/onecli-cli/commit/377c62ccb54527fdb7612f64467b7377def74d78))


### Bug Fixes

* **run:** start Codex with a login that names no account ([#214](https://github.com/onecli/onecli-cli/issues/214)) ([f787559](https://github.com/onecli/onecli-cli/commit/f78755909119faafb138aa0cde3233b29add8e79))
* **run:** under --enforce, Claude Code cannot read your keys either ([#212](https://github.com/onecli/onecli-cli/issues/212)) ([dd0a067](https://github.com/onecli/onecli-cli/commit/dd0a06709c13e8efcd6e9d3fc26c769f28a736b3))
* **sandbox:** an enforced agent cannot reach hidden keys or plant what runs outside later ([#211](https://github.com/onecli/onecli-cli/issues/211)) ([7a8b7c1](https://github.com/onecli/onecli-cli/commit/7a8b7c1852a8100cdf15b2780dfbca6c26a13a5e))

## [3.24.0](https://github.com/onecli/onecli-cli/compare/v3.23.0...v3.24.0) (2026-12-22)


### Features

* refresh the gateway certificates a session holds once a day ([#208](https://github.com/onecli/onecli-cli/issues/208)) ([03ce2e2](https://github.com/onecli/onecli-cli/commit/03ce2e207710ac3175224bd9ceb7a54aec100370))

## [3.23.0](https://github.com/onecli/onecli-cli/compare/v3.22.0...v3.23.0) (2026-12-21)


### Features

* **vaults:** llm-order list, set and reset ([#205](https://github.com/onecli/onecli-cli/issues/205)) ([3fb22df](https://github.com/onecli/onecli-cli/commit/3fb22df54f60d86a3cc22cfc71ba7a742e1a1fc4))

## [3.22.0](https://github.com/onecli/onecli-cli/compare/v3.21.1...v3.22.0) (2026-12-20)


### Features

* long-lived agents sign up by whose computer they run on, and get one line to send a person ([#202](https://github.com/onecli/onecli-cli/issues/202)) ([5de4090](https://github.com/onecli/onecli-cli/commit/5de409037c2000203cf83b25f6426c2c6605e860))

## [3.21.1](https://github.com/onecli/onecli-cli/compare/v3.21.0...v3.21.1) (2026-12-20)


### Bug Fixes

* **run:** give jcode one placeholder login and no same-provider account failover ([#201](https://github.com/onecli/onecli-cli/issues/201)) ([3ba9a43](https://github.com/onecli/onecli-cli/commit/3ba9a43bb9b03d067b456d7cd31f608a856bc171))

## [3.21.0](https://github.com/onecli/onecli-cli/compare/v3.20.0...v3.21.0) (2026-12-20)


### Features

* exec says a call the gateway holds and opens the page to answer it ([#196](https://github.com/onecli/onecli-cli/issues/196)) ([39ad339](https://github.com/onecli/onecli-cli/commit/39ad339e564c4ffaaf10bcebda5223f79598426d))

## [3.20.0](https://github.com/onecli/onecli-cli/compare/v3.19.0...v3.20.0) (2026-12-18)


### Features

* keys read their value from a connected password manager ([#197](https://github.com/onecli/onecli-cli/issues/197)) ([939e8be](https://github.com/onecli/onecli-cli/commit/939e8be9aa8d576c88c2ee0eb8da85dc0746832a))

## [3.19.0](https://github.com/onecli/onecli-cli/compare/v3.18.0...v3.19.0) (2026-12-16)


### Features

* one onecli skill with five files, and the hook names it ([#188](https://github.com/onecli/onecli-cli/issues/188)) ([01407e7](https://github.com/onecli/onecli-cli/commit/01407e7189969c3821136668fc5c19efa0d14bb0))

## [3.18.0](https://github.com/onecli/onecli-cli/compare/v3.17.0...v3.18.0) (2026-12-16)


### Features

* git and gh work through the gateway, and check --service-id ([#192](https://github.com/onecli/onecli-cli/issues/192)) ([d39f839](https://github.com/onecli/onecli-cli/commit/d39f8397c36a14bf35bdcf5b166beed60a091dca))

## [3.17.0](https://github.com/onecli/onecli-cli/compare/v3.16.0...v3.17.0) (2026-12-15)


### Features

* **cli:** signup and wait, an agent starts alone and a person claims later ([#190](https://github.com/onecli/onecli-cli/issues/190)) ([a43f506](https://github.com/onecli/onecli-cli/commit/a43f5069cd0e480516bca9a0226362c307114b10))

## [3.16.0](https://github.com/onecli/onecli-cli/compare/v3.15.0...v3.16.0) (2026-12-15)


### Features

* remove the demo command, and sessions create picks the vault ([#189](https://github.com/onecli/onecli-cli/issues/189)) ([c9a6491](https://github.com/onecli/onecli-cli/commit/c9a649101948ac5b745f27e863c7819bfd8a9adb))

## [3.15.0](https://github.com/onecli/onecli-cli/compare/v3.14.2...v3.15.0) (2026-12-14)


### Features

* **cli:** agent session cleanup ([#181](https://github.com/onecli/onecli-cli/issues/181)) ([7fa19f8](https://github.com/onecli/onecli-cli/commit/7fa19f82be3e65e683de76dbd8a48f55c99f1239))
* remove the sandbox command ([#186](https://github.com/onecli/onecli-cli/issues/186)) ([b7cb729](https://github.com/onecli/onecli-cli/commit/b7cb729421adf83058328bae5db26865ea302736))


### Bug Fixes

* **run:** a run started with a device key gets a working proxy ([#184](https://github.com/onecli/onecli-cli/issues/184)) ([75c8efe](https://github.com/onecli/onecli-cli/commit/75c8efee9d466a100b1602fc2075032ff2796766))

## [3.14.2](https://github.com/onecli/onecli-cli/compare/v3.14.1...v3.14.2) (2026-12-13)


### Bug Fixes

* a login wait of at most 5 minutes, and logout ends a session with its own token ([#182](https://github.com/onecli/onecli-cli/issues/182)) ([a9f79b9](https://github.com/onecli/onecli-cli/commit/a9f79b9301c715b2b24488bfc74301020814a3ad))

## [3.14.1](https://github.com/onecli/onecli-cli/compare/v3.14.0...v3.14.1) (2026-12-12)


### Bug Fixes

* **api:** wait out a short rate limit and send a safe call again ([#179](https://github.com/onecli/onecli-cli/issues/179)) ([075c979](https://github.com/onecli/onecli-cli/commit/075c9799393a29f8e4e22495441aeb4d303ca749))

## [3.14.0](https://github.com/onecli/onecli-cli/compare/v3.13.0...v3.14.0) (2026-12-10)


### Features

* remove access requests, and a Sign in group in the help ([#177](https://github.com/onecli/onecli-cli/issues/177)) ([af68d94](https://github.com/onecli/onecli-cli/commit/af68d94b8e7abcbfe462a27fa446766e91c9b188))

## [3.13.0](https://github.com/onecli/onecli-cli/compare/v3.12.0...v3.13.0) (2026-12-10)


### Features

* devices, one device key per login, and machine identities ([#175](https://github.com/onecli/onecli-cli/issues/175)) ([cb62621](https://github.com/onecli/onecli-cli/commit/cb62621501e67a0e6ff8039d0531642ab9dde14f))

## [3.12.0](https://github.com/onecli/onecli-cli/compare/v3.11.0...v3.12.0) (2026-12-10)


### Features

* identities and auth keys ([#172](https://github.com/onecli/onecli-cli/issues/172)) ([92a2061](https://github.com/onecli/onecli-cli/commit/92a2061e219ace3850dde0b7d160e305c4b84082))

## [3.11.0](https://github.com/onecli/onecli-cli/compare/v3.10.0...v3.11.0) (2026-12-09)


### Features

* a session token with no API named goes to the hosted API, like a key ([#170](https://github.com/onecli/onecli-cli/issues/170)) ([7c784e1](https://github.com/onecli/onecli-cli/commit/7c784e1b1fb1e2be976508f772005f733b757a6f))

## [3.10.0](https://github.com/onecli/onecli-cli/compare/v3.9.0...v3.10.0) (2026-12-09)


### Features

* services and agent sessions replace items and agents ([#167](https://github.com/onecli/onecli-cli/issues/167)) ([5068ef0](https://github.com/onecli/onecli-cli/commit/5068ef021260a6b0799e5e3cffec076f53648bed))

## [3.9.0](https://github.com/onecli/onecli-cli/compare/v3.8.0...v3.9.0) (2026-12-07)


### Features

* **exec:** --item names the item a command's calls use, and items shows ids ([#164](https://github.com/onecli/onecli-cli/issues/164)) ([e84ac99](https://github.com/onecli/onecli-cli/commit/e84ac9992ba74263a94b6a35f03aeef91fc4b745))

## [3.8.0](https://github.com/onecli/onecli-cli/compare/v3.7.0...v3.8.0) (2026-12-06)


### Features

* use a vault from your own computer with your sign-in ([#162](https://github.com/onecli/onecli-cli/issues/162)) ([b2b651a](https://github.com/onecli/onecli-cli/commit/b2b651a6fe9e3f66a5e97fba35460a16f4f6b8dc))

## [3.7.0](https://github.com/onecli/onecli-cli/compare/v3.6.0...v3.7.0) (2026-12-03)


### Features

* start.ps1 and install.ps1 for Windows ([#157](https://github.com/onecli/onecli-cli/issues/157)) ([ca5ce2e](https://github.com/onecli/onecli-cli/commit/ca5ce2e35404949c955518964f6bcd4e48e1556e))


### Bug Fixes

* **sandbox:** audit probes leave no trace, and their tests run in a throwaway home ([#154](https://github.com/onecli/onecli-cli/issues/154)) ([d4284b4](https://github.com/onecli/onecli-cli/commit/d4284b44ead0c0e2a924b7ba3200bc6b25250eea))
* **sandbox:** skip the docker-socket check when Docker is not running ([#156](https://github.com/onecli/onecli-cli/issues/156)) ([e4b7a56](https://github.com/onecli/onecli-cli/commit/e4b7a567f9ca6b5353801ac8b85b61751d38f66f))
* **setup:** Windows install keeps the user PATH's variables and shows why it failed ([#160](https://github.com/onecli/onecli-cli/issues/160)) ([c7d10f5](https://github.com/onecli/onecli-cli/commit/c7d10f56124f15e3799da8bd37ab1219bb97a96b))

## [3.6.0](https://github.com/onecli/onecli-cli/compare/v3.5.0...v3.6.0) (2026-12-03)


### Features

* **help:** list demo as a preview and point agents to llms.txt and auth.md ([#153](https://github.com/onecli/onecli-cli/issues/153)) ([e6c5347](https://github.com/onecli/onecli-cli/commit/e6c5347803032d42cfe933baa15d78a48ec752a9))
* **update:** onecli keeps itself up to date, installing only releases signed by a OneCLI key ([#151](https://github.com/onecli/onecli-cli/issues/151)) ([4b3bf62](https://github.com/onecli/onecli-cli/commit/4b3bf627329406a4724d755f847a926a1db8cf4d))

## [3.5.0](https://github.com/onecli/onecli-cli/compare/v3.4.0...v3.5.0) (2026-12-02)


### Features

* **demo:** onecli demo open opens the sandbox's desktop ([#143](https://github.com/onecli/onecli-cli/issues/143)) ([a359912](https://github.com/onecli/onecli-cli/commit/a3599124c1e92f2c30355c111ffc5139780bc6f7))
* **login:** say which agent signs in (--kind, else guessed) ([#141](https://github.com/onecli/onecli-cli/issues/141)) ([c6e289f](https://github.com/onecli/onecli-cli/commit/c6e289f213e0415a8160e2626402d59443d07d0c))
* **setup:** onecli.sh/setup, one command that installs onecli and signs you in to hosted ([#142](https://github.com/onecli/onecli-cli/issues/142)) ([b47b59e](https://github.com/onecli/onecli-cli/commit/b47b59ee7215b64a958bb3b8df9d8042ab84517c))
* **setup:** open onecli.sh/setup with the onecli banner ([#145](https://github.com/onecli/onecli-cli/issues/145)) ([fb5cda5](https://github.com/onecli/onecli-cli/commit/fb5cda515f453dd50e69991f0b5bfe120c2e0ad3))
* **start:** serve the hosted setup at onecli.sh/start ([#148](https://github.com/onecli/onecli-cli/issues/148)) ([b6d745a](https://github.com/onecli/onecli-cli/commit/b6d745a0a29620b7b9226e5d8f49b6f1427f80e1))


### Bug Fixes

* **login:** count down only for a person at a terminal, with no escape codes ([#150](https://github.com/onecli/onecli-cli/issues/150)) ([d055d45](https://github.com/onecli/onecli-cli/commit/d055d45474f78fa5863b9abf88cc132d694f0c9f))
* **start:** the guide's new address and signed-in account in the prompt, and a countdown before the browser opens ([#146](https://github.com/onecli/onecli-cli/issues/146)) ([5138fbe](https://github.com/onecli/onecli-cli/commit/5138fbe525ac20ae01edf53e123eb87e12291b26))

## [3.4.0](https://github.com/onecli/onecli-cli/compare/v3.3.0...v3.4.0) (2026-12-01)


### Features

* onecli 3.4, readable text for people and JSON for programs ([#138](https://github.com/onecli/onecli-cli/issues/138)) ([b8c3aac](https://github.com/onecli/onecli-cli/commit/b8c3aacfe9942c0a0fa6b303316833790156a3b9))

## [3.3.0](https://github.com/onecli/onecli-cli/compare/v3.2.0...v3.3.0) (2026-12-01)


### Features

* **demo:** add the demo sandbox commands (onecli demo) ([#136](https://github.com/onecli/onecli-cli/issues/136)) ([c2be37c](https://github.com/onecli/onecli-cli/commit/c2be37c72929cd8b1d04c696bb25f2a9628b1358))

## [3.2.0](https://github.com/onecli/onecli-cli/compare/v3.1.0...v3.2.0) (2026-12-01)


### Features

* **connect:** send the agent kind and the real system ([#135](https://github.com/onecli/onecli-cli/issues/135)) ([7eb3791](https://github.com/onecli/onecli-cli/commit/7eb37919bf09bd69241cc87d1f79130083f92a9b))

## [3.1.0](https://github.com/onecli/onecli-cli/compare/v3.0.1...v3.1.0) (2026-11-30)


### Features

* onecli login, connect --vault and the manager commands ([#133](https://github.com/onecli/onecli-cli/issues/133)) ([30c5ffc](https://github.com/onecli/onecli-cli/commit/30c5ffca9c960768c30de777b4b0cca656f51a78))

## [3.0.1](https://github.com/onecli/onecli-cli/compare/v3.0.0...v3.0.1) (2026-11-30)


### Bug Fixes

* **skill:** open the connect link in the browser and still show it ([#130](https://github.com/onecli/onecli-cli/issues/130)) ([615f3f1](https://github.com/onecli/onecli-cli/commit/615f3f113ab1cfb7eb60ea2e132b39b4814ee6f2))
* **skill:** quote the connect link when opening it, and drop the claim step ([#132](https://github.com/onecli/onecli-cli/issues/132)) ([9606c96](https://github.com/onecli/onecli-cli/commit/9606c96d3e6638c1800b5c367816ca331e266ce9))

## [3.0.0](https://github.com/onecli/onecli-cli/compare/v2.11.0...v3.0.0) (2026-11-29)


### Features

* **run:** universal --enforce — OneCLI-owned OS sandbox wraps any agent ([#105](https://github.com/onecli/onecli-cli/issues/105)) ([a27b6de](https://github.com/onecli/onecli-cli/commit/a27b6de60bf5e479c71b2fc0db823ed16a38648c))


### Bug Fixes

* **agent:** agent.env names the api that minted the credential ([152008f](https://github.com/onecli/onecli-cli/commit/152008f18a7b25621e920f63894ec48430a9cc12))
* **run:** stop registering the noisy gateway hook for Codex ([#110](https://github.com/onecli/onecli-cli/issues/110)) ([86415d3](https://github.com/onecli/onecli-cli/commit/86415d347ef949297f3fa633cc15d55ad4cca03e))


### Miscellaneous Chores

* release 3.0.0 ([#128](https://github.com/onecli/onecli-cli/issues/128)) ([4da9e9f](https://github.com/onecli/onecli-cli/commit/4da9e9f827c08d788d1111db3ea78d444a26efed))

## [2.11.0](https://github.com/onecli/onecli-cli/compare/v2.10.0...v2.11.0) (2026-07-30)


### Features

* **run:** OpenClaw joins the supported agents table ([#108](https://github.com/onecli/onecli-cli/issues/108)) ([02a40ec](https://github.com/onecli/onecli-cli/commit/02a40ec2147d40f85b08b295bf422dfcb66c2754))

## [2.10.0](https://github.com/onecli/onecli-cli/compare/v2.9.0...v2.10.0) (2026-07-30)


### Features

* **run:** persistent agent identity via the agent config key and ONECLI_AGENT ([#106](https://github.com/onecli/onecli-cli/issues/106)) ([fe5c399](https://github.com/onecli/onecli-cli/commit/fe5c399a264694fa184d743cc092e1f3455c033c))

## [2.9.0](https://github.com/onecli/onecli-cli/compare/v2.8.1...v2.9.0) (2026-07-29)


### Features

* **agents:** grants — the per-agent credential attach surface ([#102](https://github.com/onecli/onecli-cli/issues/102)) ([d8f38aa](https://github.com/onecli/onecli-cli/commit/d8f38aa33ae9db8510d62d3f546c79eecf451935))

## [2.8.1](https://github.com/onecli/onecli-cli/compare/v2.8.0...v2.8.1) (2026-07-29)


### Bug Fixes

* **build:** restore the Windows build broken by the enforce forwarder ([#100](https://github.com/onecli/onecli-cli/issues/100)) ([38e2b84](https://github.com/onecli/onecli-cli/commit/38e2b84f44d8e9632502c488e55187eaecc5cdf4))

## [2.8.0](https://github.com/onecli/onecli-cli/compare/v2.7.0...v2.8.0) (2026-07-29)


### Features

* **run:** --enforce - OS-enforced gateway egress via Claude Code's sandbox ([#98](https://github.com/onecli/onecli-cli/issues/98)) ([2b7b5e1](https://github.com/onecli/onecli-cli/commit/2b7b5e1cb3c256f34ecdad572dd20442b62192fa))

## [2.7.0](https://github.com/onecli/onecli-cli/compare/v2.6.0...v2.7.0) (2026-07-25)


### Features

* add the policy reflection commands, mark the retired ones ([#95](https://github.com/onecli/onecli-cli/issues/95)) ([14d7ea5](https://github.com/onecli/onecli-cli/commit/14d7ea56402c12974036b8fb79615777e31b9803))

## [2.6.0](https://github.com/onecli/onecli-cli/compare/v2.5.0...v2.6.0) (2026-07-21)


### Features

* add the policy command family (/v1/policy + /v1/org/policy) ([#93](https://github.com/onecli/onecli-cli/issues/93)) ([6741097](https://github.com/onecli/onecli-cli/commit/6741097cec2abc19347a7df54f4fd368357e74d9))

## [2.5.0](https://github.com/onecli/onecli-cli/compare/v2.4.0...v2.5.0) (2026-07-05)


### Features

* identity-only permission catalogs in rule and app output ([#91](https://github.com/onecli/onecli-cli/issues/91)) ([00613a4](https://github.com/onecli/onecli-cli/commit/00613a4be62139af26ef63b75e7e92cc307e4a8b))

## [2.4.0](https://github.com/onecli/onecli-cli/compare/v2.3.1...v2.4.0) (2026-07-04)


### Features

* add org apps connect and authorize commands ([#88](https://github.com/onecli/onecli-cli/issues/88)) ([e5b75db](https://github.com/onecli/onecli-cli/commit/e5b75db5a37e22f49a5027c9547622e5ff4a040f))


### Bug Fixes

* refresh stale gateway proxy_url in Codex config on each run ([#89](https://github.com/onecli/onecli-cli/issues/89)) ([1a01afc](https://github.com/onecli/onecli-cli/commit/1a01afcf4fd4c846ef0215860dd133d4149ae473))

## [2.3.1](https://github.com/onecli/onecli-cli/compare/v2.3.0...v2.3.1) (2026-07-04)


### Bug Fixes

* register gateway hook in Codex's native hooks.json so it fires ([#84](https://github.com/onecli/onecli-cli/issues/84)) ([e097d12](https://github.com/onecli/onecli-cli/commit/e097d12679de28d63da1d34e64b60d4bd6cae89a))

## [2.3.0](https://github.com/onecli/onecli-cli/compare/v2.2.7...v2.3.0) (2026-07-03)


### Features

* align the CLI with the current cloud API and expose its full surface ([#85](https://github.com/onecli/onecli-cli/issues/85)) ([5d5a0c8](https://github.com/onecli/onecli-cli/commit/5d5a0c8a79c5f5801df249b8aaf61f5c1aecff50))

## [2.2.7](https://github.com/onecli/onecli-cli/compare/v2.2.6...v2.2.7) (2026-06-23)


### Bug Fixes

* add support for hermes ([#74](https://github.com/onecli/onecli-cli/issues/74)) ([e830622](https://github.com/onecli/onecli-cli/commit/e830622769db52d6c91f6c79b3d6a2267b00aa5f))

## [2.2.6](https://github.com/onecli/onecli-cli/compare/v2.2.5...v2.2.6) (2026-06-15)


### Bug Fixes

* rewrite container CODEX_HOME to local ~/.codex on run ([#81](https://github.com/onecli/onecli-cli/issues/81)) ([56c26bb](https://github.com/onecli/onecli-cli/commit/56c26bb82680d9710304c6741ae7c2d4cee2f2ab))

## [2.2.5](https://github.com/onecli/onecli-cli/compare/v2.2.4...v2.2.5) (2026-06-10)


### Bug Fixes

* stamp Codex auth stub last_refresh at write time ([#79](https://github.com/onecli/onecli-cli/issues/79)) ([c6689ac](https://github.com/onecli/onecli-cli/commit/c6689aca03dbaf5a743fca6862bf2ed2c190268f))

## [2.2.4](https://github.com/onecli/onecli-cli/compare/v2.2.3...v2.2.4) (2026-06-03)


### Bug Fixes

* align org API routes with project-level paths ([#77](https://github.com/onecli/onecli-cli/issues/77)) ([22cd982](https://github.com/onecli/onecli-cli/commit/22cd9826945b90a1f4ed01a08e447489e9eed16d))

## [2.2.3](https://github.com/onecli/onecli-cli/compare/v2.2.2...v2.2.3) (2026-06-02)


### Bug Fixes

* add codex native proxy config and universal gateway skill fallback ([#75](https://github.com/onecli/onecli-cli/issues/75)) ([21e11d5](https://github.com/onecli/onecli-cli/commit/21e11d541d9c62252170eae4af630b9c1cdabdd1))

## [2.2.2](https://github.com/onecli/onecli-cli/compare/v2.2.1...v2.2.2) (2026-05-31)


### Bug Fixes

* add codex secret type and --file flag for secrets create ([#71](https://github.com/onecli/onecli-cli/issues/71)) ([dc2064c](https://github.com/onecli/onecli-cli/commit/dc2064c8671eba08e72bb6afecdd86a0cde8c700))

## [2.2.1](https://github.com/onecli/onecli-cli/compare/v2.2.0...v2.2.1) (2026-05-31)


### Bug Fixes

* add --cloud-url flag to migrate command ([#70](https://github.com/onecli/onecli-cli/issues/70)) ([96ae126](https://github.com/onecli/onecli-cli/commit/96ae12626b4b6eb26e1dcf7537930663edd22a31))

## [2.2.0](https://github.com/onecli/onecli-cli/compare/v2.1.0...v2.2.0) (2026-05-21)


### Features

* add disconnect api endpoints ([#67](https://github.com/onecli/onecli-cli/issues/67)) ([f458d89](https://github.com/onecli/onecli-cli/commit/f458d891964a08da63a949eea1f631c397904399))

## [2.1.0](https://github.com/onecli/onecli-cli/compare/v2.0.1...v2.1.0) (2026-05-20)


### Features

* add org subcommands for apps, connections, rules, and secrets ([#65](https://github.com/onecli/onecli-cli/issues/65)) ([5411e02](https://github.com/onecli/onecli-cli/commit/5411e029e6ace0d31fc81f484af8f8778c5eb119))

## [2.0.1](https://github.com/onecli/onecli-cli/compare/v2.0.0...v2.0.1) (2026-05-19)


### Bug Fixes

* bc for api ([#63](https://github.com/onecli/onecli-cli/issues/63)) ([30e73b7](https://github.com/onecli/onecli-cli/commit/30e73b799199d41077a94749898cf58bfdba5fd8))

## [2.0.0](https://github.com/onecli/onecli-cli/compare/v1.7.3...v2.0.0) (2026-05-19)


### ⚠ BREAKING CHANGES

* All API endpoints now use /v1 prefix instead of /api. The default base URL is now api.onecli.sh. Clients using the previous /api prefix must update their configuration.

### Features

* migrate API prefix from /api to /v1 and default to api.onecli.sh ([#61](https://github.com/onecli/onecli-cli/issues/61)) ([c960ba3](https://github.com/onecli/onecli-cli/commit/c960ba3fd6fbb4da8ac062d062425e245c20cd5a))

## [1.7.3](https://github.com/onecli/onecli-cli/compare/v1.7.2...v1.7.3) (2026-05-19)


### Bug Fixes

* accept openai as valid secret type in secrets create ([#59](https://github.com/onecli/onecli-cli/issues/59)) ([5d236e4](https://github.com/onecli/onecli-cli/commit/5d236e4bb3d699430142a1573435836cb210588c))
* require --confirm flag for project deletion ([#57](https://github.com/onecli/onecli-cli/issues/57)) ([eac5b4f](https://github.com/onecli/onecli-cli/commit/eac5b4fe2e5c2817eb774d3f1e8b2742f129c6d2))

## [1.7.2](https://github.com/onecli/onecli-cli/compare/v1.7.1...v1.7.2) (2026-05-18)


### Bug Fixes

* show server version and status in version command ([#31](https://github.com/onecli/onecli-cli/issues/31)) ([e13fa7e](https://github.com/onecli/onecli-cli/commit/e13fa7e1502a7386d0d6fb9e3a0756ce0d9cfb93))
* use canonical onecli.sh domain without www prefix ([#55](https://github.com/onecli/onecli-cli/issues/55)) ([0f334f7](https://github.com/onecli/onecli-cli/commit/0f334f7bc2967883e72da651e3da037b6cb08464))

## [1.7.1](https://github.com/onecli/onecli-cli/compare/v1.7.0...v1.7.1) (2026-05-17)


### Bug Fixes

* auto-install gateway detection hook on agent launch ([#54](https://github.com/onecli/onecli-cli/issues/54)) ([8568f74](https://github.com/onecli/onecli-cli/commit/8568f74be86c27cec663e01b9a30c5e819211832))
* replace raw Go errors with user-friendly messages ([#51](https://github.com/onecli/onecli-cli/issues/51)) ([6c13313](https://github.com/onecli/onecli-cli/commit/6c133134deec70918fe59d94f7b44d71f59c7ed2))
* replace raw network errors with user-friendly gateway messages ([#49](https://github.com/onecli/onecli-cli/issues/49)) ([177c968](https://github.com/onecli/onecli-cli/commit/177c96894331ca9351480944bc6efa2c6ac2fb46))
* surface gateway credential warnings before launching agent ([#53](https://github.com/onecli/onecli-cli/issues/53)) ([227f251](https://github.com/onecli/onecli-cli/commit/227f2516e378df989bf69374f8eb4841d6f564d0))

## [1.7.0](https://github.com/onecli/onecli-cli/compare/v1.6.1...v1.7.0) (2026-05-07)


### Features

* unified gateway skill with API fetch ([#47](https://github.com/onecli/onecli-cli/issues/47)) ([e8e272d](https://github.com/onecli/onecli-cli/commit/e8e272ddf3ec1f89373fa7e2f5ad483947e2b50c))

## [1.6.1](https://github.com/onecli/onecli-cli/compare/v1.6.0...v1.6.1) (2026-05-07)


### Bug Fixes

* include system CAs in gateway CA bundle ([#45](https://github.com/onecli/onecli-cli/issues/45)) ([5ec9556](https://github.com/onecli/onecli-cli/commit/5ec95566d8ca5f45e945bbab8a57e1ddc43cf0c1))

## [1.6.0](https://github.com/onecli/onecli-cli/compare/v1.5.3...v1.6.0) (2026-05-03)


### Features

* split Secrets tab into Custom and LLMs tabs on Connections page ([#42](https://github.com/onecli/onecli-cli/issues/42)) ([149f451](https://github.com/onecli/onecli-cli/commit/149f451a11b2b667c25203844a6bc40020e80c19))

## [1.5.3](https://github.com/onecli/onecli-cli/compare/v1.5.2...v1.5.3) (2026-05-02)


### Bug Fixes

* use ONECLI_URL template var for OAuth connect URL in gateway skill ([#40](https://github.com/onecli/onecli-cli/issues/40)) ([98e66d2](https://github.com/onecli/onecli-cli/commit/98e66d214aab3b531808bdf412bb61988d5bcc45))

## [1.5.2](https://github.com/onecli/onecli-cli/compare/v1.5.1...v1.5.2) (2026-05-02)


### Bug Fixes

* strip ANTHROPIC_API_KEY to avoid Claude Code prompt ([#38](https://github.com/onecli/onecli-cli/issues/38)) ([9d977e8](https://github.com/onecli/onecli-cli/commit/9d977e8e49da631db110033647d773c45355a57a))

## [1.5.1](https://github.com/onecli/onecli-cli/compare/v1.5.0...v1.5.1) (2026-05-01)


### Bug Fixes

* resolve Electron proxy auth and improve gateway skill UX ([#36](https://github.com/onecli/onecli-cli/issues/36)) ([4a69e32](https://github.com/onecli/onecli-cli/commit/4a69e32a5f0be063d9da5fc520148e6209abb355))

## [1.5.0](https://github.com/onecli/onecli-cli/compare/v1.4.1...v1.5.0) (2026-04-28)


### Features

* add project scoping and restore agent secret commands ([#34](https://github.com/onecli/onecli-cli/issues/34)) ([f0c567c](https://github.com/onecli/onecli-cli/commit/f0c567c4bb26b9ac8eaada0f58c5c82814d64edd))
* support query param injection in secrets CLI ([#32](https://github.com/onecli/onecli-cli/issues/32)) ([9a04dee](https://github.com/onecli/onecli-cli/commit/9a04dee92c45ace05b182432e1caea6a0df2b2b5))

## [1.4.1](https://github.com/onecli/onecli-cli/compare/v1.4.0...v1.4.1) (2026-04-23)


### Bug Fixes

* dynamic skill generation and correct connection polling ([#27](https://github.com/onecli/onecli-cli/issues/27)) ([1e93f8d](https://github.com/onecli/onecli-cli/commit/1e93f8d8c6e139fc65a29e4db59bf4da3f4f1099))
* rename ONECLI_DASHBOARD_URL to ONECLI_URL to match SDK convention ([#29](https://github.com/onecli/onecli-cli/issues/29)) ([d2d28a6](https://github.com/onecli/onecli-cli/commit/d2d28a63d3e93ce8b59d1ab9d423d59586cde159))

## [1.4.0](https://github.com/onecli/onecli-cli/compare/v1.3.1...v1.4.0) (2026-04-23)


### Features

* add "onecli run" command to wrap agent processes with gateway access ([#23](https://github.com/onecli/onecli-cli/issues/23)) ([87172a1](https://github.com/onecli/onecli-cli/commit/87172a10e2d8e9724fb2cab26b59ceedbccb806c))

## [1.3.1](https://github.com/onecli/onecli-cli/compare/v1.3.0...v1.3.1) (2026-04-23)


### Bug Fixes

* use server-side proxy for version lookup to avoid github api rate limits ([#24](https://github.com/onecli/onecli-cli/issues/24)) ([74a9211](https://github.com/onecli/onecli-cli/commit/74a9211d11e1e6e83120a48eead819a16b458860))

## [1.3.0](https://github.com/onecli/onecli-cli/compare/v1.2.1...v1.3.0) (2026-04-20)


### Features

* add data migration from self-hosted to cloud ([#21](https://github.com/onecli/onecli-cli/issues/21)) ([c34d2e7](https://github.com/onecli/onecli-cli/commit/c34d2e77b1ccf3cb03ee31d2fa066f9822ffc2eb))

## [1.2.1](https://github.com/onecli/onecli-cli/compare/v1.2.0...v1.2.1) (2026-04-06)


### Bug Fixes

* add apps get command with server-side hint passthrough ([#19](https://github.com/onecli/onecli-cli/issues/19)) ([9cef29e](https://github.com/onecli/onecli-cli/commit/9cef29ec4c273adee3f8a29b3ce739cfd2755b5f))

## [1.2.0](https://github.com/onecli/onecli-cli/compare/v1.1.1...v1.2.0) (2026-04-06)


### Features

* add apps connect/list/disconnect commands for OAuth app connections ([#12](https://github.com/onecli/onecli-cli/issues/12)) ([49cccb2](https://github.com/onecli/onecli-cli/commit/49cccb26e64c89ede99b65bb54e5bf6bab1fb25f))


### Bug Fixes

* add contextual dashboard hint as first property in all JSON responses ([#13](https://github.com/onecli/onecli-cli/issues/13)) ([b127ac2](https://github.com/onecli/onecli-cli/commit/b127ac2bcc41373ed7b13cad84c4fac7588c08f6))
* add warning field to secrets API response ([#11](https://github.com/onecli/onecli-cli/issues/11)) ([eabe16a](https://github.com/onecli/onecli-cli/commit/eabe16a621346b6fddd5f751bcad85098d9a279f))
* unify REST API under /api/apps/:provider ([#15](https://github.com/onecli/onecli-cli/issues/15)) ([d7b61c7](https://github.com/onecli/onecli-cli/commit/d7b61c705f0ff69daf50a1b545af1dca4f4c1fdd))

## [1.1.1](https://github.com/onecli/onecli-cli/compare/v1.1.0...v1.1.1) (2026-04-05)


### Bug Fixes

* add contextual dashboard hint as first property in all JSON responses ([#8](https://github.com/onecli/onecli-cli/issues/8)) ([cb64385](https://github.com/onecli/onecli-cli/commit/cb64385180b1633284351bda25e3055060e0c35c))

## [1.1.0](https://github.com/onecli/onecli-cli/compare/v1.0.1...v1.1.0) (2026-03-23)


### Features

* add policy rules commands with input hardening ([#7](https://github.com/onecli/onecli-cli/issues/7)) ([871ebc4](https://github.com/onecli/onecli-cli/commit/871ebc4ea1e6a801e68aff3134a394519f599ce3))


### Bug Fixes

* add curl install command to README ([#5](https://github.com/onecli/onecli-cli/issues/5)) ([56cc104](https://github.com/onecli/onecli-cli/commit/56cc104cd1845fda79cd42dde01e9c0eb15012a3))

## [1.0.1](https://github.com/onecli/onecli-cli/compare/v1.0.0...v1.0.1) (2026-03-17)


### Bug Fixes

* set-secrets automatically switches agent to selective mode ([#3](https://github.com/onecli/onecli-cli/issues/3)) ([fd1131b](https://github.com/onecli/onecli-cli/commit/fd1131b4d7a33c3837e70302b24d306f9c37eb29))

## 1.0.0 (2026-03-17)


### Features

* add onecli CLI tool for managing agents, secrets, and configuration ([#1](https://github.com/onecli/onecli-cli/issues/1)) ([aa3628b](https://github.com/onecli/onecli-cli/commit/aa3628b53f6619187d0d82442ffa48582c6d0357))
