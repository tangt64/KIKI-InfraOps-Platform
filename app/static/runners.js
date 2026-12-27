(()=>{const el=id=>document.getElementById(id); const msg=el('runner-message');
async function peers(){
  if(!el('runner-peers'))return;
  try {
    const response=await fetch('/api/runners/peers');
    if(!response.ok)throw Error(response.status);
    const items=await response.json();
    draw('runner-peers',items,['name','pool','status','cpu','load','memory','disk','last']);
    el('peer-info').textContent=items.length?'90초 동안 응답이 없으면 오프라인으로 표시합니다.':'연결된 원격 러너가 없습니다.';
  } catch(error){el('peer-info').textContent='원격 상태를 확인할 수 없습니다.';}
}
setInterval(peers,15000);
el('runner-refresh').addEventListener('click',peers);
queueMicrotask(peers);
const draw=(id,items,keys)=>{const body=el(id);body.replaceChildren();for(const item of items){const row=document.createElement('tr');for(const key of keys){const cell=document.createElement('td');cell.textContent=item[key]??'—';row.append(cell)}body.append(row)}};
async function refresh(){try{const [a,b]=await Promise.all(['/api/runners','/api/runners/queue'].map(async u=>{const r=await fetch(u);if(!r.ok)throw Error(r.status);return r.json()}));draw('runner-list',a.items,['name','status','running','capacity']);draw('runner-queue',b.items,['job_id','operation','runner','state','queued_at','started_at','finished_at']);}catch(e){msg.textContent='조회 실패: '+e.message}}
el('runner-refresh').addEventListener('click',refresh);const form=el('runner-form');if(form)form.addEventListener('submit',async e=>{e.preventDefault();const csrf=document.cookie.split('; ').find(x=>x.startsWith('kiki_csrf_token='))?.split('=')[1]??'';const r=await fetch('/api/runners',{method:e.submitter.value,headers:{'Content-Type':'application/json','X-CSRF-Token':csrf},body:JSON.stringify({name:form.elements.name.value,capacity:Number(form.elements.capacity.value),enabled:form.elements.enabled.checked})});msg.textContent=r.ok?'저장 완료':'저장 실패: '+r.status;await refresh()});refresh();setInterval(refresh,3000)})();
