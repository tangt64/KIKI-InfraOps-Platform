(() => {
  const form = document.getElementById('node-ssh-form');
  if (!form) return;
  const panel = document.getElementById('node-ssh-panel');
  const result = document.getElementById('node-ssh-result');
  const analysis = document.getElementById('node-ssh-analysis');
  const canOperate = form.dataset.canOperate === 'true';
  let busy = false;
  const reset = () => { analysis.hidden = true; analysis.removeAttribute('href'); };
  const authState = () => {
    const passwordMode = form.elements.auth_mode.value === 'password';
    form.elements.password.disabled = busy || !canOperate || !passwordMode;
    form.elements.password.required = passwordMode && canOperate;
    if (!passwordMode) form.elements.password.value = '';
  };
  form.elements.auth_mode.addEventListener('change', authState);
  form.elements.node_id.addEventListener('change', () => {
    form.elements.password.value = ''; reset(); result.textContent = '선택한 서버의 인증정보를 입력하세요.';
  });
  document.querySelectorAll('[data-node-ssh]').forEach(button => {
    button.addEventListener('click', () => {
      if (busy) return;
      form.elements.node_id.value = button.dataset.nodeSsh;
      form.elements.node_id.dispatchEvent(new Event('change'));
      panel.scrollIntoView({block: 'start', behavior: 'smooth'});
      form.elements.node_id.focus({preventScroll: true});
    });
  });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (busy || !canOperate || !form.reportValidity()) return;
    const action = event.submitter?.value;
    if (!['test', 'collect'].includes(action)) return;
    const nodeId = form.elements.node_id.value;
    let body = JSON.stringify({auth_mode: form.elements.auth_mode.value,
      password: form.elements.password.value, hours: Number(form.elements.hours.value),
      lines: Number(form.elements.lines.value)});
    form.elements.password.value = '';
    busy = true; reset();
    form.setAttribute('aria-busy', 'true');
    [...form.elements].forEach(item => { item.disabled = true; });
    result.textContent = action === 'test' ? 'SSH 연결 및 시스템 저널 읽기 확인 중…' : '선택한 서버의 journald 수집 중… (최대 약 45초)';
    try {
      const pending = fetch(`/api/nodes/${encodeURIComponent(nodeId)}/ssh/${action}`, {
        method: 'POST', headers: {'Content-Type': 'application/json'}, body,
      });
      body = '';
      const response = await pending;
      const data = await response.json();
      if (!response.ok || !data.ok) throw new Error(typeof data.detail === 'string' ? data.detail : '요청에 실패했습니다. 로그인 권한과 입력값을 확인하세요.');
      result.textContent = data.message + (data.job_id ? ` · ${data.line_count}줄 · Job: ${data.job_id}` : ' · 수집하려면 비밀번호를 다시 입력하세요.');
      if (data.job_id && /^job-[A-Za-z0-9-]+$/.test(data.job_id)) {
        analysis.href = '/rag?job_id=' + encodeURIComponent(data.job_id); analysis.hidden = false;
      }
    } catch (error) {
      result.textContent = '실패: ' + error.message;
    } finally {
      body = ''; busy = false;
      form.removeAttribute('aria-busy');
      [...form.elements].forEach(item => { item.disabled = false; });
      authState();
    }
  });
  window.addEventListener('pagehide', () => { form.elements.password.value = ''; });
  authState();
})();
