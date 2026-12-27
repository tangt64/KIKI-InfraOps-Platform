(() => {
  const root = document.getElementById("monitor-app");
  if (!root) return;
  const cards = new Map();
  const labels = {normal:"정상 관측", warning:"주의", unknown:"미확인"};
  const phases = {observing:"상태 관측 중", analyzing:"SLM 분석 중", collecting_logs:"로그 추가 조회 중", idle:"대기"};
  const message = document.getElementById("monitor-message");
  const make = (tag, text, parent) => {
    const el = document.createElement(tag);
    if (text) el.textContent = text;
    if (parent) parent.append(el);
    return el;
  };
  async function api(path, method="GET", body) {
    const token = document.cookie.split("; ").find(c=>c.startsWith("kiki_csrf_token="));
    const headers = {"Content-Type":"application/json"};
    if (token) headers["X-CSRF-Token"] = decodeURIComponent(token.slice(token.indexOf("=")+1));
    const res = await fetch("/api/monitoring"+path, {
      method, headers, credentials:"same-origin", signal:AbortSignal.timeout(15000),
      body: body ? JSON.stringify(body) : undefined
    });
    const data = await res.json();
    if (!res.ok) throw Error(typeof data.detail === "string" ? data.detail : "요청 실패: "+res.status);
    return data;
  }
  async function action(button, callback) {
    button.disabled = true;
    try { await callback(); message.textContent = "요청을 반영했습니다."; await refresh(); }
    catch(e) { message.textContent = e.message; }
    finally { if(button.textContent!=="한 번 관측") button.disabled = false; }
  }
  let historyNode = "", historySequence = 0;
  async function history(id) {
    historyNode = id;
    const sequence = ++historySequence;
    const data = await api("/"+encodeURIComponent(id)+"/runs");
    if (sequence !== historySequence) return;
    const host = document.getElementById("monitor-runs");
    host.replaceChildren();
    make("p", id+" · 최근 20회", host);
    if (!data.runs.length) make("p", "아직 실행 이력이 없습니다.", host);
    for (const run of data.runs) {
      const details = make("details", "", host);
      const state = run.finished ? (labels[run.result.health] || "완료") :
        (Date.now()/1000-run.started > 300 ? "실행 중단·확인 필요" : "실행 중");
      make("summary", new Date(run.started*1000).toLocaleString()+" · "+state, details);
      make("p", "요청자: "+run.actor, details);
      make("p", run.result.summary || "완료 후 결과가 표시됩니다.", details);
      make("pre", JSON.stringify(run.result, null, 2), details);
    }
    document.getElementById("monitor-history").hidden = false;
  }
  function create(row) {
    const el = make("article", "", document.getElementById("monitor-targets")); el.className="monitor-target";
    const heading = make("h2","",el);
    const dot=make("span","",heading);dot.className="monitor-dot"; dot.setAttribute("aria-hidden","true");
    make("span", row.hostname, heading);
    const state=make("p","",el), metrics=make("p","",el), summary=make("p","",el), time=make("p","",el);
    const form=make("form","",el);
    const enabledLabel=make("label","주기 감시",form);enabledLabel.className="monitor-check";
    const enabled=make("input","",enabledLabel);enabled.type="checkbox";enabled.checked=row.enabled;
    const goalLabel=make("label","감시 목적",form), goal=make("input","",goalLabel);
    goal.value=row.objective;goal.maxLength=500;goal.minLength=3;goal.required=true;
    const intervalLabel=make("label","수집 주기 (초, 최소 60)",form), interval=make("input","",intervalLabel);
    interval.type="number";interval.min=60;interval.max=86400;interval.value=row.interval;interval.required=true;
    for (const input of [enabled,goal,interval]) input.disabled=root.dataset.manage!=="true";
    const save=make("button","설정 저장",form);save.type="submit";save.disabled=root.dataset.manage!=="true";
    form.addEventListener("submit",e=>{
      e.preventDefault();
      action(save,()=>api("/"+encodeURIComponent(row.node_id),"PUT",{
        enabled:enabled.checked,interval:Number(interval.value),objective:goal.value
      }));
    });
    const actions=make("div","",el);actions.className="monitor-actions";
    const run=make("button","한 번 관측",actions);run.type="button";
    run.onclick=()=>action(run,()=>api("/"+encodeURIComponent(row.node_id)+"/run","POST"));
    const logs=make("button","근거·이력",actions);logs.type="button";
    logs.onclick=()=>history(row.node_id).catch(e=>message.textContent=e.message);
    return {el,dot,state,metrics,summary,time,run};
  }
  let busy=false;
  async function refresh() {
    if(busy) return;
    busy=true;
    try {
      const data=await api("");
      document.getElementById("monitor-worker").textContent=data.worker_ready ?
        "워커 응답 확인 · 실행 중인 에이전트만 점멸합니다." :
        "워커 응답 없음 · 모니터링 워커 실행 필요. 요청은 대기 상태로 남습니다.";
      const counts={normal:0,warning:0,unknown:0};
      const present=new Set(data.targets.map(r=>r.node_id));
      for(const [id,c] of cards) if(!present.has(id)){c.el.remove();cards.delete(id);}
      for(const row of data.targets) {
        counts[row.health]++;
        if(!cards.has(row.node_id))cards.set(row.node_id,create(row));
        const c=cards.get(row.node_id),r=row.latest,m=r.metrics;
        c.dot.dataset.health=row.health;c.dot.classList.toggle("running",row.phase!=="idle");
        c.state.textContent=labels[row.health]+" · "+(row.requested?"실행 대기":phases[row.phase])+" · 주기 감시 "+(row.enabled?"켜짐":"꺼짐");
        c.metrics.textContent=m ? "메모리 "+m.memory+"% · 디스크 "+m.disk+"% · CPU 부하 "+m.load+" / "+m.cpus+"코어 · 실패 서비스 "+m.failed_count+"개" : "수집된 상태 없음";
        c.summary.textContent=(row.stale?"오래된 자료 또는 미수집 · ":"")+(r.summary || "한 번 관측으로 연결과 모델 응답을 확인하세요.");
        c.time.textContent=r.collected_at ? "최근 관측 "+new Date(r.collected_at*1000).toLocaleString()+" · 동일 상태 "+r.occurrences+"회" : "아직 실행하지 않았습니다.";
        c.run.disabled=root.dataset.run!=="true" || row.requested || row.phase!=="idle";
      }
      const sum=document.getElementById("monitor-summary");sum.replaceChildren();
      for(const [key,value] of Object.entries(counts))make("span",labels[key]+" "+value,sum);
      if(!data.targets.length)make("span","서버 목록에서 먼저 등록·동기화하세요.",sum);
    } catch(e) {
      message.textContent="모니터링 상태 확인 실패: "+e.message;
      document.getElementById("monitor-worker").textContent="연결 확인 불가 · 아래 값은 이전 조회 결과입니다.";
      for(const c of cards.values()){c.dot.classList.remove("running");c.dot.dataset.health="unknown";c.state.textContent="연결 확인 불가 · 이전 결과";c.run.disabled=true;}
    } finally {busy=false;}
  }
  document.getElementById("monitor-refresh").onclick=()=>{refresh();if(historyNode)history(historyNode).catch(e=>message.textContent=e.message);};
  refresh();
  setInterval(()=>{if(!document.hidden)refresh();},3000);
})();

