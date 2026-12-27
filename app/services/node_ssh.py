"""One registered target, fixed read-only commands, no persisted credentials."""
from dataclasses import dataclass
from pathlib import Path
import os
import re
import subprocess
import shlex

MONITOR_PROBE = """
import json, os, subprocess
with open('/proc/meminfo') as f:
    mem = {line.split(':')[0]: int(line.split()[1]) for line in f}
disk = subprocess.run(['df','-P','-x','tmpfs','-x','devtmpfs'], capture_output=True, text=True, timeout=5)
units = subprocess.run(['systemctl','--failed','--no-legend','--plain','--no-pager'], capture_output=True, text=True, timeout=5)
if disk.returncode or units.returncode: raise SystemExit('Probe unavailable')
disks = [int(line.split()[-2].rstrip('%')) for line in disk.stdout.splitlines()[1:]]
print(json.dumps({'load':os.getloadavg()[0], 'cpus':os.cpu_count(),
 'memory':round(100*(1-mem['MemAvailable']/mem['MemTotal']),1),
 'disk':max(disks), 'failed_services':units.stdout.splitlines()[:30],
 'failed_count':len(units.stdout.splitlines())}))
"""

import yaml

from app.core.config import get_settings
from app.services.ansible_command import AnsibleCommand
from app.services.log_redactor import redact_sensitive_text


class NodeSSHError(ValueError):
    pass


@dataclass(frozen=True)
class SSHTarget:
    host: str
    port: int
    user: str
    known_hosts: Path | None


