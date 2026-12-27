"""Linux/WSL: dedicated Pod with persistent app data and a llama.cpp server."""
import argparse
import os
from pathlib import Path
import re
import shutil
import subprocess
import time
import urllib.request


def plan(args):
    if not re.fullmatch(r'[a-zA-Z0-9][a-zA-Z0-9_.-]*', args.name):
        raise ValueError('Invalid Pod name')
    if not 1024 <= args.port <= 65535:
        raise ValueError('Port must be 1024..65535')
    model = Path(args.model).expanduser().resolve()
    if not model.is_file() or model.suffix.lower() != '.gguf':
        raise ValueError('An existing GGUF model file is required')
    if ',' in str(model) or ':' in str(model):
        raise ValueError('Use a Linux model path without commas or colons')
    secret = os.environ.get('KIKI_SECRET_KEY', '')
    admin = os.environ.get('KIKI_ADMIN_USER', '')
    if len(secret) < 32 or secret == 'change-me':
        raise ValueError('Set KIKI_SECRET_KEY to a persistent random secret of 32+ characters')
    if not re.fullmatch(r'[a-zA-Z0-9_.-]{3,64}', admin):
        raise ValueError('Set KIKI_ADMIN_USER (3..64 letters, digits, dot, underscore, hyphen)')
    image = args.llama_image or ('ghcr.io/ggml-org/llama.cpp:server-cuda' if args.gpu else 'ghcr.io/ggml-org/llama.cpp:server-b9445')
    commands = []
    if not args.skip_build:
        commands.append(['build', '-f', 'Containerfile', '-t', args.app_image, '.'])
    commands += [
        ['volume', 'create', args.name + '-data'],
        ['volume', 'create', args.name + '-inventories'],
        ['pod', 'create', '--name', args.name, '--publish', f'127.0.0.1:{args.port}:8000'],
    ]
    gpu = ['--device', 'nvidia.com/gpu=all'] if args.gpu else []
    commands.append(['run', '-d', '--name', args.name + '-llama', '--pod', args.name,
                     '--security-opt', 'no-new-privileges', *gpu,
                     '-v', f'{model}:/models/model.gguf:ro,Z', image,
                     '--model', '/models/model.gguf', '--alias', 'kiki-ops',
                     '--host', '0.0.0.0', '--port', '8080', '--ctx-size', '8192',
                     '--n-gpu-layers', '99' if args.gpu else '0'])
    env = {
        'DATABASE_URL': 'sqlite:////app/data/platform.db', 'DATA_DIR': '/app/data',
        'APP_ENV': 'prod', 'APP_DEBUG': 'false', 'AUTO_CREATE_SCHEMA': 'false',
        'APP_HOST': '0.0.0.0', 'APP_PORT': '8000', 'PLATFORM_REQUIRE_AUTH': 'true',
        'PLATFORM_ADMIN_USERS': admin, 'CSRF_COOKIE_SECURE': 'false',
        'KIKI_WEB_COOKIE_SECURE': 'false', 'LLM_BASE_URL': 'http://127.0.0.1:8080/v1',
        'LLM_MODEL': 'kiki-ops', 'LLM_API_KEY': 'local-only',
        'KIKI_UPSTREAM_LLM_BASE_URL': 'http://127.0.0.1:8080', 'KIKI_LLM_MODEL': 'kiki-ops',
        'KIKI_AGENT_BASE_URL': 'http://127.0.0.1:8000',
        'KIKI_LOGOPS_BASE_URL': 'http://127.0.0.1:8000',
        'KIKI_AGENT_DB_PATH': '/app/data/kiki_agent.db', 'WORK_DIR': '/app/data/agent-work',
        'ANSIBLE_EXECUTION_MODE': 'native',
    }
    flags = [item for key, value in env.items() for item in ('-e', f'{key}={value}')]
    # Pass the secret through the subprocess environment, not command line/logs.
    commands.append(['run', '-d', '--name', args.name + '-app', '--pod', args.name,
                     '--security-opt', 'no-new-privileges', '-e', 'SECRET_KEY', *flags,
                     '-v', args.name + '-data:/app/data',
                     '-v', args.name + '-inventories:/app/inventories', args.app_image])
    return commands


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--model', required=True, help='Linux path to downloaded GGUF')
    parser.add_argument('--name', default='kiki-ops-local')
    parser.add_argument('--port', type=int, default=8011)
    parser.add_argument('--gpu', action='store_true', help='NVIDIA CDI must already be configured')
    parser.add_argument('--llama-image', help='Use a tested image tag/digest')
    parser.add_argument('--app-image', default='localhost/kiki-ops:local')
    parser.add_argument('--skip-build', action='store_true')
    parser.add_argument('--dry-run', action='store_true', help='Validate and print commands, no Podman execution')
    args = parser.parse_args()
    try:
        commands = plan(args)
        if args.dry_run:
            import shlex
            for cmd in commands:
                print(shlex.join(['podman', *cmd]))
            return
        if not shutil.which('podman'):
            raise ValueError('Podman not found. Run inside your Linux/WSL Podman environment.')
        root = Path(__file__).resolve().parents[1]
        child_env = dict(os.environ, SECRET_KEY=os.environ['KIKI_SECRET_KEY'])
        def run(cmd):
            return subprocess.run(['podman', *cmd], cwd=root, env=child_env, check=True)
        run(['info', '--format', '{{.Host.Arch}}'])
        exists = subprocess.run(['podman', 'pod', 'exists', args.name]).returncode
        if exists != 1:
            raise ValueError('Pod already exists or engine check failed. Nothing was replaced; inspect it with podman pod ps.')
        for suffix in ('app', 'llama'):
            if subprocess.run(['podman', 'container', 'exists', args.name + '-' + suffix]).returncode != 1:
                raise ValueError('Container name is already used or engine check failed')
        # Pull before creating the Pod so network failures leave existing services alone.
        run(['pull', args.llama_image or ('ghcr.io/ggml-org/llama.cpp:server-cuda' if args.gpu else 'ghcr.io/ggml-org/llama.cpp:server-b9445')])
        for cmd in commands:
            run(cmd)
        deadline = time.monotonic() + 180
        while time.monotonic() < deadline:
            try:
                with urllib.request.urlopen(f'http://127.0.0.1:{args.port}/health/ready', timeout=3) as response:
                    if response.status == 200:
                        # Model endpoint stays private to the Pod.
                        run(['exec', args.name + '-app', 'python', '-c',
                             "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8080/health', timeout=5)"])
                        print(f'Ready: http://127.0.0.1:{args.port}/ — register the configured admin account.')
                        return
            except (OSError, subprocess.CalledProcessError):
                time.sleep(3)
        raise ValueError('Readiness timed out. Inspect app/model logs; the Pod and data were preserved.')
    except (ValueError, subprocess.CalledProcessError) as exc:
        parser.exit(1, f'{exc}\nNo automatic removal was performed.\n')


if __name__ == '__main__':
    main()
