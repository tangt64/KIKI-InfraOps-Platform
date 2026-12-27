# KIKI OPS Agent

이 디렉터리는 KIKI OPS에 내장된 Agent Console과 Agent API 소스입니다. 현재 기본 실행 방식은 루트 FastAPI 앱에 통합해서 쓰는 것입니다.

## 현재 권장 실행

루트에서 실행합니다.

```powershell
$env:DATABASE_URL = "sqlite:///./data/local-dev.db"
.\.venv\Scripts\python.exe -m uvicorn app.main:app --host 0.0.0.0 --port 8000
```

접속:

- Platform: <http://127.0.0.1:8000/>
- Agent Console: <http://127.0.0.1:8000/console/>
- Agent API: <http://127.0.0.1:8000/api/v1/status>

## 구성

| 경로 | 역할 |
| --- | --- |
| `Containers/kiki_agentd.py` | Agent API, auth/history, LLM proxy, runner, K8s/OpenStack/LogOps helper |
| `Containers/kiki-web/` | 브라우저 콘솔 UI |
| `Containers/kiki_openstack.py` | OpenStack helper |
| `Containers/prompts.yaml` | Agent system prompt 설정 |
| `Containers/Containerfile.agent` | Agent API 컨테이너 예시 |
| `Containers/Containerfile.web` | Web Console 컨테이너 예시 |

## 주요 기능

- 로그인/회원 등록
- 사용자별 command history
- 대화, 계획, 생성, 실행 UI
- K8s kubeconfig 등록 및 읽기 전용 진단
- OpenStack `clouds.yml` 등록
- LogOps 서버 등록, inventory 동기화, 분석 Job 생성
- Safe Ansible Runner

## 독립 실행이 필요한 경우

통합 앱이 아니라 Agent만 따로 띄울 때만 사용합니다.

Agent API:

```powershell
cd apps\kiki-infra-agent
$env:KIKI_UPSTREAM_LLM_BASE_URL = "http://127.0.0.1:8080"
$env:KIKI_LLM_MODEL = "local-llama"
$env:KIKI_AGENT_DB_PATH = "..\..\data\kiki_agent.db"
$env:WORK_DIR = "..\..\data\kiki-work"
python -m uvicorn kiki_agentd:app --app-dir Containers --host 127.0.0.1 --port 8082
```

Web Console:

```powershell
cd apps\kiki-infra-agent
$env:KIKI_AGENT_BASE_URL = "http://127.0.0.1:8082"
$env:WORK_DIR = "..\..\data\kiki-work"
python -m uvicorn app:app --app-dir Containers\kiki-web --host 127.0.0.1 --port 8090
```

독립 실행 URL:

- Agent API: <http://127.0.0.1:8082/api/v1/status>
- Web Console: <http://127.0.0.1:8090/>

## 환경변수

| 변수 | 설명 |
| --- | --- |
| `KIKI_UPSTREAM_LLM_BASE_URL` | OpenAI 호환 LLM upstream URL |
| `KIKI_LLM_MODEL` | Agent에서 사용할 LLM 모델 |
| `KIKI_LLM_API_KEY` | 필요 시 upstream Authorization에 사용 |
| `KIKI_AGENT_DB_PATH` | auth/history SQLite DB |
| `KIKI_AGENT_BASE_URL` | Web Console이 호출할 Agent API URL |
| `WORK_DIR` | runner output, kubeconfig, clouds.yml 저장 위치 |
| `KIKI_LOGOPS_BASE_URL` | LogOps API URL. 통합 실행에서는 보통 `http://127.0.0.1:8000` |

## 참고

설치, 빌드, 전체 사용 흐름은 루트 [README.md](../../README.md)를 기준으로 관리합니다.
