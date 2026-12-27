(() => {
  const el = id => document.getElementById('team-'+id);
  if (!el('panel')) return;
  const ops = {validate:'검증',dryrun:'모의 실행',approve:'승인',run:'실행',collect:'수집'};
  const add = (parent,tag,text='') => {
    const item=document.createElement(tag);
    item.textContent=text;
    parent.append(item);
    return item;
  };
  let inventories=[], revision, enabled, locked=true;
  const message = text => {el('message').textContent=text;};
  function team(name='', data={members:[],grants:{}}) {
    const row=add(el('list'),'fieldset');
    const fields=add(row,'div');
    fields.className='form-grid';
    const input=add(add(fields,'label','팀 이름'),'input');
    input.value=name;
    input.required=true;
    const members=add(add(fields,'label','사용자 이름 · 쉼표로 구분'),'input');
    members.value=data.members.join(', ');
    members.required=true;
    for(const inv of new Set([...inventories,...Object.keys(data.grants)])){
      const line=add(row,'div');
      add(line,'strong',inv+' ');
      for(const [key,label] of Object.entries(ops)){
        const field=add(line,'label');
        field.style.display='inline-flex';
        field.style.margin='6px';
        const box=add(field,'input');
        box.type='checkbox';
        box.dataset.inv=inv;
        box.value=key;
        box.checked=data.grants[inv]?.includes(key)??false;
        field.append(label);
      }
    }
    const remove=add(row,'button','팀 삭제');
    remove.type='button';
    remove.onclick=()=>row.remove();
  }
  el('add').onclick=()=>team();
  el('form').onsubmit=async event=>{
    event.preventDefault();
    if(locked||el('editor').disabled)return;
    const teams=Object.create(null);
    for(const row of el('list').children){
      const [name,users]=row.querySelectorAll('input');
      const key=name.value.trim();
      const members=[...new Set(users.value.split(',').map(x=>x.trim()).filter(Boolean))];
      if(!key||teams[key]||!members.length){message('팀 이름 중복과 구성원 입력을 확인하세요.');return;}
      const grants=Object.create(null);
      for(const box of row.querySelectorAll('input:checked'))(grants[box.dataset.inv]??=[]).push(box.value);
      teams[key]={members,grants};
    }
    const active=el('enabled').checked;
    if(active!==enabled&&!confirm(active?'저장 즉시 팀 목록에 없는 모든 작업 권한이 차단됩니다. 적용할까요?':'팀 제한을 해제하고 플랫폼 역할만 적용할까요?'))return;
    el('editor').disabled=true;
    try{
      const csrf=document.cookie.split('; ').find(x=>x.startsWith('kiki_csrf_token='))?.split('=')[1]||'';
      const res=await fetch('/api/settings/teams',{method:'PUT',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf},body:JSON.stringify({revision,enabled:active,teams})});
      const data=await res.json();
      if(!res.ok)throw Error(data.detail||'저장 실패');
      revision=data.revision;
      enabled=active;
      message('저장 완료 · 버전 '+revision+' · '+(enabled?'적용 중':'비활성'));
    }catch(e){message(e.message);}
    finally{el('editor').disabled=locked;}
  };
  (async()=>{
    try{
      const res=await fetch('/api/settings/teams',{cache:'no-store'});
      if(res.status===403||res.status===401)return;
      const data=await res.json();
      if(!res.ok)throw Error(data.detail||'팀 조회 실패');
      inventories=data.inventories;
      revision=data.policy.revision;
      enabled=el('enabled').checked=data.policy.enabled;
      for(const [name,item] of Object.entries(data.policy.teams))team(name,item);
      locked=el('editor').disabled=data.locked;
      message(data.source==='environment'?'환경 변수 정책 · 읽기 전용':locked?'공용 계정 · 읽기 전용':'버전 '+revision);
    }catch(e){message(e.message);}
    el('panel').hidden=false;
  })();
})();
