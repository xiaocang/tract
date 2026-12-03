# Minimal evidence collectors

Each collector is a single-file, standard-library-only starting point. Copy the file into your project and set `TRACT_EVIDENCE` to a JSONL path before starting the test process. The process truncates that file once, writes one `meta` record, and then records scopes, source locations and closes. When the variable is unset, calls execute without writing evidence.

| Language | Copy this file | Runtime |
| --- | --- | --- |
| Go | [`go/tract.go`](go/tract.go) | Go 1.23+ |
| Python | [`python/tract.py`](python/tract.py) | Python 3.9+ |
| TypeScript | [`typescript/tract.ts`](typescript/tract.ts) | Node.js (built-in modules) |
| C# | [`csharp/Tract.cs`](csharp/Tract.cs) | .NET 6+ |
| Lua | [`lua/tract.lua`](lua/tract.lua) | Lua 5.3+ |

The examples intentionally keep event data caller supplied. Avoid placing secrets or personal data in evidence. Source file paths are made relative to the process working directory and use POSIX separators; source lines may be zero where runtime symbols are unavailable. Each collector models synchronous scopes; async work must finish before the scope exits for `pending_async: 0` to be accurate.

The CI smoke workflow runs these collectors from Go's test package, [pytest](https://github.com/pytest-dev/pytest), [Vitest](https://github.com/vitest-dev/vitest), [xUnit](https://github.com/xunit/xunit) and [Busted](https://github.com/lunarmodules/busted), then checks the generated evidence with tract. Third-party test-runner versions are pinned in the workflow and smoke project. This covers common test-runner call stacks without cloning full application repositories in every PR build.
