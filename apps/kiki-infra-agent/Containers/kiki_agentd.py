#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
KIKI OPS Agent (Auth + History + RAG)

역할:
  - OpenAI 호환 /v1/chat/completions 엔드포인트 제공
    → kiki --base-url http://agentd:8082 로 들어온 요청 처리
    → 내부에서 실제 LLM 서버(KIKI_UPSTREAM_LLM_BASE_URL)로 프록시

  - /api/v1/generate 엔드포인트 제공
    → 자연어 + target(ansible/k8s/osp/heat)를 받아
      target별 system prompt를 구성 후 upstream LLM 호출,
      YAML/Ansible/Heat 템플릿 문자열 반환

  - /api/v1/register, /api/v1/login, /api/v1/history, /api/v1/history/summary 제공
    → kiki login / kiki history 와 연동
    → SQLite 기반으로 사용자 / 세션 / 명령 로그 관리

SYSTEM PROMPT 우선순위 (target = ansible/k8s/osp/heat):
  1) 환경 변수: KIKI_SYSTEM_PROMPT_<TARGET>   (예: KIKI_SYSTEM_PROMPT_ANSIBLE)
  2) 프롬프트 파일: KIKI_SYSTEM_PROMPT_FILE   (예: /etc/kiki/prompts.yaml)
     - YAML 형식 예:
       ansible: |
         You are an Ansible playbook generator...
       k8s: |
         You are a K8s-focused Ansible generator...
  3) 코드 내 DEFAULT_SYSTEM_PROMPTS[target]

환경 변수:
  - KIKI_UPSTREAM_LLM_BASE_URL : 실제 LLM 서버 base URL (예: http://127.0.0.1:8000)
  - KIKI_LLM_MODEL             : upstream 모델 이름 (기본값: local-model)
  - KIKI_LLM_API_KEY           : 필요 시 Authorization 헤더에 사용
  - KIKI_SYSTEM_PROMPT_FILE    : YAML 프롬프트 파일 경로
  - KIKI_SYSTEM_PROMPT_<TARGET>: per-target prompt override (ex: KIKI_SYSTEM_PROMPT_ANSIBLE)
  - KIKI_AGENT_DB_PATH         : SQLite DB 경로 (기본: /app/data/kiki_agent.db)
"""

import os
import json
import re
import sqlite3
from datetime import datetime, timedelta
from typing import Optional, Dict, List, Any

import textwrap

from fastapi import FastAPI, HTTPException, Request, Depends, Header
from pydantic import BaseModel, Field

# optional dependencies
try:
    import requests  # type: ignore
except ImportError:
    requests = None

try:
    import yaml  # type: ignore
except ImportError:
    yaml = None

from kiki_runner import RunnerError, run_ansible_yaml
from kiki_intent import detect_intent
from kiki_role_generator import (
    RoleGeneratorError,
    build_role_files,
    sanitize_role_name,
    save_role_files,
)
from kiki_aiops import (
    AIOpsError,
    aiops_status,
    analyze_incident,
    create_incident,
    get_incident,
    list_incidents,
)
from kiki_logops import (
    logops_user_context,
    LogOpsError,
    analyze_logops_logs,
    build_logops_vector_index,
    collect_logops_server_logs,
    create_logops_job,
    dryrun_logops_job,
    get_logops_job,
    get_logops_rag_context,
    list_logops_inventories,
    list_logops_jobs,
    logops_base_url,
    logops_status,
    remediate_logops_logs,
    run_logops_job,
    update_logops_inventory,
    validate_logops_job,
)
from kiki_k8s import (
    K8sAnalysisError,
    collect_cluster_snapshot,
    k8s_status,
    snapshot_to_text,
    validate_kubeconfig_path,
)
from kiki_openstack import (
    OpenStackAccessError,
    openstack_status,
    sanitize_cloud_value,
    validate_clouds_file_path,
)


app = FastAPI(
    dependencies=[Depends(logops_user_context)],
    title="KIKI OPS Agent",
    version="1.2.0-auth-rag",
    description="OpenAI-compatible proxy + infra code generator + auth/history/RAG",
)

# ─────────────────────────────────────────────
# 기본 SYSTEM PROMPT 정의 (fallback)
# ─────────────────────────────────────────────

DEFAULT_SYSTEM_PROMPTS: Dict[str, str] = {
    "ansible": textwrap.dedent("""
        You are an Ansible playbook generator.
        Output ONLY valid YAML for a complete Ansible playbook.
        No markdown fences, no explanations, no comments or notes.
        Use idempotent modules. YAML only.
        Never wrap the YAML in any kind of markdown code fences such as ``` or ```yaml.
    """).strip(),
    "k8s": textwrap.dedent("""
        You are an Ansible playbook generator for Kubernetes.
        Output ONLY valid YAML for a complete Ansible playbook.
        Use kubernetes.core.k8s (and related) modules to manage Kubernetes resources.
        No markdown fences, no explanations, YAML only.
        Never wrap the YAML in any kind of markdown code fences such as ``` or ```yaml.
    """).strip(),
    "osp": textwrap.dedent("""
        You are an Ansible playbook generator for OpenStack.
        Output ONLY valid YAML for a complete Ansible playbook.
        Use openstack.cloud collection modules instead of legacy os_* modules.
        No markdown fences, no explanations, YAML only.
        Never wrap the YAML in any kind of markdown code fences such as ``` or ```yaml.
    """).strip(),
    "heat": textwrap.dedent("""
        You are an OpenStack Heat template generator.
        Output ONLY a single Heat template as valid YAML.
        Include heat_template_version, description, parameters, resources, and outputs.
        No markdown fences, no explanations, YAML only.
        Never wrap the YAML in any kind of markdown code fences such as ``` or ```yaml.
    """).strip(),
}

_PROMPT_FILE_CACHE: Optional[Dict[str, str]] = None  # lazy load

_DB_PATH_DEFAULT = "/app/data/kiki_agent.db"
DB_PATH = os.environ.get("KIKI_AGENT_DB_PATH", _DB_PATH_DEFAULT)


def get_db() -> sqlite3.Connection:
    conn = sqlite3.connect(DB_PATH, check_same_thread=False)
    conn.row_factory = sqlite3.Row
    return conn


def init_db() -> None:
    os.makedirs(os.path.dirname(DB_PATH), exist_ok=True)
    conn = get_db()
    cur = conn.cursor()
    cur.executescript(
        """
        CREATE TABLE IF NOT EXISTS users (
            id            INTEGER PRIMARY KEY AUTOINCREMENT,
            username      TEXT UNIQUE NOT NULL,
            password_hash TEXT NOT NULL,
            created_at    TEXT NOT NULL
        );

        CREATE TABLE IF NOT EXISTS sessions (
            token      TEXT PRIMARY KEY,
            user_id    INTEGER NOT NULL,
            created_at TEXT NOT NULL,
            FOREIGN KEY(user_id) REFERENCES users(id)
        );

        CREATE TABLE IF NOT EXISTS command_logs (
            id           INTEGER PRIMARY KEY AUTOINCREMENT,
            user_id      INTEGER NOT NULL,
            command_type TEXT NOT NULL,
            prompt       TEXT NOT NULL,
            target       TEXT,
            created_at   TEXT NOT NULL,
            FOREIGN KEY(user_id) REFERENCES users(id)
        );

        CREATE TABLE IF NOT EXISTS managed_servers (
            id          INTEGER PRIMARY KEY AUTOINCREMENT,
            name        TEXT UNIQUE NOT NULL,
            host        TEXT NOT NULL,
            port        INTEGER NOT NULL DEFAULT 22,
            username    TEXT,
            group_name  TEXT NOT NULL DEFAULT 'web',
            inventory   TEXT NOT NULL DEFAULT 'lab',
            tags        TEXT,
            notes       TEXT,
            created_at  TEXT NOT NULL,
            updated_at  TEXT
        );

        CREATE TABLE IF NOT EXISTS k8s_clusters (
            id          INTEGER PRIMARY KEY AUTOINCREMENT,
            name        TEXT UNIQUE NOT NULL,
            kubeconfig  TEXT,
            context     TEXT,
            namespace   TEXT,
            labels      TEXT,
            notes       TEXT,
            created_at  TEXT NOT NULL,
            updated_at  TEXT
        );

        CREATE TABLE IF NOT EXISTS openstack_clouds (
            id          INTEGER PRIMARY KEY AUTOINCREMENT,
            name        TEXT UNIQUE NOT NULL,
            clouds_file TEXT,
            cloud       TEXT,
            region      TEXT,
            interface   TEXT,
            labels      TEXT,
            notes       TEXT,
            created_at  TEXT NOT NULL,
            updated_at  TEXT
        );

        """
    )
    session_columns = {row[1] for row in cur.execute("PRAGMA table_info(sessions)").fetchall()}
    if "expires_at" not in session_columns:
        cur.execute("ALTER TABLE sessions ADD COLUMN expires_at TEXT")
    if "revoked_at" not in session_columns:
        cur.execute("ALTER TABLE sessions ADD COLUMN revoked_at TEXT")
    conn.commit()
    conn.close()


def hash_password(password: str) -> str:
    import hashlib
    import secrets

    salt = secrets.token_bytes(16)
    digest = hashlib.scrypt(password.encode("utf-8"), salt=salt, n=2**14, r=8, p=1)
    return f"scrypt$16384$8$1${salt.hex()}${digest.hex()}"


def verify_password(password: str, encoded: str) -> tuple[bool, bool]:
    import hashlib
    import hmac

    if encoded.startswith("scrypt$"):
        try:
            _, n, r, p, salt_hex, digest_hex = encoded.split("$", 5)
            digest = hashlib.scrypt(
                password.encode("utf-8"),
                salt=bytes.fromhex(salt_hex),
                n=int(n),
                r=int(r),
                p=int(p),
            )
            return hmac.compare_digest(digest.hex(), digest_hex), False
        except (TypeError, ValueError):
            return False, False
    legacy = hashlib.sha256(password.encode("utf-8")).hexdigest()
    return hmac.compare_digest(legacy, encoded), True


def create_user(username: str, password: str):
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        "INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)",
        (username, hash_password(password), datetime.utcnow().isoformat()),
    )
    conn.commit()
    conn.close()


def authenticate_user(username: str, password: str):
    conn = get_db()
    cur = conn.cursor()
    cur.execute("SELECT * FROM users WHERE username = ?", (username,))
    row = cur.fetchone()
    conn.close()
    if not row:
        return None
    if row["password_hash"] != hash_password(password):
        return None
    return row


def create_session(user_id: int) -> str:
    import secrets

    token = secrets.token_hex(32)
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        "INSERT INTO sessions (token, user_id, created_at) VALUES (?, ?, ?)",
        (token, user_id, datetime.utcnow().isoformat()),
    )
    conn.commit()
    conn.close()
    return token


def get_user_by_token(token: str):
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        SELECT u.id, u.username
        FROM sessions s
        JOIN users u ON s.user_id = u.id
        WHERE s.token = ?
        """,
        (token,),
    )
    row = cur.fetchone()
    conn.close()
    if not row:
        return None
    return {"id": row["id"], "username": row["username"]}


