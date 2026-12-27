import json
import os
from contextvars import ContextVar
from typing import Dict, Optional
from urllib.parse import quote

import requests

_agent_user_token: ContextVar[Optional[str]] = ContextVar("agent_user_token", default=None)


def _agent_base_url() -> str:
    return os.environ.get("KIKI_AGENT_BASE_URL", "http://127.0.0.1:8082").rstrip("/")


def set_agent_user_token(user_token: Optional[str]):
    return _agent_user_token.set(user_token or None)


def reset_agent_user_token(token) -> None:
    _agent_user_token.reset(token)


def _agent_headers() -> Dict[str, str]:
    headers = {"Content-Type": "application/json"}
    token = _agent_user_token.get() or os.environ.get("KIKI_USER_TOKEN")
    if token:
        headers["X-KIKI-USER-TOKEN"] = token
    return headers


def _post_agent(path: str, payload: Dict[str, object], timeout: int = 600) -> Dict[str, object]:
    resp = requests.post(
        _agent_base_url() + path,
        headers=_agent_headers(),
        data=json.dumps(payload),
        timeout=timeout,
    )
    if resp.status_code >= 400:
        raise RuntimeError(f"{resp.status_code}: {resp.text}")
    return resp.json()


def _get_agent(path: str, timeout: int = 30) -> Dict[str, object]:
    resp = requests.get(
        _agent_base_url() + path,
        headers=_agent_headers(),
        timeout=timeout,
    )
    if resp.status_code >= 400:
        raise RuntimeError(f"{resp.status_code}: {resp.text}")
    return resp.json()


def _delete_agent(path: str, timeout: int = 30) -> Dict[str, object]:
    resp = requests.delete(
        _agent_base_url() + path,
        headers=_agent_headers(),
        timeout=timeout,
    )
    if resp.status_code >= 400:
        raise RuntimeError(f"{resp.status_code}: {resp.text}")
    return resp.json()


def register_user(username: str, password: str) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/register",
        {"username": username, "password": password},
        timeout=30,
    )


def login_user(username: str, password: str) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/login",
        {"username": username, "password": password},
        timeout=30,
    )


def get_user_history(limit: int = 20) -> Dict[str, object]:
    return _get_agent(f"/api/v1/history?limit={limit}", timeout=30)


def get_user_history_summary(limit: int = 20) -> Dict[str, object]:
    return _get_agent(f"/api/v1/history/summary?limit={limit}", timeout=60)


def get_agent_status() -> Dict[str, object]:
    return _get_agent("/api/v1/status")


def get_aiops_status() -> Dict[str, object]:
    return _get_agent("/api/v1/aiops/status")


def list_aiops_incidents(limit: int = 20) -> Dict[str, object]:
    return _get_agent(f"/api/v1/aiops/incidents?limit={limit}")


def get_aiops_incident(incident_id: str) -> Dict[str, object]:
    return _get_agent("/api/v1/aiops/incidents/" + quote(incident_id, safe=""))


def analyze_aiops_incident(
    incident_id: Optional[str] = None,
    error_family: Optional[str] = None,
    namespace: Optional[str] = None,
    pod: Optional[str] = None,
    message: Optional[str] = None,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/aiops/analyze",
        {
            "incident_id": incident_id,
            "error_family": error_family,
            "namespace": namespace,
            "pod": pod,
            "message": message,
        },
        timeout=180,
    )


def detect_intent(prompt: str, inventory: Optional[str] = None) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/intent",
        {
            "prompt": prompt,
            "inventory": inventory,
        },
    )


def llm_chat_simple(prompt: str) -> str:
    model = os.environ.get("KIKI_LLM_MODEL", "local-model")
    data = _post_agent(
        "/v1/chat/completions",
        {
            "model": model,
            "messages": [
                {
                    "role": "system",
                    "content": "당신은 인프라와 데브옵스를 돕는 KIKI입니다. 모든 답변은 한국어로 작성하세요.",
                },
                {"role": "user", "content": prompt},
            ],
        },
    )
    return str(data["choices"][0]["message"]["content"])


