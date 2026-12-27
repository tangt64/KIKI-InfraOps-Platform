(() => {
  const panel=document.getElementById('webhook-panel');
  const state=document.getElementById('webhook-state');
  const button=document.getElementById('webhook-refresh');
  async function refresh(){
    button.disabled=true;
    try{
      const response=await fetch('/api/settings/webhook',{cache:'no-store'});
      if(response.status===401||response.status===403){panel.hidden=true;return;}
      if(!response.ok)throw Error();
      const data=await response.json();
      if(data.channels?.length){
        panel.hidden=false;
        state.replaceChildren(...data.channels.map(c=>{
          const line=document.createElement('span');
          line.style.display='block';
          line.textContent=c.name+' · '+(c.valid?'':'주소 오류로 중지 · ')+
            '전송 완료 '+c.delivered+'건 · 대기 '+c.pending+'건 · 재시도 소진 '+c.failed+'건';
          return line;
        }));
        return;
      }
      state.textContent=!data.configured?'알림 꺼짐 · 서버에 HTTPS 웹훅 또는 SMTP를 설정하세요.':
        !data.valid?'웹훅 주소를 확인하세요. 전송이 중지됐습니다.':
        '웹훅 전송 완료 '+data.delivered+'건 · 대기 '+data.pending+'건 · 재시도 소진 '+data.failed+'건';
    }catch{state.textContent='전송 상태를 조회할 수 없습니다.';}
    finally{button.disabled=false;}
    panel.hidden=false;
  }
  button.onclick=refresh;
  refresh();
})();
