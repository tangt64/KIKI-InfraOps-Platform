import os
import re
from pathlib import Path
from typing import Optional

from fastapi import Cookie, Depends, FastAPI, File, Form, Request, UploadFile
from fastapi.responses import HTMLResponse, JSONResponse
from fastapi.staticfiles import StaticFiles
from fastapi.templating import Jinja2Templates

from kiki_core import (
    analyze_aiops_incident,
    analyze_k8s_cluster,
    analyze_logops_servers,
    analyze_logops_logs,
    build_logops_vector_index,
    collect_logops_server_logs,
    create_logops_job,
    delete_k8s_cluster,
    delete_logops_server,
    delete_openstack_cloud,
    detect_intent,
    dryrun_logops_job,
    generate_role,
    generate_inventory_file,
    get_agent_status,
    get_aiops_status,
    get_k8s_status,
    get_logops_job,
    get_logops_rag_context,
    get_logops_status,
    get_openstack_status,
    list_aiops_incidents,
    list_generated_inventories,
    list_k8s_clusters,
    list_logops_inventories,
    list_logops_jobs,
    list_logops_servers,
    list_openstack_clouds,
    llm_ansible_ai,
    llm_chat_simple,
    get_user_history,
    get_user_history_summary,
    login_user,
    logout_user,
    register_logops_server,
    register_k8s_cluster,
    register_openstack_cloud,
    register_user,
    remediate_logops_logs,
    reset_agent_user_token,
    run_ansible_yaml,
    run_logops_job,
    set_agent_user_token,
    sync_logops_servers,
    validate_logops_job,
)

AUTH_TOKEN_COOKIE = "kiki_user_token"
AUTH_USERNAME_COOKIE = "kiki_username"
AUTH_COOKIE_MAX_AGE = int(os.environ.get("KIKI_WEB_SESSION_SECONDS", "604800"))
AUTH_COOKIE_SECURE = os.environ.get("KIKI_WEB_COOKIE_SECURE", "").lower() in ("1", "true", "yes", "on")
BASE_DIR = Path(__file__).resolve().parent


def _safe_config_name(value: str) -> str:
    cleaned = re.sub(r"[^A-Za-z0-9_.-]+", "-", value.strip()).strip("-")
    return (cleaned or "config")[:80]


def _read_upload_text(upload: Optional[UploadFile]) -> str:
    if not upload or not upload.filename:
        return ""
    data = upload.file.read()
    if isinstance(data, str):
        return data
    return data.decode("utf-8")


def _write_managed_config(directory: str, stem: str, content: str, suffix: str) -> str:
    text = content.replace("\r\n", "\n").replace("\r", "\n")
    if not text.strip():
        raise RuntimeError("configuration content is empty")

    work_dir = Path(os.environ.get("WORK_DIR", str(BASE_DIR / "work"))).resolve()
    target_dir = (work_dir / directory).resolve()
    if target_dir != work_dir and work_dir not in target_dir.parents:
        raise RuntimeError("managed configuration path escaped WORK_DIR")

    target_dir.mkdir(parents=True, exist_ok=True)
    path = (target_dir / f"{_safe_config_name(stem)}{suffix}").resolve()
    if path.parent != target_dir:
        raise RuntimeError("managed configuration file name is invalid")

    if not text.endswith("\n"):
        text += "\n"
    path.write_text(text, encoding="utf-8")
    return str(path)


def _coalesce_config_text(pasted: str, upload: Optional[UploadFile]) -> str:
    uploaded = _read_upload_text(upload)
    return uploaded if uploaded.strip() else (pasted or "")


async def agent_token_context(kiki_user_token: Optional[str] = Cookie(default=None, alias=AUTH_TOKEN_COOKIE)):
    token = set_agent_user_token(kiki_user_token)
    try:
        yield
    finally:
        try:
            reset_agent_user_token(token)
        except ValueError:
            pass


app = FastAPI(title="KIKI OPS", dependencies=[Depends(agent_token_context)])

