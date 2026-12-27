(() => {
  const el = name => document.getElementById('flow-' + name);
  const panel = el('panel');
  if (!panel) return;
  const make = (tag,text) => {
    const node=document.createElement(tag);
    node.textContent=text;
    return node;
  };
  const steps=[];
  const templates=new Map();
  const labels={success:'성공 시',failure:'실패 시',always:'완료 시',rollback:'실행 실패 시 롤백'};
  const joined={success:'실행한 작업 모두 성공',failure:'하나 이상 실패',always:'실행한 작업 모두 완료'};
  function diagram(nodes){
    const tree=make('ol','');
    tree.className='flow-tree';
    const groups=[tree];
    nodes.forEach((n,i)=>{
      const item=make('li','');
      const card=make('div','');
      card.className='flow-card';
      const branch=make('small',n.parent?n.parent+'번 '+labels[n.when]:'시작');
      if(n.join?.length) branch.textContent=[n.parent,...n.join].join(' + ')+'번 합류 · '+joined[n.when];
      branch.dataset.condition=n.when;
      const state=make(n.job?'a':'span',n.state||'초안');
      if(n.job) state.href='/jobs/'+encodeURIComponent(n.job);
      state.dataset.state=n.state||'';
      card.append(branch,make('strong',(i+1)+'. '+(templates.get(n.template)||n.template)),state);
      if(n.retained)card.append(make('small','이전 결과 유지'));
      if(n.retries)card.append(make('small','재시도 '+(n.attempts?.length||0)+' / '+n.retries));
      (n.attempts||[]).forEach((job,index)=>{
        const link=make('a',(index+1)+'차 기록');
        link.href='/jobs/'+encodeURIComponent(job);
        card.append(link);
      });
      item.append(card);
      groups[n.parent].append(item);
      const children=make('ol','');
      groups.push(children);
      if(nodes.some(child=>child.parent===i+1))item.append(children);
    });
    return tree;
  }
  function drawRuns(flows){
    const runs=el('runs');
    runs.replaceChildren();
    for(const flow of flows){
      const section=make('section','');
      const next=make('button','후속 작업 생성');
      next.type='button';
      const retry=flow.nodes.some(n=>n.state==='RETRY_READY');
      if(retry)next.textContent='재시도 및 후속 초안 생성';
      if(flow.nodes.some(n=>n.when==='rollback'&&n.state==='READY'))next.textContent='롤백 및 후속 초안 생성';
      next.disabled=!retry&&!flow.nodes.some(n=>n.state==='READY');
      next.onclick=()=>load({id:flow.id});
      section.append(make('h3',flow.name),diagram(flow.nodes),next);
      const restart=make('details','');
      const from=make('select','');
      from.setAttribute('aria-label','재실행 시작 단계');
      flow.nodes.forEach((n,i)=>{
        if(!n.retained&&n.job&&['SUCCESS','FAILED','DRYRUN_FAILED','VALIDATION_FAILED'].includes(n.state)&&templates.has(n.template))
          from.add(new Option((i+1)+'번 · '+templates.get(n.template),String(i+1)));
      });
      if(from.options.length){
        const fork=make('button','재실행 초안 생성');
        fork.type='button';
        fork.onclick=()=>load({id:flow.id,restart_from:Number(from.value)});
        restart.append(make('summary','단계부터 다시 실행'),make('p','선택한 단계부터 새 흐름을 만듭니다. 연결된 후속 단계는 다시 평가하며 다른 완료 결과는 유지합니다. 새 작업마다 검증과 승인이 필요합니다.'),from,fork);
        section.append(restart);
      }
      const info=make('details','');
      info.append(make('summary','이벤트 연동 정보'),make('code','POST /api/events/workflows'),make('p','워크플로우 ID · '+flow.id));
      if(flow.nodes.some(n=>n.retained))info.append(make('p','이벤트 요청은 이전 결과를 유지하지 않고 첫 단계부터 새 흐름을 생성합니다.'));
      section.append(info);
      runs.append(section);
    }
  }
  let timer;
  async function poll(){
    if(busy||document.hidden||!panel.open||el('runs').contains(document.activeElement)||el('runs').querySelector('details[open]'))return;
    try{
      const flows=await request('/api/workflows');
      if(!busy&&panel.open)drawRuns(flows);
    }catch{el('status').textContent='상태 갱신 실패 · 새로고침을 눌러 주세요.';}
  }
  let busy=false;
  async function request(path,body) {
    const csrf=document.cookie.split('; ').find(x=>x.startsWith('kiki_csrf_token='))?.split('=')[1]||'';
    const response=await fetch(path,body ? {method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf},body:JSON.stringify(body)} : {});
    const data=await response.json();
    if (!response.ok) throw Error(data.detail || '요청에 실패했습니다.');
    return data;
  }
  function add(id) {
    if (!templates.has(id)||busy||steps.length>=32) return;
    steps.push({template:id,parent:steps.length,join:[],when:steps.length?'success':'always'});
    render();
  }
  function render() {
    const list=el('steps');
    list.replaceChildren();
    list.style.minHeight='60px';
    if (!steps.length) list.append(make('p','위 템플릿을 선택하거나 여기로 끌어 놓으세요.'));
    steps.forEach((node,i)=>{
      const row=make('li','');
      const parent=make('select','');
      parent.setAttribute('aria-label',(i+1)+'번 선행 작업');
      parent.add(new Option('시작','0'));
      for(let j=1;j<=i;j++) parent.add(new Option(j+'번 작업',String(j)));
      parent.value=String(node.parent);
      parent.onchange=()=>{
        node.parent=Number(parent.value);
        node.join=node.join.filter(p=>node.parent && p!==node.parent);
        node.when=node.parent?'success':'always';
        render();
      };
      const condition=make('select','');
      condition.setAttribute('aria-label',(i+1)+'번 분기');
      for(const [key,label] of Object.entries(node.join.length?joined:labels)) condition.add(new Option(label,key));
      condition.value=node.when;
      condition.disabled=!node.parent;
      condition.onchange=()=>{node.when=condition.value;if(node.when==='rollback')node.retries=0;render();};
      const remove=make('button','삭제');
      remove.type='button';
      remove.onclick=()=>{
        if(steps.some(s=>s.parent===i+1||s.join.includes(i+1))){el('status').textContent='연결된 후속 작업의 선행 조건을 먼저 변경하세요.';return;}
        steps.splice(i,1);
        for(const child of steps) {
          if(child.parent>i+1) child.parent--;
          child.join=child.join.map(p=>p>i+1?p-1:p);
        }
        render();
      };
      const retry=make('select','');
      retry.setAttribute('aria-label',(i+1)+'번 실패 시 재시도 초안 횟수');
      for(let j=0;j<=3;j++)retry.add(new Option(j?'재시도 '+j+'회':'재시도 없음',String(j)));
      retry.value=String(node.retries||0);
      retry.disabled=node.when==='rollback';
      retry.onchange=()=>{node.retries=Number(retry.value);render();};
      row.append(parent,condition,retry,make('strong',' → '+(templates.get(node.template)||node.template)+' '),remove);
      if(node.when==='rollback')row.append(make('small','같은 대상의 별도 템플릿을 사용하세요. 롤백도 검증과 승인이 필요합니다.'));
      if(i>1&&node.parent&&node.when!=='rollback'){
        const box=make('details','');
        box.append(make('summary','추가 선행 작업 '+node.join.length+'개 · 건너뛴 작업 제외'));
        for(let p=1;p<=i;p++){
          if(p===node.parent)continue;
          const label=make('label','');
          const input=make('input','');
          input.type='checkbox';
          input.checked=node.join.includes(p);
          input.onchange=()=>{
            node.join=input.checked?[...node.join,p]:node.join.filter(x=>x!==p);
            render();
            const replacement=list.children[i].querySelector('details');
            replacement.open=true;
            replacement.querySelectorAll('input')[p<node.parent?p-1:p-2].focus();
          };
          label.append(input,' '+p+'번 작업 ');
          box.append(label);
        }
        row.append(box);
      }
      list.append(row);
    });
    el('preview').replaceChildren(...(steps.length?[diagram(steps)]:[]));
  }
  el('steps').ondragover=e=>e.preventDefault();
  el('steps').ondrop=e=>{e.preventDefault();add(e.dataTransfer.getData('application/kiki-template'));};
  async function load(body) {
    if(busy)return;
    busy=true;
    el('status').textContent='확인 중…';
    el('steps').inert=true;
    try {
      if(body){
        await request('/api/workflows',body);
        if(!body.id){steps.length=0;el('name').value='';}
      }
      const [catalog,flows]=await Promise.all([request('/api/job-templates'),request('/api/workflows')]);
      templates.clear();
      el('templates').replaceChildren();
      for(const item of catalog.items) {
        templates.set(item.id,item.name+' · '+item.inventory+'/'+item.group_name);
        const button=make('button','＋ '+templates.get(item.id));
        button.type='button';
        button.draggable=true;
        button.ondragstart=e=>e.dataTransfer.setData('application/kiki-template',item.id);
        button.onclick=()=>add(item.id);
        el('templates').append(button);
      }
      render();
      drawRuns(flows);
      el('status').textContent=templates.size?'저장된 워크플로우 '+flows.length+'개':'작업 상세에서 검증된 작업을 템플릿으로 먼저 저장하세요.';
    } catch(error){el('status').textContent=error.message;}
    finally{busy=false;el('steps').inert=false;}
  }
  panel.ontoggle=()=>{
    clearInterval(timer);
    if(panel.open){load();timer=setInterval(poll,10000);}
  };
  el('refresh').onclick=()=>load();
  if(location.hash==='#flow-panel')panel.open=true;
  el('create').onclick=()=>load({name:el('name').value.trim(),nodes:steps});
})();