def log_command(user_id: int, command_type: str, prompt: str, target: Optional[str] = None) -> None:
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        INSERT INTO command_logs (user_id, command_type, prompt, target, created_at)
        VALUES (?, ?, ?, ?, ?)
        """,
        (user_id, command_type, prompt, target, datetime.utcnow().isoformat()),
    )
    conn.commit()
    conn.close()


def get_recent_logs(user_id: int, limit: int = 20):
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        SELECT id, command_type, prompt, target, created_at
        FROM command_logs
        WHERE user_id = ?
        ORDER BY created_at DESC
        LIMIT ?
        """,
        (user_id, limit),
    )
    rows = cur.fetchall()
    conn.close()
    return rows


def build_rag_context(user_id: int, query: str, limit: int = 5) -> str:
    """
    간단한 CPU 기반 "RAG 스타일" 검색 구현:
      - 최근 50개 로그에서 query와 단어 겹치는 수로 점수 계산
      - 상위 N개를 context 텍스트로 반환
    """
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        SELECT command_type, prompt, target, created_at
        FROM command_logs
        WHERE user_id = ?
        ORDER BY created_at DESC
        LIMIT 50
        """,
        (user_id,),
    )
    rows = cur.fetchall()
    conn.close()

    if not rows:
        return ""

    q_words = set(query.lower().split())
    scored = []
    for r in rows:
        text = (r["prompt"] or "").lower()
        words = set(text.split())
        score = len(q_words & words)
        scored.append((score, r))

    scored.sort(key=lambda x: x[0], reverse=True)
    top = [r for score, r in scored if score > 0][:limit]
    if not top:
        top = [r for score, r in scored][:limit]

    lines = []
    for r in top:
        lines.append(
            f"- [{r['created_at']}] ({r['target'] or r['command_type']}) {r['prompt']}"
        )
    return "\n".join(lines)


def get_current_user(x_kiki_user_token: Optional[str] = Header(None)):
    """
    X-KIKI-USER-TOKEN 헤더를 통해 현재 로그인한 사용자 조회.
    토큰이 없으면 None 반환, 토큰이 잘못되면 401.
    """
    if not x_kiki_user_token:
        return None
    user = get_user_by_token(x_kiki_user_token)
    if not user:
        raise HTTPException(status_code=401, detail="Invalid or expired user token")
    return user


# 앱 시작 시 DB 초기화
init_db()


# ─────────────────────────────────────────────
# DB (사용자 / 세션 / 명령 로그)
# ─────────────────────────────────────────────

_DB_PATH_DEFAULT = "/app/data/kiki_agent.db"
DB_PATH = os.environ.get("KIKI_AGENT_DB_PATH", _DB_PATH_DEFAULT)


def get_db() -> sqlite3.Connection:
    os.makedirs(os.path.dirname(DB_PATH), exist_ok=True)
    conn = sqlite3.connect(DB_PATH, check_same_thread=False)
    conn.row_factory = sqlite3.Row
    return conn


def init_db() -> None:
    conn = get_db()
    cur = conn.cursor()
    cur.executescript(
        """
        CREATE TABLE IF NOT EXISTS users (
            id            INTEGER PRIMARY KEY AUTOINCREMENT,
            username      TEXT UNIQUE NOT NULL,
            password_hash TEXT NOT NULL,
            created_at    TEXT NOT NULL
        );

        CREATE TABLE IF NOT EXISTS sessions (
            token      TEXT PRIMARY KEY,
            user_id    INTEGER NOT NULL,
            created_at TEXT NOT NULL,
            FOREIGN KEY(user_id) REFERENCES users(id)
        );

        CREATE TABLE IF NOT EXISTS command_logs (
            id           INTEGER PRIMARY KEY AUTOINCREMENT,
            user_id      INTEGER NOT NULL,
            command_type TEXT NOT NULL,
            prompt       TEXT NOT NULL,
            target       TEXT,
            created_at   TEXT NOT NULL,
            FOREIGN KEY(user_id) REFERENCES users(id)
        );

        CREATE TABLE IF NOT EXISTS managed_servers (
            id          INTEGER PRIMARY KEY AUTOINCREMENT,
            name        TEXT UNIQUE NOT NULL,
            host        TEXT NOT NULL,
            port        INTEGER NOT NULL DEFAULT 22,
            username    TEXT,
            group_name  TEXT NOT NULL DEFAULT 'web',
            inventory   TEXT NOT NULL DEFAULT 'lab',
            tags        TEXT,
            notes       TEXT,
            created_at  TEXT NOT NULL,
            updated_at  TEXT
        );

        CREATE TABLE IF NOT EXISTS k8s_clusters (
            id          INTEGER PRIMARY KEY AUTOINCREMENT,
            name        TEXT UNIQUE NOT NULL,
            kubeconfig  TEXT,
            context     TEXT,
            namespace   TEXT,
            labels      TEXT,
            notes       TEXT,
            created_at  TEXT NOT NULL,
            updated_at  TEXT
        );

        CREATE TABLE IF NOT EXISTS openstack_clouds (
            id          INTEGER PRIMARY KEY AUTOINCREMENT,
            name        TEXT UNIQUE NOT NULL,
            clouds_file TEXT,
            cloud       TEXT,
            region      TEXT,
            interface   TEXT,
            labels      TEXT,
            notes       TEXT,
            created_at  TEXT NOT NULL,
            updated_at  TEXT
        );
        """
    )
    session_columns = {row[1] for row in cur.execute("PRAGMA table_info(sessions)").fetchall()}
    if "expires_at" not in session_columns:
        cur.execute("ALTER TABLE sessions ADD COLUMN expires_at TEXT")
    if "revoked_at" not in session_columns:
        cur.execute("ALTER TABLE sessions ADD COLUMN revoked_at TEXT")
    conn.commit()
    conn.close()


def hash_password(password: str) -> str:
    import hashlib
    import secrets

    salt = secrets.token_bytes(16)
    digest = hashlib.scrypt(password.encode("utf-8"), salt=salt, n=2**14, r=8, p=1)
    return f"scrypt$16384$8$1${salt.hex()}${digest.hex()}"


def verify_password(password: str, encoded: str) -> tuple[bool, bool]:
    import hashlib
    import hmac

    if encoded.startswith("scrypt$"):
        try:
            _, n, r, p, salt_hex, digest_hex = encoded.split("$", 5)
            digest = hashlib.scrypt(
                password.encode("utf-8"),
                salt=bytes.fromhex(salt_hex),
                n=int(n),
                r=int(r),
                p=int(p),
            )
            return hmac.compare_digest(digest.hex(), digest_hex), False
        except (TypeError, ValueError):
            return False, False
    legacy = hashlib.sha256(password.encode("utf-8")).hexdigest()
    return hmac.compare_digest(legacy, encoded), True


def create_user(username: str, password: str):
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        "INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)",
        (username, hash_password(password), datetime.utcnow().isoformat()),
    )
    conn.commit()
    conn.close()


def authenticate_user(username: str, password: str):
    conn = get_db()
    cur = conn.cursor()
    cur.execute("SELECT * FROM users WHERE username = ?", (username,))
    row = cur.fetchone()
    if not row:
        conn.close()
        return None
    valid, legacy = verify_password(password, row["password_hash"])
    if not valid:
        conn.close()
        return None
    if legacy:
        cur.execute("UPDATE users SET password_hash = ? WHERE id = ?", (hash_password(password), row["id"]))
        conn.commit()
    conn.close()
    return row


def create_session(user_id: int) -> str:
    import secrets

    token = secrets.token_hex(32)
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        "INSERT INTO sessions (token, user_id, created_at, expires_at, revoked_at) VALUES (?, ?, ?, ?, NULL)",
        (
            token,
            user_id,
            datetime.utcnow().isoformat(),
            (datetime.utcnow() + timedelta(days=7)).isoformat(),
        ),
    )
    conn.commit()
    conn.close()
    return token


def get_user_by_token(token: str):
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        SELECT u.id, u.username
        FROM sessions s
        JOIN users u ON s.user_id = u.id
        WHERE s.token = ?
          AND s.revoked_at IS NULL
          AND (s.expires_at IS NULL OR s.expires_at > ?)
        """,
        (token, datetime.utcnow().isoformat()),
    )
    row = cur.fetchone()
    conn.close()
    if not row:
        return None
    return {"id": row["id"], "username": row["username"]}


