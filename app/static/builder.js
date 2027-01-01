(()=>{const root=document.getElementById('visual-builder');if(!root)return;const palette=document.getElementById('builder-palette'),list=document.getElementById('builder-blocks'),status=document.getElementById('builder-status'),link=document.getElementById('builder-job'),form=document.getElementById('job-form');const modules = [
  ["setup","호스트 정보","ansible_hostname","시스템 사실을 수집합니다. 필터로 필요한 항목을 선택합니다."],
  ["debug","메시지 출력","Ready","지정한 메시지를 실행 로그에 출력합니다."],
  ["stat","파일 상태","/etc/hostname","절대 경로의 존재 여부, 권한, 소유자를 조회합니다."],
  ["lookup","Lookup + Filter",null,"Role에서 파일을 찾고 파일 이름을 출력합니다. Role 이름이 필요합니다."],
  ["dynamic_lookup","동적 사용자 정의 Lookup",null,"런타임에 Lookup을 선택합니다. Role 이름이 필요합니다."],
  ["dynamic_filter","동적 사용자 정의 Filter",null,"런타임에 선택한 필터로 문자열을 변환합니다. Role 이름이 필요합니다."],
  ["dynamic_action","동적 사용자 정의 Action",null,"조건에 따라 Action 플러그인이 포함된 Task 파일을 선택합니다. Role 이름이 필요합니다."],
  ["nested_plugins","중첩 Role · 조건 분기",null,"호스트별 조건에 따라 중첩 Role의 필터 분기를 실행합니다. Role 이름이 필요합니다."],
  ["package","패키지 설치","","패키지 이름을 지정해 설치 상태를 보장합니다."],
  ["service","서비스 시작","","서비스 이름을 지정해 실행 상태를 보장합니다."],
  ["ping","연결 확인",null,"Ansible이 대상에 연결하고 Python 모듈을 실행할 수 있는지 확인합니다."],
  ["http_health","HTTP 상태 점검","8080","대상 호스트의 127.0.0.1에서 지정한 포트의 /health 응답이 HTTP 200인지 확인합니다. 모의 실행에서는 건너뜁니다."],
  ["find","파일 목록","/etc","지정한 절대 경로에서 바로 아래의 파일을 조회합니다."],
  ["package_facts","설치 패키지 조회",null,"호스트에 설치된 패키지를 수집합니다."],
  ["service_facts","서비스 상태 조회",null,"호스트의 서비스와 상태를 수집합니다."],
  ["assert","인벤토리 검사",null,"현재 인벤토리 호스트 이름이 정의되어 있는지 확인합니다."],
  ["pause","잠시 대기",null,"플레이 진행을 5초간 멈춥니다."],
  ["wait_for_connection","연결 대기",null,"Ansible 연결이 가능해질 때까지 최대 30초간 기다립니다."],
  ["file","디렉터리 생성","/tmp/kiki-work","지정한 절대 경로에 디렉터리가 존재하도록 합니다."],
  ["slurp","원격 파일 읽기","/etc/hostname","대상의 작은 파일을 Base64로 읽습니다. 내용은 로그에 표시하지 않습니다."],
  ["include_vars","변수 파일 읽기","","컨트롤러의 지정된 YAML 또는 JSON 절대 경로에서 변수를 로드합니다."],
  ["set_fact","작업 변수 설정","","이 호스트의 kiki_builder_value에 지정한 값을 저장합니다."],
  ["getent","시스템 계정·그룹 조회","group","passwd, group 또는 hosts 데이터베이스를 조회합니다. 조회 내용은 로그에 표시하지 않습니다."],
  ["gather_facts","시스템 정보 수집",null,"운영체제와 네트워크 등 표준 Ansible Facts를 수집합니다."],
  ["group_by","운영체제별 그룹화",null,"수집한 Facts의 OS 계열별로 이번 실행의 인벤토리 그룹을 만듭니다."]
];
let blocks=[];
function button(text,fn){const b=document.createElement('button');b.type='button';b.textContent=text;b.addEventListener('click',fn);return b}function add(m){blocks.push({module:m[0],role:'',value:m[2] ?? ''});render()}
const method = document.getElementById('automation-method');
const ai = document.getElementById('automation-ai');
function syncMethod() {
  const useBuilder = method.value === 'builder';
  ai.hidden = ai.disabled = useBuilder;
  root.hidden = !useBuilder;
}
method.addEventListener('change', syncMethod);
form.addEventListener('submit', event => {
  if (method.value === 'builder') {
    event.preventDefault();
    event.stopImmediatePropagation();
    document.getElementById('builder-create').click();
  }
}, true);
syncMethod();

const search = document.getElementById('builder-search');
const library = document.getElementById('builder-library');
const catalogStatus = document.getElementById('builder-catalog-status');
const moduleDoc = document.getElementById('builder-module-doc');
const galaxyPanel = document.getElementById('builder-galaxy');
const localSearch = document.getElementById('builder-local-search');
const discovered = new Map();
const catalogDetails = new Map();
let catalogLoaded = false;
let selectedDoc;
galaxyPanel.addEventListener('builder:galaxy-module', async event => {
  await loadCatalog();
  const entry = discovered.get(event.detail);
  if (entry?.supported && !create.disabled) add([event.detail, event.detail, '']);
});

async function getCatalog(name) {
  const query = name ? '?name=' + encodeURIComponent(name) : '';
  const response = await fetch('/api/builder/modules' + query);
  const data = await response.json();
  if (!response.ok) throw new Error(data.detail || '모듈 카탈로그를 읽을 수 없습니다.');
  return data;
}

async function loadCatalog() {
  if (catalogLoaded) return;
  catalogStatus.textContent = '러너에서 설치 모듈을 검색하는 중…';
  try {
    const {modules: installed, builder_supported: supported} = await getCatalog();
    for (const [name, description] of Object.entries(installed)) {
      discovered.set(name, {description, supported: Boolean(supported[name])});
    }
    catalogLoaded = true;
  } catch (error) {
    catalogStatus.textContent = error.message;
  }
}

async function showModuleDoc(name) {
  selectedDoc = name;
  moduleDoc.hidden = false;
  moduleDoc.textContent = '모듈 문서를 읽는 중…';
  try {
    if (!catalogDetails.has(name)) catalogDetails.set(name, await getCatalog(name));
    if (selectedDoc !== name) return;
    const doc = catalogDetails.get(name);
    const heading = document.createElement('h4');
    heading.textContent = name;
    const description = document.createElement('p');
    description.textContent = (doc.description || []).join(' ') || doc.short_description;
    const schema = Object.entries(doc.options || {});
    const required = schema.filter(([, option]) => option.required);
    const label = document.createElement('p');
    label.textContent = required.length ? '필수 옵션' : '필수 옵션 없음';
    moduleDoc.replaceChildren(heading, description, label);
    for (const [key, option] of schema.filter(([, option]) => option.required || option.choices?.length)) {
      const line = document.createElement('p');
      const type = option.elements ? `${option.type}<${option.elements}>` : (option.type || '값');
      const choices = option.choices?.length ? ' · 허용값: ' + option.choices.join(', ') : '';
      line.textContent = `${key} (${type}) · ${option.required ? '필수' : '선택'}${choices} · ${(option.description || []).join(' ')}`;
      moduleDoc.append(line);
    }
    const entry = discovered.get(name);
    if (entry.supported) {
      moduleDoc.append(button('조립 목록에 추가', () => add([name, name, ''])));
    } else {
      const note = document.createElement('p');
      note.textContent = '문서 조회 가능 · 시각적 조립 미지원';
      moduleDoc.append(note);
    }
  } catch (error) {
    if (selectedDoc === name) moduleDoc.textContent = error.message;
  }
}

library.addEventListener('change', async () => {
  selectedDoc = undefined;
  moduleDoc.hidden = true;
  renderPalette();
  if (library.value === 'installed') {
    await loadCatalog();
    renderPalette();
  }
});

function renderPalette() {
  const galaxy = library.value === 'galaxy';
  galaxyPanel.hidden = !galaxy;
  localSearch.hidden = palette.hidden = catalogStatus.hidden = galaxy;
  if (galaxy) {
    moduleDoc.hidden = true;
    return;
  }
  const query = search.value.trim().toLowerCase();
  palette.replaceChildren();
  const installed = library.value === 'installed';
  const matches = installed ? [...discovered].filter(([name, meta]) => {
    return [name, meta.description].some(value => value.toLowerCase().includes(query));
  }) : [];
  if (installed && catalogLoaded) {
    const shown = matches.length;
    catalogStatus.textContent = `설치 ${discovered.size}개 · 검색 ${matches.length}개 · ${shown}개 표시`;
  } else if (!installed) catalogStatus.textContent = '';
  const entries = installed
    ? matches.map(([name, meta]) => [name, name, '', meta.description])
    : modules;
  const groups = new Map();
  for (const module of entries) {
    const [id, label, , description] = module;
    if (![id, label, description].some(text => text.toLowerCase().includes(query))) continue;
    const entry = document.createElement('div');
    entry.className = 'builder-catalog-entry';
    const control = button(installed ? id : label + ' · ' + id, () => installed ? showModuleDoc(id) : add(module));
    control.dataset.moduleId = id;
    const tooltip = document.createElement('span');
    tooltip.id = 'module-description-' + id;
    tooltip.className = 'builder-tooltip';
    tooltip.setAttribute('role', 'tooltip');
    tooltip.textContent = description;
    control.setAttribute('aria-describedby', tooltip.id);
    control.draggable = !installed || discovered.get(id).supported;
    control.className = 'builder-module';
    control.addEventListener('dragstart', event => event.dataTransfer.setData('application/kiki-module', id));
    entry.addEventListener('keydown', event => {
      if (event.key === 'Escape') entry.classList.add('tooltip-dismissed');
    });
    entry.addEventListener('mouseleave', () => entry.classList.remove('tooltip-dismissed'));
    entry.addEventListener('focusout', () => entry.classList.remove('tooltip-dismissed'));
    entry.append(control, tooltip);
    if (installed) {
      palette.append(entry);
      continue;
    }
    let category = '시스템 및 연결';
    if (['file','stat','find','slurp','include_vars'].includes(id)) category = '파일 및 변수';
    if (id.includes('lookup') || id.startsWith('dynamic_') || id === 'nested_plugins') category = 'Roles 및 Plugins';
    if (!groups.has(category)) {
      const group = document.createElement('details');
      group.open = true;
      const summary = document.createElement('summary');
      summary.textContent = category;
      group.append(summary);
      groups.set(category, group);
      palette.append(group);
    }
    groups.get(category).append(entry);
  }
  if (!palette.childElementCount && (!installed || catalogLoaded)) palette.textContent = '일치하는 모듈이 없습니다.';
}
search.addEventListener('input', renderPalette);
renderPalette();

const aiStart = document.getElementById('builder-ai-start');
const aiRequest = document.getElementById('builder-ai-request');
const aiCursor = document.getElementById('builder-ai-cursor');
const aiPreview = document.getElementById('builder-ai-preview');
const aiYaml = document.getElementById('builder-ai-yaml');
const create = document.getElementById('builder-create');
const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)');
const pause = ms => new Promise(resolve => setTimeout(resolve, reducedMotion.matches ? 0 : ms));

function pointAt(element) {
  const rect = element.getBoundingClientRect();
  const x = rect.left + Math.min(24, rect.width / 2);
  const y = rect.top + Math.min(20, rect.height / 2);
  aiCursor.style.transform = `translate(${x}px, ${y}px)`;
}

async function showPlan(plan) {
  const previousSearch = search.value;
  const previousLibrary = library.value;
  if (plan.blocks.some(block => block.module.includes('.'))) await loadCatalog();
  blocks = [];
  render();
  aiPreview.hidden = false;
  aiYaml.textContent = '';
  if (!reducedMotion.matches) {
    search.scrollIntoView({block: 'center', behavior: 'instant'});
    aiCursor.hidden = false;
    pointAt(search);
  }
  for (const block of plan.blocks) {
    library.value = block.module.includes('.') ? 'installed' : 'presets';
    search.value = block.module;
    renderPalette();
    const control = [...palette.querySelectorAll('[data-module-id]')].find(button => button.dataset.moduleId === block.module);
    status.textContent = `AI 조립 · ${block.module}`;
    if (control && !reducedMotion.matches) {
      pointAt(control);
      control.classList.add('builder-ai-selected');
      await pause(470);
      pointAt(list);
      await pause(420);
    }
    blocks.push(block);
    render();
    control?.classList.remove('builder-ai-selected');
  }
  search.value = previousSearch;
  library.value = previousLibrary;
  renderPalette();
  if (!reducedMotion.matches) {
    aiPreview.scrollIntoView({block: 'nearest', behavior: 'instant'});
    pointAt(aiYaml);
  }
  aiPreview.setAttribute('aria-busy', 'true');
  status.textContent = 'YAML 초안 작성 중…';
  const yaml = Array.from(plan.yaml);
  const chunk = Math.max(1, Math.ceil(yaml.length / 120));
  for (let i = 0; i < yaml.length; i += chunk) {
    aiYaml.textContent += yaml.slice(i, i + chunk).join('');
    await pause(27);
  }
  aiPreview.removeAttribute('aria-busy');
}

const conversation = document.getElementById('conversation');
function message(sender, text) {
  const line = document.createElement('p');
  const author = document.createElement('strong');
  author.textContent = sender;
  line.append(author, text);
  conversation.append(line);
  conversation.scrollTop = conversation.scrollHeight;
}

let draftRequest;
let draftTimer;
function cancelDraft() {
  clearTimeout(draftTimer);
  draftRequest?.abort();
}
function updateDraft() {
  if (aiStart.disabled || root.hidden) return;
  cancelDraft();
  link.hidden = true;
  status.textContent = '';
  if (!blocks.length || !form.elements.title.value.trim() || !form.elements.group_name.value.trim()) {
    aiYaml.textContent = '작업 이름과 대상 그룹을 입력하고 모듈을 추가하세요.';
    return;
  }
  if (list.querySelector(':invalid')) {
    aiYaml.textContent = '모듈의 필수값과 입력 형식을 확인하세요.';
    return;
  }
  aiYaml.textContent = '초안 확인 중…';
  draftTimer = setTimeout(async () => {
    const controller = new AbortController();
    draftRequest = controller;
    const fields = new FormData(form);
    try {
      const csrf = document.cookie.split('; ').find(entry => entry.startsWith('kiki_csrf_token='))?.split('=')[1] || '';
      const response = await fetch('/api/jobs/builder/preview', {
        method: 'POST', signal: controller.signal,
        headers: {'Content-Type': 'application/json', 'X-CSRF-Token': csrf},
        body: JSON.stringify({title: fields.get('title'), inventory: fields.get('inventory'), group: fields.get('group_name'), blocks}),
      });
      const result = await response.json();
      if (!controller.signal.aborted) aiYaml.textContent = response.ok ? result.yaml : result.detail;
    } catch (error) {
      if (!controller.signal.aborted) aiYaml.textContent = error.message;
    }
  }, 320);
}
new MutationObserver(updateDraft).observe(list, {childList: true});
list.addEventListener('input', updateDraft);
for (const name of ['title','inventory','group_name']) form.elements[name].addEventListener('input', updateDraft);

const initialPlaceholder = aiRequest.placeholder;
const undoButton = document.getElementById('builder-undo');
const redoButton = document.getElementById('builder-redo');
const past = [], future = [];
const comparison = document.getElementById('builder-comparison');
function snapshotDraft() {
  return {blocks: structuredClone(blocks), yaml: aiYaml.textContent};
}
function historyButtons() {
  undoButton.disabled = aiStart.disabled || !past.length;
  redoButton.disabled = aiStart.disabled || !future.length;
}
function recordChange(previous) {
  past.push(previous);
  if (past.length > 25) past.shift();
  future.length = 0;
  comparison.hidden = !previous.blocks.length;
  document.getElementById('builder-before').textContent = previous.yaml;
  historyButtons();
}
function restoreDraft(from, to, label) {
  if (aiStart.disabled || !from.length) return;
  to.push(snapshotDraft());
  blocks = from.pop().blocks;
  pendingInput = undefined;
  comparison.hidden = true;
  render();
  updateDraft();
  historyButtons();
  message('AI', label + ' · 작업 ' + blocks.length + '개');
}
undoButton.onclick = () => restoreDraft(past, future, '실행 취소');
redoButton.onclick = () => restoreDraft(future, past, '다시 실행');
for (const name of ['title','inventory','group_name']) form.elements[name].addEventListener('input', () => {
  past.length = future.length = 0;
  comparison.hidden = true;
  conversation.replaceChildren();
  historyButtons();
});
list.addEventListener('input', () => { future.length = 0; historyButtons(); });
let pendingInput;
const revisions = document.getElementById('builder-revisions');
const versionPanel = document.getElementById('builder-versions');
const saveVersion = document.getElementById('builder-save');
const loadVersion = document.getElementById('builder-load');
const gitOnly=document.getElementById('builder-git-only');
const gitInfo=document.getElementById('builder-git-info');
let versionSeq=0;
const diffBase=document.getElementById('diff-base'),diffRun=document.getElementById('diff-run'),diffResult=document.getElementById('diff-result');
let diffSeq=0;
function resetDiff(){
  diffSeq++;
  diffResult.textContent='';
  diffRun.disabled=!diffBase.value||!revisions.value||diffBase.value===revisions.value;
}
diffBase.onchange=resetDiff;
diffRun.onclick=async()=>{
  const seq=++diffSeq;
  const ids=[diffBase.value,revisions.value];
  diffRun.disabled=true;
  diffResult.textContent='버전 비교 중…';
  try{
    const pair=await Promise.all(ids.map(async id=>{
      const res=await fetch('/api/builder/revisions?render=1&id='+encodeURIComponent(id));
      const data=await res.json();
      if(!res.ok)throw Error(data.detail||'버전 조회 실패');
      return data;
    }));
    if(seq===diffSeq)diffResult.textContent='#'+ids[0]+' → #'+ids[1]+'\n'+builderFileDiff(...pair);
  }catch(error){if(seq===diffSeq)diffResult.textContent=error.message;}
  finally{if(seq===diffSeq)diffRun.disabled=false;}
};
async function revisionRequest(id,body) {
  const csrf = document.cookie.split('; ').find(x=>x.startsWith('kiki_csrf_token='))?.split('=')[1] || '';
  const response = await fetch('/api/builder/revisions'+(id?'?id='+encodeURIComponent(id):!body&&gitOnly.checked?'?source=git':''),body ? {
    method:'POST', headers:{'Content-Type':'application/json','X-CSRF-Token':csrf}, body:JSON.stringify(body)
  } : {});
  const data = await response.json();
  if (!response.ok) throw Error(data.detail || '버전 요청 실패');
  return data;
}
async function refreshVersions() {
  const seq=++versionSeq;
  loadVersion.disabled=true;
  revisions.replaceChildren();
  diffBase.replaceChildren();
  resetDiff();
  gitInfo.textContent='';
  const items = await revisionRequest();
  if(seq!==versionSeq)return;
  revisions.replaceChildren(...items.map(v=>new Option(
    '#'+v.id+' '+(v.git_commit?'Git · '+v.git_file+' · ':'')+v.title+' · '+v.inventory+'/'+v.group+' · '+new Date(v.created_at).toLocaleString(),v.id
  )));
  diffBase.replaceChildren(...Array.from(revisions.options,o=>new Option(o.text,o.value)));
  diffBase.selectedIndex=items.length>1?1:0;
  revisions.onchange=()=>{
    resetDiff();
    const item=items[revisions.selectedIndex];
    gitInfo.textContent=item?.git_commit?'저장된 Git 커밋 '+item.git_commit+' · '+item.git_file+' · '+item.inventory+'/'+item.group:
      gitOnly.checked?'CLI에서 kikiops project 명령에 --save를 추가하면 여기에 표시됩니다.':'';
  };
  revisions.onchange();
  loadVersion.disabled=!items.length;
}
gitOnly.onchange=()=>refreshVersions().catch(error=>status.textContent=error.message);
const gitEl=key=>document.getElementById('git-'+key);
let reviewed;
function resetGit(){
  reviewed=null;
  gitEl('save').disabled=true;
  gitEl('output').textContent='';
}
const gitSelection=()=>({project:gitEl('source').value,inventory:form.elements.inventory.value,group:form.elements.group_name.value});
for(const field of [gitEl('source'),form.elements.inventory,form.elements.group_name])field.addEventListener('input',resetGit);
async function syncGit(save){
  const selection=gitSelection();
  const key=JSON.stringify(selection);
  if(save&&reviewed?.key!==key){resetGit();return;}
  if(!selection.group||selection.group==='all'){status.textContent='대상 그룹을 지정하세요.';return;}
  const pin=save?reviewed.commit:'';
  resetGit();
  gitEl('preview').disabled=true;
  gitEl('output').textContent='Git 버전 확인 중…';
  try{
    const csrf=document.cookie.split('; ').find(x=>x.startsWith('kiki_csrf_token='))?.split('=')[1]||'';
    const res=await fetch('/api/builder/git',{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf},body:JSON.stringify({...selection,pin})});
    const data=await res.json();
    if(!res.ok)throw Error(data.detail||'동기화 실패');
    if(save){
      gitOnly.checked=true;
      await refreshVersions();
      revisions.value=String(data.id);
      revisions.onchange();
      gitEl('output').textContent='버전 #'+data.id+' 등록 완료 · 선택한 버전 열기로 확인하세요.';
    }else if(key===JSON.stringify(gitSelection())){
      reviewed={key,commit:data.commit};
      gitEl('output').textContent=[data.file,data.commit,selection.inventory+'/'+selection.group,data.yaml].join('\n');
      gitEl('save').disabled=false;
    }
  }catch(error){gitEl('output').textContent=error.message;}
  finally{gitEl('preview').disabled=false;}
}
gitEl('preview').onclick=()=>syncGit(false);
gitEl('save').onclick=()=>syncGit(true);
async function showGitStatus(){
  const project=gitEl('source').value;
  const line=gitEl('status');
  if(!line||!project||gitEl('sync').hidden)return;
  const labels={manual:'수동 등록',pending:'첫 동기화 대기',checking:'확인 중',updated:'새 버전 저장 완료',unchanged:'새 커밋 없음',invalid:'모듈 또는 입력값 검사 실패',invalid_config:'자동 동기화 설정 오류',denied:'대상 또는 권한 확인 필요',fetch_failed:'저장소 또는 파일 확인 필요'};
  try{
    const res=await fetch('/api/builder/git?status='+encodeURIComponent(project));
    if(!res.ok)throw Error();
    const data=await res.json();
    if(project!==gitEl('source').value)return;
    line.textContent=data.status==='manual'?'수동 등록':[
      '자동 동기화',labels[data.status]||'상태 확인 필요',data.push_pending&&'Push 반영 대기',
      data.revision&&'최근 정상 버전 #'+data.revision+' ('+data.commit.slice(0,12)+')',
      data.checked&&new Date(data.checked).toLocaleString('ko-KR')
    ].filter(Boolean).join(' · ');
  }catch{if(project===gitEl('source').value)line.textContent='자동 동기화 상태 조회 실패';}
}
gitEl('source').addEventListener('change',showGitStatus);
setInterval(()=>{if(versionPanel.open&&!document.hidden)showGitStatus();},30000);
fetch('/api/builder/git').then(r=>r.ok?r.json():[]).then(names=>{
  if(!names.length)return;
  gitEl('source').replaceChildren(...names.map(name=>new Option(name,name)));
  gitEl('sync').hidden=false;
  showGitStatus();
}).catch(()=>{status.textContent='Git 프로젝트 목록을 불러오지 못했습니다.';});
versionPanel.ontoggle=()=>{
  if(versionPanel.open)showGitStatus();
  if (versionPanel.open) refreshVersions().catch(error=>status.textContent=error.message);
};
saveVersion.onclick=async()=>{
  if (aiStart.disabled || !form.reportValidity()) return;
  saveVersion.disabled=true;
  try {
    const data = await revisionRequest(null,{
      title:form.elements.title.value, inventory:form.elements.inventory.value, group:form.elements.group_name.value,
      blocks, dialogue:Array.from(conversation.children,x=>x.innerText).slice(-60)
    });
    status.textContent='버전 #'+data.id+' 저장 완료';
    if(versionPanel.open) await refreshVersions();
  } catch(error){status.textContent=error.message;}
  finally{saveVersion.disabled=false;}
};
loadVersion.onclick=async()=>{
  if(aiStart.disabled || !revisions.value)return;
  if(blocks.length && !confirm('현재 조립 내용과 대상 그룹을 선택한 버전으로 교체할까요?'))return;
  form.inert=true;
  try {
    const saved=await revisionRequest(revisions.value);
    resetGit();
    if(![...form.elements.inventory.options].some(o=>o.value===saved.inventory))throw Error('해당 인벤토리를 사용할 수 없습니다.');
    cancelDraft();
    past.length=future.length=0;
    historyButtons();
    comparison.hidden=true;
    pendingInput=undefined;
    aiRequest.value='';
    aiRequest.placeholder=initialPlaceholder;
    form.elements.title.value=saved.title;
    form.elements.inventory.value=saved.inventory;
    form.elements.group_name.value=saved.group;
    conversation.replaceChildren();
    for(const line of saved.dialogue||[])message('기록',line);
    blocks=saved.blocks;
    render();
    updateDraft();
    message('AI','저장 버전 #'+saved.id+' 불러오기 완료. 대상 그룹을 확인하세요.');
    if(saved.git_commit)message('Git',saved.git_file+' · '+saved.git_commit+' · 편집한 내용은 별도 버전으로 저장됩니다.');
  } catch(error){status.textContent=error.message;}
  finally{form.inert=false;}
};
aiStart.addEventListener('click', async () => {
  if (create.disabled || !form.reportValidity()) return;
  const request = aiRequest.value.trim();
  if (!request) {
    status.textContent = 'AI 조립 요청을 입력하세요.';
    aiRequest.focus();
    return;
  }
  const fields = new FormData(form);
  const scope = [fields.get('title'), fields.get('inventory'), fields.get('group_name')];
  if (pendingInput && scope.some((value, i) => pendingInput.scope[i] !== value)) pendingInput = undefined;
  const answering = pendingInput && (pendingInput.kindDraft
    ? request.length <= 40 && !request.includes('\n')
    : /^(?:task\s*\d|(?:작업\s*)?\d+번)/i.test(request));
  if (!answering) pendingInput = undefined;
  cancelDraft();
  const previous = snapshotDraft();
  const append = !answering && request.match(/^마지막에\s+(.+?)\s*추가(?:해\s*줘|해\s*주세요)?[.!]?$/);
  message('나', request);
  if (!answering && blocks.length) {
    try {
      const next = editBuilderDraft(blocks, request);
      if (next) {
        recordChange(previous);
        blocks = next;
        render();
        updateDraft();
        message('AI', '지정한 항목을 수정했습니다. 변경 전 YAML과 비교해 주세요.');
        return;
      }
    } catch (error) {
      message('AI', error.message);
      updateDraft();
      return;
    }
  }
  let selectAnswer = false;
  aiStart.disabled = create.disabled = method.disabled = search.disabled = library.disabled = palette.inert = list.inert = moduleDoc.inert = true;
  historyButtons();
  aiRequest.readOnly = form.elements.title.readOnly = form.elements.group_name.readOnly = true;
  form.elements.inventory.disabled = true;
  status.textContent = '로컬 LLM이 조립 순서를 고르는 중…';
  try {
    const csrf = document.cookie.split('; ').find(entry => entry.startsWith('kiki_csrf_token='))?.split('=')[1] || '';
    const response = await fetch('/api/jobs/builder/plan', {
      method: 'POST',
      headers: {'Content-Type': 'application/json', 'X-CSRF-Token': csrf},
      body: JSON.stringify({
        title: scope[0], inventory: scope[1], group: scope[2],
        request: answering ? pendingInput.request : append ? append[1] : request,
        answer: answering ? request : undefined,
        kind_draft: answering ? pendingInput.kindDraft : undefined,
      }),
    });
    const plan = await response.json();
    if (plan.needs_input === 'paths' || plan.needs_input === 'kind') {
      if (plan.pending_request) {
        pendingInput = {scope, request: plan.pending_request, original: answering ? pendingInput.original : request, kindDraft: plan.kind_draft};
        selectAnswer = true;
      }
      link.hidden = true;
      message('AI', plan.detail);
      status.textContent = '';
      if (selectAnswer) {
        aiRequest.value = '';
        aiRequest.placeholder = plan.needs_input === 'kind' ? '확인할 종류만 입력하세요.' : '작업 번호와 경로를 입력하세요. 여러 답변은 쉼표로 구분할 수 있습니다.';
      }
      aiRequest.focus();
      return;
    }
    if (plan.draft_expired) {
      aiRequest.value = pendingInput.original;
      aiRequest.placeholder = initialPlaceholder;
      pendingInput = undefined;
    }
    if (!response.ok) throw new Error(plan.detail || 'AI 조립 요청에 실패했습니다.');
    if (answering) aiRequest.value = pendingInput.original;
    aiRequest.placeholder = initialPlaceholder;
    pendingInput = undefined;
    link.hidden = true;
    if (append && previous.blocks.length) {
      plan.blocks = previous.blocks.concat(plan.blocks);
      const combined = await fetch('/api/jobs/builder/preview', {
        method: 'POST', headers: {'Content-Type':'application/json','X-CSRF-Token':csrf},
        body: JSON.stringify({title:scope[0],inventory:scope[1],group:scope[2],blocks:plan.blocks})
      });
      const result = await combined.json();
      if (!combined.ok) throw Error(result.detail);
      plan.yaml = result.yaml;
    }
    recordChange(previous);
    await showPlan(plan);
    message('AI', '모듈 ' + plan.blocks.length + '개를 조립했습니다. YAML 미리보기를 확인해 주세요.');
    status.textContent = plan.repair_attempts === 2
      ? 'AI 조립 완료 · 반복된 옵션 오류를 러너 문서 기준으로 함께 보정했습니다. 확인 후 YAML을 등록하세요.'
      : plan.regenerated
      ? 'AI 조립 완료 · Role 또는 옵션 오류를 감지해 재생성했습니다. 확인 후 YAML을 등록하세요.'
      : 'AI 조립 완료 · 확인 후 YAML 생성 버튼으로 작업을 등록하세요.';
  } catch (error) {
    status.textContent = error.message;
  } finally {
    aiCursor.hidden = true;
    aiStart.disabled = create.disabled = method.disabled = search.disabled = library.disabled = palette.inert = list.inert = moduleDoc.inert = false;
    historyButtons();
    aiRequest.readOnly = form.elements.title.readOnly = form.elements.group_name.readOnly = false;
    form.elements.inventory.disabled = false;
    if (selectAnswer) aiRequest.select();
  }
});
function draggableModule(id) {
  const preset = modules.find(module => module[0] === id);
  return preset || (discovered.get(id)?.supported ? [id, id, ''] : undefined);
}

