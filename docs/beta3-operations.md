# Beta 3 operations

Production accounts without a configured role default to viewer. Assign operators explicitly
before upgrading. A stored role overrides environment membership. Invalid roles resolve to viewer.

## Optional service secrets

Use the service account and a private home directory. For the default installation run
`python3 kiki-admin keygen --key-file "$HOME/.kiki-ops.service-key"` once.
For another root use the same parent directory and a key named .<root-name>.service-key.
Keep this key separate from the backup key. Pipe the complete JSON object from a trusted
secret manager to `python3 kiki-admin set-secrets` with the same --root as the installation.
This replaces the entire encrypted map. Supported fields are LLM_API_KEY, KIKI_WEBHOOK_TOKEN,
PLATFORM_INTERNAL_API_KEY and KIKI_PEER_TOKEN_ followed by uppercase letters, digits or underscores.
Remove duplicate plaintext settings after migrating. Restart the instance in a maintenance window
and verify status and runner heartbeats. Old releases ignore this store.

The encrypted file service-secrets.gpg lives directly under the instance root and overrides
generation config. Generation restore does not restore or rotate it. Back up that file separately
and escrow its key independently. On a new host restore both before starting the service.
Missing keys or corrupt ciphertext prevent startup when the encrypted file is present.
This protects stored values, not the environment of a running service.

## Verification

Run go test ./..., go vet ./..., go test -race ./cmd/server ./cmd/runner-agent ./cmd/remote-run,
python3 tests/test_release_backup.py and node --test tests/*.test.cjs on Linux.
For upgrades test a verified previous archive with an empty inventory and a separate database,
port and systemd unit. Restore the encrypted backup, check its version, then repeat the upgrade.
Keep real credentials and VM test logs out of Git.