def revoke_session(token: str) -> None:
    conn = get_db()
    conn.execute("UPDATE sessions SET revoked_at = ? WHERE token = ?", (datetime.utcnow().isoformat(), token))
    conn.commit()
    conn.close()


def log_command(user_id: int, command_type: str, prompt: str, target: Optional[str] = None) -> None:
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        INSERT INTO command_logs (user_id, command_type, prompt, target, created_at)
        VALUES (?, ?, ?, ?, ?)
        """,
        (user_id, command_type, prompt, target, datetime.utcnow().isoformat()),
    )
    conn.commit()
    conn.close()


def get_recent_logs(user_id: int, limit: int = 20):
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        SELECT id, command_type, prompt, target, created_at
        FROM command_logs
        WHERE user_id = ?
        ORDER BY created_at DESC
        LIMIT ?
        """,
        (user_id, limit),
    )
    rows = cur.fetchall()
    conn.close()
    return rows


def build_rag_context(user_id: int, query: str, limit: int = 5) -> str:
    """간단한 CPU 기반 RAG 스타일: 최근 50개 로그에서 query와 단어 겹침 개수 기준으로 상위 N개 선택."""
    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        SELECT command_type, prompt, target, created_at
        FROM command_logs
        WHERE user_id = ?
        ORDER BY created_at DESC
        LIMIT 50
        """,
        (user_id,),
    )
    rows = cur.fetchall()
    conn.close()

    if not rows:
        return ""

    q_words = set(query.lower().split())
    scored: List = []
    for r in rows:
        text = (r["prompt"] or "").lower()
        words = set(text.split())
        score = len(q_words & words)
        scored.append((score, r))

    scored.sort(key=lambda x: x[0], reverse=True)
    top = [r for score, r in scored if score > 0][:limit]
    if not top:
        top = [r for score, r in scored][:limit]

    lines = []
    for r in top:
        lines.append(f"- [{r['created_at']}] ({r['target'] or r['command_type']}) {r['prompt']}")
    return "\n".join(lines)


def _clean_server_name(value: str) -> str:
    cleaned = re.sub(r"[^A-Za-z0-9_.-]+", "-", value.strip()).strip("-")
    if not cleaned:
        raise ValueError("server name is required")
    return cleaned[:80]


def _clean_group_name(value: str) -> str:
    cleaned = re.sub(r"[^A-Za-z0-9_.-]+", "_", value.strip()).strip("_")
    return cleaned[:80] or "web"


def _clean_inventory_name(value: str) -> str:
    cleaned = re.sub(r"[^A-Za-z0-9_.-]+", "_", value.strip()).strip("_")
    return cleaned[:64] or "lab"


def _server_row_to_dict(row: sqlite3.Row) -> Dict[str, Any]:
    try:
        tags = json.loads(row["tags"] or "[]")
    except Exception:
        tags = []
    return {
        "id": row["id"],
        "name": row["name"],
        "host": row["host"],
        "port": row["port"],
        "username": row["username"] or "",
        "group_name": row["group_name"],
        "inventory": row["inventory"],
        "tags": tags,
        "notes": row["notes"] or "",
        "created_at": row["created_at"],
        "updated_at": row["updated_at"],
    }


def list_managed_servers(inventory: Optional[str] = None) -> List[Dict[str, Any]]:
    conn = get_db()
    cur = conn.cursor()
    if inventory:
        cur.execute(
            """
            SELECT *
            FROM managed_servers
            WHERE inventory = ?
            ORDER BY group_name, name
            """,
            (_clean_inventory_name(inventory),),
        )
    else:
        cur.execute(
            """
            SELECT *
            FROM managed_servers
            ORDER BY inventory, group_name, name
            """
        )
    rows = cur.fetchall()
    conn.close()
    return [_server_row_to_dict(row) for row in rows]


def upsert_managed_server(payload: Any) -> Dict[str, Any]:
    now = datetime.utcnow().isoformat()
    name = _clean_server_name(payload.name)
    host = payload.host.strip()
    if not host:
        raise ValueError("server host is required")
    group_name = _clean_group_name(payload.group_name)
    inventory = _clean_inventory_name(payload.inventory)
    tags = [item.strip() for item in payload.tags if item.strip()]

    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        INSERT INTO managed_servers (
            name, host, port, username, group_name, inventory, tags, notes, created_at, updated_at
        )
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT(name) DO UPDATE SET
            host = excluded.host,
            port = excluded.port,
            username = excluded.username,
            group_name = excluded.group_name,
            inventory = excluded.inventory,
            tags = excluded.tags,
            notes = excluded.notes,
            updated_at = excluded.updated_at
        """,
        (
            name,
            host,
            payload.port,
            (payload.username or "").strip() or None,
            group_name,
            inventory,
            json.dumps(tags, ensure_ascii=False),
            (payload.notes or "").strip() or None,
            now,
            now,
        ),
    )
    conn.commit()
    cur.execute("SELECT * FROM managed_servers WHERE name = ?", (name,))
    row = cur.fetchone()
    conn.close()
    return _server_row_to_dict(row)


def delete_managed_server(name: str) -> bool:
    cleaned = _clean_server_name(name)
    conn = get_db()
    cur = conn.cursor()
    cur.execute("DELETE FROM managed_servers WHERE name = ?", (cleaned,))
    deleted = cur.rowcount > 0
    conn.commit()
    conn.close()
    return deleted


def select_managed_servers(
    inventory: Optional[str] = None,
    server_names: Optional[List[str]] = None,
) -> List[Dict[str, Any]]:
    servers = list_managed_servers(inventory=inventory)
    names = {_clean_server_name(name) for name in (server_names or []) if name.strip()}
    if names:
        servers = [server for server in servers if server["name"] in names]
    return servers


def build_logops_inventory_yaml(servers: List[Dict[str, Any]], group_name: str) -> str:
    target_group = _clean_group_name(group_name)
    lines = [
        "all:",
        "  children:",
        f"    {target_group}:",
        "      hosts:",
    ]
    for server in servers:
        lines.extend(_inventory_host_lines(server, indent="        "))

    grouped: Dict[str, List[Dict[str, Any]]] = {}
    for server in servers:
        grouped.setdefault(_clean_group_name(str(server.get("group_name") or "web")), []).append(server)

    for group, items in grouped.items():
        if group == target_group:
            continue
        lines.extend([f"    {group}:", "      hosts:"])
        for server in items:
            lines.extend(_inventory_host_lines(server, indent="        "))

    return "\n".join(lines) + "\n"


