# KIKI OPS administrator guide

[English README](../README.en.md) · [한국어](admin-guide.ko.md)

## Prepare the host

Use a dedicated Linux account other than root or kiki_app, Python 3.9+, a working systemd user manager, and matching PostgreSQL client and server binaries. The VM test used PostgreSQL 16. The PostgreSQL binary directory must contain initdb, postgres, pg_dump, pg_restore and the standard administration tools. For startup at boot and operation after logout, a host administrator can enable lingering with `loginctl enable-linger ACCOUNT`.

Build with `bash scripts/build_release.sh 1.0.0 ./release-v1` from the repository root. Use trusted packages and backups. The SHA-256 manifest detects corruption but does not authenticate the publisher. Choose a short, unused path without spaces. The last component names the two user units.

## Install and inspect

```bash
ROOT="$HOME/kiki-ops"
ADMIN=./release-v1/kiki-admin
python3 "$ADMIN" --root "$ROOT" install --pg-bin "$(pg_config --bindir)" --port 8090
python3 "$ADMIN" --root "$ROOT" status
curl -fsS http://127.0.0.1:8090/health/ready
curl -fsS http://127.0.0.1:8090/health/go
systemctl --user status kiki-ops kiki-ops-postgres
journalctl --user -u kiki-ops -n 50
```

Use a unique initial password of at least 16 bytes for opsadmin. Supply it at the prompt or via protected stdin. The application listens on loopback. A private PostgreSQL cluster uses a Unix socket and peer authentication. The application connects as a non-superuser role. The service OS account administers the cluster, so do not run untrusted automation under that account.

## Configure

- Edit `$ROOT/current/config.json` using string keys and values. Authentication is required and registration defaults to disabled. Restrict PLATFORM_ADMIN_USERS and PLATFORM_OPERATOR_USERS to existing accounts. If registration is needed, isolate the service before temporarily enabling KIKI_ALLOW_REGISTRATION.
- Start with the empty `$ROOT/current/release/inventories/lab/hosts.yml`. Limit ALLOWED_INVENTORIES and use a test host first. Install Ansible and ansible-lint separately and add their binary directory to PATH. Configure keys, Vault, model access, Git, Kubernetes and notifications separately.
- The embedded scheduler defaults to off. Recoverable SSH routes need compatible binaries on both ends and persistent runner storage. Check actual side effects before replacing any interrupted or unknown job.
- Apply configuration with `systemctl --user restart kiki-ops`. Keep secure cookies enabled and use an HTTPS reverse proxy for external access. Configure WebSocket forwarding and streaming timeouts.

## Backup, upgrade or restore

Choose the required operation individually. Block incoming writes and pause external workers and schedules for the maintenance window. Resolve queued and active jobs first. Reserve room for an additional database, file tree and backup.

```bash
export KIKI_BACKUP_KEY_FILE="$HOME/.kiki-backup-key"
# Run keygen only once. Keep the original key for disaster recovery.
python3 "$ADMIN" --root "$ROOT" keygen
python3 "$ADMIN" --root "$ROOT" backup
SNAP="$ROOT/backups/REPLACE_WITH_BACKUP_ID.tar.gpg"
python3 "$ADMIN" --root "$ROOT" verify --from-backup "$SNAP"
python3 "$ADMIN" --root "$ROOT" prune --days 30 --keep 7
python3 ./release-new/kiki-admin --root "$ROOT" update
python3 "$ADMIN" --root "$ROOT" restore --from-backup "$SNAP"
```

Each snapshot contains a PostgreSQL dump, SQLite accounts, local job files, inventories, application configuration and the release. External keys, model files, remote runner disks, operating system and PostgreSQL installation are separate. New snapshots are encrypted with GnuPG. Replicate the encrypted file and its recovery key to separate protected locations.

An upgrade or restore takes a pre-change snapshot, builds a separate database and file tree, and switches the current link. A restore returns to the saved application version. Later changes remain outside the active generation. Sessions are invalidated. Sign in again. Migration and readiness failures trigger rollback. Power loss and disk failure require manual inspection. Retained generations, databases and backups consume space. Identify the active link and database before any retention cleanup.

## Recover to a fresh location

Use a trusted snapshot and isolate external integrations to avoid managing the same targets from two installations.

```bash
python3 "$ADMIN" --root "$HOME/kiki-dr" install --pg-bin "$(pg_config --bindir)" \
  --port 8091 --from-backup "$SNAP"
python3 "$ADMIN" --root "$HOME/kiki-dr" status
```

Compare job IDs and log hashes, verify login and CLI health, and review inventory and external credentials before resuming workers. For startup failures inspect the user journal, the PostgreSQL path in instance.json, socket permissions, port and free space. If initial installation was interrupted, preserve the failed directory for diagnosis and retry at a fresh location.


## Encryption and retention

Install GnuPG 2.2 or later. New snapshots, including pre-update and pre-restore backups, use symmetric AES-256 encryption and an integrity check. Run keygen once. It writes a hex-encoded 32-byte random secret without overwriting any file. Pass the absolute key path via KIKI_BACKUP_KEY_FILE or --key-file. Keep it outside the instance and release, owned by the service user, mode 0600. Store an independent protected copy away from the backup. A lost key cannot be recovered.

- prune previews files older than 30 days by UTC filename while preserving the latest seven. Adjust --days and --keep. Review and add --apply to remove candidates. Deletion stops if the latest archive cannot be decrypted and verified.
- To hold an archive, create an empty sibling named after the archive plus .keep. Links, legacy plaintext directories, previous databases and generations are excluded. Review them separately.
- Live data and temporary working files are not encrypted by this command. Use encrypted storage, a private TMPDIR and check for residue after abnormal termination. Only supply trusted legacy directories.
- On another host provision PostgreSQL, GnuPG, user services and any external tools. Check absolute paths, SSH trust, certificates, notifications and schedules before allowing any target access. A fresh recovery uses the release in the snapshot.
