#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:?usage: build_release.sh VERSION NEW_DIRECTORY}
out=${2:?missing output directory}
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ ]] || exit 2
mkdir -m 700 -- "$out"
mkdir "$out/bin"
export GOOS=linux CGO_ENABLED=0
go build -trimpath -ldflags "-X main.buildVersion=$version" -o "$out/bin/kiki-ops" ./cmd/server
go build -trimpath -o "$out/bin/kikiops" ./cmd/kikiops
go build -trimpath -o "$out/bin/kiki-remote-run" ./cmd/remote-run
go build -trimpath -o "$out/bin/kiki-runner-agent" ./cmd/runner-agent
cp -r --parents app/static app/templates web/templates apps/kiki-infra-agent/Containers/kiki-web/{static,templates} playbooks app/core/config.py app/services/{embedding_service,log_redactor}.py scripts/{embed_query,build_log_vector_index}.py "$out"
cp --parents README.md README.en.md LICENSE NOTICE.md LICENSES/*.txt apps/kiki-infra-agent/LICENSE docs/admin-guide.{ko,en}.md docs/go-cli.md docs/beta3-operations.md docs/releases/*.md "$out"
mkdir "$out/third-party"
go list -deps -f '{{if .Module}}{{if not .Module.Main}}{{.Module.Path}} {{.Module.Version}} {{.Module.Dir}}{{end}}{{end}}' ./cmd/... | sort -u > "$out/.modules"
while read -r module version_tag dir; do
    [[ -n "$module" ]] || continue
    target="$out/third-party/$module"
    mkdir -p "$target"
    find "$dir" -maxdepth 1 -type f \( -iname '*license*' -o -iname 'licence*' -o -iname 'notice*' -o -iname 'copying*' \) -exec cp -- {} "$target/" \;
    [[ -n "$(ls -A "$target")" ]] || { echo "Missing notice for $module" >&2; exit 1; }
    printf '%s %s\n' "$module" "$version_tag" >> "$out/third-party/modules.txt"
done < "$out/.modules"
unlink "$out/.modules"
install -m 700 deploy/kiki-admin.py "$out/kiki-admin"
printf '%s\n' "$version" > "$out/VERSION"
(cd "$out" && python3 kiki-admin manifest)
echo "$out ready"
