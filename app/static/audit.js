(()=>{
  const el=id=>document.getElementById('audit-'+id);
  const panel=el('panel'),form=el('filter'),body=el('items'),status=el('status');
  if(!panel)return;
  let query, next, busy=false;
  function filters(){
    const params=new URLSearchParams();
    for(const [name,value] of new FormData(form)){
      if(!value.trim())continue;
      if(name==='from'||name==='until'){
        const date=new Date(value+'T00:00:00');
        if(name==='until')date.setDate(date.getDate()+1);
        params.set(name,date.toISOString());
      }else params.set(name,value.trim());
    }
    return params;
  }
  async function load(mode){
    if(busy)return;
    busy=true;
    status.textContent='조회 중…';
    try{
      const params=mode==='more'?new URLSearchParams(query):filters();
      form.inert=true;
      if(mode==='more')params.set('before',next);
      if(mode==='csv')params.set('format','csv');
      const res=await fetch('/api/settings/audit?'+params,{cache:'no-store'});
      if([401,403].includes(res.status)){panel.hidden=true;body.replaceChildren();return;}
      panel.hidden=false;
      if(!res.ok)throw Error((await res.json()).detail||'조회 실패');
      if(mode==='csv'){
        if(!res.headers.get('Content-Type')?.startsWith('text/csv'))throw Error('CSV 응답을 확인하세요.');
        const link=document.createElement('a');
        link.href=URL.createObjectURL(await res.blob());
        link.download='kiki-audit.csv';
        link.click();
        setTimeout(()=>URL.revokeObjectURL(link.href),10000);
        status.textContent='CSV 파일을 생성했습니다.';
        return;
      }
      const data=await res.json();
      if(mode!=='more'){body.replaceChildren();query=params;}
      for(const item of data.items){
        const row=body.insertRow();
        for(const key of ['created_at','username','action','target','job_id','status']){
          row.insertCell().textContent=key==='created_at'?new Date(item[key]).toLocaleString('ko-KR'):item[key]||'—';
        }
      }
      next=data.next;
      el('more').hidden=!next;
      status.textContent=body.rows.length?body.rows.length+'건 표시'+(next?' · 이전 기록 있음':''):'검색 결과가 없습니다.';
    }catch(error){panel.hidden=false;status.textContent=error.message;}
    finally{busy=false;form.inert=false;}
  }
  form.onsubmit=e=>{e.preventDefault();load();};
  form.onreset=()=>setTimeout(()=>load(),0);
  el('more').onclick=()=>load('more');
  el('export').onclick=()=>load('csv');
  load();
})();
