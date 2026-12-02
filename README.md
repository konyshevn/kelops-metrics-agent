
# kelops-metrics-agent

The agent collects system metrics (CPU, memory, disks) and your own metrics from scripts, and sends them to Kelops via `POST /api/v1/telemetry` (a `metrics` array). A single Go binary, no dependencies on the server.

## Quick start

### Where to get the distribution

Ready-made archives are in the **`dist`** directory. Archive name: `kelops-metrics-agent-<version>-<OS>-<architecture>.zip`. The version is the build date, for example `2026.11.30`.

| Platform | Archive |
|----------|---------|
| Linux, regular servers (x86-64) | `...-linux-amd64.zip` |
| Linux on ARM (Raspberry Pi, AWS Graviton) | `...-linux-arm64.zip` |
| Windows (x86-64) | `...-windows-amd64.zip` |
| Windows on ARM | `...-windows-arm64.zip` |

Current version: `/dist/VERSION`. Checksums: `/dist/SHA256SUMS` (to verify: `sha256sum -c SHA256SUMS --ignore-missing`).

The API key (`klp_...`) is available in Kelops on the API Keys page.

### Installation on Linux (systemd, root required)

```
VERSION=$(curl -fsSL https://raw.githubusercontent.com/konyshevn/kelops-metrics-agent/master/dist/VERSION)
ARCH=amd64           # or arm64

curl -LO https://raw.githubusercontent.com/konyshevn/kelops-metrics-agent/master/dist/kelops-metrics-agent-${VERSION}-linux-${ARCH}.zip
unzip kelops-metrics-agent-${VERSION}-linux-${ARCH}.zip
cd kelops-metrics-agent-${VERSION}-linux-${ARCH}
sudo ./install.sh --key klp_...
```

The `--endpoint https://...` parameter is optional: Kelops is used by default. The installer creates the system user `kelops-metrics-agent`, installs the binary to `/usr/local/bin`, the config to `/etc/kelops/metrics-agent.yaml`, the directory for custom metrics `/etc/kelops/checks.d`, and a systemd service, then starts it.

Check: `systemctl status kelops-metrics-agent`, logs: `journalctl -u kelops-metrics-agent -f`. You can see what is collected without sending it: `sudo -u kelops-metrics-agent /usr/local/bin/kelops-metrics-agent --dry-run`.

### Installation on Windows (PowerShell as administrator)

Download and unpack the archive, go to the unpacked folder and run the installer:

```
$Version = (Invoke-RestMethod https://raw.githubusercontent.com/konyshevn/kelops-metrics-agent/master/dist/VERSION).Trim()
$Arch = "amd64"      # or arm64
$Name = "kelops-metrics-agent-$Version-windows-$Arch"

Invoke-WebRequest "https://raw.githubusercontent.com/konyshevn/kelops-metrics-agent/master/dist/$Name.zip" -OutFile "$Name.zip"
Expand-Archive "$Name.zip" .
cd $Name
powershell -ExecutionPolicy Bypass -File .\install.ps1 -Key klp_...
```

The `-Endpoint https://...` parameter is optional.

**Everything lives in one folder next to the binary**, by default `C:\Program Files\kelops-metrics-agent` (a different one can be set with the `-InstallDir` parameter):

```
kelops-metrics-agent.exe
metrics-agent.yaml      config (created on first installation)
config.example.yaml     example config (updated on every installation)
checks.d\               custom metrics: scripts .ps1, .bat, .cmd, .exe
agent.log               agent log
examples\               example scripts
```

The agent runs as the scheduled task `KelopsMetricsAgent`: at system startup, as SYSTEM, restarting on failure. Only SYSTEM and administrators get access to the folder (the config contains the key). Check: `Get-ScheduledTask KelopsMetricsAgent`, the `agent.log` log in the installation folder, preview: `& "C:\Program Files\kelops-metrics-agent\kelops-metrics-agent.exe" --dry-run`.

After a few seconds the metrics will appear on the Metrics page in Kelops.

## Updating

