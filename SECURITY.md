# Security policy

Isobox exists to run code from people you don't trust, so a way out of its sandbox is the most serious bug it can have.

## Reporting a vulnerability

Please report security problems privately. Don't open a public issue or pull request for them.

Use GitHub's private vulnerability reporting: open this repository's **Security** tab and choose **Report a vulnerability**. Say what you found, where it is, and how to reproduce it. We'll reply once we've looked at it.

## What counts

- A program that escapes its container, or reaches the network, the host, or another run.
- A program that gets past its CPU, wall-clock, memory, output or process limits.
- Running code without the service's secret, or reading another caller's runs.
- Anything in the Cloudflare Worker, the agent or the dispatcher that lets a request do more than [docs/api.md](docs/api.md) says it can.

## What doesn't

- Running the dispatcher with plain Docker on a public server. Plain containers share the host's kernel, which [docs/hosting.md](docs/hosting.md) says, so use gVisor (`--runtime runsc`) for code from strangers.
- Settings and secrets in your own deployment. If you run your own copy, they're yours to keep safe.
