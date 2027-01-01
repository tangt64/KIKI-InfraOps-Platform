const form = document.getElementById("job-form");
const resultBox = document.getElementById("result-box");
const actionResultBox = document.getElementById("action-result-box");
let activeExecutionStep = null;
let executionDiagramStatus = "";
let executionViewRevision = 0;
let executionStreamActive = false;
const logAnalysisBox = document.getElementById("log-analysis-box");
const logRagBox = document.getElementById("log-rag-box");
const artifactTreeBox = document.getElementById("artifact-tree-box");
const artifactDiagramBox = document.getElementById("artifact-diagram-box");
const logCollectAnalyzeForm = document.getElementById("log-collect-analyze-form");
const llmSettingsForm = document.getElementById("llm-settings-form");
const settingsResultBox = document.getElementById("settings-result-box");
const promptSettingsForm = document.getElementById("prompt-settings-form");
const promptSettingsResultBox = document.getElementById("prompt-settings-result-box");
const inventorySettingsForm = document.getElementById("inventory-settings-form");
const inventorySettingsResultBox = document.getElementById("inventory-settings-result-box");
const roleSettingsForm = document.getElementById("role-settings-form");
const roleSettingsResultBox = document.getElementById("role-settings-result-box");
const inventoryHostForm = document.getElementById("inventory-host-form");
const inventoryHostResultBox = document.getElementById("inventory-host-result-box");
const collectionSettingsForm = document.getElementById("collection-settings-form");
const collectionSettingsResultBox = document.getElementById("collection-settings-result-box");
const rawPromptForm = document.getElementById("raw-prompt-form");
const rawPromptResultBox = document.getElementById("raw-prompt-result-box");
const platformLoginForm = document.getElementById("platform-login-form");
const platformRegisterForm = document.getElementById("platform-register-form");
const platformLoginResult = document.getElementById("platform-login-result");
const authStatusElements = document.querySelectorAll("[data-auth-status]");
const authLoginLinks = document.querySelectorAll("[data-auth-login-link]");
const authLogoutButtons = document.querySelectorAll("[data-auth-logout]");
const ragPage = document.getElementById("rag-page");
const ragJobSelect = document.getElementById("rag-job-select");
const ragJobFilter = document.getElementById("rag-job-filter");
const observabilityResultBox = document.getElementById("observability-result-box");
const autonomyForm = document.getElementById("autonomy-form");
const autonomyResultBox = document.getElementById("autonomy-result-box");

const nativeFetch = window.fetch.bind(window);
window.fetch = (input, options = {}) => {
  const method = String(options.method || "GET").toUpperCase();
  const url = typeof input === "string" ? new URL(input, window.location.href) : new URL(input.url);
  if (url.origin === window.location.origin && !["GET", "HEAD", "OPTIONS"].includes(method)) {
    const csrfCookie = document.cookie
      .split("; ")
      .find((item) => item.startsWith("kiki_csrf_token="));
    if (csrfCookie) {
      const headers = new Headers(options.headers || {});
      headers.set("X-CSRF-Token", decodeURIComponent(csrfCookie.split("=").slice(1).join("=")));
      options = { ...options, headers };
    }
  }
  return nativeFetch(input, options);
};

function setText(target, text) {
  if (!target) return;
  target.textContent = text;
  target.scrollTop = target.scrollHeight;
}

function appendText(target, text) {
  if (!target) return;
  target.textContent += text;
  target.scrollTop = target.scrollHeight;
}

async function readApiResponse(response) {
  const data = await response.json().catch(() => ({}));
  if (!response.ok) {
    throw new Error(data.detail || response.statusText || `HTTP ${response.status}`);
  }
  return data;
}

async function readConsoleResponse(response) {
  const data = await response.json().catch(() => ({}));
  if (!response.ok || data.ok === false) {
    throw new Error(data.error || data.detail || response.statusText || `HTTP ${response.status}`);
  }
  return data;
}

async function consoleFetch(path, options = {}) {
  const headers = new Headers(options.headers);
  const csrfCookie = document.cookie.split(";").map(item => item.trim()).find(item => item.startsWith("kiki_csrf_token="));
  if (csrfCookie) headers.set("X-CSRF-Token", decodeURIComponent(csrfCookie.slice("kiki_csrf_token=".length)));
  return readConsoleResponse(await fetch(`/console${path}`, { credentials: "same-origin", ...options, headers }));
}

function renderAuthState(data) {
  const authenticated = Boolean(data && data.authenticated);
  const username = authenticated ? data.username || "unknown" : "";
  authStatusElements.forEach((item) => {
    item.textContent = data?.development_mode ? "개발 모드 · admin" : (authenticated ? `로그인: ${username}` : "로그인 필요");
    item.classList.toggle("is-anonymous", !authenticated);
  });
  authLoginLinks.forEach((item) => {
    item.hidden = authenticated;
  });
  authLogoutButtons.forEach((item) => {
    item.hidden = !authenticated || Boolean(data?.development_mode);
  });
  return authenticated;
}

async function refreshPlatformAuth() {
  try {
    const data = await consoleFetch("/api/auth/me");
    renderAuthState(data);
    if (platformLoginResult) {
      platformLoginResult.textContent = data.authenticated
        ? `이미 로그인되어 있습니다.\n사용자: ${data.username || "unknown"}\n\n메인 페이지로 이동할 수 있습니다.`
        : "로그인이 필요합니다.";
    }
    return data;
  } catch (error) {
    renderAuthState({ authenticated: false });
    if (platformLoginResult) platformLoginResult.textContent = `로그인 상태 확인 실패\n${String(error)}`;
    return { authenticated: false };
  }
}

async function streamNdjson(response, onItem) {
  if (!response.ok) await readApiResponse(response);
  if (!response.body) throw new Error("이 브라우저는 스트리밍 응답을 지원하지 않습니다.");

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";

  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const lines = buffer.split("\n");
    buffer = lines.pop() || "";
    for (const line of lines) {
      if (line.trim()) onItem(JSON.parse(line));
    }
  }

  if (buffer.trim()) onItem(JSON.parse(buffer));
}

function generatedText(item) {
  const files = Array.isArray(item.files) ? item.files : [];
  if (files.length > 0) {
    return files
      .map((file) => [`# path: ${file.path || "generated-file"}`, String(file.content || "").trimEnd()].join("\n"))
      .join("\n\n");
  }
  if (item.playbook_yaml) return String(item.playbook_yaml).trimEnd();
  if (item.job && item.job.generated_yaml) return String(item.job.generated_yaml).trimEnd();
  return "";
}

