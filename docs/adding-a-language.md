# Adding a Language

A language is one entry in `languages.json` and one line in the Cloudflare Worker.

1. **The entry.** Under `languages`, add an id (lowercase letters only, as it's in the URL) with:

   - `name`, and `version`: what `GET /languages` shows.
   - `image`: the language's current stable release, as an official image pinned to its exact tag. If no official image fits, add `images/<id>/Dockerfile` and set `build` to that folder and `image` to the tag it builds (`runner-base/<id>:<version>`). Use your own image to install what most programs need, or to precompile what every compile would redo (the C++ and Go images do).
   - `sourceFile`, `compile` (if it compiles) and `run`: how a program compiles and runs, in its folder. `run` is exec'd, so it must be one command.
   - `compileMemoryKb`, if the compiler needs more memory than programs get (the JVM, `rustc`).
   - `limits`: `cpuSeconds`, `wallSeconds` and `memoryKb` defaults. Interpreted languages get 256 MB, the JVM 512 MB.
   - `cloudflare`, if the container needs more than 1 vCPU or 4 GB of disk (`{ "vcpu": 2 }`, `{ "diskMb": 6000 }`).
   - `hello`: a program that reads a name on stdin and prints `hello, <name>`. The smoke test runs it.

2. **The Worker.** Export a container class for it in `cloudflare/src/index.ts`, next to the others (`export class ElixirRunner extends LanguageContainer {}`). The Worker's tests check every language has one, and `deploy.js` gives it a Cloudflare migration of its own.

3. **Check it.**

   ```bash
   node scripts/images.js build <id>
   node scripts/images.js smoke <id>
   ```

   Then try a compile error, an infinite loop and a crash, and check the answer says so (`docs/api.md`).

The container has no network, a read-only filesystem apart from its working folder and `/tmp`, runs as `nobody`, and `HOME` is `/tmp`, so the compiler and runtime must work that way: nothing written outside those, and nothing downloaded while a program compiles.

Each language's image counts toward Cloudflare's 50 GB of images per account. Prefer slim images.
