import re
from dataclasses import dataclass, field

@dataclass
class PolicyCheckResult:
    ok: bool
    warnings: list[str] = field(default_factory=list)
    errors: list[str] = field(default_factory=list)

class PolicyEngine:
    BLOCKED_PATTERNS = {
        "hosts_all": re.compile(r"^\s*hosts\s*:\s*all\s*$", re.MULTILINE),
        "shell": re.compile(r"(^|\n)\s*(ansible\.builtin\.)?shell\s*:", re.MULTILINE),
        "command": re.compile(r"(^|\n)\s*(ansible\.builtin\.)?command\s*:", re.MULTILINE),
        "raw": re.compile(r"(^|\n)\s*(ansible\.builtin\.)?raw\s*:", re.MULTILINE),
        "rm_rf": re.compile(r"rm\s+-rf"),
    }

    def check(self, playbook_yaml: str) -> PolicyCheckResult:
        result = PolicyCheckResult(ok=True)
        if self.BLOCKED_PATTERNS["hosts_all"].search(playbook_yaml):
            result.ok = False
            result.errors.append("hosts: all 은 허용되지 않습니다.")
        checks = {
            "shell": "shell 모듈 사용이 감지되었습니다.",
            "command": "command 모듈 사용이 감지되었습니다.",
            "raw": "raw 모듈 사용이 감지되었습니다.",
            "rm_rf": "rm -rf 패턴이 감지되었습니다.",
        }
        for key, msg in checks.items():
            if self.BLOCKED_PATTERNS[key].search(playbook_yaml):
                result.ok = False
                result.errors.append(msg)
        if "become: true" in playbook_yaml:
            result.warnings.append("become: true 가 포함되어 있습니다. 권한 상승 필요성을 확인하세요.")
        return result