function formatJobGenerationEvent(item) {
  if (item.event === "start") return "생성을 시작합니다.\n";
  if (item.event === "job_created") return `Job 생성: ${item.job_id}\n대상: ${item.inventory}/${item.group_name}\n`;
  if (item.event === "plan") {
    const safety = Array.isArray(item.safety) ? item.safety.map((line) => `- ${line}`).join("\n") : "";
    const constraints = Array.isArray(item.constraints) && item.constraints.length > 0 ? item.constraints.map((line) => `- ${line}`).join("\n") : "- 없음";
    return `\n생성 계획\n대상: ${item.target}\n방식: ${item.output_mode}\n안전 조건:\n${safety}\n제약사항:\n${constraints}\n\n`;
  }
  if (item.event === "prompt") return "LLM 생성 프롬프트를 준비했습니다.\n";
  if (item.event === "llm_request") return "LLM 응답 수신 중";
  if (item.event === "llm_delta") return ".";
  if (item.event === "llm_retry") return `\n응답 보정 재시도: ${item.message || ""}\n`;
  if (item.event === "llm_response") return `\n\nLLM 응답 파싱 완료\n요약: ${item.summary || "없음"}\n`;
  if (item.event === "saved") {
    const text = generatedText(item);
    return `\n저장 완료\n요약: ${item.summary || "없음"}\n\n${text}\n`;
  }
  if (item.event === "done") return "\n생성이 완료되었습니다.\n";
  if (item.event === "error") return `\nERROR: ${item.message || "생성 실패"}\n${generatedText(item)}\n`;
  return `\n${item.event || "event"}: ${item.message || ""}\n`;
}

function renderTreeItems(items) {
  const ul = document.createElement("ul");
  ul.className = "tree-list";
  (items || []).forEach((item) => {
    const li = document.createElement("li");
    const label = document.createElement("span");
    label.className = item.type === "dir" ? "tree-dir" : "tree-file";
    label.textContent = item.name;
    li.appendChild(label);
    if (item.children && item.children.length > 0) li.appendChild(renderTreeItems(item.children));
    ul.appendChild(li);
  });
  return ul;
}

function nodeLabel(nodesById, id) {
  return nodesById.get(id) || { label: id, type: "node" };
}

function nodePill(node) {
  const span = document.createElement("span");
  span.className = `node-pill node-${node.type || "node"}`;
  span.textContent = node.label || node.id;
  return span;
}

function renderArtifactDiagram(data) {
  if (!artifactTreeBox || !artifactDiagramBox) return;

  artifactTreeBox.replaceChildren();
  artifactDiagramBox.replaceChildren();
  const sequence = document.getElementById("artifact-sequence");
  if (sequence) { sequence.replaceChildren(); (data?.sequence || []).forEach((step,index)=>{const row=document.createElement("div");row.className="sequence-step";row.dataset.stepLabel=step.label; row.dataset.taskPath=step.task_path||""; if(step.owner){row.dataset.pluginOwner=step.owner; row.dataset.pluginKind=step.kind.split(" ").pop(); const resolution=document.createElement("span"); resolution.className="plugin runtime-plugin"; resolution.textContent="실행 시 결정"; row.append(resolution); }const number=document.createElement("b");number.textContent=index+1;const label=document.createElement("span");label.textContent=`${step.kind} · ${step.label}${step.condition ? " · when: "+step.condition : ""}`;row.append(number,label);if(step.plugin){const plugin=document.createElement("span");plugin.className="plugin";plugin.textContent=step.source ? step.plugin+ " · "+step.source : step.plugin;row.append(plugin)}sequence.append(row);}); if(actionResultBox) actionResultBox.textContent.split("\n").forEach(mapExecutionLine); }

  markInterruptedExecutionSteps();

  if (!data || !Array.isArray(data.files) || data.files.length === 0) {
    artifactTreeBox.className = "tree-box empty";
    artifactTreeBox.textContent = "생성된 Ansible 파일이 없습니다.";
    artifactDiagramBox.className = "diagram-box empty";
    artifactDiagramBox.textContent = "표시할 실행 흐름이 없습니다.";
    return;
  }

  artifactTreeBox.className = "tree-box";
  artifactTreeBox.appendChild(renderTreeItems(data.tree || []));

  const nodesById = new Map((data.nodes || []).map((node) => [node.id, node]));
  const edges = data.edges || [];
  artifactDiagramBox.className = "diagram-box";

  if (edges.length === 0) {
    (data.nodes || []).forEach((node) => artifactDiagramBox.appendChild(nodePill(node)));
    return;
  }

  edges.forEach((edge) => {
    const row = document.createElement("div");
    row.className = "flow-row";
    row.appendChild(nodePill(nodeLabel(nodesById, edge.source)));

    const label = document.createElement("span");
    label.className = "edge-label";
    label.textContent = edge.label ? `→ ${edge.label} →` : "→";
    row.appendChild(label);

    row.appendChild(nodePill(nodeLabel(nodesById, edge.target)));
    artifactDiagramBox.appendChild(row);
  });
}

async function loadArtifactDiagram(jobId) {
  if (!jobId || (!artifactTreeBox && !artifactDiagramBox)) return;
  try {
    const response = await fetch(`/api/jobs/${jobId}/artifacts/diagram`);
    renderArtifactDiagram(await readApiResponse(response));
  } catch (error) {
    if (artifactDiagramBox) artifactDiagramBox.textContent = `ERROR: ${String(error)}`;
  }
}

function renderLogAnalysis(data) {
  if (!logAnalysisBox) return;
  const files = Array.isArray(data.files) ? data.files : [];
  logAnalysisBox.replaceChildren();

  const summary = document.createElement("div");
  summary.className = "metric-grid";
  [
    ["Status", data.status || "unknown"],
    ["Files", data.log_count ?? 0],
    ["Lines", data.total_lines ?? 0],
    ["Errors", data.error_count ?? 0],
    ["Warnings", data.warning_count ?? 0],
  ].forEach(([label, value]) => {
    const metric = document.createElement("div");
    metric.className = "metric";
    metric.innerHTML = `<span>${label}</span><strong>${String(value)}</strong>`;
    summary.appendChild(metric);
  });
  logAnalysisBox.appendChild(summary);

  if (files.length === 0) {
    const empty = document.createElement("p");
    empty.className = "muted";
    empty.textContent = "수집된 로그가 아직 없습니다.";
    logAnalysisBox.appendChild(empty);
    return;
  }

  files.forEach((file) => {
    const section = document.createElement("section");
    section.className = "log-file";
    const title = document.createElement("h3");
    title.textContent = `${file.filename} (${file.line_count} lines)`;
    const counts = document.createElement("p");
    counts.textContent = `errors ${file.error_count} / warnings ${file.warning_count} / signals ${file.success_count}`;
    const pre = document.createElement("pre");
    pre.textContent = (file.significant_lines || []).join("\n") || (file.recent_lines || []).join("\n") || "No log content.";
    section.append(title, counts, pre);
    logAnalysisBox.appendChild(section);
  });
}

