# Hosting the Runner

The runner is the same images everywhere: each language's image with the agent added (`images/Dockerfile.agent`). Callers speak one API ([docs/api.md](api.md)) to every host, so moving hosts means deploying the images somewhere else and changing the URL.

Two hosts are built in: Cloudflare Containers (`cloudflare/`), a VM per run with nothing to keep running, and any Docker host (the agent's `dispatch` mode), the cheaper option at high volume.

## Cloudflare Containers

Each run gets a fresh container, its own VM, with no internet access. The container is destroyed when the run is done. A cold start adds 1–3 seconds, sometimes more. If a container fails to start or its connection drops, the Worker tries the run once more in another container (`src/retry.ts`); a program that fails gets no second try, since that answer comes from the agent.

### One-time setup

1. In the Cloudflare dashboard, switch to the account the runner will live in. A runner that strangers call belongs in an account of its own: if one of them abuses it and Cloudflare suspends the account, nothing else goes down with it.
2. **Workers & Pages → Plans:** subscribe to Workers Paid ($5/month). Containers need it.
3. **Workers & Pages:** if asked, choose a `workers.dev` subdomain.
4. Copy the **Account ID** from the account's home page.
5. **My Profile → API Tokens → Create Token → Create Custom Token**. Give it these Account permissions: Workers Scripts: Edit; Containers: Edit; Cloudchamber: Edit; Workers Tail: Read; Account Settings: Read. Under Account Resources, include only that account.
6. Put both in this repo's `.env.local`, which is gitignored:

   ```env
   CLOUDFLARE_ACCOUNT_ID=<account id>
   CLOUDFLARE_API_TOKEN=<token>
   ```

   Wrangler uses this token instead of any `wrangler login`, so other Cloudflare accounts on the machine aren't affected.

### Deploy

```bash
cd cloudflare
npm install
npm run deploy
```

`deploy.js` writes `wrangler.jsonc` from `languages.json`, with one container class per language, each with 1 vCPU (as each run gets with the dispatcher) and 3 GiB of memory, or what the language's `cloudflare` entry says (Kotlin gets 2 vCPUs and 6 GiB: its compiler is a third faster with them). It then:

- builds the language images for Cloudflare's `linux/amd64` machines;
- deploys the Worker;
- sets its `RUNNER_SERVICE_SECRET`, making one in `.env.local` if there isn't one.

Callers send the secret as `Authorization: Bearer <secret>`. Check every language with `RUNNER_SERVICE_SECRET=<secret> node scripts/images.js smoke --url <the URL it prints>`.

To serve it at your own hostname too, put `RUNNER_CUSTOM_DOMAIN=runner.example.com` in `.env.local` before deploying. The domain's zone must be in the same Cloudflare account; Cloudflare creates the DNS record and the certificate itself. `RUNNER_WORKER_NAME` (default `isobox`) names the Worker, so one account can hold two deployments.

Builds on an ARM Mac go through emulation, which is slow the first time; layers are cached after that.

### Limits and costs

Cloudflare allows 50 GB of images per account, and the ten languages take about 14 GB, so an account holds about 30–40 languages; delete old versions with `npx wrangler containers delete` if a redeploy runs short. `RUNNER_MAX_INSTANCES` (default 20) caps the containers running at once per language. Billing is per 10 ms while a container runs: memory and disk for the whole time, CPU only while it's busy. A run keeps its container about 5 s and uses about 2 s of CPU, so it costs roughly $0.08 per 1,000 runs beyond what the $5 plan includes (about 6,000 runs a month).

## A Docker host (a VPS)

The agent's `dispatch` mode serves the same API on any Linux machine with Docker. Each run gets a fresh container from the language's image, with no network, a read-only filesystem, `nobody`, no capabilities, and limits on CPU, memory and processes.

Use [gVisor](https://gvisor.dev) on a public server: plain containers share the host's kernel, and gVisor puts a user-space kernel in between.

1. Install Docker and gVisor (`runsc`), and register it as a Docker runtime (`runsc install`, then restart Docker).
2. Clone this repo and build the images: `node scripts/images.js build`.
3. Run the dispatcher behind HTTPS (a reverse proxy such as Caddy), with a secret:

   ```bash
   RUNNER_SERVICE_SECRET=<secret> node scripts/images.js dispatch --addr 127.0.0.1:8787 --runtime runsc
   ```

   Keep it running with systemd or similar. `--concurrency` caps runs at once; it defaults to the number of CPUs.

4. Point callers at it.

A small VPS (about €5–15 a month) handles far more runs than Cloudflare does for the same money, but you keep it patched and running.

## Other hosts

Anything that runs a container per request can host the images in `serve` mode (`ENTRYPOINT runner-agent serve`, port 8080). For example, Google Cloud Run (with one request per instance), Fly.io Machines, or AWS ECS or Lambda container images. `serve` handles one run and then refuses more (`--max-runs`), so a host that reuses containers must start a new one per run, or every run after the first fails.

Push the images from `node scripts/images.js build --platform linux/amd64` to the host's registry. `node scripts/images.js list` lists their tags. Then put a small router in front, as the Cloudflare Worker is: it checks the secret, and sends each `POST /v1/run` on, as it is, to a container of the `language` in its body.

## Security

- **Each run is a fresh container:** a VM on Cloudflare, and gVisor on a Docker host. Nothing a program leaves behind reaches the next one.
- **Program limits:** programs run as `nobody`, with no network and no capabilities, and with limits on CPU time, wall-clock time, output size, processes and memory.
- **The shared secret** keeps others from running code on your deployment. It's one secret for every caller; per-caller keys and quotas aren't built yet.
- **Plain Docker isn't a sandbox for strangers' code:** containers share the host's kernel. Use gVisor (`--runtime runsc`) on any server that runs code from people you don't trust.
