# KIKI OPS

**한국어** · [English](README.en.md)

[v1.0.0 릴리스 노트](docs/releases/v1.0.0.ko.md) · [Release notes](docs/releases/v1.0.0.en.md) · [라이선스 범위](NOTICE.md)

자체 코드와 문서는 [MIT](LICENSE), KIKI Infra Agent는 [GPL-3.0-or-later](apps/kiki-infra-agent/LICENSE)를 따릅니다.

Ansible 작업을 한국어로 작성하고 검증·모의 실행·승인·실행·로그 확인까지 한 화면에서 관리하는 운영 도구입니다. Go CLI에서도 같은 작업 이력과 권한 정책을 사용합니다.

[Linux 설치 및 관리자 매뉴얼](docs/admin-guide.ko.md) · [English administration guide](docs/admin-guide.en.md) · [Go CLI](docs/go-cli.md)

### 배포용 빠른 시작

Linux의 전용 일반 사용자 계정에서 실행합니다. PostgreSQL 서버와 관리 도구, Python 3.9 이상, 사용자 systemd가 필요합니다. 소스 빌드에는 Go 1.25.9 이상이 필요합니다.

```bash
bash scripts/build_release.sh 1.0.0 ./release-v1
python3 release-v1/kiki-admin install --pg-bin "$(pg_config --bindir)"
python3 release-v1/kiki-admin status
```

백업·업데이트·복원에 GnuPG 2.2 이상과 인스턴스 외부 키 파일이 필요합니다. 초기 관리자는 `opsadmin`입니다. 설치 중 비밀번호를 입력합니다. 기본 설치는 루프백에서만 수신하고 빈 인벤토리로 시작합니다. 외부 공개 전에는 [관리자 매뉴얼](docs/admin-guide.ko.md)의 HTTPS 및 백업 절차를 확인하세요. 아래 개발용 실행 방법은 별도 경로입니다.

## Go 백엔드 실행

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

표시 이름과 내부 서비스 명칭은 KIKI OPS / kiki-ops로 통일합니다. [명칭 및 기존 설치 호환성](docs/naming.md)을 참고하세요.

> Continuous VM monitoring is available through the Podman-based Prometheus,
> Loki, Grafana, and Alertmanager stack. Ansible deploys node_exporter and
> Grafana Alloy Quadlets, while the existing log collector remains the
> on-demand forensic path. See [VM observability](docs/observability.md).

KIKI OPS은 Ansible 자동화, LLM 기반 플레이북 생성, LogOps/RAG 분석, Kubernetes/OpenStack 접근 설정, 웹 콘솔과 제한형 웹 터미널을 하나로 합친 운영 자동화 콘솔입니다.

## 주요 기능

- 로그인/회원 등록 및 사용자별 작업 히스토리
- 자연어 기반 Ansible Playbook 또는 Role bundle 생성
- Validate, dry-run, 승인 후 run 실행 흐름
- Ansible 실행 결과 실시간 스트리밍
- 웹 UI 작업을 `activity_logs`에 기록하고 LLM 생성 컨텍스트로 재사용
- `/terminal` 제한형 웹 터미널과 `/ws/terminal` WebSocket 실시간 출력
- 터미널 transcript 저장: `data/terminal-transcripts/`
- LogOps RAG: 서버 로그 수집, 분석, 벡터 인덱스, 수정안 생성
- Podman 기반 Prometheus, Loki, Grafana, Alertmanager 실시간 VM 관제
- Ansible 기반 node_exporter·Grafana Alloy Quadlet 배포
- VM 인벤토리 동기화, 상태 스냅샷, 수집 이력, 노드별 LLM 분석
- 비동기 수집 queue, 단일 활성 worker, heartbeat와 웹 기반 스케줄 관리
- Prometheus/Loki 연결 장애를 구분하는 degraded/unreachable/stale 상태
- `multilingual-e5-small` 384차원 임베딩과 JSON/pgvector RAG 저장소
- 전체 화면 RBAC, CSRF 방어, 웹 기반 역할 관리 및 승인 기반 장애 조치
- Go DB migration, 기존 Alembic 스키마 호환, readiness 검사, Alertmanager webhook, 백업·복구
- kubeconfig 및 `clouds.yml` 등록
- K8s 라이브 진단, OpenStack 접근, 장애 센터 메뉴
- 통합 Agent Console: `/console/`

