import os
import shlex
import shutil
import subprocess
from pathlib import Path

from app.core.config import get_settings


class AnsibleCommand:
    def __init__(self) -> None:
        self.settings = get_settings()

    @property
    def uses_wsl(self) -> bool:
        mode = self.settings.ansible_execution_mode.strip().lower()
        if mode == "wsl":
            return True
        if mode == "native":
            return False
        return os.name == "nt" and shutil.which(self.settings.ansible_playbook_bin) is None and shutil.which("wsl.exe") is not None

    def playbook(self, args: list[str]) -> list[str]:
        if not self.uses_wsl:
            return [self.settings.ansible_playbook_bin, *args]
        return ["wsl.exe", "-d", self.settings.ansible_wsl_distro, "--", self.settings.ansible_playbook_bin, *args]

    def lint(self, args: list[str]) -> list[str]:
        if not self.uses_wsl:
            return [self.settings.ansible_lint_bin, *args]
        return ["wsl.exe", "-d", self.settings.ansible_wsl_distro, "--", self.settings.ansible_lint_bin, *args]

    def command_available(self, executable: str) -> bool:
        if not self.uses_wsl:
            return shutil.which(executable) is not None
        try:
            proc = subprocess.run(
                ["wsl.exe", "-d", self.settings.ansible_wsl_distro, "--", "sh", "-lc", f"command -v {shlex.quote(executable)}"],
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                cwd=self.subprocess_cwd(),
                timeout=5,
                check=False,
            )
        except (FileNotFoundError, subprocess.TimeoutExpired):
            return False
        return proc.returncode == 0

    def subprocess_cwd(self) -> str | None:
        if self.uses_wsl and os.name == "nt":
            return str(Path.home())
        return None

    def path_arg(self, path: Path | str) -> str:
        resolved = Path(path).resolve()
        if not self.uses_wsl:
            return str(resolved)
        return self._windows_path_to_wsl(resolved)

    def command_not_found_message(self, command_name: str = "ansible-playbook") -> str:
        if self.uses_wsl:
            return (
                f"{command_name} command not found via WSL distro "
                f"{self.settings.ansible_wsl_distro}. Install ansible-core in that distro."
            )
        return f"{command_name} command not found. ansible-core installation is required."

    @staticmethod
    def _windows_path_to_wsl(path: Path) -> str:
        drive = path.drive.rstrip(":").lower()
        if not drive:
            return path.as_posix()
        rootless = path.relative_to(path.anchor).as_posix()
        return f"/mnt/{drive}/{rootless}"
