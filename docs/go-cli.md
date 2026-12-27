# KIKI OPS Go CLI

Build with `go build -o kikiops ./cmd/kikiops` (on Windows, use `kikiops.exe`). The CLI connects to the existing Go API. It uses the same server-side permissions and job lifecycle as Web UI.

```sh
export KIKI_OPS_URL=http://127.0.0.1:8090
kikiops health
kikiops nodes list
kikiops inventories list
kikiops llm status
kikiops jobs generate --title 'Read hostname' --inventory lab --group kiki_go_test --prompt 'Collect hostname using ansible.builtin.setup'
kikiops jobs get <id>
kikiops jobs validate <id>
kikiops jobs dry-run <id>
kikiops jobs approve <id> --yes
kikiops jobs run <id> --yes
kikiops jobs logs <id> -o json
kikiops nodes collect lab:example-test-vm --hours 1 --lines 20
kikiops k8s diagnose kiki-go-test
```

For authenticated deployments, set `KIKI_OPS_TOKEN` to a session token or obtain it from `kikiops auth login USER` via password stdin. Avoid recording the token in terminal history or logs. Use HTTPS for non-loopback authenticated endpoints. Run `kikiops auth logout` to revoke the token and clear the environment variable afterwards. `-o json` supports scripting. Approve and run require explicit `--yes`; failed work returns a non-zero exit code. The platform server continues to enforce authorization and workflow states.