## 화면과 API

스크린샷과 준비사항·사용 순서·주의사항은 **[화면별 사용 가이드](docs/page-guide.md)**를 참고하세요. 로그인부터 전체 주 메뉴와 연결 하위 탭까지 설명하며, 권한·미연결·데이터 부재로 확인하지 못한 기능도 구분합니다.

| 경로 | 용도 |
| --- | --- |
| `/` | 로그인 첫 화면 |
| `/main` | 메인 자동화 요청 화면 |
| `/jobs` | Job 목록 |
| `/jobs/{job_id}` | Job 상세, validate, dry-run, run |
| `/jobs/{job_id}/logs` | 포렌식 로그 수집, VM 스냅샷, RAG 및 수정 제안 |
| `/nodes` | 전체 VM 상태, 인벤토리 동기화, 상태 수집, 노드별 LLM 분석 |
| `/nodes/{node_id}` | 스냅샷·관제 source·LLM 분석 이력 |
| `/rag` | LogOps/RAG 분석 |
| `/prompt` | LLM 프롬프트 직접 실행 |
| `/settings` | LLM, 프롬프트, VM inventory, 역할, 수집 스케줄 설정 |
| `/terminal` | 제한형 웹 터미널 |
| `/console/` | 통합 KIKI Agent Console |
| `/platform/activity` | 웹 활동 로그 API |
| `/ws/terminal` | 터미널 WebSocket |
| `/health` | 상태 확인 |
| `/health/ready` | DB 연결과 필수 schema readiness 확인 |

VM 관제의 설치·설정·운영 절차는 [VM 관제 운영 가이드](docs/observability.md)를,
웹 기반 NoCode 운영 범위와 남은 구현 항목은
[NoCode 운영 검토](docs/nocode-operations.md)를 참고하세요.
배포 규모별 CPU·메모리·디스크, 관리 대상 VM 조건과 네트워크 포트는
[시스템 요구사항](docs/system-requirements.md)에 정리되어 있습니다.
이번 운영 안정화 변경과 업그레이드 체크리스트는
[운영 기능 업데이트](docs/operations-update.md)를 참고하세요.

## WSL2 / Linux에서 빌드·실행

앱과 모델을 **하나의 Podman Pod**로 실행하려면 [Pod 단위 빠른 시작](docs/podman-local.md)을 참고하세요. 기존 Pod를 제거하지 않는 `scripts/start_local_pod.py`와 NVIDIA GPU 옵션을 제공합니다.

아래 SQLite 로컬 실행 예시는 기존 Python 호환 모드입니다. Go 서버는 상단의 PostgreSQL 기반 실행 절차를 사용합니다. Ubuntu 계열 기준입니다. WSL2에서는 아래 명령을 PowerShell이 아닌 배포판의 Bash에서 실행합니다. 저장소는 가능하면 Linux 홈 디렉터리에 두고, Windows에서 만든 `.venv`를 재사용하지 마세요. Python 3.11 이상이 필요하며 컨테이너 기준 버전은 3.11입니다.

```bash
# 저장소 루트에서 실행
sudo apt-get update
sudo apt-get install -y python3 python3-venv python3-dev build-essential libpq-dev openssh-client curl
python3 -m venv .venv-linux
source .venv-linux/bin/activate
python -m pip install --upgrade pip
python -m pip install -r requirements.txt
mkdir -p data

# 개발용 설정: 기존 .env 파일은 덮어쓰지 않습니다.
export DATABASE_URL=sqlite:///./data/linux-dev.db
export DATA_DIR=./data
export APP_ENV=dev
export PLATFORM_REQUIRE_AUTH=true
export CSRF_COOKIE_SECURE=false  # 로컬 HTTP만 해당, HTTPS 운영은 true
export ANSIBLE_EXECUTION_MODE=auto
export PLATFORM_ADMIN_USERS=local-admin
export SECRET_KEY="$(python -c 'import secrets; print(secrets.token_urlsafe(48))')"
export LLM_BASE_URL=http://127.0.0.1:8080/v1
export LLM_MODEL=kiki-ops  # 실제 모델 서버의 모델 ID와 일치시킬 것
alembic upgrade head
python -m uvicorn app.main:app --host 127.0.0.1 --port 8000
```

