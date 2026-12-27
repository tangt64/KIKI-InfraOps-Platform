from pathlib import Path
from typing import Any

import yaml

from app.services.artifact_store import ArtifactStore


class ArtifactDiagramService:
    def __init__(self) -> None:
        self.artifacts = ArtifactStore()

    def build(self, job_id: str) -> dict[str, Any]:
        job_dir = self.artifacts.job_dir(job_id)
        files = self._generated_files(job_dir)
        nodes: list[dict[str, str]] = []
        edges: list[dict[str, str]] = []
        node_ids: dict[str, str] = {}

        def add_node(key: str, label: str, node_type: str, path: str = "") -> str:
            if key in node_ids:
                return node_ids[key]
            node_id = f"n{len(nodes)}"
            node_ids[key] = node_id
            nodes.append({"id": node_id, "label": label, "type": node_type, "path": path})
            return node_id

        def add_edge(source: str, target: str, label: str = "") -> None:
            edge = {"source": source, "target": target, "label": label}
            if edge not in edges:
                edges.append(edge)

        entrypoint = self.artifacts.resolve_playbook_entrypoint(job_id)
        if entrypoint.exists():
            entry_rel = entrypoint.relative_to(job_dir).as_posix()
            entry_id = add_node(entry_rel, entry_rel, "playbook", entry_rel)
            for play in self._load_yaml_list(entrypoint):
                target = str(play.get("hosts") or "target")
                target_id = add_node(f"target:{target}", f"target: {target}", "target")
                add_edge(target_id, entry_id, "runs")

                for role_name in self._role_names(play.get("roles")):
                    role_id = add_node(f"role:{role_name}", f"role: {role_name}", "role", f"roles/{role_name}")
                    add_edge(entry_id, role_id, "uses")
                    self._add_role(nodes, edges, node_ids, add_node, add_edge, job_dir, role_name, role_id)

                for task in self._task_items(play.get("tasks")):
                    task_name = str(task.get("name") or "task")
                    task_id = add_node(f"{entry_rel}:task:{task_name}", task_name, "task", entry_rel)
                    add_edge(entry_id, task_id, "task")

        return {
            "job_id": job_id,
            "files": [path.relative_to(job_dir).as_posix() for path in files],
            "tree": self._tree(files, job_dir),
            "nodes": nodes,
            "edges": edges,
            "mermaid": self._mermaid(nodes, edges),
        }

    def _generated_files(self, job_dir: Path) -> list[Path]:
        candidates = []
        for name in ("site.yml", "playbook.yml"):
            path = job_dir / name
            if path.exists() and path.is_file():
                candidates.append(path)
        roles_dir = job_dir / "roles"
        if roles_dir.exists():
            candidates.extend(path for path in roles_dir.rglob("*") if path.is_file())
        return sorted(candidates)

    def _load_yaml_list(self, path: Path) -> list[dict[str, Any]]:
        try:
            parsed = yaml.safe_load(path.read_text(encoding="utf-8")) or []
        except Exception:
            return []
        if isinstance(parsed, dict):
            return [parsed]
        if isinstance(parsed, list):
            return [item for item in parsed if isinstance(item, dict)]
        return []

    def _role_names(self, roles: Any) -> list[str]:
        if not isinstance(roles, list):
            return []
        names = []
        for item in roles:
            if isinstance(item, str):
                names.append(item)
            elif isinstance(item, dict):
                role_name = item.get("role") or item.get("name")
                if role_name:
                    names.append(str(role_name))
        return names

    def _task_items(self, tasks: Any) -> list[dict[str, Any]]:
        if not isinstance(tasks, list):
            return []
        return [item for item in tasks if isinstance(item, dict)]

    def _add_role(
        self,
        nodes: list[dict[str, str]],
        edges: list[dict[str, str]],
        node_ids: dict[str, str],
        add_node: Any,
        add_edge: Any,
        job_dir: Path,
        role_name: str,
        role_id: str,
    ) -> None:
        role_dir = job_dir / "roles" / role_name
        role_files = {
            "defaults": role_dir / "defaults" / "main.yml",
            "vars": role_dir / "vars" / "main.yml",
            "tasks": role_dir / "tasks" / "main.yml",
            "handlers": role_dir / "handlers" / "main.yml",
        }
        handler_names = set()
        if role_files["handlers"].exists():
            for handler in self._load_yaml_list(role_files["handlers"]):
                handler_names.add(str(handler.get("name") or "handler"))

        for file_type, path in role_files.items():
            if not path.exists():
                continue
            rel = path.relative_to(job_dir).as_posix()
            file_id = add_node(rel, rel, file_type, rel)
            add_edge(role_id, file_id, file_type)

            if file_type == "handlers":
                for handler in self._load_yaml_list(path):
                    handler_name = str(handler.get("name") or "handler")
                    handler_names.add(handler_name)
                    handler_id = add_node(f"{rel}:handler:{handler_name}", handler_name, "handler", rel)
                    add_edge(file_id, handler_id, "handler")

            if file_type == "tasks":
                for task in self._load_yaml_list(path):
                    task_name = str(task.get("name") or "task")
                    task_id = add_node(f"{rel}:task:{task_name}", task_name, "task", rel)
                    add_edge(file_id, task_id, "task")
                    for template in self._template_sources(task):
                        template_path = f"roles/{role_name}/templates/{template}"
                        template_id = add_node(template_path, template_path, "template", template_path)
                        add_edge(task_id, template_id, "template")
                    for notify_name in self._notify_names(task.get("notify")):
                        handler_key = f"{role_files['handlers'].relative_to(job_dir).as_posix()}:handler:{notify_name}"
                        handler_id = node_ids.get(handler_key)
                        if not handler_id and notify_name in handler_names:
                            handler_id = add_node(handler_key, notify_name, "handler", role_files["handlers"].relative_to(job_dir).as_posix())
                        if handler_id:
                            add_edge(task_id, handler_id, "notify")

        templates_dir = role_dir / "templates"
        if templates_dir.exists():
            for path in sorted(templates_dir.rglob("*")):
                if not path.is_file():
                    continue
                rel = path.relative_to(job_dir).as_posix()
                template_id = add_node(rel, rel, "template", rel)
                add_edge(role_id, template_id, "template")

    def _template_sources(self, task: dict[str, Any]) -> list[str]:
        sources = []
        for key in ("ansible.builtin.template", "template"):
            value = task.get(key)
            if isinstance(value, dict) and value.get("src"):
                sources.append(str(value["src"]))
        return sources

    def _notify_names(self, notify: Any) -> list[str]:
        if isinstance(notify, str):
            return [notify]
        if isinstance(notify, list):
            return [str(item) for item in notify]
        return []

    def _tree(self, files: list[Path], job_dir: Path) -> list[dict[str, Any]]:
        root: dict[str, Any] = {"children": {}}
        for path in files:
            parts = path.relative_to(job_dir).as_posix().split("/")
            current = root
            for index, part in enumerate(parts):
                children = current.setdefault("children", {})
                if part not in children:
                    children[part] = {
                        "name": part,
                        "path": "/".join(parts[: index + 1]),
                        "type": "file" if index == len(parts) - 1 else "dir",
                        "children": {},
                    }
                current = children[part]
        return self._tree_children(root)

    def _tree_children(self, node: dict[str, Any]) -> list[dict[str, Any]]:
        items = []
        for child in sorted(node.get("children", {}).values(), key=lambda item: (item["type"] == "file", item["name"])):
            item = {key: value for key, value in child.items() if key != "children"}
            children = self._tree_children(child)
            if children:
                item["children"] = children
            items.append(item)
        return items

    def _mermaid(self, nodes: list[dict[str, str]], edges: list[dict[str, str]]) -> str:
        if not nodes:
            return "flowchart TD\n  empty[No generated Ansible files yet]"
        lines = ["flowchart TD"]
        for node in nodes:
            lines.append(f"  {node['id']}[{self._mermaid_label(node['label'])}]")
        for edge in edges:
            label = edge.get("label") or ""
            if label:
                lines.append(f"  {edge['source']} -->|{self._mermaid_label(label)}| {edge['target']}")
            else:
                lines.append(f"  {edge['source']} --> {edge['target']}")
        return "\n".join(lines)

    def _mermaid_label(self, value: str) -> str:
        return str(value).replace("[", "(").replace("]", ")").replace('"', "'").replace("\n", " ")[:120]