def _inventory_store_dir() -> str:
    path = os.path.join(os.environ.get("WORK_DIR", "/work"), "inventories")
    os.makedirs(path, exist_ok=True)
    return path


def _generated_inventory_path(inventory: str, group_name: str) -> str:
    safe_inventory = _clean_inventory_name(inventory)
    safe_group = _clean_group_name(group_name)
    filename = f"{safe_inventory}-{safe_group}.yml"
    return os.path.abspath(os.path.join(_inventory_store_dir(), filename))


def write_generated_inventory_file(
    inventory: str,
    group_name: str,
    servers: List[Dict[str, Any]],
) -> Dict[str, Any]:
    if not servers:
        raise ValueError("registered servers not found")
    content = build_logops_inventory_yaml(servers, group_name=group_name)
    path = _generated_inventory_path(inventory, group_name)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(content)
    return {
        "inventory": _clean_inventory_name(inventory),
        "group_name": _clean_group_name(group_name),
        "server_count": len(servers),
        "path": path,
        "content": content,
        "exists": True,
    }


def list_generated_inventory_options() -> List[Dict[str, Any]]:
    servers = list_managed_servers()
    grouped: Dict[tuple, List[Dict[str, Any]]] = {}
    for server in servers:
        grouped.setdefault((server["inventory"], "kiki_registered"), []).append(server)
        grouped.setdefault((server["inventory"], server["group_name"]), []).append(server)

    items = []
    for (inventory, group_name), members in sorted(grouped.items()):
        path = _generated_inventory_path(inventory, group_name)
        items.append(
            {
                "name": f"{inventory}/{group_name}",
                "inventory": inventory,
                "group_name": group_name,
                "server_count": len(members),
                "path": path,
                "exists": os.path.exists(path),
            }
        )
    return items


def _inventory_host_lines(server: Dict[str, Any], indent: str) -> List[str]:
    values = [
        f"{indent}{server['name']}:",
        f"{indent}  ansible_host: {server['host']}",
        f"{indent}  ansible_port: {int(server.get('port') or 22)}",
    ]
    if server.get("username"):
        values.append(f"{indent}  ansible_user: {server['username']}")
    return values


def build_server_analysis_prompt(
    servers: List[Dict[str, Any]],
    prompt: Optional[str],
    group_name: str,
) -> str:
    server_lines = []
    for server in servers:
        server_lines.append(
            "- {name} ({host}:{port}, user={username}, group={group_name}, tags={tags})".format(
                name=server["name"],
                host=server["host"],
                port=server["port"],
                username=server.get("username") or "-",
                group_name=server.get("group_name") or "-",
                tags=", ".join(server.get("tags") or []) or "-",
            )
        )

    base_prompt = prompt.strip() if prompt else (
        "등록된 서버들의 현재 상태를 LLM 기반으로 분석해줘. "
        "systemd-journald, syslog, dmesg, auth/secure 로그를 수집하고 서비스 실패, OOM, 디스크, 네트워크, 인증 오류를 중심으로 위험도와 원인, 조치안을 요약해줘."
    )
    return "\n\n".join(
        [
            base_prompt,
            f"분석 대상 Ansible 그룹: {group_name}",
            "등록 서버 목록:\n" + "\n".join(server_lines),
            "결과는 서버별 상태, 공통 위험, 즉시 조치, 후속 점검 순서로 정리해줘.",
        ]
    )


def _clean_cluster_name(value: str) -> str:
    cleaned = re.sub(r"[^A-Za-z0-9_.-]+", "-", value.strip()).strip("-")
    if not cleaned:
        raise ValueError("cluster name is required")
    return cleaned[:80]


def _cluster_row_to_dict(row: sqlite3.Row) -> Dict[str, Any]:
    try:
        labels = json.loads(row["labels"] or "[]")
    except Exception:
        labels = []
    return {
        "id": row["id"],
        "name": row["name"],
        "kubeconfig": row["kubeconfig"] or "",
        "context": row["context"] or "",
        "namespace": row["namespace"] or "",
        "labels": labels,
        "notes": row["notes"] or "",
        "created_at": row["created_at"],
        "updated_at": row["updated_at"],
    }


def list_k8s_clusters() -> List[Dict[str, Any]]:
    conn = get_db()
    cur = conn.cursor()
    cur.execute("SELECT * FROM k8s_clusters ORDER BY name")
    rows = cur.fetchall()
    conn.close()
    return [_cluster_row_to_dict(row) for row in rows]


def get_k8s_cluster(name: str) -> Optional[Dict[str, Any]]:
    cleaned = _clean_cluster_name(name)
    conn = get_db()
    cur = conn.cursor()
    cur.execute("SELECT * FROM k8s_clusters WHERE name = ?", (cleaned,))
    row = cur.fetchone()
    conn.close()
    return _cluster_row_to_dict(row) if row else None