function renderFindOptions(block, index) {
  const input = document.createElement('textarea');
  input.rows = 3;
  input.setAttribute('aria-label', `모듈 옵션 ${index + 1}`);
  input.placeholder = '{"paths":["/etc"],"file_type":"file","recurse":false}';
  input.value = JSON.stringify(block.options || {}, null, 2);
  input.oninput = () => {
    try {
      const options = JSON.parse(input.value);
      if (!options || typeof options !== 'object' || Array.isArray(options)) throw Error();
      block.options = options;
      input.setCustomValidity('');
    } catch {
      input.setCustomValidity('옵션을 JSON 객체로 입력하세요.');
    }
  };
  const editor = document.createElement('div');
  editor.className = 'find-editor';
  const fields = document.createElement('div');
  const advanced = document.createElement('details');
  const summary = document.createElement('summary');
  summary.textContent = '고급 JSON 편집';
  advanced.append(summary, input);
  editor.append(fields, advanced);

  function updateFields() {
    fields.replaceChildren();
    const options = block.options || {};
    const paths = options.paths;
    const path = document.createElement('input');
    path.placeholder = '디렉터리 경로 (쉼표로 구분)';
    path.setAttribute('aria-label', '조회 경로 ' + (index + 1));
    path.value = Array.isArray(paths) ? paths.join(', ') : paths || '';
    path.oninput = () => {
      options.paths = path.value.split(',').map(value => value.trim()).filter(Boolean);
      syncJSON();
    };
    fields.append(path);
    function syncJSON() {
      block.options = options;
      input.value = JSON.stringify(options, null, 2);
    }
    for (const [key, label, choices] of [
      ['file_type', '조회 유형', [['file','일반 파일'], ['directory','디렉터리'], ['link','심볼릭 링크'], ['any','전체']]],
      ['recurse', '재귀 탐색', [[true,'사용'],[false,'사용 안 함']]],
      ['follow', '링크 추적', [[true,'사용'],[false,'사용 안 함']]],
    ]) {
      const row = document.createElement('label');
      row.textContent = label;
      const select = document.createElement('select');
      select.add(new Option('기본값', ''));
      for (const [value, text] of choices) select.add(new Option(text, String(value)));
      select.value = String(options[key] ?? '');
      select.oninput = () => {
        if (select.value === '') delete options[key];
        else options[key] = choices.find(([value]) => String(value) === select.value)[0];
        syncJSON();
      };
      row.append(select);
      fields.append(row);
    }
  }
  input.addEventListener('input', () => {
    fields.inert = !input.validity.valid;
    if (!fields.inert) updateFields();
  });
  updateFields();
  return editor;

}

