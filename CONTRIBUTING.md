# Contributing

Issues and pull requests are welcome. For a bug report, include the tract
version or commit, the command, a minimal contract and evidence file, the
expected result, and the actual result. Remove secrets and private data from
examples before sharing them.

For a change, describe the problem and the proposed behavior in the pull
request. Include tests for behavior changes and document any user-visible
changes. Before submitting, run:

```sh
go build ./...
go test ./...
go vet ./...
actionlint .github/workflows/ci.yml
```

Please use English for code, comments, documentation, and pull requests.
Contributions are offered under the repository's [MIT License](LICENSE).
