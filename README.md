# Inline

Inline is a terminal workspace for running and monitoring multiple development processes. Every command gets a separate log screen with fast navigation, automatic following, and scrollback.

Procfile is supported as a first-class, drop-in configuration format—not the boundary of what Inline is designed to become.

## Why Inline

- Keep servers, workers, asset builders, tunnels, and log streams in one terminal without mixing their output.
- Give every process an isolated, ANSI-aware log view with line wrapping and bounded scrollback.
- Move between processes with the keyboard or mouse while active logs automatically follow the latest output.
- Stop the complete process tree cleanly when leaving Inline.

## Usage

### Install a release

Install the latest release on macOS or Linux:

```sh
curl -fsSL https://github.com/maful/inline/releases/latest/download/install.sh | sh
```

The installer supports Intel/AMD and ARM64 systems. macOS requires version 13 Ventura or later. The installer places releases in `~/.local/share/inline` and links the active version at `~/.local/bin/inline`; it never requires `sudo`.

To inspect the installer before running it:

```sh
curl -fsSLO https://github.com/maful/inline/releases/latest/download/install.sh
less install.sh
sh install.sh
```

Update a standalone installation at any time:

```sh
inline update
```

`inline upgrade` is an alias. Updates are downloaded into a new versioned directory, checked against the release SHA-256 checksum, and activated only after verification succeeds.

### Install from source

Install the latest tagged version into your Go binary directory:

```sh
go install github.com/maful/inline@latest
```

Re-run that command to update a source installation. When working from a clone, install the current checkout with:

```sh
go install .
```

Alternatively, build a local binary:

```sh
go build -o inline .
```

Print the installed version and distribution channel with:

```sh
inline version
```

### Define your processes

Add a `Procfile` to the project whose processes you want to run:

```procfile
web: bin/rails server
js: yarn build --watch
css: yarn watch:css
worker: bundle exec sidekiq
```

Each non-comment line uses the format `name: command`. Blank lines and lines beginning with `#` are ignored. Process names must be unique.

### Start Inline

From a project containing a `Procfile`, run:

```sh
inline
```

Use `-f` to load a differently named file:

```sh
inline -f Procfile.dev
```

Commands run in the app root, which defaults to the directory containing the Procfile. `inline -f config/Procfile.dev` runs its commands in `config/`.

Use `-d` to choose the app root explicitly. On its own, it also loads `Procfile` from that directory:

```sh
inline -d ../api                  # loads ../api/Procfile, runs commands in ../api
inline -f Procfile.dev -d ../api  # loads ./Procfile.dev, runs commands in ../api
```

An explicit `-f` path is always relative to the directory where Inline was launched, not to `-d`. The header shows the app root, and the Git branch is read from it.

Use `-o` (`--only`) to run some processes, and `-x` (`--except`) to skip some:

```sh
inline -o web,worker              # only web and worker
inline -x release                 # everything except release
inline --except release,worker    # -x release -x worker works too
inline -o web,worker -x worker    # --only first, then --except removes: runs web
```

Processes keep their Procfile order. A name that isn't in the Procfile is an error, so a typo never skips a process silently.

Each process gets its own `$PORT`, so a Procfile written for Foreman or Heroku works unchanged:

```
web: bin/rails server -p $PORT
api: node server.js
```

The first process in the Procfile gets the base port and each next one gets 100 more: with the default base, `web` gets 5100 and `api` 5200. Ports follow the Procfile, not the selection, so `-x web` still runs `api` on 5200, and a restart keeps the same port.

```sh
inline -p 3000                    # web on 3000, api on 3100
PORT=8000 inline                  # an exported $PORT becomes the base
inline -N                         # --no-port: leave $PORT as Inline found it
```

The base is `-p` (`--port`) if given, else the `$PORT` Inline was started with, else 5100. Inline skips 5000, Foreman's default, because macOS uses it for AirPlay Receiver. Commands run through your interactive shell, so a `PORT` exported by your shell startup files overrides the assigned one.

To run Inline directly from this repository without installing it:

