import ast
import json
import re
from dataclasses import dataclass
from typing import Any, AsyncIterator

import httpx
import yaml

from app.core.logger import get_logger
from app.services.runtime_settings import RuntimeSettingsService

logger = get_logger(__name__)


@dataclass
class LLMGenerateResult:
    summary: str
    playbook_yaml: str
    raw_response: dict[str, Any]
    files: list[dict[str, Any]]


@dataclass
class LLMRawResult:
    content: str
    raw_response: dict[str, Any]


class LLMClient:
    def __init__(self) -> None:
        self.runtime_settings = RuntimeSettingsService()
        self.stream_default = True

    def _extract_json_block(self, text: str) -> str:
        cleaned = re.sub(r"```json|```", "", text).strip()
        start = cleaned.find("{")
        end = cleaned.rfind("}")
        if start == -1 or end == -1 or end <= start:
            raise ValueError("JSON block not found in LLM response")
        return cleaned[start:end + 1]

    def _extract_json_array(self, text: str) -> str:
        cleaned = re.sub(r"```json|```", "", text).strip()
        if cleaned.startswith("---"):
            cleaned = re.sub(r"^---\s*(?:json)?\s*", "", cleaned, flags=re.IGNORECASE)
        start = cleaned.find("[")
        end = cleaned.rfind("]")
        if start == -1 or end == -1 or end <= start:
            raise ValueError("JSON array not found in LLM response")
        return cleaned[start:end + 1]

    def _extract_named_json_array(self, text: str, key: str) -> str:
        marker = f'"{key}"'
        marker_index = text.find(marker)
        if marker_index == -1:
            raise ValueError(f"{key} array not found in LLM response")

        colon_index = text.find(":", marker_index + len(marker))
        start = text.find("[", colon_index)
        if colon_index == -1 or start == -1:
            raise ValueError(f"{key} array not found in LLM response")

        depth = 0
        in_string = False
        escaped = False
        for index in range(start, len(text)):
            char = text[index]
            if escaped:
                escaped = False
                continue
            if char == "\\":
                escaped = True
                continue
            if char == '"':
                in_string = not in_string
                continue
            if in_string:
                continue
            if char == "[":
                depth += 1
            elif char == "]":
                depth -= 1
                if depth == 0:
                    return text[start:index + 1]

        raise ValueError(f"{key} array not found in LLM response")

    def _extract_plain_yaml_content(self, text: str) -> str:
        cleaned = text.strip()
        fenced = re.search(r"```(?:yaml|yml|json)?\s*(.*?)```", cleaned, flags=re.IGNORECASE | re.DOTALL)
        if fenced:
            return self._normalize_playbook_text(fenced.group(1))

        yaml_start = cleaned.find("---")
        if yaml_start != -1:
            return self._normalize_playbook_text(cleaned[yaml_start:])

        play_start = re.search(r"(?m)^\s*-\s+name\s*:", cleaned)
        if play_start:
            return self._normalize_playbook_text(cleaned[play_start.start():])

        if "hosts:" in cleaned and "tasks:" in cleaned:
            return self._normalize_playbook_text(cleaned)

        raise ValueError("JSON block not found in LLM response")

    def _escape_control_chars_in_json_strings(self, text: str) -> str:
        result = []
        in_string = False
        escaped = False

        for char in text:
            if escaped:
                result.append(char)
                escaped = False
                continue

            if char == "\\":
                result.append(char)
                escaped = True
                continue

            if char == '"':
                in_string = not in_string
                result.append(char)
                continue

            if in_string and char == "\n":
                result.append("\\n")
                continue
            if in_string and char == "\r":
                result.append("\\r")
                continue
            if in_string and char == "\t":
                result.append("\\t")
                continue

            result.append(char)

        return "".join(result)

    def _load_json_lenient(self, text: str) -> Any:
        repaired_text = self._repair_malformed_json_key_values(text)
        try:
            parsed = json.loads(repaired_text)
        except json.JSONDecodeError:
            try:
                parsed = json.loads(self._escape_control_chars_in_json_strings(repaired_text))
            except Exception as exc:
                try:
                    parsed = ast.literal_eval(repaired_text)
                except Exception:
                    raise ValueError(f"Failed to parse LLM JSON response: {exc}") from exc

        return parsed

    def _repair_malformed_json_key_values(self, text: str) -> str:
        lines = text.splitlines()
        repaired: list[str] = []
        index = 0
        while index < len(lines):
            line = lines[index]
            match = re.match(r'^(\s{4,})"([^"]+):"\s*,\s*$', line)
            if match:
                next_line = ""
                for candidate in lines[index + 1:]:
                    if candidate.strip():
                        next_line = candidate.strip()
                        break
                if next_line.startswith(("{", "[")):
                    repaired.append(f'{match.group(1)}"{match.group(2)}":')
                    index += 1
                    continue
            repaired.append(line)
            index += 1
        return "\n".join(repaired)

    def _raise_for_llm_status(self, response: httpx.Response, body: str | None = None) -> None:
        if not response.is_error:
            return
        if body is None:
            try:
                body = response.text
            except httpx.ResponseNotRead:
                body = ""
        body = body.strip()
        if len(body) > 1000:
            body = body[:1000] + "..."
        detail = f"LLM request failed with HTTP {response.status_code}"
        if body:
            detail = f"{detail}: {body}"
        raise RuntimeError(detail)

    def _is_model_not_found_error(self, response: httpx.Response, body: str) -> bool:
        if response.status_code != 404:
            return False
        normalized = body.lower()
        return "model" in normalized and ("not found" in normalized or "does not exist" in normalized)

    async def _get_available_model_ids(
        self,
        client: httpx.AsyncClient,
        base_url: str,
        headers: dict[str, str],
    ) -> list[str]:
        response = await client.get(f"{base_url}/models", headers=headers)
        self._raise_for_llm_status(response)
        data = response.json()
        models = data.get("data", [])
        if not isinstance(models, list):
            return []
        model_ids = []
        for item in models:
            if isinstance(item, dict) and item.get("id"):
                model_ids.append(str(item["id"]))
        return model_ids

    async def _retry_payload_with_available_model(
        self,
        client: httpx.AsyncClient,
        payload: dict[str, Any],
        base_url: str,
        headers: dict[str, str],
    ) -> dict[str, Any] | None:
        model_ids = await self._get_available_model_ids(client, base_url, headers)
        configured_model = str(payload.get("model", ""))
        fallback_models = [model_id for model_id in model_ids if model_id != configured_model]
        if len(fallback_models) != 1:
            return None
        retry_payload = {**payload, "model": fallback_models[0]}
        logger.warning("LLM model=%s not found; retrying with available model=%s", configured_model, fallback_models[0])
        return retry_payload

    def _normalize_yaml_text(self, value: Any) -> str:
        if isinstance(value, list):
            return "---\n" + yaml.safe_dump(value, allow_unicode=True, sort_keys=False)
        if isinstance(value, dict):
            return "---\n" + yaml.safe_dump([value], allow_unicode=True, sort_keys=False)

        text = str(value).strip()
        try:
            literal = ast.literal_eval(text)
            if isinstance(literal, dict):
                return "---\n" + yaml.safe_dump([literal], allow_unicode=True, sort_keys=False)
            if isinstance(literal, list):
                return "---\n" + yaml.safe_dump(literal, allow_unicode=True, sort_keys=False)
        except Exception:
            pass

        if "\\n" in text:
            text = text.replace("\\n", "\n")

        if not text.startswith("---"):
            text = "---\n" + text
        if not text.endswith("\n"):
            text += "\n"
        return text

    def _assert_valid_playbook_yaml(self, playbook_yaml: str) -> None:
        content_lines = [
            line.strip()
            for line in str(playbook_yaml).splitlines()
            if line.strip() and line.strip() != "---"
        ]
        if not content_lines:
            raise ValueError("Generated playbook is empty; only YAML header was returned")
        if not any(re.match(r"-\s+(name|hosts)\s*:", line) for line in content_lines):
            raise ValueError("Generated playbook does not contain a play entry")
        if not any(line.startswith("hosts:") or re.match(r"-\s+hosts\s*:", line) for line in content_lines):
            raise ValueError("Generated playbook does not contain hosts")
        has_tasks = any(line.startswith("tasks:") for line in content_lines)
        has_roles = any(line.startswith("roles:") for line in content_lines)
        if not has_tasks and not has_roles:
            raise ValueError("Generated playbook does not contain tasks or roles")

    def _normalize_playbook_text(self, text: str) -> str:
        normalized = self._normalize_yaml_text(text)
        lines = normalized.rstrip().splitlines()
        if lines and lines[0].strip() == "---":
            return "---\n" + "\n".join(self._normalize_playbook_lines(lines[1:])).rstrip() + "\n"
        return "\n".join(self._normalize_playbook_lines(lines)).rstrip() + "\n"

    def _coerce_content_lines(self, lines: list[Any]) -> list[str]:
        coerced: list[str] = []
        for item in lines:
            if isinstance(item, dict):
                coerced.extend(self._coerce_dict_lines(item))
                continue
            if isinstance(item, list):
                coerced.extend(self._coerce_content_lines(item))
                continue
            value = item

            text = str(value).replace("\\n", "\n").rstrip()
            split_lines = text.splitlines() or [text]
            coerced.extend(split_lines)
        return coerced

    def _coerce_dict_lines(self, item: dict[str, Any]) -> list[str]:
        if "line" in item or "content" in item:
            value = item.get("line", item.get("content", ""))
            return str(value).replace("\\n", "\n").rstrip().splitlines()

        if "name" in item:
            lines = [f"- name: {item.get('name')}"]
            for key, value in item.items():
                if key == "name":
                    continue
                module = str(key).rstrip(":")
                if module.lower() in {"yum", "dnf", "apt"}:
                    module = "package"
                if module.lower() in {"package", "service", "copy", "template", "file", "ping", "debug"}:
                    module = f"ansible.builtin.{module.lower()}"
                lines.append(f"  {module}:")
                lines.extend(self._coerce_mapping_value_lines(value, indent=4))
            return lines

        lines = []
        for key, value in item.items():
            lines.append(f"{key}:")
            lines.extend(self._coerce_mapping_value_lines(value, indent=2))
        return lines

    def _coerce_mapping_value_lines(self, value: Any, indent: int) -> list[str]:
        prefix = " " * indent
        if isinstance(value, dict):
            lines = []
            for key, nested_value in value.items():
                if isinstance(nested_value, (dict, list)):
                    lines.append(f"{prefix}{key}:")
                    lines.extend(self._coerce_mapping_value_lines(nested_value, indent + 2))
                else:
                    lines.append(f"{prefix}{key}: {nested_value}")
            return lines
        if isinstance(value, list):
            lines = []
            for item in value:
                if isinstance(item, dict):
                    nested = self._coerce_dict_lines(item)
                    if nested:
                        lines.append(f"{prefix}{nested[0]}")
                        lines.extend(f"{prefix}  {line}" for line in nested[1:])
                else:
                    lines.append(f"{prefix}- {item}")
            return lines
        return [f"{prefix}{value}"]

    def _normalize_playbook_lines(self, lines: list[str]) -> list[str]:
        normalized: list[str] = []
        seen_play_start = False
        for index, line in enumerate(lines):
            stripped = line.strip()
            if not stripped or stripped in {"---", "or:", "and:"}:
                continue
            if not seen_play_start and re.match(r"name\s*:", stripped):
                line = f"- {stripped}"
                seen_play_start = True
            elif not seen_play_start and re.match(r"-\s+name\s*:", stripped):
                seen_play_start = True
            elif seen_play_start and re.match(r"(hosts|become|gather_facts|tasks|vars|roles)\s*:", stripped):
                line = f"  {stripped}"
            elif index > 0 and stripped.startswith("- ") and re.match(r"-\s+(hosts|become|gather_facts|tasks|vars|roles)\s*:", stripped):
                line = f"  {stripped[2:]}"
            else:
                module_match = re.match(r"^(\s{4,})(package|yum|dnf|apt|service|copy|template|file|ping|debug)\s*:", line, flags=re.IGNORECASE)
                if module_match:
                    indent, module = module_match.groups()
                    if module.lower() in {"yum", "dnf", "apt"}:
                        module = "package"
                    line = f"{indent}ansible.builtin.{module.lower()}:"
            normalized.append(line)
        return self._normalize_tasks_indentation(normalized)

    def _normalize_tasks_indentation(self, lines: list[str]) -> list[str]:
        normalized = list(lines)
        for index, line in enumerate(normalized):
            if line.strip() != "tasks:":
                continue
            tasks_indent = len(line) - len(line.lstrip(" "))
            first_task_index = None
            first_task_indent = None
            for next_index in range(index + 1, len(normalized)):
                next_line = normalized[next_index]
                if not next_line.strip():
                    continue
                next_indent = len(next_line) - len(next_line.lstrip(" "))
                if next_indent < tasks_indent and not next_line.lstrip().startswith("- name:"):
                    break
                first_task_index = next_index
                first_task_indent = next_indent
                break
            if first_task_index is None or first_task_indent is None or first_task_indent > tasks_indent:
                continue
            shift = tasks_indent + 2 - first_task_indent
            for next_index in range(first_task_index, len(normalized)):
                next_line = normalized[next_index]
                if not next_line.strip():
                    continue
                next_indent = len(next_line) - len(next_line.lstrip(" "))
                if next_indent < tasks_indent and not next_line.lstrip().startswith("- name:"):
                    break
                normalized[next_index] = f"{' ' * shift}{next_line}" if shift > 0 else next_line
        return normalized

    def _normalize_file_bundle(self, files: list[Any]) -> list[dict[str, Any]]:
        normalized: list[dict[str, Any]] = []
        for item in files:
            if not isinstance(item, dict):
                continue
            path = str(item.get("path", "")).strip()
            if not path:
                continue
            if "\\" in path or path.startswith("/") or any(part in {"", ".", ".."} for part in path.split("/")):
                raise ValueError(f"Unsafe generated file path: {path}")
            content_lines = item.get("content_lines")
            content = item.get("content")
            if isinstance(content_lines, list):
                text = "\n".join(self._coerce_content_lines(content_lines)).rstrip() + "\n"
            elif content is not None:
                text = str(content)
                if "\\n" in text:
                    text = text.replace("\\n", "\n")
                if not text.endswith("\n"):
                    text += "\n"
            else:
                text = ""
            normalized.append({"path": path, "content": text})
        return normalized

    def _parse_non_object_content(self, content: str) -> tuple[str, str, list[dict[str, Any]]]:
        try:
            if '"playbook_yaml_lines"' in content:
                parsed_array = self._load_json_lenient(self._extract_named_json_array(content, "playbook_yaml_lines"))
            else:
                parsed_array = self._load_json_lenient(self._extract_json_array(content))
        except ValueError:
            playbook_yaml = self._extract_plain_yaml_content(content)
            self._assert_valid_playbook_yaml(playbook_yaml)
            return "LLM returned YAML without JSON wrapper", playbook_yaml, []
        if not isinstance(parsed_array, list):
            raise ValueError("LLM JSON array response must be a list")
        lines = self._normalize_playbook_lines(self._coerce_content_lines(parsed_array))
        playbook_yaml = self._normalize_yaml_text("\n".join(lines).rstrip() + "\n")
        self._assert_valid_playbook_yaml(playbook_yaml)
        return "LLM returned playbook lines as JSON array", playbook_yaml, []

    def _parse_content(self, content: str) -> tuple[str, str, list[dict[str, Any]]]:
        cleaned = re.sub(r"```(?:json|yaml|yml)?|```", "", content).strip()
        array_start = cleaned.find("[")
        object_start = cleaned.find("{")
        if cleaned.startswith("---") or cleaned.startswith("[") or (array_start != -1 and (object_start == -1 or array_start < object_start)):
            try:
                return self._parse_non_object_content(content)
            except ValueError:
                pass

        try:
            json_text = self._extract_json_block(content)
        except ValueError:
            return self._parse_non_object_content(content)

        try:
            parsed = self._load_json_lenient(json_text)
        except ValueError:
            return self._parse_non_object_content(content)
        if not isinstance(parsed, dict):
            raise ValueError("LLM JSON response must be an object")

        summary = str(parsed.get("summary", "")).strip()

        if "files" in parsed and isinstance(parsed["files"], list):
            files = self._normalize_file_bundle(parsed["files"])
            playbook_yaml = ""
            for item in files:
                if item["path"] in {"site.yml", "playbook.yml"}:
                    playbook_yaml = item["content"]
                    break
            if not playbook_yaml:
                raise ValueError("files[] must include site.yml or playbook.yml entrypoint")
            self._assert_valid_playbook_yaml(playbook_yaml)
            return summary, playbook_yaml, files

        if "playbook_yaml_lines" in parsed:
            lines = parsed.get("playbook_yaml_lines", [])
            if not isinstance(lines, list):
                raise ValueError("playbook_yaml_lines must be a list")
            playbook_yaml = "\n".join(self._normalize_playbook_lines(self._coerce_content_lines(lines))).rstrip() + "\n"
            playbook_yaml = self._normalize_yaml_text(playbook_yaml)
            self._assert_valid_playbook_yaml(playbook_yaml)
            return summary, playbook_yaml, []

        if "playbook_yaml" in parsed:
            playbook_yaml = self._normalize_yaml_text(parsed["playbook_yaml"])
            self._assert_valid_playbook_yaml(playbook_yaml)
            return summary, playbook_yaml, []

        if "playbook_yaml_lines" in content:
            return self._parse_non_object_content(content)

        raise ValueError("Neither files nor playbook_yaml_lines nor playbook_yaml found")

    def _content_from_response(self, data: dict[str, Any]) -> str:
        content = data["choices"][0]["message"]["content"]
        if isinstance(content, list):
            text_parts = []
            for item in content:
                if isinstance(item, dict) and item.get("type") == "text":
                    text_parts.append(item.get("text", ""))
            return "\n".join(text_parts)
        return str(content)

    def _extract_stream_delta(self, data: dict[str, Any]) -> str:
        choices = data.get("choices") or []
        if not choices:
            return ""
        delta = choices[0].get("delta") or {}
        content = delta.get("content")
        if isinstance(content, list):
            return "".join(str(item.get("text", "")) for item in content if isinstance(item, dict))
        return str(content or "")

    async def stream_chat(
        self,
        messages: list[dict[str, str]],
        temperature: float = 0.2,
        response_format: dict[str, str] | None = None,
    ) -> AsyncIterator[str]:
        llm_settings = self.runtime_settings.get_llm_settings()
        payload = {
            "model": llm_settings.model,
            "messages": messages,
            "temperature": temperature,
            "stream": True,
        }
        if response_format:
            payload["response_format"] = response_format
        headers = {"Content-Type": "application/json", "Authorization": f"Bearer {llm_settings.api_key}"}
        url = f"{llm_settings.base_url}/chat/completions"
        logger.info("LLM streaming request url=%s model=%s", url, llm_settings.model)

        async with httpx.AsyncClient(timeout=120.0) as client:
            async with client.stream("POST", url, headers=headers, json=payload) as response:
                if response.is_error:
                    body = (await response.aread()).decode(response.encoding or "utf-8", errors="replace")
                    if self._is_model_not_found_error(response, body):
                        retry_payload = await self._retry_payload_with_available_model(client, payload, llm_settings.base_url, headers)
                        if retry_payload:
                            async with client.stream("POST", url, headers=headers, json=retry_payload) as retry_response:
                                if retry_response.is_error:
                                    retry_body = (await retry_response.aread()).decode(
                                        retry_response.encoding or "utf-8",
                                        errors="replace",
                                    )
                                    self._raise_for_llm_status(retry_response, retry_body)
                                async for line in self._iter_stream_lines(retry_response):
                                    yield line
                            return
                    self._raise_for_llm_status(response, body)
                async for line in self._iter_stream_lines(response):
                    yield line

    async def _iter_stream_lines(self, response: httpx.Response) -> AsyncIterator[str]:
        async for line in response.aiter_lines():
            if not line:
                continue
            if not line.startswith("data:"):
                continue
            raw = line.removeprefix("data:").strip()
            if raw == "[DONE]":
                break
            try:
                data = json.loads(raw)
            except json.JSONDecodeError:
                continue
            delta = self._extract_stream_delta(data)
            if delta:
                yield delta

    async def _chat_completion(
        self,
        messages: list[dict[str, str]],
        temperature: float,
        response_format: dict[str, str] | None = None,
        stream: bool | None = None,
    ) -> tuple[str, dict[str, Any]]:
        use_stream = self.stream_default if stream is None else stream
        llm_settings = self.runtime_settings.get_llm_settings()
        payload = {
            "model": llm_settings.model,
            "messages": messages,
            "temperature": temperature,
        }
        if response_format:
            payload["response_format"] = response_format
        headers = {"Content-Type": "application/json", "Authorization": f"Bearer {llm_settings.api_key}"}
        url = f"{llm_settings.base_url}/chat/completions"

        if use_stream:
            text_parts = []
            async for delta in self.stream_chat(messages, temperature=temperature, response_format=response_format):
                text_parts.append(delta)
            content = "".join(text_parts)
            return content, {"stream": True, "content": content}

        logger.info("LLM request url=%s model=%s", url, llm_settings.model)
        async with httpx.AsyncClient(timeout=120.0) as client:
            response = await client.post(url, headers=headers, json=payload)
            if response.is_error:
                body = response.text
                if self._is_model_not_found_error(response, body):
                    retry_payload = await self._retry_payload_with_available_model(client, payload, llm_settings.base_url, headers)
                    if retry_payload:
                        response = await client.post(url, headers=headers, json=retry_payload)
            self._raise_for_llm_status(response)
            data = response.json()
        return self._content_from_response(data), data

    async def generate(self, messages: list[dict[str, str]], stream: bool | None = None) -> LLMGenerateResult:
        use_stream = False if stream is None else stream
        content, raw_response = await self._chat_completion(
            messages,
            temperature=0.1,
            response_format={"type": "json_object"},
            stream=use_stream,
        )
        try:
            summary, playbook_yaml, files = self._parse_content(str(content))
        except Exception as exc:
            preview = str(content).strip()
            if len(preview) > 1200:
                preview = preview[:1200] + "..."
            raise ValueError(f"{exc}; LLM content preview: {preview}") from exc
        return LLMGenerateResult(summary=summary, playbook_yaml=playbook_yaml, raw_response=raw_response, files=files)

    async def chat(self, messages: list[dict[str, str]], temperature: float = 0.2, stream: bool | None = None) -> LLMRawResult:
        content, raw_response = await self._chat_completion(messages, temperature=temperature, stream=stream)
        return LLMRawResult(content=content, raw_response=raw_response)
