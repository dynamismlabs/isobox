# Isobox

Run untrusted code in ten languages over one HTTP API. Each run gets a fresh container with no network, its own VM on Cloudflare, and is destroyed when the run is done.

```bash
curl https://runner.example.com/run/python \
  -H "Authorization: Bearer $SECRET" \
  -d '{"source": "print(f\"hello, {input()}\")", "stdin": "world"}'
```

```json
{ "run": { "exitCode": 0, "stdout": "hello, world\n", "stderr": "", "wallSeconds": 0.021 } }
```

JavaScript, TypeScript, Python, Java, C++, C#, Go, Kotlin, Swift and Rust, at current stable releases. A compiled language answers with its compile step too, and a program that runs out of time, CPU, output or memory says so in its exit code ([docs/api.md](docs/api.md)).

It runs [Skilled.dev](https://skilled.dev)'s lessons.

## How it works

- `languages.json` lists every language: its image, and how a program compiles and runs. Everything else reads it.
- `agent/` is a small Go program inside every language's image (`images/Dockerfile.agent`). It writes the program to a fresh folder, compiles and runs it as `nobody` under CPU, time, output and process limits, and reports what happened.
- `cloudflare/` is a Worker that gives each run a fresh container on Cloudflare Containers and destroys it afterwards.
- The agent's `dispatch` mode serves the same API on any Docker host, a fresh container per run, under gVisor on a public server.

## Running it locally

Needs Docker and Node.js.

```bash
node scripts/images.js build python java    # or with no names, all ten (about 14 GB)
node scripts/images.js smoke python java    # hello world in each
RUNNER_SERVICE_SECRET=test node scripts/images.js dispatch   # the API on http://localhost:8787
```

## Deploying

On Cloudflare Containers for $5 a month plus about $0.03–0.08 per 1,000 runs, or on any Docker host: [docs/hosting.md](docs/hosting.md).

## Tests

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.27.2 go test ./...   # the agent, on Linux like its images
cd cloudflare && npm ci && npm test && npm run typecheck              # the Worker
```

The agent's tests need Linux (the run script uses GNU `timeout` and Linux limits), so on a Mac they skip unless run in Docker as above.

## Adding a language

An entry in `languages.json` and a line in the Worker: [docs/adding-a-language.md](docs/adding-a-language.md).

## Contributing

Pull requests are welcome: [CONTRIBUTING.md](CONTRIBUTING.md). To report a security problem, follow [SECURITY.md](SECURITY.md) instead of opening an issue.

## License

Copyright (C) 2026 Trey Huffine. [AGPL-3.0](LICENSE): you can run, change and host it. If you offer a changed version as a service, publish your changes under the same license.