def upsert_k8s_cluster(payload: Any) -> Dict[str, Any]:
    now = datetime.utcnow().isoformat()
    name = _clean_cluster_name(payload.name)
    kubeconfig = validate_kubeconfig_path(payload.kubeconfig, require_exists=False)
    labels = [item.strip() for item in payload.labels if item.strip()]

    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        INSERT INTO k8s_clusters (
            name, kubeconfig, context, namespace, labels, notes, created_at, updated_at
        )
        VALUES (?, ?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT(name) DO UPDATE SET
            kubeconfig = excluded.kubeconfig,
            context = excluded.context,
            namespace = excluded.namespace,
            labels = excluded.labels,
            notes = excluded.notes,
            updated_at = excluded.updated_at
        """,
        (
            name,
            kubeconfig,
            (payload.context or "").strip() or None,
            (payload.namespace or "").strip() or None,
            json.dumps(labels, ensure_ascii=False),
            (payload.notes or "").strip() or None,
            now,
            now,
        ),
    )
    conn.commit()
    cur.execute("SELECT * FROM k8s_clusters WHERE name = ?", (name,))
    row = cur.fetchone()
    conn.close()
    return _cluster_row_to_dict(row)


def delete_k8s_cluster(name: str) -> bool:
    cleaned = _clean_cluster_name(name)
    conn = get_db()
    cur = conn.cursor()
    cur.execute("DELETE FROM k8s_clusters WHERE name = ?", (cleaned,))
    deleted = cur.rowcount > 0
    conn.commit()
    conn.close()
    return deleted


def _clean_openstack_profile_name(value: str) -> str:
    cleaned = re.sub(r"[^A-Za-z0-9_.-]+", "-", value.strip()).strip("-")
    if not cleaned:
        raise ValueError("OpenStack profile name is required")
    return cleaned[:80]


def _openstack_cloud_row_to_dict(row: sqlite3.Row) -> Dict[str, Any]:
    try:
        labels = json.loads(row["labels"] or "[]")
    except Exception:
        labels = []
    return {
        "id": row["id"],
        "name": row["name"],
        "clouds_file": row["clouds_file"] or "",
        "cloud": row["cloud"] or "",
        "region": row["region"] or "",
        "interface": row["interface"] or "",
        "labels": labels,
        "notes": row["notes"] or "",
        "created_at": row["created_at"],
        "updated_at": row["updated_at"],
    }


def list_openstack_clouds() -> List[Dict[str, Any]]:
    conn = get_db()
    cur = conn.cursor()
    cur.execute("SELECT * FROM openstack_clouds ORDER BY name")
    rows = cur.fetchall()
    conn.close()
    return [_openstack_cloud_row_to_dict(row) for row in rows]


def get_openstack_cloud(name: str) -> Optional[Dict[str, Any]]:
    cleaned = _clean_openstack_profile_name(name)
    conn = get_db()
    cur = conn.cursor()
    cur.execute("SELECT * FROM openstack_clouds WHERE name = ?", (cleaned,))
    row = cur.fetchone()
    conn.close()
    return _openstack_cloud_row_to_dict(row) if row else None


def upsert_openstack_cloud(payload: Any) -> Dict[str, Any]:
    now = datetime.utcnow().isoformat()
    name = _clean_openstack_profile_name(payload.name)
    clouds_file = validate_clouds_file_path(payload.clouds_file, require_exists=False)
    cloud = sanitize_cloud_value(payload.cloud or name, "cloud", allow_empty=False)
    region = sanitize_cloud_value(payload.region, "region")
    interface = sanitize_cloud_value(payload.interface, "interface")
    labels = [item.strip() for item in payload.labels if item.strip()]

    conn = get_db()
    cur = conn.cursor()
    cur.execute(
        """
        INSERT INTO openstack_clouds (
            name, clouds_file, cloud, region, interface, labels, notes, created_at, updated_at
        )
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT(name) DO UPDATE SET
            clouds_file = excluded.clouds_file,
            cloud = excluded.cloud,
            region = excluded.region,
            interface = excluded.interface,
            labels = excluded.labels,
            notes = excluded.notes,
            updated_at = excluded.updated_at
        """,
        (
            name,
            clouds_file,
            cloud,
            region,
            interface,
            json.dumps(labels, ensure_ascii=False),
            (payload.notes or "").strip() or None,
            now,
            now,
        ),
    )
    conn.commit()
    cur.execute("SELECT * FROM openstack_clouds WHERE name = ?", (name,))
    row = cur.fetchone()
    conn.close()
    return _openstack_cloud_row_to_dict(row)


def delete_openstack_cloud(name: str) -> bool:
    cleaned = _clean_openstack_profile_name(name)
    conn = get_db()
    cur = conn.cursor()
    cur.execute("DELETE FROM openstack_clouds WHERE name = ?", (cleaned,))
    deleted = cur.rowcount > 0
    conn.commit()
    conn.close()
    return deleted


def build_k8s_analysis_prompt(cluster: Dict[str, Any], snapshot: Dict[str, Any], prompt: Optional[str]) -> str:
    base_prompt = prompt.strip() if prompt else (
        "쿠버네티스 클러스터 상태를 LLM 기반으로 분석해줘. "
        "노드 Ready 상태, Pod 장애, 이벤트 Warning/Error, 이미지 풀 실패, OOM, Pending, 워크로드 복제 상태를 중심으로 위험도와 조치안을 정리해줘."
    )
    return "\n\n".join(
        [
            base_prompt,
            f"클러스터: {cluster['name']}",
            f"context: {cluster.get('context') or '-'}",
            f"namespace: {cluster.get('namespace') or 'all'}",
            "수집 스냅샷:",
            snapshot_to_text(snapshot),
        ]
    )


# ─────────────────────────────────────────────
# SYSTEM PROMPT 로딩
# ─────────────────────────────────────────────


def load_prompt_file() -> Dict[str, str]:
    """KIKI_SYSTEM_PROMPT_FILE 환경 변수에 지정된 YAML 파일에서 target별 system prompt 로드."""
    global _PROMPT_FILE_CACHE

    if _PROMPT_FILE_CACHE is not None:
        return _PROMPT_FILE_CACHE

    path = os.environ.get("KIKI_SYSTEM_PROMPT_FILE")
    if not path:
        _PROMPT_FILE_CACHE = {}
        return _PROMPT_FILE_CACHE

    if yaml is None:
        print("[KIKI][WARN] KIKI_SYSTEM_PROMPT_FILE 설정됨, 하지만 'yaml' 모듈이 없어 무시합니다.")
        _PROMPT_FILE_CACHE = {}
        return _PROMPT_FILE_CACHE

    try:
        with open(path, "r", encoding="utf-8") as f:
            data = yaml.safe_load(f) or {}
        result: Dict[str, str] = {}
        if isinstance(data, dict):
            for key, val in data.items():
                if isinstance(val, str):
                    result[key.lower()] = val.strip()
        _PROMPT_FILE_CACHE = result
        print(f"[KIKI] Loaded system prompts from file: {path} (keys: {list(result.keys())})")
        return _PROMPT_FILE_CACHE
    except FileNotFoundError:
        print(f"[KIKI][WARN] KIKI_SYSTEM_PROMPT_FILE='{path}' 를 찾을 수 없습니다.")
    except Exception as e:
        print(f"[KIKI][WARN] KIKI_SYSTEM_PROMPT_FILE 로딩 실패: {e}")

    _PROMPT_FILE_CACHE = {}
    return _PROMPT_FILE_CACHE


def get_system_prompt_for_target(target: str) -> str:
    """SYSTEM PROMPT 우선순위: env → 파일 → DEFAULT_SYSTEM_PROMPTS."""
    key = target.lower()

    # 1) per-target env
    env_name = f"KIKI_SYSTEM_PROMPT_{key.upper()}"
    env_val = os.environ.get(env_name)
    if env_val:
        return env_val.strip()

    # 2) 파일 기반
    file_prompts = load_prompt_file()
    if key in file_prompts:
        return file_prompts[key]

    # 3) 기본값
    if key in DEFAULT_SYSTEM_PROMPTS:
        return DEFAULT_SYSTEM_PROMPTS[key]

    return DEFAULT_SYSTEM_PROMPTS["ansible"]


# ─────────────────────────────────────────────
# Upstream 호출 유틸
# ─────────────────────────────────────────────


def _ensure_requests():
    if requests is None:
        raise RuntimeError("requests 모듈이 없습니다. 컨테이너/가상환경에 'pip install requests' 를 추가하세요.")


def _normalize_upstream_url(base: str) -> str:
    """base에 이미 /v1/chat/completions 경로가 있으면 그대로, 아니면 붙인다."""
    if re.search(r"/v\d+/", base):
        return base
    return base.rstrip("/") + "/v1/chat/completions"


def call_upstream_chat(body: bytes) -> dict:
    """OpenAI /v1/chat/completions 요청을 그대로 upstream 에 포워딩."""
    _ensure_requests()

    upstream_base = os.environ.get("KIKI_UPSTREAM_LLM_BASE_URL", "http://127.0.0.1:8000")
    upstream_url = _normalize_upstream_url(upstream_base)

    headers = {"Content-Type": "application/json"}
    api_key = os.environ.get("KIKI_LLM_API_KEY")
    if api_key:
        headers["Authorization"] = f"Bearer {api_key}"

    resp = requests.post(upstream_url, headers=headers, data=body, timeout=600)
    if resp.status_code >= 400:
        raise HTTPException(status_code=resp.status_code, detail=resp.text)

    try:
        return resp.json()
    except Exception:
        raise HTTPException(status_code=502, detail=f"Upstream 응답 JSON 파싱 실패: {resp.text}")


def call_upstream_with_prompt(model: str, system_prompt: str, user_prompt: str) -> str:
    """/api/v1/generate 용: system+user prompt로 upstream LLM 호출."""
    _ensure_requests()

    upstream_base = os.environ.get("KIKI_UPSTREAM_LLM_BASE_URL", "http://127.0.0.1:8000")
    upstream_url = _normalize_upstream_url(upstream_base)

    headers = {"Content-Type": "application/json"}
    api_key = os.environ.get("KIKI_LLM_API_KEY")
    if api_key:
        headers["Authorization"] = f"Bearer {api_key}"

    payload = {
        "model": model,
        "messages": [
            {"role": "system", "content": system_prompt},
            {"role": "user", "content": user_prompt},
        ],
    }

    resp = requests.post(upstream_url, headers=headers, data=json.dumps(payload), timeout=600)
    if resp.status_code >= 400:
        raise RuntimeError(f"Upstream LLM 오류: {resp.status_code} {resp.text}")

    data = resp.json()
    try:
        return data["choices"][0]["message"]["content"]
    except Exception:
        raise RuntimeError(f"Upstream 응답 포맷 이상: {data}")


# ─────────────────────────────────────────────
# Pydantic 모델
# ─────────────────────────────────────────────


class GenerateRequest(BaseModel):
    prompt: str
    target: str = "ansible"     # ansible | k8s | osp | heat
    inventory: Optional[str] = None
    verify: str = "none"        # none | syntax | all


class GenerateResponse(BaseModel):
    target: str
    yaml: str


class IntentRequest(BaseModel):
    prompt: str
    inventory: Optional[str] = None


class IntentResponse(BaseModel):
    target: str
    mode: str
    verify: str
    inventory: Optional[str] = None
    role_name: Optional[str] = None
    os_family: str
    variables: Dict[str, Any]
    risk_level: str
    needs_confirmation: bool
    reasons: List[str]


class RoleFile(BaseModel):
    path: str
    content: str


class GenerateRoleRequest(BaseModel):
    prompt: str
    role_name: Optional[str] = None
    os_family: str = "auto"
    variables: Dict[str, Any] = Field(default_factory=dict)
    save: bool = False
    force: bool = False
    confirm: bool = False


class GenerateRoleResponse(BaseModel):
    role_name: str
    files: List[RoleFile]
    saved_paths: List[str] = []
    intent: Dict[str, Any]


class RunAnsibleRequest(BaseModel):
    yaml: str
    inventory: Optional[str] = None
    mode: str = "syntax"        # syntax | check | apply
    confirm: bool = False


class RunAnsibleResponse(BaseModel):
    ok: bool
    mode: str
    returncode: int
    command: List[str]
    playbook_path: str
    stdout: str
    stderr: str


class AIOpsAnalyzeRequest(BaseModel):
    incident_id: Optional[str] = None
    error_family: Optional[str] = None
    namespace: Optional[str] = None
    pod: Optional[str] = None
    message: Optional[str] = None


class LogOpsJobRequest(BaseModel):
    title: str
    inventory: str = "lab"
    group_name: str = "web"
    prompt: str
    constraints: List[str] = Field(default_factory=list)


class LogOpsRunRequest(BaseModel):
    confirm: bool = False


class LogOpsServerRequest(BaseModel):
    name: str
    host: str
    port: int = Field(default=22, ge=1, le=65535)
    username: Optional[str] = None
    group_name: str = "web"
    inventory: str = "lab"
    tags: List[str] = Field(default_factory=list)
    notes: Optional[str] = None


class LogOpsServerSyncRequest(BaseModel):
    inventory: str = "lab"
    group_name: str = "kiki_registered"
    server_names: List[str] = Field(default_factory=list)


class LogOpsServerAnalyzeRequest(BaseModel):
    title: str = "등록 서버 상태 분석"
    inventory: str = "lab"
    group_name: str = "kiki_registered"
    server_names: List[str] = Field(default_factory=list)
    prompt: Optional[str] = None
    constraints: List[str] = Field(default_factory=list)
    sync_inventory: bool = True


class GeneratedInventoryRequest(BaseModel):
    inventory: str = "lab"
    group_name: str = "kiki_registered"
    server_names: List[str] = Field(default_factory=list)


class K8sClusterRequest(BaseModel):
    name: str
    kubeconfig: Optional[str] = None
    context: Optional[str] = None
    namespace: Optional[str] = None
    labels: List[str] = Field(default_factory=list)
    notes: Optional[str] = None


class OpenStackCloudRequest(BaseModel):
    name: str
    clouds_file: Optional[str] = None
    cloud: Optional[str] = None
    region: Optional[str] = None
    interface: Optional[str] = None
    labels: List[str] = Field(default_factory=list)
    notes: Optional[str] = None


class K8sAnalyzeRequest(BaseModel):
    cluster_name: str
    prompt: Optional[str] = None
    include_snapshot: bool = True


class RegisterRequest(BaseModel):
    username: str
    password: str


class LoginRequest(BaseModel):
    username: str
    password: str


class LoginResponse(BaseModel):
    access_token: str
    token_type: str = "bearer"


class HistoryItem(BaseModel):
    id: int
    command_type: str
    prompt: str
    target: Optional[str] = None
    created_at: str


class HistoryResponse(BaseModel):
    items: List[HistoryItem]


# ─────────────────────────────────────────────
# 현재 사용자 확인 (헤더 기반)
# ─────────────────────────────────────────────


def get_current_user(x_kiki_user_token: Optional[str] = Header(None)):
    """X-KIKI-USER-TOKEN 헤더를 통해 로그인 사용자 조회. 없으면 None, 잘못되면 401."""
    if not x_kiki_user_token:
        return None
    user = get_user_by_token(x_kiki_user_token)
    if not user:
        raise HTTPException(status_code=401, detail="Invalid or expired user token")
    return user


# 앱 시작 시 DB 초기화
init_db()


# ─────────────────────────────────────────────
# Auth / History API
# ─────────────────────────────────────────────


@app.post("/api/v1/register")
def register(req: RegisterRequest):
    try:
        create_user(req.username, req.password)
    except sqlite3.IntegrityError:
        raise HTTPException(status_code=400, detail="Username already exists")
    return {"status": "ok", "username": req.username}


@app.post("/api/v1/login", response_model=LoginResponse)
def login(req: LoginRequest):
    user = authenticate_user(req.username, req.password)
    if not user:
        raise HTTPException(status_code=401, detail="Invalid username or password")
    token = create_session(user["id"])
    return LoginResponse(access_token=token)


@app.post("/api/v1/logout")
def logout(x_kiki_user_token: Optional[str] = Header(None)):
    if x_kiki_user_token:
        revoke_session(x_kiki_user_token)
    return {"status": "ok"}


@app.get("/api/v1/history", response_model=HistoryResponse)
def get_history(limit: int = 20, current_user=Depends(get_current_user)):
    if not current_user:
        raise HTTPException(status_code=401, detail="User token is required")
    rows = get_recent_logs(current_user["id"], limit=limit)
    items = [
        HistoryItem(
            id=r["id"],
            command_type=r["command_type"],
            prompt=r["prompt"],
            target=r["target"],
            created_at=r["created_at"],
        )
        for r in rows
    ]
    return HistoryResponse(items=items)


@app.get("/api/v1/history/summary")
def get_history_summary(limit: int = 20, current_user=Depends(get_current_user)):
    if not current_user:
        raise HTTPException(status_code=401, detail="User token is required")
    rows = get_recent_logs(current_user["id"], limit=limit)
    if not rows:
        return {"summary": "아직 기록된 명령이 없습니다."}

    bullet_lines = []
    for r in rows:
        bullet_lines.append(
            f"- [{r['created_at']}] ({r['command_type']} / {r['target'] or '-'}) {r['prompt']}"
        )

    history_text = "\n".join(bullet_lines)

    system_prompt = (
        "You are an assistant that summarizes a user's past infrastructure automation commands.\n"
        "Explain in Korean, in 3~6 bullet points, what kind of work this user has done.\n"
        "Be concise and high-level (e.g., 'OpenStack 프로젝트/네트워크 생성', 'Kubernetes Deployment 배포 자동화' 등)."
    )
    user_prompt = "사용자가 과거에 다음과 같은 명령을 수행했습니다:\n\n" + history_text

    model = os.environ.get("KIKI_LLM_MODEL", "local-model")
    summary = call_upstream_with_prompt(model=model, system_prompt=system_prompt, user_prompt=user_prompt)

    return {"summary": summary.strip()}


# ─────────────────────────────────────────────
# 헬스체크
# ─────────────────────────────────────────────



@app.get("/health")
def health():
    return {"status": "ok", "service": "kiki-agentd"}


@app.get("/api/v1/status")
def status():
    upstream_base = os.environ.get("KIKI_UPSTREAM_LLM_BASE_URL", "http://127.0.0.1:8000")
    return {
        "status": "ok",
        "service": "kiki-agentd",
        "model": os.environ.get("KIKI_LLM_MODEL", "local-model"),
        "upstream": _normalize_upstream_url(upstream_base),
        "work_dir": os.environ.get("WORK_DIR", "/work"),
        "runner": {
            "ansible": ["syntax", "check", "apply"],
            "role_generator": "enabled",
            "intent_detector": "enabled",
            "aiops": "enabled",
            "logops": "enabled",
            "logops_base_url": logops_base_url(),
            "k8s_analysis": "enabled",
            "generated_inventories": "enabled",
            "shell": "disabled",
        },
    }


@app.post("/api/v1/intent", response_model=IntentResponse)
def intent(req: IntentRequest):
    return IntentResponse(**detect_intent(req.prompt, inventory=req.inventory))


@app.get("/api/v1/aiops/status")
def get_aiops_status():
    return aiops_status()


@app.get("/api/v1/aiops/incidents")
def get_aiops_incidents(limit: int = 20):
    try:
        return {"items": list_incidents(limit=limit)}
    except AIOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))


@app.get("/api/v1/aiops/incidents/{incident_id}")
def get_aiops_incident(incident_id: str):
    try:
        return get_incident(incident_id)
    except AIOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))


@app.post("/api/v1/aiops/incidents")
def post_aiops_incident(payload: Dict[str, Any], current_user=Depends(get_current_user)):
    try:
        result = create_incident(payload)
    except AIOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="aiops-create-incident",
            prompt=str(payload.get("incident_id") or "incident"),
            target="aiops",
        )
    return result


@app.post("/api/v1/aiops/analyze")
def post_aiops_analyze(req: AIOpsAnalyzeRequest, current_user=Depends(get_current_user)):
    try:
        result = analyze_incident(
            incident_id=req.incident_id,
            error_family=req.error_family,
            namespace=req.namespace,
            pod=req.pod,
            message=req.message,
        )
    except AIOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="aiops-analyze",
            prompt=req.incident_id or req.error_family or "manual",
            target="aiops",
        )
    return result


@app.get("/api/v1/inventories/generated")
def get_generated_inventories():
    return {"items": list_generated_inventory_options()}


@app.post("/api/v1/inventories/generated")
def post_generated_inventory(req: GeneratedInventoryRequest, current_user=Depends(get_current_user)):
    inventory = _clean_inventory_name(req.inventory)
    group_name = _clean_group_name(req.group_name)
    servers = select_managed_servers(inventory=inventory, server_names=req.server_names)
    if group_name != "kiki_registered":
        servers = [server for server in servers if _clean_group_name(server["group_name"]) == group_name]
    if not servers:
        raise HTTPException(status_code=404, detail="registered servers not found")

    try:
        result = write_generated_inventory_file(inventory, group_name, servers)
    except ValueError as e:
        raise HTTPException(status_code=400, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="generate-inventory",
            prompt=f"{inventory}/{group_name}: {len(servers)} servers",
            target=result["path"],
        )
    return result


@app.get("/api/v1/k8s/status")
def get_k8s_status():
    return k8s_status()


@app.get("/api/v1/k8s/clusters")
def get_k8s_clusters():
    return {"items": list_k8s_clusters()}


@app.post("/api/v1/k8s/clusters")
def post_k8s_cluster(req: K8sClusterRequest, current_user=Depends(get_current_user)):
    try:
        cluster = upsert_k8s_cluster(req)
    except (ValueError, K8sAnalysisError) as e:
        raise HTTPException(status_code=400, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="k8s-register-cluster",
            prompt=cluster["name"],
            target=cluster.get("context") or "k8s",
        )
    return {"cluster": cluster}


@app.delete("/api/v1/k8s/clusters/{name}")
def delete_k8s_cluster_endpoint(name: str, current_user=Depends(get_current_user)):
    try:
        deleted = delete_k8s_cluster(name)
    except ValueError as e:
        raise HTTPException(status_code=400, detail=str(e))
    if not deleted:
        raise HTTPException(status_code=404, detail="cluster not found")

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="k8s-delete-cluster",
            prompt=name,
            target="k8s",
        )
    return {"deleted": True, "name": name}


@app.get("/api/v1/openstack/status")
def get_openstack_status():
    return openstack_status()


@app.get("/api/v1/openstack/clouds")
def get_openstack_clouds():
    return {"items": list_openstack_clouds()}


@app.post("/api/v1/openstack/clouds")
def post_openstack_cloud(req: OpenStackCloudRequest, current_user=Depends(get_current_user)):
    try:
        cloud = upsert_openstack_cloud(req)
    except (ValueError, OpenStackAccessError) as e:
        raise HTTPException(status_code=400, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="openstack-register-cloud",
            prompt=cloud["name"],
            target=cloud.get("cloud") or "openstack",
        )
    return {"cloud": cloud}


@app.delete("/api/v1/openstack/clouds/{name}")
def delete_openstack_cloud_endpoint(name: str, current_user=Depends(get_current_user)):
    try:
        deleted = delete_openstack_cloud(name)
    except ValueError as e:
        raise HTTPException(status_code=400, detail=str(e))
    if not deleted:
        raise HTTPException(status_code=404, detail="OpenStack cloud profile not found")

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="openstack-delete-cloud",
            prompt=name,
            target="openstack",
        )
    return {"deleted": True, "name": name}


@app.post("/api/v1/k8s/analyze")
def post_k8s_analyze(req: K8sAnalyzeRequest, current_user=Depends(get_current_user)):
    cluster = get_k8s_cluster(req.cluster_name)
    if not cluster:
        raise HTTPException(status_code=404, detail="cluster not found")

    try:
        snapshot = collect_cluster_snapshot(
            kubeconfig=cluster.get("kubeconfig") or None,
            context=cluster.get("context") or None,
            namespace=cluster.get("namespace") or None,
        )
    except K8sAnalysisError as e:
        raise HTTPException(status_code=400, detail=str(e))

    model = os.environ.get("KIKI_LLM_MODEL", "local-model")
    system_prompt = (
        "You are KIKI, a Kubernetes SRE analysis assistant. "
        "Analyze only the provided read-only kubectl snapshot. "
        "Answer in Korean with risk level, evidence, root-cause hypotheses, and next actions."
    )
    user_prompt = build_k8s_analysis_prompt(cluster, snapshot, req.prompt)

    analysis_error = ""
    analysis = ""
    try:
        analysis = call_upstream_with_prompt(
            model=model,
            system_prompt=system_prompt,
            user_prompt=user_prompt,
        ).strip()
    except Exception as e:
        analysis_error = str(e)

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="k8s-analyze",
            prompt=cluster["name"],
            target=cluster.get("context") or "k8s",
        )

    result: Dict[str, Any] = {
        "cluster": cluster,
        "heuristics": snapshot.get("heuristics"),
        "analysis": analysis,
        "analysis_error": analysis_error,
    }
    if req.include_snapshot:
        result["snapshot"] = snapshot
    return result


@app.get("/api/v1/logops/status")
def get_logops_status():
    return logops_status()


@app.get("/api/v1/logops/inventories")
def get_logops_inventories():
    try:
        return list_logops_inventories()
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))


@app.get("/api/v1/logops/servers")
def get_logops_servers(inventory: Optional[str] = None):
    return {"items": list_managed_servers(inventory=inventory)}


@app.post("/api/v1/logops/servers")
def post_logops_server(req: LogOpsServerRequest, current_user=Depends(get_current_user)):
    try:
        server = upsert_managed_server(req)
    except ValueError as e:
        raise HTTPException(status_code=400, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="logops-register-server",
            prompt=server["name"],
            target=server["host"],
        )
    return {"server": server}


@app.delete("/api/v1/logops/servers/{name}")
def delete_logops_server(name: str, current_user=Depends(get_current_user)):
    try:
        deleted = delete_managed_server(name)
    except ValueError as e:
        raise HTTPException(status_code=400, detail=str(e))
    if not deleted:
        raise HTTPException(status_code=404, detail="server not found")

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="logops-delete-server",
            prompt=name,
            target="server-registry",
        )
    return {"deleted": True, "name": name}


@app.post("/api/v1/logops/servers/sync")
def post_logops_servers_sync(req: LogOpsServerSyncRequest, current_user=Depends(get_current_user)):
    inventory = _clean_inventory_name(req.inventory)
    group_name = _clean_group_name(req.group_name)
    servers = select_managed_servers(inventory=inventory, server_names=req.server_names)
    if not servers:
        raise HTTPException(status_code=404, detail="registered servers not found")

    content = build_logops_inventory_yaml(servers, group_name=group_name)
    generated_inventory = write_generated_inventory_file(inventory, group_name, servers)
    try:
        sync_result = update_logops_inventory(inventory, content)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="logops-sync-inventory",
            prompt=f"{inventory}: {len(servers)} servers",
            target=group_name,
        )
    return {
        "inventory": inventory,
        "group_name": group_name,
        "server_count": len(servers),
        "servers": servers,
        "inventory_content": content,
        "generated_inventory": generated_inventory,
        "sync_result": sync_result,
    }


@app.post("/api/v1/logops/servers/analyze")
def post_logops_servers_analyze(req: LogOpsServerAnalyzeRequest, current_user=Depends(get_current_user)):
    inventory = _clean_inventory_name(req.inventory)
    group_name = _clean_group_name(req.group_name)
    servers = select_managed_servers(inventory=inventory, server_names=req.server_names)
    if not servers:
        raise HTTPException(status_code=404, detail="registered servers not found")

    inventory_content = build_logops_inventory_yaml(servers, group_name=group_name)
    generated_inventory = write_generated_inventory_file(inventory, group_name, servers)
    sync_result: Dict[str, Any] = {"skipped": True}
    if req.sync_inventory:
        try:
            sync_result = update_logops_inventory(inventory, inventory_content)
        except LogOpsError as e:
            raise HTTPException(status_code=502, detail=str(e))

    constraints = [
        "등록된 서버에 대해 읽기 중심의 상태 점검과 로그 수집을 우선 수행합니다.",
        "실제 변경은 사용자가 별도 승인하기 전까지 수행하지 않습니다.",
        "서버별 위험도, 근거 로그, 권장 조치를 한국어로 요약합니다.",
    ]
    constraints.extend(item.strip() for item in req.constraints if item.strip())

    payload = {
        "title": req.title.strip() or "등록 서버 상태 분석",
        "inventory": inventory,
        "group_name": group_name,
        "prompt": build_server_analysis_prompt(servers, req.prompt, group_name),
        "constraints": constraints,
    }
    try:
        job = create_logops_job(payload)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="logops-analyze-servers",
            prompt=payload["title"],
            target=group_name,
        )
    return {
        "job": job,
        "server_count": len(servers),
        "servers": servers,
        "inventory": inventory,
        "group_name": group_name,
        "inventory_content": inventory_content,
        "generated_inventory": generated_inventory,
        "sync_result": sync_result,
    }


@app.get("/api/v1/logops/jobs")
def get_logops_jobs():
    try:
        return list_logops_jobs()
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))


@app.post("/api/v1/logops/jobs")
def post_logops_job(req: LogOpsJobRequest, current_user=Depends(get_current_user)):
    payload = req.dict()
    payload["constraints"] = [item.strip() for item in req.constraints if item.strip()]
    try:
        result = create_logops_job(payload)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="logops-create-job",
            prompt=req.title,
            target=req.group_name,
        )
    return result


@app.get("/api/v1/logops/jobs/{job_id}")
def get_logops_job_detail(job_id: str):
    try:
        return get_logops_job(job_id)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))


@app.post("/api/v1/logops/jobs/{job_id}/collect")
def post_logops_collect(job_id: str, current_user=Depends(get_current_user)):
    try:
        result = collect_logops_server_logs(job_id)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="logops-collect",
            prompt=job_id,
            target="system-logs",
        )
    return result


@app.get("/api/v1/logops/jobs/{job_id}/analysis")
def get_logops_analysis(job_id: str):
    try:
        return analyze_logops_logs(job_id)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))


@app.post("/api/v1/logops/jobs/{job_id}/vector-index")
def post_logops_vector_index(job_id: str, current_user=Depends(get_current_user)):
    try:
        result = build_logops_vector_index(job_id)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="logops-vector-index",
            prompt=job_id,
            target="logs",
        )
    return result


@app.get("/api/v1/logops/jobs/{job_id}/rag-context")
def get_logops_rag(job_id: str):
    try:
        return get_logops_rag_context(job_id)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))


@app.post("/api/v1/logops/jobs/{job_id}/remediate")
def post_logops_remediate(job_id: str, current_user=Depends(get_current_user)):
    try:
        result = remediate_logops_logs(job_id)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="logops-remediate",
            prompt=job_id,
            target="logs",
        )
    return result


@app.post("/api/v1/logops/jobs/{job_id}/validate")
def post_logops_validate(job_id: str, current_user=Depends(get_current_user)):
    try:
        result = validate_logops_job(job_id)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="logops-validate",
            prompt=job_id,
            target="playbook",
        )
    return result


@app.post("/api/v1/logops/jobs/{job_id}/dryrun")
def post_logops_dryrun(job_id: str, current_user=Depends(get_current_user)):
    try:
        result = dryrun_logops_job(job_id)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="logops-dryrun",
            prompt=job_id,
            target="ansible",
        )
    return result


@app.post("/api/v1/logops/jobs/{job_id}/run")
def post_logops_run(job_id: str, req: LogOpsRunRequest, current_user=Depends(get_current_user)):
    if not current_user:
        raise HTTPException(status_code=401, detail="run requires a logged-in user token")
    if not req.confirm:
        raise HTTPException(status_code=400, detail="run requires confirm=true")

    try:
        result = run_logops_job(job_id)
    except LogOpsError as e:
        raise HTTPException(status_code=502, detail=str(e))

    log_command(
        user_id=current_user["id"],
        command_type="logops-run",
        prompt=job_id,
        target="ansible",
    )
    return result


# ─────────────────────────────────────────────
# OpenAI 호환: /v1/chat/completions
# ─────────────────────────────────────────────

@app.post("/v1/chat/completions")
async def chat_completions(request: Request, current_user=Depends(get_current_user)):
    """
    kiki --base-url http://agentd:8082 로 들어오는 OpenAI chat/completions 요청을
    실제 LLM 서버(KIKI_UPSTREAM_LLM_BASE_URL)로 프록시한다.
    """
    body = await request.body()

    # 사용자 메시지 추출 (마지막 user 메시지 기준)
    user_content = ""
    try:
        body_json = json.loads(body.decode("utf-8"))
        messages = body_json.get("messages", [])
        for m in reversed(messages):
            if m.get("role") == "user":
                user_content = m.get("content", "")
                break
    except Exception:
        user_content = ""

    # 로그인한 사용자라면 명령 로그 기록
    if current_user and user_content:
        log_command(
            user_id=current_user["id"],
            command_type="chat",
            prompt=user_content,
            target=None,
        )

    result = call_upstream_chat(body)
    return result


# ─────────────────────────────────────────────
# 구조화된 API: /api/v1/generate
# ─────────────────────────────────────────────

@app.post("/api/v1/generate", response_model=GenerateResponse)
def generate(req: GenerateRequest, current_user=Depends(get_current_user)):
    """
    자연어 + target에 맞는 system prompt를 구성해 upstream LLM 호출.
    결과는 YAML/Ansible/Heat 템플릿 텍스트.
    """

    model = os.environ.get("KIKI_LLM_MODEL", "local-model")

    # 1) 외부 설정 (env/file/기본값)에서 target별 system prompt 가져오기
    system_prompt = get_system_prompt_for_target(req.target)

    # 2) verify 수준에 따라 조건 추가
    if req.verify in ("syntax", "all"):
        system_prompt += "\n- The YAML must be syntactically valid."
    if req.verify == "all":
        system_prompt += "\n- Make resources idempotent and follow best practices."

    # 3) 추가 컨텍스트 구성
    extra_ctx = []
    if req.inventory:
        extra_ctx.append(f"Inventory context: {req.inventory}")
    if req.target != "heat":
        extra_ctx.append("Return a full Ansible Playbook YAML.")
    else:
        extra_ctx.append("Return only the Heat template YAML.")

    # 4) 로그인한 사용자의 과거 명령을 간단 RAG 스타일로 붙이기
    if current_user:
        rag_ctx = build_rag_context(current_user["id"], req.prompt)
        if rag_ctx:
            extra_ctx.append(
                "Below are some of this user's previous related commands:\n" + rag_ctx
            )

    user_prompt = req.prompt
    if extra_ctx:
        user_prompt = user_prompt + "\n\n[Context]\n" + "\n".join(extra_ctx)

    try:
        yaml_text = call_upstream_with_prompt(
            model=model,
            system_prompt=system_prompt,
            user_prompt=user_prompt,
        )
    except Exception as e:
        raise HTTPException(status_code=500, detail=str(e))

    # 5) generate 명령 로그 기록
    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="generate",
            prompt=req.prompt,
            target=req.target,
        )

    return GenerateResponse(target=req.target, yaml=yaml_text)


@app.post("/api/v1/generate/role", response_model=GenerateRoleResponse)
def generate_role(req: GenerateRoleRequest, current_user=Depends(get_current_user)):
    intent_data = detect_intent(req.prompt)
    role_name = sanitize_role_name(req.role_name or intent_data.get("role_name"))
    os_family = req.os_family if req.os_family != "auto" else str(intent_data.get("os_family") or "auto")

    variables: Dict[str, Any] = {}
    variables.update(intent_data.get("variables") or {})
    variables.update(req.variables or {})

    try:
        files = build_role_files(
            prompt=req.prompt,
            role_name=role_name,
            os_family=os_family,
            variables=variables,
        )
        saved_paths: List[str] = []
        if req.save:
            if not req.confirm:
                raise RoleGeneratorError("save requires confirm=true")
            saved_paths = save_role_files(files, force=req.force)
    except RoleGeneratorError as e:
        raise HTTPException(status_code=400, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="generate-role",
            prompt=req.prompt,
            target=role_name,
        )

    return GenerateRoleResponse(
        role_name=role_name,
        files=[RoleFile(path=path, content=content) for path, content in files.items()],
        saved_paths=saved_paths,
        intent=intent_data,
    )


@app.post("/api/v1/run/ansible", response_model=RunAnsibleResponse)
def run_ansible(req: RunAnsibleRequest, current_user=Depends(get_current_user)):
    """
    Run generated Ansible YAML through a constrained Python runner.
    Arbitrary shell execution is intentionally not supported.
    """
    if req.mode not in ("syntax", "check", "apply"):
        raise HTTPException(status_code=400, detail="mode must be one of: syntax, check, apply")

    if req.mode == "apply":
        if not current_user:
            raise HTTPException(status_code=401, detail="apply requires a logged-in user token")
        if not req.confirm:
            raise HTTPException(status_code=400, detail="apply requires confirm=true")

    try:
        result = run_ansible_yaml(
            req.yaml,
            inventory=req.inventory,
            mode=req.mode,
        )
    except RunnerError as e:
        raise HTTPException(status_code=400, detail=str(e))

    if current_user:
        log_command(
            user_id=current_user["id"],
            command_type="run-ansible",
            prompt=f"{req.mode}: {result['playbook_path']}",
            target="ansible",
        )

    return RunAnsibleResponse(**result)
