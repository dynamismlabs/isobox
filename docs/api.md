# The API

Every host speaks the same API: Cloudflare Containers, a Docker host running the dispatcher, or one container in `serve` mode ([hosting.md](hosting.md)).

## Run a program

`POST /v1/run`, with your key in the `Authorization` header and a JSON body:

```bash
curl https://api.isobox.ai/v1/run \
  -H "Authorization: Bearer $ISOBOX_KEY" \
  -d '{
    "language": "python",
    "source": "print(f\"hello, {input()}\")",
    "stdin": "world"
  }'
```

The answer comes back when the program is done:

```json
{
  "status": "ok",
  "stdout": "hello, world\n",
  "stderr": "",
  "exitCode": 0,
  "wallSeconds": 0.021,
  "compileOutput": ""
}
```

On your own deployment, use its URL, and the secret you deployed it with as the key.

### The request

| Field      | What it is                                                                                                                                                   |
| ---------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `language` | Required. `javascript`, `typescript`, `python`, `java`, `cpp`, `csharp`, `go`, `kotlin`, `swift` or `rust`                                                      |
| `source`   | Required. The program, in one file                                                                                                                            |
| `stdin`    | What the program reads from its standard input                                                                                                                |
| `limits`   | Where to stop the program: any of the limits below                                                                                                            |
| `env`      | Environment variables, as an object of strings                                                                                                                |

A request can be at most 8 MB. One with a field or a limit that isn't listed here is refused, so a misspelled name is an error rather than a surprise.

| Limit         | Default                         | Most      | What it caps                                                           |
| ------------- | ------------------------------- | --------- | ---------------------------------------------------------------------- |
| `cpuSeconds`  | 5                               | 30        | The time the program keeps a CPU busy                                  |
| `wallSeconds` | 10                              | 60        | The time it runs, by the clock                                         |
| `memoryKb`    | 256,000 or 512,000, by language | 2,048,000 | The memory it holds, all its processes together                        |
| `outputKb`    | 1,024                           | 8,192     | What it writes to `stdout`, to `stderr`, and to each file it makes     |

Compiling isn't counted against these. It gets 30 seconds of its own.

### The answer

`200` whenever there's something to say about the program, even that it crashed or didn't compile. Every field is always there.

| Field           | What it is                                                                                                                                              |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `status`        | What became of the program: see below                                                                                                                   |
| `stdout`        | What it printed, up to the output limit. Bytes that aren't UTF-8 come back as `�`                                                                        |
| `stderr`        | The errors it printed, the same way                                                                                                                     |
| `exitCode`      | The program's exit code, or 128 plus the signal that ended it (139 is a segmentation fault). `null` if it never ran                                      |
| `wallSeconds`   | How long it ran, not counting the compile                                                                                                               |
| `compileOutput` | What the compiler said. Empty if it said nothing, or the language doesn't compile                                                                       |

| `status`        | What happened                                                                                                                                           |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ok`            | It ran, and exited with 0                                                                                                                               |
| `failed`        | It crashed, or exited with something else. `stderr` usually says why                                                                                    |
| `compile_error` | It didn't compile, so it never ran. `compileOutput` says why                                                                                            |
| `timed_out`     | It ran out of `cpuSeconds` or `wallSeconds`                                                                                                             |
| `out_of_memory` | It went over `memoryKb`. A language that limits its own memory, as Java does, comes back as `failed` instead, with the language's own error in `stderr` |
| `output_limit`  | It wrote more than `outputKb`                                                                                                                           |

Treat a `status` you don't know as `failed`, in case there are more one day.

### Errors

Anything but `200` means there's no result, and says why:

```json
{ "error": { "code": "invalid_request", "message": "source is required" } }
```

| HTTP  | `code`              | What happened                                                                                                                 |
| ----- | ------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `400` | `invalid_request`   | Something in the request is wrong, and `message` says what                                                                    |
| `400` | `unknown_language`  | There's no such language                                                                                                      |
| `401` | `unauthorized`      | The key is missing or wrong                                                                                                   |
| `404` | `not_found`         | Nothing is at that address                                                                                                    |
| `413` | `request_too_large` | The request is over 8 MB                                                                                                      |
| `502` | `runner_error`      | The runner failed, not the program. Sending the run again is safe                                                             |
| `503` | `overloaded`        | Every container is busy. Wait as many seconds as the `Retry-After` header says, then send it again                            |

A `code` never changes meaning, so check that in your program. `message` is for people, and its wording may change.

## What a program can use

- **Its language's standard library.** There are no packages to import yet.
- **No network.** It can't reach the internet, your servers or other runs.
- **A folder of its own,** which it starts in, and `/tmp`. Both are gone when the run is.
- **At most 256 processes and threads.**

## Changing how a program is compiled and run

Each language has its own file name and commands, which `GET /v1/languages` lists. A request can replace them, to add a compiler flag, say. They grant nothing a program couldn't do itself, as it runs in the same sandbox either way.

| Field            | What it is                                                                       |
| ---------------- | -------------------------------------------------------------------------------- |
| `sourceFile`     | The file to put the source in                                                    |
| `compileCommand` | A shell command that compiles it, run in the program's folder                    |
| `runCommand`     | The command that runs it. One command, not several: the shell replaces itself with it |

## List the languages

`GET /v1/languages` lists each language's id, name, version, file name, commands and default limits, and a hello-world program that reads a name from its input. It needs no key.

## Health

`GET /health` answers `ok`. It needs no key.