class NodeSSHService:
    MAX_BYTES = 1048576

    def __init__(self):
        self.settings = get_settings()
        self.commands = AnsibleCommand()

    def resolve(self, inventory: str, hostname: str) -> SSHTarget:
        if inventory not in self.settings.inventory_list:
            raise NodeSSHError("허용되지 않은 인벤토리입니다.")
        root = Path('inventories').resolve()
        directory = (root / inventory).resolve()
        path = (directory / 'hosts.yml').resolve()
        if root not in path.parents or not path.is_file():
            raise NodeSSHError("인벤토리 파일을 확인하세요.")
        document = yaml.safe_load(path.read_text(encoding='utf-8')) or {}
        matches = []

        def visit(group, inherited):
            variables = {**inherited, **(group.get('vars') or {})}
            if hostname in (group.get('hosts') or {}):
                matches.append({**variables, **(group['hosts'][hostname] or {})})
            for child in (group.get('children') or {}).values():
                visit(child or {}, variables)

        visit(document.get('all') or {}, {})
        if len(matches) != 1:
            raise NodeSSHError("서버가 삭제됐거나 여러 그룹에 중복되어 있습니다. 등록 정보를 확인하세요.")
        variables = matches[0]
        host = str(variables.get('ansible_host') or hostname)
        user = str(variables.get('ansible_user') or '')
        try:
            port = int(variables.get('ansible_port', 22))
        except (TypeError, ValueError):
            raise NodeSSHError("SSH 포트가 올바르지 않습니다.") from None
        if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9.:-]*', host) or not re.fullmatch(r'[A-Za-z0-9_][A-Za-z0-9_.-]*', user) or not 1 <= port <= 65535:
            raise NodeSSHError("SSH 주소·사용자·포트는 템플릿이 아닌 실제 값이어야 합니다.")
        filename = variables.get('kiki_known_hosts_file')
        known_hosts = None
        if filename:
            if not re.fullmatch(r'[A-Za-z0-9_.-]+', str(filename)):
                raise NodeSSHError("호스트 키 파일은 인벤토리 폴더 내 파일명이어야 합니다.")
            known_hosts = (directory / filename).resolve()
            if known_hosts.parent != directory or not known_hosts.is_file():
                raise NodeSSHError("검증된 호스트 키 파일이 없습니다. 관리자에게 등록을 요청하세요.")
        return SSHTarget(host, port, user, known_hosts)

    def execute(self, target: SSHTarget, password: str, *, collect=False, hours=24, lines=300, probe=False) -> str:
        if len(password) > 1024 or any(c in password for c in '\r\n\x00'):
            raise NodeSSHError("지원하지 않는 비밀번호 형식입니다.")
        if not 1 <= hours <= 168 or not 1 <= lines <= 2000:
            raise NodeSSHError("수집 범위가 올바르지 않습니다.")
        # bash pipefail preserves permission failures. head bounds persisted output.
        journal = f'journalctl --system --quiet --no-pager --reverse --since "{int(hours)} hours ago" -n {int(lines)} -o short-iso'
        command = (
            f"timeout 30s bash -o pipefail -c '{journal} | head -c {self.MAX_BYTES}'"
            if collect else
            "timeout 15s sh -c 'command -v journalctl >/dev/null && journalctl --system --quiet --no-pager -n 1 >/dev/null && printf JOURNAL_READ_OK'"
        )
        if probe:
            command = "timeout 20s python3 -c " + shlex.quote(MONITOR_PROBE)
        args = ['ssh', '-F', '/dev/null', '-T', '-o', 'StrictHostKeyChecking=yes',
                '-o', 'ConnectTimeout=10', '-o', 'ConnectionAttempts=1',
                '-o', 'ServerAliveInterval=5', '-o', 'ServerAliveCountMax=2',
                '-o', 'NumberOfPasswordPrompts=1']
        if target.known_hosts:
            key_path = (self.commands._windows_path_to_wsl(target.known_hosts.resolve())
                        if os.name == 'nt' else self.commands.path_arg(target.known_hosts))
            args += ['-o', 'UserKnownHostsFile=' + key_path]
        if password:
            args += ['-o', 'PreferredAuthentications=password', '-o', 'PubkeyAuthentication=no']
            args = ['sshpass', '-d', '0', *args]
        else:
            args += ['-o', 'BatchMode=yes', '-o', 'PreferredAuthentications=publickey']
        args += ['-p', str(target.port), '-l', target.user, target.host, command]
        if os.name == 'nt' or self.commands.uses_wsl:
            args = ['wsl.exe', '-d', self.settings.ansible_wsl_distro, '--', *args]
        try:
            result = subprocess.run(args, input=(password + '\n') if password else '',
                                    capture_output=True, text=True, encoding='utf-8', errors='replace',
                                    timeout=45, cwd=self.commands.subprocess_cwd(), check=False)
        except subprocess.TimeoutExpired:
            raise NodeSSHError("SSH 요청 시간이 초과됐습니다. 연결 상태를 확인하세요.") from None
        except OSError:
            raise NodeSSHError("SSH 실행 도구가 없습니다. 실행 환경의 ssh/sshpass 또는 WSL을 확인하세요.") from None
        if result.returncode:
            error = result.stderr.lower()
            if 'host key' in error or result.returncode in (6, 7):
                message = "호스트 키가 미등록 또는 변경됐습니다. 관리자가 지문을 확인해야 합니다."
            elif 'permission denied' in error or result.returncode == 5:
                message = "SSH 인증 또는 시스템 저널 읽기 권한을 확인하세요."
            else:
                message = "SSH 조회에 실패했습니다. 주소·포트·sshpass·journalctl 및 읽기 권한을 확인하세요."
            # SIGPIPE from the bounded head is an explicitly marked partial collection.
            if not (collect and result.returncode == 141 and len(result.stdout.encode('utf-8')) >= self.MAX_BYTES):
                raise NodeSSHError(message)
        output = result.stdout[:self.MAX_BYTES]
        if collect:
            # Fetch newest first explicitly, then store in chronological order.
            output = '\n'.join(reversed(output.splitlines()))
        if password:
            output = output.replace(password, '[REDACTED]')
        if not collect and not probe and output.strip() != 'JOURNAL_READ_OK':
            raise NodeSSHError("시스템 저널 읽기 확인 응답이 올바르지 않습니다.")
        if collect and not output.strip():
            raise NodeSSHError("선택한 기간에 읽을 수 있는 시스템 로그가 없습니다. 기간·권한을 확인하세요.")
        if collect and len(result.stdout.encode('utf-8')) >= self.MAX_BYTES:
            output += '\n[수집 용량 제한: 이후 로그 생략]\n'
        return redact_sensitive_text(output)
