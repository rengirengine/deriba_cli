# Contributing

## Checks

| Command | Purpose |
|---|---|
| `make quick` | lint and the fast tests, in less than a minute; run it before each commit |
| `make test` | lint and all Go and C# tests |
| `make e2e` | the built programs together; run it after changes to `deribad` |
| `make test-race` | the fast Go tests with the race detector |
| `make fuzz` | each fuzz target for ten seconds, or for `FUZZTIME` |
| `make cross` | builds Deriba, compiles the tests and runs `go vet` for all four platforms |
| `make wiki` | updates all copies of the [wiki](../README.md) |

Install golangci-lint with `brew install golangci-lint`. Correct the code instead of excluding a finding, or write the reason beside the `//nolint` comment.

`go/internal/replay` simulates a week of a laptop with known outages and sleeps within seconds. The recorder must find exactly these outages.

## Continuous integration

| Workflow | Trigger | Purpose |
|---|---|---|
| `test` | pull requests, pushes to `main` and version tags | all tests on Linux; on macOS only after the merge |
| `release` | version tags | the archives, the package and a draft of the [release](release.md) |
| `mirror` | pushes to `main` and version tags | the copy on GitLab |

A minute on macOS costs as much as ten minutes on Linux, so pull requests do not run the macOS job. Start the workflow `test` manually for changes that require a Mac.

Each archive is built for the oldest supported system: macOS 13, and Debian 11 with glibc 2.31. `package.sh` fails if a program requires a newer macOS.

Check workflows with [actionlint](https://github.com/rhysd/actionlint). Pin external actions to a commit.

## Style

Code must be easy to change. Use complete names, well-defined data formats and one way to do something.

- Write words in full, such as `configuration` and `target`. Short names are acceptable for loop indices, `err`, `ok`, `ctx` and `t`.
- Include the unit in names of quantities, as in `slept_seconds` and `median_milliseconds`.
- Comments explain what the code cannot show, in complete sentences.

### Go

- Name receivers after their type, and name the fields in struct literals.
- Write one assignment per statement. Do not combine an assignment with a condition, as in `if err := f(); err != nil`.
- Return errors with context: `fmt.Errorf("reading %s: %w", path, err)`. Use `panic` only for broken invariants.
- Decode JSON into structs. Write unknown numbers as `null` with the package `jsonvalue`.
- Do not write `init()` functions.

### C#

- Use the classes of .NET and ASP.NET Core. The daemon does not use other packages.
- Convert external data to records where you decode it. `Json.cs` lists all types that are read or written as JSON, because the native executable does not support reflection.
- Write one statement per line, and use braces for every block.
- A service that keeps state inherits from `MailboxService`, which handles one message at a time. If a service fails, the `Supervisor` restarts it and all services that were started after it.
- Start programs with `ChildProcess`. On macOS, the class `Process` of .NET blocks the daemon while a child process is suspended.
