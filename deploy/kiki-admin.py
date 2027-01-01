#!/usr/bin/env python3
"""Private, single-controller Linux installation. Run as the service account."""
import argparse
import contextlib
import calendar
import stat
import tarfile
import tempfile
import fcntl
import getpass
import hashlib
import json
import os
from pathlib import Path
import pwd
import re
import secrets
import shutil
import sqlite3
import subprocess
import sys
import time
import urllib.parse
import urllib.request

os.umask(0o077)
PACKAGE = Path(__file__).resolve().parent
MANIFEST = "SHA256.json"


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def checksums(folder):
    result = {}
    for file in sorted(folder.rglob("*")):
        require(not file.is_symlink(), f"unsupported link: {file}")
        if file.is_dir() or file == folder / MANIFEST:
            continue
        require(file.is_file(), f"unexpected file: {file}")
        h = hashlib.sha256()
        with file.open("rb") as stream:
            for block in iter(lambda: stream.read(1048576), b""):
                h.update(block)
        result[str(file.relative_to(folder))] = h.hexdigest()
    return result


def seal(folder):
    (folder / MANIFEST).write_text(json.dumps(checksums(folder), sort_keys=True))


def verify(folder):
    manifest = folder / MANIFEST
    require(manifest.is_file() and not manifest.is_symlink(), "missing manifest")
    require(checksums(folder) == json.loads(manifest.read_text()), "checksum mismatch")