function nestedOption(options, key, spec, label, prefix, index, block, name) {
  const group = document.createElement('fieldset');
  group.className = 'runner-options nested-option';
  const legend = document.createElement('legend');
  legend.textContent = label.textContent;
  legend.title = label.title;
  const many = spec.type === 'list';
  const path = prefix + key;
  const schema = spec.suboptions;
  const fixed = schema && Object.keys(schema).length;
  const items = many ? options[key] || [] : options[key] ? [options[key]] : [];
  if (spec.required && !items.length) items.push({});
  function draw() {
    group.replaceChildren(legend);
    if (items.length) options[key] = many ? items : items[0];
    else delete options[key];
    items.forEach((item, pos) => {
      const row = document.createElement('div');
      row.className = 'runner-options';
      const id = path + (many ? '[' + (pos+1) + ']' : '');
      if (fixed) renderFields(row, schema, item, id + '.', index, block, name);
      else renderPairs(row, item, id + ' ' + (index+1));
      if (!spec.required || items.length > 1) {
        row.append(button(id + ' 삭제', () => { items.splice(pos,1); draw(); updateDraft(); }));
      }
      group.append(row);
    });
    if (many || !items.length) group.append(button(path + ' 추가', () => {
      items.push({}); draw(); updateDraft();
    }));
  }
  draw();
  return group;
}