def llm_ansible_ai(prompt: str, target: str, inventory: Optional[str], verify: str) -> str:
    data = _post_agent(
        "/api/v1/generate",
        {
            "prompt": prompt,
            "target": target,
            "inventory": inventory,
            "verify": verify,
        },
    )
    return str(data["yaml"])


def generate_role(
    prompt: str,
    role_name: Optional[str],
    os_family: str,
    variables: Optional[Dict[str, object]] = None,
    save: bool = False,
    force: bool = False,
    confirm: bool = False,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/generate/role",
        {
            "prompt": prompt,
            "role_name": role_name,
            "os_family": os_family,
            "variables": variables or {},
            "save": save,
            "force": force,
            "confirm": confirm,
        },
    )


def run_ansible_yaml(
    yaml_text: str,
    inventory: Optional[str],
    mode: str,
    confirm: bool = False,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/run/ansible",
        {
            "yaml": yaml_text,
            "inventory": inventory,
            "mode": mode,
            "confirm": confirm,
        },
    )


def get_logops_status() -> Dict[str, object]:
    return _get_agent("/api/v1/logops/status")


def list_logops_jobs() -> Dict[str, object]:
    return _get_agent("/api/v1/logops/jobs")


def list_logops_inventories() -> Dict[str, object]:
    return _get_agent("/api/v1/logops/inventories")


def list_logops_servers(inventory: Optional[str] = None) -> Dict[str, object]:
    path = "/api/v1/logops/servers"
    if inventory:
        path += "?inventory=" + quote(inventory, safe="")
    return _get_agent(path)


def list_generated_inventories() -> Dict[str, object]:
    return _get_agent("/api/v1/inventories/generated")


def get_k8s_status() -> Dict[str, object]:
    return _get_agent("/api/v1/k8s/status")


def list_k8s_clusters() -> Dict[str, object]:
    return _get_agent("/api/v1/k8s/clusters")


def register_k8s_cluster(
    name: str,
    kubeconfig: Optional[str],
    context: Optional[str],
    namespace: Optional[str],
    labels: Optional[list] = None,
    notes: Optional[str] = None,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/k8s/clusters",
        {
            "name": name,
            "kubeconfig": kubeconfig,
            "context": context,
            "namespace": namespace,
            "labels": labels or [],
            "notes": notes,
        },
        timeout=60,
    )


def delete_k8s_cluster(name: str) -> Dict[str, object]:
    return _delete_agent("/api/v1/k8s/clusters/" + quote(name, safe=""))


def get_openstack_status() -> Dict[str, object]:
    return _get_agent("/api/v1/openstack/status")


def list_openstack_clouds() -> Dict[str, object]:
    return _get_agent("/api/v1/openstack/clouds")


def register_openstack_cloud(
    name: str,
    clouds_file: Optional[str],
    cloud: Optional[str],
    region: Optional[str],
    interface: Optional[str],
    labels: Optional[list] = None,
    notes: Optional[str] = None,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/openstack/clouds",
        {
            "name": name,
            "clouds_file": clouds_file,
            "cloud": cloud,
            "region": region,
            "interface": interface,
            "labels": labels or [],
            "notes": notes,
        },
        timeout=60,
    )


def logout_user() -> Dict[str, object]:
    return _post_agent("/api/v1/logout", {}, timeout=30)


def delete_openstack_cloud(name: str) -> Dict[str, object]:
    return _delete_agent("/api/v1/openstack/clouds/" + quote(name, safe=""))


def analyze_k8s_cluster(
    cluster_name: str,
    prompt: Optional[str] = None,
    include_snapshot: bool = True,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/k8s/analyze",
        {
            "cluster_name": cluster_name,
            "prompt": prompt,
            "include_snapshot": include_snapshot,
        },
        timeout=300,
    )