1. Download the current version (the number is in `/dist/VERSION`) and unpack the archive.
2. Run the installer **without parameters**.

```
# Linux
sudo ./install.sh

# Windows (PowerShell as administrator)
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

What happens during an update:

- the binary is replaced, the agent is stopped and started again;
- a new example config is placed (`/etc/kelops/metrics-agent.yaml.example` on Linux, `config.example.yaml` next to the exe on Windows): it describes the new parameters;
- **the current config is not changed**, you don't need to enter the key again;
- your own scripts in `checks.d` are not touched.

The installed agent's version is shown by `kelops-metrics-agent --version`. If the new version added parameters, compare your config with the example.

## Uninstallation

```
# Linux
sudo systemctl disable --now kelops-metrics-agent
sudo rm /etc/systemd/system/kelops-metrics-agent.service /usr/local/bin/kelops-metrics-agent
sudo rm -r /etc/kelops            # together with the config and scripts; optionally: sudo userdel kelops-metrics-agent

# Windows (PowerShell as administrator): stop and remove from the scheduler; files remain in the folder
powershell -ExecutionPolicy Bypass -File .\install.ps1 -Uninstall
```

## What is collected

All values are gauges; the host is taken from the config (the machine name by default).

| Metric | Unit | Labels |
|--------|------|--------|
| `cpu.percent` | % | |
| `mem.used_percent` | % | |
| `mem.used_bytes`, `mem.total_bytes` | bytes | |
| `disk.free_percent` | % | `mount` |
| `disk.free_bytes`, `disk.total_bytes` | bytes | `mount` |

Disks: physical partitions only. Skipped: tmpfs, overlay, squashfs, `/snap`, `/var/lib/docker`, `/run`, `/boot/efi`, zero-size partitions, and repeated mount points of the same device are collapsed to the shortest one. To collect only what you need, set `disk.include_mounts`.

## Config

Default path: `/etc/kelops/metrics-agent.yaml` (Linux) and `metrics-agent.yaml` next to the exe (Windows); a different path is set with the `-config` flag. All parameters, with comments, are in `config.example.yaml`.

Only `api_key` is required. `endpoint` is optional: Kelops is used by default, and an address without a path (`https://ingest.example.com`) automatically gets the path `/api/v1/telemetry`. Relative paths in the config (`checks.dir`, `log_file`) are resolved from the config's folder. Unknown keys and values outside the allowed limits cause a startup error; durations are written with a unit (`30s`). Environment variables are not used.

`log_file` duplicates the log to a file (up to 10 MB, then the old one is saved as `<file>.1`). On Linux the log goes to journald; on Windows the installer sets `agent.log`.

The file with the key must be inaccessible to other users (on Linux `chmod 640`, otherwise the agent will write a warning).

## Custom metrics

In the `checks.dir` directory, one executable file = one metric. The agent runs the file on a schedule, reads **one number from stdout**, and sends it. The file name without the extension becomes the metric name (`queue_length.sh` → `queue_length`, converted to lowercase, allowed characters are `a-z 0-9 _ . -`).

New files are picked up without a restart (the directory is scanned every 30 seconds). A metric can be disabled by removing the execute bit (`chmod -x`).

Optional settings: a comment line within the first 10 lines of the file (`#`, `//`, `::` or `REM`):

```
# kelops: type=counter unit=ms interval=30s title="Response time"
```

| Key | Values | Default |
|-----|--------|---------|
| `type` | `gauge` or `counter` | `gauge` |
| `unit` | up to 32 bytes, for example `ms`, `bytes`, `count` | empty |
| `title` | up to 128 bytes, in quotes if it contains spaces | empty |
| `interval` | from `10s` to `1h` | `checks.default_interval` |

Rules:

