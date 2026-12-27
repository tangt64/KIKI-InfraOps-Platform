# Licensing and distribution / 라이선스와 배포 범위

The [MIT license](LICENSE) applies to original KIKI OPS code and documentation in this repository, except for the component and third-party materials below. It does not relicense code contributed under other terms.

루트 [MIT 라이선스](LICENSE)는 아래 구성 요소와 제3자 자료를 제외한 KIKI OPS 자체 코드와 문서에 적용합니다. 기존 개별 라이선스는 변경하지 않습니다.

| Component / 구성 요소 | Terms / 적용 조건 |
| --- | --- |
| `apps/kiki-infra-agent/**` including the packaged web template and CSS | **GPL-3.0-or-later**. See the [existing notice](apps/kiki-infra-agent/LICENSE) and [full GPL v3 text](LICENSES/GPL-3.0.txt). The original template and CSS are included in source form. |
| Go runtime | [Go license](LICENSES/Go.txt) |
| Go dependencies | The release builder copies module license files and notices into `third-party/` and lists module versions in `third-party/modules.txt`. |
| External tools, model weights, collections and third-party services | Their own terms apply. No model weights, PostgreSQL binaries or Ansible distribution are included in this release. |

The original agent license notice must travel with the agent files. The MIT notice alone does not describe the entire distribution. Check the terms for each component before redistributing a modified build.

에이전트 파일을 재배포할 때는 기존 GPL 고지를 함께 유지하세요. 배포물 전체에 MIT만 적용되는 것은 아닙니다. 수정본 배포 전에는 구성 요소별 조건을 확인하세요.