# static / templates 설정
app.mount("/static", StaticFiles(directory=str(BASE_DIR / "static")), name="static")
templates = Jinja2Templates(directory=[str(BASE_DIR / "templates"), str(BASE_DIR.parents[3] / "app" / "templates")])


def _set_auth_cookies(response: JSONResponse, username: str, user_token: str) -> None:
    response.set_cookie(
        AUTH_TOKEN_COOKIE,
        user_token,
        max_age=AUTH_COOKIE_MAX_AGE,
        httponly=True,
        secure=AUTH_COOKIE_SECURE,
        samesite="lax",
        path="/",
    )
    response.set_cookie(
        AUTH_USERNAME_COOKIE,
        username,
        max_age=AUTH_COOKIE_MAX_AGE,
        httponly=True,
        secure=AUTH_COOKIE_SECURE,
        samesite="lax",
        path="/",
    )


def _clear_auth_cookies(response: JSONResponse) -> None:
    response.delete_cookie(AUTH_TOKEN_COOKIE, path="/")
    response.delete_cookie(AUTH_USERNAME_COOKIE, path="/")


@app.get("/", response_class=HTMLResponse)
def index(request: Request):
    return templates.TemplateResponse(request, "index.html", {"active_page": "console"})


@app.get("/api/auth/me")
def api_auth_me(
    kiki_user_token: Optional[str] = Cookie(default=None, alias=AUTH_TOKEN_COOKIE),
    kiki_username: Optional[str] = Cookie(default=None, alias=AUTH_USERNAME_COOKIE),
):
    if os.environ.get("PLATFORM_REQUIRE_AUTH", "false").lower() not in ("1", "true", "yes", "on"):
        return JSONResponse(
            {
                "ok": True,
                "authenticated": True,
                "username": "development",
                "role": "admin",
                "development_mode": True,
            }
        )
    if not kiki_user_token:
        return JSONResponse({"ok": True, "authenticated": False})
    try:
        get_user_history(limit=1)
    except Exception as e:
        response = JSONResponse({"ok": True, "authenticated": False, "error": str(e)})
        _clear_auth_cookies(response)
        return response
    return JSONResponse({"ok": True, "authenticated": True, "username": kiki_username or "unknown"})


@app.post("/api/auth/register")
def api_auth_register(username: str = Form(...), password: str = Form(...)):
    cleaned_username = username.strip()
    if not cleaned_username or not password:
        return JSONResponse({"ok": False, "error": "사용자 이름과 비밀번호가 필요합니다."}, status_code=400)
    try:
        register_user(cleaned_username, password)
        login_result = login_user(cleaned_username, password)
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)

    user_token = str(login_result.get("access_token") or "")
    if not user_token:
        return JSONResponse({"ok": False, "error": "로그인 응답에 access_token 이 없습니다."}, status_code=502)

    response = JSONResponse({"ok": True, "username": cleaned_username})
    _set_auth_cookies(response, cleaned_username, user_token)
    return response


@app.post("/api/auth/login")
def api_auth_login(username: str = Form(...), password: str = Form(...)):
    cleaned_username = username.strip()
    if not cleaned_username or not password:
        return JSONResponse({"ok": False, "error": "사용자 이름과 비밀번호가 필요합니다."}, status_code=400)
    try:
        login_result = login_user(cleaned_username, password)
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=401)

    user_token = str(login_result.get("access_token") or "")
    if not user_token:
        return JSONResponse({"ok": False, "error": "로그인 응답에 access_token 이 없습니다."}, status_code=502)

    response = JSONResponse({"ok": True, "username": cleaned_username})
    _set_auth_cookies(response, cleaned_username, user_token)
    return response


@app.post("/api/auth/logout")
def api_auth_logout(kiki_user_token: Optional[str] = Cookie(default=None, alias=AUTH_TOKEN_COOKIE)):
    if kiki_user_token:
        try:
            logout_user()
        except Exception:
            pass
    response = JSONResponse({"ok": True})
    _clear_auth_cookies(response)
    return response


