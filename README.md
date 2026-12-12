# asar-go

`asar-go` provides the `asar` command for creating and extracting Electron ASAR archives. Copy the executable to a machine with a matching operating system and architecture. It runs without Go, Node.js, or npm installed.

## Downloads

Choose a build from [GitHub Releases](https://github.com/nekrozis/asar-go/releases). Builds are available for Windows, macOS, and Linux in x86-64 (`amd64`) and ARM64 variants. The release includes `SHA256SUMS.txt` for checking the archives.

## Build

Build with Go 1.25 or later. In Windows PowerShell, run the following commands.

```powershell
$env:CGO_ENABLED = '0'
go build -trimpath -o asar.exe ./cmd/asar
.\asar.exe --help
```

On macOS and Linux, run `CGO_ENABLED=0 go build -trimpath -o asar ./cmd/asar`.

## Usage

```text
asar pack app app.asar --unpack "*.node" --unpack-dir "**/{assets,cache}"
asar list app.asar --is-pack
asar extract-file app.asar package.json
asar extract app.asar out
```

`pack` also accepts `--ordering <file>` and `--exclude-hidden`. Write the archive outside its source directory. If packing produces an `.asar.unpacked` directory, keep it beside the archive when moving or distributing the archive.

Packing records SHA-256 hashes for each file and its blocks. Reading also supports archives without integrity metadata. When repacking an Electron app that uses embedded ASAR integrity validation, update the embedded header hash in the app's packaging workflow.

`list` shows entries from the archive index. Paths with control characters, bidirectional controls, or line separators are quoted and escaped. `extract-file` checks the requested file and the links it follows. If a file range or a link target is unusable, `extract` reports that entry and continues with the rest of the archive.

Pass `--verify` to `extract` or `extract-file` to verify each regular file against its recorded SHA-256 hashes before replacing the destination. Verification requires integrity metadata for each file and covers both packed and unpacked data. It checks data against the archive header. Establish trust in the header separately when authenticity matters.

### Compatibility

The Go and upstream CLIs can read each other's archives. Their output archives may differ byte for byte. The Go CLI supports common wildcards, `**`, brace alternatives, and directory prefixes. Scripts that rely on minimatch extglobs or its hidden-path and escaping rules may need changes.

### Interrupted writes

Packing stages files in the output directory and uses `<output>.lock` to prevent concurrent publication. If a process is forcibly stopped during publication, inspect the archive and its sidecar. Look for `previous-unpacked` in the output directory's `.asar-pack-*` staging directory if the previous sidecar needs to be recovered. Remove a leftover lock only after confirming that the process has exited.

## Upstream reference and tests

The reference is [electron/asar v4.3.4](https://github.com/electron/asar/tree/v4.3.4), pinned to commit [`928fd3ff44aec918e12467ad0a95c513178a5af5`](https://github.com/electron/asar/commit/928fd3ff44aec918e12467ad0a95c513178a5af5). To inspect the reference source locally, run `git clone --depth 1 --branch v4.3.4 https://github.com/electron/asar.git` outside this checkout.

Run the local tests with `go test ./...`. The optional interoperability test needs Node.js and the pinned upstream CLI. In PowerShell, install the reference package and run the tests as follows.

```powershell
$oracle = Join-Path $env:TEMP 'asar-oracle-4.3.4'
npm install --prefix $oracle --ignore-scripts @electron/asar@4.3.4
$env:ASAR_ORACLE = Join-Path $oracle 'node_modules/@electron/asar/bin/asar.mjs'
go test -count=1 -v ./...
```

GitHub Actions runs the tests on Linux, Windows, and macOS. To prepare a release, run the [Release draft workflow](https://github.com/nekrozis/asar-go/actions/workflows/release-draft.yml) on `main` with a version such as `v0.1.0`. Review and publish the resulting draft in GitHub Releases when ready.

### Rebuild a release

From a clean checkout of the release tag, use Bash, Git, and the exact Go version in [`.go-version`](.go-version).

```bash
tag=v0.1.3
git switch --detach "$tag"
GOTOOLCHAIN="go$(cat .go-version)" bash scripts/build-release.sh "$tag"
(cd dist && sha256sum --check /path/to/downloaded/SHA256SUMS.txt)
```

The build uses the commit time for archive timestamps and fixed archive entry order, permissions, and ownership. GitHub Actions builds on two separate Ubuntu runners with fresh Go caches and creates the draft only if the resulting archives match byte for byte.

## License

This project is available under the [MIT License](LICENSE). The release workflow packages [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt) with the upstream notice and the full dependency license texts.
