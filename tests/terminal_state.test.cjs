const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');

test('terminal gates commands on readiness, keeps unsent input, and shows errors', () => {
  const elements = {};
  const element = key => elements[key] ||= {textContent:'', value:'', hidden:false, disabled:false,
    listeners:{}, addEventListener(name, fn){this.listeners[name]=fn;},
    querySelector(){return element('submit');}};
  const sockets = [];
  class Socket {
    static OPEN = 1; static CONNECTING = 0;
    constructor(){this.readyState=0;this.listeners={};this.sent=[];sockets.push(this);}
    addEventListener(name, fn){this.listeners[name]=fn;}
    send(data){this.sent.push(data);}
    emit(name,data){this.listeners[name](data);}
  }
  const context = {document:{getElementById:element,querySelector:element},
    window:{location:{protocol:'http:',host:'localhost'}},WebSocket:Socket};
  vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../app/static/terminal.js'),'utf8'),context);
  const form=element('terminal-command-form'),input=element('terminal-command-input');
  element('[data-terminal-connect]').listeners.click();
  assert.equal(sockets.length,1,'no duplicate socket while connecting');
  input.value='help';form.listeners.submit({preventDefault(){}});
  assert.equal(input.value,'help');assert.equal(sockets[0].sent.length,0);
  assert(element('submit').disabled);
  sockets[0].readyState=1;
  sockets[0].emit('message',{data:JSON.stringify({event:'ready',session_id:'test'})});
  assert(!element('submit').disabled);
  form.listeners.submit({preventDefault(){}});
  assert.equal(input.value,'');assert.equal(sockets[0].sent.length,1);
  sockets[0].emit('message',{data:'bad-json'});
  sockets[0].emit('message',{data:JSON.stringify({event:'error',message:'Operator role is required'})});
  assert.match(element('terminal-fallback').textContent,/Operator role is required/);
  sockets[0].readyState=3;sockets[0].emit('close',{code:1008});
  assert(element('submit').disabled);
  assert.match(element('terminal-fallback').textContent,/접근 거부/);
});