async function loadLogAnalysis(jobId) {
  if (!jobId || !logAnalysisBox) return;
  setText(logAnalysisBox, "로그 분석 정보를 불러오는 중입니다.");
  try {
    const response = await fetch(`/api/jobs/${jobId}/logs/analysis`);
    renderLogAnalysis(await readApiResponse(response));
  } catch (error) {
    setText(logAnalysisBox, `ERROR: ${String(error)}`);
  }
}

async function loadRagContext(jobId) {
  if (!jobId || !logRagBox) return;
  setText(logRagBox, "RAG 컨텍스트를 조회하는 중입니다.");
  try {
    const response = await fetch(`/api/jobs/${jobId}/logs/rag-context`);
    const data = await readApiResponse(response);
    setText(logRagBox, [`Query:`, data.query || "", "", `Context:`, data.context || "조회된 컨텍스트가 없습니다."].join("\n"));
  } catch (error) {
    setText(logRagBox, `ERROR: ${String(error)}`);
  }
}

function formatAutonomyResult(data) {
  const evidence = data.evidence || {};
  const agents = data.agents || {};
  const plan = data.plan || {};
  const gate = data.gate || {};
  const execution = data.execution || {};
  return [
    `Incident: ${data.incident_id || "-"}`,
    `상태: ${data.status || "unknown"}`,
    `증거: ${evidence.event_count || 0}건 / 증거 충족도: ${evidence.quality?.label || "미평가"}`,
    `신호: ${JSON.stringify(evidence.signals || {})}`,
    "",
    "[진단 에이전트]",
    agents.diagnosis?.content || "결과 없음",
    "",
    "[비판 에이전트]",
    agents.critic?.content || "결과 없음",
    "",
    `[조치안] ${plan.runbook || "없음"} / risk=${plan.risk || "-"}`,
    plan.reason || "",
    "",
    `[실행 Gate] ${gate.allowed ? "허용" : "차단"}`,
    gate.reason || "",
    "",
    `[실행 결과] ${execution.attempted ? (execution.ok ? "성공" : "실패") : "미실행"}`,
    execution.summary || "",
  ].join("\n");
}

if (autonomyForm) {
  autonomyForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const button = autonomyForm.querySelector("button[type='submit']");
    const values = new FormData(autonomyForm);
    const payload = {
      job_id: ragJobSelect?.value || "",
      source: String(values.get("source") || "job"),
      namespace: String(values.get("namespace") || ""),
      pod: String(values.get("pod") || ""),
      autonomous: values.get("autonomous") === "on",
    };
    if (!payload.job_id) {
      setText(autonomyResultBox, "분석할 Job을 먼저 선택하세요.");
      return;
    }
    button.disabled = true;
    window.clearIncidentView?.();
    setText(autonomyResultBox, "증거 수집과 에이전트 분석을 실행 중입니다...");
    try {
      const response = await fetch("/api/autonomy/incidents/analyze", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      const data = await readApiResponse(response);
      if (payload.job_id !== ragJobSelect?.value || payload.source !== autonomyForm.elements.source.value) return;
      if (window.renderIncidentReport) window.renderIncidentReport(data);
      else setText(autonomyResultBox, formatAutonomyResult(data));
    } catch (error) {
      setText(autonomyResultBox, `ERROR: ${String(error)}`);
    } finally {
      button.disabled = false;
    }
  });
}

async function readJobGenerationStream(response) {
  setText(resultBox, "");
  let finalJobId = "";
  await streamNdjson(response, (item) => {
    appendText(resultBox, formatJobGenerationEvent(item));
    if (item.event === "saved" && item.job) finalJobId = item.job.job_id;
  });
  if (finalJobId) loadArtifactDiagram(finalJobId);
}

function formatActionEvent(item) {
  if (item.event === "execution_start") {
    return `Runner: ${item.runner || "—"} / Target: ${item.target || "—"}\nStarting Ansible ${item.action || "execution"}\nInventory: ${item.inventory_path || ""}\nPlaybook: ${item.playbook_path || ""}\n\n`;
  }
  if (item.event === "command_start") {
    const command = Array.isArray(item.command) ? item.command.join(" ") : String(item.command || "");
    return `${"$"} ${command}\nLog file: ${item.log_file || "run.log"}\n\n`;
  }
  if (item.event === "llm_delta") return item.delta || "";
  if (item.event === "ansible_stdout") return `${item.line || ""}\n`;
  if (item.event === "command_complete") {
    const code = item.return_code === null || item.return_code === undefined ? "n/a" : item.return_code;
    return `\n${item.summary || "Ansible execution complete"} (exit ${code}, ${item.duration_ms ?? "—"} ms)\n`;
  }
  if (item.event === "job_updated") return item.message ? `\n${item.message}\n` : "";
  if (item.event === "analysis") {
    return `\n정적 분석: ${item.status || "unknown"} / errors ${item.error_count ?? 0} / warnings ${item.warning_count ?? 0}\n`;
  }
  if (item.event === "llm_response") return item.content ? `\n\n${item.content}\n` : "\nLLM 응답 완료\n";
  if (item.event === "saved") return `\n수정 제안 저장 완료\n${generatedText(item)}\n`;
  if (item.event === "done") return "\n완료\n";
  if (item.event === "error") return `\nERROR: ${item.message || "작업 실패"}\n`;
  return `${item.message || item.event || ""}\n`;
}

