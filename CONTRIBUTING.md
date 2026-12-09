# Contributing

Thanks for helping. Bug fixes, new languages and clearer docs are all welcome.

## Before a pull request

Run what CI runs:

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.27.2 sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test ./...'
(cd cloudflare && npm ci && npm run typecheck && npm test)
node scripts/images.js build <language> && node scripts/images.js smoke <language>   # for a language you changed
```

To add a language, follow [docs/adding-a-language.md](docs/adding-a-language.md).

## The contributor license agreement

Before we can merge your first pull request, you agree to the [contributor license agreement](CLA.md) by ticking its box in the pull request description. You keep the copyright in your work. The agreement lets the project offer Isobox under other licenses too, such as a commercial license for companies that can't use the AGPL. Your contribution always stays available under an open-source license.

## Security problems

Don't open an issue or a pull request for a security problem. Report it privately, as [SECURITY.md](SECURITY.md) says.