`http://127.0.0.1:8000/`에 접속해 `local-admin` 계정을 본인 비밀번호로 등록합니다. 관리자 이름은 외부 공개 전에 변경하고 계정을 먼저 생성하세요. 별도 터미널에서 `curl -f http://127.0.0.1:8000/health/ready`로 확인합니다. 종료는 Ctrl+C입니다. 운영용 비밀키는 재시작마다 생성하지 말고 비밀 설정으로 지속 관리하세요.

모델 서버는 별도 프로세스입니다. [llama.cpp 배포](docs/llama-deployment.md)에 따라 먼저 구성하세요. WSL에서 Windows 모델 서버를 이용할 때 `127.0.0.1` 공유 여부는 네트워크 모드에 따라 다릅니다. 접근 가능한 주소를 `LLM_BASE_URL`에 지정하고 인증·방화벽 없이 외부에 노출하지 마세요.

### Podman 이미지 빌드

```bash
sudo apt-get install -y podman
bash scripts/build_app.sh   # Go Containerfile로 kiki-ops:v1 생성
podman images kiki-ops
```

PostgreSQL 포함 실행은 `.env.platform.example`을 참고해 별도 `.env`와 비밀번호를 준비한 뒤 `bash scripts/up_with_postgres.sh`를 사용합니다. 이 스크립트와 `build.sh`는 같은 이름의 기존 Pod를 제거·재생성하므로 실행 중 서비스와 DB 볼륨을 먼저 확인·백업하세요. WSL에서는 Podman 실행 환경이 먼저 준비되어야 합니다.

WSL/Linux에서 앱 실행과 Windows 전용 실습 도구 지원은 별개입니다. Go `/agents`의 `lab_status`, `lab_journal`은 Windows에서 WSL SSH를, Linux에서 네이티브 SSH를 사용합니다. `KIKI_LAB_SSH_KEY`, `KIKI_LAB_KNOWN_HOSTS`, `KIKI_LAB_SSH_TARGET`, `KIKI_LAB_SSH_PORT`로 실습 프로필을 설정할 수 있습니다. OpenStack도 등록된 고정 서버 프로필과 키·호스트 키·서버 CLI가 필요하며 임의 서버를 지원하지 않습니다.

### 에이전트와 아이콘

`/prompt`는 AI 대화 도우미이며 독립 실행 에이전트가 아닙니다. `/agents`는 도구 선택 → 실제 조회 → 결과 해설을 수행하는 제한형 에이전트입니다. 자율 로그 분석(`/rag`)은 AI 진단·검토와 코드 기반 실행 Gate를 결합합니다.

돋보기는 분석·검색, 방패는 검토·정책, 코드 괄호는 설계, 분기 화살표는 도구 선택, 말풍선은 대화·해설, 문서는 로그, 터미널은 SSH·실행, 구름은 클라우드 조회를 뜻합니다. 같은 아이콘이라도 **AI / 규칙 / 도구** 라벨로 구분합니다. `/agents`에서만 실제 실행 이력에 따라 점멸하며 다른 메뉴의 역할 안내는 실행 상태가 아닙니다.

[에이전트 종류·추가 및 작성 방법](docs/slm-agents.md)을 참고하세요.

### 실행 화면

아래는 2026-09-09 로컬 실행 서버(`127.0.0.1:8010`)를 Edge/Playwright로 캡처한 실제 화면입니다. 계정과 운영 데이터가 보이지 않도록 해당 패널만 캡처했습니다. 입력값 `training`, `demo-pod`는 문서용 예시이며 분석·Pod 재생성은 실행하지 않았습니다. 대시보드 상태는 캡처 시점의 응답이지 전체 기능 검증 결과는 아닙니다.