async function streamLogRemediation(jobId, button) {
  setText(actionResultBox, "로그 기반 수정 제안을 생성합니다.\n");
  button.disabled = true;
  try {
    const response = await fetch(`/api/jobs/${jobId}/logs/remediate/stream`, { method: "POST" });
    let updatedJob = null;
    await streamNdjson(response, (item) => {
      appendText(actionResultBox, formatActionEvent(item));
      if (item.event === "saved") updatedJob = item.job || null;
    });
    if (updatedJob && document.getElementById("yaml-box")) {
      document.getElementById("yaml-box").textContent = updatedJob.generated_yaml || "";
    }
    loadArtifactDiagram(jobId);
    loadLogAnalysis(jobId);
  } catch (error) {
    appendText(actionResultBox, `\nERROR: ${String(error)}\n`);
  } finally {
    button.disabled = false;
  }
}

async function collectServerLogs(jobId, button) {
  setText(actionResultBox, "기본 서버 로그를 수집합니다.\n");
  button.disabled = true;
  try {
    const response = await fetch(`/api/jobs/${jobId}/server-logs/collect`, { method: "POST" });
    const data = await readApiResponse(response);
    setText(actionResultBox, `${data.summary}\n\n${data.log || ""}`);
    loadLogAnalysis(jobId);
  } catch (error) {
    setText(actionResultBox, `ERROR: ${String(error)}`);
  } finally {
    button.disabled = false;
  }
}

async function collectNodeStatus(jobId, button) {
  setText(actionResultBox, "VM 상태 스냅샷을 수집합니다.\n");
  button.disabled = true;
  try {
    const response = await fetch(`/api/jobs/${jobId}/node-status/collect`, { method: "POST" });
    const data = await readApiResponse(response);
    setText(actionResultBox, `${data.summary}\n\n${data.log || ""}`);
  } catch (error) {
    setText(actionResultBox, `ERROR: ${String(error)}`);
  } finally {
    button.disabled = false;
  }
}

async function buildLogVectorIndex(jobId, button) {
  setText(actionResultBox, "RAG 인덱스를 생성합니다.\n");
  button.disabled = true;
  try {
    const response = await fetch(`/api/jobs/${jobId}/logs/vector-index`, { method: "POST" });
    const data = await readApiResponse(response);
    setText(actionResultBox, `${data.summary}\n\n${data.log || ""}`);
    loadRagContext(jobId);
  } catch (error) {
    setText(actionResultBox, `ERROR: ${String(error)}`);
  } finally {
    button.disabled = false;
  }
}

async function streamCollectAnalyze(jobId, payload, button) {
  setText(actionResultBox, "로그 수집과 LLM 분석을 시작합니다.\n\n");
  button.disabled = true;
  try {
    const response = await fetch(`/api/jobs/${jobId}/logs/collect-analyze/stream`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    await streamNdjson(response, (item) => appendText(actionResultBox, formatActionEvent(item)));
    loadLogAnalysis(jobId);
  } catch (error) {
    appendText(actionResultBox, `\nERROR: ${String(error)}\n`);
  } finally {
    button.disabled = false;
  }
}

function applyJobResponse(data) {
  if (!data) return;
  if (data.status && document.getElementById("job-status-box")) document.getElementById("job-status-box").textContent = data.status;
  if (data.summary && document.getElementById("job-summary-box")) document.getElementById("job-summary-box").textContent = data.summary;
  if (data.validation_summary && document.getElementById("validation-box")) document.getElementById("validation-box").textContent = data.validation_summary;
  if (data.dryrun_summary && document.getElementById("dryrun-box")) document.getElementById("dryrun-box").textContent = data.dryrun_summary;
  if (data.run_summary && document.getElementById("run-box")) document.getElementById("run-box").textContent = data.run_summary;
}

async function streamAnsibleExecution(action, jobId, button) {
  if (executionStreamActive) return;
  executionStreamActive = true;
  executionViewRevision++;
  resetExecutionProgress();
  setText(actionResultBox, "");
  button.disabled = true;
  try {
    const response = await fetch(`/api/jobs/${jobId}/${action}/stream`, { method: "POST" });
    await streamNdjson(response, (item) => {
      appendText(actionResultBox, formatActionEvent(item));
      if (item.event === "ansible_stdout") mapExecutionLine(item.line);
      if (item.event === "job_updated" && item.job) {
        applyJobResponse(item.job);
        executionDiagramStatus = item.job.status;
        markInterruptedExecutionSteps();
      }
    });
    loadLogAnalysis(jobId);
  } catch (error) {
    appendText(actionResultBox, `\nERROR: ${String(error)}\n`);
  } finally {
    executionStreamActive = false;
    button.disabled = false;
  }
}

document.addEventListener("click", async (event) => {
  const button = event.target.closest("[data-server-log-collect], [data-node-status-collect], [data-log-vector-index], [data-log-analysis], [data-log-rag-context], [data-log-remediate]");
  if (!button) return;
  event.preventDefault();

  const jobId = button.dataset.jobId;
  if (!jobId) return;
  if (button.matches("[data-log-remediate]")) return streamLogRemediation(jobId, button);
  if (button.matches("[data-server-log-collect]")) return collectServerLogs(jobId, button);
  if (button.matches("[data-node-status-collect]")) return collectNodeStatus(jobId, button);
  if (button.matches("[data-log-vector-index]")) return buildLogVectorIndex(jobId, button);
  if (button.matches("[data-log-rag-context]")) return loadRagContext(jobId);
  return loadLogAnalysis(jobId);
});

if (form) {
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    const formData = new FormData(form);
    const constraintsRaw = String(formData.get("constraints") || "");
    const payload = {
      title: String(formData.get("title") || "").trim(),
      inventory: String(formData.get("inventory") || "").trim(),
      group_name: String(formData.get("group_name") || "").trim(),
      output_mode: String(formData.get("output_mode") || "auto"),
      prompt: String(formData.get("prompt") || "").trim(),
      constraints: constraintsRaw.split("\n").map((line) => line.trim()).filter(Boolean),
    };
    try {
      const response = await fetch("/api/jobs/stream", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      await readJobGenerationStream(response);
    } catch (error) {
      setText(resultBox, `ERROR: ${String(error)}`);
    }
  });
}

if (logCollectAnalyzeForm) {
  logCollectAnalyzeForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const formData = new FormData(logCollectAnalyzeForm);
    const remotePaths = String(formData.get("remote_paths") || "")
      .split("\n")
      .map((line) => line.trim())
      .filter(Boolean);
    const payload = {
      remote_paths: remotePaths,
      tail_lines: Number(formData.get("tail_lines") || 300),
      analysis_goal: String(formData.get("analysis_goal") || "장애 원인 분석").trim(),
    };
    await streamCollectAnalyze(logCollectAnalyzeForm.dataset.jobId, payload, logCollectAnalyzeForm.querySelector("button[type='submit']"));
  });
}

