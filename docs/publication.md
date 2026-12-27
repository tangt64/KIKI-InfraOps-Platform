# KIKI OPS 공개 배포 절차 / Publication policy

GitHub의 `main`은 공개 배포용입니다. 개발 작업은 비공개 저장소에서 진행합니다.

1. 내부 개발 브랜치에서 변경을 검토하고 공개할 파일과 커밋만 선별합니다. 비공개 이력, 실사용 인벤토리, 로그, 계정 정보는 포함하지 않습니다.
2. 공개할 변경을 내부 `main`에 반영합니다. 이전 공개 커밋을 기준으로 정리한 단일 커밋을 권장합니다. 내부 브랜치를 통째로 병합하면 그 이력도 공개될 수 있습니다.
3. 게시 작업은 새 커밋마다 인증정보와 파일 정책을 검사합니다. 검사 실패, 브랜치 변경, 이력 분기 시 게시를 중단합니다. 일반 동기화에는 태그, 다른 브랜치, 이슈 및 첨부 파일이 포함되지 않습니다.
4. 게시 후 [GitHub Actions](https://github.com/tangt64/KIKI-InfraOps-Platform/actions)에서 빌드와 테스트 결과를 확인합니다. 버전 태그와 정식 릴리스는 별도 검토합니다.

자동 검사는 민감한 업무 내용까지 식별하지 못합니다. 게시 전 문서와 커밋 메시지, 작성자 정보도 검토하세요. 자격 증명이 노출된 경우 먼저 폐기하고 교체하세요. 공개 이슈에 원문을 올리지 마세요.

## English

GitHub main is the public distribution branch. Review work privately and promote only changes intended for publication. Prefer a clean commit based on the last public revision. A merge can expose its entire ancestry, including author details and commit messages.

The publisher scans new revisions for secrets and disallowed files before pushing. It stops on scan errors or divergent history. GitHub Actions builds and tests the published revision. Other branches, tags, issues and attachments are excluded from automatic synchronization. Version tags and official releases are reviewed separately.


## 게시 주기 / Publication interval

전용 Linux Runner가 5분마다 공개 대상 브랜치를 확인합니다. 게시가 지연되면 원격 브랜치의 커밋과 검사 결과를 먼저 확인하세요. 연결이 복구되면 다음 주기에 다시 검사합니다. 공개 저장소로 직접 푸시하거나 강제 푸시하지 마세요.

A dedicated Linux runner checks the release branch every five minutes. After an outage, it rechecks pending revisions on the next cycle. Compare the two branch tips and review the gate result before retrying. Do not push directly or force-push to the public repository.

### 동기화 확인 / Checking synchronization

- 두 저장소의 `main` 커밋 ID가 같으면 재게시할 필요가 없습니다. GitHub Actions의 성공 여부는 별도로 확인하세요.
- If the two main branches point to the same commit, no further push is needed. Check the GitHub Actions result separately.