**자율 로그 분석(`/rag`)** — 참여 역할, 18px 체크박스, 입력·버튼·결과 간격을 확인할 수 있습니다.

![자율 로그 분석 데스크톱 실행 화면](docs/screenshots/autonomous-logs-desktop.png)

**에이전트 역할(`/agents`)** — AI 역할, 규칙, 실행 도구를 구분합니다.

![에이전트 역할과 아이콘](docs/screenshots/agent-roles.png)

**연결 대시보드(`/console/#dashboard`)**

![연결 대시보드 서비스 상태](docs/screenshots/dashboard.png)

<details>
<summary>모바일 화면 및 확인 범위</summary>

![390px 모바일 자율 로그 분석 화면](docs/screenshots/autonomous-logs-mobile.png)

- 데스크톱 1440×1100, 모바일 390×844 뷰포트에서 확인했습니다. 이미지는 패널 전체 캡처라 뷰포트보다 길 수 있습니다.
- 체크박스 기본 해제·체크·해제, 로그 소스 선택, Namespace/Pod 입력이 동작했습니다.
- 모바일 가로 넘침, 페이지 실행 오류와 브라우저 콘솔 오류가 없었습니다.
- 실제 자율조치·원격 실행·Linux 이미지 빌드는 이번 화면 검증에 포함하지 않았습니다.

</details>

## 빠른 시작: Windows PowerShell

llama.cpp 모델 서버와 앱을 함께 배포하려면 [llama.cpp 통합 배포](docs/llama-deployment.md)를 참고하세요.

Go 백엔드와 브라우저로 실행합니다. 아래 SQLite 예시는 기존 Python 호환 모드이며, Go 모드는 PostgreSQL 연결을 설정한 후 `go run ./cmd/server migrate`와 `go run ./cmd/server`를 사용합니다.
로그인 및 로그분석 사용법은 [로컬 실행 가이드](docs/local-usage.md)를 참고하세요.

### 1. Python 가상환경 생성

```powershell
python -m venv .venv
.\.venv\Scripts\python.exe -m pip install -U pip
.\.venv\Scripts\python.exe -m pip install -r requirements.txt
```

### 2. 로컬 SQLite로 실행

개발이나 단일 PC 테스트는 SQLite가 가장 간단합니다.

```powershell
$env:DATABASE_URL = "sqlite:///./data/local-dev.db"
$env:APP_PORT = "8000"
$env:ANSIBLE_EXECUTION_MODE = "auto"
.\.venv\Scripts\python.exe -m uvicorn app.main:app --host 0.0.0.0 --port 8000
```

접속:

- <http://127.0.0.1:8000/>
- <http://127.0.0.1:8000/main>
- <http://127.0.0.1:8000/console/>
- <http://127.0.0.1:8000/terminal>

### 3. 현재 실행 중인 서버 재시작 예시

```powershell
$listeners = netstat -ano | Select-String ':8000' | Select-String 'LISTENING'
$pids = @()
foreach ($line in $listeners) {
  $parts = ($line.Line -split '\s+') | Where-Object { $_ }
  if ($parts.Count -ge 5) { $pids += [int]$parts[-1] }
}
$pids | Sort-Object -Unique | ForEach-Object { Stop-Process -Id $_ -Force }

$env:DATABASE_URL = "sqlite:///./data/local-dev.db"
.\.venv\Scripts\python.exe -m uvicorn app.main:app --host 0.0.0.0 --port 8000
```

## 빠른 시작: WSL 또는 Linux

```bash
python3 -m venv .venv
source .venv/bin/activate
python -m pip install -U pip
python -m pip install -r requirements.txt

export DATABASE_URL=sqlite:///./data/local-dev.db
export APP_PORT=8000
export ANSIBLE_EXECUTION_MODE=auto
uvicorn app.main:app --host 0.0.0.0 --port 8000 --reload
```

또는 `.env`를 준비한 뒤:

```bash
cp .env.example .env
KIKI_BACKEND=python bash scripts/run_dev.sh
```

## Ansible 준비

플랫폼은 `ANSIBLE_EXECUTION_MODE` 값에 따라 Ansible 실행 위치를 고릅니다.

| 값 | 동작 |
| --- | --- |
| `auto` | Windows 로컬 `ansible-playbook`이 없으면 WSL 실행 시도 |
| `local` | 현재 OS PATH의 `ansible-playbook` 사용 |
| `wsl` | `wsl.exe -d <배포판>`으로 실행 |

WSL Rocky-9 예시:

```powershell
wsl.exe -d Rocky-9 -- ansible-playbook --version
```

필요 시 환경변수:

```powershell
$env:ANSIBLE_EXECUTION_MODE = "wsl"
$env:ANSIBLE_WSL_DISTRO = "Rocky-9"
```

## Podman 빌드 및 실행

### 단일 컨테이너

`.env`를 먼저 준비합니다.

```bash
cp .env.example .env
podman build -t kiki-ops:v1 .
podman run --replace --rm -it \
  --name kiki-ops \
  --env-file .env \
  -p 8000:8000 \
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

## 주요 환경변수

| 변수 | 기본/예시 | 설명 |
| --- | --- | --- |
| `APP_NAME` | `kiki-ops` | 화면에 표시할 앱 이름 |
| `APP_PORT` | `8000` | 앱 포트 |
| `DATABASE_URL` | `sqlite:///./data/local-dev.db` 또는 PostgreSQL URL | Platform DB |
| `DATA_DIR` | `./data` | Job artifact, transcript, 작업 데이터 |
| `LLM_BASE_URL` | `http://127.0.0.1:8080/v1` | OpenAI 호환 LLM API |
| `LLM_API_KEY` | `dummy` | LLM API Key |
| `LLM_MODEL` | `qwen2.5-coder` | 사용할 모델 이름 |
| `ANSIBLE_EXECUTION_MODE` | `auto` | `auto`, `local`, `wsl` |
| `ANSIBLE_WSL_DISTRO` | `Rocky-9` | WSL 실행 배포판 |
| `WORK_DIR` | `./data/kiki-work` | Agent Console 작업 디렉터리 |
| `KIKI_AGENT_DB_PATH` | `./data/kiki_agent.db` | Agent auth/history DB |
| `KIKI_UPSTREAM_LLM_BASE_URL` | `http://127.0.0.1:8080` | Agent LLM proxy upstream |
| `KIKI_LLM_MODEL` | `local-llama` | Agent LLM 모델명 |

## 사용 흐름

### 1. 로그인

1. `/` 접속
2. 회원 등록 또는 로그인
3. 로그인 쿠키는 Platform UI와 `/console/`에서 함께 사용됩니다.

### 2. 자동화 Job 생성

1. `/main`에서 작업 이름, inventory, 대상 그룹, 요구사항 입력
2. LLM이 playbook 또는 role bundle 생성
3. 생성 결과 확인
4. Validate 실행
5. Dry-run 실행
6. 승인 후 Run 실행
7. 실행 로그와 artifact 확인

### 3. 웹 터미널

`/terminal`은 xterm.js 기반 제한형 콘솔입니다. CDN xterm.js가 차단된 폐쇄망에서는 `/static/xterm-local-adapter.js`가 같은 출력 인터페이스로 대체 렌더링합니다.

허용 명령:

```text
help
ansible --version
kubectl version
openstack --version
job dryrun <job_id>
job run <job_id>
```

보안 정책:

- 자유 shell 비활성화
- 허용된 명령만 실행
- 로그인 쿠키가 없으면 WebSocket 실행 차단
- 실행 transcript는 `data/terminal-transcripts/`에 저장
- activity log에 action, status, transcript path 기록

### 4. 히스토리와 Activity Log

웹에서 수행한 작업은 `activity_logs` 테이블에 저장됩니다. Agent API를 통한 작업은 기존 command history에 남고, `/console/`의 계정 화면에서 두 기록을 합쳐 조회합니다.