```sh
go run . -f Procfile.dev
```

### Navigate the app

| Key | Action |
| --- | --- |
| `↑` / `↓`, `j` / `k` | Select a process |
| `Tab`, `Shift+Tab`, `←` / `→` | Select the next or previous process |
| `1`–`9` | Jump directly to a process |
| `r` | Restart the selected process |
| `c` | Clear logs for the selected process |
| `PgUp` / `PgDn`, `Ctrl+U` / `Ctrl+D`, mouse wheel | Scroll logs |
| `g` / `Home` | Jump to the top and pause following |
| `G` / `End` | Jump to the bottom and resume following |
| `f` | Toggle automatic bottom-follow |
| `v` | Toggle View mode for selecting and copying terminal text |
| `/` | Edit the selected process's log filter |
| `Enter` / `Esc` | Apply or cancel a filter edit |
| `n` / `N` | Select the next or previous filter match |
| `Esc` | Clear the selected process's applied filter |
| `q`, `Ctrl+C` | Stop every process and quit |

Each pane shows the process state, PID, and number of captured lines. Long output wraps to the pane width and reflows when the terminal is resized.

Press `v` to enter View mode. Inline pauses screen updates and returns mouse control to the terminal while processes continue running and their output remains buffered. Drag to select log text, then use the terminal's copy shortcut, such as `Cmd+C` on macOS or `Ctrl+Shift+C` on Linux. Press `v` or `Esc` to return to the live interface and show the latest buffered output. Resizing the terminal also exits View mode.

Filters are case-insensitive literal searches and are kept separately for each process. Filtering only changes the visible lines. Inline retains up to 20,000 lines and 16 MiB of log storage per process, with a 64 MiB limit across all processes. Lines longer than 64 KiB are truncated with a visible marker. ANSI color codes are ignored while matching and preserved when matching lines are displayed.

The output queue holds at most 256 lines. If the UI cannot keep up with a sustained burst, Inline continues draining the managed process and reports how many log lines it dropped.

Inline materializes at most 8 MiB in the active viewport. It shows an omission marker when retained output falls outside that window. Selecting an indexed filter match rebuilds the window around that match.

Inline highlights each indexed occurrence in the matching lines. Press `n` or `N` to select the next or previous occurrence. Selection wraps at both ends. For unusually dense matches, Inline reports the complete count and limits keyboard navigation to the first 10,000 occurrences.

Restarting preserves the selected process's logs and filter, stops its complete process group, and starts the same Procfile command with a new PID. This lets a development server, worker, or watcher reload changes from disk without restarting the rest of the workspace. Changes to the Procfile itself are not reloaded.

When you press `c`, Inline removes the captured lines for the selected process. The selected process stays active. Inline preserves the filter and follow mode for the selected process. Inline captures new output after the clear action.

### Shell commands and output

Commands run through the interactive shell named by `$SHELL`, so shell operators, environment assignments, aliases, and functions from your normal shell setup work normally. Inline falls back to `/bin/sh` when `$SHELL` is unavailable.

Some commands suppress output when stdout is not a terminal. For example, ngrok defaults to logging nothing; add `--log=stdout` to see its connection logs in Inline.

### Process shutdown

Quitting sends `SIGTERM` to every managed process group, including child processes. Inline waits up to two seconds before sending `SIGKILL` to anything still running.

## Development

Inline requires Go 1.27.1 or newer. Install the dependencies and build a development binary from the repository root:

```sh
go mod download
go build -o /tmp/inline .
```

Launch that binary from a project containing the Procfile you want to exercise:

```sh
cd /path/to/project
/tmp/inline
```

Run the complete verification suite before submitting a change:

```sh
go test ./...
go test -race ./...
go vet ./...
go build ./...
```

Test the release configuration locally without publishing:

```sh
goreleaser release --snapshot --clean
```

Publishing a SemVer tag such as `v0.1.0` triggers the release workflow. It tests the repository, creates macOS and Linux archives for AMD64 and ARM64, publishes their checksums and `install.sh` to GitHub Releases, and attests the archives.