function renderPairs(row, item, id) {
  const pairs = document.createElement('div');
  pairs.className = 'runner-options';
  const fields = [];
  function sync() {
    for (const key of Object.keys(item)) delete item[key];
    const seen = new Set();
    for (const [key,value] of fields) {
      const k = key.value.trim();
      const invalid = !k || seen.has(k) || ['__proto__','constructor','prototype'].includes(k);
      key.setCustomValidity(invalid ? '중복되지 않는 키를 입력하세요.' : '');
      if (!invalid) item[k] = value.value;
      seen.add(k);
    }
  }
  function addPair(k='',v='') {
    const line = document.createElement('div');
    line.className = 'runner-pair';
    const key = document.createElement('input'), value = document.createElement('input');
    const pair = [key,value];
    fields.push(pair);
    key.value = k;
    value.value = v;
    key.placeholder = '키';
    value.placeholder = '값';
    for (const input of pair) {
      input.required = true;
      input.setAttribute('aria-label', id + ' ' + input.placeholder);
      input.oninput = sync;
    }
    line.append(key,value,button('−', () => {
      if (fields.length === 1) { key.value = ''; value.value = ''; }
      else { fields.splice(fields.indexOf(pair),1); line.remove(); }
      sync(); updateDraft();
    }));
    line.lastChild.setAttribute('aria-label', id + ' 항목 삭제');
    pairs.append(line);
  }
  for (const [k,v] of Object.entries(item)) addPair(k,v);
  if (!fields.length) addPair();
  row.append(pairs,button('키와 값 추가', () => addPair()));
}

