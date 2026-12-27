(() => {
  const status = document.getElementById('job-status-box');
  const actions = document.querySelectorAll('[data-job-action]');
  const steps = ['GENERATED', 'VALIDATED', 'DRYRUN_OK', 'APPROVED', 'SUCCESS'];
  function syncActions() {
    const current = steps.indexOf(status.textContent.trim());
    actions.forEach((button, index) => {
      button.classList.toggle('next-action', current === index);
      button.classList.toggle('done-action', current > index);
    });
  }
  new MutationObserver(syncActions).observe(status, {childList: true, subtree: true, characterData: true});
  syncActions();

  const expand = document.getElementById('expand-console');
  expand.onclick = () => {
    const expanded = document.querySelector('.run-layout').classList.toggle('expanded');
    expand.setAttribute('aria-expanded', String(expanded));
    expand.textContent = expanded ? '축소' : '확대';
  };
  const log = document.getElementById('action-result-box');
  const recap = document.getElementById('run-recap');
  function summarize() {
    const text = log.textContent;
    const start = text.lastIndexOf('PLAY RECAP');
    recap.replaceChildren();
    if (start < 0) return;
    const totals = [0, 0, 0, 0];
    const hosts = text.slice(start).matchAll(/:\s+ok=(\d+)\s+changed=(\d+)\s+unreachable=(\d+)\s+failed=(\d+)/g);
    let count = 0;
    for (const host of hosts) {
      count++;
      totals.forEach((value, i) => totals[i] = value + Number(host[i+1]));
    }
    if (!count) return;
    ['성공','변경','연결 실패','실패'].forEach((label, i) => {
      const item = document.createElement('strong');
      item.textContent = label + '  ' + totals[i];
      recap.append(item);
    });
  }
  new MutationObserver(summarize).observe(log, {childList:true, characterData:true, subtree:true});
  summarize();
})();
