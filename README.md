# proxy-ctl

`pctl` is a command-line tool for viewing and changing macOS system proxy settings.

## Install with Homebrew

The Homebrew formula installs `pctl` on Apple Silicon and Intel Macs.

```sh
brew install acexy/tap/proxy-ctl
pctl --help
```

To upgrade an existing installation, run `brew upgrade acexy/tap/proxy-ctl`.

## Build from source

From the repository root, use Go 1.27 or later:

```sh
go build -o pctl .
```

## Usage

If you built from source, use `./pctl` in the repository root.

```sh
pctl status
pctl set 127.0.0.1:7890
pctl set -f --service "Wi-Fi" --bypass 'intranet.example.com,*.corp.example.com' 127.0.0.1:7890
pctl bypass status
pctl bypass set 'intranet.example.com,*.corp.example.com'
pctl bypass save
pctl bypass add '*.local.example.com'
pctl bypass remove intranet.example.com
pctl set --no-saved-bypass 127.0.0.1:7890
pctl bypass clear
pctl noproxy
pctl noproxy --all
```

- **`status`** shows the effective macOS proxy settings and the saved settings for the primary network service. Use `--service NAME` to inspect a specific service.
- **`set HOST:PORT`** enables HTTP, HTTPS, and SOCKS on the same endpoint and turns off PAC and automatic proxy discovery. Pass `-f` to replace an existing enabled configuration that differs from the requested settings. An exact system match needs no system write.
- **`bypass status`** shows the network service’s current bypass list. **`bypass set LIST`** replaces it, and **`bypass add LIST`** and **`bypass remove LIST`** edit entries. **`bypass save`** saves the current list for reuse, and **`bypass clear`** clears the service’s list and deletes the saved file.
- **`noproxy`** disables HTTP, HTTPS, SOCKS, PAC, and automatic proxy discovery. It preserves saved endpoints, PAC URLs, and bypass rules. Use `--all` to disable those modes across all configured network services in the current network location.

Use comma-separated entries with `--bypass`, `bypass set`, `bypass add`, and `bypass remove`. Quote lists containing wildcards to prevent shell expansion.

`bypass save` creates `~/Library/Application Support/pctl/pctl-bypass-rule` with one entry per line. Once saved, `bypass add` and `bypass remove` edit that list and apply it to the selected network service. Before saving, they edit the network service’s current list. Changes from `bypass set` and `pctl set --bypass` also update the file if it exists.

By default, `pctl set` loads the saved list when available. Use `--bypass LIST` to supply an explicit list or `--no-saved-bypass` to skip loading and keep the selected service’s current list for this invocation.

By default, `set`, `bypass`, and `noproxy` target the primary network service. If macOS reports different primary services for IPv4 and IPv6, or a single primary service cannot be resolved, pass `--service NAME`. Place flags before the endpoint or bypass list. Supply the endpoint explicitly and put IPv6 addresses in brackets, for example `'[::1]:7890'`. Changing settings can require administrator privileges.

Start the proxy server separately. `pctl` configures macOS to use the endpoint you provide.

## License

[Apache License 2.0](LICENSE)