@app.get("/api/history")
def api_history(
    limit: int = 20,
    kiki_user_token: Optional[str] = Cookie(default=None, alias=AUTH_TOKEN_COOKIE),
    kiki_username: Optional[str] = Cookie(default=None, alias=AUTH_USERNAME_COOKIE),
):
    if not kiki_user_token:
        return JSONResponse({"ok": False, "error": "로그인이 필요합니다."}, status_code=401)
    try:
        history = get_user_history(limit=max(1, min(limit, 100)))
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)

    summary = ""
    summary_error = ""
    try:
        summary_payload = get_user_history_summary(limit=max(1, min(limit, 100)))
        summary = str(summary_payload.get("summary") or "").strip()
    except Exception as e:
        summary_error = str(e)

    return JSONResponse(
        {
            "ok": True,
            "username": kiki_username or "unknown",
            "history": history,
            "summary": summary,
            "summary_error": summary_error,
        }
    )


@app.post("/api/chat")
def api_chat(prompt: str = Form(...)):
    """
    일반 chat 용 API
    """
    try:
        reply = llm_chat_simple(prompt)
        return JSONResponse({"ok": True, "reply": reply})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/ansible-ai")
def api_ansible_ai(
    prompt: str = Form(...),
    target: str = Form("ansible"),
    inventory: str = Form(""),
    verify: str = Form("none"),
):
    """
    자연어 → YAML (Ansible/K8s/OSP/Heat) API
    """
    try:
        inv = inventory.strip() or None
        yaml_text = llm_ansible_ai(prompt=prompt, target=target, inventory=inv, verify=verify)
        return JSONResponse({"ok": True, "yaml": yaml_text})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/intent")
def api_intent(
    prompt: str = Form(...),
    inventory: str = Form(""),
):
    try:
        inv = inventory.strip() or None
        return JSONResponse({"ok": True, "intent": detect_intent(prompt, inventory=inv)})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/role-generate")
