(() => {
  const root = document.getElementById('builder-galaxy');
  if (!root) return;
  const query = document.getElementById('builder-galaxy-query');
  const search = document.getElementById('builder-galaxy-search');
  const status = document.getElementById('builder-galaxy-status');
  const results = document.getElementById('builder-galaxy-results');
  const moduleSection = document.getElementById('builder-galaxy-modules');
  const filter = document.getElementById('builder-galaxy-filter');
  const options = document.getElementById('builder-galaxy-options');
  const list = document.getElementById('builder-galaxy-list');
  let collection;
  let sequence = 0;

  function append(parent, tag, value) {
    const element = document.createElement(tag);
    element.textContent = value;
    parent.append(element);
    return element;
  }

  function action(parent, label, callback) {
    const button = append(parent, 'button', label);
    button.type = 'button';
    button.className = 'builder-module';
    button.addEventListener('click', callback);
  }

  async function request(params) {
    const response = await fetch('/api/builder/galaxy?' + new URLSearchParams(params));
    const data = await response.json();
    if (!response.ok) throw new Error(data.detail || 'Galaxy에 연결할 수 없습니다.');
    return data;
  }

  function showModule(module) {
    options.replaceChildren();
    append(options, 'h4', module.name);
    append(options, 'p', (module.description || []).join(' ') || module.summary || '공개 설명 없음');
    append(options, 'p', '러너 모듈 · ' + (collection.installation_known
      ? (module.installed ? '설치됨' : '미설치') : '확인 불가'));
    append(options, 'p', module.required.length ? '필수 옵션' : (module.summary ? '필수 옵션 없음' : '옵션 문서 없음'));
    for (const option of module.required) {
      append(options, 'p', option.name + ' (' + (option.type || '값') + ') · ' + (option.description || []).join(' '));
    }
    if (module.builder_supported) {
      action(options, '조립 목록에 추가', () => {
        root.dispatchEvent(new CustomEvent('builder:galaxy-module', {detail: module.name}));
      });
    }
  }

  function showModules() {
    const term = filter.value.trim().toLowerCase();
    const matches = collection.modules.filter(module => [module.name, module.summary].some(value => value.toLowerCase().includes(term)));
    list.replaceChildren();
    append(list, 'p', `모듈 ${matches.length}개 · ${Math.min(40, matches.length)}개 표시`);
    for (const module of matches.slice(0, 40)) {
      action(list, module.name, () => showModule(module));
    }
    if (matches.length === 1) showModule(matches[0]);
    else options.replaceChildren();
  }

  async function openCollection(name, version, moduleTerm) {
    const token = ++sequence;
    moduleSection.hidden = true;
    status.textContent = 'Galaxy 공개 모듈 문서를 읽는 중…';
    try {
      const data = await request({collection: name, version});
      if (token !== sequence) return;
      collection = data;
      const versions = data.versions_known ? (data.installed_versions.join(', ') || '미설치') : '확인 불가';
      status.textContent = `${name} · Galaxy ${data.version} · 러너 컬렉션 ${versions}`;
      filter.value = moduleTerm;
      moduleSection.hidden = false;
      showModules();
    } catch (error) {
      if (token === sequence) status.textContent = error.message;
    }
  }

  async function searchCollections() {
    const term = query.value.trim();
    const token = ++sequence;
    results.replaceChildren();
    moduleSection.hidden = true;
    status.textContent = 'Galaxy 공개 컬렉션 검색 중…';
    try {
      const rows = await request({q: term});
      if (token !== sequence) return;
      status.textContent = rows.length ? `컬렉션 ${rows.length}개 표시` : '검색된 컬렉션이 없습니다.';
      const moduleTerm = term.split('.').length === 3 ? term : '';
      for (const row of rows) {
        const name = row.namespace + '.' + row.name;
        action(results, name + ' · ' + row.version, () => openCollection(name, row.version, moduleTerm));
      }
      if (moduleTerm && rows.length === 1) {
        const row = rows[0];
        await openCollection(row.namespace + '.' + row.name, row.version, moduleTerm);
      }
    } catch (error) {
      if (token === sequence) status.textContent = error.message;
    }
  }

  search.addEventListener('click', searchCollections);
  for (const input of [query, filter]) {
    input.addEventListener('keydown', event => {
      if (event.key !== 'Enter') return;
      event.preventDefault();
      if (input === query) searchCollections();
    });
  }
  filter.addEventListener('input', () => { if (collection) showModules(); });
})();