def generate_inventory_file(
    inventory: str,
    group_name: str,
    server_names: Optional[list] = None,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/inventories/generated",
        {
            "inventory": inventory,
            "group_name": group_name,
            "server_names": server_names or [],
        },
        timeout=60,
    )


def register_logops_server(
    name: str,
    host: str,
    port: int,
    username: Optional[str],
    group_name: str,
    inventory: str,
    tags: Optional[list] = None,
    notes: Optional[str] = None,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/logops/servers",
        {
            "name": name,
            "host": host,
            "port": port,
            "username": username,
            "group_name": group_name,
            "inventory": inventory,
            "tags": tags or [],
            "notes": notes,
        },
        timeout=60,
    )


def delete_logops_server(name: str) -> Dict[str, object]:
    return _delete_agent("/api/v1/logops/servers/" + quote(name, safe=""))


def sync_logops_servers(
    inventory: str,
    group_name: str,
    server_names: Optional[list] = None,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/logops/servers/sync",
        {
            "inventory": inventory,
            "group_name": group_name,
            "server_names": server_names or [],
        },
        timeout=120,
    )


def analyze_logops_servers(
    title: str,
    inventory: str,
    group_name: str,
    server_names: Optional[list] = None,
    prompt: Optional[str] = None,
    constraints: Optional[list] = None,
    sync_inventory: bool = True,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/logops/servers/analyze",
        {
            "title": title,
            "inventory": inventory,
            "group_name": group_name,
            "server_names": server_names or [],
            "prompt": prompt,
            "constraints": constraints or [],
            "sync_inventory": sync_inventory,
        },
        timeout=180,
    )


def create_logops_job(
    title: str,
    inventory: str,
    group_name: str,
    prompt: str,
    constraints: Optional[list] = None,
) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/logops/jobs",
        {
            "title": title,
            "inventory": inventory,
            "group_name": group_name,
            "prompt": prompt,
            "constraints": constraints or [],
        },
        timeout=60,
    )


def get_logops_job(job_id: str) -> Dict[str, object]:
    return _get_agent("/api/v1/logops/jobs/" + quote(job_id, safe=""))


def collect_logops_server_logs(job_id: str) -> Dict[str, object]:
    return _post_agent("/api/v1/logops/jobs/" + quote(job_id, safe="") + "/collect", {}, timeout=600)


def analyze_logops_logs(job_id: str) -> Dict[str, object]:
    return _get_agent("/api/v1/logops/jobs/" + quote(job_id, safe="") + "/analysis", timeout=120)


def build_logops_vector_index(job_id: str) -> Dict[str, object]:
    return _post_agent("/api/v1/logops/jobs/" + quote(job_id, safe="") + "/vector-index", {}, timeout=600)


def get_logops_rag_context(job_id: str) -> Dict[str, object]:
    return _get_agent("/api/v1/logops/jobs/" + quote(job_id, safe="") + "/rag-context", timeout=120)


def remediate_logops_logs(job_id: str) -> Dict[str, object]:
    return _post_agent("/api/v1/logops/jobs/" + quote(job_id, safe="") + "/remediate", {}, timeout=300)


def validate_logops_job(job_id: str) -> Dict[str, object]:
    return _post_agent("/api/v1/logops/jobs/" + quote(job_id, safe="") + "/validate", {}, timeout=300)


def dryrun_logops_job(job_id: str) -> Dict[str, object]:
    return _post_agent("/api/v1/logops/jobs/" + quote(job_id, safe="") + "/dryrun", {}, timeout=600)


def run_logops_job(job_id: str, confirm: bool = False) -> Dict[str, object]:
    return _post_agent(
        "/api/v1/logops/jobs/" + quote(job_id, safe="") + "/run",
        {"confirm": confirm},
        timeout=600,
    )
