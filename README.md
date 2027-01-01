<p align="center"><img src="app/static/kiki-ops.svg" width="88" height="88" alt="KIKI OPS"></p>

# KIKI OPS

**Ansible 자동화 및 인프라 운영**

**한국어** · [English](README.en.md) · [공식 사이트](https://www.dustbox.kr/kiki-ops/) · [관리자 매뉴얼](docs/admin-guide.ko.md) · [Go CLI](docs/go-cli.md)

[![Build main](https://github.com/tangt64/KIKI-InfraOps-Platform/actions/workflows/build.yml/badge.svg?branch=main)](https://github.com/tangt64/KIKI-InfraOps-Platform/actions/workflows/build.yml) · [v1.1.0-beta.4](https://github.com/tangt64/KIKI-InfraOps-Platform/releases/tag/v1.1.0-beta.4) · [안정 버전 v1.0.0](https://github.com/tangt64/KIKI-InfraOps-Platform/releases/tag/v1.0.0)

Ansible 작업을 한국어로 작성하고 검증·모의 실행·승인·실행·로그 확인까지 한 화면에서 관리하는 운영 도구입니다. Go CLI에서도 같은 작업 이력과 권한 정책을 사용합니다.

> **베타 안내** — v1.1.0-beta.4은 한국어 요청에서 Task별 경로를 분리하고, 러너 문서에 따라 중첩 옵션을 검증합니다. 필수값이 불명확하면 확인을 요청합니다. 운영 배포 전에 별도 환경에서 테스트하세요.

[Linux AMD64 설치 파일](https://github.com/tangt64/KIKI-InfraOps-Platform/releases/download/v1.1.0-beta.4/kiki-ops-linux-amd64-1.1.0-beta.4.tar.gz) · [SHA-256](https://github.com/tangt64/KIKI-InfraOps-Platform/releases/download/v1.1.0-beta.4/kiki-ops-linux-amd64-1.1.0-beta.4.tar.gz.sha256) · [릴리스 노트](docs/releases/v1.1.0-beta.4.ko.md)

## 주요 기능

- **작업 구성** — 러너의 Ansible 문서로 중첩 옵션과 반복 항목을 입력합니다. 한국어 요청으로 만든 초안은 모듈과 대상 호스트를 직접 확인하세요.
- **검증과 승인** — YAML을 검증하고 모의 실행 결과를 검토한 뒤 승인합니다. 모듈에 따라 모의 실행 범위가 달라집니다.
- **실행과 복구** — 로컬 또는 SSH 러너에 작업을 할당하고 실시간 로그를 확인합니다. 복구 기능을 켜면 컨트롤러 재시작 후 진행 중인 실행에 다시 연결합니다. 러너 재부팅으로 종료 기록이 사라지면 중단으로 표시합니다.
- **운영과 진단** — 일정과 감사 기록을 확인하고 SSH 로그와 Kubernetes 리소스를 조회합니다. AI 진단에는 별도 모델 연결이 필요합니다.

## Linux 설치

전용 일반 사용자 계정과 사용자 systemd, Python 3.9 이상, PostgreSQL 서버 및 클라이언트 도구가 필요합니다. Playbook 실행에는 Ansible과 ansible-lint를 준비하세요. 소스 빌드에는 Go 1.25.9 이상이 필요합니다.

아래 명령은 Linux AMD64용 베타 배포 파일의 체크섬을 확인한 후 설치합니다.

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

설치 중 `opsadmin` 비밀번호를 설정하고 [로컬 콘솔](http://127.0.0.1:8090/main)에 로그인하세요. 초기 인벤토리는 비어 있으며 자체 가입은 꺼져 있습니다. 외부 접속에는 HTTPS 리버스 프록시를 사용하세요.

## CLI로 시작하기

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

첫 작업은 전용 테스트 호스트 한 대와 `ansible.builtin.ping`으로 시작하세요. 대상과 YAML을 확인하고 검증과 모의 실행을 마친 뒤 승인·실행하세요.

## 백업과 업데이트

GnuPG 2.2 이상을 준비하고 백업 키는 설치 경로 밖에 보관하세요. 키 생성은 최초 한 번만 수행합니다.

```bash
export KIKI_BACKUP_KEY_FILE="$HOME/.kiki-backup-key"
python3 "$admin" keygen
python3 "$admin" backup
```

업데이트와 복원은 점검 시간에 진행하세요. 키 별도 보관, 복원 경로와 롤백 제한은 [관리자 매뉴얼](docs/admin-guide.ko.md)을 참고하세요.

## 개발 환경

Go 1.25.9 이상 및 PostgreSQL이 필요합니다. 저장소 루트에서 기존 `.env`를 공유하며, 프로세스 환경변수가 우선합니다.

```bash
export KIKI_GO_STANDALONE=true
export KIKI_GO_ADDR=127.0.0.1:8090
go run ./cmd/server migrate
go run ./cmd/server
```

[Go 관리 콘솔](http://127.0.0.1:8090/)에서 로그인합니다. 기존 PostgreSQL 및 SQLite 계정 파일을 사용할 수 있으며, `migrate`는 초기 스키마와 지원되는 Alembic 버전을 업그레이드합니다.

필요에 따라 별도 프로세스로 Go 워커를 실행합니다.

```bash
go run ./cmd/server collections
go run ./cmd/server monitor
go run ./cmd/server scheduler
```

각 워커는 `--once` 옵션을 지원합니다. Job Scheduler는 예약 시간에 검증과 승인이 필요한 Job을 생성합니다. RAG의 임베딩 계산과 Ansible 실행에는 각각 Python 임베딩 도구와 Ansible CLI가 필요합니다.

| 설정 | 기본값 / 설명 |
| --- | --- |
| KIKI_GO_STANDALONE | `true` (독립 실행), `false` (기존 FastAPI 호환 모드) |
| KIKI_GO_ADDR | `127.0.0.1:8090` |
| KIKI_FASTAPI_URL | `http://127.0.0.1:<APP_PORT>` (호환 모드) |
| DATABASE_URL | PostgreSQL URL (독립 실행 필수) |
| KIKI_AGENT_DB_PATH | `data/kiki_agent.db` (기존 계정 SQLite) |
| RAG_BACKEND | `auto`, `pgvector`, `json` |

`/health/go`에서 Go 서버 상태를 확인하고 `/health/ready`에서 DB와 필요한 테이블을 확인합니다. 호환 모드에서는 아직 전환되지 않은 경로를 기존 FastAPI로 전달합니다.

PostgreSQL 기반 Podman 배포는 Go 전용 `Containerfile.golang`를 기본 사용합니다. 기존 Python 배포가 필요한 경우 `KIKI_BACKEND=python`으로 선택합니다. 기존 PostgreSQL 볼륨 및 데이터 마운트를 재사용하며, `ENABLE_COLLECTION_WORKER`, `ENABLE_MONITOR_WORKER`, `ENABLE_JOB_SCHEDULER`를 `true`로 지정하면 각 워커를 실행합니다.

```bash
KIKI_BACKEND=go ENABLE_COLLECTION_WORKER=true ENABLE_MONITOR_WORKER=true ENABLE_JOB_SCHEDULER=true bash scripts/up_with_postgres.sh
```

Go 테스트는 `go test ./cmd/server`로 실행합니다. 격리된 테스트 PostgreSQL의 주소를 `KIKI_TEST_POSTGRES_URL`에 지정하면 네이티브 스키마 및 작업 흐름 통합 테스트도 실행합니다. `KIKI_TEST_PGVECTOR_URL`은 별도의 pgvector 통합 테스트용 PostgreSQL 주소입니다.
Go 컨테이너는 CPU 임베딩용 PyTorch를 기본 설치하며, GPU 임베딩을 사용하는 경우 `TORCH_INDEX_URL` 빌드 인자로 해당 PyTorch 패키지 인덱스를 지정할 수 있습니다.

## Podman 빌드 및 실행

### 단일 컨테이너

`.env`를 먼저 준비합니다.

```bash
cp .env.example .env
podman build -t kiki-ops:v1 .
podman run --replace --rm -it \
  --name kiki-ops \
  --env-file .env \
  -p 127.0.0.1:8000:8000 \
  -v ./data:/app/data:Z \
  -v ./inventories:/app/inventories:Z \
  kiki-ops:v1
```

동일 동작을 스크립트로 실행:

```bash
scripts/run_podman.sh
```

### PostgreSQL 포함 Pod

운영에 가까운 테스트는 앱과 PostgreSQL을 같은 Podman pod로 실행합니다.

```bash
cp .env.platform.example .env
./build.sh
```

또는 단계별 실행:

```bash
scripts/build_app.sh
scripts/up_with_postgres.sh
scripts/logs_with_postgres.sh
scripts/down_with_postgres.sh
```

기본 앱 URL은 <http://127.0.0.1:8000> 입니다.

## 개발 확인 명령

통합 테스트에는 격리된 테스트 데이터베이스만 사용하세요.

```bash
go test ./...
go vet ./...
node --test tests/*.test.cjs
```
## 라이선스

자체 코드와 문서는 [MIT](LICENSE), KIKI Infra Agent는 [GPL-3.0-or-later](apps/kiki-infra-agent/LICENSE)를 따릅니다. [적용 범위](NOTICE.md)
