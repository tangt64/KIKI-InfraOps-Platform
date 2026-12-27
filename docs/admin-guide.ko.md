# KIKI OPS 관리자 매뉴얼

[한국어 README](../README.md) · [English](admin-guide.en.md)

## 설치 전

전용 Linux 일반 계정, Python 3.9 이상, systemd 사용자 관리자, 같은 버전의 PostgreSQL 서버와 클라이언트 도구를 준비합니다. PostgreSQL 16에서 검증했습니다. `initdb`, `postgres`, `pg_dump`, `pg_restore` 등이 같은 디렉터리에 있어야 합니다. root와 kiki_app 계정은 사용하지 않습니다. 사용자 서비스가 로그아웃이나 호스트 재부팅 후에도 실행돼야 한다면 관리자가 해당 계정에 대해 `loginctl enable-linger 계정명`을 설정합니다.

소스 빌드는 저장소 루트에서 `bash scripts/build_release.sh 1.0.0 ./release-v1`로 실행합니다. 신뢰할 수 있는 빌드 결과만 사용합니다. 파일 체크섬은 손상을 검출하지만 배포자 신원을 보증하지 않습니다. 설치 경로는 공백 없는 짧은 절대 경로를 사용합니다. 마지막 디렉터리 이름으로 사용자 서비스 두 개를 생성하므로 기존 서비스와 겹치지 않는 이름을 정합니다.

## 설치와 상태 확인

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

첫 설치에만 16바이트 이상의 초기 관리자 암호를 입력합니다. `opsadmin`으로 로그인합니다. 명령행 인수에 암호를 적지 않습니다. 웹은 127.0.0.1에서만 수신하고 DB는 전용 Unix 소켓과 peer 인증을 사용합니다. 현재 버전은 `current/release/VERSION`에서 확인합니다. DB 사용자 kiki_app은 전용 클러스터의 일반 역할입니다. 서비스 OS 계정은 해당 클러스터의 관리자이므로 이 계정으로 신뢰하지 않는 Playbook을 실행하지 않습니다.

## 운영 설정

- `$ROOT/current/config.json`은 문자열 키와 문자열 값으로 작성합니다. 인증은 항상 사용하며 기본 회원가입은 차단됩니다. `PLATFORM_ADMIN_USERS`와 `PLATFORM_OPERATOR_USERS`에는 실제 등록한 사용자만 지정합니다. 계정을 추가해야 할 때만 외부 접근을 차단한 상태에서 `KIKI_ALLOW_REGISTRATION`을 잠시 켭니다.
- `$ROOT/current/release/inventories/lab/hosts.yml`은 비어 있습니다. 전용 테스트 호스트로 먼저 확인하고 `ALLOWED_INVENTORIES`를 제한합니다. Ansible과 ansible-lint는 별도 설치 후 `PATH`에 실행 파일 디렉터리를 추가합니다. SSH 키와 Vault, LLM, Git, 알림, Kubernetes 인증 정보는 별도 관리합니다.
- `KIKI_EMBEDDED_SCHEDULER`는 기본 꺼짐입니다. 복구 가능한 SSH 러너는 양쪽 바이너리를 업데이트하고 영속 상태 디렉터리와 `KIKI_RUNNER_ROUTES`를 설정합니다. `INTERRUPTED`나 `RESULT_UNKNOWN` 상태에서는 실제 변경을 확인하기 전 작업을 복제하지 않습니다.
- 변경 후 `systemctl --user restart kiki-ops`를 실행합니다. 외부 접근은 HTTPS 역방향 프록시를 사용하고 쿠키 보안 설정을 유지합니다. 웹소켓과 실시간 출력에는 프록시 버퍼링 및 타임아웃도 확인합니다.

## 백업·업데이트·복원

다음 세 작업은 필요한 것만 개별 실행합니다. 새 요청을 차단하고 외부 워커와 예약을 중지해 점검 시간을 확보합니다. 미해결 실행 또는 대기열이 있으면 진행하지 않습니다. 전체 데이터 복사본과 새 DB를 보관할 여유 공간을 확인합니다.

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

