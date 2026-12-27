"""Remove a registration, never a machine or its collected evidence."""
import json
import os
from pathlib import Path
import tempfile
from threading import RLock

import yaml

from app.core.config import get_settings
from app.models.activity import ActivityLog

_lock = RLock()


def remove_host(document: dict, hostname: str) -> int:
    removed = 0
    seen = set()

    def visit(group):
        nonlocal removed
        if not isinstance(group, dict) or id(group) in seen:
            return
        seen.add(id(group))
        hosts = group.get('hosts')
        if isinstance(hosts, dict) and hostname in hosts:
            del hosts[hostname]
            removed += 1
        children = group.get('children') or {}
        if isinstance(children, dict):
            for child in children.values():
                visit(child)

    visit(document.get('all'))
    return removed


def atomic_write(path: Path, content: str):
    fd, temporary = tempfile.mkstemp(prefix='.inventory-', dir=path.parent)
    try:
        with os.fdopen(fd, 'w', encoding='utf-8', newline='') as stream:
            stream.write(content)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temporary, path)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def unregister_node(db, node, username: str) -> int:
    settings = get_settings()
    root = Path('inventories').resolve()
    path = (root / node.inventory / 'hosts.yml').resolve()
    if node.inventory not in settings.inventory_list or root not in path.parents:
        raise ValueError('허용되지 않은 인벤토리입니다.')
    with _lock:
        original = path.read_text(encoding='utf-8') if path.is_file() else None
        updated = original
        removed = 0
        if original is not None:
            document = yaml.safe_load(original)
            if not isinstance(document, dict) or not isinstance(document.get('all'), dict):
                raise ValueError('인벤토리 형식을 확인하세요. 제거하지 않았습니다.')
            removed = remove_host(document, node.hostname)
            if removed:
                updated = yaml.safe_dump(document, sort_keys=False, allow_unicode=True)
        try:
            db.add(ActivityLog(username=username, action='node-registration-remove',
                               target=node.node_id, status='completed',
                               detail=json.dumps({'inventory': node.inventory, 'hostname': node.hostname,
                                                  'removed_entries': removed, 'history_preserved': True})))
            db.delete(node)
            db.flush()
            if removed:
                if path.read_text(encoding='utf-8') != original:
                    raise ValueError('인벤토리가 변경됐습니다. 새로고침 후 다시 시도하세요.')
                atomic_write(path, updated)
            db.commit()
        except Exception:
            db.rollback()
            # Never overwrite a concurrent edit while restoring a failed DB transaction.
            if removed and path.is_file() and path.read_text(encoding='utf-8') == updated:
                atomic_write(path, original)
            raise
    return removed