def command(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def system(*args):
    command("systemctl", "--user", *args)


def pg(tool, *args, **kwargs):
    return command(pg_bin / tool, "-h", root / "socket", "-p", "5432", *args, **kwargs)


def service_secrets(payload=None):
    target = root / "service-secrets.gpg"
    key = root.parent / ("." + root.name + ".service-key")
    if payload is None and not target.exists() and not target.is_symlink():
        return {}
    if payload is not None:
        validate_secrets(payload)
    with secret_fd(key) as f, tempfile.TemporaryDirectory() as home:
        args = ["gpg", "--no-options", "--homedir", home, "--batch", "--no-tty",
                "--pinentry-mode", "loopback", "--no-symkey-cache",
                "--passphrase-fd", str(f.fileno()), "--status-fd", "2", "--output", "-"]
        if payload is None:
            require(target.is_file() and not target.is_symlink(), "invalid secret store")
            args += ["--decrypt"]
            data = target.read_bytes()
        else:
            args += ["--cipher-algo", "AES256", "--force-mdc", "--symmetric"]
            data = json.dumps(payload).encode()
        result = subprocess.run(args, input=data, capture_output=True, pass_fds=(f.fileno(),))
        require(result.returncode == 0, "service secret operation failed")
        if payload is None:
            require(b"[GNUPG:] GOODMDC" in result.stderr, "invalid secret integrity")
            return validate_secrets(json.loads(result.stdout))
        with tempfile.TemporaryDirectory(dir=root) as folder:
            path = Path(folder) / "encrypted"
            path.write_bytes(result.stdout)
            path.replace(target)


def validate_secrets(data):
    require(isinstance(data, dict) and data and all(
        re.fullmatch(r"LLM_API_KEY|PLATFORM_INTERNAL_API_KEY|KIKI_WEBHOOK_TOKEN|KIKI_PEER_TOKEN_[A-Z0-9_]+", k)
        and isinstance(v, str) and v and "\x00" not in v for k, v in data.items()), "invalid service secret fields")
    return data


def environment(gen):
    extra = json.loads((gen / "config.json").read_text())
    require(all(isinstance(v, str) and re.fullmatch("[A-Z][A-Z0-9_]*", k)
                for k, v in extra.items()), "expected environment strings")
    extra.update(service_secrets())
    db = (gen / "database").read_text().strip()
    require(re.fullmatch("ops_[0-9a-f]{16}", db), "invalid database name")
    url = f"postgresql://kiki_app@localhost/{db}?" + urllib.parse.urlencode({"host": str(root / "socket")})
    return dict({**os.environ, **extra}, DATABASE_URL=url, DATA_DIR=str(gen / "data"),
                KIKI_AGENT_DB_PATH=str(gen / "data/kiki_agent.db"), KIKI_GO_STANDALONE="true",
                KIKI_RELEASE=version(gen), KIKI_GO_ADDR=f"127.0.0.1:{port}", PLATFORM_REQUIRE_AUTH="true")


def version(gen):
    return (gen / "release/VERSION").read_text().strip()


def ready(gen):
    url = f"http://127.0.0.1:{port}/health/ready"
    for _ in range(40):
        try:
            with urllib.request.urlopen(url, timeout=2) as res:
                require(res.status == 200, "readiness failed")
            pid = int(subprocess.check_output(["systemctl", "--user", "show", "-p", "MainPID",
                                              "--value", unit]))
            if pid and Path(f"/proc/{pid}/cwd").resolve() == gen.resolve() / "release":
                print(f"ready {version(gen)} {url}", flush=True)
                return
        except (OSError, ValueError):
            pass
        time.sleep(.5)
    raise RuntimeError("readiness timeout")


def install_units():
    user = pwd.getpwuid(os.getuid()).pw_name
    require(re.fullmatch("[a-zA-Z0-9_.-]+", user) and user != "kiki_app", "invalid service account")
    units = Path.home() / ".config/systemd/user"
    units.mkdir(parents=True, exist_ok=True)
    db_dir = root / "postgres"
    command(pg_bin / "initdb", "-D", db_dir, "--auth-local=peer", "--auth-host=reject",
            "--encoding=UTF8", "--locale=C", "--no-instructions", stdout=subprocess.DEVNULL)
    (db_dir / "pg_ident.conf").write_text(f"opsmap {user} kiki_app\n")
    (db_dir / "pg_hba.conf").write_text(
        "local all kiki_app peer map=opsmap\nlocal all all peer\n")
    (root / "socket").mkdir()
    commands = {
        dbunit: f"ExecStart={pg_bin}/postgres -D {db_dir} -c listen_addresses= -k {root}/socket\nKillSignal=SIGINT",
        unit: f"ExecStart=/usr/bin/python3 {root}/current/release/kiki-admin --root {root} serve"
    }
    for name, start in commands.items():
        dep = f"After={dbunit}\nRequires={dbunit}\n" if name == unit else ""
        with (units / name).open("x") as f:
            f.write(f"[Unit]\nDescription={name}\n{dep}\n[Service]\n{start}\n"
                    "Restart=on-failure\nRestartSec=3\nUMask=0077\nNoNewPrivileges=yes\n"
                    "TimeoutStopSec=90\n[Install]\nWantedBy=default.target\n")
    system("daemon-reload")
    system("start", dbunit)
    for _ in range(50):
        if subprocess.run([pg_bin / "pg_isready", "-q", "-h", root / "socket",
                           "-p", "5432", "-d", "postgres"]).returncode == 0:
            break
        time.sleep(.2)
    pg("createuser", "--no-superuser", "--no-createdb", "--no-createrole", "kiki_app")


def idle_database(gen):
    db = (gen / "database").read_text().strip()
    require(re.fullmatch("ops_[0-9a-f]{16}", db), "invalid database")
    busy = pg("psql", "-XAt", "-d", db, "-c",
              "SELECT count(*) FROM runner_queue WHERE state IN ('RUNNING','QUEUED')",
              capture_output=True, text=True).stdout.strip()
    require(busy == "0", "active or unresolved runner jobs; maintenance refused")
    return db


# Backups contain credentials, SQLite and job logs. Use an external secret
# file, never an argument containing the secret or a file in the snapshot.
ARCHIVE = re.compile(r"([0-9]{8}T[0-9]{6}Z)-[0-9a-f]{6}\.tar\.gpg")


@contextlib.contextmanager
def secret_fd(path):
    require(path and not path.is_symlink(), "specify a private --key-file outside the instance")
    resolved = path.resolve()
    require(root not in resolved.parents and PACKAGE not in resolved.parents,
            "backup key must be outside instance and release")
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as f:
        info = os.fstat(f.fileno())
        require(stat.S_ISREG(info.st_mode) and info.st_uid == os.getuid()
                and not info.st_mode & 0o077 and info.st_nlink == 1,
                "key must be a private, single-link file owned by the service user")
        key = f.read(129).rstrip(b"\n")
        require(re.fullmatch(rb"[0-9a-f]{64}", key), "use the keygen command to create a key")
        f.seek(0)
        yield f


def crypt(src, dest, key, decrypt=False):
    with secret_fd(key) as f, tempfile.TemporaryDirectory() as home:
        cmd = ["gpg", "--no-options", "--homedir", home, "--batch", "--no-tty",
               "--pinentry-mode", "loopback", "--no-symkey-cache",
               "--passphrase-fd", str(f.fileno()), "--status-fd", "1", "--output", str(dest)]
        if decrypt:
            cmd += ["--decrypt"]
        else:
            cmd += ["--cipher-algo", "AES256", "--force-mdc", "--compress-algo", "none",
                    "--symmetric"]
        result = command(*cmd, src, pass_fds=(f.fileno(),), stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        if decrypt:
            require(b"[GNUPG:] GOODMDC" in result.stdout and
                    b"[GNUPG:] DECRYPTION_OKAY" in result.stdout, "unverified encrypted backup")


def unpack(source, work, key):
    require(source.is_file() and not source.is_symlink(), "expected encrypted backup file")
    plain = work / "restore.tar"
    crypt(source, plain, key, True)
    out = work / "contents"
    out.mkdir()
    # Do not use extractall. Reject links, devices, traversal and duplicate files.
    with tarfile.open(plain, "r:") as tar:
        for member in tar:
            name = Path(member.name)
            require(name.parts and not name.is_absolute() and ".." not in name.parts,
                    "unsafe archive path")
            target = out / name
            if member.isdir():
                target.mkdir(parents=True, exist_ok=True)
            else:
                require(member.isfile(), "unexpected archive member")
                target.parent.mkdir(parents=True, exist_ok=True)
                with tar.extractfile(member) as src, target.open("xb") as dst:
                    shutil.copyfileobj(src, dst)
                target.chmod(0o700 if member.mode & 0o111 else 0o600)
    verify(out)
    return out


def encrypted_snapshot(gen, work, key):
    folder = root / "backups"
    require(not folder.is_symlink(), "unexpected backup directory link")
    folder.mkdir(exist_ok=True)
    name = time.strftime("%Y%m%dT%H%M%SZ", time.gmtime()) + "-" + secrets.token_hex(3)
    saved = snapshot(gen, work / "snapshot")
    plain = work / "snapshot.tar"
    with tarfile.open(plain, "w") as tar:
        for child in sorted(saved.iterdir()):
            tar.add(child, arcname=child.name)
    sealed = work / "sealed"
    crypt(plain, sealed, key)
    # Test the exact ciphertext before publishing it or changing the live version.
    with tempfile.TemporaryDirectory(dir=work) as check:
        unpack(sealed, Path(check), key)
    target = folder / (name + ".tar.gpg")
    with sealed.open("rb") as f:
        os.fsync(f.fileno())
    os.link(sealed, target)
    fd = os.open(folder, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)
    print("encrypted backup", target, flush=True)
    return saved


def prune(folder, days, keep, apply, now, key=None):
    require(1 <= days <= 36500 and 1 <= keep <= 100000, "days and keep must be positive")
    require(folder.is_dir() and not folder.is_symlink(), "invalid backup directory")
    candidates = []
    for p in folder.iterdir():
        match = ARCHIVE.fullmatch(p.name)
        if not match:
            continue
        info = p.lstat()
        if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1 or info.st_uid != os.getuid():
            continue
        try:
            stamp = calendar.timegm(time.strptime(match[1], "%Y%m%dT%H%M%SZ"))
        except ValueError:
            continue
        if stamp <= now:
            candidates.append((stamp, p))
    candidates.sort(reverse=True)
    expired = [p for stamp, p in candidates[keep:]
               if stamp < now - days * 86400 and not os.path.lexists(str(p) + ".keep")]
    if expired and apply:
        # Refuse to remove history without a readable replacement.
        with tempfile.TemporaryDirectory() as temp:
            replacement = unpack(candidates[0][1], Path(temp), key)
            verify(replacement / "release")
    for path in expired:
        print("remove" if apply else "would remove", path)
        if apply:
            path.unlink()
    return expired


def snapshot(gen, partial):
    partial.mkdir(parents=True)
    db = idle_database(gen)
    pg("pg_dump", "-Fc", "--no-owner", "-f", partial / "ops.dump", db)
    for key in ("release", "data"):
        shutil.copytree(gen / key, partial / key, symlinks=True,
                        ignore=(lambda path, names: ["inventories"] if Path(path) == gen / "release" else []) if key == "release" else None)
    shutil.copytree(gen / "release/inventories", partial / "inventories", symlinks=True)
    shutil.copy2(gen / "config.json", partial)
    verify(partial / "release")
    seal(partial)
    return partial


def stage(package, source):
    key = secrets.token_hex(8)
    gen = root / ("gen-" + key)
    gen.mkdir()
    shutil.copytree(package, gen / "release", symlinks=True)
    verify(gen / "release")
    db = "ops_" + key
    (gen / "database").write_text(db)
    pg("createdb", "-O", "kiki_app", db)
    if source:
        verify(source)
        shutil.copytree(source / "data", gen / "data", symlinks=True)
        shutil.copytree(source / "inventories", gen / "release/inventories", symlinks=True)
        shutil.copy2(source / "config.json", gen)
        pg("pg_restore", "--exit-on-error", "--single-transaction", "--no-owner",
           "--no-privileges", "-U", "kiki_app", "-d", db, source / "ops.dump")
        with sqlite3.connect(gen / "data/kiki_agent.db") as accounts:
            require(accounts.execute("PRAGMA integrity_check").fetchone() == ("ok",), "SQLite corrupt")
            accounts.execute("DELETE FROM sessions")
    else:
        (gen / "data").mkdir()
        (gen / "release/inventories/lab").mkdir(parents=True)
        (gen / "release/inventories/lab/hosts.yml").write_text("all:\n  hosts: {}\n")
        (gen / "config.json").write_text(json.dumps({
            "APP_ENV": "production", "PYTHONDONTWRITEBYTECODE": "1",
            "PLATFORM_ADMIN_USERS": "opsadmin", "KIKI_ALLOW_REGISTRATION": "false",
            "KIKI_WEB_COOKIE_SECURE": "true", "CSRF_COOKIE_SECURE": "true",
            "RAG_BACKEND": "json", "ALLOWED_INVENTORIES": "lab",
            "ANSIBLE_EXECUTION_MODE": "native", "KIKI_EMBEDDED_SCHEDULER": "false"
        }, indent=2))
    exe = gen / "release/bin/kiki-ops"
    command(exe, "migrate", cwd=gen / "release", env=environment(gen))
    if not source:
        command(exe, "init-admin", cwd=gen / "release", env=environment(gen), input=password)
    return gen


def switch(gen):
    link = root / ("next-" + secrets.token_hex(6))
    link.symlink_to(gen.name)
    link.replace(root / "current")


def main(stack):
    global root, pg_bin, unit, dbunit, port, password
    parser = argparse.ArgumentParser()
    parser.add_argument("--root", type=Path, default=Path.home() / "kiki-ops")
    parser.add_argument("action", choices=["set-secrets", "keygen", "verify", "prune", "manifest", "install", "backup", "update", "restore", "status", "serve"])
    parser.add_argument("--pg-bin", type=Path)
    parser.add_argument("--port", type=int, default=8090)
    parser.add_argument("--from-backup", type=Path)
    parser.add_argument("--key-file", type=Path, default=os.environ.get("KIKI_BACKUP_KEY_FILE"))
    parser.add_argument("--days", type=int, default=30)
    parser.add_argument("--keep", type=int, default=7)
    parser.add_argument("--apply", action="store_true")
    opts = parser.parse_args()
    if opts.action == "manifest":
        seal(PACKAGE)
        return
    root = opts.root.resolve()
    require(os.getuid() != 0 and re.fullmatch(r"/[A-Za-z0-9_./-]+", str(root))
            and len(str(root)) < 78, "use a short, non-root service path")
    if opts.action == "keygen":
        path = opts.key_file
        require(path and root not in path.resolve().parents and PACKAGE not in path.resolve().parents,
                "choose a new external --key-file")
        with path.open("x") as key:
            key.write(secrets.token_hex(32) + "\n")
        return
    if opts.from_backup:
        require(opts.action in ("verify", "install", "restore"), "unexpected backup input")
        if not opts.from_backup.is_dir():
            work = stack.enter_context(tempfile.TemporaryDirectory())
            opts.from_backup = unpack(opts.from_backup, Path(work), opts.key_file)
        else:
            require(not opts.from_backup.is_symlink(), "invalid legacy path")
            verify(opts.from_backup)
    if opts.action == "verify":
        require(opts.from_backup, "specify --from-backup")
        verify(opts.from_backup / "release")
        print("verified", version(opts.from_backup))
        return
    unit = root.name + ".service"
    dbunit = root.name + "-postgres.service"
    if opts.action == "install":
        require(not root.exists() and 1024 <= opts.port < 65536 and opts.pg_bin, "new root, port and pg-bin required")
        pg_bin = opts.pg_bin.resolve()
        require(re.fullmatch(r"/[A-Za-z0-9_./-]+", str(pg_bin)), "unsupported pg-bin")
        for tool in ("initdb", "postgres", "pg_isready", "createdb", "createuser", "pg_dump", "pg_restore", "psql"):
            require(os.access(pg_bin / tool, os.X_OK), f"missing {tool}")
        verify(PACKAGE)
        for name in (unit, dbunit):
            state = subprocess.check_output(["systemctl", "--user", "show", "-p", "LoadState", "--value", name], text=True)
            require(state.strip() == "not-found", f"unit already exists: {name}")
        if not opts.from_backup:
            password = getpass.getpass("opsadmin password: ").encode() if sys.stdin.isatty() else sys.stdin.buffer.readline().rstrip()
            require(16 <= len(password) <= 1024, "expected 16-1024 byte password")
        else:
            verify(opts.from_backup)
        root.mkdir(mode=0o700)
        (root / "instance.json").write_text(json.dumps(dict(pg_bin=str(pg_bin), port=opts.port)))
    config = json.loads((root / "instance.json").read_text())
    pg_bin, port = Path(config["pg_bin"]), config["port"]
    current = (root / "current").resolve()
    if opts.action == "set-secrets":
        require(not sys.stdin.isatty(), "provide the complete secret map on stdin")
        service_secrets(json.load(sys.stdin))
        return
    if opts.action == "serve":
        os.chdir(current / "release")
        os.execve("bin/kiki-ops", ["kiki-ops"], environment(current))
    if opts.action == "status":
        ready(current)
        return
    with (root / "admin.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if opts.action == "prune":
            prune(root / "backups", opts.days, opts.keep, opts.apply, time.time(), opts.key_file)
            return
        if opts.action == "install":
            install_units()
            source = opts.from_backup
            switch(stage(source / "release" if source else PACKAGE, source))
            system("start", unit)
            ready((root / "current").resolve())
            system("enable", dbunit, unit)
            return
        if opts.action == "restore":
            require(opts.from_backup, "specify --from-backup")
            verify(opts.from_backup)
        if opts.action == "update":
            verify(PACKAGE)
        with secret_fd(opts.key_file):
            require(shutil.which("gpg"), "GnuPG required")
        work = Path(stack.enter_context(tempfile.TemporaryDirectory(dir=root)))
        idle_database(current)
        system("stop", unit)
        try:
            saved = encrypted_snapshot(current, work, opts.key_file)
            if opts.action != "backup":
                source = opts.from_backup if opts.action == "restore" else saved
                switch(stage(source / "release" if opts.action == "restore" else PACKAGE, source))
            system("start", unit)
            ready((root / "current").resolve())
        except BaseException:
            system("stop", unit)
            switch(current)
            system("start", unit)
            ready(current)
            raise


if __name__ == "__main__":
    with contextlib.ExitStack() as stack:
        main(stack)

