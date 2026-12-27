(() => {
  const section = document.getElementById("job-template-section");
  const form = document.getElementById("save-job-template");
  const status = document.getElementById("template-status");
  const base = "/api/job-templates";
  const scheduleSection = document.getElementById("job-schedule-section");
  const scheduleForm = document.getElementById("schedule-form");
  const scheduleStatus = document.getElementById("schedule-status");

  async function request(url, options = {}) {
    if(options.method && options.method!=='GET'){
      const csrf=document.cookie.split('; ').find(x=>x.startsWith('kiki_csrf_token='))?.split('=')[1]||'';
      options.headers={...options.headers,'X-CSRF-Token':csrf};
    }
    const response = await fetch(url, options);
    const data = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(data.detail || data.error || "요청 실패");
    return data;
  }

  async function refresh() {
    try {
      const data = await request(base);
      if (section) section.hidden = false;
      if (form) form.hidden = false;
      const body = document.getElementById("template-items");
      if (!body) return;
      if (scheduleForm) {
        scheduleForm.elements.template_id.replaceChildren();
        for (const item of data.items) {
          const option = new Option(item.name, item.id);
          scheduleForm.elements.template_id.add(option);
        }
        scheduleForm.querySelector("button").disabled = !data.items.length;
        await refreshSchedules();
      }
      body.replaceChildren();
      if (!data.items.length) {
        const cell = body.insertRow().insertCell();
        cell.colSpan = 4;
        cell.textContent = "저장된 템플릿이 없습니다.";
      }
      for (const item of data.items) {
        const row = body.insertRow();
        for (const key of ["name", "inventory", "group_name"]) row.insertCell().textContent = item[key];
        const actions = row.insertCell();
        const launch = document.createElement("button");
        launch.textContent = "작업 만들기";
        launch.type = "button";
        launch.onclick = async () => {
          launch.disabled = true;
          try {
            const job = await request(base + "/" + encodeURIComponent(item.id) + "/launch", { method: "POST" });
            location.href = "/jobs/" + encodeURIComponent(job.job_id);
          } catch (error) {
            status.textContent = error.message;
            launch.disabled = false;
          }
        };
        actions.appendChild(launch);
        const remove = document.createElement("button");
        remove.type = "button";
        remove.className = "secondary";
        remove.textContent = "삭제";
        remove.onclick = async () => {
          if (!confirm("템플릿과 연결된 예약을 삭제하시겠습니까?")) return;
          try {
            await request(base + "/" + encodeURIComponent(item.id), {method: "DELETE"});
            await refresh();
          } catch (error) { status.textContent = error.message; }
        };
        actions.appendChild(remove);
      }
    } catch (error) {
      if (section && !section.hidden) status.textContent = error.message;
    }
  }

  const calendar=document.getElementById('schedule-calendar');
  let refreshCalendar=()=>{};
  if(calendar){
    const zone=document.getElementById('cal-zone');
    const grid=document.getElementById('cal-days');
    const agenda=document.getElementById('cal-agenda');
    const title=document.getElementById('cal-month');
    const local=Intl.DateTimeFormat().resolvedOptions().timeZone;
    for(const value of new Set([local,'Asia/Seoul','UTC']))zone.add(new Option(value,value));
    const today=()=>new Intl.DateTimeFormat('sv-SE',{timeZone:zone.value}).format(new Date());
    let selected=today(),month=selected.slice(0,7),days={},seq=0,signature='';
    function choose(date){
      selected=date;
      for(const cell of grid.querySelectorAll('button'))cell.setAttribute('aria-pressed',String(date===cell.dataset.date));
      const rows=days[date]||[];
      agenda.replaceChildren();
      const head=document.createElement('strong');
      head.textContent=date+' · '+(rows.length?rows.length+'개 예약':'예약 없음');
      agenda.append(head);
      for(const item of rows.slice().sort((a,b)=>Date.parse(a.first)-Date.parse(b.first))){
        const line=document.createElement('p');
        const time=s=>s.slice(11,16)+' '+(s.endsWith('Z')?'UTC':s.slice(-6));
        line.textContent=time(item.first)+(item.count>1?' – '+time(item.last)+' · '+item.count+'회':'')+' · '+item.name;
        agenda.append(line);
      }
    }
    refreshCalendar=async(force=false)=>{
      if(!calendar.open)return;
      const id=++seq;
      const [year,m]=month.split('-').map(Number);
      title.textContent=year+'년 '+m+'월';
      if(force){grid.replaceChildren();agenda.textContent='예약 확인 중…';}
      try{
        const data=await request('/api/job-schedules?'+new URLSearchParams({month,timezone:zone.value}));
        if(id!==seq)return;
        const key=JSON.stringify([month,zone.value,today(),data]);
        if(!force&&signature===key)return;
        signature=key;days=data;
        grid.replaceChildren();
        for(const label of '일월화수목금토'){
          const el=document.createElement('span');el.textContent=label;grid.append(el);
        }
        for(let day=1;day<=new Date(Date.UTC(year,m,0)).getUTCDate();day++){
          const date=month+'-'+String(day).padStart(2,'0');
          const count=(days[date]||[]).reduce((n,row)=>n+row.count,0);
          const cell=document.createElement('button');
          cell.type='button';cell.dataset.date=date;cell.textContent=day;
          cell.setAttribute('aria-label',date+' 예약 '+count+'회');
          if(day===1)cell.style.gridColumnStart=String(new Date(Date.UTC(year,m-1,1)).getUTCDay()+1);
          if(date===today())cell.setAttribute('aria-current','date');
          const badge=document.createElement('small');badge.textContent=count?count+'회':'';
          cell.append(badge);cell.onclick=()=>choose(date);grid.append(cell);
        }
        choose(selected);
      }catch(error){if(id===seq){signature='';grid.replaceChildren();agenda.textContent=error.message;}}
    };
    for(const button of calendar.querySelectorAll('[data-step]'))button.onclick=()=>{
      const step=Number(button.dataset.step);
      const date=new Date(month+'-01T00:00:00Z');
      date.setUTCMonth(date.getUTCMonth()+step);
      selected=step?date.toISOString().slice(0,10):today();
      month=selected.slice(0,7);
      refreshCalendar(true);
    };
    zone.onchange=()=>refreshCalendar(true);
    calendar.ontoggle=()=>refreshCalendar(true);
  }

  async function refreshSchedules() {
    if (!scheduleSection) return;
    try {
      const result = await request("/api/job-schedules");
      refreshCalendar();
      scheduleSection.hidden = false;
      let health=document.getElementById('scheduler-health');
      if(!health){
        health=document.createElement('p');
        health.id='scheduler-health';
        scheduleForm.before(health);
      }
      health.textContent=result.scheduler_active?'스케줄러 정상 · 최근 30초 이내 응답':'스케줄러 응답 대기 · 최근 30초 동안 응답 없음';
      const body = document.getElementById("schedule-items");
      body.replaceChildren();
      if (!result.items.length) {
        const cell = body.insertRow().insertCell();
        cell.colSpan = 5;
        cell.textContent = "등록된 예약 작업이 없습니다.";
      }
      for (const item of result.items) {
        const row = body.insertRow();
        row.insertCell().textContent = item.name;
        row.insertCell().textContent = new Date(item.next_run).toLocaleString() + (item.cron ? ' · '+item.cron+' ('+item.timezone+')' : '');
        const complete=!item.enabled&&!!item.last_job_id&&!item.interval_seconds&&!item.cron;
        row.insertCell().textContent = item.last_error || (item.enabled ? "예약 중" : complete?"생성 완료":"일시 중지");
        const last = row.insertCell();
        if (item.last_job_id) {
          const link = document.createElement("a");
          link.href = "/jobs/" + encodeURIComponent(item.last_job_id);
          link.textContent = item.last_job_id;
          last.appendChild(link);
        } else last.textContent = "—";
        const remove = document.createElement("button");
        remove.type = "button";
        remove.className = "secondary";
        remove.textContent = "예약 삭제";
        remove.onclick = async () => {
          if (!confirm("이 예약을 삭제하시겠습니까?")) return;
          try {
            await request("/api/job-schedules/" + encodeURIComponent(item.id), {method: "DELETE"});
            await refreshSchedules();
          } catch (error) { scheduleStatus.textContent = error.message; }
        };
        const controls=row.insertCell();
        if(!complete){
          const toggle=document.createElement('button');
          toggle.type='button';
          toggle.className='secondary';
          toggle.textContent=item.enabled?'일시 중지':'재개';
          toggle.onclick=async()=>{
            toggle.disabled=true;
            try{
              await request('/api/job-schedules/'+encodeURIComponent(item.id),{method:'PATCH',headers:{'Content-Type':'application/json'},body:JSON.stringify({enabled:!item.enabled})});
              await refreshSchedules();
            }catch(error){scheduleStatus.textContent=error.message;}
            finally{toggle.disabled=false;}
          };
          controls.append(toggle);
        }
        controls.append(remove);
      }
    } catch (error) {
      if (!scheduleSection.hidden) scheduleStatus.textContent = error.message;
    }
  }

  if (scheduleForm?.elements.cron) scheduleForm.elements.cron.oninput = () => {
    scheduleForm.elements.interval_seconds.disabled = !!scheduleForm.elements.cron.value.trim();
  };
  if (scheduleForm) scheduleForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const button = scheduleForm.querySelector("button");
    button.disabled = true;
    try {
      await request("/api/job-schedules", {
        method: "POST", headers: {"Content-Type":"application/json"},
        body: JSON.stringify({
          template_id: scheduleForm.elements.template_id.value,
          next_run: new Date(scheduleForm.elements.next_run.value).toISOString(),
          interval_seconds: scheduleForm.elements.interval_seconds.disabled ? 0 : Number(scheduleForm.elements.interval_seconds.value),
          cron: scheduleForm.elements.cron?.value.trim() || '',
          timezone: Intl.DateTimeFormat().resolvedOptions().timeZone
        })
      });
      scheduleStatus.textContent = "예약을 등록했습니다.";
      await refreshSchedules();
    } catch (error) { scheduleStatus.textContent = error.message; }
    finally { button.disabled = false; }
  });

  if (form) form.addEventListener("submit", async (event) => {
    event.preventDefault();
    const button = form.querySelector("button");
    button.disabled = true;
    try {
      await request(base, {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name: form.elements.name.value, job_id: form.dataset.jobId })
      });
      status.textContent = "템플릿을 저장했습니다.";
    } catch (error) {
      status.textContent = error.message;
    } finally {
      button.disabled = false;
    }
  });
  if (section || form) refresh();
  if(scheduleSection)setInterval(()=>{
    if(!document.hidden&&!scheduleSection.contains(document.activeElement))refreshSchedules();
  },10000);
})();
