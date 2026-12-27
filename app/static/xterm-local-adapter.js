(function () {
  if (window.Terminal) return;

  window.Terminal = class LocalTerminalAdapter {
    constructor(options = {}) {
      this.options = options;
      this.element = document.createElement("pre");
      this.element.className = "terminal-fallback terminal-adapter";
    }

    open(container) {
      container.innerHTML = "";
      container.appendChild(this.element);
    }

    writeln(line = "") {
      this.element.textContent += `${line}\n`;
      this.element.scrollTop = this.element.scrollHeight;
    }

    clear() {
      this.element.textContent = "";
    }
  };
})();
