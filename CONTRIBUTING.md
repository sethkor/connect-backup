# Contributing

Thanks for your interest in connect-backup.

## Issues and questions

- **Bugs** and **feature requests**: through the
  [issue forms](https://github.com/sethkor/connect-backup/issues/new/choose) (blank issues are off). Redact AWS
  account IDs, Connect instance IDs and ARNs, bucket and profile names, and any data from a backup before you paste.
- **Vulnerabilities**: privately, never in an issue: [SECURITY.md](SECURITY.md).

## Pull requests

- **One change per pull request**, with its tests and docs in the same pull request.
- **New features come with tests.** Tests must run without AWS credentials or network access: stub the AWS API
  rather than calling it. `fakes_test.go` has in-memory fakes of the Connect and S3 clients, which
  `ConnectBackup.Svc`, `S3Writer` and `ConnectRestore` accept in place of real ones.
- **The backup format is pinned** by the golden files in `testdata/golden`. A change that means to alter it rewrites
  them with `go test -run TestBackupGolden -update` and shows the diff in the pull request.
- **No real data:** no account IDs, instance IDs, ARNs, bucket or profile names, or backed-up user data in code,
  tests, fixtures or descriptions. Use placeholders such as `00000000-0000-0000-0000-000000000000`.

### The checks

Run these before you push; CI runs the same on every pull request:

```
go build ./...
go vet ./...
go test -race ./...
golangci-lint run
```

CI (`.github/workflows/ci.yml`) also runs the tests on macOS and Windows and
[govulncheck](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck) for known vulnerabilities in the code paths
connect-backup calls, and [zizmor](https://github.com/zizmorcore/zizmor) checks the workflows. CodeQL analyses the
Go code; its findings go to the Security tab.

## Releases

Only the repository owner makes releases.

## Licence of contributions

connect-backup is under the [MIT License](LICENSE). By contributing, you agree your contribution is licensed under it.
