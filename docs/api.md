# The API

Every host speaks the same API: Cloudflare Containers, a Docker host running the dispatcher, or one container in `serve` mode ([hosting.md](hosting.md)).

## Run a program

`POST /run/{language}` with `Authorization: Bearer <secret>` and a JSON body. `language` is an id from `GET /languages`: `javascript`, `typescript`, `python`, `java`, `cpp`, `csharp`, `go`, `kotlin`, `swift` or `rust`.

```json
{
  "source": "print(f\"hello, {input()}\")",
  "stdin": "world\n"
}
```

Only `source` is required. The rest:

| Field        | Default                       | What it is                                                                                                                                                                  |
| ------------ | ----------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `stdin`      | empty                         | The program's standard input                                                                                                                                                |
| `limits`     | the language's                | `cpuSeconds` (at most 30), `wallSeconds` (at most 60), `memoryKb` (at most 2,048,000; enforced on a Docker host, while Cloudflare gives each container 3 GiB) and `outputKb` (at most 8,192, default 1,024) |
| `sourceFile` | the language's (`script.py`)  | The file the source is written to                                                                                                                                           |
| `compile`    | the language's                | A shell command that compiles, in the program's folder                                                                                                                      |
| `run`        | the language's                | The command that runs the program; one command, as it's exec'd                                                                                                              |
| `env`        | the language's                | More environment variables, added to the language's. Names starting with `RUN_` or `RUNNER_` are the runner's own and are refused.                                          |

`sourceFile`, `compile` and `run` are for callers whose programs need other flags or file names. They grant nothing a program couldn't do itself: it runs in the same sandbox either way.

### The answer

`200` with what happened:

```json
{
  "compile": { "exitCode": 0, "output": "" },
  "run": { "exitCode": 0, "stdout": "hello, world\n", "stderr": "", "wallSeconds": 0.021 }
}
```

- `compile` is there when the language compiles. A non-zero `exitCode` is a compile error, with the compiler's messages in `output`, and then there's no `run`. `124` means compiling took longer than 30 seconds.
- `run.exitCode` is the program's own exit code, or one that says how it ended: `124` it ran past `wallSeconds`; `152` (SIGXCPU) it used up `cpuSeconds`; `153` (SIGXFSZ) it wrote more than `outputKb`; `137` (SIGKILL) it was killed, usually for memory; other values above 128 are 128 plus the signal (`139` is a segmentation fault).
- `wallSeconds` is how long the program ran, not counting the compile.

Errors:

- `400` with `{"error": "bad request: ..."}`: the request was wrong (no source, a limit over the maximum).
- `401`: the secret was missing or wrong.
- `404`: no such language.
- `502` or `503` with `{"error": ...}`: the runner itself failed, or had no capacity. The program didn't run, or didn't finish; sending it again is safe.

## List the languages

`GET /languages` (no secret needed) lists each language's id, name, version, file name, compile and run commands, default limits, and a hello-world program that reads a name from stdin.

## Health

`GET /health` answers `ok`.