function renderFields(panel, schema, options, prefix, index, block, name) {
    const entries = Object.entries(schema || {}).sort((a,b) => Number(!!b[1].required) - Number(!!a[1].required));
    if (!entries.length) panel.textContent = '러너 문서에 정의된 옵션이 없습니다.';
    for (const [key, spec] of entries) {
      if (key === 'mount_binary') continue;
      const label = document.createElement('label');
      const kind = spec.type || 'str';
      const list = kind === 'list';
      const type = list ? kind + '<' + spec.elements + '>' : kind;
      label.textContent = key + (spec.required ? ' · 필수' : '') + '  (' + type + ')';
      label.title = (spec.description || []).join(' ');
      const choices = kind === 'bool' ? [true,false] : spec.choices || [];
      const structured = kind === 'dict' || (list && spec.elements === 'dict');
      if (structured) {
        panel.append(nestedOption(options, key, spec, label, prefix, index, block, name));
        continue;
      }
      const control = document.createElement(choices.length ? 'select' : 'input');
      control.required = !!spec.required;
      control.setAttribute('aria-label', prefix + key + ' ' + (index + 1));
      const primary = !prefix && (key === 'path' || key === 'unitname');
      const value = options[key] ?? (primary ? block.value : '');
      if (choices.length) {
        control.multiple = list;
        if (!list) control.add(new Option(spec.required ? '선택하세요' : '기본값', ''));
        for (const choice of choices) {
          const text = kind === 'bool' ? (choice ? '사용' : '사용 안 함') : String(choice);
          const selected = list ? (value || []).includes(choice) : value === choice;
          control.add(new Option(text, String(choice), false, selected));
        }
      } else {
        if (kind === 'int' || kind === 'float') {
          control.type = 'number';
          control.step = kind === 'int' ? '1' : 'any';
        }
        if (key === 'path' && name === 'ansible.builtin.stat') control.pattern = '/.*';
        control.placeholder = list ? '쉼표로 구분' : kind === 'path' ? '절대 경로' : '기본값';
        control.value = Array.isArray(value) ? value.join(', ') : value ?? '';
        if (/password|secret|token|api_key/i.test(key)) control.type = 'password';
      }
      control.oninput = () => {
        
        if (primary) block.value = '';
        const raw = control.value.trim();
        control.setCustomValidity('');
        if (!raw) delete options[key];
        else if (control.multiple) options[key] = Array.from(control.selectedOptions, opt => choices[opt.index]);
        else if (choices.length) options[key] = choices[control.selectedIndex - 1];
        else if (list) {
          const items = raw.split(',').map(item => item.trim()).filter(Boolean);
          if (spec.elements === 'int' && !items.every(item => /^-?[0-9]+$/.test(item))) {
            control.setCustomValidity('정수 목록을 입력하세요.');
          } else options[key] = spec.elements === 'int' ? items.map(Number) : items;
        }
        else if (control.type === 'number') options[key] = control.valueAsNumber;
        else options[key] = raw;
      };
      label.append(control);
      panel.append(label);
    }
}

