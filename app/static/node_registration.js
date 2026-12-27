(() => {
  let removing = false;
  let selected = null;
  const result = document.getElementById('observability-result-box');
  const panel = document.getElementById('node-remove-confirm');
  const form = document.getElementById('node-remove-form');
  const feedback = document.getElementById('node-remove-feedback');
  if (!panel || !form) return;
  const close = () => {
    if (removing) return;
    panel.hidden = true; form.reset(); feedback.textContent = '';
    selected?.focus(); selected = null;
  };
  document.getElementById('node-remove-cancel').addEventListener('click', close);
  form.addEventListener('keydown', event => {
    if (event.key === 'Escape') { event.preventDefault(); close(); }
  });
  document.querySelectorAll('[data-node-remove]').forEach(button => {
    button.addEventListener('click', () => {
      if (removing || button.disabled) return;
      selected = button; form.reset(); feedback.textContent = '';
      document.getElementById('node-remove-target').textContent = button.dataset.nodeHostname;
      panel.hidden = false;
      panel.scrollIntoView({block: 'center'});
      form.elements.confirm_hostname.focus({preventScroll: true});
    });
  });
  form.addEventListener('submit', async event => {
      event.preventDefault();
      if (removing || !selected || !form.reportValidity()) return;
      const button = selected;
      if (document.getElementById('node-ssh-form')?.getAttribute('aria-busy') === 'true') {
        feedback.textContent = '현재 SSH 요청이 완료된 후 등록을 제거하세요.'; return;
      }
      const hostname = button.dataset.nodeHostname;
      const confirm = form.elements.confirm_hostname.value;
      if (confirm !== hostname) { feedback.textContent = '서버 이름이 일치하지 않습니다. 제거하지 않았습니다.'; return; }
      removing = true; button.disabled = true;
      [...form.elements].forEach(item => { item.disabled = true; });
      feedback.textContent = `${hostname} 등록 제거 중…`;
      try {
        const response = await fetch(`/api/nodes/${encodeURIComponent(button.dataset.nodeRemove)}`, {
          method: 'DELETE', headers: {'Content-Type': 'application/json'},
          body: JSON.stringify({confirm_hostname: confirm}),
        });
        const data = await response.json();
        if (!response.ok || !data.ok) throw new Error(typeof data.detail === 'string' ? data.detail : '등록 제거에 실패했습니다.');
        feedback.textContent = data.message;
        result.textContent = data.message;
        window.location.reload();
      } catch (error) {
        feedback.textContent = `등록 제거 실패: ${error.message}`;
        button.disabled = false;
      } finally {
        removing = false;
        [...form.elements].forEach(item => { item.disabled = false; });
      }
  });
})();
