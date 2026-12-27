(() => {
  const form = document.getElementById('autonomy-form');
  if (!form) return;
  const jobs = document.getElementById('rag-job-select');
  const quality = document.getElementById('evidence-quality');
  const report = document.getElementById('incident-report');
  const status = document.getElementById('autonomy-result-box');
  let generation = 0;
  const add = (parent, tag, text, className) => {
    const node = document.createElement(tag); node.textContent = text || '';
    if (className) node.className = className;
    parent.append(node); return node;
  };
  const description = q => `증거 충족도: ${q.label || '미평가'} · ${q.event_count || 0}건\n` +
    `실제 시각: ${q.start || '확인 불가'} ~ ${q.end || '확인 불가'}\n` +
    `요청 범위: ${q.requested_hours ? q.requested_hours + '시간' : '기록 없음'} · 줄 수 한도: ${q.line_limit || '기록 없음'}\n` +
    (q.node_id ? `등록 대상: ${q.node_id}\n` : '') + (q.notes || []).join('\n');
  window.clearIncidentView = () => { report.hidden = true; report.replaceChildren(); };
  const loadQuality = async () => {
    const seq = ++generation;
    window.clearIncidentView();
    status.textContent = '선택한 자료로 분석을 실행하세요. 이전 결과는 자동으로 재사용하지 않습니다.';
    if (form.elements.source.value === 'kubernetes') {
      quality.textContent = 'Kubernetes 로그는 분석 실행 시 수집합니다. 수집 실패나 근거 부족 여부를 결과에서 확인하세요.'; return;
    }
    if (!jobs.value) { quality.textContent = '로그가 저장된 작업을 먼저 선택하세요.'; return; }
    quality.textContent = '저장된 로그의 시간 범위를 확인 중…';
    try {
      const response = await fetch(`/api/autonomy/jobs/${encodeURIComponent(jobs.value)}/quality`);
      const data = await response.json();
      if (seq !== generation) return;
      if (!response.ok) throw new Error('수집 범위를 확인할 수 없습니다. 로그인과 작업을 확인하세요.');
      quality.textContent = (form.elements.source.value === 'combined' ? '아래는 저장된 Job 로그만의 사전 검사입니다.\n' : '') + description(data);
    } catch (error) { if (seq === generation) quality.textContent = error.message; }
  };
  const changeSource = () => {
    const isK8s = form.elements.source.value !== 'job';
    form.querySelectorAll('[data-k8s-only]').forEach(label => {
      label.hidden = !isK8s;
      const input = label.querySelector('input'); input.disabled = !isK8s;
      if (input.type === 'checkbox') input.checked = false;
      else { input.required = isK8s; if (!isK8s) input.value = ''; }
    });
    document.getElementById('autonomy-safety-note').textContent = isK8s ?
      '기본은 분석 전용입니다. 자율조치를 허용하면 기존 실행 Gate 통과 시 단일 Pod가 재생성될 수 있습니다.' :
      '일반 서버 · 분석 전용입니다. 서버 설정은 변경하지 않습니다.';
    loadQuality();
  };
  form.elements.source.addEventListener('change', changeSource);
  jobs.addEventListener('change', loadQuality);
  document.getElementById('rag-job-filter')?.addEventListener('input', loadQuality);
  window.renderIncidentReport = data => {
    report.replaceChildren(); report.hidden = false;
    status.textContent = `분석 완료 · ${data.incident_id || ''}`;
    const card = add(report, 'section', '', 'incident-summary-card');
    add(card, 'p', data.platform === 'general' ? '일반 서버 / Linux 로그 진단' : 'Kubernetes 로그 진단', 'eyebrow');
    add(card, 'h3', data.verdict || '원인 미확정');
    add(card, 'p', data.summary);
    add(card, 'p', description(data.evidence?.quality || {}), 'incident-coverage');
    add(card, 'p', data.execution?.attempted ? (data.execution.ok ? '조치 실행 완료' : '조치 실행 실패') :
      data.autonomous_requested ? `실행 안 함 · ${data.gate?.reason || ''}` : '분석 전용 · 서버 변경 없음');
    if(data.baseline){
      const old=data.baseline;
      add(report,'h3','조치 전후 로그 비교 · '+old.execution_status);
      const comparison=add(report,'section','');
      comparison.id='incident-comparison';
      if(old.same_target===false)add(comparison,'p','인벤토리 또는 대상 그룹이 달라 비교를 보류했습니다.');
      else if(old.http_comparison?.length){
        add(comparison,'h4','HTTP 상태 점검 · 호스트와 포트별 마지막 응답');
        const table=add(add(comparison,'div','','table-wrap'),'table','');
        const header=table.createTHead().insertRow();
        for(const text of ['대상','조치 전','조치 후','관찰 결과'])add(header,'th',text);
        const body=table.createTBody();
        for(const row of old.http_comparison){
          const tr=body.insertRow(),point=row.before||row.after;
          tr.insertCell().textContent=point.host+' · '+point.port+' /health';
          for(const reading of [row.before,row.after]){
            const cell=tr.insertCell();
            if(!reading){cell.textContent='미측정';continue;}
            add(cell,'strong',reading.status===-1?'응답 없음':'HTTP '+reading.status);
            add(cell,'div',reading.at.startsWith('0001-')?'시각 미확인':new Date(reading.at).toLocaleString('ko-KR'),'muted');
            add(cell,'small','run.log '+reading.line+'행');
          }
          tr.insertCell().textContent=row.change;
        }
        add(comparison,'p','실행 로그 수신 시각 기준입니다. 현재 서비스 상태는 별도로 확인하세요.','muted');
      }else add(comparison,'p','호스트가 식별된 HTTP 상태 점검 기록이 없습니다.','muted');
      add(report,'a','이전 작업 열기').href='/jobs/'+encodeURIComponent(old.source_job);
      add(report,'a',' · 조치 작업 열기').href='/jobs/'+encodeURIComponent(data.job_id);
      add(report,'p','수집 이벤트 '+old.event_count+'건 → '+data.evidence.event_count+'건');
      for(const [signal,count] of Object.entries(data.evidence.signals)){
        const before=old.signals[signal];
        if(before||count)add(report,'p',signal+' · '+(before??'미측정')+' → '+count);
      }
      add(report,'p','로그 범위와 작업 내용이 다를 수 있습니다. 실행 성공이나 징후 감소만으로 복구를 확정할 수 없습니다.');
    }
    if(data.recovery_templates?.length){
      add(report,'h3','후속 점검 및 복구');
      const rec=data.recommendation;
      const suggestion=data.recovery_templates.find(t=>t.id===rec?.template_id);
      if(suggestion){
        add(report,'p','AI 추천 · '+suggestion.name+' · '+rec.signal+' 징후 '+rec.count+'건');
        add(report,'p','템플릿 이름과 관찰된 징후를 비교한 결과입니다. 실행 전 실제 YAML과 대상 호스트를 확인하세요.');
      }else if(rec?.reason)add(report,'p',rec.reason);
      add(report,'p','대상이 같은 템플릿입니다. 조치가 적합한지 검토한 뒤 검증과 모의 실행, 승인을 진행하세요.');
      const select=add(report,'select','');
      select.setAttribute('aria-label','후속 작업 템플릿');
      select.add(new Option('템플릿 선택',''));
      for(const t of data.recovery_templates)select.add(new Option((t===suggestion?'[AI 추천] ':'')+(t.kind==='check'?'[조회 전용] ':'[등록 템플릿] ')+t.name,t.id));
      const detail=add(report,'p','','muted');
      const rollback=add(report,'select','');
      rollback.setAttribute('aria-label','실행 실패 시 롤백 템플릿');
      rollback.add(new Option('롤백 없음',''));
      for(const t of data.recovery_templates)if(t.kind!=='check')rollback.add(new Option('롤백 · '+t.name,t.id));
      const button=add(report,'button','후속 초안 생성');
      button.type='button';
      button.disabled=true;
      select.onchange=()=>{
        const selected=data.recovery_templates.find(t=>t.id===select.value);
        rollback.disabled=selected?.kind==='check'||rollback.options.length===1;
        if(rollback.disabled)rollback.value='';
        detail.textContent=selected?.kind==='check'?'조회 모듈 · '+selected.command+' · 대상 그룹에서 상태만 수집합니다.':selected?'등록된 작업은 서버 상태를 변경할 수 있습니다. 대상과 YAML을 검토하세요.':'';
        button.disabled=!select.value;
        if(rollback.value===select.value)rollback.value='';
        for(const opt of rollback.options)opt.disabled=!!opt.value&&opt.value===select.value;
      };
      const message=add(report,'p','');
      button.onclick=async()=>{
        button.disabled=select.disabled=rollback.disabled=true;
        try{
          const csrf=document.cookie.split('; ').find(x=>x.startsWith('kiki_csrf_token='))?.split('=')[1]||'';
          const res=await fetch('/api/autonomy/incidents/recovery',{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf},body:JSON.stringify({incident_id:data.incident_id,template_id:select.value,rollback_template_id:rollback.value})});
          const result=await res.json();
          if(!res.ok)throw Error(result.detail||'생성 실패');
          message.textContent='실행 후 이 작업을 선택해 다시 분석하면 이전 로그와 비교할 수 있습니다. ';
          add(message,'a','연결된 작업 열기').href='/jobs/'+encodeURIComponent(result.job_id);
          if(rollback.value)add(message,'a',' · 실행 실패 시 워크플로우에서 롤백 초안 생성 및 별도 승인').href='/main#flow-panel';
        }catch(error){message.textContent=error.message;select.disabled=false;select.onchange();}
      };
    }
    add(report, 'h3', '확인된 로그 근거');
    add(report, 'p', '중요도는 원본 journald 우선순위가 아닌 키워드 분류입니다. 경고·오류 메시지만으로 현재 장애를 확정하지 않습니다.', 'muted');
    const list = add(report, 'ul', '', 'incident-evidence-list');
    const evidence = data.evidence?.significant_events || [];
    if (!evidence.length) add(list, 'li', '주요 키워드와 일치하는 로그 없음 — 정상 상태를 의미하지 않습니다.');
    evidence.slice(0, 8).forEach(e => {
      const item = add(list, 'li', '');
      add(item, 'strong', `${e.event_id} · ${e.attributes?.file || e.source_type} · ${e.attributes?.line || '-'}행`);
      add(item, 'p', e.message);
    });
    if (evidence.length > 8) add(report, 'p', `주요 근거 ${evidence.length}건 중 8건 표시. 전체는 원본 응답에서 확인하세요.`);
    add(report, 'h3', '다음 확인');
    const next = add(report, 'ul', ''); (data.next_checks || []).forEach(s => add(next, 'li', s));
    if (data.platform === 'general') { const a = add(report, 'a', '서버 목록 · 추가 수집 설정'); a.href = '/nodes'; }
    for (const [role, label] of [['diagnosis', '진단 상세'], ['critic', '비판·검증 결과']]) {
      const detail = add(report, 'details', '', 'incident-detail');
      add(detail, 'summary', label);
      const agent = data.agents?.[role] || {};
      add(detail, 'p', agent.mode === 'llm' ? 'AI 가설 · 내용의 정확성은 운영자가 검토해야 합니다.' : '규칙 기반 안내 · 증거 부족 또는 AI 응답 검증 실패');
      // Render a safe text subset; never interpret model-generated HTML or links.
      String(agent.content || '').split('\n').filter(Boolean).forEach(line => {
        add(detail, /^#{1,6} /.test(line) ? 'h4' : 'p', line.replace(/^#{1,6}\s+/, '').replace(/\*\*/g, '').replace(/`/g, ''));
      });
    }
    const raw = add(report, 'details', '', 'incident-detail'); add(raw, 'summary', '원본 응답·실행 기록');
    add(raw, 'p', '원본 confidence는 기존 실행 Gate용 규칙 점수이며 진단 정확도 확률이 아닙니다.');
    add(raw, 'pre', JSON.stringify(data, null, 2));
  };
  changeSource();
})();
