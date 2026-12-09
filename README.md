<img alt="Project icon" style="vertical-align: middle;" src="./docs/icon.svg" width="128" height="128" align="left">

# Octarchive

Simple tool to back up all repos on a GitHub/Forgejo/Tangled account to a local folder.

<br/>

[![hydrun CI](https://github.com/pojntfx/octarchive/actions/workflows/hydrun.yaml/badge.svg)](https://github.com/pojntfx/octarchive/actions/workflows/hydrun.yaml)
[![Docker CI](https://github.com/pojntfx/octarchive/actions/workflows/docker.yaml/badge.svg)](https://github.com/pojntfx/octarchive/actions/workflows/docker.yaml)
![Go Version](https://img.shields.io/badge/go%20version-%3E=1.27-61CFDD.svg)
[![Go Reference](https://pkg.go.dev/badge/github.com/pojntfx/octarchive.svg)](https://pkg.go.dev/github.com/pojntfx/octarchive)
[![Matrix](https://img.shields.io/matrix/octarchive:matrix.org)](https://matrix.to/#/#octarchive:matrix.org?via=matrix.org)

## Overview

Octarchive is a simple backup utility that clones all repos from a GitHub/Forgejo/Tangled account to a local folder for storage.

It enables you to:

- **Backup your work**: In case your GitHub/Forgejo/Tangled account is breached or gets banned, Octarchive ensures you always have a local copy available.
- **Mirror your account**: If your internet connection is slow or GitHub/Forgejo/Tangled is banned in your jurisdiction, you can use Octarchive and a web server to mirror your repos.
- **Automate processes**: By exposing all of your repos to the filesystem, otherwise tedious processes such as bumping copyright dates or updating names become easy.

## Installation

### Containerized

You can get the OCI image like so:

```shell
$ podman pull ghcr.io/pojntfx/octarchive
```

### Natively

Static binaries are available on [GitHub releases](https://github.com/pojntfx/octarchive/releases).

On Linux, you can install them like so:

```shell
$ curl -L -o /tmp/octarchive "https://github.com/pojntfx/octarchive/releases/latest/download/octarchive.linux-$(uname -m)"
$ sudo install /tmp/octarchive /usr/local/bin
```

On macOS, you can use the following:

```shell
$ curl -L -o /tmp/octarchive "https://github.com/pojntfx/octarchive/releases/latest/download/octarchive.darwin-$(uname -m)"
$ sudo install /tmp/octarchive /usr/local/bin
```

On Windows, the following should work (using PowerShell as administrator):

```shell
PS> Invoke-WebRequest https://github.com/pojntfx/octarchive/releases/latest/download/octarchive.windows-x86_64.exe -OutFile \Windows\System32\octarchive.exe
```

You can find binaries for more operating systems and architectures on [GitHub releases](https://github.com/pojntfx/octarchive/releases).

## Tutorial

### 1. Do a manual backup with `octarchive`

First, export your GitHub/Forgejo API token like so:

```shell
$ export FORGE_TOKEN='mygithubtoken'
```

On some forges a token can raise the limit. If you do not have one, you can alternatively export a handle. Octarchive then reads that account's public repos and public org memberships:

```shell
$ export FORGE_HANDLE='myhandle'
```

If you're using Forgejo (e.g. Codeberg), also export your API endpoint and forge type like so:

```shell
$ export FORGE_API='https://codeberg.org/api/v1/'
$ export FORGE_TYPE='forgejo'
```

If you're using Tangled, also export your API endpoint, forge type and handle like so:

```shell
$ export FORGE_API='https://api.tangled.org/'
$ export FORGE_TYPE='tangled'
$ export FORGE_HANDLE='myhandle'
```

Now, start the manual backup, including all the repos of the organizations that you're part of:

```shell
$ octarchive --orgs
{"level":"info","time":"2022-08-15T00:25:39+02:00","message":"Getting user"}
{"level":"info","time":"2022-08-15T00:25:40+02:00","message":"Getting organizations for user"}
# ...
Cloning  51% [============>             ] (114/223, 1 repo/s) [42s:1m42s]
{"time":"2025-12-29T03:36:52.326114681-08:00","level":"INFO","msg":"Cloning repo","url":"https://api.github.com/user","cloneURL":"https://github.com/pojntfx/papapo.git","filePath":"/home/pojntfx/.local/share/octarchive/api.github.com/1767008166/pojntfx/papapo"}
# ...
```

You should now find the repos in `${HOME}/.local/share/octarchive`.

For more information, see the [reference](#reference).

### 2. Schedule backups with systemd Timers

In most cases, you'll want to schedule backups periodically; an excellent way to do so is to use [systemd Timers](https://wiki.archlinux.org/title/Systemd/Timers). To schedule a weekly backup of all of your repos, run the following:

<details>
  <summary>GitHub</summary>

Store the token as an encrypted credential. Type the token when `systemd-creds encrypt` waits for input, then press Ctrl-D.

```shell
$ run0 mkdir -p /etc/octarchive
$ run0 systemd-creds encrypt --with-key=tpm2 --name=forge_token - /etc/octarchive/github.cred
$ run0 chmod 600 /etc/octarchive/github.cred
$ run0 tee /etc/systemd/system/octarchive-github.service<<'EOT'
[Unit]
Description=Octarchive backup (GitHub)

[Service]
Type=oneshot
LoadCredentialEncrypted=forge_token:/etc/octarchive/github.cred
ExecStart=/usr/local/bin/octarchive --orgs --token-file=%d/forge_token
Environment="HOME=/root"

[Install]
WantedBy=multi-user.target
EOT
$ run0 tee /etc/systemd/system/octarchive-github.timer<<'EOT'
[Unit]
Description=Run Octarchive weekly (GitHub)

[Timer]
OnCalendar=weekly
Persistent=true

[Install]
WantedBy=timers.target
EOT
$ run0 systemctl daemon-reload
$ run0 systemctl enable octarchive-github.timer --now
```

</details>

<details>
  <summary>Forgejo (Codeberg)</summary>

Store the token as an encrypted credential. Type the token when `systemd-creds encrypt` waits for input, then press Ctrl-D.

```shell
$ run0 mkdir -p /etc/octarchive
$ run0 systemd-creds encrypt --with-key=tpm2 --name=forge_token - /etc/octarchive/codeberg.cred
$ run0 chmod 600 /etc/octarchive/codeberg.cred
$ run0 tee /etc/systemd/system/octarchive-codeberg.service<<'EOT'
[Unit]
Description=Octarchive backup (Codeberg)

[Service]
Type=oneshot
LoadCredentialEncrypted=forge_token:/etc/octarchive/codeberg.cred
ExecStart=/usr/local/bin/octarchive --orgs --token-file=%d/forge_token
Environment="HOME=/root"
Environment="FORGE_TYPE=forgejo"
Environment="FORGE_API=https://codeberg.org/api/v1/"

[Install]
WantedBy=multi-user.target
EOT
$ run0 tee /etc/systemd/system/octarchive-codeberg.timer<<'EOT'
[Unit]
Description=Run Octarchive weekly (Codeberg)

[Timer]
OnCalendar=weekly
Persistent=true

[Install]
WantedBy=timers.target
EOT
$ run0 systemctl daemon-reload
$ run0 systemctl enable octarchive-codeberg.timer --now
```

</details>

<details>
  <summary>Tangled</summary>

```shell
$ run0 tee /etc/systemd/system/octarchive-tangled.service<<'EOT'
[Unit]
Description=Octarchive backup (Tangled)

[Service]
Type=oneshot
ExecStart=/usr/local/bin/octarchive
Environment="HOME=/root"
Environment="FORGE_API=https://api.tangled.org/"
Environment="FORGE_TYPE=tangled"
Environment="FORGE_HANDLE=myhandle"

[Install]
WantedBy=multi-user.target
EOT
$ run0 tee /etc/systemd/system/octarchive-tangled.timer<<'EOT'
[Unit]
Description=Run Octarchive weekly (Tangled)

[Timer]
OnCalendar=weekly
Persistent=true

[Install]
WantedBy=timers.target
EOT
$ run0 systemctl daemon-reload
$ run0 systemctl enable octarchive-tangled.timer --now
```

</details>

Note that this will create a fresh directory every time you run the backup, which might fill up your disk space quite quickly; if you want to instead remove the old backup every time you do a new one, append `--timestamp current` to the `ExecStart` line of the service. If you'd like to clone from multiple GitHub/Forgejo/Tangled accounts, simply set up a new timer for each.

You should find the repos in `/root/.local/share/octarchive`, in a folder structure that looks like this:

```plaintext
/root/.local/share/octarchive/
├── api.github.com
│   └── 1767027067
│       └── pojntfx
│           ├── abizeitung/...
│           ├── adwaita-gtk-ubuntu/...
│           ├── adwaita-gtk-ubuntu-legacy/...
│           ├── ...
```

For more information, see the [reference](#reference).

🚀 **That's it!** We hope you enjoy using Octarchive.

## Reference

### Command Line Arguments

```shell
$ octarchive --help
Usage of octarchive:
  -api string
        GitHub/Forgejo/Tangled API endpoint to use (can also be set using the FORGE_API env variable) (default "https://api.github.com/")
  -concurrency int
        Maximum amount of repositories to clone concurrently (default 24)
  -dry-run
        Do everything except clone the repos
  -dst string
        Base directory to clone repos into (default "/home/pojntfx/.local/share/octarchive")
  -exclude-archived
        Do not clone archived repos (Tangled repos have no archived state, so the flag has no effect there)
  -exclude-orgs value
        Comma-separated list of orgs to not clone
  -exclude-private
        Do not clone private repos (Tangled private repos are not supported, so they are always skipped)
  -fresh
        Clear timestamp directory before starting to clone
  -handle string
        Handle to clone repos for, required for tangled and without a token (can also be set using the FORGE_HANDLE env variable)
  -maintain
        Clone and update working copies in the --dst directory instead of writing a timestamped snapshot
  -orgs
        Also clone repos of all orgs that the user is part of
  -retries int
        Maximum number of retry attempts for each clone operation (default 3)
  -shallow
        Perform a shallow clone with depth=1 and only the main branch
  -timestamp string
        Timestamp to use as the directory for this clone session (default "1767027019")
  -token string
        GitHub/Forgejo API access token (can also be set using the FORGE_TOKEN env variable)
  -token-file string
        Path to a file that contains the GitHub/Forgejo API access token
  -type string
        Forge type to use (github, forgejo, tangled) (can also be set using the FORGE_TYPE env variable) (default "github")
  -verbosity string
        Log level (debug, info, warn, error) (default "info")
```

### Environment Variables

You can set the following environment variables, which correspond to the values that can be set using the following flags:

| Environment Variable | Flag      |
| -------------------- | --------- |
| `FORGE_API`          | `--api`   |
| `FORGE_TOKEN`        | `--token` |
| `FORGE_TYPE`         | `--type`  |

## Acknowledgements

- [go-git/go-git](https://github.com/go-git/go-git) provides the Git library.
- [Font Awesome](https://fontawesome.com/) provides the assets used for the icon and logo.

## Contributing

To contribute, please use the [GitHub flow](https://guides.github.com/introduction/flow/) and follow our [Code of Conduct](./CODE_OF_CONDUCT.md).

To build and start a development version of Octarchive locally, run the following:

```shell
$ git clone https://github.com/pojntfx/octarchive.git
$ cd octarchive
$ make depend
$ make && sudo make install
$ export FORGE_TOKEN='mygithubtoken'
$ octarchive
```

Have any questions or need help? Chat with us [on Matrix](https://matrix.to/#/#octarchive:matrix.org?via=matrix.org)!

## License

Octarchive (c) 2026 Felicitas Pojtinger and contributors

SPDX-License-Identifier: AGPL-3.0
