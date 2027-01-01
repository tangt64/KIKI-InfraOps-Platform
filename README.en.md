<p align="center"><img src="app/static/kiki-ops.svg" width="88" height="88" alt="KIKI OPS"></p>

# KIKI OPS

**Ansible automation and infrastructure operations**

[한국어](README.md) · **English** · [Website](https://www.dustbox.kr/kiki-ops/) · [Admin guide](docs/admin-guide.en.md) · [Go CLI (Korean)](docs/go-cli.md)

[![Build main](https://github.com/tangt64/KIKI-InfraOps-Platform/actions/workflows/build.yml/badge.svg?branch=main)](https://github.com/tangt64/KIKI-InfraOps-Platform/actions/workflows/build.yml) · [v1.1.0-beta.4](https://github.com/tangt64/KIKI-InfraOps-Platform/releases/tag/v1.1.0-beta.4) · [Stable v1.0.0](https://github.com/tangt64/KIKI-InfraOps-Platform/releases/tag/v1.0.0)

KIKI OPS is a web console and Go CLI for building, reviewing and running Ansible playbooks. You can assemble modules visually, describe a task in Korean, or work through the CLI. Inspect the generated YAML and the target inventory before approving a run.

> **Beta preview** — v1.1.0-beta.4 checks nested options against runner documentation, keeps paths assigned to their own tasks, and asks for clarification when a required value is unclear. Test this prerelease in an isolated environment before deployment.

[Linux AMD64 installer](https://github.com/tangt64/KIKI-InfraOps-Platform/releases/download/v1.1.0-beta.4/kiki-ops-linux-amd64-1.1.0-beta.4.tar.gz) · [SHA-256](https://github.com/tangt64/KIKI-InfraOps-Platform/releases/download/v1.1.0-beta.4/kiki-ops-linux-amd64-1.1.0-beta.4.tar.gz.sha256) · [Release notes](docs/releases/v1.1.0-beta.4.en.md)

## What you can do

- Build tasks from installed Ansible module documentation. The builder supports nested fields and lists of objects. AI suggestions depend on the configured model and available module documentation.
- Validate YAML, run Ansible in check mode, request approval and inspect execution logs. Check mode coverage depends on the module.
- Queue work on local or SSH runners. With recovery enabled, the controller can reattach to a running execution after a restart. A runner reboot without a recorded exit is reported as interrupted.
- Review workflow dependencies, Git revisions, schedules, notification delivery and audit records.
- Collect SSH logs, inspect Kubernetes resources, and use optional model-assisted diagnostics. External services require separate credentials and connectivity.

## Install on Linux

Use a dedicated **non-root** account with a working systemd user manager. Install Python 3.9+, PostgreSQL server and client tools, and Ansible and ansible-lint for playbook execution. Building from source also requires Bash, GNU coreutils and Go 1.25.9+. The build includes the controller, CLI, SSH runner and heartbeat agent.

The commands below verify the Linux AMD64 beta archive before installation.

```bash
set -e
base=https://github.com/tangt64/KIKI-InfraOps-Platform/releases/download/v1.1.0-beta.4
file=kiki-ops-linux-amd64-1.1.0-beta.4.tar.gz
curl -fLO "$base/$file"
curl -fLO "$base/$file.sha256"
sha256sum -c "$file.sha256"
tar -xzf "$file"
admin=./kiki-ops-1.1.0-beta.4/kiki-admin
python3 "$admin" install --pg-bin "$(pg_config --bindir)"
python3 "$admin" status
```

Set the password for `opsadmin` when prompted. Open [the local console](http://127.0.0.1:8090/main). Install GnuPG 2.2 or later for maintenance. The installer creates a private PostgreSQL cluster, an empty inventory and a loopback-only listener. Self-registration is disabled. Use an HTTPS reverse proxy before offering remote access.

## Try the CLI

```bash
export PATH="$HOME/kiki-ops/current/release/bin:$PATH"
export KIKI_OPS_URL=http://127.0.0.1:8090
kikiops health
read -rs -p 'Password: ' password
export KIKI_OPS_TOKEN="$(printf '%s' "$password" | kikiops auth login opsadmin)"
unset password
kikiops inventories list
kikiops auth logout
unset KIKI_OPS_TOKEN
```

For your first job, add only a dedicated test host, select the ping module, review the target, validate and dry-run the playbook. Approve and execute it only after reviewing the results. The CLI uses the same API and approvals as the browser.

## Backups and updates

```bash
export KIKI_BACKUP_KEY_FILE="$HOME/.kiki-backup-key"
python3 "$admin" keygen  # once only
python3 "$admin" backup
# From a newer, trusted release directory
python3 release-new/kiki-admin update
# Use the exact directory printed by backup
python3 release-new/kiki-admin restore --from-backup "$HOME/kiki-ops/backups/BACKUP_ID.tar.gpg"
```

These operations require a maintenance window. Updates and restores use a separate database and application directory, then switch the active version. Read the [administrator guide](docs/admin-guide.en.md) for recovery on another host, retention, credentials and rollback limits.

## Development

For an existing PostgreSQL database, provide `DATABASE_URL` through the environment. Keep the database URL and local configuration out of version control. The native server loads an existing `.env` without overriding process variables.

```bash
export KIKI_GO_STANDALONE=true KIKI_GO_ADDR=127.0.0.1:8090
go run ./cmd/server migrate
go run ./cmd/server
```

Development mode and the packaged installation have separate configuration. For optional workers use `go run ./cmd/server monitor`, `collections` or `scheduler`. Avoid running an extra scheduler when the embedded scheduler is enabled.

```bash
go test ./...
go vet ./...
node --test tests/*.test.cjs
```

Set `KIKI_TEST_POSTGRES_URL` to a dedicated test database to include the native workflow integration test. Never point destructive test fixtures at production. The Podman workflow is documented in the [Korean README](README.md).

## License

Original KIKI OPS code and docs are [MIT licensed](LICENSE). KIKI Infra Agent retains [GPL-3.0-or-later](apps/kiki-infra-agent/LICENSE). [License scope](NOTICE.md)