- Output: one finite number (`42`, `412.5`, `1e3`), exit code 0. Everything else (text, two numbers, empty output, non-zero code) is treated as an error: the data point is skipped and the reason is written to the log. For `counter` the value is non-negative.
- Timeout `checks.timeout` (10 s), after which the process is killed together with its children (Linux). No more than 4 scripts run at the same time.
- Run without a shell, with the agent's privileges. Windows: `.ps1` (PowerShell), `.bat`, `.cmd`, `.exe`; scripts are placed in `checks.d` next to the exe.
- **Security (Linux):** the agent does not run a file, or the whole directory, if they are writable by the group or by everyone, are owned by someone other than root or the agent's user, and also does not run symbolic links. Otherwise anyone who could plant a file would execute code as the agent. The installer creates the directory owned by root.
- Examples: `examples/checks.d/`.

You can test scripts with the command `kelops-metrics-agent --dry-run`: it will run them and show the result.

## Sending a single metric

For cron, deployment scripts, and applications:

```
kelops-metrics-agent push [flags] <name> <value>
kelops-metrics-agent push --type counter --unit count orders_total 1520
kelops-metrics-agent push --label route=/pay --unit ms response_ms 412
```

Flags: `-config`, `--type`, `--unit`, `--title`, `--host`, `--label key=value` (repeatable). The key and address are taken from the config, so it must be run as a user who can read it (on Linux `sudo` or the `kelops-metrics-agent` group, on Windows PowerShell as administrator). The exit code is 0 only if the metric was accepted.

## How the agent delivers data

- System metrics every `interval`, first data 2 seconds after startup. The queue is sent in batches of up to 1000 points every 5 seconds.
- If ingest is unavailable (network, 5xx, 429, 503), points are kept in memory up to `buffer` (10 minutes by default, no more than 50000 points, old ones are evicted) and are resent: the pause grows from 1 s to 60 s; with `Retry-After` the agent waits for the specified time.
- 401 and 403 (invalid key): points remain in the buffer, the reason is written to the log; after the key is fixed they will be sent.
- 400 and 413: the request is rejected permanently, points are discarded, the reason is written to the log.
- If ingest rejected some of the points (`ITEMS_REJECTED`), the reason for the first one is written to the log.
- On shutdown (SIGTERM) the agent tries to send the rest of the queue within 5 seconds.

Ingest-side limits: metric name `a-z 0-9 _ . -` up to 200 bytes; up to 8 labels; no more than 1000 series per project (series = metric + host + labels). The `mount` label creates a separate series for each partition, so keep the limit in mind when you have many hosts.

## Flags

| Flag | What it does |
|------|--------------|
| `-config path` | path to the config (default: see "Config") |
| `--dry-run` | one collection of everything (system metrics and scripts), output to the screen, nothing is sent; works without a config |
| `--once` | one collection and send, then exit |
| `--version` | version |

## Building distributions

Requires `go` and `zip` (Linux, macOS, WSL or Git Bash):

```
go mod tidy        # once: pulls dependencies and creates go.sum
./build.sh         # version = today's date, for example 2026.11.30
./build.sh 2026.12.05    # or set the version explicitly
```

The version is set **only here**: the script passes it to the binary (`-X main.version`) and into the archive names; there is no need to edit it in the source code.

The `dist/` directory will contain archives for `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`, as well as `SHA256SUMS` (sums of all archives in `dist/`) and `VERSION` (the last built version). Old archives in `dist/` are kept. Another platform (for example, macOS) can be added in the `PLATFORMS` variable at the top of `build.sh`.

Each archive contains one folder `kelops-metrics-agent-<version>-<OS>-<architecture>/` with the binary, the installer (`install.sh` and the service file for Linux, `install.ps1` for Windows), `config.example.yaml`, this README, and example scripts.

## Tests

```
gofmt -l .
go vet ./...
go test ./...
```

The script tests (`internal/checks`) use `/bin/sh` and do not run on Windows.

## Structure

- `main.go`, `push.go`, `logfile.go`: startup, flags, the `push` command, logging to a file
- `build.sh`: building distributions into `dist/`
- `install.sh`, `install.ps1`, `kelops-metrics-agent.service`: installers and the service
- `internal/config`: reading and validating YAML
- `internal/collect`: system metrics (gopsutil)
- `internal/checks`: scripts (discovery, header, execution, permission checks)
- `internal/sender`: sending, buffer, retries
- `internal/metric`: data point model
