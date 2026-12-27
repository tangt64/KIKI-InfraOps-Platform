const test = require('node:test');
const assert = require('node:assert/strict');
const edit = require('../app/static/builder-edit.js');
test('revision comparison includes target, roles and removed files',()=>{
  const file=(path,content)=>({path,content});
  const old={target:'lab/a',files:[file('roles/test/tasks/main.yml','a\nb\nc'),file('removed.yml','old')]};
  const next={target:'lab/b',files:[file('roles/test/tasks/main.yml','a\nx\nc'),file('added.yml','new')]};
  const result=edit.diff(old,next);
  for(const text of ['lab/a → lab/b','− old','+ new','  a\n− b\n+ x\n  c','roles/test/tasks/main.yml'])assert.ok(result.includes(text));
  assert.equal(edit.diff(old,old),'변경 사항이 없습니다.');
});
const original = [{module:'kiki.formtest.path_info',options:{paths:[{path:'/etc'},{path:'/tmp'},{path:'/usr/bin'}]}}];
test('middle row removal and scoped changes preserve unrelated values', () => {
  const draft = edit(original, '1번 작업 복제');
  const removed = edit(draft, '2번 작업의 두 번째 항목만 삭제해줘');
  const revised = edit(removed, '2번 작업의 두 번째 경로를 /opt로 변경해줘');
  assert.deepEqual(revised[0],original[0]);
  assert.deepEqual(revised[1].options.paths,[{path:'/etc'},{path:'/opt',name:'opt'}]);
  assert.deepEqual(draft[1],original[0]);
  assert.throws(()=>edit(draft,'두 번째 항목 삭제'));
  assert.throws(()=>edit(draft,'3번 작업 삭제'));
});