백업에는 DB 논리 덤프, 계정 SQLite, 작업 산출물, 인벤토리, config.json과 실행 버전이 포함됩니다. 외부 SSH 키, 외부 모델, 러너의 원격 디스크, 운영체제와 PostgreSQL 도구는 포함되지 않습니다. 신규 백업은 GnuPG로 암호화됩니다. 백업과 복구 키를 서로 다른 보호된 저장소에 보관합니다.

업데이트와 복원은 실행 직전 백업 후 별도 DB와 디렉터리를 생성합니다. 복원하면 백업 시점 버전으로 돌아가며 이후 데이터는 새 활성 환경에 나타나지 않습니다. 세션은 만료되므로 다시 로그인합니다. 마이그레이션 또는 상태 검사 실패 시 이전 환경을 다시 시작합니다. 전원 차단이나 디스크 장애는 자동 롤백 범위 밖입니다. 이전 세대와 백업은 자동 삭제하지 않습니다. `current` 대상과 DB 이름을 대조하고 보존 정책에 따라 정리합니다.

## 새 경로에서 재해 복구

외부 연동이 차단된 환경에서 검증한 백업을 사용합니다. 기존 인스턴스와 동일한 대상을 동시에 관리하지 않도록 합니다.

```bash
python3 "$ADMIN" --root "$HOME/kiki-dr" install --pg-bin "$(pg_config --bindir)" \
  --port 8091 --from-backup "$SNAP"
python3 "$ADMIN" --root "$HOME/kiki-dr" status
```

복원 후 계정 로그인, CLI health, 최근 작업 ID와 로그 해시, 대상 인벤토리를 대조합니다. 외부 의존성 경로와 인증 정보를 확인한 뒤 워커를 재개합니다. 서비스가 시작되지 않으면 사용자 서비스 로그와 `$ROOT/instance.json`의 PostgreSQL 경로, 포트, 디스크 공간, 소켓 권한을 확인합니다. 설치가 중간에 멈추면 기존 디렉터리나 DB를 덮어쓰지 말고 실패 원인을 확인한 뒤 새 경로로 복구합니다.


## 암호화와 보존 정책

GnuPG 2.2 이상을 설치합니다. 관리자 프로그램은 신규 백업, 업데이트·복원 직전 백업에 AES-256 대칭 암호화와 무결성 검사를 적용합니다. keygen은 32바이트 난수의 16진수 표현을 새 파일에 저장합니다. 기존 키를 덮어쓰지 않습니다. KIKI_BACKUP_KEY_FILE이나 --key-file에는 인스턴스 및 릴리스 밖의 절대 경로를 지정합니다. 서비스 계정 소유의 일반 파일로 권한 0600을 사용합니다. 백업 파일과 키를 분리해 보관하고 별도 환경에서 verify와 복구를 시험합니다. 키 분실 시 복구할 수 없습니다.

- 백업의 UTC 파일명 기준 30일 초과 및 최신 7개 밖의 파일이 모두 정리 후보입니다. 두 값을 --days와 --keep으로 바꿀 수 있습니다. prune은 기본적으로 목록만 표시합니다. 확인 후 같은 명령에 --apply를 붙여야 삭제합니다. 최신 백업을 복호화·검증하지 못하면 삭제하지 않습니다.
- 특정 파일을 보호하려면 파일명 뒤에 .keep을 붙인 빈 파일을 함께 둡니다. 심볼릭 링크, 기존 평문 디렉터리, 이전 DB 및 설치 세대는 이 정책으로 삭제하지 않습니다. 별도 보존 검토가 필요합니다.
- 원본 데이터와 작업 중 임시 파일은 암호화 대상이 아닙니다. 암호화된 디스크와 비공개 TMPDIR을 사용하고 비정상 종료 후 잔여 파일을 점검합니다. 이전 평문 디렉터리는 신뢰하는 경우에만 호환 입력으로 사용합니다.
- 다른 호스트에 복원할 때는 호환되는 PostgreSQL과 GnuPG, 서비스 계정 및 외부 실행 도구를 준비합니다. 이전 호스트의 절대 경로, SSH 호스트 키, 인증서, 예약 실행과 외부 알림을 검토합니다. 복구본 검증 전 실제 대상에 대한 작업 전송을 허용하지 않습니다. 신규 설치 복원은 백업에 포함된 버전을 사용합니다.
