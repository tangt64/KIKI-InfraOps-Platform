#!/usr/bin/env python3
# -*- coding: utf-8 -*-

import re
from typing import Dict, List, Optional


KNOWN_SERVICES = {
    "nginx": {"package": "nginx", "service": "nginx", "port": 80},
    "httpd": {"package": "httpd", "service": "httpd", "port": 80},
    "apache": {"package": "httpd", "service": "httpd", "port": 80},
    "mariadb": {"package": "mariadb-server", "service": "mariadb", "port": 3306},
    "mysql": {"package": "mysql-server", "service": "mysqld", "port": 3306},
    "postgresql": {"package": "postgresql-server", "service": "postgresql", "port": 5432},
    "redis": {"package": "redis", "service": "redis", "port": 6379},
    "haproxy": {"package": "haproxy", "service": "haproxy", "port": 80},
}

ROLE_STOPWORDS = {"for", "with", "to", "만들어", "만들어줘", "생성", "생성해줘"}


def _has_any(text: str, words: List[str]) -> bool:
    return any(word in text for word in words)


def _extract_inventory(prompt: str) -> Optional[str]:
    patterns = [
        r"(?:inventory|인벤토리|대상|hosts?)\s*[:=]\s*([A-Za-z0-9_.,:/\\\-\[\]]+)",
        r"--inventory\s+([A-Za-z0-9_.,:/\\\-\[\]]+)",
    ]
    for pattern in patterns:
        match = re.search(pattern, prompt, flags=re.IGNORECASE)
        if match:
            return match.group(1).strip()
    return None


def _extract_port(prompt: str) -> Optional[int]:
    patterns = [
        r"(?:port|포트)\s*(?:=|:|는|은)?\s*(\d{2,5})",
        r"(\d{2,5})\s*(?:port|포트)",
    ]
    for pattern in patterns:
        match = re.search(pattern, prompt, flags=re.IGNORECASE)
        if match:
            port = int(match.group(1))
            if 1 <= port <= 65535:
                return port
    return None


def _extract_role_name(prompt: str) -> Optional[str]:
    patterns = [
        r"(?:role|롤|역할)\s*(?:name|이름)?\s*[:=]\s*([A-Za-z][A-Za-z0-9_-]*)",
        r"(?:role|롤|역할)\s+([A-Za-z][A-Za-z0-9_-]*)",
        r"([A-Za-z][A-Za-z0-9_-]*)\s*(?:role|롤|역할)",
    ]
    for pattern in patterns:
        match = re.search(pattern, prompt, flags=re.IGNORECASE)
        if match:
            candidate = match.group(1).lower().replace("-", "_")
            if candidate in ROLE_STOPWORDS:
                continue
            return candidate

    lowered = prompt.lower()
    for service in KNOWN_SERVICES:
        if service in lowered:
            return service.replace("-", "_")
    return None


def _detect_service(prompt: str) -> Optional[Dict[str, object]]:
    lowered = prompt.lower()
    for name, info in KNOWN_SERVICES.items():
        if name in lowered:
            result = dict(info)
            result["name"] = name
            return result
    return None


def _detect_target(prompt: str) -> str:
    lowered = prompt.lower()
    if _has_any(lowered, ["role", "roles/", "scaffold", "롤", "역할"]):
        return "role"
    if _has_any(lowered, ["heat", "hot template", "stack template", "히트"]):
        return "heat"
    if _has_any(lowered, ["openstack", "osp", "tenant", "flavor", "floating ip", "오픈스택"]):
        return "osp"
    if _has_any(lowered, ["kubernetes", "k8s", "deployment", "namespace", "ingress", "kubectl", "쿠버네티스"]):
        return "k8s"
    return "ansible"


def _detect_mode(prompt: str) -> str:
    lowered = prompt.lower()
    if _has_any(lowered, ["syntax", "문법"]):
        return "syntax"
    if _has_any(lowered, ["dry-run", "dry run", "check", "체크", "점검"]):
        return "check"
    if _has_any(lowered, ["apply", "run", "execute", "실행", "적용"]):
        return "apply"
    return "syntax"


def _detect_verify(prompt: str) -> str:
    lowered = prompt.lower()
    if _has_any(lowered, ["best practice", "idempotent", "멱등", "권장"]):
        return "all"
    if _has_any(lowered, ["syntax", "validate", "검증", "문법"]):
        return "syntax"
    return "syntax"


def _detect_os_family(prompt: str) -> str:
    lowered = prompt.lower()
    if _has_any(lowered, ["rocky", "rhel", "redhat", "centos", "alma"]):
        return "rhel"
    if _has_any(lowered, ["ubuntu", "debian"]):
        return "debian"
    return "auto"


def _detect_risk(prompt: str, mode: str) -> Dict[str, object]:
    lowered = prompt.lower()
    high_words = ["delete", "remove", "destroy", "absent", "reboot", "poweroff", "삭제", "제거", "재부팅", "종료"]
    medium_words = ["restart", "reload", "firewall", "selinux", "재시작", "방화벽"]
    if _has_any(lowered, high_words):
        return {"risk_level": "high", "needs_confirmation": True}
    if mode == "apply" or _has_any(lowered, medium_words):
        return {"risk_level": "medium", "needs_confirmation": True}
    return {"risk_level": "low", "needs_confirmation": False}


def detect_intent(prompt: str, inventory: Optional[str] = None) -> Dict[str, object]:
    text = prompt.strip()
    target = _detect_target(text)
    mode = _detect_mode(text)
    verify = _detect_verify(text)
    os_family = _detect_os_family(text)
    service = _detect_service(text)
    role_name = _extract_role_name(text)
    port = _extract_port(text)
    risk = _detect_risk(text, mode)

    variables: Dict[str, object] = {}
    if service:
        variables.update(
            {
                "package_name": service["package"],
                "service_name": service["service"],
                "service_port": port or service["port"],
            }
        )
    elif port:
        variables["service_port"] = port

    reasons = [
        f"target={target}",
        f"mode={mode}",
        f"verify={verify}",
    ]
    if role_name:
        reasons.append(f"role_name={role_name}")
    if service:
        reasons.append(f"service={service['name']}")

    return {
        "target": target,
        "mode": mode,
        "verify": verify,
        "inventory": inventory or _extract_inventory(text),
        "role_name": role_name,
        "os_family": os_family,
        "variables": variables,
        "risk_level": risk["risk_level"],
        "needs_confirmation": risk["needs_confirmation"],
        "reasons": reasons,
    }
