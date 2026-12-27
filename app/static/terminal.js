const terminalContainer = document.getElementById("xterm-container");
const terminalFallback = document.getElementById("terminal-fallback");
const terminalForm = document.getElementById("terminal-command-form");
const terminalInput = document.getElementById("terminal-command-input");
const terminalConnectButton = document.querySelector("[data-terminal-connect]");
const terminalClearButton = document.querySelector("[data-terminal-clear]");

let terminalSocket = null;
let terminal = null;
let terminalReady = false;

function setTerminalReady(ready) {
  terminalReady = ready;
  const submit = terminalForm?.querySelector('button[type="submit"]');
  if (submit) submit.disabled = !ready;
}

function writeTerminal(line = "") {
  if (terminal) {
    terminal.writeln(line);
    return;
  }
  terminalFallback.hidden = false;
  terminalFallback.textContent += `${line}\n`;
  terminalFallback.scrollTop = terminalFallback.scrollHeight;
}

function initTerminal() {
  if (terminal || !terminalContainer) return;
  if (window.Terminal) {
    terminal = new window.Terminal({
      cursorBlink: true,
      convertEol: true,
      fontFamily: "Cascadia Mono, Consolas, monospace",
      fontSize: 13,
      theme: { background: "#0b1117", foreground: "#e6edf3" },
    });
    terminal.open(terminalContainer);
  } else {
    terminalFallback.hidden = false;
  }
}

function terminalWsUrl() {
  const scheme = window.location.protocol === "https:" ? "wss" : "ws";
  return `${scheme}://${window.location.host}/ws/terminal`;
}

function connectTerminal() {
  initTerminal();
  if (terminalSocket && [WebSocket.OPEN, WebSocket.CONNECTING].includes(terminalSocket.readyState)) {
    writeTerminal(terminalReady ? "[already connected]" : "[연결 확인 중입니다]");
    return;
  }
  setTerminalReady(false);
  const socket = new WebSocket(terminalWsUrl());
  terminalSocket = socket;
  socket.addEventListener("open", () => writeTerminal("[연결됨 · 권한 확인 중]"));
  socket.addEventListener("close", (event) => {
    if (socket !== terminalSocket) return;
    setTerminalReady(false);
    writeTerminal(event.code === 1008 ? "[접근 거부 · 로그인 및 운영자 권한을 확인하세요]" : "[연결 종료 · 연결 버튼으로 다시 연결하세요]");
  });
  socket.addEventListener("error", () => {
    if (socket !== terminalSocket) return;
    setTerminalReady(false);
    writeTerminal("[연결 오류 · 서버와 네트워크 상태를 확인하세요]");
  });
  socket.addEventListener("message", (event) => {
    if (socket !== terminalSocket) return;
    let payload;
    try { payload = JSON.parse(event.data); } catch {
      writeTerminal("[오류] 서버 응답 형식이 올바르지 않습니다.");
      return;
    }
    if (!payload || typeof payload !== 'object') return;
    if (payload.event === "ready") {
      setTerminalReady(true);
      writeTerminal(`KIKI terminal session ${payload.session_id}`);
      writeTerminal("help를 입력하세요.");
    } else if (payload.event === "error") {
      writeTerminal(`[오류] ${payload.message || '명령 처리에 실패했습니다.'}`);
    } else if (payload.event === "stdout") {
      writeTerminal(payload.line || "");
    } else if (payload.event === "command_start") {
      writeTerminal(`$ ${(payload.command || []).join(" ")}`);
    } else if (payload.event === "command_complete") {
      writeTerminal(`[exit ${payload.return_code}] ${payload.summary || ""}`.trim());
    } else if (payload.event === "prompt") {
      writeTerminal("");
    }
  });
}

function sendTerminalCommand(command) {
  if (!terminalReady || !terminalSocket || terminalSocket.readyState !== WebSocket.OPEN) {
    writeTerminal("[전송하지 않음 · 연결과 권한 확인이 완료된 후 다시 전송하세요]");
    return false;
  }
  writeTerminal(`> ${command}`);
  terminalSocket.send(JSON.stringify({ command }));
  return true;
}

terminalConnectButton?.addEventListener("click", connectTerminal);
terminalClearButton?.addEventListener("click", () => {
  if (terminal) terminal.clear();
  if (terminalFallback) terminalFallback.textContent = "";
});

terminalForm?.addEventListener("submit", (event) => {
  event.preventDefault();
  const command = String(terminalInput.value || "").trim();
  if (!command) return;
  if (sendTerminalCommand(command)) terminalInput.value = "";
});

initTerminal();
connectTerminal();