def api_role_generate(
    prompt: str = Form(...),
    role_name: str = Form(""),
    os_family: str = Form("auto"),
    save: str = Form(""),
    force: str = Form(""),
    confirm: str = Form(""),
):
    try:
        result = generate_role(
            prompt=prompt,
            role_name=role_name.strip() or None,
            os_family=os_family,
            save=save.lower() in ("1", "true", "yes", "on"),
            force=force.lower() in ("1", "true", "yes", "on"),
            confirm=confirm.lower() in ("1", "true", "yes", "on"),
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/status")
def api_status():
    try:
        return JSONResponse({"ok": True, "status": get_agent_status()})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/aiops/status")
def api_aiops_status():
    try:
        return JSONResponse({"ok": True, "status": get_aiops_status()})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/aiops/incidents")
def api_aiops_incidents(limit: int = 20):
    try:
        return JSONResponse({"ok": True, "incidents": list_aiops_incidents(limit=limit)})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/aiops/analyze")
def api_aiops_analyze(
    incident_id: str = Form(""),
    error_family: str = Form(""),
    namespace: str = Form(""),
    pod: str = Form(""),
    message: str = Form(""),
):
    try:
        result = analyze_aiops_incident(
            incident_id=incident_id.strip() or None,
            error_family=error_family.strip() or None,
            namespace=namespace.strip() or None,
            pod=pod.strip() or None,
            message=message.strip() or None,
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/logops/status")
def api_logops_status():
    try:
        return JSONResponse({"ok": True, "status": get_logops_status()})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


def _parse_list_text(value: str) -> list[str]:
    normalized = value.replace(",", "\n")
    return [line.strip() for line in normalized.splitlines() if line.strip()]


@app.get("/api/logops/inventories")
def api_logops_inventories():
    try:
        return JSONResponse({"ok": True, "inventories": list_logops_inventories()})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/inventories/generated")
def api_generated_inventories():
    try:
        return JSONResponse({"ok": True, "inventories": list_generated_inventories()})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/k8s/status")
def api_k8s_status():
    try:
        return JSONResponse({"ok": True, "status": get_k8s_status()})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/k8s/clusters")
def api_k8s_clusters():
    try:
        return JSONResponse({"ok": True, "clusters": list_k8s_clusters()})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/k8s/clusters")
def api_k8s_register_cluster(
    name: str = Form(...),
    kubeconfig: str = Form(""),
    kubeconfig_content: str = Form(""),
    kubeconfig_upload: Optional[UploadFile] = File(None),
    context: str = Form(""),
    namespace: str = Form(""),
    labels: str = Form(""),
    notes: str = Form(""),
):
    try:
        config_text = _coalesce_config_text(kubeconfig_content, kubeconfig_upload)
        kubeconfig_path = kubeconfig.strip() or None
        if config_text.strip():
            kubeconfig_path = _write_managed_config("kubeconfigs", name, config_text, ".yaml")
        result = register_k8s_cluster(
            name=name.strip(),
            kubeconfig=kubeconfig_path,
            context=context.strip() or None,
            namespace=namespace.strip() or None,
            labels=_parse_list_text(labels),
            notes=notes.strip() or None,
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/k8s/clusters/delete")
def api_k8s_delete_cluster(name: str = Form(...)):
    try:
        return JSONResponse({"ok": True, "result": delete_k8s_cluster(name.strip())})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/openstack/status")
def api_openstack_status():
    try:
        return JSONResponse({"ok": True, "status": get_openstack_status()})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/openstack/clouds")
def api_openstack_clouds():
    try:
        return JSONResponse({"ok": True, "clouds": list_openstack_clouds()})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/openstack/clouds")
def api_openstack_register_cloud(
    name: str = Form(...),
    clouds_file: str = Form(""),
    clouds_content: str = Form(""),
    clouds_upload: Optional[UploadFile] = File(None),
    cloud: str = Form(""),
    region: str = Form(""),
    interface: str = Form(""),
    labels: str = Form(""),
    notes: str = Form(""),
):
    try:
        config_text = _coalesce_config_text(clouds_content, clouds_upload)
        clouds_path = clouds_file.strip() or None
        if config_text.strip():
            clouds_path = _write_managed_config("openstack", f"{name}-clouds", config_text, ".yml")
        result = register_openstack_cloud(
            name=name.strip(),
            clouds_file=clouds_path,
            cloud=cloud.strip() or name.strip(),
            region=region.strip() or None,
            interface=interface.strip() or None,
            labels=_parse_list_text(labels),
            notes=notes.strip() or None,
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/openstack/clouds/delete")
def api_openstack_delete_cloud(name: str = Form(...)):
    try:
        return JSONResponse({"ok": True, "result": delete_openstack_cloud(name.strip())})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/k8s/analyze")
def api_k8s_analyze(
    cluster_name: str = Form(...),
    prompt: str = Form(""),
    include_snapshot: str = Form(""),
):
    try:
        result = analyze_k8s_cluster(
            cluster_name=cluster_name.strip(),
            prompt=prompt.strip() or None,
            include_snapshot=include_snapshot.lower() in ("1", "true", "yes", "on"),
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/inventories/generated")
def api_generate_inventory_file(
    inventory: str = Form("lab"),
    group_name: str = Form("kiki_registered"),
    server_names: str = Form(""),
):
    try:
        result = generate_inventory_file(
            inventory=inventory.strip() or "lab",
            group_name=group_name.strip() or "kiki_registered",
            server_names=_parse_list_text(server_names),
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/logops/servers")
def api_logops_servers(inventory: str = ""):
    try:
        return JSONResponse({"ok": True, "servers": list_logops_servers(inventory=inventory.strip() or None)})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/logops/servers")
def api_logops_register_server(
    name: str = Form(...),
    host: str = Form(...),
    port: int = Form(22),
    username: str = Form(""),
    group_name: str = Form("web"),
    inventory: str = Form("lab"),
    tags: str = Form(""),
    notes: str = Form(""),
):
    try:
        result = register_logops_server(
            name=name.strip(),
            host=host.strip(),
            port=port,
            username=username.strip() or None,
            group_name=group_name.strip() or "web",
            inventory=inventory.strip() or "lab",
            tags=_parse_list_text(tags),
            notes=notes.strip() or None,
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/logops/servers/delete")
def api_logops_delete_server(name: str = Form(...)):
    try:
        return JSONResponse({"ok": True, "result": delete_logops_server(name.strip())})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/logops/servers/sync")
def api_logops_sync_servers(
    inventory: str = Form("lab"),
    group_name: str = Form("kiki_registered"),
    server_names: str = Form(""),
):
    try:
        result = sync_logops_servers(
            inventory=inventory.strip() or "lab",
            group_name=group_name.strip() or "kiki_registered",
            server_names=_parse_list_text(server_names),
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/logops/servers/analyze")
def api_logops_analyze_servers(
    title: str = Form("등록 서버 상태 분석"),
    inventory: str = Form("lab"),
    group_name: str = Form("kiki_registered"),
    server_names: str = Form(""),
    prompt: str = Form(""),
    constraints: str = Form(""),
    sync_inventory: str = Form(""),
):
    try:
        result = analyze_logops_servers(
            title=title.strip() or "등록 서버 상태 분석",
            inventory=inventory.strip() or "lab",
            group_name=group_name.strip() or "kiki_registered",
            server_names=_parse_list_text(server_names),
            prompt=prompt.strip() or None,
            constraints=_parse_list_text(constraints),
            sync_inventory=sync_inventory.lower() in ("1", "true", "yes", "on"),
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.get("/api/logops/jobs")
def api_logops_jobs():
    try:
        return JSONResponse({"ok": True, "jobs": list_logops_jobs()})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/logops/jobs")
def api_logops_create_job(
    title: str = Form(...),
    inventory: str = Form("lab"),
    group_name: str = Form("web"),
    prompt: str = Form(...),
    constraints: str = Form(""),
):
    try:
        parsed_constraints = [line.strip() for line in constraints.splitlines() if line.strip()]
        result = create_logops_job(
            title=title.strip(),
            inventory=inventory.strip() or "lab",
            group_name=group_name.strip() or "web",
            prompt=prompt.strip(),
            constraints=parsed_constraints,
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/logops/job-action")
def api_logops_job_action(
    job_id: str = Form(...),
    action: str = Form(...),
    confirm: str = Form(""),
):
    try:
        cleaned_job_id = job_id.strip()
        if not cleaned_job_id:
            return JSONResponse({"ok": False, "error": "작업 ID가 필요합니다."}, status_code=400)

        actions = {
            "detail": get_logops_job,
            "collect": collect_logops_server_logs,
            "analysis": analyze_logops_logs,
            "vector_index": build_logops_vector_index,
            "rag_context": get_logops_rag_context,
            "remediate": remediate_logops_logs,
            "validate": validate_logops_job,
            "dryrun": dryrun_logops_job,
        }

        if action == "run":
            confirmed = confirm.lower() in ("1", "true", "yes", "on")
            if not confirmed:
                return JSONResponse({"ok": False, "error": "실제 실행은 확인 체크가 필요합니다."}, status_code=400)
            result = run_logops_job(cleaned_job_id, confirm=True)
        elif action in actions:
            result = actions[action](cleaned_job_id)
        else:
            return JSONResponse({"ok": False, "error": "지원하지 않는 작업입니다."}, status_code=400)

        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


@app.post("/api/run-ansible")
def api_run_ansible(
    yaml_text: str = Form(...),
    inventory: str = Form(""),
    mode: str = Form("syntax"),
    confirm: str = Form(""),
):
    try:
        inv = inventory.strip() or None
        result = run_ansible_yaml(
            yaml_text=yaml_text,
            inventory=inv,
            mode=mode,
            confirm=confirm.lower() in ("1", "true", "yes", "on"),
        )
        return JSONResponse({"ok": True, "result": result})
    except Exception as e:
        return JSONResponse({"ok": False, "error": str(e)}, status_code=500)


if __name__ == "__main__":
    import uvicorn

    uvicorn.run("app:app", host="0.0.0.0", port=int(os.environ.get("PORT", "8090")), reload=True)