async function loadLlmSettings() {
  if (!llmSettingsForm || !settingsResultBox) return;
  try {
    const response = await fetch("/api/settings/llm");
    const data = await readApiResponse(response);
    llmSettingsForm.elements.base_url.value = data.base_url || "";
    llmSettingsForm.elements.model.value = data.model || "";
    llmSettingsForm.elements.api_key.value = "";
    llmSettingsForm.elements.api_key.placeholder = data.api_key_configured ? "configured — leave blank to keep" : "API key";
    setText(settingsResultBox, JSON.stringify({ ...data, api_key: data.api_key_configured ? "configured" : "" }, null, 2));
  } catch (error) {
    setText(settingsResultBox, String(error));
  }
}

async function loadPromptSettings() {
  if (!promptSettingsForm || !promptSettingsResultBox) return;
  try {
    const response = await fetch("/api/settings/prompts");
    const data = await readApiResponse(response);
    promptSettingsForm.elements.generation_system_prompt.value = data.generation_system_prompt || "";
    promptSettingsForm.elements.remediation_system_prompt.value = data.remediation_system_prompt || "";
    setText(promptSettingsResultBox, "System prompts loaded.");
  } catch (error) {
    setText(promptSettingsResultBox, String(error));
  }
}

async function loadInventoryList() {
  if (!inventorySettingsForm || !inventorySettingsResultBox) return;
  const select = inventorySettingsForm.elements.inventory;
  try {
    const response = await fetch("/api/settings/inventories");
    const data = await readApiResponse(response);
    select.replaceChildren();
    (data.inventories || []).forEach((name) => {
      const option = document.createElement("option");
      option.value = name;
      option.textContent = name;
      if (name === data.default_inventory) option.selected = true;
      select.appendChild(option);
    });
    if (select.value) await loadInventoryContent(select.value);
  } catch (error) {
    setText(inventorySettingsResultBox, String(error));
  }
}

async function loadInventoryContent(name) {
  setText(inventorySettingsResultBox, `Loading ${name} inventory...`);
  try {
    const response = await fetch(`/api/settings/inventories/${encodeURIComponent(name)}`);
    const data = await readApiResponse(response);
    inventorySettingsForm.elements.content.value = data.content || "";
    setText(inventorySettingsResultBox, `Loaded ${data.name} from ${data.path}`);
  } catch (error) {
    inventorySettingsForm.elements.content.value = "";
    setText(inventorySettingsResultBox, String(error));
  }
}


if (llmSettingsForm) {
  loadLlmSettings();
  llmSettingsForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const formData = new FormData(llmSettingsForm);
    try {
      const response = await fetch("/api/settings/llm", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          base_url: String(formData.get("base_url") || "").trim(),
          model: String(formData.get("model") || "").trim(),
          api_key: String(formData.get("api_key") || ""),
        }),
      });
      const data = await readApiResponse(response);
      llmSettingsForm.elements.api_key.value = "";
      setText(settingsResultBox, JSON.stringify({ ...data, api_key: data.api_key_configured ? "configured" : "" }, null, 2));
    } catch (error) {
      setText(settingsResultBox, String(error));
    }
  });
}

if (promptSettingsForm) {
  loadPromptSettings();
  promptSettingsForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const formData = new FormData(promptSettingsForm);
    try {
      const response = await fetch("/api/settings/prompts", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          generation_system_prompt: String(formData.get("generation_system_prompt") || ""),
          remediation_system_prompt: String(formData.get("remediation_system_prompt") || ""),
        }),
      });
      await readApiResponse(response);
      setText(promptSettingsResultBox, "System prompts saved.");
    } catch (error) {
      setText(promptSettingsResultBox, String(error));
    }
  });
}

