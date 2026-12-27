function activeAgentRoles(runs) {
  const active = new Set();
  for (const run of runs) {
    if (run.status !== 'running') continue;
    const latest = new Map((run.events || []).map(e => [e.role, e.state]));
    for (const [role, state] of latest) if (state === 'running') active.add(role);
  }
  return active;
}
if (typeof module !== 'undefined') module.exports = {activeAgentRoles};
(() => {
  if (typeof document === 'undefined') return;
  const form = document.getElementById('agent-form');
  if (!form) return;
  const feedback = document.getElementById('agent-feedback');
  const button = document.getElementById('agent-submit');
  const labels = {running:'실행 중',completed:'완료',failed:'실패',cancelled:'취소'};
  const toolNames = Object.fromEntries([...document.getElementById('agent-tool').options].map(o => [o.value,o.textContent]));
  const activity = document.getElementById('agent-activity');
  const roleCards = [...document.querySelectorAll('[data-agent-role]')];
  let activityKey = null;
  function showActivity(runs, unavailable = false) {
    const active = activeAgentRoles(runs);
    for (const card of roleCards) card.classList.toggle('agent-is-running', active.has(card.dataset.agentRole));
    const key = unavailable ? 'unavailable' : JSON.stringify([...active].sort());
    if (activityKey === key) return;
    activityKey = key;
    activity.replaceChildren();
    if (!active.size) {
      activity.textContent = unavailable ? '상태 확인 불가 · 연결 복구 시 다시 확인합니다.' : '현재 실행 중인 에이전트 없음';
      return;
    }
    for (const role of active) {
      const source = roleCards.find(card => card.dataset.agentRole === role);
      const badge = document.createElement('span'); badge.className = 'agent-active-badge agent-is-running';
      const svg = source?.querySelector('svg'); if (svg) badge.append(svg.cloneNode(true));
      const label = document.createElement('span'); label.textContent = (source?.dataset.agentLabel || role) + ' · 실행 중';
      badge.append(label); activity.append(badge);
    }
  }
  let refreshId = 0;
  let pollTimer;
  async function refresh() {
    clearTimeout(pollTimer);
    const id = ++refreshId;
    try {
    const r = await fetch('/api/agents/runs', {cache:'no-store', signal:AbortSignal.timeout(10000)});
    if (!r.ok) throw new Error('이력 조회 실패: '+r.status);
    const data = await r.json();
    if (id !== refreshId) return;
    showActivity(data.items);
    const host = document.getElementById('agent-runs');
    const opened = new Set([...host.querySelectorAll('details[open]')].map(card => card.dataset.runId));
    host.replaceChildren();
    if (!data.items.length) { host.textContent = '아직 실행 이력이 없습니다.'; return; }
    for (const run of data.items) {
      const card = document.createElement('details'); card.className = 'agent-run';
      card.dataset.runId = run.id; card.open = opened.has(run.id);
      const title = document.createElement('summary');
      title.textContent = `${labels[run.status] || run.status} · ${new Date(run.created_at).toLocaleString()} · ${run.id.slice(0,8)}`;
      card.append(title);
      const list = document.createElement('ol');
      for (const e of run.events) {
        const item = document.createElement('li');
        const text = document.createElement('pre'); text.textContent = e.detail;
        item.textContent = `${toolNames[e.role] || ({planner:'도구 선택',summary:'결과 해설',workflow:'실행 흐름'}[e.role]) || e.role} · ${labels[e.state] || e.state}`;
        item.append(text); list.append(item);
      }
      card.append(list); host.append(card);
    }
    } catch (error) {
      if (id === refreshId) showActivity([], true);
      throw error;
    } finally {
      if (id === refreshId) pollTimer = setTimeout(() => refresh().catch(() => {}), 3000);
    }
  }
  form.addEventListener('submit', async event => {
    event.preventDefault(); if (button.disabled) return;
    button.disabled = true; feedback.textContent = '도구 조회·SLM 분석 중입니다. 최대 약 2분이 걸릴 수 있습니다.';
    refresh().catch(() => {});
    try {
      const csrf = document.cookie.split('; ').find(v => v.startsWith('kiki_csrf_token='));
      const r = await fetch('/api/agents/run', {method:'POST', headers:{'Content-Type':'application/json','X-CSRF-Token':csrf ? decodeURIComponent(csrf.split('=').slice(1).join('=')) : ''}, body:JSON.stringify({question:document.getElementById('agent-question').value,tool:document.getElementById('agent-tool').value,job_id:document.getElementById('agent-job').value.trim()})});
      const data = await r.json();
      if (!r.ok) throw new Error(typeof data.detail === 'string' ? data.detail : '요청 실패: '+r.status);
      feedback.textContent = data.status === 'completed' ? data.summary : '분석에 실패했습니다. 아래 실행 이력에서 실패 원인을 확인하세요.';
      ++refreshId; showActivity([data]);
      await refresh();
    } catch(e) { feedback.textContent = e.message; }
    finally { button.disabled = false; }
  });
  document.getElementById('agent-refresh').addEventListener('click', () => refresh().catch(e => feedback.textContent = e.message));
  refresh().catch(e => feedback.textContent = e.message);
})();
