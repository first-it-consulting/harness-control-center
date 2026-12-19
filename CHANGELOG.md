# Changelog

## [0.1.6](https://github.com/first-it-consulting/harness-control-center/compare/v0.1.5...v0.1.6) (2026-12-19)


### Features

* **control:** passwords and sessions that survive a restart ([3965abb](https://github.com/first-it-consulting/harness-control-center/commit/3965abb5d9ac8ffbd280b83ad5c8b95a67c350bc))
* **control:** reach the Control Center from your other devices ([#59](https://github.com/first-it-consulting/harness-control-center/issues/59)) ([e677cff](https://github.com/first-it-consulting/harness-control-center/commit/e677cffd62a8e29f0c933274aeab336000671d2f))
* **control:** switching a connection off pauses its schedules ([#70](https://github.com/first-it-consulting/harness-control-center/issues/70)) ([8743b09](https://github.com/first-it-consulting/harness-control-center/commit/8743b099ee8404d0acf26b6cdc01c604d6e40d1a))
* **egress:** refuse MCP tools a harness does not name ([fc1f35b](https://github.com/first-it-consulting/harness-control-center/commit/fc1f35b7f4395962512be23c28d87cb9bc16afed))
* **helper:** the jail takes a per-job tools.ext4 the runner staged ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **local:** the Mac runner pins its mirror, repositories and keys ([e3d55e6](https://github.com/first-it-consulting/harness-control-center/commit/e3d55e6125060950aafbd4fce586677cf8938217))
* MCP servers as a catalogue agents pick from ([#93](https://github.com/first-it-consulting/harness-control-center/issues/93)) ([dbea129](https://github.com/first-it-consulting/harness-control-center/commit/dbea12952a1493c2d3a32e332aceb49958c9d62f))
* MCP servers as a catalogue agents pick from ([#93](https://github.com/first-it-consulting/harness-control-center/issues/93)) ([dbea129](https://github.com/first-it-consulting/harness-control-center/commit/dbea12952a1493c2d3a32e332aceb49958c9d62f))
* model lists drop what the server says is not a chat model ([27f1528](https://github.com/first-it-consulting/harness-control-center/commit/27f15281242a07ce8d3024aaa6580109e6a0b0c8))
* model prices from the provider or set by you, pushed to runners without a restart ([70e152c](https://github.com/first-it-consulting/harness-control-center/commit/70e152c17a7676930579e367dd27466fbdd463cd))
* **policy:** a connection may declare its model runs in my own network ([#96](https://github.com/first-it-consulting/harness-control-center/issues/96)) ([78a3a83](https://github.com/first-it-consulting/harness-control-center/commit/78a3a832ca1b7f806ae94491876b9864bd913795))
* **policy:** explain and rate tools fetched on demand ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **policy:** risk is rated in four levels, and the model's plumbing is said ([#91](https://github.com/first-it-consulting/harness-control-center/issues/91)) ([61f466c](https://github.com/first-it-consulting/harness-control-center/commit/61f466cb94f38eab7d229179afc78ec26cf94e18))
* **policy:** the tools explanation names community as well as main ([61acbb3](https://github.com/first-it-consulting/harness-control-center/commit/61acbb3c889269e564e6860dd1b1de35d703a461))
* **runnerd:** list the tool names a runner can offer (ADR-0026) ([08bbc5a](https://github.com/first-it-consulting/harness-control-center/commit/08bbc5ac5f83f4aaf5de97cca2dd4e976b9d21ac))
* **runnerd:** the tool deny list is set from the runner's settings ([4f9bf52](https://github.com/first-it-consulting/harness-control-center/commit/4f9bf520822db09594dcf57af9b0f08c5e57de07))
* **runner:** fetch on-demand tools from community as well as main ([61acbb3](https://github.com/first-it-consulting/harness-control-center/commit/61acbb3c889269e564e6860dd1b1de35d703a461))
* **runner:** keep the verified mirror index in memory ([08bbc5a](https://github.com/first-it-consulting/harness-control-center/commit/08bbc5ac5f83f4aaf5de97cca2dd4e976b9d21ac))
* **runner:** on-demand packages are fetched, verified, and cached ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **runner:** on-demand packages ride with the job into the jail ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **runner:** plugin MCP servers offer only the named tools ([fc1f35b](https://github.com/first-it-consulting/harness-control-center/commit/fc1f35b7f4395962512be23c28d87cb9bc16afed))
* **runner:** report what the tool cache holds ([1fa3b15](https://github.com/first-it-consulting/harness-control-center/commit/1fa3b15ea50d15291c90fc16460b4917bc3d7e5c))
* **runner:** the admin can refuse a tool, and the job records what it got ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* secret sets and an Add list on the harness form ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **spec:** MCP servers can name the tools an agent may call ([fc1f35b](https://github.com/first-it-consulting/harness-control-center/commit/fc1f35b7f4395962512be23c28d87cb9bc16afed))
* supervisor bundles on the CLI, and gates that stay decided ([#63](https://github.com/first-it-consulting/harness-control-center/issues/63)) ([1c050ff](https://github.com/first-it-consulting/harness-control-center/commit/1c050ff8a7d98af03f679fe2f3af7a5dd7436331))
* the Control Center stays up for your phone ([#62](https://github.com/first-it-consulting/harness-control-center/issues/62)) ([d46c550](https://github.com/first-it-consulting/harness-control-center/commit/d46c5504613e10af09c7c62b96d5da5fde51ad7e))
* the Models list shows every model, with a switch per row, foldable groups and a reload ([70e152c](https://github.com/first-it-consulting/harness-control-center/commit/70e152c17a7676930579e367dd27466fbdd463cd))
* **tools:** cap the member count and fuzz the verifiers ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **tools:** fetch missing packages from the mirror and cache them ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **tools:** verify the mirror index and bind packages to it ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **ui:** the web UI as the mockups draw it ([#90](https://github.com/first-it-consulting/harness-control-center/issues/90)) ([daf5aa9](https://github.com/first-it-consulting/harness-control-center/commit/daf5aa9748b8d3078d472c532a135afb7ef05dbb))
* **vz:** tools on demand on the Mac ([e3d55e6](https://github.com/first-it-consulting/harness-control-center/commit/e3d55e6125060950aafbd4fce586677cf8938217))
* **web:** a phone layout like a chat app ([#61](https://github.com/first-it-consulting/harness-control-center/issues/61)) ([8bf6e7a](https://github.com/first-it-consulting/harness-control-center/commit/8bf6e7a6fda5bdb27e05bc4245f2ab1143a1c1c8))
* **web:** a sign-in page ([3965abb](https://github.com/first-it-consulting/harness-control-center/commit/3965abb5d9ac8ffbd280b83ad5c8b95a67c350bc))
* **web:** account menu popover; Sign-in becomes Password & sessions ([70e152c](https://github.com/first-it-consulting/harness-control-center/commit/70e152c17a7676930579e367dd27466fbdd463cd))
* **web:** choose the MCP tools a harness may call ([fc1f35b](https://github.com/first-it-consulting/harness-control-center/commit/fc1f35b7f4395962512be23c28d87cb9bc16afed))
* **web:** choose tools by search, not by a checkbox list ([08bbc5a](https://github.com/first-it-consulting/harness-control-center/commit/08bbc5ac5f83f4aaf5de97cca2dd4e976b9d21ac))
* **web:** hide models you do not want in the pickers ([27f1528](https://github.com/first-it-consulting/harness-control-center/commit/27f15281242a07ce8d3024aaa6580109e6a0b0c8))
* **web:** network policies become chips with a search picker ([08cb142](https://github.com/first-it-consulting/harness-control-center/commit/08cb142c6c5d6fad40115ec71a0bf493e97da028))
* **web:** offer tool sets as a way to type several names at once ([08bbc5a](https://github.com/first-it-consulting/harness-control-center/commit/08bbc5ac5f83f4aaf5de97cca2dd4e976b9d21ac))
* **web:** one list of where the agent may connect ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** remote access needs no typed names ([08cb142](https://github.com/first-it-consulting/harness-control-center/commit/08cb142c6c5d6fad40115ec71a0bf493e97da028))
* **web:** Settings &gt; Sign-in lists who is signed in ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** show the tool cache where tool maintenance was ([1fa3b15](https://github.com/first-it-consulting/harness-control-center/commit/1fa3b15ea50d15291c90fc16460b4917bc3d7e5c))
* **web:** the agents page is the one list, and it speaks agent ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the Dashboard gets its own place in the sidebar ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the runner page takes the agent form's shape ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the runs page filters by runner ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** the sandbox image says what it holds, and follows the agent ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the sidebar's dot is the agent's state, and idle says so ([70e152c](https://github.com/first-it-consulting/harness-control-center/commit/70e152c17a7676930579e367dd27466fbdd463cd))
* **web:** the supervisor is picked, not typed ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** this Mac's runner is one card, and it comes first ([08cb142](https://github.com/first-it-consulting/harness-control-center/commit/08cb142c6c5d6fad40115ec71a0bf493e97da028))
* **web:** tool sets name go and npm from community ([61acbb3](https://github.com/first-it-consulting/harness-control-center/commit/61acbb3c889269e564e6860dd1b1de35d703a461))


### Bug Fixes

* a switched-off connection stops every way to start ([08cb142](https://github.com/first-it-consulting/harness-control-center/commit/08cb142c6c5d6fad40115ec71a0bf493e97da028))
* **control:** the CSP lets the browser read the PWA manifest ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **deploy:** the mirror comment broke the installer script ([61acbb3](https://github.com/first-it-consulting/harness-control-center/commit/61acbb3c889269e564e6860dd1b1de35d703a461))
* **deps:** update go minor and patch ([#84](https://github.com/first-it-consulting/harness-control-center/issues/84)) ([d827821](https://github.com/first-it-consulting/harness-control-center/commit/d8278214383e4516bbac60766b8b6644abc166be))
* **egress:** answers that are not a tool list pass untouched ([fc1f35b](https://github.com/first-it-consulting/harness-control-center/commit/fc1f35b7f4395962512be23c28d87cb9bc16afed))
* **guest,runner:** a granted tool that did not install fails the job loudly ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **guest:** a granted tool apk did not install fails the job, named ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **images:** a plugin command's args no longer reach su ([e3d55e6](https://github.com/first-it-consulting/harness-control-center/commit/e3d55e6125060950aafbd4fce586677cf8938217))
* **images:** the base image fails a job that asked for an agent ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **local:** an upgraded Mac runner gets its tools on demand ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **local:** the Mac runner's deny list lives in the local layout ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **mcp:** an event-stream answer with lines that are no SSE field fails closed ([fc1f35b](https://github.com/first-it-consulting/harness-control-center/commit/fc1f35b7f4395962512be23c28d87cb9bc16afed))
* pairing uses the address every phone can reach ([f2241af](https://github.com/first-it-consulting/harness-control-center/commit/f2241afb5a28a5b9739614985098b3c604fbba7f))
* **runner:** a denied name denies whatever its version ([61acbb3](https://github.com/first-it-consulting/harness-control-center/commit/61acbb3c889269e564e6860dd1b1de35d703a461))
* **runner:** an on-demand tool is named in the task's packages ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **runnerd:** refuse a settings rewrite that would not parse back ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **runnerd:** the tool keys are checked like the rest ([e3d55e6](https://github.com/first-it-consulting/harness-control-center/commit/e3d55e6125060950aafbd4fce586677cf8938217))
* **runner:** the blocked-tool refusal no longer carries the runner: prefix ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **runner:** the deny list is its own file, not the tool catalog ([61acbb3](https://github.com/first-it-consulting/harness-control-center/commit/61acbb3c889269e564e6860dd1b1de35d703a461))
* **runner:** the job record carries the resolved version, not a placeholder ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **sandbox:** the tools image needs no journal ([61acbb3](https://github.com/first-it-consulting/harness-control-center/commit/61acbb3c889269e564e6860dd1b1de35d703a461))
* **spec:** the agent runtime defaults to an image that carries it ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* the agent form carries the own-network declaration; one list names home names ([70e152c](https://github.com/first-it-consulting/harness-control-center/commit/70e152c17a7676930579e367dd27466fbdd463cd))
* the answer holds only what the agent said ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* the notes example test passes on a Windows checkout ([#94](https://github.com/first-it-consulting/harness-control-center/issues/94)) ([c6b3483](https://github.com/first-it-consulting/harness-control-center/commit/c6b34830d6c4f4738a26c39b1a523aaef2c21449))
* the small truths the sessions review left behind ([#64](https://github.com/first-it-consulting/harness-control-center/issues/64)) ([6c370b2](https://github.com/first-it-consulting/harness-control-center/commit/6c370b2629a9ed915643b69fd527e7805e556694))
* the tools deny list reads "Blocked tools" everywhere ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* the web smoke expects the page the account menu renamed ([#99](https://github.com/first-it-consulting/harness-control-center/issues/99)) ([fa201bd](https://github.com/first-it-consulting/harness-control-center/commit/fa201bd553518044ccb290e24328c59e07f1ca8d))
* the Windows run keeps the pinned keys and skips the local repair ([09c0dfc](https://github.com/first-it-consulting/harness-control-center/commit/09c0dfc3c572415cf9252a373882494ecbf0ff53))
* the Windows test run passes (embed keys, CRLF pin, socket paths) ([7aa5b98](https://github.com/first-it-consulting/harness-control-center/commit/7aa5b98746654539c96510ee2bb403507fd7184e))
* **tools:** a cache entry is re-checked against the index before use ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **tools:** a mirror index may carry uppercase package names ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **tools:** a path dependency is a file, not a package ([61acbb3](https://github.com/first-it-consulting/harness-control-center/commit/61acbb3c889269e564e6860dd1b1de35d703a461))
* **tools:** bind a package to the signed index by C: and S: only ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **tools:** count the cache's bytes as int64 ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **tools:** read the index only from the members the signature covers ([#77](https://github.com/first-it-consulting/harness-control-center/issues/77)) ([0f518ef](https://github.com/first-it-consulting/harness-control-center/commit/0f518ef293d0f9ee51e9dd28ba6474a1127be1e8))
* **tools:** refuse path-shaped names and redirect off the mirror ([6895e3e](https://github.com/first-it-consulting/harness-control-center/commit/6895e3e4bab447514786ffca2fbd11cfc754edf7))
* **web:** a finished run shows a green dot in the sidebar ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **web:** a private model keeps the home-network permission on ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** an unpaired phone is offered pairing, not the password form ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** cancelling a run and denying a request ask first ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** dialog buttons stay inside the dialog ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** Home builds a Harness again, and its dialog never says undefined ([e3d55e6](https://github.com/first-it-consulting/harness-control-center/commit/e3d55e6125060950aafbd4fce586677cf8938217))
* **web:** Home choices keep their place whatever the model name ([08cb142](https://github.com/first-it-consulting/harness-control-center/commit/08cb142c6c5d6fad40115ec71a0bf493e97da028))
* **web:** Home names an agent with one dash between words ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **web:** offer only names the runner can actually install ([08bbc5a](https://github.com/first-it-consulting/harness-control-center/commit/08bbc5ac5f83f4aaf5de97cca2dd4e976b9d21ac))
* **web:** one run confirmation, shared by the form and the agent page ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** saving the runner settings takes a typed deny name ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **web:** schedules show when the last run was ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** sessions switch and show at once; runner updates wait for jobs ([#95](https://github.com/first-it-consulting/harness-control-center/issues/95)) ([3fb9ac6](https://github.com/first-it-consulting/harness-control-center/commit/3fb9ac60055a8e7214192b1deb429d61c0b3f969))
* **web:** the add-runner dialog can be cancelled ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** the app asks its own questions instead of confirm() ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** the connect list is a grid, and adding is one way ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the connections page speaks in words, not glyphs ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the environment card wears its risk badge again ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the Home confirmation closes when Start or Edit navigates ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **web:** the keep-up checkbox sits beside its words, and long codes stop shifting the page ([08cb142](https://github.com/first-it-consulting/harness-control-center/commit/08cb142c6c5d6fad40115ec71a0bf493e97da028))
* **web:** the key eye only watches what is typed ([08cb142](https://github.com/first-it-consulting/harness-control-center/commit/08cb142c6c5d6fad40115ec71a0bf493e97da028))
* **web:** the model row reads the document's own model endpoint ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the notice is a toast that survives scrolling ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **web:** the pairing page takes the code from the QR ([f2241af](https://github.com/first-it-consulting/harness-control-center/commit/f2241afb5a28a5b9739614985098b3c604fbba7f))
* **web:** the pairing QR is drawn from the paircode response ([08cb142](https://github.com/first-it-consulting/harness-control-center/commit/08cb142c6c5d6fad40115ec71a0bf493e97da028))
* **web:** the phone face answers the editor with a card, not a dead form ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** the phone face says where this Mac's runner is started ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** the phone's menu removes the device instead of logging out ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** the runner page stops pointing at a button it has not got ([1fa3b15](https://github.com/first-it-consulting/harness-control-center/commit/1fa3b15ea50d15291c90fc16460b4917bc3d7e5c))
* **web:** the runner page's title and its bad news read plainly ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the runner pages lead with the runner, not the form ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** the runs and schedules tables stack their rows on a phone ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** the sandbox image dropdown offers only images that carry an agent ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **web:** the sandbox image help no longer describes the dropped base ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **web:** the session State card converges with the header after End ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **web:** the sets dialog picks instead of listing checkboxes ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the signed-in list reads as a table, not a run-on sentence ([fe5cc37](https://github.com/first-it-consulting/harness-control-center/commit/fe5cc37f25fae78cfc9cb758e641fb1bfcf613dd))
* **web:** the tools Agents tab shows its agents, its empty state and its errors ([70e152c](https://github.com/first-it-consulting/harness-control-center/commit/70e152c17a7676930579e367dd27466fbdd463cd))
* **web:** the Tools picker shows what the sandbox installs ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **web:** the tools search comes before the sets and the installed list ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))
* **web:** the usage page's bar title is Dashboard, like its heading ([079c35c](https://github.com/first-it-consulting/harness-control-center/commit/079c35c99a1155c52a436da480da34410359f51a))
* **web:** validation errors use the form's field label, not the spec path ([4607eff](https://github.com/first-it-consulting/harness-control-center/commit/4607effed4fac10a5fca6cb319292bc4d6ebeef1))

## [0.1.5](https://github.com/first-it-consulting/harness-control-center/compare/v0.1.4...v0.1.5) (2026-12-02)


### Features

* **runner:** supervisors read and steer their agents ([#57](https://github.com/first-it-consulting/harness-control-center/issues/57)) ([c650ad7](https://github.com/first-it-consulting/harness-control-center/commit/c650ad75900cd68ac4a5cd5ea8cb775fa8cd725d))
* **spec:** agents can name a supervisor ([#56](https://github.com/first-it-consulting/harness-control-center/issues/56)) ([cbab9b7](https://github.com/first-it-consulting/harness-control-center/commit/cbab9b74a039a24e61ea1cc5b90568c401fcba37))
* supervisors (step 2) ([#58](https://github.com/first-it-consulting/harness-control-center/issues/58)) ([2f0c76e](https://github.com/first-it-consulting/harness-control-center/commit/2f0c76ee10dbeeba70c7fc1e4db0aa68398de758))


### Bug Fixes

* **web:** order agents by instant, survive a broken address ([#54](https://github.com/first-it-consulting/harness-control-center/issues/54)) ([083195f](https://github.com/first-it-consulting/harness-control-center/commit/083195f09941193fb564c0d8bfdca5551dd1d637))

## [0.1.4](https://github.com/first-it-consulting/harness-control-center/compare/v0.1.3...v0.1.4) (2026-12-02)


### Features

* live agent sessions (step 1) ([#45](https://github.com/first-it-consulting/harness-control-center/issues/45)) ([f7505f9](https://github.com/first-it-consulting/harness-control-center/commit/f7505f97c6b3796e122d32dee9f1d0273a4b086d))
* **web:** a Home page that starts an agent from one sentence ([#50](https://github.com/first-it-consulting/harness-control-center/issues/50)) ([5db5a95](https://github.com/first-it-consulting/harness-control-center/commit/5db5a9529c4ea790600d3e7f2c73920d191a0e08))
* **web:** explain every page and control ([#51](https://github.com/first-it-consulting/harness-control-center/issues/51)) ([ccec90e](https://github.com/first-it-consulting/harness-control-center/commit/ccec90e28bbb026928cf587117d75559db5de08b))
* **web:** move the navigation into a left sidebar ([#47](https://github.com/first-it-consulting/harness-control-center/issues/47)) ([5cfec99](https://github.com/first-it-consulting/harness-control-center/commit/5cfec9926b389a3d0a7d0d3eb58bc1c11bec14f4))
* **web:** one list of every agent, and a sidebar that stays short ([#49](https://github.com/first-it-consulting/harness-control-center/issues/49)) ([2dd9723](https://github.com/first-it-consulting/harness-control-center/commit/2dd97238441676c2be420806aa138561f7761fe1))
* **web:** one page per agent ([#48](https://github.com/first-it-consulting/harness-control-center/issues/48)) ([051c381](https://github.com/first-it-consulting/harness-control-center/commit/051c381f495d0320b3c1ad3e5532d82b61473977))


### Bug Fixes

* **deps:** migrate to go-yaml v4 ([#52](https://github.com/first-it-consulting/harness-control-center/issues/52)) ([d1924a5](https://github.com/first-it-consulting/harness-control-center/commit/d1924a507b6eedc910e75d975f96de097b6590d6))
* **spec:** say what is wrong with a harness file in plain words ([c5ac379](https://github.com/first-it-consulting/harness-control-center/commit/c5ac37970ba7a6538a7b687516bcb5c4f2c12384))

## [0.1.3](https://github.com/first-it-consulting/harness-control-center/compare/v0.1.2...v0.1.3) (2026-11-18)


### Features

* **guest:** programs without proxy support reach the allowed hosts ([#31](https://github.com/first-it-consulting/harness-control-center/issues/31)) ([6633c87](https://github.com/first-it-consulting/harness-control-center/commit/6633c87912466abf052af3ab4de6e73114b02456))
* hand secrets to the agent explicitly (ADR-0020) ([#30](https://github.com/first-it-consulting/harness-control-center/issues/30)) ([c998184](https://github.com/first-it-consulting/harness-control-center/commit/c99818411c0ee2b81c933bd868024e86f9cdec61))
* **spec:** small model, output and thinking limits for a harness's model ([#22](https://github.com/first-it-consulting/harness-control-center/issues/22)) ([e812056](https://github.com/first-it-consulting/harness-control-center/commit/e812056f3b1485a974b2f3c12413ba6b13d8159c))
* **web:** a Models page for endpoints and models ([#23](https://github.com/first-it-consulting/harness-control-center/issues/23)) ([787b4fb](https://github.com/first-it-consulting/harness-control-center/commit/787b4fbbd34abf77a1f7d9a9c4db9f2766795e77))
* **web:** change a runner's settings from the Control Center ([#19](https://github.com/first-it-consulting/harness-control-center/issues/19)) ([1baa6db](https://github.com/first-it-consulting/harness-control-center/commit/1baa6db9deb0cb3ae0ae4baedee40fed8e0a8852))
* **web:** change a runner's tools from its page ([#29](https://github.com/first-it-consulting/harness-control-center/issues/29)) ([3b90713](https://github.com/first-it-consulting/harness-control-center/commit/3b90713cf7b4d83b2c38801b6cb6c1272b17b4c9))
* **web:** edit a harness in a form, with YAML as a second tab ([#24](https://github.com/first-it-consulting/harness-control-center/issues/24)) ([4992dc5](https://github.com/first-it-consulting/harness-control-center/commit/4992dc5102b5e85ccc8ea085f4d819b56cd90ebf))
* **web:** keep credentials in the Control Center and copy them to runners ([#26](https://github.com/first-it-consulting/harness-control-center/issues/26)) ([2afca0d](https://github.com/first-it-consulting/harness-control-center/commit/2afca0d6537d89558f2bb97b1ae18f921dcf6185))
* **web:** model providers instead of a model list ([#27](https://github.com/first-it-consulting/harness-control-center/issues/27)) ([11b05ab](https://github.com/first-it-consulting/harness-control-center/commit/11b05abb312f62fc26e453a6fe631feef2ce3c04))
* **web:** network policies to attach to harnesses ([#28](https://github.com/first-it-consulting/harness-control-center/issues/28)) ([88b6818](https://github.com/first-it-consulting/harness-control-center/commit/88b68183d73bbdcdf2b80cd4b16c2278e791f54d))
* **web:** runner cards that open a page per runner ([#25](https://github.com/first-it-consulting/harness-control-center/issues/25)) ([10e7796](https://github.com/first-it-consulting/harness-control-center/commit/10e7796c55dfd0474efc533b2c19053550aebe10))
* **web:** secrets and variables, laid out like GitHub's page ([#32](https://github.com/first-it-consulting/harness-control-center/issues/32)) ([24e4f6b](https://github.com/first-it-consulting/harness-control-center/commit/24e4f6b3a2ac0ef760658732c868f85368686b07))
* **web:** the Models page as connections, like Open WebUI ([#33](https://github.com/first-it-consulting/harness-control-center/issues/33)) ([2fe90be](https://github.com/first-it-consulting/harness-control-center/commit/2fe90be013ea1d85cee2f43cb5a3af981d47d1ac))


### Bug Fixes

* reach runners on Macs, and restart the local runner reliably ([#37](https://github.com/first-it-consulting/harness-control-center/issues/37)) ([519c7cf](https://github.com/first-it-consulting/harness-control-center/commit/519c7cf150d5405fc0b511b197b3bbcc6266c910))
* **runner:** rebuild the image only when it changes; show catalog progress ([#20](https://github.com/first-it-consulting/harness-control-center/issues/20)) ([2b718e1](https://github.com/first-it-consulting/harness-control-center/commit/2b718e1d0a4bea7cfd9369e4fd9ef2f2b010b2e5))
* **web:** a standard eye icon and one-line auth row ([#35](https://github.com/first-it-consulting/harness-control-center/issues/35)) ([89ec4e4](https://github.com/first-it-consulting/harness-control-center/commit/89ec4e46234259fce0be241a7561001cb3130dbf))
* **web:** fixes from a UI audit ([#39](https://github.com/first-it-consulting/harness-control-center/issues/39)) ([0d29465](https://github.com/first-it-consulting/harness-control-center/commit/0d2946565acc7722ed74f2d5c3ec17cc491b1829))
* **web:** pick the model from all of the connection's models ([#38](https://github.com/first-it-consulting/harness-control-center/issues/38)) ([9372525](https://github.com/first-it-consulting/harness-control-center/commit/9372525706648392e1a8ca6d737a033c6beeabbf))
* **web:** the connections page lists connections only ([#34](https://github.com/first-it-consulting/harness-control-center/issues/34)) ([3406519](https://github.com/first-it-consulting/harness-control-center/commit/3406519383dd0ab69e8c53371360f724cc6888c9))

## [0.1.2](https://github.com/first-it-consulting/harness-control-center/compare/v0.1.1...v0.1.2) (2026-10-30)


### Features

* **web:** install a runner on a server from the Control Center ([#11](https://github.com/first-it-consulting/harness-control-center/issues/11)) ([9d3ce9c](https://github.com/first-it-consulting/harness-control-center/commit/9d3ce9c14d9e73a16201cbdc45ad255e32c5ac26))
* **web:** update a runner from the Control Center ([#14](https://github.com/first-it-consulting/harness-control-center/issues/14)) ([e69db09](https://github.com/first-it-consulting/harness-control-center/commit/e69db095062d4cc6767efde2f0a8a5c50c41f9a9))


### Bug Fixes

* **runner:** store small results on a nearly full runner ([#13](https://github.com/first-it-consulting/harness-control-center/issues/13)) ([5d5ecef](https://github.com/first-it-consulting/harness-control-center/commit/5d5ecefa6f1b0278b1758bbf90f3dd3eaa8ff94d))

## [0.1.1](https://github.com/first-it-consulting/harness-control-center/compare/v0.1.0...v0.1.1) (2026-10-27)


### Features

* **credentials:** edit the credential store, write-only (ADR-0017) ([#7](https://github.com/first-it-consulting/harness-control-center/issues/7)) ([0174a72](https://github.com/first-it-consulting/harness-control-center/commit/0174a72c3d4298cc300666ed5d664861ffdd3d50))
* **local:** hcc local up sets up agents on this Mac ([#5](https://github.com/first-it-consulting/harness-control-center/issues/5)) ([58565bb](https://github.com/first-it-consulting/harness-control-center/commit/58565bb5800598e8505a6f45adb3e5b66dcb1fc5))
* **release:** Apple Silicon build with the macOS sandbox, and its VM images ([#4](https://github.com/first-it-consulting/harness-control-center/issues/4)) ([1cca66d](https://github.com/first-it-consulting/harness-control-center/commit/1cca66def228c88a238a5e8e68d632fb33b99926))
* run agents locally on macOS with Apple's Virtualization framework ([88addbb](https://github.com/first-it-consulting/harness-control-center/commit/88addbbafda100b68aea27a6a89b73e31e79a3b6))
* **web:** a Credentials page for every runner (ADR-0017) ([#8](https://github.com/first-it-consulting/harness-control-center/issues/8)) ([fa81671](https://github.com/first-it-consulting/harness-control-center/commit/fa81671fd0cde40e81b03159a7a3133eb95e1c10))
* **web:** set up this Mac's runner with one button ([#6](https://github.com/first-it-consulting/harness-control-center/issues/6)) ([5775cda](https://github.com/first-it-consulting/harness-control-center/commit/5775cdaaf98bd300cb4be28c60256eadd1768b5d))


### Bug Fixes

* **runner:** a cron run that ends at once no longer stops its schedule ([4f5d8a3](https://github.com/first-it-consulting/harness-control-center/commit/4f5d8a3adbf09206fc94ae98818c5b1c8f20f19c))

## 0.1.0 (2026-10-26)


### Features

* **a2a:** agents call A2A agents; close MCP gate bypasses ([abc724f](https://github.com/first-it-consulting/harness-control-center/commit/abc724fca18802c00f84bde6220f7d53dcf9ef95))
* **approvals:** approval gates, decided in the CLI and web UI ([47e88bc](https://github.com/first-it-consulting/harness-control-center/commit/47e88bc7812cc16a103e037873bf7e9b6ae209b8))
* **broker:** credential broker with per-job CA ([2915723](https://github.com/first-it-consulting/harness-control-center/commit/29157233f8cbe24dc5905eb757a15909ed27c7de))
* **budget:** enforce token and cost budgets at the egress proxy ([5e657db](https://github.com/first-it-consulting/harness-control-center/commit/5e657db172f4d9c171287c105fa0acbb58372d30))
* **cli:** runner daemon, hcc run and job commands over ssh ([0d9f3e7](https://github.com/first-it-consulting/harness-control-center/commit/0d9f3e7ca2c329b221acf6311a4c281bb458c0d0))
* **control:** web UI for harnesses, runners and jobs ([aaea1a1](https://github.com/first-it-consulting/harness-control-center/commit/aaea1a1b8aae3e9109e6b83ef87b12f06c433cc6))
* **egress:** approval gates at the proxy; stop all hosts on budget ([6ddeed3](https://github.com/first-it-consulting/harness-control-center/commit/6ddeed3258b4b43dd7f07c21ae9e6fe47d2244b5))
* **hack:** Firecracker proof of concept under the jailer ([8a49347](https://github.com/first-it-consulting/harness-control-center/commit/8a49347eff24ed73e9cc02f40ffd7d259c83f5eb))
* initial scaffold with harness spec, policy engine and CLI ([fffd828](https://github.com/first-it-consulting/harness-control-center/commit/fffd8281d01e3c5d8979529c919708e8783778fc))
* **mcp:** agents use MCP servers; the Control Center is a read-only one ([7a0b88e](https://github.com/first-it-consulting/harness-control-center/commit/7a0b88e05817e5b1172598cafed25fc8ba2d3f7d))
* **network:** per-VM egress proxy and guarded sandbox links ([9794ff0](https://github.com/first-it-consulting/harness-control-center/commit/9794ff05743f0a12aae851d63fc8dc0af1eaadf8))
* **plugins:** plugins that run in sandboxes of their own ([1bcf933](https://github.com/first-it-consulting/harness-control-center/commit/1bcf93398169b270e7b9b0949117a6f8b83e7af3))
* **results:** hand a job's files back as a sanitized archive ([d15a6cc](https://github.com/first-it-consulting/harness-control-center/commit/d15a6ccfeda737635bfef502527a319b9abb14a0))
* **runner:** persist job history, recover after a crash, prune old jobs ([37a1bab](https://github.com/first-it-consulting/harness-control-center/commit/37a1bab76139dd10ab87a7cee22539f518fa9d27))
* **runner:** runner skeleton with state machine and kill switch ([48cee00](https://github.com/first-it-consulting/harness-control-center/commit/48cee000b4323408adf4220cbcfb3563fb6c2a51))
* **runtime:** Claude Code in the sandbox, with model endpoints ([f0b7e32](https://github.com/first-it-consulting/harness-control-center/commit/f0b7e3260ad9cd4c94b0002f697c0daf564068f2))
* **sandbox:** Firecracker sandbox provider with kill switch ([c337a1b](https://github.com/first-it-consulting/harness-control-center/commit/c337a1b950b1490c8fa372cc5e8592c192b73b8d))
* **schedules:** cron schedules and loops, run by the runner ([fcb1e81](https://github.com/first-it-consulting/harness-control-center/commit/fcb1e8117f9362359f08ba590168b7d119082d36))
* **schedules:** pause schedules when nobody has been in contact ([11f6691](https://github.com/first-it-consulting/harness-control-center/commit/11f6691354691f4ae46a0ffbc48955fc87196846))
* **security:** dedicated runner user and privileged helper ([8765708](https://github.com/first-it-consulting/harness-control-center/commit/8765708b2d257f50d8f5435aa49f8b4ac2f6ff33))
* **subagents:** helper agents in their own sandboxes ([f3b31b0](https://github.com/first-it-consulting/harness-control-center/commit/f3b31b01485752a931384565fe24b0a8eab69d47))
* **tools:** install tools from a signed catalog on the runner ([b345ca2](https://github.com/first-it-consulting/harness-control-center/commit/b345ca274205018fd38bcc66ecadc49b66d86983))


### Bug Fixes

* **approvals:** no upgrades or unshowable requests; loop end race ([884ab75](https://github.com/first-it-consulting/harness-control-center/commit/884ab7575f6e92677ea6f547a0f72c8c4c5f04e1))
* **budget:** fail closed when model usage cannot be metered ([ba98488](https://github.com/first-it-consulting/harness-control-center/commit/ba98488606ba3f85cb01c42b7c7f875b90f863a7))
* **cli:** show newlines and tabs in one-line runner messages ([8b60307](https://github.com/first-it-consulting/harness-control-center/commit/8b60307b7beb7c5e97edfa69802576e169e58113))
* **control:** no session cookie; header sessions and download tickets ([090b156](https://github.com/first-it-consulting/harness-control-center/commit/090b1565e1f30e9880eb35a789efb34fe23bc112))
* **egress:** final usage needs EOF; bound max_tokens charges ([8b6ae8d](https://github.com/first-it-consulting/harness-control-center/commit/8b6ae8dc9338e1600e8dbb89b248ce5bf9eca8f3))
* **egress:** meter by default and require final usage ([90c020f](https://github.com/first-it-consulting/harness-control-center/commit/90c020ff23616619837a43c3ee3cdd4049042de1))
* **egress:** meter only the model endpoint ([dc2271f](https://github.com/first-it-consulting/harness-control-center/commit/dc2271fad7dc27409efd9065516a63e41310d77a))
* **gates:** bodyless requests to gated MCP/A2A hosts may only read ([5ddaf09](https://github.com/first-it-consulting/harness-control-center/commit/5ddaf0955eb2917fe8155cdad6b3dc52566317cd))
* **gates:** fold JSON keys like Go; unknown A2A methods count as sending ([0c45ac4](https://github.com/first-it-consulting/harness-control-center/commit/0c45ac4a1f4ddf9abbaac9bd60864a1729b1aba5))
* **helper:** portable, lint-clean block size conversion ([5153eb1](https://github.com/first-it-consulting/harness-control-center/commit/5153eb1f093283956a91bf248454f9d9c7bd6b34))
* **helper:** serialize jail building with flock ([75a4569](https://github.com/first-it-consulting/harness-control-center/commit/75a4569b24da4744d3dcb99f8fa0dfc4f37655df))
* **network:** block host addresses, keep other machines off the proxy ([1e0528d](https://github.com/first-it-consulting/harness-control-center/commit/1e0528dee504f300b6683962404c884b15ce4c2d))
* **plugins:** check the kill switch under the dispatch lock ([f835553](https://github.com/first-it-consulting/harness-control-center/commit/f835553b1a718d9fdde5eb2959615c9192b14386))
* **plugins:** the kill switch stops plugins too ([7267a83](https://github.com/first-it-consulting/harness-control-center/commit/7267a83468a7d9f0c36d74e5cc66b92cc981d58d))
* **policy:** reject malformed egress hosts and package references ([0140300](https://github.com/first-it-consulting/harness-control-center/commit/01403008c5f0df02d4bc07526353693aa38c1346))
* **results:** overflow-safe limits, count directories, drop sparse files ([1ab67b0](https://github.com/first-it-consulting/harness-control-center/commit/1ab67b02a94b8b9117c168272afb19807c5c592a))
* **runner:** FIFO dispatch, target check, lost-cancel race ([1a39e99](https://github.com/first-it-consulting/harness-control-center/commit/1a39e99cf116e237c1841f1364ea492218216209))
* **sandbox:** confine images to ImageRoot and fix Windows tests ([06a90e2](https://github.com/first-it-consulting/harness-control-center/commit/06a90e2292e70b87dbcce5fcfdbf25c52fcc20c1))
* **sandbox:** set jail file modes explicitly, independent of umask ([b6f4f0d](https://github.com/first-it-consulting/harness-control-center/commit/b6f4f0d708ca173269183845ddea0695b5e746bc))
* **schedules:** check every run against the runner's current config ([ad2b184](https://github.com/first-it-consulting/harness-control-center/commit/ad2b184c17af2f987030aa7fb952d2473f8ee9a9))
* **security:** bound total jail space and clean up partial jails ([64fe685](https://github.com/first-it-consulting/harness-control-center/commit/64fe68564175bd52c4f7f2e5aed0ba9477a65b70))
* **security:** cap staged file sizes, fail closed on the chroot base ([f4f46ae](https://github.com/first-it-consulting/harness-control-center/commit/f4f46ae75e0683b4ae7edc1e954f5558bbaa8a07))
* **security:** per-VM identities and terminal-safe console output ([550ddb0](https://github.com/first-it-consulting/harness-control-center/commit/550ddb0bea92251b4f3cdaa0035f860e7fa5ec15))
* **security:** root-owned jails built by the helper (no TOCTOU) ([f51508c](https://github.com/first-it-consulting/harness-control-center/commit/f51508c769b9668cf097e522f90a70c327f0ea08))