const moduleForms = new Map();
function renderModuleFields(block, index, fallback) {
  if (block.module === 'ansible.builtin.find') return renderFindOptions(block, index);
  const name = block.module === 'stat' ? 'ansible.builtin.stat' : block.module;
  if (!name.includes('.')) return fallback;
  const panel = document.createElement('div');
  panel.className = 'runner-options';
  panel.textContent = '러너 문서 확인 중…';
  if (!moduleForms.has(name)) {
    moduleForms.set(name, catalogDetails.has(name) ? Promise.resolve(catalogDetails.get(name)) : getCatalog(name));
  }
  moduleForms.get(name).then(doc => {
    if (!panel.isConnected) return;
    catalogDetails.set(name, doc);
    panel.replaceChildren();
    renderFields(panel, doc.options, block.options ??= {}, '', index, block, name);
  }).catch(error => {
    moduleForms.delete(name);
    panel.replaceChildren(error.message, fallback);
  });
  return panel;
}

function render(){list.replaceChildren();if(!blocks.length){list.textContent='여기에 모듈을 놓거나 왼쪽에서 선택하세요.';return}blocks.forEach((b,i)=>{const row=document.createElement('div');row.className='builder-block';row.draggable=true;row.addEventListener('dragstart',e=>e.dataTransfer.setData('application/kiki-index',String(i)));row.addEventListener('dragover',e=>e.preventDefault());row.addEventListener('drop',e=>{e.preventDefault();e.stopPropagation();const idx=e.dataTransfer.getData('application/kiki-index');if(idx!==''){const [v]=blocks.splice(Number(idx),1);blocks.splice(i,0,v);render()}else{const m=draggableModule(e.dataTransfer.getData('application/kiki-module'));if(m){blocks.splice(i,0,{module:m[0],role:'',value:m[2] ?? ''});render()}}});const title=document.createElement('strong');title.textContent=`${i+1}. ${b.module}`;const role=document.createElement('input');role.placeholder='Role 이름 (선택)';role.setAttribute('aria-label',`Role ${i+1}`);role.value=b.role;role.oninput=()=>b.role=role.value;const value=document.createElement('input');value.placeholder=b.module==='ansible.builtin.stat'?'path (필수)':'모듈 값';value.setAttribute('aria-label',`모듈 값 ${i+1}`);value.value=b.value;value.disabled=b.module==='ansible.builtin.mount_facts'||modules.find(module => module[0] === b.module)?.[2] === null;value.oninput=()=>b.value=value.value;const controls=document.createElement('div');controls.className='button-row';controls.append(button('↑',()=>{if(i>0){[blocks[i-1],blocks[i]]=[blocks[i],blocks[i-1]];render()}}),button('↓',()=>{if(i<blocks.length-1){[blocks[i+1],blocks[i]]=[blocks[i],blocks[i+1]];render()}}),button('삭제',()=>{blocks.splice(i,1);render()}));row.append(title,role,renderModuleFields(b,i,value),controls);list.append(row)})}
list.addEventListener('dragover',e=>e.preventDefault());list.addEventListener('drop',e=>{e.preventDefault();const m=draggableModule(e.dataTransfer.getData('application/kiki-module'));if(m)add(m)});render();document.getElementById('builder-create').addEventListener('click',async e=>{if (!form.reportValidity()) return; if (!blocks.length) { status.textContent='모듈을 하나 이상 추가하세요.'; return; } const f=new FormData(form);e.currentTarget.disabled=true;status.textContent='YAML 생성 및 문법 검사 중…';link.hidden=true;try{const csrf=document.cookie.split('; ').find(x=>x.startsWith('kiki_csrf_token='))?.split('=')[1]||'';const r=await fetch('/api/jobs/builder',{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':csrf},body:JSON.stringify({title:f.get('title'),inventory:f.get('inventory'),group:f.get('group_name'),blocks})});const data=await r.json();if(!r.ok)throw Error(JSON.stringify(data.detail||data));status.textContent='생성 완료 · '+data.job_id;link.href='/jobs/'+data.job_id;link.hidden=false;document.getElementById('result-box').textContent=data.generated_yaml;if(typeof loadArtifactDiagram==='function')loadArtifactDiagram(data.job_id)}catch(err){status.textContent=String(err)}finally{document.getElementById('builder-create').disabled=false}})})();