기록 대상:

- Job 생성 시작/완료/실패
- Job validate, dry-run, run
- Prompt 실행
- 웹 터미널 명령
- transcript 경로

조회:

```powershell
curl.exe http://127.0.0.1:8000/platform/activity
```

로그인 쿠키가 없는 직접 호출은 `401`이 정상입니다.

### 5. RAG와 로그 분석

- `/rag`: Job별 로그 분석, 벡터 인덱스 생성, RAG 컨텍스트 조회, 수정안 생성
- `/jobs/{job_id}/logs`: 수집 로그 및 RAG 분석 확인
- `playbooks/collect-server-logs.yml`: systemd-journald/server log 수집
- `scripts/build_log_vector_index.py`: 로그 벡터 인덱스 생성
- `docs/log-analysis-course-5day.md`: journald·Kubernetes·RAG·제한형 자율조치를 다루는 5일 실무 과정

### 6. Kubernetes/OpenStack 접근 등록

`/console/`에서 등록합니다.

- `K8s 라이브 진단`: kubeconfig 붙여넣기 또는 업로드
- `OpenStack 접근`: `clouds.yml` 붙여넣기 또는 업로드

저장 위치:

```text
data/agent-work/kubeconfigs/
data/agent-work/openstack/
```

`data/`는 `.gitignore`로 제외되어야 합니다.

## 개발 확인 명령

Python 문법 확인:

```powershell
.\.venv\Scripts\python.exe -B -m py_compile `
  app\main.py `
  app\api\routes_activity.py `
  app\api\routes_terminal.py `
  app\api\routes_jobs.py `
  app\api\routes_prompt.py `
  app\api\routes_ui.py `
  app\services\activity_log.py `
  app\services\prompt_builder.py `
  app\models\activity.py
```

JavaScript 확인:

```powershell
node --check app\static\app.js
node --check app\static\terminal.js
node --check app\static\xterm-local-adapter.js
```

API 확인:

```powershell
curl.exe http://127.0.0.1:8000/health
curl.exe -s -o NUL -w "%{http_code}" http://127.0.0.1:8000/terminal
```

## 문제 해결

### `psycopg2` 오류가 나는 경우

로컬 개발에서 PostgreSQL을 쓰지 않는다면 SQLite URL을 명시합니다.

```powershell
$env:DATABASE_URL = "sqlite:///./data/local-dev.db"
```

PostgreSQL을 쓸 경우 `requirements.txt`의 `psycopg2-binary`가 설치되어야 합니다.

### Ansible 실행이 실패하는 경우

```powershell
wsl.exe -d Rocky-9 -- ansible-playbook --version
```

또는 현재 OS PATH에서:

```powershell
ansible-playbook --version
```

### 터미널이 바로 끊기는 경우

`/terminal`은 로그인 쿠키가 있어야 WebSocket을 유지합니다. 먼저 `/` 또는 `/console/`에서 로그인하세요.

### LLM 응답이 실패하는 경우

```powershell
curl.exe http://127.0.0.1:8080/v1/models
```

`LLM_BASE_URL`, `LLM_MODEL`, `LLM_API_KEY` 값을 확인합니다.

## 보안 주의

- 실제 kubeconfig, `clouds.yml`, SSH 키, inventory 비밀번호를 Git에 커밋하지 마세요.
- `data/`는 작업 결과와 민감한 설정을 포함하므로 Git 추적에서 제외합니다.
- 웹 터미널은 제한형 명령만 허용합니다.
- 운영 변경은 반드시 dry-run과 승인 단계를 거친 뒤 실행하세요.

## 보조 문서

- [SLM 모니터링 에이전트 설정·워커 실행](docs/monitoring.md)

- [웹에서 단일 서버 SSH 인증·연결 테스트·journald 수집](docs/node-ssh-collection.md)

- [docs/integration.md](docs/integration.md): 통합 구조와 내부 경계
- [apps/kiki-infra-agent/README.md](apps/kiki-infra-agent/README.md): 내장 Agent Console 구성




