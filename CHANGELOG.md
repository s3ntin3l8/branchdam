# Changelog

## [0.49.2](https://github.com/s3ntin3l8/branchdam/compare/v0.49.1...v0.49.2) (2027-01-02)


### Bug Fixes

* **api:** join detached password-reset and PAT touch goroutines before db.Close ([4f757ef](https://github.com/s3ntin3l8/branchdam/commit/4f757ef360e61fed9e58038d2da685ae2416c3aa))
* **auth:** check Origin scheme in crossSiteGuard and escape username in otpauth URI ([b45362f](https://github.com/s3ntin3l8/branchdam/commit/b45362f975a4c3e540c5743f30b8c20a613ee50f))
* **auth:** gate /openapi-3.0.* and /schemas/* and use auth.IsAdmin in openAPIMiddleware ([2280ec3](https://github.com/s3ntin3l8/branchdam/commit/2280ec3c974a297dae15e4cae66acb4a64f91fe7))
* **graph:** route media file reads through storage.Guard.OpenRead ([582b7ea](https://github.com/s3ntin3l8/branchdam/commit/582b7eab516e0815c034083ddd99ad508127c1b0))
* **web:** escape map.attribution before Leaflet innerHTML and validate in settings ([cbdd426](https://github.com/s3ntin3l8/branchdam/commit/cbdd426c5a390cae8ca693ac360f9b725b767911)), refs [#1860](https://github.com/s3ntin3l8/branchdam/issues/1860)

## [0.49.1](https://github.com/s3ntin3l8/branchdam/compare/v0.49.0...v0.49.1) (2026-12-29)


### Bug Fixes

* **thumbs:** scale rotated stills before rotating them ([#1849](https://github.com/s3ntin3l8/branchdam/issues/1849)) ([591b5bb](https://github.com/s3ntin3l8/branchdam/commit/591b5bb6b5a3d718b37f7bac85f4cf7419ff6101))


### Performance Improvements

* **api:** analyse a RAW+JPEG pair once ([#1853](https://github.com/s3ntin3l8/branchdam/issues/1853)) ([34620b0](https://github.com/s3ntin3l8/branchdam/commit/34620b02a7e46845100a0243653dbb072b72985e))
* **api:** hold face, search and OCR work while uploads arrive ([#1852](https://github.com/s3ntin3l8/branchdam/issues/1852)) ([4c6ea5b](https://github.com/s3ntin3l8/branchdam/commit/4c6ea5bfaa11298b1294a468d9089601590b0139))
* **api:** one shared memory budget for image decodes ([#1851](https://github.com/s3ntin3l8/branchdam/issues/1851)) ([004cc2f](https://github.com/s3ntin3l8/branchdam/commit/004cc2f35034daae384bd16829053c705809f60d))

## [0.49.0](https://github.com/s3ntin3l8/branchdam/compare/v0.48.0...v0.49.0) (2026-12-27)


### Features

* **api:** hiding a person also hides their faces seen once ([c98059c](https://github.com/s3ntin3l8/branchdam/commit/c98059c3275824e51841d6b403c44ff6d8cb014b))
* **api:** list groups of faces that are probably the same person ([df7a47d](https://github.com/s3ntin3l8/branchdam/commit/df7a47d7a4b408fa78b435a8523eb00450b2100e))
* **faces:** propose a person already recognised in the same clip ([f9e1aae](https://github.com/s3ntin3l8/branchdam/commit/f9e1aae0f9628f77578a98defc5d106c33513210))
* **geotag:** refresh location suggestions and mark estimated locations ([#1822](https://github.com/s3ntin3l8/branchdam/issues/1822)) ([e95a171](https://github.com/s3ntin3l8/branchdam/commit/e95a171b130a613b9022f306930c7306d59e16fa))
* **mcp:** narrow similar assets by media type, capture time and place ([29a80b2](https://github.com/s3ntin3l8/branchdam/commit/29a80b2fc634bed4fb9667c7f329448b9177502a)), refs [#1841](https://github.com/s3ntin3l8/branchdam/issues/1841)
* **web:** leave small background faces out of people seen once ([6c8a377](https://github.com/s3ntin3l8/branchdam/commit/6c8a377bbee3f3a585dc7dc7c7321fa359418654)), refs [#1824](https://github.com/s3ntin3l8/branchdam/issues/1824)
* **web:** review groups of faces that are probably the same person ([0be9404](https://github.com/s3ntin3l8/branchdam/commit/0be94046e87c5186048ff7a29a567f5bdfd36121))
* **web:** review location suggestions by shoot ([#1832](https://github.com/s3ntin3l8/branchdam/issues/1832)) ([3c49cfb](https://github.com/s3ntin3l8/branchdam/commit/3c49cfbdb58b4891843fff9d4e4142b55c7c533d))


### Bug Fixes

* **api:** curate the remaining foreign-polygon border places ([f1bd524](https://github.com/s3ntin3l8/branchdam/commit/f1bd524257c069a778f0571bd9acca591f494d8a))
* **api:** curate the small foreign-polygon border place groups ([#1840](https://github.com/s3ntin3l8/branchdam/issues/1840)) ([0ac0d3e](https://github.com/s3ntin3l8/branchdam/commit/0ac0d3ec5346c59e0e0a69439ce19088d8b66dc4))
* **faces:** two faces in one frame can both be assigned to the same person ([73c20e1](https://github.com/s3ntin3l8/branchdam/commit/73c20e1fd21e143def8db7132c7d345655145aad))
* **geotag:** keep a rejected location suggestion away until its evidence changes ([#1830](https://github.com/s3ntin3l8/branchdam/issues/1830)) ([b999a0c](https://github.com/s3ntin3l8/branchdam/commit/b999a0cee46364c96c05bd0a91ee4553fb4c73f7))
* **geotag:** take a location from a parent that can have one ([c16c82a](https://github.com/s3ntin3l8/branchdam/commit/c16c82a7e0b9b189b03b8b106ef4683f54561524)), refs [#1817](https://github.com/s3ntin3l8/branchdam/issues/1817)
* **web:** the People page shows only the first 200 people ([ccccada](https://github.com/s3ntin3l8/branchdam/commit/ccccada8497f4e1a61ba435f8e54e582e6d424fe))

## [0.48.0](https://github.com/s3ntin3l8/branchdam/compare/v0.47.0...v0.48.0) (2026-12-27)


### Features

* **agent:** link finished films to their clips from Resolve render jobs ([32edb04](https://github.com/s3ntin3l8/branchdam/commit/32edb0485fbc72f31d0e22f62efab79080bb468d)), refs [#1806](https://github.com/s3ntin3l8/branchdam/issues/1806)
* **agent:** suggest a Resolve timeline's film by name ([eade0b7](https://github.com/s3ntin3l8/branchdam/commit/eade0b7d7cf263c07e12008a66447226e4800778)), refs [#1807](https://github.com/s3ntin3l8/branchdam/issues/1807)
* **sync:** keep albums and favourites when an edit replaces an original ([d3cf52b](https://github.com/s3ntin3l8/branchdam/commit/d3cf52bea51fa290f9deed4a9b744fecc2700088)), refs [#881](https://github.com/s3ntin3l8/branchdam/issues/881)


### Bug Fixes

* **ci:** keep the visual capture alive when a page closes mid-request ([#1810](https://github.com/s3ntin3l8/branchdam/issues/1810)) ([643a618](https://github.com/s3ntin3l8/branchdam/commit/643a618832804b61f618082a10d6b76c1d42e38c))
* **geotag:** drop a location suggestion once its file is linked to its original ([#1814](https://github.com/s3ntin3l8/branchdam/issues/1814)) ([dfc7f1b](https://github.com/s3ntin3l8/branchdam/commit/dfc7f1bcfdaeb5a6a7bc5097e8584c42776a6573))
* **web:** going back to a person's faces returns to the first page ([10af7d4](https://github.com/s3ntin3l8/branchdam/commit/10af7d4ddc28b84d0e96d519df539fecb328c6fe))

## [0.47.0](https://github.com/s3ntin3l8/branchdam/compare/v0.46.0...v0.47.0) (2026-12-27)


### Features

* **agent:** list import progress reporting as a handshake capability ([1d37986](https://github.com/s3ntin3l8/branchdam/commit/1d3798609540aac93448dc2d73f5fdaa8668f6d3))
* **agent:** match Resolve clips by fast hash ([724f02a](https://github.com/s3ntin3l8/branchdam/commit/724f02af2922e35dd13b2ab81ed4b9ee96ad810c))
* **agent:** match Resolve clips by path or file name ([2a0f793](https://github.com/s3ntin3l8/branchdam/commit/2a0f79388e80f1bddbb5b8a3e8aaeb6a00ce39d6)), refs [#1799](https://github.com/s3ntin3l8/branchdam/issues/1799)
* **api:** serve a trimmed range of a video as a playable clip ([2a62b70](https://github.com/s3ntin3l8/branchdam/commit/2a62b7020409fb1d8a439216ca8158186f64631b))
* **mcp:** report where a face is in the frame at each sampled time ([e43d013](https://github.com/s3ntin3l8/branchdam/commit/e43d01365af955b28744d12797c12cf7e4ea2c7b))
* **upload:** file a finished film under the date its manifest names ([0142f2d](https://github.com/s3ntin3l8/branchdam/commit/0142f2dc342affaaa40f9a7d0df5a1f73beb3eee)), refs [#1800](https://github.com/s3ntin3l8/branchdam/issues/1800)


### Bug Fixes

* **ci:** check the map's own pixels before shooting the vector map scenes ([#1802](https://github.com/s3ntin3l8/branchdam/issues/1802)) ([23b5e5e](https://github.com/s3ntin3l8/branchdam/commit/23b5e5ec72186dbf20cd265b346b48e609c2d999))
* **geotag:** replace location suggestions whose capture time has changed ([#1808](https://github.com/s3ntin3l8/branchdam/issues/1808)) ([d88b728](https://github.com/s3ntin3l8/branchdam/commit/d88b72853e509f6d28e522a0290bba6f4f7c4e98))

## [0.46.0](https://github.com/s3ntin3l8/branchdam/compare/v0.45.0...v0.46.0) (2026-12-26)


### Features

* **agent:** device deletes can hide a file and put it up for review ([f4f481a](https://github.com/s3ntin3l8/branchdam/commit/f4f481a8ccbef71c31d4ae260269b27173088929))
* **api:** move a render that is already in exports to the archive ([477f2cb](https://github.com/s3ntin3l8/branchdam/commit/477f2cba550799634a5e81d1af8c3211986e9f74))
* **api:** review-page trash moves archive files into .trash ([af5b170](https://github.com/s3ntin3l8/branchdam/commit/af5b170d329d1cfe20098451da218510341c14e8))
* **api:** settings for what a reject and a used clip do ([9d99129](https://github.com/s3ntin3l8/branchdam/commit/9d99129e220f1f750d1fd1bf6f9ee86b8e183534))
* **api:** show photos that are edited but not exported yet ([7d4c0ed](https://github.com/s3ntin3l8/branchdam/commit/7d4c0ed54d5849ac90b4bd3e27b00e265e24f91b))
* **uiux:** add an Export outdated entry to the asset filters ([7e169b9](https://github.com/s3ntin3l8/branchdam/commit/7e169b9029228d39d5d84f27dab930505fbb43d8))
* **web:** inbox page for files that need a decision ([0fadbff](https://github.com/s3ntin3l8/branchdam/commit/0fadbff8f08371288308b8a37a3c1784198107e0))
* **web:** link each publishing preview count to its exact files ([c033284](https://github.com/s3ntin3l8/branchdam/commit/c033284037bcb2ffa0e843d55258f6819196c7ab))
* **web:** review page for rejected, used and deleted files ([a826993](https://github.com/s3ntin3l8/branchdam/commit/a8269935e66a79b0fb9b012430167e33b9158ab3))


### Bug Fixes

* **ci:** keep host disk figures out of the storage-health-details shot ([418655b](https://github.com/s3ntin3l8/branchdam/commit/418655b909dc8c3ec33addfe2187acdffe4820cb)), refs [#1789](https://github.com/s3ntin3l8/branchdam/issues/1789)
* **ci:** wait for the map to draw in the asset-flight-path-terrain scene ([013e6b6](https://github.com/s3ntin3l8/branchdam/commit/013e6b65f074ee1debdc0a893e912e0c06cea331))
* **graph:** a published copy makes a film's clip reference ambiguous ([5eb0fe7](https://github.com/s3ntin3l8/branchdam/commit/5eb0fe7743d8a10404bb785794a48881a4a8bdad))
* **upload:** list candidates when an inbox match reaches the candidate cap ([bbe7612](https://github.com/s3ntin3l8/branchdam/commit/bbe7612355a6bc7dc2050edec75927e540896af8))


### Performance Improvements

* **api:** gzip JSON responses and the web app's files ([3401e96](https://github.com/s3ntin3l8/branchdam/commit/3401e962366b754a62bb2144818afae734a67007))
* **sync:** compute people and tag lineage on the reader and throttle refreshes ([05b3d4f](https://github.com/s3ntin3l8/branchdam/commit/05b3d4fad0531f1def477cba3a79252c99bccb16))

## [0.45.0](https://github.com/s3ntin3l8/branchdam/compare/v0.44.0...v0.45.0) (2026-12-25)


### Features

* **api:** admin metrics endpoint with per-worker backlog and failure gauges ([e45b5ed](https://github.com/s3ntin3l8/branchdam/commit/e45b5ed1f74c99530cf8ebabe2f52a444a350496))
* **api:** find edits and XMP changes saved straight into the archive ([3baa061](https://github.com/s3ntin3l8/branchdam/commit/3baa0613ffe7b3256990b480f4461945b4bcff48))
* **api:** review list for rejected and used clips, with guards ([5e50be0](https://github.com/s3ntin3l8/branchdam/commit/5e50be0b1c065f584a03f5b6449b021baaa147f5))
* **graph:** file finished films as finals, linked to their clips ([5429b4b](https://github.com/s3ntin3l8/branchdam/commit/5429b4bc75acfdd63ed0322911320dd76805e9d4))
* **mcp:** let get_asset return only the parts asked for ([1ee4d43](https://github.com/s3ntin3l8/branchdam/commit/1ee4d432adecfcfb15ddd89f49f89310f1c8b569))
* **mcp:** return one clean video frame at a chosen time ([6c6f4e7](https://github.com/s3ntin3l8/branchdam/commit/6c6f4e74a911810f6142ecb5561e5a3dab47301e))
* **sync:** publish RAW-only photos from their embedded preview ([9bb5b24](https://github.com/s3ntin3l8/branchdam/commit/9bb5b24d65c3152f7c6cb0f87e8ad05cc86ed3d9))
* **sync:** turn publishing on and replace the automatic export ([708d5f8](https://github.com/s3ntin3l8/branchdam/commit/708d5f8dc9113820a0489dc3fac4d2f334e3704b))
* **upload:** file edits next to their original as _edit_N ([52ad47b](https://github.com/s3ntin3l8/branchdam/commit/52ad47b31b555ff2f1d048e8b7e249a4e4072fe9))
* **web:** confirm item changes on publishing collections ([608b687](https://github.com/s3ntin3l8/branchdam/commit/608b687fb76fa66d6f762d27d9573ccd0719c6e1))
* **web:** page to turn publishing on, with a preview ([44ad361](https://github.com/s3ntin3l8/branchdam/commit/44ad361ea08ed847ef2801f195a4535eb646352f))


### Bug Fixes

* **api:** back off and time-limit geotag's embedded telemetry reads ([6d25505](https://github.com/s3ntin3l8/branchdam/commit/6d255053ee66bb3abf33181a94a13f2513bd29f9))
* **api:** record a per-file engine timeout or 5xx as FAILED in the media workers ([b45c9f9](https://github.com/s3ntin3l8/branchdam/commit/b45c9f9310362972c17435720c4a0b8134413233))
* **auth:** serve the SPA shell and /healthz to anonymous requests in local and both mode ([312e5bf](https://github.com/s3ntin3l8/branchdam/commit/312e5bf2d776d0f9444e8f8176460b6734cc99d0))
* **auth:** serve the SPA shell to sessions waiting for the MFA challenge ([3acbb90](https://github.com/s3ntin3l8/branchdam/commit/3acbb90e097bd2fb371a08b4df8d6cf00cf92c83))
* **graph:** link a heuristic child indexed before its parent ([234e20a](https://github.com/s3ntin3l8/branchdam/commit/234e20a3efa36fc790db84c3588ab64ffc556d5a))
* **upload:** restore hasManifest so main compiles again ([#1771](https://github.com/s3ntin3l8/branchdam/issues/1771)) ([903621c](https://github.com/s3ntin3l8/branchdam/commit/903621c33a1220c26ae7f6cbd33a038d5cca4faf))

## [0.44.0](https://github.com/s3ntin3l8/branchdam/compare/v0.43.0...v0.44.0) (2026-12-25)


### Features

* **agent:** accept inbox files uploaded by devices ([12d6516](https://github.com/s3ntin3l8/branchdam/commit/12d6516a7b2d7ef1562ea23cd545e1c3a06fc1de))
* **agent:** add apiVersion, capabilities and minClientVersion to the handshake ([dbff3de](https://github.com/s3ntin3l8/branchdam/commit/dbff3de2781207987eb2543995d8d5f65cb26967))
* **agent:** report a device's permanently failed event count in the handshake ([4a5aa4b](https://github.com/s3ntin3l8/branchdam/commit/4a5aa4be00ca08dae91eea673a581db9f6173bec))
* **api:** add a /readyz readiness check for the writer, reader and storage ([381f2fb](https://github.com/s3ntin3l8/branchdam/commit/381f2fba3dbe43a625bd64feec0e03679d790c32))
* **api:** add a logFormat text|json setting and an HTTP access log ([3ba4271](https://github.com/s3ntin3l8/branchdam/commit/3ba427198b6e4d0888f57ed1a92947b31a301597))
* **api:** list and requeue permanently failed agent events on Processing ([cdc33b0](https://github.com/s3ntin3l8/branchdam/commit/cdc33b0cfec99e32f00a4ad6e98275fca30125f8))
* **api:** publish decision, manual publish, unpublish and pin ([70f8787](https://github.com/s3ntin3l8/branchdam/commit/70f8787ccd27540d69e120a7a74dac281da6c8ce))
* **api:** publish rules on collections, with a dry run ([413bae7](https://github.com/s3ntin3l8/branchdam/commit/413bae75c43a36ee8fe5f32575a6107e26175324))
* **api:** show failed preview clips on the Processing page with a retry ([7ed3e21](https://github.com/s3ntin3l8/branchdam/commit/7ed3e211bc4d4e6d042dbf6ebcedd7b3c0f23608))
* **auth:** disable and enable users in auth.mode forward ([60ef4b7](https://github.com/s3ntin3l8/branchdam/commit/60ef4b7c13ebaa586b5bb05a2671cc6b27c0fe58))
* **db:** snapshot the database before migrations and add an online backup ([bf3e7b3](https://github.com/s3ntin3l8/branchdam/commit/bf3e7b32c0a98aaf47e35d570e695d818cd5448c))
* **mcp:** filter search_assets and group_assets by origin and device ([9fa9414](https://github.com/s3ntin3l8/branchdam/commit/9fa9414e3c35c24b80944787e99f44522be9d0d7)), refs [#1605](https://github.com/s3ntin3l8/branchdam/issues/1605)
* **sync:** publish reconciler with stable export paths ([077204b](https://github.com/s3ntin3l8/branchdam/commit/077204baa6cd38f6bf92956a8048d5193d7fa3fb))
* **sync:** re-evaluate publishing as soon as a signal changes ([3a86d16](https://github.com/s3ntin3l8/branchdam/commit/3a86d16c9685ac13b2443f0164bb8abc9d5bcf57))
* **sync:** record Immich people-import results and add a Sync people now button ([39253b8](https://github.com/s3ntin3l8/branchdam/commit/39253b8f71bcc310861f958a73a9c9a841853ba3)), refs [#1525](https://github.com/s3ntin3l8/branchdam/issues/1525)
* **web:** publish controls, badges and the collection switch ([e7f4efc](https://github.com/s3ntin3l8/branchdam/commit/e7f4efc60267c20b621242244b782ef25cb28c95))


### Bug Fixes

* **agent:** answer 409 EVENT_UUID_CONFLICT when an eventUuid belongs to another device ([af4e167](https://github.com/s3ntin3l8/branchdam/commit/af4e167f2a0557b5f82a9f3304068bc5874cd54c))
* **agent:** canonicalise stored paths written before device paths were validated ([fd50805](https://github.com/s3ntin3l8/branchdam/commit/fd508056e7157f47ebec31b518c4b22416f40a09))
* **agent:** re-verify moved nodes outside Tier 3 or document that verification is Tier-3-only ([f6b9ba2](https://github.com/s3ntin3l8/branchdam/commit/f6b9ba288d79007e1097d6816d8682562cde5b34))
* **agent:** resolve event target paths before taking the writer connection ([#1664](https://github.com/s3ntin3l8/branchdam/issues/1664)) ([223fe59](https://github.com/s3ntin3l8/branchdam/commit/223fe59f6d4b70d0513546a442f659bdd66902b2)), refs [#1494](https://github.com/s3ntin3l8/branchdam/issues/1494)
* **agent:** skip trashed or missing Resolve sources instead of rejecting the snapshot ([15c57bc](https://github.com/s3ntin3l8/branchdam/commit/15c57bc2b3c7e530b518898cfa917ac6f5258a71)), refs [#1583](https://github.com/s3ntin3l8/branchdam/issues/1583)
* **api:** back off and surface reprobe files that keep failing instead of retrying them every pass ([a0332d8](https://github.com/s3ntin3l8/branchdam/commit/a0332d8e49ac2b0b1605945e13a5aa37d594f24f)), refs [#1516](https://github.com/s3ntin3l8/branchdam/issues/1516)
* **api:** broadcast SSE after asset trash, restore, inherit-metadata and sync retry ([5377ef6](https://github.com/s3ntin3l8/branchdam/commit/5377ef6e7fb7ed9c395fbff5b4caf3e40c6ed444)), refs [#1486](https://github.com/s3ntin3l8/branchdam/issues/1486)
* **api:** cap saved filters per user and refuse duplicate names ([5099489](https://github.com/s3ntin3l8/branchdam/commit/509948948880432956104aafcfcd846574a9f63a)), refs [#1492](https://github.com/s3ntin3l8/branchdam/issues/1492)
* **api:** drop trashed and purged assets from the smart-search index and the tag-rule preview count ([5a76c67](https://github.com/s3ntin3l8/branchdam/commit/5a76c67ac1f6f70d01d8049c2e7019da7614ffe8))
* **api:** give the media workers' ffprobe and ffmpeg calls a deadline ([fc5bac0](https://github.com/s3ntin3l8/branchdam/commit/fc5bac089ecfb342de9eef8ee05a39ee11f97063)), refs [#1515](https://github.com/s3ntin3l8/branchdam/issues/1515)
* **api:** reject unknown lifecycleState and graphStatus asset filter values ([021b07e](https://github.com/s3ntin3l8/branchdam/commit/021b07ed2ec17df77bbeba37fcbd2d048a9f7cb8))
* **api:** remove leftover transcribe-*.wav scratch files at startup ([6963463](https://github.com/s3ntin3l8/branchdam/commit/69634631d7fbd2405783ab81222fb35db60bd372)), refs [#1521](https://github.com/s3ntin3l8/branchdam/issues/1521)
* **api:** renumber the duplicate 00129 migration that stops the server from starting ([#1728](https://github.com/s3ntin3l8/branchdam/issues/1728)) ([3283529](https://github.com/s3ntin3l8/branchdam/commit/32835299b71c5361db0f0b772645752f11e9c1d6))
* **api:** send the audit queue phash as a hex string so JavaScript does not round it ([28bb0a9](https://github.com/s3ntin3l8/branchdam/commit/28bb0a939692968f1a3aa3c04e3944104b533e37))
* **api:** stop logging in-flight thumbnails as failed at shutdown ([#1657](https://github.com/s3ntin3l8/branchdam/issues/1657)) ([d49cfd4](https://github.com/s3ntin3l8/branchdam/commit/d49cfd4fec04fffcd427259816eebb9467f2d40c)), refs [#1523](https://github.com/s3ntin3l8/branchdam/issues/1523)
* **api:** stop returning raw Go error text in 5xx response bodies ([6e14e9d](https://github.com/s3ntin3l8/branchdam/commit/6e14e9dc36b9675b49837d80a461c8c30f320f87))
* **api:** use the HEIF container rotation for display dimensions and the orientation filter ([#1617](https://github.com/s3ntin3l8/branchdam/issues/1617)) ([f005011](https://github.com/s3ntin3l8/branchdam/commit/f0050112c116b8f2b5d7b9cd9e1e490cba17a3dd))
* **auth:** attribute a forward-auth user whose username is held by a forward-jit row ([c0edc85](https://github.com/s3ntin3l8/branchdam/commit/c0edc85468c5e3a8286e2c8c77692ed187253dde))
* **auth:** expire forward-auth admin status for personal access tokens ([1ab64b6](https://github.com/s3ntin3l8/branchdam/commit/1ab64b630979ff2e0721c4ba79b54bed95fa8e81)), refs [#1565](https://github.com/s3ntin3l8/branchdam/issues/1565)
* **auth:** give a forward-auth user a row of their own beside a same-named local account ([#1623](https://github.com/s3ntin3l8/branchdam/issues/1623)) ([cfd4f68](https://github.com/s3ntin3l8/branchdam/commit/cfd4f6844585391898871537724d0c605631e055))
* **auth:** refuse paired device keys while their owner is disabled ([f1234e1](https://github.com/s3ntin3l8/branchdam/commit/f1234e1e4ae92d213ee4fe5a53409116772081a8))
* **auth:** resolve an MCP OAuth token for a user whose only row is a forward-jit row ([3c94b01](https://github.com/s3ntin3l8/branchdam/commit/3c94b01b155d510479c04a89c6658e05b84cf7c3))
* **auth:** stop returning raw error text from POST /api/v1/setup/admin ([4eee903](https://github.com/s3ntin3l8/branchdam/commit/4eee90359a10ea059c538ef7f4e8b41d1520eabe))
* **db:** make two pull requests that each add a migration conflict in git ([#1749](https://github.com/s3ntin3l8/branchdam/issues/1749)) ([1e196c9](https://github.com/s3ntin3l8/branchdam/commit/1e196c9f0d9c7e27cdc77da09a3e12955c38b577))
* **geotag:** stop re-reading DJI telemetry whose output exceeds the size cap ([#1609](https://github.com/s3ntin3l8/branchdam/issues/1609)) ([647a24e](https://github.com/s3ntin3l8/branchdam/commit/647a24ec2f423a2fea4541ab3384f31c68a10777))
* **graph:** skip the camera pair swap when it would close a cycle ([#1637](https://github.com/s3ntin3l8/branchdam/issues/1637)) ([58ec325](https://github.com/s3ntin3l8/branchdam/commit/58ec325a146d0dc6886e272840dd1529005bcc7c)), refs [#1502](https://github.com/s3ntin3l8/branchdam/issues/1502)
* **metadata:** inherited xmpMM:DerivedFrom is silently not written ([c866a4c](https://github.com/s3ntin3l8/branchdam/commit/c866a4c9822ddea6c95cd9c63777eca8938cb085))
* **pipeline:** do not report a watcher move onto a node trashed since lookup ([552b3cc](https://github.com/s3ntin3l8/branchdam/commit/552b3cc9a746212b820d8fde9cc1ff654aa4a8fc))
* **pipeline:** don't mark a moved prune candidate MISSING ([f7a9468](https://github.com/s3ntin3l8/branchdam/commit/f7a9468f19d83c0a2532a90f392e2ed376fed516))
* **pipeline:** index a new file at a path with an archived row as ACTIVE ([098730d](https://github.com/s3ntin3l8/branchdam/commit/098730d74f202bf643867cd655826d835976beb0))
* **pipeline:** keep a commit around an in-place metadata write from versioning the node ([#1622](https://github.com/s3ntin3l8/branchdam/issues/1622)) ([c3d2c54](https://github.com/s3ntin3l8/branchdam/commit/c3d2c545f80b7615acca30a14e606551bca7b771))
* **pipeline:** keep a node from versioning when the refresh after an in-place write fails ([39c6a2e](https://github.com/s3ntin3l8/branchdam/commit/39c6a2e3298a5f1a6e32bbf9ee888bb02d47bde5))
* **pipeline:** keep a re-saved file in its publish group ([e2ca3b8](https://github.com/s3ntin3l8/branchdam/commit/e2ca3b8f226db821271d9045d1f649df892a9595))
* **pipeline:** keep nodes under an unreadable subdirectory out of the MISSING sweep ([df74e5c](https://github.com/s3ntin3l8/branchdam/commit/df74e5c960c352285890a6511bb10e05cf9047b7)), refs [#1512](https://github.com/s3ntin3l8/branchdam/issues/1512)
* **pipeline:** never overwrite a file at the original path on trash restore ([a32dbd5](https://github.com/s3ntin3l8/branchdam/commit/a32dbd5d1cff28e932547606afd517c3f68be4b2))
* **pipeline:** report directories the watcher could not watch (inotify limit) in storage health ([4d37dd9](https://github.com/s3ntin3l8/branchdam/commit/4d37dd9e92f9961358da85f7b251b2a8aef1f55d))
* **pipeline:** stop discarding errors on post-write refresh, inherit and refile recovery paths ([7aab5a3](https://github.com/s3ntin3l8/branchdam/commit/7aab5a32326ebbf7347d2e2e61f0dc605c73f3c1))
* **pipeline:** withdraw server-verified hash provenance on a fast-hash-only match ([0c2d8ff](https://github.com/s3ntin3l8/branchdam/commit/0c2d8ff1fbfa6a16c60608cd7b75b0b50910f25e))
* **prune:** downgrade unproven legacy moves of archived, trashed and missing masters ([6753a7e](https://github.com/s3ntin3l8/branchdam/commit/6753a7e2f5deab93ffd3d41d7bc4e7ba37c69ff7))
* **web:** add the missing live-refresh query keys and a max wait to the SSE debounce ([39a7553](https://github.com/s3ntin3l8/branchdam/commit/39a7553eaf4b3a3794c98af9c18ea6aab4febf0f)), refs [#1508](https://github.com/s3ntin3l8/branchdam/issues/1508)
* **web:** format collection date ranges in the browser locale ([#1639](https://github.com/s3ntin3l8/branchdam/issues/1639)) ([e91648f](https://github.com/s3ntin3l8/branchdam/commit/e91648f7e0a9ed0820d48cfc172fb43d757d8a5b))
* **web:** keep audit log and users page filters and page in the URL ([598467f](https://github.com/s3ntin3l8/branchdam/commit/598467fc6b3809d09878a85d36c49bdeb7c58b07))
* **web:** keep uploads running when switching Ingest tabs ([d45cb4a](https://github.com/s3ntin3l8/branchdam/commit/d45cb4a4d5b78505f4510ddb87c157bc11a7cf6d))
* **web:** move focus into the phone navigation drawer and trap it there ([f3131fe](https://github.com/s3ntin3l8/branchdam/commit/f3131fe66c41688c1d0d1c8716dacf8fbf35543d))
* **web:** move the asset table back to its last page when the current page empties ([39778f4](https://github.com/s3ntin3l8/branchdam/commit/39778f42618251f2b15c6129e3c4fbe0998b69c9)), refs [#1505](https://github.com/s3ntin3l8/branchdam/issues/1505)
* **web:** reset the page error boundary when the route changes ([#1633](https://github.com/s3ntin3l8/branchdam/issues/1633)) ([d98d934](https://github.com/s3ntin3l8/branchdam/commit/d98d9347c4d748d86be17b5c1093c7146683277a))
* **web:** show a forward-JIT account's effective admin status on the Users page ([339018b](https://github.com/s3ntin3l8/branchdam/commit/339018bfb1ae7e821779dde42668b25956a41162)), refs [#1568](https://github.com/s3ntin3l8/branchdam/issues/1568)
* **web:** show API error messages without the "ApiError:" prefix ([e30d86d](https://github.com/s3ntin3l8/branchdam/commit/e30d86d534fe779b903300f234cb4769a3fb3e8d)), refs [#1504](https://github.com/s3ntin3l8/branchdam/issues/1504)
* **web:** warn before leaving the Ingest page while uploads are running ([#1627](https://github.com/s3ntin3l8/branchdam/issues/1627)) ([6862e57](https://github.com/s3ntin3l8/branchdam/commit/6862e5715be15e25a71755f7f05024e7ae64f3ae))


### Performance Improvements

* **api:** cache upstream probes in the status routes ([#1635](https://github.com/s3ntin3l8/branchdam/issues/1635)) ([7889073](https://github.com/s3ntin3l8/branchdam/commit/7889073bc0fe3f7b9b08271c95fb19f5bbc7919c))
* **api:** decode face and smart-search frames one at a time at the model's size ([d9da620](https://github.com/s3ntin3l8/branchdam/commit/d9da620471604d5dfa46a81560ae33b9312a9078))
* **api:** let browsers keep versioned thumbnails instead of revalidating each one ([3288b88](https://github.com/s3ntin3l8/branchdam/commit/3288b88e9a2235eaf055afcb80bb3c3dbf9a041a))
* **api:** page the smart-search index load ([#1659](https://github.com/s3ntin3l8/branchdam/issues/1659)) ([d5d7825](https://github.com/s3ntin3l8/branchdam/commit/d5d7825a7b4c35b87490cabf48d9f3d0c0193893))
* **api:** speed up people groups and capture offset lookups ([#1653](https://github.com/s3ntin3l8/branchdam/issues/1653)) ([71c16a6](https://github.com/s3ntin3l8/branchdam/commit/71c16a6d5482bb7e76f41c2ef33aeca98224b372))
* **api:** stop filtering the whole library three times per asset list request ([3f81efb](https://github.com/s3ntin3l8/branchdam/commit/3f81efb5e20159deb44a9fbe030c9f08a158ac7c))
* **sync:** stop the geotag worker re-checking default-zone photos when nothing changed ([01e1e75](https://github.com/s3ntin3l8/branchdam/commit/01e1e75f83da311a3c17f76fb9a07516a954f1e9))

## [0.43.0](https://github.com/s3ntin3l8/branchdam/compare/v0.42.0...v0.43.0) (2026-12-24)


### Features

* **agent:** add a stable serverId to the handshake ([a0b02ed](https://github.com/s3ntin3l8/branchdam/commit/a0b02ed79c7b33a93ba1655956757f2b3249d48e))
* **api:** record where a file came from; filter by origin and device ([2b4a895](https://github.com/s3ntin3l8/branchdam/commit/2b4a8954eade8ddfa36b4bb3f4e01034710eef4d))
* **db:** pick/reject as an asset field, read from lc:flag and Rating -1 ([f8f23b9](https://github.com/s3ntin3l8/branchdam/commit/f8f23b986eaddb9405ab235321fad15ceac218d2))
* **upload:** inbox location that takes in finished exports ([cc26f88](https://github.com/s3ntin3l8/branchdam/commit/cc26f881f833e151e2584c27368ea678d2107fe2))


### Bug Fixes

* **agent:** canonicalise and validate device-supplied paths ([#1559](https://github.com/s3ntin3l8/branchdam/issues/1559)) ([7082372](https://github.com/s3ntin3l8/branchdam/commit/7082372e8b5c6753ae7591404a8aaa57a7b2b751))
* **auth:** apply the disabled flag to every auth source ([#1561](https://github.com/s3ntin3l8/branchdam/issues/1561)) ([affb6c9](https://github.com/s3ntin3l8/branchdam/commit/affb6c9cd82ca609e4a5525a612a7e7d7291f575))
* **mcp:** require an admin user for mcp:review ([#1564](https://github.com/s3ntin3l8/branchdam/issues/1564)) ([6be7587](https://github.com/s3ntin3l8/branchdam/commit/6be7587bf2df4b5ac35f72db5d931bc60fd6f409))
* **probe:** apply the HEIF container rotation when a HEIC has no EXIF orientation ([c21ed63](https://github.com/s3ntin3l8/branchdam/commit/c21ed637b665a37a25fdd3aa6e967ed83c5d0329))
* **probe:** bound preview decodes and exiftool output ([#1560](https://github.com/s3ntin3l8/branchdam/issues/1560)) ([1321da0](https://github.com/s3ntin3l8/branchdam/commit/1321da0da0e2bb795d9b0cfe185e6b1f12b972ea))
* **prune:** re-verify a master's hash after its file changes path ([#1562](https://github.com/s3ntin3l8/branchdam/issues/1562)) ([ca1876e](https://github.com/s3ntin3l8/branchdam/commit/ca1876e52d474b15c63b113af96e29b4b8d54be6))
* **thumbs:** stop serving cached thumbnails and preview clips for reserved paths ([b655722](https://github.com/s3ntin3l8/branchdam/commit/b655722bb092f3727b4be9130e1096a7500cf680))
* **web:** keep the + Filter menu inside the viewport ([0e4ae83](https://github.com/s3ntin3l8/branchdam/commit/0e4ae83c7cc0b8f73934431130703461db2bc67e)), refs [#1576](https://github.com/s3ntin3l8/branchdam/issues/1576)


### Performance Improvements

* **faces:** make confirming a face fast for people with many faces ([#1602](https://github.com/s3ntin3l8/branchdam/issues/1602)) ([662ba64](https://github.com/s3ntin3l8/branchdam/commit/662ba64d0b956c2ad8718676d3123c8cead2c2a8))

## [0.42.0](https://github.com/s3ntin3l8/branchdam/compare/v0.41.0...v0.42.0) (2026-12-22)


### Features

* **api,web:** filter assets by pick/reject flag and add the Curation Pick/reject flag item ([1106035](https://github.com/s3ntin3l8/branchdam/commit/11060350049dce5c87ee15e3a5783b213bd44118))
* **api,web:** support repeated any-of pick filter values and FacetPicker editor ([2612c64](https://github.com/s3ntin3l8/branchdam/commit/2612c64a10d2332e6b83d8025724deda33c8085e))
* **api:** asset list filters accept several values (any of) ([5e88bbf](https://github.com/s3ntin3l8/branchdam/commit/5e88bbf78491af06a3d1fa2c0cefa48f95d70254))
* **api:** filter assets by orientation ([07981c3](https://github.com/s3ntin3l8/branchdam/commit/07981c3a6906cb8218b53a3713aeb54f2f549766))
* **api:** filter invented speech out of transcripts ([0f36c2e](https://github.com/s3ntin3l8/branchdam/commit/0f36c2e45d94dd837f1e477b4e7aa204fc797911))
* **api:** filter-aware facet counts on /api/v1/assets/facets ([752495f](https://github.com/s3ntin3l8/branchdam/commit/752495f9ed030b1014459faf708af9049a29707f))
* **api:** restrict transcription to allowed languages ([9ae7c01](https://github.com/s3ntin3l8/branchdam/commit/9ae7c0143a8546ae8891e5b2c54b158c59048a78))
* **api:** skip LLM summaries of transcripts with too little speech ([4c050f2](https://github.com/s3ntin3l8/branchdam/commit/4c050f2160601b660e41a9b64d1d966a50d3f06a))
* **graph:** CAMERA_PAIR relationship for in-camera RAW+JPEG pairs ([66cf15b](https://github.com/s3ntin3l8/branchdam/commit/66cf15b7008ee0f1398e3bc81c5e2669e38f71c4))
* **mcp:** compact result rows for search_assets ([ff7d1c6](https://github.com/s3ntin3l8/branchdam/commit/ff7d1c60cfbf76f67b4d1e367f2f524f9eb0c63f))
* **web:** fold a camera JPEG under its RAW as one tile with a RAW+JPEG badge ([e75de0d](https://github.com/s3ntin3l8/branchdam/commit/e75de0d659dfbbcf1913165816f328b68cd482da))
* **web:** grouped + Filter menu and editable chips replace More filters ([#1469](https://github.com/s3ntin3l8/branchdam/issues/1469)) ([6666c3a](https://github.com/s3ntin3l8/branchdam/commit/6666c3a0a0c34c30f3e79d79ce95950ad46a0e4d))
* **web:** one Date filter with a Captured/Added switch and presets ([#1467](https://github.com/s3ntin3l8/branchdam/issues/1467)) ([6e49603](https://github.com/s3ntin3l8/branchdam/commit/6e4960324c0e6b60762f5114a018b526ed54b09f))
* **web:** phone filters in a bottom sheet and collapsed view row ([#1475](https://github.com/s3ntin3l8/branchdam/issues/1475)) ([8b2e6ef](https://github.com/s3ntin3l8/branchdam/commit/8b2e6ef91b829702463bc363d6e2f4301c12d4af))
* **web:** saved filters on the Assets page ([13e6870](https://github.com/s3ntin3l8/branchdam/commit/13e68701cb1090f88768a43e471cdcea4a753255))
* **web:** split the Assets filter card into a filter row and a view row ([#1457](https://github.com/s3ntin3l8/branchdam/issues/1457)) ([0a26e0f](https://github.com/s3ntin3l8/branchdam/commit/0a26e0f973315d48f01c06e468ab435665c63410))
* **web:** type-to-search multi-select filter pickers with counts ([#1477](https://github.com/s3ntin3l8/branchdam/issues/1477)) ([33d1c20](https://github.com/s3ntin3l8/branchdam/commit/33d1c2094127f6ffd9e6945377c5cdbc6b568cc0))


### Bug Fixes

* **api:** files without GPS get no local capture offset on busy days ([1f739a4](https://github.com/s3ntin3l8/branchdam/commit/1f739a41aa69a8a8795081ee39cc2c84a6a5d151))
* **ci:** centre the asset-capture-edit card so its padding is stable ([#1482](https://github.com/s3ntin3l8/branchdam/issues/1482)) ([073e70d](https://github.com/s3ntin3l8/branchdam/commit/073e70d9b7fdee3e823b9590fedcab682cd032a9))
* **ci:** render desktop-only filter scenes on desktop viewports only ([#1478](https://github.com/s3ntin3l8/branchdam/issues/1478)) ([6a26604](https://github.com/s3ntin3l8/branchdam/commit/6a266047b386d863b33366a5b0cbf71e028ddc39))
* **graph:** prevent and retire XMP filename stem edges ([b4152b6](https://github.com/s3ntin3l8/branchdam/commit/b4152b6f3ad447e5c6dd4e9b9d13ff5e0743b3c9))
* **mcp:** slow tool calls end in Bad Gateway instead of a result ([16a2fc2](https://github.com/s3ntin3l8/branchdam/commit/16a2fc2b42ed8ee0827ad896447777462a3a5959))
* **upload:** replace old agent imports and dismiss stalled runs ([693c219](https://github.com/s3ntin3l8/branchdam/commit/693c219b5a4d93f91c1741d3d74e8ea3fe7dd990))

## [0.41.0](https://github.com/s3ntin3l8/branchdam/compare/v0.40.0...v0.41.0) (2026-12-21)


### Features

* **web:** filter box to find a setting across Settings pages ([452bc53](https://github.com/s3ntin3l8/branchdam/commit/452bc539f82543656a8f6494ff917ad9346f9113))
* **web:** group admin pages in the app sidebar ([ae6bb67](https://github.com/s3ntin3l8/branchdam/commit/ae6bb6774cb275eb4c6b49a92d84bd83b2ef90e2))
* **web:** Intelligence overview page in Settings ([c077ef2](https://github.com/s3ntin3l8/branchdam/commit/c077ef2354744fae1416531b71dc76fdca7cff8c))


### Bug Fixes

* **api:** leave location suggestions with a trashed or archived asset out of the audit queue ([02a5a4b](https://github.com/s3ntin3l8/branchdam/commit/02a5a4b1b54bca0edc25b7cc9e60a02a718ff40a))
* **api:** re-resolve a file's capture zone once its geotagged neighbours exist ([9e12337](https://github.com/s3ntin3l8/branchdam/commit/9e12337df221813876c169abc6e8797b507cd0e6))
* **web:** Log/Graded toggle on an expanded grid tile switches colour instead of collapsing the tile ([dd4740f](https://github.com/s3ntin3l8/branchdam/commit/dd4740fb329b494930ce59574c5fef194ad369d7))
* **web:** name workstations by pairing label and separate unreported pairings ([8338f2a](https://github.com/s3ntin3l8/branchdam/commit/8338f2add5f063dcfab9925a415ab51c82c02659))
* **web:** show pending location suggestions by default ([d11f443](https://github.com/s3ntin3l8/branchdam/commit/d11f4435f309a5acc979d8bc238c9c83136c6fdc))

## [0.40.0](https://github.com/s3ntin3l8/branchdam/compare/v0.39.0...v0.40.0) (2026-12-20)


### Features

* **agent:** accept catalog snapshots of ratings, picks, colour labels and edit state ([622d283](https://github.com/s3ntin3l8/branchdam/commit/622d28312f4a6fd62051c07bae593d1281e81908))
* **api:** sample face frames more densely and rescan videos when sampling changes ([abf8c12](https://github.com/s3ntin3l8/branchdam/commit/abf8c12b93fa170d0826486d3e5c408063e11603))
* **geotag:** estimate a suggested location between the clips shot before and after ([dd6fcd8](https://github.com/s3ntin3l8/branchdam/commit/dd6fcd85307a2b13309d94f4776dd9127004da91))
* **graph:** link a stitched panorama to all its source frames, not only the one it is named after ([264b76c](https://github.com/s3ntin3l8/branchdam/commit/264b76c28dec0bad3a22743b67bda744ea214a39))
* **graph:** link edited exports of phone photos to their original by capture time, model and look ([101c361](https://github.com/s3ntin3l8/branchdam/commit/101c361b2a9705b4cf34bc41f4163fcc8afbd88b))
* **graph:** recognise editor suffixes like _panorama, _upscale, -Pano and -HDR in filename stem matching ([f152f38](https://github.com/s3ntin3l8/branchdam/commit/f152f38b3cb3594c6ae251e215dfca1177ee0d9d))
* **mcp:** report every sampled time a person is seen in a clip ([cd5e6a3](https://github.com/s3ntin3l8/branchdam/commit/cd5e6a352227ef14b91f11f3902c275385378d14))
* **web:** Mapbox GL as a third map provider, with access token and style presets ([91f0dd3](https://github.com/s3ntin3l8/branchdam/commit/91f0dd326ff64b01890cbf4f1807ccae89843b8d))
* **web:** set an asset's capture date by hand, and move its file to the matching folder ([63adf2f](https://github.com/s3ntin3l8/branchdam/commit/63adf2f85372afa77b3d6bf4124231e3c24f22c0))
* **web:** show catalog edits on the asset and filter edited assets with no export ([f536ec4](https://github.com/s3ntin3l8/branchdam/commit/f536ec45a4c2ac563a51a9415c8ddb1d813b3a00))
* **web:** simplify the Map settings to provider cards, style presets and one 3D switch ([c1a0aa7](https://github.com/s3ntin3l8/branchdam/commit/c1a0aa7893f5d1d9d9e800fec6eab73024ee8649))
* **web:** split Settings into grouped sub-pages with their own routes ([0ba536a](https://github.com/s3ntin3l8/branchdam/commit/0ba536a6b625786fb2c26b639cf7dd4ded9754fd))
* **web:** taller map when picking an asset's location ([9e4705e](https://github.com/s3ntin3l8/branchdam/commit/9e4705e5e99949a6663fc0b2bf8b3a5c4a1e99f3))


### Bug Fixes

* **ci:** pin the demo phone photo's UTC offset so its location estimate renders ([#1398](https://github.com/s3ntin3l8/branchdam/issues/1398)) ([00ec56c](https://github.com/s3ntin3l8/branchdam/commit/00ec56c35ac9eb969d6dfce614b6931fa407c935))
* **web:** keep the flight-path readout open so "Play from here" can be clicked ([ee371dd](https://github.com/s3ntin3l8/branchdam/commit/ee371ddcbfa9c6a48aa7ee29e5501073891e1ad5))
* **web:** move the version badge into the grid tile's badge row and give companions a paperclip ([ad46ef8](https://github.com/s3ntin3l8/branchdam/commit/ad46ef8abe098165c544444da0d7ee9cb14293f2))
* **web:** show capture times in the audit queue in the local time of the place of capture ([0ea5614](https://github.com/s3ntin3l8/branchdam/commit/0ea5614ae8c202d7e3f733e4c6dd4259ed3ccee0))
* **web:** sort location suggestions by the closest clip and stop calling newest-first "Confidence" ([7754590](https://github.com/s3ntin3l8/branchdam/commit/7754590642f3a49147af9b5b9f497e8c14a0b15b))


### Performance Improvements

* **graph:** batch Software/CreatorTool lookups for editor-export candidates ([ef3cce6](https://github.com/s3ntin3l8/branchdam/commit/ef3cce6d2ab3e83fc61e0c157ffaa0a2a095ea53))

## [0.39.0](https://github.com/s3ntin3l8/branchdam/compare/v0.38.1...v0.39.0) (2026-12-19)


### Features

* **api:** make the JPEG of a RAW+JPEG pair the cover of its version stack ([#1289](https://github.com/s3ntin3l8/branchdam/issues/1289)) ([5a00ee2](https://github.com/s3ntin3l8/branchdam/commit/5a00ee2cd7bbbd7689c9a236d44245a5fe30a480))
* **api:** optional word-level transcript timestamps ([d625467](https://github.com/s3ntin3l8/branchdam/commit/d625467ac61a4bf142d84bae258dddada1520d04))
* **api:** per-device delete default and delete scope replace agent.trashOnDeviceDeletion ([827fa48](https://github.com/s3ntin3l8/branchdam/commit/827fa482910af29060a392769a81aef5332750d4))
* **api:** queue removals to devices when a server trash applies everywhere ([e33a2ea](https://github.com/s3ntin3l8/branchdam/commit/e33a2eabf8d96f3eaadd245a41999b1a216a6560))
* **api:** record each asset's local capture offset and group days by it ([dec42e3](https://github.com/s3ntin3l8/branchdam/commit/dec42e3fcfa1ac22210a0f7f16e3877799740c40))
* **api:** restore on the server when the device that trashed an asset restores it ([512b64b](https://github.com/s3ntin3l8/branchdam/commit/512b64b409e181cf27c4413160b45fcd35e44bc5))
* **api:** sample smart-search frames by interval and re-embed when sampling changes ([01d6877](https://github.com/s3ntin3l8/branchdam/commit/01d6877814492feb368717e48883ea2751187473))
* **api:** show paired phones on Storage health ([6edb4e2](https://github.com/s3ntin3l8/branchdam/commit/6edb4e2a7c7531279ff53b67aa142e6c0646d3e4))
* **api:** tell devices the server's free space and answer a full disk with 507 STORAGE_FULL ([9463929](https://github.com/s3ntin3l8/branchdam/commit/9463929813ac7408b92b27a4fc7fdbfbc5fc26ad))
* **mcp:** group assets by day, place, camera or person ([2fdefa1](https://github.com/s3ntin3l8/branchdam/commit/2fdefa15f29ac5f0e364990b3b1ec1d394f00fab))
* **mcp:** report when the searched person appears in each result ([52da4f5](https://github.com/s3ntin3l8/branchdam/commit/52da4f5b8f6de6ec4a01a9af45b3925b9dab130c))
* **mcp:** score every sampled frame of a clip for a smart query ([1c025b7](https://github.com/s3ntin3l8/branchdam/commit/1c025b7d2b278058527ba7d7fc149af260572268))
* **mcp:** show pending location suggestions as inferred places ([afaa238](https://github.com/s3ntin3l8/branchdam/commit/afaa238a1516296655ea570d2124c7b1726b4b19))
* **mcp:** view video frames at chosen times ([b7d191f](https://github.com/s3ntin3l8/branchdam/commit/b7d191f358153ce3a508531d3bc38d898a714601))
* **probe:** read and show the GPS altitude of photos and videos ([b7b88f0](https://github.com/s3ntin3l8/branchdam/commit/b7b88f0e292c1f9668db463f331eec3e1deaafd6))
* **upload:** answer a device upload of server-trashed content as deduplicated, not as a new node ([e0630e4](https://github.com/s3ntin3l8/branchdam/commit/e0630e4fbf88467a9e16ee8d942e9f2b21400e30))
* **web:** 3D terrain on the vector maps, with drone flight paths drawn at their real height ([2b17a8e](https://github.com/s3ntin3l8/branchdam/commit/2b17a8e9f8715969203949629ccac9325880c878))
* **web:** draw the flight path and location maps as vector maps when the vector renderer is on ([575340f](https://github.com/s3ntin3l8/branchdam/commit/575340fee839451f7b841d16fdac3c5eef0aa9ae))
* **web:** map tile presets, dark-theme tiles and subdomain tile URLs ([7f940ac](https://github.com/s3ntin3l8/branchdam/commit/7f940ac2e1e63896aaf288c27bf63d5b9f58e3d8))
* **web:** offer "also remove from my devices" in the trash dialog ([9102b48](https://github.com/s3ntin3l8/branchdam/commit/9102b48fd463e6c0fc771c7b02ab3b8c7669f3c2))
* **web:** opt-in vector Map page with 3D buildings (MapLibre, OpenFreeMap) ([82c8a0a](https://github.com/s3ntin3l8/branchdam/commit/82c8a0a3a710aa92dbd9bafd6e5e08b95736d1ba))
* **web:** page numbers in the review queue ([57a09e1](https://github.com/s3ntin3l8/branchdam/commit/57a09e108408e0bf658f623518aa3d1b82647166))
* **web:** play log footage graded with the camera's display LUT ([7c0c710](https://github.com/s3ntin3l8/branchdam/commit/7c0c71036d1d1017d71b4a212d3bc64152e7b16f))
* **web:** review an asset's location suggestion on its detail map ([b7e81ff](https://github.com/s3ntin3l8/branchdam/commit/b7e81ffd7c63983577c7ba678ee50eda08de3b16))
* **web:** show capture times in local time at the place of capture ([a7dce0f](https://github.com/s3ntin3l8/branchdam/commit/a7dce0f9f12daa15020731f9693c70d90f52d26e))
* **web:** show the asset's location on a map in asset details and set it by placing a pin ([9e99b5d](https://github.com/s3ntin3l8/branchdam/commit/9e99b5dbba4ed8991fe3e4c4366fcc32d003827a))
* **web:** sort the review queue by capture-time gap ([0d23a75](https://github.com/s3ntin3l8/branchdam/commit/0d23a757f1b68bfce5384f748098bf35f842e9ba))
* **web:** stack versions in the asset grid ([e20940a](https://github.com/s3ntin3l8/branchdam/commit/e20940ad85312ea7036b3aa19404420c412d4605))


### Bug Fixes

* **api:** infer the capture time zone from geotagged neighbours ([1fd9ecc](https://github.com/s3ntin3l8/branchdam/commit/1fd9ecca7b260bcf0dc54a5e55d3d35c8ff904da))
* **graph:** pair a Pixel .RAW-01 JPEG with its .RAW-02.ORIGINAL.dng by filename stem ([c0eba8c](https://github.com/s3ntin3l8/branchdam/commit/c0eba8cd3366334388ef75d2b6481a8441992880))
* **upload:** date a no-EXIF upload from the client time or its filename, and record the source ([c4c71b8](https://github.com/s3ntin3l8/branchdam/commit/c4c71b8e719f747e46dd53ca9c2ca1819d454f3d))
* **upload:** deduplicate against a file's ingest hash after the server rewrites it in place ([8c9def5](https://github.com/s3ntin3l8/branchdam/commit/8c9def583367290743f075000bb682c26fbbd849))
* **upload:** log how many nodes the ingest-hash backfill migration recovered ([7a6efe0](https://github.com/s3ntin3l8/branchdam/commit/7a6efe07d3889f5704d45a6dd884f144583980f0))
* **upload:** re-date uploads dated at their upload time and move uploads whose folder no longer matches their date ([91b6f49](https://github.com/s3ntin3l8/branchdam/commit/91b6f49ea43bf84a2ec565ad739d693c3af3d1db))
* **web:** show a regenerated thumbnail on audit, similar-assets and tag-rule views ([36a6611](https://github.com/s3ntin3l8/branchdam/commit/36a6611bc117159c4318fd9c0f3fd4f2750f3b79))
* **web:** show a regenerated thumbnail without a reload ([a6c00a2](https://github.com/s3ntin3l8/branchdam/commit/a6c00a2458925e882dd852fc342880b8edf547c3))
* **web:** show done, backlog and skipped figures for thumbnails, hash backfill and rehash on Processing ([63a032d](https://github.com/s3ntin3l8/branchdam/commit/63a032d894c9f7a273b4a4f1b6d7d565f89c3f9e))

## [0.38.1](https://github.com/s3ntin3l8/branchdam/compare/v0.38.0...v0.38.1) (2026-12-18)


### Bug Fixes

* **graph:** review a frame set's location once, not per frame ([3707576](https://github.com/s3ntin3l8/branchdam/commit/3707576a2659dbf7d4f82e299e84b5dfcde28ed3))

## [0.38.0](https://github.com/s3ntin3l8/branchdam/compare/v0.37.0...v0.38.0) (2026-12-18)


### Features

* **agent:** list collections and their capture-date ranges for a paired device ([77db5c7](https://github.com/s3ntin3l8/branchdam/commit/77db5c71cbf272d93f5e6a7d8aebb9a29bfff14c))
* **agent:** return an asset's details to a paired device ([a5c5f53](https://github.com/s3ntin3l8/branchdam/commit/a5c5f53f0817767ea1880c082bb945ce1fc6fd74))
* **agent:** serve an asset's thumbnail to a paired device ([#1204](https://github.com/s3ntin3l8/branchdam/issues/1204)) ([e88c906](https://github.com/s3ntin3l8/branchdam/commit/e88c906e54ab141d87cb6abb1f7edb47bffa29c0))
* **agent:** stream an asset's original to a paired device ([32d664a](https://github.com/s3ntin3l8/branchdam/commit/32d664ae25734f56d80d0e0691145d1c7ff21347))
* **api:** editable camera names with built-in defaults, so one camera has one name ([de7d01b](https://github.com/s3ntin3l8/branchdam/commit/de7d01b4ae7a1f0145507a8ebbcf972deba49685))
* **api:** re-read files after a probe change in the background, without a sweep ([350ef05](https://github.com/s3ntin3l8/branchdam/commit/350ef05699779968e773448f75ed9a225dbd2979))
* **api:** summarise several transcripts at once with a configurable LLM concurrency ([37f58ed](https://github.com/s3ntin3l8/branchdam/commit/37f58ed347f7374c8152f0feea6c697b1795f191))
* **api:** use a separate display LUT per camera, falling back to the profile's default ([a22eb46](https://github.com/s3ntin3l8/branchdam/commit/a22eb46b2c84464b527454ffa690408e0044cc8f))
* **web:** edit and merge camera names in Settings ([b2ba507](https://github.com/s3ntin3l8/branchdam/commit/b2ba50719c9604238705e964a9db6bbb9b4b92b8))
* **web:** fill the space beside an expanded grid tile by cropping its neighbours ([#1231](https://github.com/s3ntin3l8/branchdam/issues/1231)) ([7d55f11](https://github.com/s3ntin3l8/branchdam/commit/7d55f110c52641ebac96ee95e984d3e1f732846a))
* **web:** pick the LLM model from the endpoint's model list ([0bcf9ed](https://github.com/s3ntin3l8/branchdam/commit/0bcf9ed5fcfa4233fdca053aabb762f100971716))
* **web:** upload a display LUT per camera in Settings ([7a453f8](https://github.com/s3ntin3l8/branchdam/commit/7a453f87fc3fd29cbc43c78db88fffbb69880535))


### Bug Fixes

* **api:** cap the length of LLM summary answers so a runaway generation stops early ([2765dc4](https://github.com/s3ntin3l8/branchdam/commit/2765dc43b9958c57bbd44134acde152dd7d2ff46))
* **api:** ignore a 0,0 GPS position when choosing a capture time zone ([d9e39ca](https://github.com/s3ntin3l8/branchdam/commit/d9e39caf5f6edf21b3fd80fa9b3f4388759ecf2c))
* **api:** leave edges with a trashed or archived end out of the audit queue ([e4e6be2](https://github.com/s3ntin3l8/branchdam/commit/e4e6be242282b0a7bfd618c3814ceeabec570ba9))
* **api:** regenerate a video's thumbnail and preview clip when a re-read changes its colour profile ([90f2745](https://github.com/s3ntin3l8/branchdam/commit/90f274562a6f04ffc8433000a068c86de1169646))
* **graph:** link a DJI timelapse video to its frame set across model codes and camera time zones ([63efe6e](https://github.com/s3ntin3l8/branchdam/commit/63efe6eb1ade235db3080d7b3c87a776e3e9612a))
* **web:** open a preview where its tile was when switching from another open preview ([712cc3b](https://github.com/s3ntin3l8/branchdam/commit/712cc3bda5036cdbf4f0e7f720fcd3bab442f0a7))
* **web:** settings Save and Revert buttons match the height of the input beside them ([39985ac](https://github.com/s3ntin3l8/branchdam/commit/39985ac078495ab98a7fc7afa18554e5bdd16b67))

## [0.37.0](https://github.com/s3ntin3l8/branchdam/compare/v0.36.0...v0.37.0) (2026-12-17)


### Features

* **agent:** list live assets for a paired device (GET /api/v1/agent/assets) ([0538e8d](https://github.com/s3ntin3l8/branchdam/commit/0538e8d4ac164ca9e2eb824b15738cf76ea4541c))
* **api:** resolve bulk filters inside a collection ([f96b808](https://github.com/s3ntin3l8/branchdam/commit/f96b8084d79f515ae4df8911c3abd04ef9b5a3c1))
* **web:** "Back to list" returns the grid to the asset that was open ([1f8d0e0](https://github.com/s3ntin3l8/branchdam/commit/1f8d0e0d57f06d4d24efb9891f8ebef60e305a42))
* **web:** filter the Map page by a collection ([7053c0f](https://github.com/s3ntin3l8/branchdam/commit/7053c0f374842fb8f1f2375b67d7f6239c0f9297))
* **web:** set title, caption, creator and copyright on a selection ([78b9750](https://github.com/s3ntin3l8/branchdam/commit/78b97508bf1b23cc2de2c4a3872c3a6b19aa4f4a))
* **web:** split the asset grid into sections by person ([e6460d1](https://github.com/s3ntin3l8/branchdam/commit/e6460d11347a67cf50abdc3c242c63c1b0d9fa1a))


### Bug Fixes

* **api:** write inherited metadata to videos over 4 GB with ExifTool ([fcde1a6](https://github.com/s3ntin3l8/branchdam/commit/fcde1a6f20341ef0f0ab4aba12484e2ab2defd85))
* **ci:** settle the settings-places and assets-stack-expanded captures ([#1180](https://github.com/s3ntin3l8/branchdam/issues/1180)) ([225b968](https://github.com/s3ntin3l8/branchdam/commit/225b968a67768f93e3540ef9d5b4f8f6f4bffffb))
* **llm:** a busy or swapping model server does not use up a transcript's attempts ([#1183](https://github.com/s3ntin3l8/branchdam/issues/1183)) ([b7eca73](https://github.com/s3ntin3l8/branchdam/commit/b7eca73c5f6ebfc1cfe4320df54570416b29bbf9))
* **web:** export metadata of a large selection fails with a 422 ([8cee393](https://github.com/s3ntin3l8/branchdam/commit/8cee39397c77600407b75b63235260538da0df4b))
* **web:** preview a collection's filter changes the way saving applies them ([1ba8cf5](https://github.com/s3ntin3l8/branchdam/commit/1ba8cf537522507adc137cba32a5a5fc30019e85))
* **web:** sectioned grid returns short of the saved scroll position on Back ([41c384c](https://github.com/s3ntin3l8/branchdam/commit/41c384c0b31e85c4ff63531d0b4914120a31e79b))


### Performance Improvements

* **web:** read the asset list quality badge from the listed score ([d12256d](https://github.com/s3ntin3l8/branchdam/commit/d12256d9f4674092a61d310d07ac1eb438786619))

## [0.36.0](https://github.com/s3ntin3l8/branchdam/compare/v0.35.0...v0.36.0) (2026-12-14)


### Features

* **api:** apply a D-Log M LUT and HDR tone mapping to thumbnails and preview clips ([df420f4](https://github.com/s3ntin3l8/branchdam/commit/df420f4fd73bfd0e9142985d14f0d742069db5db))
* **api:** detect a video's colour profile (D-Log M, HLG) from DJI's metadata track ([a49ef26](https://github.com/s3ntin3l8/branchdam/commit/a49ef26a0ea6bcb7f6150260470f8d0d9b86198c))
* **api:** filter the asset list by when assets were added, with a latest-ingest shortcut ([fd282d1](https://github.com/s3ntin3l8/branchdam/commit/fd282d195171bc753a1951610e390612807d8b22))
* **api:** merge a DJI drone's .SRT and embedded telemetry into one flight track ([b70d316](https://github.com/s3ntin3l8/branchdam/commit/b70d316b7899ca17ea5b2b351bb1fd8c9af69dbf))
* **api:** read exposure (ISO, shutter, colour temperature) from DJI's per-frame metadata track ([59a9602](https://github.com/s3ntin3l8/branchdam/commit/59a96028217d67e8dd00b5243a9e981d565dcf5b))
* **api:** record the duration of audio files ([#1147](https://github.com/s3ntin3l8/branchdam/issues/1147)) ([2a215fc](https://github.com/s3ntin3l8/branchdam/commit/2a215fc074b0da3b861a0e8a5d9a34f082912953))
* **api:** report indexed file sizes and library stats per storage location ([5cd71c8](https://github.com/s3ntin3l8/branchdam/commit/5cd71c8fcb037469fd70348a814e807b3ac5a35c))
* **api:** show the asset list's results on the map ([cc042b2](https://github.com/s3ntin3l8/branchdam/commit/cc042b20f661d6bc722a15dd619e9f08d5d4c27b))
* **api:** stack an original's versions into one row in the asset list ([cb39d57](https://github.com/s3ntin3l8/branchdam/commit/cb39d57431ec58c6dedf3d2fdc1167cbfd4746d1))
* **upload:** drop the kind prefix from a set folder under a {media_type} folder ([4e3ee7f](https://github.com/s3ntin3l8/branchdam/commit/4e3ee7fa7032fb50d18deb50bdb66aa653e56b43))
* **upload:** skip camera preview and index files (.THM, .SCR, camera .db) on upload and scan ([cd38a86](https://github.com/s3ntin3l8/branchdam/commit/cd38a8614a12de3640963d89914df1e8ce18c309))
* **web:** add assets to a collection and remove them from it ([a19e1af](https://github.com/s3ntin3l8/branchdam/commit/a19e1af3cb8c649152173355b923d68654c3aa22))
* **web:** filter and badge videos shot in a log colour profile ([7e97d2a](https://github.com/s3ntin3l8/branchdam/commit/7e97d2ab23b2672bf9133f93712ac9c1dbb2a950))
* **web:** keep the asset filters in reach with a compact sticky toolbar ([1198477](https://github.com/s3ntin3l8/branchdam/commit/11984772dbfd9547cb64480d37e63f1f26c07d5d))
* **web:** navigate and range-select the sectioned asset grid with the keyboard ([ab445a5](https://github.com/s3ntin3l8/branchdam/commit/ab445a581c7124508e4d3d28203c40480064b295))
* **web:** open the asset peek with a click instead of hover ([4877ad1](https://github.com/s3ntin3l8/branchdam/commit/4877ad1b9ff945f33e9bcc17ab7e2ac3fc60de09))
* **web:** place an expanded tile two rows tall in the grid layouts ([1a308ed](https://github.com/s3ntin3l8/branchdam/commit/1a308ed854e53f9126afc22736475d0e6fdb380c))
* **web:** preview an asset by expanding its tile in place in the grid ([fd0b5f0](https://github.com/s3ntin3l8/branchdam/commit/fd0b5f0e3b9f640e27707f7b4ce6bc9789d03906))
* **web:** show branchDAM's share of each location's space and a library details dialog ([#1143](https://github.com/s3ntin3l8/branchdam/issues/1143)) ([7e6bb47](https://github.com/s3ntin3l8/branchdam/commit/7e6bb47f8fa58665dd08236cfd79a66e6fa66c95))
* **web:** show the drone's heading on the flight map and follow video playback ([43c4c4e](https://github.com/s3ntin3l8/branchdam/commit/43c4c4e3ecf8ce4a3be24de80d0cd89f2a592041))
* **web:** step through the list's results from an asset's page ([06f6a20](https://github.com/s3ntin3l8/branchdam/commit/06f6a205949f0fb984bcd3bbffa883e7f9f1ddaf))


### Bug Fixes

* **api:** keep a filed frame's set folder in the path preview ([31be49d](https://github.com/s3ntin3l8/branchdam/commit/31be49d805d0203b13cf26ccb7dae20cb5e8c7fc))
* **api:** keep a frame set's frames out of the lineage graph ([2fa9764](https://github.com/s3ntin3l8/branchdam/commit/2fa9764264a89cdb056820fdf509c47116992de4))
* **api:** leave a frame set's folded frames out of similar assets ([64deeec](https://github.com/s3ntin3l8/branchdam/commit/64deeec173c1148178e4b06085454d4bd73a0a09))
* **ci:** stamp the demo's SPA with a fixed build id ([#1109](https://github.com/s3ntin3l8/branchdam/issues/1109)) ([d079b6c](https://github.com/s3ntin3l8/branchdam/commit/d079b6ca82920bce826e02753bea3ffc59aa0722))
* **graph:** a heuristic edge to a frame set's rendered result still cascades on trash ([d6f20cd](https://github.com/s3ntin3l8/branchdam/commit/d6f20cd82a6d632f5ccd5592a38d5dfbb8878204))
* **graph:** match project-file references against a node's previous paths ([84709d0](https://github.com/s3ntin3l8/branchdam/commit/84709d0ae2465a1d7e3e24e7a5b9b0de0aa23435))
* **graph:** stop proposing name matches between frames of different timelapse or panorama sets ([024aafa](https://github.com/s3ntin3l8/branchdam/commit/024aafa2e34eb5db86ea943d5d95ba1ee6afbaad))
* **web:** keep asset list filters when coming back from another page ([2c6e3cc](https://github.com/s3ntin3l8/branchdam/commit/2c6e3cc447a055f9686b4f217ec58ef832565f6b))
* **web:** keep the asset list's scroll position when coming back from an asset ([eedf1ae](https://github.com/s3ntin3l8/branchdam/commit/eedf1ae98745d09a037c7c9d7de96581e8d2bdd5))
* **web:** let Jobs and Storage health use the full width and cap other pages at 1536 px ([a22efe7](https://github.com/s3ntin3l8/branchdam/commit/a22efe7ecc0eb862a931e5609e14cd1446af4cb6))
* **web:** show the row height control only in the grid view ([a40c83c](https://github.com/s3ntin3l8/branchdam/commit/a40c83c0bd4d3df571e58204b4b8ef2ba8eb79fd))
* **web:** trash and delete every matching asset, not just the current page ([48e2912](https://github.com/s3ntin3l8/branchdam/commit/48e291259f4fc70df957e0dd39e2296042af84cf))


### Performance Improvements

* **api:** measure and reduce the unstacked asset list's query overhead ([2ddb259](https://github.com/s3ntin3l8/branchdam/commit/2ddb259b6f25c6be2d3a20080b79fff1c5ba63bc))

## [0.35.0](https://github.com/s3ntin3l8/branchdam/compare/v0.34.2...v0.35.0) (2026-12-13)


### Features

* **api:** add display width, height and duration to the asset list ([76af57c](https://github.com/s3ntin3l8/branchdam/commit/76af57c1b5bbc3833ea84a02a97955fc51d61fec))
* **api:** add indexed time and capture-time source to the asset list ([38635b8](https://github.com/s3ntin3l8/branchdam/commit/38635b86e8b51895bc6464ab2a0fe6a9951dd9ac)), closes [#1053](https://github.com/s3ntin3l8/branchdam/issues/1053)
* **api:** add server defaults for the asset list view, sections and row height ([b1807eb](https://github.com/s3ntin3l8/branchdam/commit/b1807ebe9518fb2f89cd6565dbceb0a4dedfe313))
* **api:** add timelapse and panorama to the media type filter and the {media_type} token ([2d328f9](https://github.com/s3ntin3l8/branchdam/commit/2d328f9c2408cda3b02d166ee468f9badf0dc9a1))
* **api:** duration, rating, label, tags and place columns with inline editing ([cbc2b7b](https://github.com/s3ntin3l8/branchdam/commit/cbc2b7b7ba09bc77a037f507c8bba8ad1645d768))
* **api:** filter the asset list by media type and duration ([c17d790](https://github.com/s3ntin3l8/branchdam/commit/c17d790e453a7a1b1d6d49f5d3d040ea0d49d685))
* **api:** fold a DJI slow-mo .aac under its video as a companion ([da26193](https://github.com/s3ntin3l8/branchdam/commit/da2619399be14c5039109b577212e098a486fc6f))
* **api:** generate low-resolution preview clips for videos without a proxy ([b01b72b](https://github.com/s3ntin3l8/branchdam/commit/b01b72bdf81bd5084131c03197a04304f05b7acd))
* **api:** group the asset list into sections by date, place or camera ([8893d70](https://github.com/s3ntin3l8/branchdam/commit/8893d7042b78a27e99c2055be898d022f16de77d))
* **api:** hand-picked include and exclude lists on collections ([711bda9](https://github.com/s3ntin3l8/branchdam/commit/711bda9ee9bbe58281229131882f6ca09b0b26dc))
* **api:** regenerate thumbnails when the thumbnail size setting changes ([b7d28dd](https://github.com/s3ntin3l8/branchdam/commit/b7d28dd4cd53e854af3ada06160e03b7f79a1b87))
* **api:** skip timelapse and panorama frames in face, text and smart-search workers ([0dfb6c5](https://github.com/s3ntin3l8/branchdam/commit/0dfb6c580110acdcacb34615f54d8f5cfd2127d0))
* **graph:** group a timelapse or panorama's frames under its first frame ([a13c8fe](https://github.com/s3ntin3l8/branchdam/commit/a13c8fecec6c2c54e2bff3fc2a9d7a1322e71f23))
* **graph:** group frames that were ingested without their set folder ([8ca858d](https://github.com/s3ntin3l8/branchdam/commit/8ca858dfa32e28de2c7932b91cabdda0fbd0fbf7))
* **graph:** link a timelapse or panorama set to the camera's rendered result ([956b2fe](https://github.com/s3ntin3l8/branchdam/commit/956b2fe1625c39200eaecd1a642638eb8f5f4447))
* **upload:** add an audio value to the {media_type} naming token ([a9a096f](https://github.com/s3ntin3l8/branchdam/commit/a9a096f7030282ae24380f2010406a7bb99c16e4))
* **upload:** keep a timelapse or panorama's camera folder when naming an upload ([4a26b94](https://github.com/s3ntin3l8/branchdam/commit/4a26b949099653e856702e822e79e691ddd0b089))
* **web:** choose which columns the asset list shows ([7a6cf61](https://github.com/s3ntin3l8/branchdam/commit/7a6cf61b211fdf8a480074b6744454102f2c997e))
* **web:** compact asset filter bar with active-filter chips ([a5c039e](https://github.com/s3ntin3l8/branchdam/commit/a5c039e5508b4b41feec219e528bd7f2747c8f88))
* **web:** confirm proposed faces from a person's page ([783be3d](https://github.com/s3ntin3l8/branchdam/commit/783be3d6bc892bebc5c94d12b2ef048fecdb8805))
* **web:** create a collection and edit its filters from the Collections tab ([db6b382](https://github.com/s3ntin3l8/branchdam/commit/db6b38281463f5c0ebecb6867aa7ee8ea82e5f74))
* **web:** explain watch and periodic sweep in the storage location edit form ([2e343d9](https://github.com/s3ntin3l8/branchdam/commit/2e343d9cabe5a187874840254e59b7979f8fd9e2))
* **web:** filter and style FRAME_OF edges in the review queue and graph ([#1093](https://github.com/s3ntin3l8/branchdam/issues/1093)) ([041193f](https://github.com/s3ntin3l8/branchdam/commit/041193f5721f94ee7c4bea826d8c5ea3d0c9ad6a))
* **web:** flip through a timelapse's frames in the asset peek ([e4bd127](https://github.com/s3ntin3l8/branchdam/commit/e4bd127883efb2874dae66886df8009e18955814))
* **web:** navigate and range-select the asset grid with the keyboard ([3c2b08f](https://github.com/s3ntin3l8/branchdam/commit/3c2b08f37f2990a5f0b3650fee66e279f3d339bc))
* **web:** peek at an asset's preview and details from the grid and table ([8fabd03](https://github.com/s3ntin3l8/branchdam/commit/8fabd031863d857234d8fb8c83e2cae2a1035ef1))
* **web:** show a frame set as one card with a frame strip ([db64c10](https://github.com/s3ntin3l8/branchdam/commit/db64c10b9630ead20c3a92e68fbfb796873b2745))
* **web:** show the asset list as a justified grid ([bd56725](https://github.com/s3ntin3l8/branchdam/commit/bd56725871f3ae6a24d5fe74bbb8c89318df407d))
* **web:** sort the asset list by clicking a column header ([8fb87fb](https://github.com/s3ntin3l8/branchdam/commit/8fb87fb02991b2d61fc6d8c0e0ee6dad1b50aecb))
* **web:** split the asset grid into day, month, place or camera sections with a timeline scrubber ([26eb99a](https://github.com/s3ntin3l8/branchdam/commit/26eb99a29bfa8a052d382234cf2145a6216d2398))


### Bug Fixes

* **api:** read metadata from videos over 4 GB with ExifTool's LargeFileSupport ([3dca7de](https://github.com/s3ntin3l8/branchdam/commit/3dca7dec857533af364d78207c3f01ca6bcb6722))
* **api:** retry failed thumbnail regeneration with a bounded backoff ([97bfd1d](https://github.com/s3ntin3l8/branchdam/commit/97bfd1dc5589bd683d27c49b93daad1ee067bf35))
* **ci:** open the asset-detail visual scenes through a filtered list ([#1069](https://github.com/s3ntin3l8/branchdam/issues/1069)) ([d3eb1e1](https://github.com/s3ntin3l8/branchdam/commit/d3eb1e1169fb6e4a3d6ec3d41d4720f7e09d5f3a))
* **graph:** a frame set's rendered result is skipped by face scanning ([#1094](https://github.com/s3ntin3l8/branchdam/issues/1094)) ([1ebed9c](https://github.com/s3ntin3l8/branchdam/commit/1ebed9c40726f50a97308b1cbfc007e1e1587c3d))
* **graph:** pair a DJI .srt with its video even when it never got a GPS fix ([e0f73bf](https://github.com/s3ntin3l8/branchdam/commit/e0f73bfd2f4be999518ff94109bc26130b6ca463))
* **graph:** pair a DJI slow-mo .aac under its video and never prune it ([3dfcce8](https://github.com/s3ntin3l8/branchdam/commit/3dfcce8046351987d9cf7258d66db5bb7bd76d57))
* **graph:** propose a set again after its frames leave the set folder ([#1095](https://github.com/s3ntin3l8/branchdam/issues/1095)) ([1f55cfd](https://github.com/s3ntin3l8/branchdam/commit/1f55cfdc1fa22253e9481f64e8e0bf9f46f94426))
* **graph:** trashing a frame set's first frame also trashes the camera's rendered result ([d253edd](https://github.com/s3ntin3l8/branchdam/commit/d253edd8d70c626326fb600daa3885f20a422ef5))
* **upload:** place audio on repath the same way upload does ([77f9aa8](https://github.com/s3ntin3l8/branchdam/commit/77f9aa8ee2f64cd983cac267435cb5033c90be7f))
* **upload:** re-path apply skips every stem group that splits into two directories ([fa74bf8](https://github.com/s3ntin3l8/branchdam/commit/fa74bf8d91f581353178a11b5902dd632470c3d8))
* **web:** confirm in a dialog before dismissing a workstation from storage health ([5b70f51](https://github.com/s3ntin3l8/branchdam/commit/5b70f51e9db703384c829784a2bd5db2d2b1e46b))
* **web:** left-align Collections and People and summarize all collection filters ([804291d](https://github.com/s3ntin3l8/branchdam/commit/804291d670e94b8d84abc7e27d7213aa83917e2a))
* **web:** stop face lists dimming on every live refresh during ingest ([05788a0](https://github.com/s3ntin3l8/branchdam/commit/05788a0f7c1e761a4805af6c3173d7e9f83f3a3a))


### Performance Improvements

* **web:** bound the cost of refreshing the asset grid on live updates ([e5682ad](https://github.com/s3ntin3l8/branchdam/commit/e5682ad0fb83aeb17c81bbeee0db671a88c37cd3))

## [0.34.2](https://github.com/s3ntin3l8/branchdam/compare/v0.34.1...v0.34.2) (2026-12-10)


### Performance Improvements

* **api:** reuse face member embeddings across the assets of a scan pass ([477671f](https://github.com/s3ntin3l8/branchdam/commit/477671fb516d553ff23e44d56d275fec9529ba94))

## [0.34.1](https://github.com/s3ntin3l8/branchdam/compare/v0.34.0...v0.34.1) (2026-12-10)


### Bug Fixes

* **api:** keep a rescanned face from matching its own old copy ([31bb28a](https://github.com/s3ntin3l8/branchdam/commit/31bb28a5cc1a7b88519c53dda338dc1e89f205d3))
* **auth:** forward-auth users get 403 on personal access token routes ([33c37a2](https://github.com/s3ntin3l8/branchdam/commit/33c37a246979afc39501f73cb888b4c29a78715f))
* **upload:** make TestStoreNotifyThrottled independent of runner speed ([6eb25d6](https://github.com/s3ntin3l8/branchdam/commit/6eb25d60e5f0454059be26d0eb8235db891cf3e9))
* **upload:** match a rewritten file's original in the fast-hash pre-screen ([38483cc](https://github.com/s3ntin3l8/branchdam/commit/38483cc8f0e78887eef8579999fd79d788d0d9ff))

## [0.34.0](https://github.com/s3ntin3l8/branchdam/compare/v0.33.0...v0.34.0) (2026-12-10)


### Features

* **api:** match faces against a person's individual faces, not only their average ([f834220](https://github.com/s3ntin3l8/branchdam/commit/f834220499833b905e64b56018c46ce1076386e8))
* **api:** re-match existing unnamed faces after naming, merging or moving a person ([a6db220](https://github.com/s3ntin3l8/branchdam/commit/a6db2208a3a4489bdb525b20708b5a9bf76c303f))
* **api:** show agent imports in progress on the Jobs page ([9611650](https://github.com/s3ntin3l8/branchdam/commit/96116508fdf388ebf4e51c0eb93e8298fea1e77d))
* **security:** create MCP-scoped access tokens from the Account page, also as a non-admin ([8ab2f56](https://github.com/s3ntin3l8/branchdam/commit/8ab2f567ed5c8634cc58846f9ae54e40a5192b1f))


### Bug Fixes

* **api:** never write inherited metadata into camera companion files (LRF, SRT) ([8a98084](https://github.com/s3ntin3l8/branchdam/commit/8a980843371d1dd11292e8e3fd0c6ac71b0708cb))
* **api:** suggest locations only for photos and videos, and expire located proposals ([d7bca4c](https://github.com/s3ntin3l8/branchdam/commit/d7bca4cc337996ac9d6425b257989c2050608115))
* **upload:** deduplicate a re-import of a file the server has rewritten in place ([83a594b](https://github.com/s3ntin3l8/branchdam/commit/83a594b0711efa4bf5767c87d3b2b786d53e0c7a))

## [0.33.0](https://github.com/s3ntin3l8/branchdam/compare/v0.32.0...v0.33.0) (2026-12-09)


### Features

* **api:** cascade trash, restore, purge and supersede from a parent to its companion files ([0ee9ada](https://github.com/s3ntin3l8/branchdam/commit/0ee9ada2aecd7212637c9488b58bf93e238d5edf))
* **api:** fold companion files under a live parent and flag orphaned companions ([0896495](https://github.com/s3ntin3l8/branchdam/commit/089649508565865582a76f3c1a664ff74d16208d))
* **api:** per-asset enrichment status (faces, search, transcript, OCR, summary) ([4f89b52](https://github.com/s3ntin3l8/branchdam/commit/4f89b52a627363947e89724111c7b9c4cd46abfa))
* **api:** re-embed smart search vectors after a frame preparation change ([978c77a](https://github.com/s3ntin3l8/branchdam/commit/978c77a6f53d4998584ce5da9531d7fbbfa6811f))
* **api:** re-read file metadata after a probe change, without a full scan ([506900a](https://github.com/s3ntin3l8/branchdam/commit/506900a486e91f3beab7725fb03baee1674bf91b))
* **api:** regenerate existing thumbnails after a thumbnail generation change ([92e1f52](https://github.com/s3ntin3l8/branchdam/commit/92e1f52fb454fe7123c7b1e73c0c374cb19baaac))
* **web:** flight path on asset detail and map for DJI footage ([2ca6994](https://github.com/s3ntin3l8/branchdam/commit/2ca6994a938b34d4b6565ddc661f2da73356b773))
* **web:** fold companion files (.srt, .lrf, .xmp) into their parent asset ([bfb6848](https://github.com/s3ntin3l8/branchdam/commit/bfb68483e2dea96c0756333166c868f528082a37))


### Bug Fixes

* **api:** camera make GoPro for GoPro clips ([#944](https://github.com/s3ntin3l8/branchdam/issues/944)) ([7c8cfb2](https://github.com/s3ntin3l8/branchdam/commit/7c8cfb2a1239a43e2eb360bece94de05c76fe4cb))
* **api:** don't log client-cancelled PAT lookups as errors ([63c742c](https://github.com/s3ntin3l8/branchdam/commit/63c742c68eacc8e02efb28d2c422bd2ff82ababc))
* **graph:** auto-accept DJI .srt telemetry pairs, tidy their UI ([#932](https://github.com/s3ntin3l8/branchdam/issues/932)) ([8c69763](https://github.com/s3ntin3l8/branchdam/commit/8c69763c26eb81e41e722f785fecb5ee9fdf30d6))
* **web:** say how many people seen once the People page hides ([#945](https://github.com/s3ntin3l8/branchdam/issues/945)) ([822600e](https://github.com/s3ntin3l8/branchdam/commit/822600e9d8cc7c438c38837af9d1715dce63e095))

## [0.32.0](https://github.com/s3ntin3l8/branchdam/compare/v0.31.0...v0.32.0) (2026-12-08)


### Features

* **api:** apply an archive re-path plan ([3d4e86b](https://github.com/s3ntin3l8/branchdam/commit/3d4e86bbd66ec5dbea2ede8df14c057f9cb8e012))
* **api:** camera make as a template token, filter and UI field ([c7f53c3](https://github.com/s3ntin3l8/branchdam/commit/c7f53c3459b007f6a850b762f09a6605f8271a1b))
* **api:** list failed enrichment items and retry them ([c3729c8](https://github.com/s3ntin3l8/branchdam/commit/c3729c89c2c25e14e91642f3aa941e36014d6915))
* **api:** plan an archive re-path (dry run) ([6806a3b](https://github.com/s3ntin3l8/branchdam/commit/6806a3bb31b8f9f9a34f8b918f3d7cb313e5f6f7))
* **upload:** list in-flight uploads on the Jobs page ([4a07fa0](https://github.com/s3ntin3l8/branchdam/commit/4a07fa0707b6e35ea545a0d74fd36cc8a0493592))
* **upload:** setting to turn off automatic Immich export ([e974b09](https://github.com/s3ntin3l8/branchdam/commit/e974b0909dde4e92d753581485f2e8b656130789))
* **upload:** time, media type and lens naming template tokens ([f408bca](https://github.com/s3ntin3l8/branchdam/commit/f408bca6406952f6c0eb0b2e2c680532c6773056))
* **web:** drag-and-drop builder for the storage naming template ([27c2b2b](https://github.com/s3ntin3l8/branchdam/commit/27c2b2b70e65852d231b9c58e4b097f0cf5b4d3b))
* **web:** processing status page with retry ([d4ce00a](https://github.com/s3ntin3l8/branchdam/commit/d4ce00aefef3ec269f9323721557834a5a3cb8f3))
* **web:** re-path preview and apply ([2aa2f61](https://github.com/s3ntin3l8/branchdam/commit/2aa2f61e8eaebafc22cca70c81f444e257ac3a57))
* **web:** say on /processing when a worker with failed items is off ([311e330](https://github.com/s3ntin3l8/branchdam/commit/311e33089a2854ea1f0b26f247cc4dc6e57d1c59))


### Bug Fixes

* **agent:** don't trash masters on device deletion by default ([5653b23](https://github.com/s3ntin3l8/branchdam/commit/5653b234fff79a3a806e8cf99c1f91a91cb31c95))
* **api:** don't log client-cancelled requests as errors ([53f2240](https://github.com/s3ntin3l8/branchdam/commit/53f2240f6aa4ff46e671b70ce0604cdc9fa4e8f0))
* **api:** re-queue failed items when engine config changes ([244894c](https://github.com/s3ntin3l8/branchdam/commit/244894ce68032afcfa962d0b0aaad4e23ae68d55))
* **graph:** no stem edge between an export and its source; quiet root-master errors ([656c9a1](https://github.com/s3ntin3l8/branchdam/commit/656c9a153344743f6df3b94f92e53884e75809cb))
* **graph:** stem-match _edit_N and macOS duplicate suffixes ([4d8dc94](https://github.com/s3ntin3l8/branchdam/commit/4d8dc94546c69507c59fd7ef2266e8bc3a6aa44b))
* **upload:** derive camera and date before pathing, keeping sidecars with their master ([9049bbc](https://github.com/s3ntin3l8/branchdam/commit/9049bbc781a17eb9e08f2b0afe219c37ed8088f2))
* **upload:** preserve upload naming metadata for archive re-path ([c1dd940](https://github.com/s3ntin3l8/branchdam/commit/c1dd9407a182ad196fa721cc537ea3cfe4fe9404))
* **web:** send the site origin with map tile requests ([#854](https://github.com/s3ntin3l8/branchdam/issues/854)) ([1a192c6](https://github.com/s3ntin3l8/branchdam/commit/1a192c68dca9f7ddfa2be328bb9db34d7ab320ca))

## [0.31.0](https://github.com/s3ntin3l8/branchdam/compare/v0.30.0...v0.31.0) (2026-12-06)


### Features

* **agent:** list storage locations in the handshake and accept a target on the single-request upload ([9126f2f](https://github.com/s3ntin3l8/branchdam/commit/9126f2fab4e309dee2c3d2b5ceda41025bffd995))


### Bug Fixes

* **agent:** handshake storageLocations omits Tier-0 locations because they default to virtual ([6444f4b](https://github.com/s3ntin3l8/branchdam/commit/6444f4b9f78fce6e26e0b0f084d1f27c526826c3))

## [0.30.0](https://github.com/s3ntin3l8/branchdam/compare/v0.29.0...v0.30.0) (2026-12-04)


### Features

* **api:** a per-camera clock offset, so a camera without a timezone still matches ([8f81df3](https://github.com/s3ntin3l8/branchdam/commit/8f81df3fc593b1307135d87ca3159e613c13b96d))
* **api:** auto tags from text prompts ([2191eb6](https://github.com/s3ntin3l8/branchdam/commit/2191eb61d33c31a84abb76980be0dcbd7cc17eb3))
* **api:** automatic location tagging from GPS ([#675](https://github.com/s3ntin3l8/branchdam/issues/675)) ([077be31](https://github.com/s3ntin3l8/branchdam/commit/077be3159bde2e8517302617e4769c885416faeb))
* **api:** background backfill of missing full hashes ([391603a](https://github.com/s3ntin3l8/branchdam/commit/391603aca725eecd5459527a08396b2b334ec64e))
* **api:** correct capture times with per-camera clock offsets ([0d33987](https://github.com/s3ntin3l8/branchdam/commit/0d33987c7e166e45ebaf5762745997b204e8bcf1))
* **api:** decode webp, tiff and bmp, and apply EXIF orientation to thumbnails and pHash ([740f2f9](https://github.com/s3ntin3l8/branchdam/commit/740f2f97684d61788ccbfbbbe6cc94b10b272152))
* **api:** detect and recognise faces in footage ([#698](https://github.com/s3ntin3l8/branchdam/issues/698)) ([78a7a2c](https://github.com/s3ntin3l8/branchdam/commit/78a7a2c7881ff654ecd40c2417b3ae04fc0f92f0))
* **api:** editable rating, label, title, caption, creator and copyright with source precedence ([a974429](https://github.com/s3ntin3l8/branchdam/commit/a97442910311d8530f64154e16e6a8ebb2fd37a4))
* **api:** export curated metadata as CSV and XMP ([f30d030](https://github.com/s3ntin3l8/branchdam/commit/f30d0302566fe715816e1639d4a49c4a6149a0ee))
* **api:** expose quality score on the asset DTO and round-trip minQuality in web collection params ([67c791d](https://github.com/s3ntin3l8/branchdam/commit/67c791d841f65d51e45b38accf5e90ba75210638))
* **api:** filter assets by capture date, rating and label; search embedded keywords ([#705](https://github.com/s3ntin3l8/branchdam/issues/705)) ([945ac83](https://github.com/s3ntin3l8/branchdam/commit/945ac833f720827ba2c4ee5ce16f6a06c57332df))
* **api:** fps and HDR filters in the asset list ([ef18704](https://github.com/s3ntin3l8/branchdam/commit/ef18704d648c861e7bf439192c06c59ad388cf1c))
* **api:** full DJI flight track and per-frame telemetry ([#787](https://github.com/s3ntin3l8/branchdam/issues/787)) ([01a71fe](https://github.com/s3ntin3l8/branchdam/commit/01a71fee090aa7ff829c48d423f700414ada888d))
* **api:** multilingual (German + English) smart search model option ([764940a](https://github.com/s3ntin3l8/branchdam/commit/764940a7ebea22e625685317e791c79d70976f25))
* **api:** OCR of slates and on-screen text ([0ead6e9](https://github.com/s3ntin3l8/branchdam/commit/0ead6e9e8e356a8fdb2b847f3d073c9fa3d7c421))
* **api:** opt-in LLM summaries and chapters for transcripts ([0ae512d](https://github.com/s3ntin3l8/branchdam/commit/0ae512d4ab49a36bfee154eae58e3521817d4f8d))
* **api:** opt-in sidecar write-back with a branchDAM provenance namespace ([f1a20f0](https://github.com/s3ntin3l8/branchdam/commit/f1a20f0866699e80df5adea07fec146af2f23e3f))
* **api:** perceptual hash for video from a sampled frame ([9154b56](https://github.com/s3ntin3l8/branchdam/commit/9154b566b717bc69fff3b0003182e7dfd086b2cf))
* **api:** permanently delete trashed assets ([#795](https://github.com/s3ntin3l8/branchdam/issues/795)) ([6e79032](https://github.com/s3ntin3l8/branchdam/commit/6e79032489c3fe1fae4d007956c0cc0842d341bf))
* **api:** quality scores for culling — blur, exposure, face quality — as a sort and facet ([59a2c2d](https://github.com/s3ntin3l8/branchdam/commit/59a2c2d4d86de46fdb1d13e4ad9a91a9427152b1))
* **api:** record and report byte-identical copies, and stop re-hashing them ([6861ff7](https://github.com/s3ntin3l8/branchdam/commit/6861ff74b9a52fce8984bc2feab3e03a99fd89e6))
* **api:** semantic mode for similar assets and find_similar ([56aa46d](https://github.com/s3ntin3l8/branchdam/commit/56aa46d235cb21dbbe2469120ec8ca13d30bd144))
* **api:** semantic search over footage (CLIP) ([23ee864](https://github.com/s3ntin3l8/branchdam/commit/23ee864c9585325e0ee61868c73f33354c6ef0c9))
* **api:** smart collections — saved searches that fill themselves ([e93119d](https://github.com/s3ntin3l8/branchdam/commit/e93119d343db6d650e036c0cd88adeb6acf50298))
* **api:** smart collections store the capture-date, rating and label filters ([3c7e910](https://github.com/s3ntin3l8/branchdam/commit/3c7e910ea8b95028015cad511fe444c56cf8873b))
* **api:** smart collections store the semantic search (smart=) filter ([759fde4](https://github.com/s3ntin3l8/branchdam/commit/759fde4e8ce047d0c427cf2461c34dea3fc52088))
* **api:** stamp a node's own resolved place into its file once the geotag worker resolves it ([9037150](https://github.com/s3ntin3l8/branchdam/commit/9037150ad0cdd7fe817c816b703459cfa1917260))
* **api:** suggest locations for GPS-less footage from clips shot alongside ([7e421ce](https://github.com/s3ntin3l8/branchdam/commit/7e421ce29c6ce544e674941cebf69b14afa972f3))
* **api:** tag sources — embedded keywords, lineage and machine tags; removed tags stay removed ([01262e7](https://github.com/s3ntin3l8/branchdam/commit/01262e7f47dc7e7400bcd53293388e8b0546cc8e))
* **api:** tag-rule suggestions from a zero-shot vocabulary sweep ([d035fd1](https://github.com/s3ntin3l8/branchdam/commit/d035fd112127af78a0af4f3e5b73e87cd7feb2f1))
* **api:** transcribe speech in footage with a private whisper engine ([733365e](https://github.com/s3ntin3l8/branchdam/commit/733365e2de8ec5dabc9838db87fb82c58debf1be))
* **api:** video production fields — fps, start timecode, rotation, HDR/log, bit depth, audio channels, reel/scene/take ([91988ea](https://github.com/s3ntin3l8/branchdam/commit/91988ea8cd8aff2f7e6028bab651a5437914ad46))
* **api:** write resolved place names into XMP on metadata inheritance ([1252adc](https://github.com/s3ntin3l8/branchdam/commit/1252adc421d14476e6f6b85ab4cfa02de0598120))
* **graph:** CLIP-assisted lineage proposals that always land in review ([11b9fa2](https://github.com/s3ntin3l8/branchdam/commit/11b9fa26abcb48fe722d6cdb551fd771205f1465))
* **mcp:** set_note tool, undescribed asset filter and describe-next prompt ([9850e73](https://github.com/s3ntin3l8/branchdam/commit/9850e7361733789c3a96866142ac5a63b815239c))
* **mcp:** suggest a face name as a review item only ([c89e87f](https://github.com/s3ntin3l8/branchdam/commit/c89e87f6d0ea1c4b0600fe2eaa1d5423aedbaa82))
* **sync:** import recognised people from Immich ([789a671](https://github.com/s3ntin3l8/branchdam/commit/789a671c1d7f604512cc946f5d2a773fa99c4129))
* **upload:** report relativePath on tus completion and in check-content ([c89f87c](https://github.com/s3ntin3l8/branchdam/commit/c89f87cb7dfa50919c30373983994312cdd15da6))
* **upload:** resumable uploads over tus ([9a499f6](https://github.com/s3ntin3l8/branchdam/commit/9a499f60eadbca27e04a4558cdf305a8f727239f))
* **web:** bulk metadata edit across pages ([93b2a72](https://github.com/s3ntin3l8/branchdam/commit/93b2a72d23831610fcab87dae6f232c463001689))
* **web:** configure sidecar write-back per storage location ([73c55cf](https://github.com/s3ntin3l8/branchdam/commit/73c55cfcec4b4515c5555b684ebd03176d04727b))
* **web:** describe-it search and smart search status ([346e6d3](https://github.com/s3ntin3l8/branchdam/commit/346e6d3c58d7717dbdf906a2e88ab038b1f25be4))
* **web:** location filter, asset location panel and named places ([53a09b2](https://github.com/s3ntin3l8/branchdam/commit/53a09b27dac2dd1ca4ddfec5ebd0ca3ed9b0b91d))
* **web:** map view of asset locations ([a31e22e](https://github.com/s3ntin3l8/branchdam/commit/a31e22e69529112b0a348d1a6c59ef103c849bcb))
* **web:** people page, face review and asset face strip ([9c257c5](https://github.com/s3ntin3l8/branchdam/commit/9c257c53a3c50c24c8a99c58dc3e57088ceace4d))
* **web:** show capture-time source and time zone in the capture time card ([e1d5c7e](https://github.com/s3ntin3l8/branchdam/commit/e1d5c7e49377d24582d3ef6f2c67a9be79dd5a90))
* **web:** show sidecar vs embedded metadata conflicts ([42956fb](https://github.com/s3ntin3l8/branchdam/commit/42956fb7300aca58b3f106850f1e1684e049f1bd))
* **web:** show watcher health on storage health ([e9df24e](https://github.com/s3ntin3l8/branchdam/commit/e9df24e40ac7e264444289d808a4285c3a1eed0b))
* **web:** sort and filter by quality score ([ccbfe2e](https://github.com/s3ntin3l8/branchdam/commit/ccbfe2eff28665c19ab3c9b30b802be283c46121))
* **web:** tag rules editor with live preview ([91a2e51](https://github.com/s3ntin3l8/branchdam/commit/91a2e51050d3edc14160cdbe1cb986a1b14e5948))
* **web:** transcript panel and time-coded spoken-word search hits ([224c5fa](https://github.com/s3ntin3l8/branchdam/commit/224c5fa0d8aed8e71e60cfd7bb5c06fcdf8f7b24))
* **web:** undescribed filter on the asset list and in saved collections ([44ab6f2](https://github.com/s3ntin3l8/branchdam/commit/44ab6f26947b388088ed351205b699d240473165))


### Bug Fixes

* **api:** camera make and model for videos from QuickTime Encoder and Android tags ([605e3d9](https://github.com/s3ntin3l8/branchdam/commit/605e3d9c11f6764b8367ccaf1261fd94c8067329))
* **api:** curate remaining border-place country overrides ([3b45e53](https://github.com/s3ntin3l8/branchdam/commit/3b45e538736d8075fbb641756580ac6d7523f6cc))
* **api:** editing a sidecar refreshes its RAW; detect darktable-style X.CR2.xmp ([e8d070d](https://github.com/s3ntin3l8/branchdam/commit/e8d070d0b15b66700eaeca3ea6f58694bb01b511))
* **api:** give a border place a correction circle that covers its own town ([0f1609f](https://github.com/s3ntin3l8/branchdam/commit/0f1609f62ebdf85129325ca0247fd7c06d56fa3d))
* **api:** hide trashed and archived assets from filtered asset lists by default ([#792](https://github.com/s3ntin3l8/branchdam/issues/792)) ([ada2a8f](https://github.com/s3ntin3l8/branchdam/commit/ada2a8f13868f871a497675e323dad08a6ebe000))
* **api:** link late arrivals — re-resolve agent nodes and manifests when their master appears ([06e0fb3](https://github.com/s3ntin3l8/branchdam/commit/06e0fb3cf1855b951d18ff7c19e3016de2affd06))
* **api:** name the right country near borders with country polygons ([ce14007](https://github.com/s3ntin3l8/branchdam/commit/ce14007184c0c6bb8134d5ea3987614cc6a90f14))
* **api:** override the boundary polygon for the places it names the wrong country ([8caafed](https://github.com/s3ntin3l8/branchdam/commit/8caafededb2deb3135a96ad0db63be0a18ff136d))
* **api:** read video capture time from QuickTime, Keys, XMP and Sony XML tags ([06211b0](https://github.com/s3ntin3l8/branchdam/commit/06211b0db99f0e881cd77c8bdb5924c621afd10d))
* **api:** retry FAILED/UNSUPPORTED thumbnails after a capability change, with backoff ([67cef1f](https://github.com/s3ntin3l8/branchdam/commit/67cef1f25fb9433340f9b2ed03810d7aac66c416))
* **api:** the watcher heals itself — sweep on overflow, restart with backoff ([7fe10a9](https://github.com/s3ntin3l8/branchdam/commit/7fe10a92d44df7af2c907bc680301a2e2c726a0f))
* **api:** zone-less capture times use GPS timezone, per-camera timezone, then a default timezone ([c4450ef](https://github.com/s3ntin3l8/branchdam/commit/c4450ef94ec08823e59ef30e62845256721822d5))
* **geotag:** mark the stamped location suggestions exactly, instead of re-queueing the last day ([ac1abf1](https://github.com/s3ntin3l8/branchdam/commit/ac1abf1379e80608bfef74eca9387007aba5d66f))
* **httpapi:** asset stream downloads are cut off by the server write timeout ([80e04c5](https://github.com/s3ntin3l8/branchdam/commit/80e04c5719b9464d9691bee7b54b693a4dbb0123))
* **upload:** send a host-relative tus Location ([#842](https://github.com/s3ntin3l8/branchdam/issues/842)) ([e6b5456](https://github.com/s3ntin3l8/branchdam/commit/e6b5456576ba89c90a5f9d88c0b88bbd79902d8a))
* **upload:** stage uploads as .part, keep the real mtime, share the scan pipeline ([ea0e04c](https://github.com/s3ntin3l8/branchdam/commit/ea0e04cd805b8f8edfeebca4603ab59a7da3164d))
* **web:** load the theme bootstrap from a file so the CSP stops blocking it ([#716](https://github.com/s3ntin3l8/branchdam/issues/716)) ([20f495c](https://github.com/s3ntin3l8/branchdam/commit/20f495cccd029449bf71c11dbd4b7ebc5a09f0e0))
* **web:** raise the muted-text token and amber buttons to WCAG AA in both themes ([#717](https://github.com/s3ntin3l8/branchdam/issues/717)) ([408b451](https://github.com/s3ntin3l8/branchdam/commit/408b4517ee796fa27489996dd067d3aa4c9f8d3a))


### Performance Improvements

* **api:** one persistent exiftool process instead of one per file ([87619df](https://github.com/s3ntin3l8/branchdam/commit/87619dfb1aa3ee97cc241374e255bf4e221d88bc))
* **api:** separate hashing and probing pools, with per-location limits ([758bc1c](https://github.com/s3ntin3l8/branchdam/commit/758bc1c324ba8ef7f5d9abae37f6256f960c5277))
* **api:** thumbnail worker drains a full backlog without waiting for the next tick ([a89dcf8](https://github.com/s3ntin3l8/branchdam/commit/a89dcf8f72b3f26a7714e7dde77055de4fdfee90))

## [0.29.0](https://github.com/s3ntin3l8/branchdam/compare/v0.28.0...v0.29.0) (2026-11-26)


### Features

* **api:** user and assistant tags and annotations ([#667](https://github.com/s3ntin3l8/branchdam/issues/667)) ([7da21c8](https://github.com/s3ntin3l8/branchdam/commit/7da21c81bc757b5eb47d9a4c73cd94a699d21381))
* **audit:** record auth provider and PAT id on actor_audit ([#662](https://github.com/s3ntin3l8/branchdam/issues/662)) ([e1c7ba6](https://github.com/s3ntin3l8/branchdam/commit/e1c7ba6b626bc977997c117a65192d3c0025a504))
* **auth:** let non-admins mint mcp:* PATs ([#661](https://github.com/s3ntin3l8/branchdam/issues/661)) ([4ab8d3a](https://github.com/s3ntin3l8/branchdam/commit/4ab8d3a6a76c7e830f939da2bcb49cbbb7a75edc))
* **db:** FTS5 full-text search for asset queries ([ad92b08](https://github.com/s3ntin3l8/branchdam/commit/ad92b08ff8be22209eeae33b192a5e53c55d9244))
* **mcp:** find similar assets by perceptual hash ([#666](https://github.com/s3ntin3l8/branchdam/issues/666)) ([2a5e10f](https://github.com/s3ntin3l8/branchdam/commit/2a5e10f927e99fdbcfbabe594850e9ea11a88e9c))
* **mcp:** MCP server at /mcp with read tools ([#663](https://github.com/s3ntin3l8/branchdam/issues/663)) ([a20c3e3](https://github.com/s3ntin3l8/branchdam/commit/a20c3e350907fa9fd1576897ee9e4f5d3e855145)), closes [#650](https://github.com/s3ntin3l8/branchdam/issues/650)
* **mcp:** OAuth 2.1 remote connector via Authentik ([#665](https://github.com/s3ntin3l8/branchdam/issues/665)) ([28af242](https://github.com/s3ntin3l8/branchdam/commit/28af242159e6a3a8eabbeab49dc6c45fd92b36c7))
* **mcp:** review tools and assistant review_source on edges ([#664](https://github.com/s3ntin3l8/branchdam/issues/664)) ([381764f](https://github.com/s3ntin3l8/branchdam/commit/381764fa2a79020a9a86c2e69482dfadb4cffda8))
* **mcp:** tagging tools and AI badges in the web UI ([#668](https://github.com/s3ntin3l8/branchdam/issues/668)) ([fa7ebae](https://github.com/s3ntin3l8/branchdam/commit/fa7ebae4a0df2b2227add9f7ffb390c42846ee54))


### Bug Fixes

* **upload:** use idle deadlines for streaming media ([#645](https://github.com/s3ntin3l8/branchdam/issues/645)) ([d0b92c8](https://github.com/s3ntin3l8/branchdam/commit/d0b92c8f305300259df0a20746de1186b0fe03ab))

## [0.28.0](https://github.com/s3ntin3l8/branchdam/compare/v0.27.1...v0.28.0) (2026-11-24)


### Features

* **server:** one injectable clock the demo can freeze ([#629](https://github.com/s3ntin3l8/branchdam/issues/629)) ([9f1a854](https://github.com/s3ntin3l8/branchdam/commit/9f1a8548095a25694f0c0c2548ac63773420e57e))


### Bug Fixes

* **demo:** cap the landing loop's mp4 bitrate and pad the graph still ([#603](https://github.com/s3ntin3l8/branchdam/issues/603)) ([e324ebb](https://github.com/s3ntin3l8/branchdam/commit/e324ebb80afb9e6a01e769d33c5737d3605d1c03))
* **demo:** rebuild a stale web/dist before embedding it ([#605](https://github.com/s3ntin3l8/branchdam/issues/605)) ([cdb7982](https://github.com/s3ntin3l8/branchdam/commit/cdb7982acae287a0e94f5d6f68349fe9c22434dc))
* **demo:** rebuild, not crash, on a dangling web/ build input ([#606](https://github.com/s3ntin3l8/branchdam/issues/606)) ([f102ae1](https://github.com/s3ntin3l8/branchdam/commit/f102ae1c699766e471a65900e9df1723e47936d4))
* **deps:** bump Go to 1.27.4 for GO-2026-6859 ([#640](https://github.com/s3ntin3l8/branchdam/issues/640)) ([4c8c8f1](https://github.com/s3ntin3l8/branchdam/commit/4c8c8f1719706dae4386699ac4dee266404aac8b))
* **deps:** move the Go toolchain to 1.27.3 for GO-2026-6809 ([#613](https://github.com/s3ntin3l8/branchdam/issues/613)) ([8846355](https://github.com/s3ntin3l8/branchdam/commit/88463552845cf01e976fadb52723a83501985c57))
* **security:** remediate the 2026-10-20 audit findings ([5988fd6](https://github.com/s3ntin3l8/branchdam/commit/5988fd6160257557e20fba2d51c72c7bfb5454ac))
* **web:** keep lineage labels off nodes and lay out by file name ([#607](https://github.com/s3ntin3l8/branchdam/issues/607)) ([198cf84](https://github.com/s3ntin3l8/branchdam/commit/198cf84a0f6ff0f8d3958587eaf19ea41398371a))

## [0.27.1](https://github.com/s3ntin3l8/branchdam/compare/v0.27.0...v0.27.1) (2026-10-17)


### Bug Fixes

* **ci:** build govulncheck with the module's Go toolchain ([#590](https://github.com/s3ntin3l8/branchdam/issues/590)) ([adb88d4](https://github.com/s3ntin3l8/branchdam/commit/adb88d46b7639b9cb78af1b13aeadeb63660316b))
* **indexer:** report a settled file once, and stop the settle test fsyncing ([#589](https://github.com/s3ntin3l8/branchdam/issues/589)) ([9cc2c84](https://github.com/s3ntin3l8/branchdam/commit/9cc2c84b177ed925f0eac07a1c3c6e5f441c5c26)), closes [#557](https://github.com/s3ntin3l8/branchdam/issues/557)
* **web:** audit evidence panel landmark and pHash label ([#592](https://github.com/s3ntin3l8/branchdam/issues/592)) ([410cddd](https://github.com/s3ntin3l8/branchdam/commit/410cddd422371803a7523c3b2a662b5141a02248))
* **web:** lay out the lineage graph by edge direction so no edge loops back ([#599](https://github.com/s3ntin3l8/branchdam/issues/599)) ([f92f739](https://github.com/s3ntin3l8/branchdam/commit/f92f739d91a095536e7232b9b159201da3e9d1d2)), closes [#595](https://github.com/s3ntin3l8/branchdam/issues/595)
* **web:** route lineage edges that skip a column around the nodes between ([#600](https://github.com/s3ntin3l8/branchdam/issues/600)) ([cf305af](https://github.com/s3ntin3l8/branchdam/commit/cf305af75477e1ae06e411eadcaf65d6dd891cb8))
* **web:** share route slots between lineage edges from one source ([#602](https://github.com/s3ntin3l8/branchdam/issues/602)) ([5b605d1](https://github.com/s3ntin3l8/branchdam/commit/5b605d192ed51430f502c17a6bccd748bd9558f8))
* **web:** spread lineage graph edge labels so they stop overlapping ([#594](https://github.com/s3ntin3l8/branchdam/issues/594)) ([daac11c](https://github.com/s3ntin3l8/branchdam/commit/daac11c3ee463279e13f3f5e5bf02b006fac0c48)), closes [#576](https://github.com/s3ntin3l8/branchdam/issues/576)

## [0.27.0](https://github.com/s3ntin3l8/branchdam/compare/v0.26.2...v0.27.0) (2026-10-17)


### Features

* **admin:** complete the admin pages ([#561](https://github.com/s3ntin3l8/branchdam/issues/561)) ([35630b1](https://github.com/s3ntin3l8/branchdam/commit/35630b1d7c3f07201dfaca211e235a3049f6f711))
* **agent-api:** deliver rotated keys to clients ([#566](https://github.com/s3ntin3l8/branchdam/issues/566)) ([7370097](https://github.com/s3ntin3l8/branchdam/commit/73700975a613053b4d1488d7554b13c50d66b5e2))
* **agent-api:** fast-hash pre-screen in check-content; return fullHash in node-status ([#538](https://github.com/s3ntin3l8/branchdam/issues/538)) ([fcc7e2d](https://github.com/s3ntin3l8/branchdam/commit/fcc7e2d954791a7366709d0fb03f106e28ae430f))
* **agent-api:** one error envelope with machine-readable codes ([#544](https://github.com/s3ntin3l8/branchdam/issues/544)) ([b9c9d60](https://github.com/s3ntin3l8/branchdam/commit/b9c9d602332c7baa02593e51d8fe3f90dbadcb9e))
* asset and user search with server-side paging ([#568](https://github.com/s3ntin3l8/branchdam/issues/568)) ([3a2f5ca](https://github.com/s3ntin3l8/branchdam/commit/3a2f5ca157ec837c4d18f6389498d75546fb6cb1))
* **audit:** record edge confirm and reject in actor_audit ([#584](https://github.com/s3ntin3l8/branchdam/issues/584)) ([b924ddd](https://github.com/s3ntin3l8/branchdam/commit/b924ddd7ff2d3a40fe7722f133d287a82fe6bf25))
* **audit:** record manual edge creation in actor_audit ([#586](https://github.com/s3ntin3l8/branchdam/issues/586)) ([bc635c3](https://github.com/s3ntin3l8/branchdam/commit/bc635c398f393d878ca7edaf7f5e127a9e151d5c))
* demo dataset and reproducible screenshot pipeline ([#530](https://github.com/s3ntin3l8/branchdam/issues/530)) ([77fe43e](https://github.com/s3ntin3l8/branchdam/commit/77fe43e4fc4615f544ef9fcc1c7fcfd9fcee5a59))
* **prune:** record full_hash provenance and re-hash agent-asserted masters ([#554](https://github.com/s3ntin3l8/branchdam/issues/554)) ([5e21489](https://github.com/s3ntin3l8/branchdam/commit/5e21489898c20a860353b4ac7c28b0ba48b6f5fa))
* **review:** reversible edge review, server-side queue filters ([#570](https://github.com/s3ntin3l8/branchdam/issues/570)) ([cac6f0c](https://github.com/s3ntin3l8/branchdam/commit/cac6f0cf2f7e3a7642891e1fe552bb640f0a3f3c))
* **security:** self-service MFA and personal access tokens ([#563](https://github.com/s3ntin3l8/branchdam/issues/563)) ([2a29ce2](https://github.com/s3ntin3l8/branchdam/commit/2a29ce296299104d24fa4ee97975f0ede930d05f))


### Bug Fixes

* **agent-api:** enforce device ownership on edge, telemetry and rebase endpoints ([#540](https://github.com/s3ntin3l8/branchdam/issues/540)) ([354a56a](https://github.com/s3ntin3l8/branchdam/commit/354a56a742c72434d4b186d11948b443757e6827)), closes [#504](https://github.com/s3ntin3l8/branchdam/issues/504)
* **agent-api:** verify request signatures with the key clients actually use ([#536](https://github.com/s3ntin3l8/branchdam/issues/536)) ([e8216e5](https://github.com/s3ntin3l8/branchdam/commit/e8216e5c829c96fddb125df329cc6b63594f908f))
* **agent:** event retry backoff and content-dedup aliasing ([#546](https://github.com/s3ntin3l8/branchdam/issues/546)) ([0d7bb8b](https://github.com/s3ntin3l8/branchdam/commit/0d7bb8be963c6f635cd89353cfe98139c0d03223))
* **agent:** scope device actions to nodes the device created ([#503](https://github.com/s3ntin3l8/branchdam/issues/503)) ([a2817bc](https://github.com/s3ntin3l8/branchdam/commit/a2817bcd6c7f45a4d4289747038997bdfb36cf47))
* **agent:** undo trash/restore file moves when the enclosing tx rolls back ([#517](https://github.com/s3ntin3l8/branchdam/issues/517)) ([927de20](https://github.com/s3ntin3l8/branchdam/commit/927de209eb6cd72203b64616077efb5c20ea4a39)), closes [#509](https://github.com/s3ntin3l8/branchdam/issues/509)
* **audit:** keep prior reviewer attribution on manual edge re-link ([#588](https://github.com/s3ntin3l8/branchdam/issues/588)) ([6cc9510](https://github.com/s3ntin3l8/branchdam/commit/6cc9510526b04819342659f7226ee27cb6edb885)), closes [#587](https://github.com/s3ntin3l8/branchdam/issues/587)
* **auth:** attribute PAT actions to the token owner; throttle session touch ([#548](https://github.com/s3ntin3l8/branchdam/issues/548)) ([868ab90](https://github.com/s3ntin3l8/branchdam/commit/868ab909d140c3ddc77bbc5fc08afb0864c3170e))
* **auth:** close anonymous-read and forged-identity paths in both mode ([#499](https://github.com/s3ntin3l8/branchdam/issues/499)) ([b528d42](https://github.com/s3ntin3l8/branchdam/commit/b528d42e8c946e595d7e61ccc4e373d6a7438b4b))
* **auth:** enforce local is_admin regardless of authz.groups ([#532](https://github.com/s3ntin3l8/branchdam/issues/532)) ([2f6cd15](https://github.com/s3ntin3l8/branchdam/commit/2f6cd1542af8aa48b91ca8e7c9ddbdc2d42d2d6c))
* **auth:** harden rate limiting, CSRF, TOTP replay and pairing reads ([#501](https://github.com/s3ntin3l8/branchdam/issues/501)) ([d5deec8](https://github.com/s3ntin3l8/branchdam/commit/d5deec875d47d9b64885c703c7a42790882c3e2d))
* **auth:** keep MFA on self-service reset and harden login/reset paths ([#533](https://github.com/s3ntin3l8/branchdam/issues/533)) ([5805a0c](https://github.com/s3ntin3l8/branchdam/commit/5805a0cbdbcdf74bb1c445974c55fa2bbb717f43))
* cap SSE streams per principal and require apiKey when Immich apiUrl changes ([#512](https://github.com/s3ntin3l8/branchdam/issues/512)) ([6fa8506](https://github.com/s3ntin3l8/branchdam/commit/6fa85063c94721f0149d01817956f2f7eba9b0bb))
* **indexer:** watcher/walk robustness, thumb retry, sync and tx safety ([#508](https://github.com/s3ntin3l8/branchdam/issues/508)) ([15f1751](https://github.com/s3ntin3l8/branchdam/commit/15f1751466014d3a55a09da205b208d0d2b7bda3))
* pairing revoke 404, upload indexing status, trash purge by recorded time ([#550](https://github.com/s3ntin3l8/branchdam/issues/550)) ([bf4afc8](https://github.com/s3ntin3l8/branchdam/commit/bf4afc84f49bb9fd6632953f4a5786b4c1499d12))
* **pipeline:** scan correctness, prune safety and lifecycle races ([#507](https://github.com/s3ntin3l8/branchdam/issues/507)) ([6cd68e4](https://github.com/s3ntin3l8/branchdam/commit/6cd68e4d464694785d1f53dc890b38d52b47e6b4))
* **prune,trash:** only follow reviewed cache and export edges ([#534](https://github.com/s3ntin3l8/branchdam/issues/534)) ([de0c85c](https://github.com/s3ntin3l8/branchdam/commit/de0c85c55ac257f8583019cb00405be353c21f38))
* **rehash:** back off repeated mismatches and finish the S12/W5 review notes ([#555](https://github.com/s3ntin3l8/branchdam/issues/555)) ([ae76bd0](https://github.com/s3ntin3l8/branchdam/commit/ae76bd045e5f01da2f5b86bd5d3973dd04e996ed))
* **storage:** keep DB location IDs when hot-reloading the Guard ([#531](https://github.com/s3ntin3l8/branchdam/issues/531)) ([86eb66e](https://github.com/s3ntin3l8/branchdam/commit/86eb66e55fee95b19793d24c25c81fe317b9f8b2))
* **storage:** route all storage writes through Guard; contain reads ([#506](https://github.com/s3ntin3l8/branchdam/issues/506)) ([bbf42f0](https://github.com/s3ntin3l8/branchdam/commit/bbf42f0f7129231ce34b805c009eb1ea1382a073))
* **web:** dialogs, a11y, responsive layout and copy ([#559](https://github.com/s3ntin3l8/branchdam/issues/559)) ([7875845](https://github.com/s3ntin3l8/branchdam/commit/7875845afa1d6cff88a72f9f81f767031f7aa648))
* **web:** guard destructive actions ([#553](https://github.com/s3ntin3l8/branchdam/issues/553)) ([384259a](https://github.com/s3ntin3l8/branchdam/commit/384259a3900a92a67bfec93e2954b6ace13327f2))
* **web:** redirect signed-out users to login and reconnect live updates after sign-in ([#542](https://github.com/s3ntin3l8/branchdam/issues/542)) ([f343e91](https://github.com/s3ntin3l8/branchdam/commit/f343e91c7865b93548aac10500b0498446437820))
* **web:** render nested edge evidence in the audit queue ([#556](https://github.com/s3ntin3l8/branchdam/issues/556)) ([7262369](https://github.com/s3ntin3l8/branchdam/commit/7262369faba255cc36654ac611ccb7e3e5e13e29))
* **web:** stop non-admin 403 banner, stale caches and upload-queue bugs ([#502](https://github.com/s3ntin3l8/branchdam/issues/502)) ([15d845f](https://github.com/s3ntin3l8/branchdam/commit/15d845ffa96c0cd9ad5811bb445de8bc6a1067aa))
* **web:** theme lineage graph labels and controls for dark mode ([#577](https://github.com/s3ntin3l8/branchdam/issues/577)) ([9064659](https://github.com/s3ntin3l8/branchdam/commit/9064659f55f55a02d6931457f4c5cc26cfef72ea))


### Performance Improvements

* **db:** restore dropped indexes, range-scan sync prefix, bound parser/decoder input ([#511](https://github.com/s3ntin3l8/branchdam/issues/511)) ([dc7c3be](https://github.com/s3ntin3l8/branchdam/commit/dc7c3be8e6efa9c9e44868e1fb9f2706fc8ab2da))
* keep IO and reads off the writer lock, batch reverse lineage, guard unstable files ([#519](https://github.com/s3ntin3l8/branchdam/issues/519)) ([03da59c](https://github.com/s3ntin3l8/branchdam/commit/03da59c9712bbf0483adbf9feaea1da76b41ffbb))

## [0.26.2](https://github.com/s3ntin3l8/branchdam/compare/v0.26.1...v0.26.2) (2026-09-26)


### Bug Fixes

* **web:** explain what "Pair with local agent" needs when nothing happens ([#495](https://github.com/s3ntin3l8/branchdam/issues/495)) ([b5fc46f](https://github.com/s3ntin3l8/branchdam/commit/b5fc46f2054e8cc940259c0fab4b85527d0f7a11))

## [0.26.1](https://github.com/s3ntin3l8/branchdam/compare/v0.26.0...v0.26.1) (2026-09-24)


### Bug Fixes

* **auth:** guard is_admin sync to forward-link rows only (follow-up to [#487](https://github.com/s3ntin3l8/branchdam/issues/487)) ([#488](https://github.com/s3ntin3l8/branchdam/issues/488)) ([8e18d8c](https://github.com/s3ntin3l8/branchdam/commit/8e18d8c041f66ea1b0f000320eb67c52c83de2dd))
* **auth:** sync is_admin in ResolveOrCreate for forward-auth users ([55c3168](https://github.com/s3ntin3l8/branchdam/commit/55c3168a4209fe9d276582ad7c6606cb361759a6))
* **web:** ban theme-unsafe text colors and harden light-mode contrast ([55a935d](https://github.com/s3ntin3l8/branchdam/commit/55a935d016ee3f8f6e77c98b14577717fb1a4f48))
* **web:** close [#493](https://github.com/s3ntin3l8/branchdam/issues/493) scanner gaps (template segments, breakpoint/dark: prefixes) and dialog AA pairs ([e14fb52](https://github.com/s3ntin3l8/branchdam/commit/e14fb5225354ebb1086a8ab0d7f6aa73710228f2))

## [0.26.0](https://github.com/s3ntin3l8/branchdam/compare/v0.25.0...v0.26.0) (2026-09-23)


### Features

* **pairing:** credentials reveal, rename, and ConfirmDialog for pairings ([0af3b85](https://github.com/s3ntin3l8/branchdam/commit/0af3b85d18fe51f8a62bdf089a13bd24aaf8ec75))

## [0.25.0](https://github.com/s3ntin3l8/branchdam/compare/v0.24.1...v0.25.0) (2026-09-22)


### Features

* **pairing:** expose pairingUrl with copy and deep-link button in companion pairings UI ([10aafcd](https://github.com/s3ntin3l8/branchdam/commit/10aafcd466e96332c73758a4d56e9d6b8aef9beb))


### Bug Fixes

* sanitize code-scanning log inputs ([f6358e3](https://github.com/s3ntin3l8/branchdam/commit/f6358e3d640f6cb9b5523add06ae019320db0f89))

## [0.24.1](https://github.com/s3ntin3l8/branchdam/compare/v0.24.0...v0.24.1) (2026-09-20)


### Bug Fixes

* **db:** make migration 00032 safe with foreign keys ([d377a1b](https://github.com/s3ntin3l8/branchdam/commit/d377a1b54baf38e633ea2be59ee0055df44b9025))

## [0.24.0](https://github.com/s3ntin3l8/branchdam/compare/v0.23.0...v0.24.0) (2026-09-20)


### Features

* **auth:** admin PATs + bootstrap mechanism ([#468](https://github.com/s3ntin3l8/branchdam/issues/468)) ([fa041ac](https://github.com/s3ntin3l8/branchdam/commit/fa041ac4c546e2a6d999a6f38197d9b43cf5d74d))
* **auth:** let agent routes run with only Companion Pairing wired ([7a5d11c](https://github.com/s3ntin3l8/branchdam/commit/7a5d11c50783608277074ecfe71a0e25a9d473b2))
* **auth:** per-device HMAC signing via pairing.KeyLookupResult ([#466](https://github.com/s3ntin3l8/branchdam/issues/466)) ([7254665](https://github.com/s3ntin3l8/branchdam/commit/72546657a899e51ed5770cdc63397820501fe061))
* remove agent.apiKey and env-bootstrap shared-secret (PR F, [#453](https://github.com/s3ntin3l8/branchdam/issues/453)) ([#469](https://github.com/s3ntin3l8/branchdam/issues/469)) ([2add58a](https://github.com/s3ntin3l8/branchdam/commit/2add58a59dc4967e4b167d48a666c227a29b757b))


### Bug Fixes

* **resolve:** protect aliased unresolved edges ([#470](https://github.com/s3ntin3l8/branchdam/issues/470)) ([c45fd3e](https://github.com/s3ntin3l8/branchdam/commit/c45fd3e516c9e10a1e70afd16a9b661c02b03203))

## [0.23.0](https://github.com/s3ntin3l8/branchdam/compare/v0.22.0...v0.23.0) (2026-09-18)


### Features

* implement trash asset with TRASHED lifecycle state ([#462](https://github.com/s3ntin3l8/branchdam/issues/462)) ([9a974e6](https://github.com/s3ntin3l8/branchdam/commit/9a974e67d70577fc33f67709e006c781271469c3))

## [0.22.0](https://github.com/s3ntin3l8/branchdam/compare/v0.21.0...v0.22.0) (2026-09-18)


### Features

* **agent:** add transactional Resolve snapshot API ([#447](https://github.com/s3ntin3l8/branchdam/issues/447)) ([11906bb](https://github.com/s3ntin3l8/branchdam/commit/11906bbc3b20984efd41d1dc64252c6df0e4fc92))
* **agent:** EVENT_VIRTUAL_NODE_CREATED handler for integration project nodes ([854f008](https://github.com/s3ntin3l8/branchdam/commit/854f008c4f7fee7518aeaade773ec2bfce3222a0))
* **agent:** EVENT_VIRTUAL_NODE_CREATED handler for integration project nodes ([22aa8de](https://github.com/s3ntin3l8/branchdam/commit/22aa8de35a032b91823b6d4adfefb34154d90440))
* **auth:** admin user-management endpoints and UI ([#458](https://github.com/s3ntin3l8/branchdam/issues/458)) ([c01ceaa](https://github.com/s3ntin3l8/branchdam/commit/c01ceaa142b654ef306f73647c1daf25c09fedee))
* **auth:** email-based password reset link delivery ([#414](https://github.com/s3ntin3l8/branchdam/issues/414)) ([#460](https://github.com/s3ntin3l8/branchdam/issues/460)) ([599b4b2](https://github.com/s3ntin3l8/branchdam/commit/599b4b203f7abad98a4e9cffe9834bda646789f1))
* **auth:** TOTP-based MFA for local users ([#410](https://github.com/s3ntin3l8/branchdam/issues/410)) ([#459](https://github.com/s3ntin3l8/branchdam/issues/459)) ([4746734](https://github.com/s3ntin3l8/branchdam/commit/4746734933223723e5b5388481d87322cafe4d55))
* **settings:** clarify and harden the shared agent secret ([#454](https://github.com/s3ntin3l8/branchdam/issues/454)) ([19f7d3d](https://github.com/s3ntin3l8/branchdam/commit/19f7d3d8e7c4d94df5869c1ba073230cc4c6b01c))
* **web:** archive assets from the asset list, per-row and batch ([#456](https://github.com/s3ntin3l8/branchdam/issues/456)) ([1e2c2ca](https://github.com/s3ntin3l8/branchdam/commit/1e2c2ca3c108b149a4ceadd0f3c1cb92f831322f))


### Bug Fixes

* **agent:** address Hermes review: IsVirtual guard, ProjectType validation, EvidenceJSON, docs ([fdeaaf6](https://github.com/s3ntin3l8/branchdam/commit/fdeaaf6c47a286cb37d567bcb4a226dc1cb9c0e6))
* **agent:** address Hermes round-2 review: evidence persistence, projectType relax, down migration fix ([2c9cf1f](https://github.com/s3ntin3l8/branchdam/commit/2c9cf1f29e3c9e45c168836acb0e8d3b60041b1d))
* **agent:** address Hermes round-3: rootPath coupling, dead isFatal, evidence source ([0f4606f](https://github.com/s3ntin3l8/branchdam/commit/0f4606f6fca6bd72cfb2e36f0ab24e5ce98dac5e))
* **agent:** address Hermes round-4: route enum, evidence on reuse, ARCHIVED filter ([9833a51](https://github.com/s3ntin3l8/branchdam/commit/9833a5143f366a9411d145315f902b30c929b2f9))
* **agent:** address Hermes round-5: index columns, source comment, legacy-unscoped reuse ([9a86af2](https://github.com/s3ntin3l8/branchdam/commit/9a86af2bcbe5625a4281dcb95b7a504cc6e634a9))
* **agent:** enforce per-agent path scoping on file_path collision ([b377c10](https://github.com/s3ntin3l8/branchdam/commit/b377c103cc924464b424b0bacda9734d7d51e595))
* **agent:** remove dead ErrInvalidProjectType sentinel and doc entry ([5fc3bca](https://github.com/s3ntin3l8/branchdam/commit/5fc3bcaf92a5c86b6c5811e38ed09592fee9fb5a))
* **attribution:** populate uploaded_by_user_id for paired-agent uploads ([#455](https://github.com/s3ntin3l8/branchdam/issues/455)) ([071ebbe](https://github.com/s3ntin3l8/branchdam/commit/071ebbe30e3dd0a42dcc8268fd19154d4da3310f))
* **auth:** resolve attribution and is_admin for local-auth sessions ([#461](https://github.com/s3ntin3l8/branchdam/issues/461)) ([974adb2](https://github.com/s3ntin3l8/branchdam/commit/974adb21510038699c805b3c0cd4e6f1e444254e))


### Performance Improvements

* **agent:** batch Resolve snapshot reconciliation lookups ([c1701af](https://github.com/s3ntin3l8/branchdam/commit/c1701af5f93919b6a4c95f5ae842ed84af747c63))

## [0.21.0](https://github.com/s3ntin3l8/branchdam/compare/v0.20.0...v0.21.0) (2026-09-11)


### Features

* **api:** add eventUuid transport idempotency to agent events endpoint ([#441](https://github.com/s3ntin3l8/branchdam/issues/441)) ([cf9c2f9](https://github.com/s3ntin3l8/branchdam/commit/cf9c2f9f6ca2b753daa6e633f87085de00d6efeb))
* **httpapi,web:** high-res media streaming endpoint and asset detail preview player ([#442](https://github.com/s3ntin3l8/branchdam/issues/442)) ([d2be5e5](https://github.com/s3ntin3l8/branchdam/commit/d2be5e5ca18bfc0f2778ce87382a5584e14bf67d))
* **metadata:** automated metadata inheritance on confirmed and auto-accepted edges ([#434](https://github.com/s3ntin3l8/branchdam/issues/434)) ([5435153](https://github.com/s3ntin3l8/branchdam/commit/5435153249c00b1e20d4ced9993876a735510031))
* **pipeline:** harden graph engine with reverse lineage rescan, scan cancellation, and watcher telemetry ([#437](https://github.com/s3ntin3l8/branchdam/issues/437)) ([502abb1](https://github.com/s3ntin3l8/branchdam/commit/502abb1391de41b243b82ae9f69355f5cf822cda))
* **users:** add admin user management page and provisioning endpoints ([#436](https://github.com/s3ntin3l8/branchdam/issues/436)) ([640565c](https://github.com/s3ntin3l8/branchdam/commit/640565c29f1eb0304c9e4228e04820bcbeed4e50))
* **web:** audit queue batch actions, asset soft-delete, metadata inspector, and audit log page ([#435](https://github.com/s3ntin3l8/branchdam/issues/435)) ([4bf2cc9](https://github.com/s3ntin3l8/branchdam/commit/4bf2cc96b60b4eb97849fbce228ab6eff8b95e9a))


### Bug Fixes

* exclude bot-authored PRs by author, not actor; correct guard comment ([#431](https://github.com/s3ntin3l8/branchdam/issues/431)) ([dae0c3b](https://github.com/s3ntin3l8/branchdam/commit/dae0c3b24fb29a22aed2661eb3d4d235c464f6c5))

## [0.20.0](https://github.com/s3ntin3l8/branchdam/compare/v0.19.0...v0.20.0) (2026-09-09)


### Features

* 'My uploads' filter + uploaded_by on asset DTO ([1d17fa2](https://github.com/s3ntin3l8/branchdam/commit/1d17fa2a7c1dfac3e5a5427ff1a2df193e5d1ff9))
* /api/v1/audit + /api/v1/users routes + scan attribution ([2c01abb](https://github.com/s3ntin3l8/branchdam/commit/2c01abbcce60160bd660bda1dfd9c088c7cf9755))
* actor_audit writes on settings/restart/storage-location/prune/scan ([7e4a889](https://github.com/s3ntin3l8/branchdam/commit/7e4a889acd0287d05f3808157f0fef94e2e16409))
* docs/multi-user-attribution.md + /api/v1/me attribution tests ([7a90784](https://github.com/s3ntin3l8/branchdam/commit/7a90784e2793de98bb0aa0cfc1006a5b1112b07b))
* internal/audit actor_audit service + Principal.KindSystem ([ca1cabe](https://github.com/s3ntin3l8/branchdam/commit/ca1cabe94e40cb71b81390c43bb7a6116c8a4e90))
* internal/users attribution service + Principal.ExternalUID ([29379a7](https://github.com/s3ntin3l8/branchdam/commit/29379a78fb1328197bc507ae16356d0a5c70b27d))
* multi-user attribution schema + queries (post [#413](https://github.com/s3ntin3l8/branchdam/issues/413) rebase) ([a50b71c](https://github.com/s3ntin3l8/branchdam/commit/a50b71cb5839cdb98b83d731c96d4bcbfba21254))
* **multi-user-attribution:** first-class user attribution ([359ae14](https://github.com/s3ntin3l8/branchdam/commit/359ae1418c74b9a9fc19da3826103bb5ab26f0d1))
* pairing owner_user_id inheritance ([71375f4](https://github.com/s3ntin3l8/branchdam/commit/71375f4300ab5fd8a9dc6879e82382fd53301ea9))
* SPA 'My uploads' filter + 'Uploaded by' column + /api/v1/me attributionUserId ([4a0d0ab](https://github.com/s3ntin3l8/branchdam/commit/4a0d0aba13e10b19ee539c708e593aaf3d1b3d0f))


### Bug Fixes

* **attribution:** populate uploaded_by_user_id in agent/upload paths ([e429172](https://github.com/s3ntin3l8/branchdam/commit/e429172412879379df0aab6d6f05e5dd9c8ed071))
* **security:** address Hermes review -- admin gate audit/users + populate uploaded_by_user_id ([1eeb2f7](https://github.com/s3ntin3l8/branchdam/commit/1eeb2f73e9556e4cfccbe17f4fe35e0a7d59ba3c))
* **security:** JSON injection in login audit + align page size caps ([23abbd9](https://github.com/s3ntin3l8/branchdam/commit/23abbd901ca5eb056b53dcd11c252e91ac16ca0b))

## [0.19.0](https://github.com/s3ntin3l8/branchdam/compare/v0.18.0...v0.19.0) (2026-09-08)


### Features

* **pipeline,web:** clarify WATCH job lifecycle states and prune stale records ([#420](https://github.com/s3ntin3l8/branchdam/issues/420)) ([8f990af](https://github.com/s3ntin3l8/branchdam/commit/8f990af8f0e053b81d4641f5729aaf67abd3debb))
* **storage:** support virtual staging locations and remove dummy mount ([#423](https://github.com/s3ntin3l8/branchdam/issues/423)) ([8208ba4](https://github.com/s3ntin3l8/branchdam/commit/8208ba4f10249a065ece0cf51d853b9c94a8ed0a))


### Bug Fixes

* **upload:** restrict ingest uploads to TIER3_MASTER_ARCHIVE storage locations ([#419](https://github.com/s3ntin3l8/branchdam/issues/419)) ([fed0353](https://github.com/s3ntin3l8/branchdam/commit/fed0353d6085339fb6db9f1e3cfa3ba8b23741e4))
* **web:** fix settings appearance scroll and active highlight ([#424](https://github.com/s3ntin3l8/branchdam/issues/424)) ([a5f490c](https://github.com/s3ntin3l8/branchdam/commit/a5f490cd52ca0aedede517d2cbc9cb510312845f))
* **web:** standardize page heading typography ([#422](https://github.com/s3ntin3l8/branchdam/issues/422)) ([d663b59](https://github.com/s3ntin3l8/branchdam/commit/d663b59fd0edb97485b2ddb4c8e7b4efbaf95843))

## [0.18.0](https://github.com/s3ntin3l8/branchdam/compare/v0.17.0...v0.18.0) (2026-09-07)


### Features

* **auth:** local auth (password login) alongside forward-auth ([#407](https://github.com/s3ntin3l8/branchdam/issues/407)) ([b26f483](https://github.com/s3ntin3l8/branchdam/commit/b26f483c4472905d923f1abf88c3041506393e96))
* **auth:** password reset (admin + self-service) ([#416](https://github.com/s3ntin3l8/branchdam/issues/416)) ([29b69e2](https://github.com/s3ntin3l8/branchdam/commit/29b69e23d3c1191c7f6051a05653f480b71cbf68))


### Bug Fixes

* **db:** root-cause and fix sqlc v1.31.1's non-ASCII query corruption ([#417](https://github.com/s3ntin3l8/branchdam/issues/417)) ([cccb2c1](https://github.com/s3ntin3l8/branchdam/commit/cccb2c101bcc23eeda4d50abb6b2daa6197de318))

## [0.17.0](https://github.com/s3ntin3l8/branchdam/compare/v0.16.1...v0.17.0) (2026-09-06)


### Features

* **web:** add light/dark/system color theme + Appearance settings ([#404](https://github.com/s3ntin3l8/branchdam/issues/404)) ([fadd2d4](https://github.com/s3ntin3l8/branchdam/commit/fadd2d437f0676788c1b483a434709292255b4c8))
* **web:** replace signed-in-as footer with account menu ([#405](https://github.com/s3ntin3l8/branchdam/issues/405)) ([64cd57c](https://github.com/s3ntin3l8/branchdam/commit/64cd57cce4ed0136ad4962b250e36fc4291b20ff))

## [0.16.1](https://github.com/s3ntin3l8/branchdam/compare/v0.16.0...v0.16.1) (2026-09-06)


### Bug Fixes

* **workers:** check pool context synchronously in Submit ([#401](https://github.com/s3ntin3l8/branchdam/issues/401)) ([34eee83](https://github.com/s3ntin3l8/branchdam/commit/34eee837633e71de20ac6414aace8a5fffdda7bf))

## [0.16.0](https://github.com/s3ntin3l8/branchdam/compare/v0.15.0...v0.16.0) (2026-09-06)


### Features

* **settings:** restructure settings page with left nav and 5 categories ([#398](https://github.com/s3ntin3l8/branchdam/issues/398)) ([95e8889](https://github.com/s3ntin3l8/branchdam/commit/95e88894aabe19eec00a712e15eda145020d2102))


### Bug Fixes

* **workers:** close Submit/closeOnDone race with atomic closing flag ([5a4b49b](https://github.com/s3ntin3l8/branchdam/commit/5a4b49b78b4271b86984c235393a1460197102b2))
* **workers:** close Submit/closeOnDone race with atomic closing flag ([#399](https://github.com/s3ntin3l8/branchdam/issues/399)) ([33c6a78](https://github.com/s3ntin3l8/branchdam/commit/33c6a78512adde95564dc3d7e9aade5dc692717c))

## [0.15.0](https://github.com/s3ntin3l8/branchdam/compare/v0.14.0...v0.15.0) (2026-09-05)


### Features

* **companion:** per-device pairing keys + QR + handshake rotation ([#396](https://github.com/s3ntin3l8/branchdam/issues/396)) ([b38fb2f](https://github.com/s3ntin3l8/branchdam/commit/b38fb2f88b199751ca9191f2676caf83efd98903))

## [0.14.0](https://github.com/s3ntin3l8/branchdam/compare/v0.13.0...v0.14.0) (2026-09-04)


### Features

* **api:** GET /api/v1/agent/check-content pre-flight hash check ([#335](https://github.com/s3ntin3l8/branchdam/issues/335)) ([#340](https://github.com/s3ntin3l8/branchdam/issues/340)) ([53511b6](https://github.com/s3ntin3l8/branchdam/commit/53511b69b481fc22ef0febdd89922b20b8a26c4d))
* **api:** GET /api/v1/agent/source-status endpoint for source file dedup check ([#331](https://github.com/s3ntin3l8/branchdam/issues/331)) ([#343](https://github.com/s3ntin3l8/branchdam/issues/343)) ([968981d](https://github.com/s3ntin3l8/branchdam/commit/968981d2544c497010436801f473b0be6abf43b6))
* **auth:** server-side replay protection and HMAC-SHA256 signature validation ([#376](https://github.com/s3ntin3l8/branchdam/issues/376)) ([#395](https://github.com/s3ntin3l8/branchdam/issues/395)) ([bbba83e](https://github.com/s3ntin3l8/branchdam/commit/bbba83e349032919ed34ba36c697b5a0f587f140))
* **ingest:** strict server-side BLAKE3 content deduplication gate ([#334](https://github.com/s3ntin3l8/branchdam/issues/334)) ([#339](https://github.com/s3ntin3l8/branchdam/issues/339)) ([23f03fc](https://github.com/s3ntin3l8/branchdam/commit/23f03fc8a4d939b587c5df9689617e085e2e75fb))
* **storage:** runtime Guard reload on storage_locations change ([#332](https://github.com/s3ntin3l8/branchdam/issues/332)) ([e8fdd89](https://github.com/s3ntin3l8/branchdam/commit/e8fdd897290b483bb651b46629849c67694795a3))
* **web:** "already in library" dedup UX on file upload ([#336](https://github.com/s3ntin3l8/branchdam/issues/336)) ([#372](https://github.com/s3ntin3l8/branchdam/issues/372)) ([9932383](https://github.com/s3ntin3l8/branchdam/commit/9932383a269847a4a5841b8da1a0e935cf495b77))
* **web:** audit queue manual link node picker UI ([#359](https://github.com/s3ntin3l8/branchdam/issues/359)) ([#392](https://github.com/s3ntin3l8/branchdam/issues/392)) ([68e9db7](https://github.com/s3ntin3l8/branchdam/commit/68e9db7273818481ce62a2036f050b015aef7a83))
* **web:** sync status UI surface retryCount and exhausted state with manual retry ([#358](https://github.com/s3ntin3l8/branchdam/issues/358)) ([#393](https://github.com/s3ntin3l8/branchdam/issues/393)) ([5386069](https://github.com/s3ntin3l8/branchdam/commit/53860696937772c70601b439fe3437a230bb4eee))


### Bug Fixes

* **agent:** route drainer deletions through Guard and set INDEXED on rebase ([#351](https://github.com/s3ntin3l8/branchdam/issues/351), [#367](https://github.com/s3ntin3l8/branchdam/issues/367)) ([#391](https://github.com/s3ntin3l8/branchdam/issues/391)) ([798da44](https://github.com/s3ntin3l8/branchdam/commit/798da4448e44c02db36c1e517f2f87b602b614a4))
* **auth:** Make IsAdmin self-contained and add test coverage ([#360](https://github.com/s3ntin3l8/branchdam/issues/360)) ([#379](https://github.com/s3ntin3l8/branchdam/issues/379)) ([332e3b6](https://github.com/s3ntin3l8/branchdam/commit/332e3b6a931a92741ecf10a25e4d645320e2dbf0))
* **db:** tighten TouchMediaNode CAS to exclude ARCHIVED rows ([#347](https://github.com/s3ntin3l8/branchdam/issues/347)) ([#381](https://github.com/s3ntin3l8/branchdam/issues/381)) ([70b1cf2](https://github.com/s3ntin3l8/branchdam/commit/70b1cf20295da418fcf39984c7abc40e0cbcd3b1))
* **graph:** FilenameStemResolver proxy-swap for role-suffix proxies ([#346](https://github.com/s3ntin3l8/branchdam/issues/346)) ([#377](https://github.com/s3ntin3l8/branchdam/issues/377)) ([a1ec1ba](https://github.com/s3ntin3l8/branchdam/commit/a1ec1baf51103a10979934241915ff544cf99a27))
* **httpapi:** populate Asset DTO on deduplicated upload responses ([#373](https://github.com/s3ntin3l8/branchdam/issues/373)) ([d75a53e](https://github.com/s3ntin3l8/branchdam/commit/d75a53e15d1c0f89d075d38361bdbc1d3b40b711))
* **perf:** batch edge queries in lineage traversal and prune.Execute ([#333](https://github.com/s3ntin3l8/branchdam/issues/333)) ([1257010](https://github.com/s3ntin3l8/branchdam/commit/1257010ff6e1815f300c6e9c1aca4676d81fd74e))
* **prune:** re-verify Tier-3 ancestor mtime and size in prune.Execute ([#352](https://github.com/s3ntin3l8/branchdam/issues/352)) ([#384](https://github.com/s3ntin3l8/branchdam/issues/384)) ([2a65ab1](https://github.com/s3ntin3l8/branchdam/commit/2a65ab1ecdfdb22047055974a10351a3b2049735))
* **scan:** distinguish shutdown-cancelled from completed-with-failures ([#353](https://github.com/s3ntin3l8/branchdam/issues/353)) ([#386](https://github.com/s3ntin3l8/branchdam/issues/386)) ([561494c](https://github.com/s3ntin3l8/branchdam/commit/561494c70f5eaed8a305725faa3b5bb2f2686eb0))
* **security:** backend security hardening — origin validation, config permissions, secret expansion ([#326](https://github.com/s3ntin3l8/branchdam/issues/326)) ([778c669](https://github.com/s3ntin3l8/branchdam/commit/778c669eaf068fb953c7f81029fb7e0e496a7cd8))
* **upload:** stream multipart uploads, use typed errors, clean up dedup orphans, validate storage location ([#364](https://github.com/s3ntin3l8/branchdam/issues/364), [#368](https://github.com/s3ntin3l8/branchdam/issues/368), [#363](https://github.com/s3ntin3l8/branchdam/issues/363), [#356](https://github.com/s3ntin3l8/branchdam/issues/356)) ([#390](https://github.com/s3ntin3l8/branchdam/issues/390)) ([2b4084a](https://github.com/s3ntin3l8/branchdam/commit/2b4084a1c7b5efce53de504f81d4d3acca3df8b2))
* **watch:** Guard debouncer callback against fire-after-cancel race ([#354](https://github.com/s3ntin3l8/branchdam/issues/354)) ([#378](https://github.com/s3ntin3l8/branchdam/issues/378)) ([c1f2177](https://github.com/s3ntin3l8/branchdam/commit/c1f21776e47b28855f02014c54694aa196f05d2c))
* **web:** a11y/pagination/guards, keyset audit queue with total ([#341](https://github.com/s3ntin3l8/branchdam/issues/341)) ([06a8c8b](https://github.com/s3ntin3l8/branchdam/commit/06a8c8b2653aac85e91e8b0f7a17ec7254cda150))
* **web:** frontend UX bugs — memory leak, SSE disconnect, thumbnail fallback, re-render ([#325](https://github.com/s3ntin3l8/branchdam/issues/325)) ([9dcae37](https://github.com/s3ntin3l8/branchdam/commit/9dcae37fa3f99b1d0ec8c02f280107a2fcbd1283))
* **web:** Replace 5-char random upload-queue IDs with crypto.randomUUID() ([#350](https://github.com/s3ntin3l8/branchdam/issues/350)) ([#380](https://github.com/s3ntin3l8/branchdam/issues/380)) ([d322ee9](https://github.com/s3ntin3l8/branchdam/commit/d322ee9ae26bec5469989bb1ce33dd8e933dd9a9))
* **web:** server-side unlinked count and X-Dedup upload notice ([#348](https://github.com/s3ntin3l8/branchdam/issues/348), [#336](https://github.com/s3ntin3l8/branchdam/issues/336)) ([#388](https://github.com/s3ntin3l8/branchdam/issues/388)) ([cace7bc](https://github.com/s3ntin3l8/branchdam/commit/cace7bcaa1cf9a97e11b950a06b991bb43189ec0))
* **web:** SSE reconnect state, XHR cleanup, and thumbnail error fallback ([#349](https://github.com/s3ntin3l8/branchdam/issues/349), [#357](https://github.com/s3ntin3l8/branchdam/issues/357)) ([#383](https://github.com/s3ntin3l8/branchdam/issues/383)) ([8db7e9b](https://github.com/s3ntin3l8/branchdam/commit/8db7e9b6c2602a007987e657f7ab02e3c631f588))


### Performance Improvements

* **httpapi:** cache SSE broadcast query and batch agent node status queries ([#365](https://github.com/s3ntin3l8/branchdam/issues/365), [#366](https://github.com/s3ntin3l8/branchdam/issues/366)) ([#385](https://github.com/s3ntin3l8/branchdam/issues/385)) ([c8fc955](https://github.com/s3ntin3l8/branchdam/commit/c8fc955ecf82cca38cd2fdf5cf2ccbcbac6241a3))

## [0.13.0](https://github.com/s3ntin3l8/branchdam/compare/v0.12.0...v0.13.0) (2026-08-29)


### Features

* **ingest:** add manual web upload in UI with naming template and custom paths ([#317](https://github.com/s3ntin3l8/branchdam/issues/317)) ([2771d47](https://github.com/s3ntin3l8/branchdam/commit/2771d477bffd4f8879d1d5dbbd9d965fc689ab4b))

## [0.12.0](https://github.com/s3ntin3l8/branchdam/compare/v0.11.0...v0.12.0) (2026-08-29)


### Features

* **agent:** migrate streaming upload to POST /api/v1/agent/upload and remove staging route ([#311](https://github.com/s3ntin3l8/branchdam/issues/311)) ([7546deb](https://github.com/s3ntin3l8/branchdam/commit/7546debfd0184f4dbd172ab6e4ef88c6e615064d)), closes [#306](https://github.com/s3ntin3l8/branchdam/issues/306)
* **storage:** support writable master archive, server-evaluated naming templates, UI settings & Immich hardlinks ([#313](https://github.com/s3ntin3l8/branchdam/issues/313)) ([eb53958](https://github.com/s3ntin3l8/branchdam/commit/eb539580a2de8ae64cf24db70690e9d68e957373))
* **sync:** implement 30-day soft-delete trash buffer for EVENT_NODE_DELETED with UI settings ([#315](https://github.com/s3ntin3l8/branchdam/issues/315)) ([6acfa38](https://github.com/s3ntin3l8/branchdam/commit/6acfa3841f7e23d27a4000029a6ffe56a7278461))


### Bug Fixes

* **agent-upload:** eliminate TOCTOU race and prevent orphaned export nodes ([#314](https://github.com/s3ntin3l8/branchdam/issues/314)) ([0d7919d](https://github.com/s3ntin3l8/branchdam/commit/0d7919d46fed5f935eb79434a7d15d4e0a1793a0))

## [0.11.0](https://github.com/s3ntin3l8/branchdam/compare/v0.10.0...v0.11.0) (2026-08-29)


### Features

* **httpapi:** add resumable streaming upload endpoint (POST /api/v1/staging/upload) ([#302](https://github.com/s3ntin3l8/branchdam/issues/302)) ([7d178f9](https://github.com/s3ntin3l8/branchdam/commit/7d178f90fe34378cd216a1c4a842f8fa3e705c76))
* **sync:** wire EVENT_NODE_DELETED to purge Tier 2 Immich exports and trigger scan ([#304](https://github.com/s3ntin3l8/branchdam/issues/304)) ([d821083](https://github.com/s3ntin3l8/branchdam/commit/d82108398057dfeda1d93d3ab75d06aed928ac39)), closes [#299](https://github.com/s3ntin3l8/branchdam/issues/299)
* **telemetry:** add mobile device telemetry and Storage Health dashboard UI ([#305](https://github.com/s3ntin3l8/branchdam/issues/305)) ([9d5c8cd](https://github.com/s3ntin3l8/branchdam/commit/9d5c8cd0bec3ece6d430ca59fbaa2177e06c21c1)), closes [#300](https://github.com/s3ntin3l8/branchdam/issues/300)

## [0.10.0](https://github.com/s3ntin3l8/branchdam/compare/v0.9.1...v0.10.0) (2026-08-28)


### Features

* **brand:** add visual identity -- logo, favicon, and full brand surface ([#297](https://github.com/s3ntin3l8/branchdam/issues/297)) ([337670b](https://github.com/s3ntin3l8/branchdam/commit/337670b45fd9b39930f628b0e51d5b502c6c4120))
* **pruning:** Tier-1 scratch architecture & agent telemetry ([#266](https://github.com/s3ntin3l8/branchdam/issues/266)) ([#293](https://github.com/s3ntin3l8/branchdam/issues/293)) ([66f9d3c](https://github.com/s3ntin3l8/branchdam/commit/66f9d3cee2cc63b0fb421d9f1640e99ab15514a7))
* **settings:** make operator path rewrites configurable in UI ([#291](https://github.com/s3ntin3l8/branchdam/issues/291)) ([5ba8492](https://github.com/s3ntin3l8/branchdam/commit/5ba8492b18e8ea216017a29065b393504b8228b7))
* **telemetry:** persist agent telemetry, query endpoint, and web UI dashboard ([#294](https://github.com/s3ntin3l8/branchdam/issues/294)) ([#295](https://github.com/s3ntin3l8/branchdam/issues/295)) ([52f674e](https://github.com/s3ntin3l8/branchdam/commit/52f674e8ebaa57143169380f6be1d5f0b07368d0))

## [0.9.1](https://github.com/s3ntin3l8/branchdam/compare/v0.9.0...v0.9.1) (2026-08-28)


### Bug Fixes

* **settings:** handle nil pendingRestart and guard stringList field rendering ([#288](https://github.com/s3ntin3l8/branchdam/issues/288)) ([11396c0](https://github.com/s3ntin3l8/branchdam/commit/11396c03bd9cb19b718e9b1310fef7add0026c39))

## [0.9.0](https://github.com/s3ntin3l8/branchdam/compare/v0.8.0...v0.9.0) (2026-08-28)


### Features

* **settings:** restart-to-apply button for restart-required settings ([#284](https://github.com/s3ntin3l8/branchdam/issues/284)) ([baa203d](https://github.com/s3ntin3l8/branchdam/commit/baa203d0990965ef997932bf6a7dfef1a1c5ae9e))

## [0.8.0](https://github.com/s3ntin3l8/branchdam/compare/v0.7.0...v0.8.0) (2026-08-28)


### Features

* **settings:** add app_settings precedence resolver + encrypted secrets (Immich only) ([#273](https://github.com/s3ntin3l8/branchdam/issues/273)) ([9c86a4f](https://github.com/s3ntin3l8/branchdam/commit/9c86a4fe616b51face2f1527607a97aab8142cee))
* **settings:** add GET/PUT /api/v1/settings API ([#276](https://github.com/s3ntin3l8/branchdam/issues/276)) ([0de0ed5](https://github.com/s3ntin3l8/branchdam/commit/0de0ed5fa79ea86791e81be9fca6b0d3359eb58e))
* **settings:** editable storage-location safe fields via UI overrides ([#282](https://github.com/s3ntin3l8/branchdam/issues/282)) ([b86505f](https://github.com/s3ntin3l8/branchdam/commit/b86505f3f6e98ef1e1b5c3ae696b2a4d9d1afddb))
* **sync:** live-reload the Immich sync worker on settings changes ([#280](https://github.com/s3ntin3l8/branchdam/issues/280)) ([90e2088](https://github.com/s3ntin3l8/branchdam/commit/90e2088c2fe9172b6d19958fd74f321b0d766ff0))
* **web:** add Settings UI for GET/PUT /api/v1/settings ([#278](https://github.com/s3ntin3l8/branchdam/issues/278)) ([7e785c9](https://github.com/s3ntin3l8/branchdam/commit/7e785c9b97d712393e2387508a482c01db446ad2))

## [0.7.0](https://github.com/s3ntin3l8/branchdam/compare/v0.6.0...v0.7.0) (2026-08-22)


### Features

* **config:** add TIER0_LOCAL_STAGING storage location for agent offline ingest ([#260](https://github.com/s3ntin3l8/branchdam/issues/260)) ([#264](https://github.com/s3ntin3l8/branchdam/issues/264)) ([e8946df](https://github.com/s3ntin3l8/branchdam/commit/e8946dfc86d43a2285aaa53e5e64df6454e53810))
* **httpapi:** add POST /api/v1/agent/node-status, the first agent read endpoint ([#265](https://github.com/s3ntin3l8/branchdam/issues/265)) ([0480ec9](https://github.com/s3ntin3l8/branchdam/commit/0480ec9c585b04f9dc66d9b0bf03d31eeff69ea3))

## [0.6.0](https://github.com/s3ntin3l8/branchdam/compare/v0.5.0...v0.6.0) (2026-08-22)


### Features

* **graph:** link DJI .srt telemetry sidecars via content-sniffing ([#251](https://github.com/s3ntin3l8/branchdam/issues/251)) ([08c2859](https://github.com/s3ntin3l8/branchdam/commit/08c2859636f684b5a8eb7c7b5434193491ed1b10))
* **projectfile:** register .xmp sidecars and resolve same-stem siblings ([#249](https://github.com/s3ntin3l8/branchdam/issues/249)) ([aebf10a](https://github.com/s3ntin3l8/branchdam/commit/aebf10a654cea6dcffd527bcfc7543d1ab796662))


### Bug Fixes

* **pipeline:** drop storage_locations.name UNIQUE to allow rootPath edits ([#253](https://github.com/s3ntin3l8/branchdam/issues/253)) ([e554310](https://github.com/s3ntin3l8/branchdam/commit/e554310d72c1f00a4b8af9a443bbe55d08cbc76e))
* **prune:** re-verify Tier-3 ancestor file on disk before delete ([#246](https://github.com/s3ntin3l8/branchdam/issues/246)) ([0c3c78d](https://github.com/s3ntin3l8/branchdam/commit/0c3c78d566b645e9e9b8f99467774e4ab5401918))

## [0.5.0](https://github.com/s3ntin3l8/branchdam/compare/v0.4.0...v0.5.0) (2026-08-21)


### Features

* **agent,pipeline:** DJI .SRT single-point geotagging, plus GPS on the agent-ingest path ([#250](https://github.com/s3ntin3l8/branchdam/issues/250)) ([2967f5f](https://github.com/s3ntin3l8/branchdam/commit/2967f5f3edcd65da5485345c3be8e8dcd44d8c96))
* **pipeline,httpapi:** differential re-index option for Tier-3 locations ([#254](https://github.com/s3ntin3l8/branchdam/issues/254)) ([09d8384](https://github.com/s3ntin3l8/branchdam/commit/09d8384429348737885fb192b7b061d91e3d80bd))
* **probe:** merge sidecar .xmp metadata into RAW probe results ([#247](https://github.com/s3ntin3l8/branchdam/issues/247)) ([b9108a2](https://github.com/s3ntin3l8/branchdam/commit/b9108a2e0c913e5231628367f19ef14c6c7fc730))
* **thumbs:** video poster thumbnails via ffmpeg ([#248](https://github.com/s3ntin3l8/branchdam/issues/248)) ([abdbc29](https://github.com/s3ntin3l8/branchdam/commit/abdbc2900d0a9898a26626e11916f0f7e566c238))


### Bug Fixes

* **graph,pipeline:** DJI-style .LRF proxies link with arbitrary direction and a meaningless label ([#244](https://github.com/s3ntin3l8/branchdam/issues/244)) ([e3abb92](https://github.com/s3ntin3l8/branchdam/commit/e3abb92f068e4df49093034603f2488b2eb3e03a))
* **pipeline,httpapi:** cacheTtlHours/watch/sweep silently orphan on a rootPath edit ([#252](https://github.com/s3ntin3l8/branchdam/issues/252)) ([779278a](https://github.com/s3ntin3l8/branchdam/commit/779278a61bdbeede05083b8b434c39c092eb0d34))
* **pipeline:** empty Tier-3 mount marks the entire archive MISSING ([#245](https://github.com/s3ntin3l8/branchdam/issues/245)) ([32b0514](https://github.com/s3ntin3l8/branchdam/commit/32b05145f9a4df6c286fc27664a0659a6acf9939))
* **thumbs,httpapi:** restoring branchdam.db without /data/thumbs leaves every node stuck READY ([#241](https://github.com/s3ntin3l8/branchdam/issues/241)) ([f1a5585](https://github.com/s3ntin3l8/branchdam/commit/f1a5585765329c2e199a4cdeb0390c0f6e261805))
* **thumbs:** ListPendingThumbnails has no tier filter ([#243](https://github.com/s3ntin3l8/branchdam/issues/243)) ([eea3909](https://github.com/s3ntin3l8/branchdam/commit/eea3909e851b770bc8e6af35c70a7e6a005ea833))

## [0.4.0](https://github.com/s3ntin3l8/branchdam/compare/v0.3.1...v0.4.0) (2026-08-21)


### Features

* **httpapi,web:** thumbnail HTTP route and SPA rendering (T4) ([#223](https://github.com/s3ntin3l8/branchdam/issues/223)) ([98a05b8](https://github.com/s3ntin3l8/branchdam/commit/98a05b803658b6c91e26101f746d588dba2f81af))
* **thumbs,config:** add the JPEG thumbnail cache package and its config ([#220](https://github.com/s3ntin3l8/branchdam/issues/220)) ([fe02eb5](https://github.com/s3ntin3l8/branchdam/commit/fe02eb53ee80cc6f74cc7a19798d53cdabfe125f))
* **thumbs,db,httpapi:** thumbnail state tracking and background worker (T3) ([#222](https://github.com/s3ntin3l8/branchdam/issues/222)) ([0a14e98](https://github.com/s3ntin3l8/branchdam/commit/0a14e98258efc9db1b772168b98f4455ce39ad9e))

## [0.3.1](https://github.com/s3ntin3l8/branchdam/compare/v0.3.0...v0.3.1) (2026-08-21)


### Bug Fixes

* **graph:** gate index-suffix filename_stem matches below auto-accept ([#214](https://github.com/s3ntin3l8/branchdam/issues/214)) ([847329f](https://github.com/s3ntin3l8/branchdam/commit/847329f2ae818c3806639819ec3cf403aa582d36))
* **httpapi:** handleCreateEdge doesn't refuse a manual edge targeting a project-file node ([#210](https://github.com/s3ntin3l8/branchdam/issues/210)) ([26f48fc](https://github.com/s3ntin3l8/branchdam/commit/26f48fcad3009ebe004fcb8f06ca2258ed77362b))
* **httpapi:** sanitize request path before logging (CodeQL go/log-injection) ([#215](https://github.com/s3ntin3l8/branchdam/issues/215)) ([036e89d](https://github.com/s3ntin3l8/branchdam/commit/036e89d278cc31d518a753e2da920161a1ac1ed5))
* **pipeline,graph:** re-promote captured_at_unix on touch/rebase ([#204](https://github.com/s3ntin3l8/branchdam/issues/204)) ([#217](https://github.com/s3ntin3l8/branchdam/issues/217)) ([1809c16](https://github.com/s3ntin3l8/branchdam/commit/1809c16b2a686468358101328b85b41eb66e7204))
* **web:** SSE progress nudges don't refresh a mounted asset detail/graph/lineage view ([#212](https://github.com/s3ntin3l8/branchdam/issues/212)) ([5139009](https://github.com/s3ntin3l8/branchdam/commit/51390094f99125f2cc33c44e6f7b3d726f844cbb))


### Performance Improvements

* **httpapi:** parallelize per-location statfs probes in handleStorageHealth ([#213](https://github.com/s3ntin3l8/branchdam/issues/213)) ([949125b](https://github.com/s3ntin3l8/branchdam/commit/949125be7244d20efe4c3342860c5811363b1639))

## [0.3.0](https://github.com/s3ntin3l8/branchdam/compare/v0.2.0...v0.3.0) (2026-08-20)


### Features

* **agent-api:** complete agent-server contract, event drainer, and protocol ADR ([#27](https://github.com/s3ntin3l8/branchdam/issues/27), [#57](https://github.com/s3ntin3l8/branchdam/issues/57), [#58](https://github.com/s3ntin3l8/branchdam/issues/58), [#59](https://github.com/s3ntin3l8/branchdam/issues/59)) ([#136](https://github.com/s3ntin3l8/branchdam/issues/136)) ([0b479fa](https://github.com/s3ntin3l8/branchdam/commit/0b479fadc4f96ba0d7fcdab5b0238f1f844acf40))
* **agent:** allow LOCAL_STAGING -&gt; CENTRAL_TIER3 rebase when the file already exists ([#178](https://github.com/s3ntin3l8/branchdam/issues/178)) ([b795ff7](https://github.com/s3ntin3l8/branchdam/commit/b795ff76c70f696c500a0443654d64bc3e56e2be))
* **agent:** persist event_queue retry_count and add backoff on empty drain passes ([#147](https://github.com/s3ntin3l8/branchdam/issues/147)) ([#152](https://github.com/s3ntin3l8/branchdam/issues/152)) ([a0f35d6](https://github.com/s3ntin3l8/branchdam/commit/a0f35d6946ad7abdf830091c519a557955f0f064))
* **agent:** wire the event_queue drainer into cmd/branchdam/main.go ([#189](https://github.com/s3ntin3l8/branchdam/issues/189)) ([7143479](https://github.com/s3ntin3l8/branchdam/commit/7143479aa4fbf15646ba82c74311564d47829e45))
* **api,web:** operator path rewrites REST API & UI configuration ([#101](https://github.com/s3ntin3l8/branchdam/issues/101)) ([#110](https://github.com/s3ntin3l8/branchdam/issues/110)) ([90a34bb](https://github.com/s3ntin3l8/branchdam/commit/90a34bb37e51fd79d1fc757c772ff0bcb0096b89))
* **api,web:** storage health — tier capacity and queue gauges ([#51](https://github.com/s3ntin3l8/branchdam/issues/51)) ([#117](https://github.com/s3ntin3l8/branchdam/issues/117)) ([3229733](https://github.com/s3ntin3l8/branchdam/commit/32297331e5af9bd94d6bcdbcf44cb618ade7e54c))
* **api,web:** sync status + manual PUSH_FAILED re-trigger ([#156](https://github.com/s3ntin3l8/branchdam/issues/156)) ([#170](https://github.com/s3ntin3l8/branchdam/issues/170)) ([40ec517](https://github.com/s3ntin3l8/branchdam/commit/40ec517399ca0fb1964b01e5a2e2e751392fafed))
* **api:** bounded multi-hop lineage traversal ([#48](https://github.com/s3ntin3l8/branchdam/issues/48)) ([#113](https://github.com/s3ntin3l8/branchdam/issues/113)) ([4699c13](https://github.com/s3ntin3l8/branchdam/commit/4699c13fface8fa04d6aaeb79034d9e1831f0175))
* **api:** GET /api/v1/storage-locations for the ingest picker ([#35](https://github.com/s3ntin3l8/branchdam/issues/35)) ([08abf49](https://github.com/s3ntin3l8/branchdam/commit/08abf49004f1ac47de790a72d33b423eb82bf4e2))
* **auth:** group-based authorization middleware ([#37](https://github.com/s3ntin3l8/branchdam/issues/37)) ([099b77b](https://github.com/s3ntin3l8/branchdam/commit/099b77b3599267f981cacb5177803c002b5a90aa))
* **auth:** group-based authorization middleware ([#37](https://github.com/s3ntin3l8/branchdam/issues/37)) ([c894366](https://github.com/s3ntin3l8/branchdam/commit/c8943665afa7eb2917611872fc4ad1b866714d5e))
* **config:** per-location watch opt-in for continuous ingest ([#32](https://github.com/s3ntin3l8/branchdam/issues/32)) ([0944a87](https://github.com/s3ntin3l8/branchdam/commit/0944a877cddf49d5a5dc27efb89e29f6bcb16ced))
* **db,sync:** bound remote_sync_state retries with a retry_count column ([#182](https://github.com/s3ntin3l8/branchdam/issues/182)) ([#200](https://github.com/s3ntin3l8/branchdam/issues/200)) ([016dc2f](https://github.com/s3ntin3l8/branchdam/commit/016dc2f9795a8e4b76884d0abc5bb6f5ab9911a2))
* **db,sync:** remote_sync_state queries and the push state machine ([#53](https://github.com/s3ntin3l8/branchdam/issues/53)) ([#126](https://github.com/s3ntin3l8/branchdam/issues/126)) ([989c3bd](https://github.com/s3ntin3l8/branchdam/commit/989c3bdd2c31e027b60fcf736b462d352d05d64a))
* **db:** add MarkUnseenNodesMissing set-based sweep query (phase 1 [#31](https://github.com/s3ntin3l8/branchdam/issues/31)) ([72b30c4](https://github.com/s3ntin3l8/branchdam/commit/72b30c481575a9e544099203c5bb18dc0ddc1180))
* **db:** migration 00002 — promote camera_serial/lens_model, index captured_at_unix ([#39](https://github.com/s3ntin3l8/branchdam/issues/39)) ([#78](https://github.com/s3ntin3l8/branchdam/issues/78)) ([7adbc89](https://github.com/s3ntin3l8/branchdam/commit/7adbc89e693380d592d120069e3754937f634fce))
* **db:** node_metadata insert/list queries for EXIF overflow ([#33](https://github.com/s3ntin3l8/branchdam/issues/33)) ([dbf1876](https://github.com/s3ntin3l8/branchdam/commit/dbf18769d8cce975d23f0222bd987ea59254c9c9))
* **db:** prune node_metadata for archived nodes ([#89](https://github.com/s3ntin3l8/branchdam/issues/89)) ([#129](https://github.com/s3ntin3l8/branchdam/issues/129)) ([be8a85b](https://github.com/s3ntin3l8/branchdam/commit/be8a85bb9881cf2c449961ad208963b108b57bf2))
* **graph:** .dam.json manifest ingestion → Tier-1 edges at confidence 1.00 ([#45](https://github.com/s3ntin3l8/branchdam/issues/45)) ([#84](https://github.com/s3ntin3l8/branchdam/issues/84)) ([0996a47](https://github.com/s3ntin3l8/branchdam/commit/0996a479d49276795783fced951de44cb22e2475))
* **graph:** .drp archive introspection (unzip in memory, parse project.xml) ([#46](https://github.com/s3ntin3l8/branchdam/issues/46)) ([#94](https://github.com/s3ntin3l8/branchdam/issues/94)) ([a030f97](https://github.com/s3ntin3l8/branchdam/commit/a030f97cc317c5db81f5004527e6d1de8d1c1232))
* **graph:** .fcpxml and .edl parsers ([#47](https://github.com/s3ntin3l8/branchdam/issues/47)) ([#95](https://github.com/s3ntin3l8/branchdam/issues/95)) ([f263eec](https://github.com/s3ntin3l8/branchdam/commit/f263eecee76e0976be7fb6f099ccd9a3b3507798))
* **graph:** Adobe Premiere Pro (.prproj) project file parser ([#100](https://github.com/s3ntin3l8/branchdam/issues/100)) ([#109](https://github.com/s3ntin3l8/branchdam/issues/109)) ([dcc67e0](https://github.com/s3ntin3l8/branchdam/commit/dcc67e0d241fc16d9cd8459ff813e5ec6f377afa))
* **graph:** extend Node/Lookup for spatial-temporal candidate lookup ([#42](https://github.com/s3ntin3l8/branchdam/issues/42)) ([#81](https://github.com/s3ntin3l8/branchdam/issues/81)) ([a346bad](https://github.com/s3ntin3l8/branchdam/commit/a346badf3870ef109c2bc4c4df266e4802eec888))
* **graph:** Tier-3 heuristic resolver (serial + lens + ±2s + Hamming &lt;= 10) ([#43](https://github.com/s3ntin3l8/branchdam/issues/43)) ([#82](https://github.com/s3ntin3l8/branchdam/issues/82)) ([b1b5540](https://github.com/s3ntin3l8/branchdam/commit/b1b5540bb0a45bdd43ab51faea68f56b48cf36fa))
* **httpapi,pipeline:** reject a duplicate concurrent FULL_SCAN for the same storage location ([#179](https://github.com/s3ntin3l8/branchdam/issues/179)) ([3037ee0](https://github.com/s3ntin3l8/branchdam/commit/3037ee032f47b835f3c07a7b0cf524a49a953152))
* **httpapi,sync:** surface retry_count and log when a row permanently exhausts its retry bound ([#207](https://github.com/s3ntin3l8/branchdam/issues/207)) ([a64101c](https://github.com/s3ntin3l8/branchdam/commit/a64101c58cece06fb26b25a1070e046a324fb6d2))
* **httpapi:** gate mutating routes and the OpenAPI surface on role ([#38](https://github.com/s3ntin3l8/branchdam/issues/38)) ([3e04929](https://github.com/s3ntin3l8/branchdam/commit/3e04929e57b9d5c99e96c3d0a01699bb551ec6e8))
* **httpapi:** gate mutating routes and the OpenAPI surface on role ([#38](https://github.com/s3ntin3l8/branchdam/issues/38)) ([5d41236](https://github.com/s3ntin3l8/branchdam/commit/5d41236cbda08225151e5f3d005efa756861317c))
* **immich:** external-library scan trigger and sync tracking ([#55](https://github.com/s3ntin3l8/branchdam/issues/55)) ([#145](https://github.com/s3ntin3l8/branchdam/issues/145)) ([de2df09](https://github.com/s3ntin3l8/branchdam/commit/de2df095c40a19671abb4438d8541959909bf55b))
* **indexer,pipeline:** low-priority differential mtime sweeper for SMB/NFS ([#161](https://github.com/s3ntin3l8/branchdam/issues/161)) ([8d1b8ea](https://github.com/s3ntin3l8/branchdam/commit/8d1b8ea31caf213425025f57cfaba6becfbc04f8))
* **indexer:** surface file removals via Watch's onRemove callback ([#32](https://github.com/s3ntin3l8/branchdam/issues/32)) ([e359f71](https://github.com/s3ntin3l8/branchdam/commit/e359f715ab3fb80ea6a70cbb8a156cdfbd9f941a))
* **metadata:** EXIF/XMP inheritance from parent to child ([#54](https://github.com/s3ntin3l8/branchdam/issues/54)) ([#135](https://github.com/s3ntin3l8/branchdam/issues/135)) ([1de2d9d](https://github.com/s3ntin3l8/branchdam/commit/1de2d9d39d6e035a22ad56db696117d346011b8d))
* **mullion,make:** add Mullion dock/actions config and dev Make targets ([#209](https://github.com/s3ntin3l8/branchdam/issues/209)) ([ac95a3f](https://github.com/s3ntin3l8/branchdam/commit/ac95a3f33bc3ae77c6a358568883350d7bd752ab))
* **pipeline,api:** backfill child node_metadata after EXIF/XMP inheritance ([#157](https://github.com/s3ntin3l8/branchdam/issues/157)) ([#172](https://github.com/s3ntin3l8/branchdam/issues/172)) ([aa47825](https://github.com/s3ntin3l8/branchdam/commit/aa4782550c178c49a5270ec22dc6f22ecaff80d2))
* **pipeline:** compute and persist phash, including RAW via embedded preview ([#40](https://github.com/s3ntin3l8/branchdam/issues/40)) ([#79](https://github.com/s3ntin3l8/branchdam/issues/79)) ([20613a4](https://github.com/s3ntin3l8/branchdam/commit/20613a45e620cce0ca420ceb62e07b750840ca72))
* **pipeline:** persist EXIF metadata into node_metadata inside Commit ([#33](https://github.com/s3ntin3l8/branchdam/issues/33)) ([a78712f](https://github.com/s3ntin3l8/branchdam/commit/a78712fc021f2e03523ea6c476f8477fde04bc57))
* **pipeline:** persist ffprobe structured metadata inside Commit ([#34](https://github.com/s3ntin3l8/branchdam/issues/34)) ([4f4d29f](https://github.com/s3ntin3l8/branchdam/commit/4f4d29f2bc6dcc55644913af0e77e86fe779c974))
* **pipeline:** persist ffprobe video-stream metadata ([#34](https://github.com/s3ntin3l8/branchdam/issues/34)) ([73776e4](https://github.com/s3ntin3l8/branchdam/commit/73776e48b1aaffc828d6c2ad99fc1ecf09cef17e))
* **pipeline:** persist full EXIF payload into node_metadata ([#33](https://github.com/s3ntin3l8/branchdam/issues/33)) ([1fabac9](https://github.com/s3ntin3l8/branchdam/commit/1fabac9937d865cd8df5640b5e66a9dea58345bf))
* **pipeline:** processFile populates the full typed EXIF payload ([#33](https://github.com/s3ntin3l8/branchdam/issues/33)) ([b72158e](https://github.com/s3ntin3l8/branchdam/commit/b72158e65080a1a062c8bbf73fe02bd60ef7acec))
* **pipeline:** processFile runs FFProbe under the bounded exifTimeout ([#34](https://github.com/s3ntin3l8/branchdam/issues/34)) ([85e47d9](https://github.com/s3ntin3l8/branchdam/commit/85e47d944e31e3f0daacceb294c0481dc31fb724))
* **pipeline:** reconcile orphaned RUNNING scan_jobs rows at startup ([c5f4b0a](https://github.com/s3ntin3l8/branchdam/commit/c5f4b0a0d6a92f885918d2896482462a514ddbe5))
* **pipeline:** record a shutdown-interrupted scan as CANCELLED, not COMPLETED ([22d6342](https://github.com/s3ntin3l8/branchdam/commit/22d6342bc203ba6ec8d7a65c81d9fd06ad3ae01e))
* **pipeline:** Result gains FFProbe field + closed video-extension gate ([#34](https://github.com/s3ntin3l8/branchdam/issues/34)) ([fcb52fe](https://github.com/s3ntin3l8/branchdam/commit/fcb52fe8af4420d2d4618002ad5e7606efef1a3e))
* **pipeline:** Result gains typed EXIF fields + allowlisted Raw subset ([#33](https://github.com/s3ntin3l8/branchdam/issues/33)) ([3c00b92](https://github.com/s3ntin3l8/branchdam/commit/3c00b922395f1830004b2719e780f16ab1c8b70d))
* **pipeline:** watch-driven continuous ingest ([#32](https://github.com/s3ntin3l8/branchdam/issues/32)) ([1244f18](https://github.com/s3ntin3l8/branchdam/commit/1244f181c44b68a9eb5e1730ec0b18cf3b2e20aa))
* **pipeline:** WatcherSupervisor running indexer.Watch per location ([#32](https://github.com/s3ntin3l8/branchdam/issues/32)) ([ce2d75e](https://github.com/s3ntin3l8/branchdam/commit/ce2d75e4626deaddec7fd1dd0c96c87d0f47a631))
* **pruning:** TTL cache pruning engine gated on verified Tier-3 full_hash ([#177](https://github.com/s3ntin3l8/branchdam/issues/177)) ([17f7a73](https://github.com/s3ntin3l8/branchdam/commit/17f7a73c5c6676bc6a65f5c3551df467d9656e9a))
* **web:** audit queue side-by-side diff and manual link ([#50](https://github.com/s3ntin3l8/branchdam/issues/50)) ([#115](https://github.com/s3ntin3l8/branchdam/issues/115)) ([3d5fc6d](https://github.com/s3ntin3l8/branchdam/commit/3d5fc6d4a2118cf02b4b0f2c7f6c9dac9bfd2b20))
* **web:** ingest jobs page, camera filters, unlinked-only, pagination ([#52](https://github.com/s3ntin3l8/branchdam/issues/52)) ([#118](https://github.com/s3ntin3l8/branchdam/issues/118)) ([970f481](https://github.com/s3ntin3l8/branchdam/commit/970f48182c4f6ecf37b908bc1da4f8ed8abbf0b1))
* **web:** IngestPage scan trigger + live progress, wired into nav and router ([#35](https://github.com/s3ntin3l8/branchdam/issues/35)) ([718cdc6](https://github.com/s3ntin3l8/branchdam/commit/718cdc6011555482419551eaeddea0322e32468f))
* **web:** multi-hop canvas, spec node colours, unlinked badge ([#49](https://github.com/s3ntin3l8/branchdam/issues/49)) ([#114](https://github.com/s3ntin3l8/branchdam/issues/114)) ([0527be3](https://github.com/s3ntin3l8/branchdam/commit/0527be3247b7f7ada3713a685260ab99449efba0))
* **web:** root ErrorBoundary and Vitest ReactFlow warning suppression ([#121](https://github.com/s3ntin3l8/branchdam/issues/121)) ([974396d](https://github.com/s3ntin3l8/branchdam/commit/974396d3a8201317592540ed55ee4897f7c8cbfc))
* **web:** scan trigger and live progress UI ([#35](https://github.com/s3ntin3l8/branchdam/issues/35)) ([20625b0](https://github.com/s3ntin3l8/branchdam/commit/20625b0ae2e3af15235ea03aef0b6f9cc2324fdc))
* **web:** storage-locations client + useStorageLocations hook ([#35](https://github.com/s3ntin3l8/branchdam/issues/35)) ([5dd9bcd](https://github.com/s3ntin3l8/branchdam/commit/5dd9bcd97eacac88b137f9568b0420238e93ef88))
* **web:** wire the inherit-metadata action into AssetDetailPage ([#186](https://github.com/s3ntin3l8/branchdam/issues/186)) ([#206](https://github.com/s3ntin3l8/branchdam/issues/206)) ([75c52f8](https://github.com/s3ntin3l8/branchdam/commit/75c52f89fcb13af2802040101373684d17a2370e))


### Bug Fixes

* **agent:** drainer and rebase correctness before the worker ships ([#171](https://github.com/s3ntin3l8/branchdam/issues/171)) ([e7780b2](https://github.com/s3ntin3l8/branchdam/commit/e7780b265f3226a777c9d59a0d96bb3e11393081))
* **api:** deterministic pickWinningParent tie-break ([#160](https://github.com/s3ntin3l8/branchdam/issues/160)) ([#175](https://github.com/s3ntin3l8/branchdam/issues/175)) ([2ede759](https://github.com/s3ntin3l8/branchdam/commit/2ede75971ff134ccb0b3dd78ac9bf4a1b9948de0))
* **auth:** fail closed on a mutating request with no identity headers at all ([#190](https://github.com/s3ntin3l8/branchdam/issues/190)) ([ab0c1fe](https://github.com/s3ntin3l8/branchdam/commit/ab0c1fe511dec64a138185f0f45094244d5c98c3))
* **ci:** gate hermes auto-review to same-repo PRs, not forks ([#77](https://github.com/s3ntin3l8/branchdam/issues/77)) ([c915f9e](https://github.com/s3ntin3l8/branchdam/commit/c915f9efa7ce8a3c2fb443b306a1feb2e7b191c6))
* **cmd,sync:** join the Immich sync worker on shutdown ([#158](https://github.com/s3ntin3l8/branchdam/issues/158)) ([#173](https://github.com/s3ntin3l8/branchdam/issues/173)) ([dd78b8f](https://github.com/s3ntin3l8/branchdam/commit/dd78b8f1100a702af252d354ef8a9c173463d919))
* **graph:** stop edge upsert from aborting resolution on human-locked edges ([#128](https://github.com/s3ntin3l8/branchdam/issues/128)) ([891857e](https://github.com/s3ntin3l8/branchdam/commit/891857e8e01edac72c3901280dd91e69b291a437))
* **graph:** Tier-3 heuristic resolver requires a raw-&gt;export role before emitting a burst-frame candidate ([#187](https://github.com/s3ntin3l8/branchdam/issues/187)) ([baf52fb](https://github.com/s3ntin3l8/branchdam/commit/baf52fbf9347f17a355f5a39641d92f41475a93c))
* **httpapi,shutdown:** stop SSE from being killed by WriteTimeout, fix shutdown-error path skipping joins and DB close ([#138](https://github.com/s3ntin3l8/branchdam/issues/138)) ([f5b2295](https://github.com/s3ntin3l8/branchdam/commit/f5b22957017b149b5cbb63dd37115fd601726d21))
* **httpapi,storage:** bound Statfs with a timeout, stop a vanished mount from bricking startup ([#151](https://github.com/s3ntin3l8/branchdam/issues/151)) ([ba6eee3](https://github.com/s3ntin3l8/branchdam/commit/ba6eee30321e3ec0c9a8c1f5515c5a332a2875e2))
* **httpapi:** confirm/reject edge returns 404 for nonexistent id, recomputes graph_status ([#142](https://github.com/s3ntin3l8/branchdam/issues/142)) ([853a796](https://github.com/s3ntin3l8/branchdam/commit/853a796c56ec0c4252620268204e813c06fb1231))
* **httpapi:** fix inherit-metadata's UTC timestamp fallback and cover loadTagSet ([#184](https://github.com/s3ntin3l8/branchdam/issues/184)) ([#203](https://github.com/s3ntin3l8/branchdam/issues/203)) ([decb0d9](https://github.com/s3ntin3l8/branchdam/commit/decb0d951c022d4064fd4c8947b006440cf53b6e))
* **httpapi:** inherit-metadata refreshes node hash/mtime after write ([#180](https://github.com/s3ntin3l8/branchdam/issues/180)) ([#188](https://github.com/s3ntin3l8/branchdam/issues/188)) ([9fead32](https://github.com/s3ntin3l8/branchdam/commit/9fead324d67bd252940611762e28debdb57900b9))
* **httpapi:** restrict inherit-metadata's parent selection ([#181](https://github.com/s3ntin3l8/branchdam/issues/181)) ([#198](https://github.com/s3ntin3l8/branchdam/issues/198)) ([6306310](https://github.com/s3ntin3l8/branchdam/commit/63063100a92e92bf51adeef0eaeaa37be94909ee))
* **immich:** retry on 429 / respect Retry-After ([#159](https://github.com/s3ntin3l8/branchdam/issues/159)) ([#174](https://github.com/s3ntin3l8/branchdam/issues/174)) ([60361dd](https://github.com/s3ntin3l8/branchdam/commit/60361dd59627bf6b3cb404000a6f697d5a90922f))
* **pipeline:** advance scan progress on the batch interval and nudge SSE from the scan path ([58f7074](https://github.com/s3ntin3l8/branchdam/commit/58f707452917d0389ff16b8d62e24a62500c49f1))
* **pipeline:** bound the watcher event handoff so a burst can't pile up unbounded goroutines ([0841b66](https://github.com/s3ntin3l8/branchdam/commit/0841b667249e3631a8ce73458f37df6a0e65663b))
* **pipeline:** clarify metadata persistence contract, watch-path log ([#33](https://github.com/s3ntin3l8/branchdam/issues/33)) ([bc491de](https://github.com/s3ntin3l8/branchdam/commit/bc491ded8b58dba49b6be335e8becf7d7bd61f19))
* **pipeline:** drain results concurrently with the walk ([c767967](https://github.com/s3ntin3l8/branchdam/commit/c767967a3308e21bb5eb90ac0fc38989895c8e39)), closes [#93](https://github.com/s3ntin3l8/branchdam/issues/93)
* **pipeline:** guard MISSING sweep against failed files and strand-free finalize ([#31](https://github.com/s3ntin3l8/branchdam/issues/31)) ([94d029e](https://github.com/s3ntin3l8/branchdam/commit/94d029e9b3b88bb5fe83d3385446c1a5b5686197))
* **pipeline:** mark unseen nodes MISSING so move detection can fire ([a10c176](https://github.com/s3ntin3l8/branchdam/commit/a10c176916dba15d26838e86f99cbb24a8321988))
* **pipeline:** mark unseen nodes MISSING so move detection can fire ([#31](https://github.com/s3ntin3l8/branchdam/issues/31)) ([be2081a](https://github.com/s3ntin3l8/branchdam/commit/be2081a99c4068a937acd15fdc1784af8763ed24))
* **pipeline:** normalize video-ext gate, shared probe timeout, watch-path note ([#34](https://github.com/s3ntin3l8/branchdam/issues/34)) ([c66946d](https://github.com/s3ntin3l8/branchdam/commit/c66946dc245fc81dafb5bf9fc136ce5d7dce034c))
* **pipeline:** persist node_metadata on touched and rebased nodes, not only on insert ([e10def6](https://github.com/s3ntin3l8/branchdam/commit/e10def66fca220170c7925fcc791dbcf51ef306b)), closes [#86](https://github.com/s3ntin3l8/branchdam/issues/86)
* **pipeline:** retry project-sidecar edge resolution once at end-of-scan ([#191](https://github.com/s3ntin3l8/branchdam/issues/191)) ([746f3d5](https://github.com/s3ntin3l8/branchdam/commit/746f3d53f766c6b5e1a29cdeb42e4532fe16b3d0))
* **pipeline:** run scans beyond the request context and exclude uncertain paths from the MISSING sweep ([#31](https://github.com/s3ntin3l8/branchdam/issues/31)) ([8e53462](https://github.com/s3ntin3l8/branchdam/commit/8e534620fe3c12288e19d2260a6d5b45ccaea2e9))
* **pipeline:** serialized watch consumer, order-independent renames ([#32](https://github.com/s3ntin3l8/branchdam/issues/32)) ([680b15b](https://github.com/s3ntin3l8/branchdam/commit/680b15b10355614c0beb6d62935f4dd7e9fbf638))
* **pipeline:** stop filenameStem from collapsing camera default filenames into one auto-accepted mesh ([#134](https://github.com/s3ntin3l8/branchdam/issues/134)) ([bd0490c](https://github.com/s3ntin3l8/branchdam/commit/bd0490cb75c5f4b18bdb7086ed29834ebe138f35)), closes [#133](https://github.com/s3ntin3l8/branchdam/issues/133)
* **pipeline:** thread an edgesCreated counter through the watch path so it stops resetting to 0 ([#140](https://github.com/s3ntin3l8/branchdam/issues/140)) ([fa5e452](https://github.com/s3ntin3l8/branchdam/commit/fa5e452f3a1e756db13fdb364bd9d2879a4d5936))
* **pipeline:** thread scan start time and walk seam for the MISSING sweep (phase 1 [#31](https://github.com/s3ntin3l8/branchdam/issues/31)) ([8ea9117](https://github.com/s3ntin3l8/branchdam/commit/8ea91175edfe80177becd03b699cd3a3d11d982d))
* **pipeline:** track the runScan goroutine and join it before db.Close ([85c4ea7](https://github.com/s3ntin3l8/branchdam/commit/85c4ea74049f83e83a99ab579ef89135290b5eec)), closes [#92](https://github.com/s3ntin3l8/branchdam/issues/92)
* **pipeline:** warn on Start re-entry, nudge only on real changes, correct docs ([#32](https://github.com/s3ntin3l8/branchdam/issues/32)) ([57644ae](https://github.com/s3ntin3l8/branchdam/commit/57644aec52296f9a993337e769178c0505340129))
* **pruning:** re-verify on-disk file freshness before Guard.Remove ([#196](https://github.com/s3ntin3l8/branchdam/issues/196)) ([7c5bfb0](https://github.com/s3ntin3l8/branchdam/commit/7c5bfb09c24ff55ad467c855faa1b06c35a04aee))
* **shutdown:** skip database.Close() after a timed-out wait, unblock SSE on shutdown ([#125](https://github.com/s3ntin3l8/branchdam/issues/125)) ([2632ba1](https://github.com/s3ntin3l8/branchdam/commit/2632ba12f1ed4b531ca0b3a2357f075613f85eac))
* **sync:** make Enqueue atomic and truly idempotent for PENDING ([#131](https://github.com/s3ntin3l8/branchdam/issues/131)) ([035acd6](https://github.com/s3ntin3l8/branchdam/commit/035acd6ff3a89c01cdd188f8668e4408a3fe38c6))
* **sync:** trigger at most one Immich scan per drain tick ([#183](https://github.com/s3ntin3l8/branchdam/issues/183)) ([#202](https://github.com/s3ntin3l8/branchdam/issues/202)) ([c2e42d9](https://github.com/s3ntin3l8/branchdam/commit/c2e42d976cf8baf999d3bc04c5d538b2ed854ece))
* **web:** confirm/reject/create-edge and SSE nudges under-invalidate TanStack Query cache ([#155](https://github.com/s3ntin3l8/branchdam/issues/155)) ([482864e](https://github.com/s3ntin3l8/branchdam/commit/482864e4b9398b3fc36b75986e5051c93dc1e025))
* **web:** error-state handling for ingest queries, DTO naming, backend test hardening ([#35](https://github.com/s3ntin3l8/branchdam/issues/35)) ([166a0d9](https://github.com/s3ntin3l8/branchdam/commit/166a0d9c2594c789cba56d7cd126c9d766aa427b))
* **web:** surface mutation failures for startScan and the audit-queue actions ([#91](https://github.com/s3ntin3l8/branchdam/issues/91)) ([#120](https://github.com/s3ntin3l8/branchdam/issues/120)) ([9078740](https://github.com/s3ntin3l8/branchdam/commit/907874057065376f2834defcaf75d1d3611ba6bd))


### Performance Improvements

* **db:** add a covering index for remote_sync_state's remote+sync_status queries ([#168](https://github.com/s3ntin3l8/branchdam/issues/168)) ([a703531](https://github.com/s3ntin3l8/branchdam/commit/a70353111283ca3b762e9f1fe549949f5ac52c93))
* **pipeline:** skip rewriting unchanged node_metadata rows on touch/rebase ([08c0515](https://github.com/s3ntin3l8/branchdam/commit/08c05153c240365ef610b81ea92823d8e94ad115))

## [0.2.0](https://github.com/s3ntin3l8/branchdam/compare/v0.1.0...v0.2.0) (2026-08-12)


### Features

* **api:** Huma REST API, SSE progress, full startup wiring (PR 9) ([#9](https://github.com/s3ntin3l8/branchdam/issues/9)) ([7f29ec7](https://github.com/s3ntin3l8/branchdam/commit/7f29ec7a5f417c7e8b8126e4dc8857bce00c1760))
* **auth:** BrowserChain/AgentChain, structurally-safe header handling (PR 8) ([#8](https://github.com/s3ntin3l8/branchdam/issues/8)) ([8e6e740](https://github.com/s3ntin3l8/branchdam/commit/8e6e74023c5d3bd35db1e90af07e67a5ff035ec8))
* **db:** corrected schema, goose migrations, sqlc, dual connection pool ([#1](https://github.com/s3ntin3l8/branchdam/issues/1)) ([475ea79](https://github.com/s3ntin3l8/branchdam/commit/475ea79f7102fc112f2259a0ee7213f663bc2f6e))
* **docker:** Dockerfile, compose (PR 11) ([#13](https://github.com/s3ntin3l8/branchdam/issues/13)) ([2f1cea5](https://github.com/s3ntin3l8/branchdam/commit/2f1cea533f84c6fedc5285799b4ce8b60295b5f4))
* **graph:** Tier-2 edge resolution, cycle guard, human-review upsert (PR 7) ([#7](https://github.com/s3ntin3l8/branchdam/issues/7)) ([49d87e0](https://github.com/s3ntin3l8/branchdam/commit/49d87e04eb214e481e9b5a9b44c461dd40f8d27f))
* **hashing:** fast/full/perceptual hashing, pure functions (PR 3) ([#3](https://github.com/s3ntin3l8/branchdam/issues/3)) ([0e86e67](https://github.com/s3ntin3l8/branchdam/commit/0e86e6733da6528f184c9b58e0a6f784e9ffa564))
* **pipeline:** scan orchestration, batched writes, collision handling (PR 6) ([#6](https://github.com/s3ntin3l8/branchdam/issues/6)) ([7b0fbca](https://github.com/s3ntin3l8/branchdam/commit/7b0fbca2f4d8a6d6cd8fad9f50abcca07ca219e1))
* **probe:** exiftool/ffprobe subprocess wrappers (PR 5) ([#5](https://github.com/s3ntin3l8/branchdam/issues/5)) ([950c7ce](https://github.com/s3ntin3l8/branchdam/commit/950c7ce93c8d72cf1f7fe8f92d260357499c6e04))
* **storage:** Guard, the single write chokepoint for Tier 3 (PR 2) ([#2](https://github.com/s3ntin3l8/branchdam/issues/2)) ([346adc0](https://github.com/s3ntin3l8/branchdam/commit/346adc008ff56f22cd75d2304deb25b9b747ebdc))
* **web:** React 19 + Vite SPA ([#10](https://github.com/s3ntin3l8/branchdam/issues/10)) ([eedef90](https://github.com/s3ntin3l8/branchdam/commit/eedef901f553dc307cfe408ab91a9583fbea01e0))
* **workers,indexer:** bounded goroutine pool, directory walk, fsnotify watch (PR 4) ([#4](https://github.com/s3ntin3l8/branchdam/issues/4)) ([3116c31](https://github.com/s3ntin3l8/branchdam/commit/3116c313a735fc926f1b9c4707fe12f4ce99983d))