if (inventorySettingsForm) {
  loadInventoryList();
  inventorySettingsForm.elements.inventory.addEventListener("change", () => loadInventoryContent(inventorySettingsForm.elements.inventory.value));
  inventorySettingsForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const name = inventorySettingsForm.elements.inventory.value;
    try {
      const response = await fetch(`/api/settings/inventories/${encodeURIComponent(name)}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ content: String(inventorySettingsForm.elements.content.value || "") }),
      });
      const data = await readApiResponse(response);
      setText(inventorySettingsResultBox, `Saved ${data.name} to ${data.path}`);
    } catch (error) {
      setText(inventorySettingsResultBox, String(error));
    }
  });
}

async function loadPlatformRoles() {
  if (!roleSettingsResultBox) return;
  try {
    const data = await readApiResponse(await fetch("/api/settings/roles"));
    setText(roleSettingsResultBox, JSON.stringify(data.items || [], null, 2));
  } catch (error) {
    setText(roleSettingsResultBox, `ERROR: ${String(error)}`);
  }
}

if (roleSettingsForm) {
  roleSettingsForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const formData = new FormData(roleSettingsForm);
    try {
      const data = await readApiResponse(await fetch("/api/settings/roles", {
        method: "PUT",
        headers: {"Content-Type": "application/json"},
        body: JSON.stringify({
          username: String(formData.get("username") || "").trim(),
          role: String(formData.get("role") || "viewer"),
        }),
      }));
      setText(roleSettingsResultBox, JSON.stringify(data, null, 2));
      await loadPlatformRoles();
    } catch (error) {
      setText(roleSettingsResultBox, `ERROR: ${String(error)}`);
    }
  });
  document.querySelector("[data-role-refresh]")?.addEventListener("click", loadPlatformRoles);
  loadPlatformRoles();
}

if (inventoryHostForm) {
  inventoryHostForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const formData = new FormData(inventoryHostForm);
    const inventory = String(formData.get("inventory") || "").trim();
    try {
      const data = await readApiResponse(await fetch(
        `/api/settings/inventories/${encodeURIComponent(inventory)}/hosts`,
        {
          method: "PUT",
          headers: {"Content-Type": "application/json"},
          body: JSON.stringify({
            hostname: String(formData.get("hostname") || "").trim(),
            group: String(formData.get("group") || "all").trim(),
            ansible_host: String(formData.get("ansible_host") || "").trim(),
            ansible_port: Number(formData.get("ansible_port") || 22),
            ansible_user: String(formData.get("ansible_user") || "").trim(),
            monitoring_enabled: formData.get("monitoring_enabled") === "on",
            node_exporter_target: String(formData.get("node_exporter_target") || "").trim(),
            node_exporter_port: Number(formData.get("node_exporter_port") || 9100),
          }),
        },
      ));
      setText(inventoryHostResultBox, JSON.stringify(data, null, 2));
    } catch (error) {
      setText(inventoryHostResultBox, `ERROR: ${String(error)}`);
    }
  });
}

async function loadCollectionSettings() {
  if (!collectionSettingsForm) return;
  try {
    const data = await readApiResponse(await fetch("/api/settings/collection"));
    collectionSettingsForm.elements.enabled.checked = Boolean(data.enabled);
    collectionSettingsForm.elements.targets.value = data.targets || "";
    collectionSettingsForm.elements.interval_seconds.value = data.interval_seconds || 300;
    collectionSettingsForm.elements.queue_poll_seconds.value = data.queue_poll_seconds || 5;
    collectionSettingsForm.elements.retention_days.value = data.retention_days || 30;
    setText(collectionSettingsResultBox, JSON.stringify(data, null, 2));
  } catch (error) {
    setText(collectionSettingsResultBox, `ERROR: ${String(error)}`);
  }
}

if (collectionSettingsForm) {
  collectionSettingsForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const formData = new FormData(collectionSettingsForm);
    try {
      const data = await readApiResponse(await fetch("/api/settings/collection", {
        method: "PUT",
        headers: {"Content-Type": "application/json"},
        body: JSON.stringify({
          enabled: formData.get("enabled") === "on",
          targets: String(formData.get("targets") || "").trim(),
          interval_seconds: Number(formData.get("interval_seconds") || 300),
          queue_poll_seconds: Number(formData.get("queue_poll_seconds") || 5),
          retention_days: Number(formData.get("retention_days") || 30),
        }),
      }));
      setText(collectionSettingsResultBox, JSON.stringify(data, null, 2));
    } catch (error) {
      setText(collectionSettingsResultBox, `ERROR: ${String(error)}`);
    }
  });
  loadCollectionSettings();
}

if (rawPromptForm) {
  const send = document.getElementById("prompt-send");
  const stop = document.getElementById("prompt-stop");
  const check = document.getElementById("prompt-check");
  const connection = document.getElementById("prompt-connection-status");
  const progress = document.getElementById("prompt-progress");
  let activeRequest = null;
  let connected = false;
  async function checkConnection() {
    check.disabled = true;
    send.disabled = true;
    setText(connection, "모델 연결 확인 중…");
    try {
      const response = await fetch("/api/prompt/status");
      if (response.status === 401) throw new Error("로그인이 만료됐습니다. 다시 로그인하세요.");
      const data = await readApiResponse(response);
      connected = Boolean(data.connected);
      setText(connection, data.message + " · " + data.model);
    } catch (error) {
      connected = false;
      setText(connection, String(error.message || error));
    } finally {
      check.disabled = false;
      send.disabled = !connected || Boolean(activeRequest);
    }
  }
  check.addEventListener("click", checkConnection);
  stop.addEventListener("click", () => activeRequest?.abort());
  rawPromptForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (activeRequest || !connected) return;
    const formData = new FormData(rawPromptForm);
    const prompt = String(formData.get("prompt") || "").trim();
    if (!prompt) return;
    activeRequest = new AbortController();
    send.disabled = true;
    stop.hidden = false;
    setText(progress, "응답을 생성하고 있습니다…");
    setText(rawPromptResultBox, "");
    try {
      const response = await fetch("/api/prompt/run/stream", {
        method: "POST",
        signal: activeRequest.signal,
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({system_prompt: String(formData.get("system_prompt") || ""),
          prompt, temperature: Number(formData.get("temperature") ?? 0.2)}),
      });
      if (response.status === 401) throw new Error("로그인이 만료됐습니다. 다시 로그인하세요.");
      if (response.status === 403) throw new Error("요청 권한 또는 로그인 상태를 확인해주세요. 새로고침 후 다시 시도하세요.");
      let complete = false;
      await streamNdjson(response, (item) => {
        if (item.event === "delta") appendText(rawPromptResultBox, item.delta || "");
        if (item.event === "error") throw new Error(item.message || "모델 응답 실패");
        if (item.event === "done") complete = true;
      });
      if (!complete) throw new Error("응답 연결이 중간에 종료됐습니다. 다시 시도하세요.");
      setText(progress, "응답 완료");
    } catch (error) {
      const message = error.name === "AbortError" ? "응답 수신을 중지했습니다." : "실패: " + (error.message || error);
      setText(progress, message);
      if (!rawPromptResultBox.textContent) setText(rawPromptResultBox, message);
    } finally {
      activeRequest = null;
      send.disabled = !connected;
      stop.hidden = true;
    }
  });
  checkConnection();
}

if (platformLoginForm) {
  platformLoginForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const formData = new FormData(platformLoginForm);
    setText(platformLoginResult, "로그인 중입니다.");
    try {
      const data = await consoleFetch("/api/auth/login", { method: "POST", body: formData });
      renderAuthState({ authenticated: true, username: data.username });
      setText(platformLoginResult, `로그인 완료\n사용자: ${data.username || "unknown"}\n메인 페이지로 이동합니다.`);
      const next = new URLSearchParams(window.location.search).get("next");
      window.location.href = next && next.startsWith("/") && !next.startsWith("//") ? next : "/dashboard";
    } catch (error) {
      setText(platformLoginResult, `ERROR: ${String(error)}`);
    }
  });
}

if (platformRegisterForm) {
  platformRegisterForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const formData = new FormData(platformRegisterForm);
    setText(platformLoginResult, "계정을 등록하고 로그인합니다.");
    try {
      const data = await consoleFetch("/api/auth/register", { method: "POST", body: formData });
      renderAuthState({ authenticated: true, username: data.username });
      setText(platformLoginResult, `등록 및 로그인 완료\n사용자: ${data.username || "unknown"}\n메인 페이지로 이동합니다.`);
      const next = new URLSearchParams(window.location.search).get("next");
      window.location.href = next && next.startsWith("/") && !next.startsWith("//") ? next : "/dashboard";
    } catch (error) {
      setText(platformLoginResult, `ERROR: ${String(error)}`);
    }
  });
}

document.querySelectorAll("[data-login-check]").forEach((button) => {
  button.addEventListener("click", () => refreshPlatformAuth());
});

authLogoutButtons.forEach((button) => {
  button.addEventListener("click", async () => {
    button.disabled = true;
    const feedback = document.querySelector("[data-auth-feedback]");
    if (feedback) feedback.textContent = "";
    try {
      await consoleFetch("/api/auth/logout", { method: "POST" });
      renderAuthState({ authenticated: false });
      if (platformLoginResult) setText(platformLoginResult, "로그아웃되었습니다.");
      if (window.location.pathname !== "/") window.location.href = "/";
    } catch (error) {
      if (platformLoginResult) setText(platformLoginResult, `ERROR: ${String(error)}`);
      if (feedback) feedback.textContent = "로그아웃하지 못했습니다. 연결을 확인하고 다시 시도하세요.";
    } finally {
      button.disabled = false;
    }
  });
});

function selectedRagJobId() {
  return ragJobSelect ? String(ragJobSelect.value || "").trim() : "";
}

function selectRagJobFromUrl() {
  if (!ragJobSelect) return;
  const jobId = new URLSearchParams(window.location.search).get("job_id");
  if (jobId && Array.from(ragJobSelect.options).some((option) => option.value === jobId)) {
    ragJobSelect.value = jobId;
  }
}

function filterRagJobs() {
  if (!ragJobFilter || !ragJobSelect) return;
  const query = ragJobFilter.value.trim().toLowerCase();
  Array.from(ragJobSelect.options).forEach((option) => {
    option.hidden = Boolean(query) && !option.textContent.toLowerCase().includes(query);
  });
  if (ragJobSelect.selectedOptions[0]?.hidden) {
    const firstVisible = Array.from(ragJobSelect.options).find((option) => !option.hidden);
    if (firstVisible) ragJobSelect.value = firstVisible.value;
  }
}

if (ragPage && ragJobSelect) {
  selectRagJobFromUrl();
  ragJobFilter?.addEventListener("input", filterRagJobs);
  ragJobSelect.addEventListener("change", () => {
    const jobId = selectedRagJobId();
    if (jobId) {
      loadLogAnalysis(jobId);
      loadRagContext(jobId);
    }
  });
  document.querySelectorAll("[data-rag-action]").forEach((button) => {
    button.addEventListener("click", async () => {
      const jobId = selectedRagJobId();
      if (!jobId) {
        setText(actionResultBox, "선택할 Job이 없습니다.");
        return;
      }
      const action = button.dataset.ragAction;
      if (action === "analysis") return loadLogAnalysis(jobId);
      if (action === "vector") return buildLogVectorIndex(jobId, button);
      if (action === "context") return loadRagContext(jobId);
      if (action === "remediate") return streamLogRemediation(jobId, button);
    });
  });
  if (selectedRagJobId()) {
    loadLogAnalysis(selectedRagJobId());
    loadRagContext(selectedRagJobId());
  } else {
    setText(actionResultBox, "아직 생성된 Job이 없습니다.");
  }
}

document.querySelectorAll("[data-job-action]").forEach((button) => {
  button.addEventListener("click", async () => {
    const action = button.dataset.jobAction;
    const jobId = button.dataset.jobId;
    if (!action || !jobId || !actionResultBox) return;
    if (action === "dryrun" || action === "run") {
      await streamAnsibleExecution(action, jobId, button);
      return;
    }
    setText(actionResultBox, `${action} 실행 중...\n`);
    button.disabled = true;
    try {
      const response = await fetch(`/api/jobs/${jobId}/${action}`, { method: "POST" });
      const data = await readApiResponse(response);
      setText(actionResultBox, JSON.stringify(data, null, 2));
      applyJobResponse(data);
      loadLogAnalysis(jobId);
    } catch (error) {
      setText(actionResultBox, `ERROR: ${String(error)}`);
    } finally {
      button.disabled = false;
    }
  });
});

document.querySelectorAll("[data-observability-collect]").forEach((button) => {
  button.addEventListener("click", async () => {
    button.disabled = true;
    setText(observabilityResultBox, `${button.dataset.inventory} 상태 수집을 시작합니다.\n`);
    try {
      const response = await fetch("/api/collections", {
        method: "POST",
        headers: {"Content-Type": "application/json"},
        body: JSON.stringify({inventory: button.dataset.inventory, group_name: "all"}),
      });
      const data = await readApiResponse(response);
      setText(observabilityResultBox, JSON.stringify(data, null, 2));
      window.setTimeout(() => window.location.reload(), 700);
    } catch (error) {
      setText(observabilityResultBox, `ERROR: ${String(error)}`);
    } finally {
      button.disabled = false;
    }
  });
});

document.querySelectorAll("[data-observability-sync]").forEach((button) => {
  button.addEventListener("click", async () => {
    button.disabled = true;
    try {
      const response = await fetch("/api/nodes/sync", {method: "POST"});
      const data = await readApiResponse(response);
      setText(observabilityResultBox, JSON.stringify(data, null, 2));
      window.setTimeout(() => window.location.reload(), 500);
    } catch (error) {
      setText(observabilityResultBox, `ERROR: ${String(error)}`);
    } finally {
      button.disabled = false;
    }
  });
});

document.querySelectorAll("[data-node-analyze]").forEach((button) => {
  button.addEventListener("click", async () => {
    button.disabled = true;
    setText(observabilityResultBox, `${button.dataset.nodeId} LLM 분석을 시작합니다.\n`);
    try {
      const nodeId = encodeURIComponent(button.dataset.nodeId);
      const response = await fetch(`/api/nodes/${nodeId}/analyze`, {
        method: "POST",
        headers: {"Content-Type": "application/json"},
        body: JSON.stringify({analysis_goal: "VM 상태 이상 원인과 권장 조치 분석"}),
      });
      const data = await readApiResponse(response);
      setText(observabilityResultBox, data.summary || JSON.stringify(data, null, 2));
    } catch (error) {
      setText(observabilityResultBox, `ERROR: ${String(error)}`);
    } finally {
      button.disabled = false;
    }
  });
});

const artifactRoot = document.querySelector("[data-artifact-job-id]");
if (artifactRoot) loadArtifactDiagram(artifactRoot.dataset.artifactJobId);

const firstLogButton = document.querySelector("[data-log-analysis], [data-server-log-collect], [data-node-status-collect], [data-log-vector-index], [data-log-rag-context], [data-log-remediate]");
if (firstLogButton && firstLogButton.dataset.jobId) {
  loadLogAnalysis(firstLogButton.dataset.jobId);
  loadRagContext(firstLogButton.dataset.jobId);
}

refreshPlatformAuth();

const executionRestore = document.getElementById("execution-restore");
async function restoreExecution() {
  if (!executionRestore || executionStreamActive) return;
  const revision = ++executionViewRevision;
  const id = executionRestore.dataset.jobId;
  for (const action of ["run", "dryrun"]) {
    const base = `/api/jobs/${id}/execution/${action}`;
    const response = await fetch(`${base}/metadata`);
    if (!response.ok) continue;
    const meta = await response.json();
    const log = await fetch(`${base}/log`);
    if (!log.ok) continue;
    const text = await log.text();
    if (revision !== executionViewRevision) return;
    document.getElementById("execution-info").textContent = `Runner: ${meta.runner} · Target: ${meta.target} · ${meta.return_code == null ? "종료 코드 없음" : "Exit: " + meta.return_code} · ${meta.duration_ms} ms`;
    document.getElementById("execution-download").href = `${base}/log?download=1`;
    setText(actionResultBox, `$ ${meta.command.join(" ")}\n\n${text}\n${meta.return_code == null ? "종료 코드 없음" : "Exit " + meta.return_code}`);
    resetExecutionProgress();
    text.split("\n").forEach(mapExecutionLine);
    executionDiagramStatus = meta.status;
    markInterruptedExecutionSteps();
    return;
  }
}
if (executionRestore) {
  const restore = () => restoreExecution().catch(() => {});
  executionRestore.addEventListener("click", restore);
  restore();
}

function resetExecutionProgress() {
  activeExecutionStep = null;
  executionDiagramStatus = "";
  for (const step of document.querySelectorAll('#artifact-sequence .sequence-step:is([data-run-state="running"], [data-run-state="interrupted"])')) {
    delete step.dataset.runState;
  }
}

function markInterruptedExecutionSteps() {
  if (executionDiagramStatus !== "INTERRUPTED") return;
  for (const step of document.querySelectorAll('#artifact-sequence .sequence-step[data-run-state="running"]')) {
    step.dataset.runState = "interrupted";
  }
}

function mapExecutionLine(line) {
  const text = String(line || "");
  const trace = text.match(/^(?:\[WARNING\]:\s*)?KIKI_ANSIBLE_(?:LOOKUP|PLUGIN) (\{.*\})$/);
  if (trace) {
    try {
      const event = JSON.parse(trace[1]);
      const label = String(event.task).split(" : ").pop();
      if (["lookup","filter","action"].includes(event.kind) && /^[A-Za-z_][\w.]*$/.test(event.name)) {
        for (const row of document.querySelectorAll("[data-plugin-owner]")) {
          if (row.dataset.pluginOwner !== label || row.dataset.pluginKind !== event.kind) continue; if(event.path && row.dataset.taskPath && !String(event.path).replace(/:\d+$/,"").endsWith("/"+row.dataset.taskPath)) continue;
          const display = row.querySelector(".runtime-plugin");
          const names = new Set((display.dataset.resolvedNames || "").split(",").filter(Boolean));
          names.add(event.host ? event.host+" → "+event.name : event.name);
          display.dataset.resolvedNames = [...names].join(",");
          renderPluginHosts(display);
          row.dataset.runState = "ok";
        }
      }
    } catch { /* Incomplete trace records do not affect output. */ }
    return;
  }
  const task = text.match(/^(?:TASK|RUNNING HANDLER) \[(.*?)\]/);
  if (task) {
    const label = task[1].split(" : ").pop();
    activeExecutionStep = [...document.querySelectorAll("#artifact-sequence .sequence-step")].find(e => e.dataset.stepLabel === label);
    if (activeExecutionStep) activeExecutionStep.dataset.runState = "running";
    return;
  }
  const legacy = text.match(/"msg"\s*:\s*"KIKI_PLUGIN_RESOLVED:lookup:([A-Za-z_][\w.]*)"/);
  if (legacy && activeExecutionStep) {
    for (const row of document.querySelectorAll("[data-plugin-owner]")) {
      if (row.dataset.pluginOwner !== activeExecutionStep.dataset.stepLabel) continue;
      const display = row.querySelector(".runtime-plugin");
      if (!display.dataset.resolvedNames) {
        display.textContent = legacy[1] + " · 플러그인 출력";
        row.dataset.runState = "ok";
      }
    }
  }
  if (activeExecutionStep && /^included: .+ for /.test(text)) {
    activeExecutionStep.dataset.runState = "ok";
    return;
  }
  const result = text.match(/^(ok|changed|skipping|fatal|failed|included):\s*\[([^\]]+)\]/);
  if (!result || !activeExecutionStep) return;
  const [, state, host] = result;
  let badge = activeExecutionStep.querySelector(".runtime-hosts");
  if (!badge) {
    badge = document.createElement("span");
    badge.className = "plugin runtime-hosts";
    activeExecutionStep.append(badge);
  }
  const statuses = new Map(JSON.parse(badge.dataset.statuses || "[]"));
  statuses.set(host, state);
  badge.dataset.statuses = JSON.stringify([...statuses]);
  badge.textContent = [...statuses].map(([name, value]) => name + " · " + value).join(", ");
  const states = [...statuses.values()];
  activeExecutionStep.dataset.runState = states.some(s => s === "fatal" || s === "failed")
    ? "failed" : states.every(s => s === "skipping") ? "skipped" : "ok";
  for (const row of document.querySelectorAll("[data-plugin-owner]")) {
    if (row.dataset.pluginOwner !== activeExecutionStep.dataset.stepLabel ||
        (row.dataset.taskPath && row.dataset.taskPath !== activeExecutionStep.dataset.taskPath)) continue;
    const display = row.querySelector(".runtime-plugin");
    display.dataset.skippedHosts = JSON.stringify([...statuses].filter(([, value]) => value === "skipping").map(([name]) => name));
    renderPluginHosts(display);
  }
}

function renderPluginHosts(display) {
  const skipped = JSON.parse(display.dataset.skippedHosts || "[]").map(host => host + " → 건너뜀");
  const trace = display.dataset.resolvedNames?.split(",").join(", ");
  const summary = trace ? [trace + " · 컨트롤러 추적", ...skipped] : skipped;
  if (summary.length) display.textContent = summary.join(" · ");
}
