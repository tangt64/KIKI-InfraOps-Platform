// Local edits never forward existing task data to a language model.
function editBuilderDraft(source, text) {
  const draft = structuredClone(source);
  const command = text.trim().replace(/(첫|두|세|네|다섯)\s*번째/g, (_, n) =>
    (['첫','두','세','네','다섯'].indexOf(n)+1)+'번');
  const match = command.match(/^(?:(\d+)번\s*(?:작업|태스크|task)(?:의|에서)?\s*)?(?:(\d+)번\s*(항목|행|작업|태스크|task|경로))?(?:만|을|를|의)?\s*(.*)$/i);
  if (!match || (!match[1] && !match[2])) return null;
  const [,parent,number,unit,action] = match;
  const nested = /항목|행|경로/.test(unit);
  let list = draft;
  if (nested) {
    if (!parent && draft.length !== 1) throw Error('몇 번 작업의 항목인지 지정해 주세요.');
    const options = draft[Number(parent || 1)-1]?.options || {};
    const lists = Object.values(options).filter(v => Array.isArray(v) && v.length && v.every(x => x && typeof x === 'object'));
    if (lists.length !== 1) throw Error('반복 목록을 하나로 특정할 수 없습니다. 조립 화면에서 항목을 선택하세요.');
    list = lists[0];
  } else if (parent && number) throw Error('작업 번호는 하나만 지정하세요.');
  const i = Number(number || parent)-1;
  if (!list[i]) throw Error('지정한 번호가 목록에 없습니다.');
  const op = action.match(/^(삭제|제거|복제|복사)(?:해\s*줘|해\s*주세요|해)?[.!]?$/);
  if (op) {
    if (/삭제|제거/.test(op[1])) {
      if (list.length===1) throw Error('마지막 항목은 조립 화면에서 직접 삭제하세요.');
      list.splice(i,1);
    } else list.splice(i+1,0,structuredClone(list[i]));
    return draft;
  }
  const change = action.match(/^(?:경로(?:를|만)?\s*)?(\/[^\s{}]+?)(?:으?로)\s*(?:변경|수정|바꿔)(?:해)?\s*(?:줘|주세요)?[.!]?$/);
  if (!change) throw Error('삭제, 복제 또는 경로 변경을 지정해 주세요.');
  const path = change[1];
  const target = list[i];
  if (nested && typeof target.path==='string') {
    target.path = path;
    if (draft[Number(parent||1)-1].module==='kiki.formtest.path_info') target.name=path.split('/').pop();
  } else if (!nested && ['stat','ansible.builtin.stat','find'].includes(target.module)) {
    if (target.options?.path) target.options.path=path;
    else target.value=path;
  } else throw Error('단일 경로가 있는 작업이나 항목을 지정하세요.');
  return draft;
}
if (typeof module !== 'undefined') module.exports = editBuilderDraft;

function builderFileDiff(before,after){
  const left=new Map(before.files.map(f=>[f.path,f.content]));
  const right=new Map(after.files.map(f=>[f.path,f.content]));
  const lines=[];
  for(const [key,label] of [['target','대상'],['commit','Git 커밋']]){
    if(before[key]!==after[key])lines.push(label+' · '+(before[key]||'없음')+' → '+(after[key]||'없음'));
  }
  for(const path of [...new Set([...left.keys(),...right.keys()])].sort()){
    if(left.get(path)===right.get(path))continue;
    lines.push('@@ '+path+' @@');
    const a=left.get(path)?.split('\n')||[], b=right.get(path)?.split('\n')||[];
    // Bound the longest common subsequence matrix for large generated roles.
    if((a.length+1)*(b.length+1)>1000000){
      lines.push('큰 파일 · 변경 전후 전체 표시');
      for(const line of a)lines.push('− '+line);
      for(const line of b)lines.push('+ '+line);
      continue;
    }
    const width=b.length+1, dp=new Uint32Array((a.length+1)*width);
    for(let i=a.length-1;i>=0;i--)for(let j=b.length-1;j>=0;j--){
      const k=i*width+j;
      dp[k]=a[i]===b[j]?1+dp[k+width+1]:Math.max(dp[k+width],dp[k+1]);
    }
    let i=0,j=0;
    while(i<a.length||j<b.length){
      const k=i*width+j;
      if(i<a.length&&j<b.length&&a[i]===b[j]){lines.push('  '+a[i++]);j++;}
      else if(j===b.length||i<a.length&&dp[k+width]>=dp[k+1])lines.push('− '+a[i++]);
      else lines.push('+ '+b[j++]);
    }
  }
  return lines.join('\n')||'변경 사항이 없습니다.';
}
if(typeof module!=='undefined')module.exports.diff=builderFileDiff;
