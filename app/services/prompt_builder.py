from app.models.job import Job
from app.services.runtime_settings import RuntimeSettingsService


class PromptBuilder:
    def __init__(self) -> None:
        self.runtime_settings = RuntimeSettingsService()

    def build_messages(self, job: Job, activity_context: str = "") -> list[dict[str, str]]:
        constraints = job.constraints or "none"
        output_mode = getattr(job, "output_mode", "auto")
        activity_section = f"""

Recent web console activity:
{activity_context}
""".rstrip() if activity_context else ""
        user_prompt = f"""
Job title: {job.title}
Inventory: {job.inventory}
Target group: {job.group_name}
Output mode: {output_mode}
Constraints:
{constraints}
{activity_section}

Request:
{job.prompt}

Important:
- hosts must use only {job.group_name}
- hosts: all is forbidden
- Choose the simplest structure that satisfies the request
- If output mode is playbook, return playbook_yaml_lines only
- If output mode is role, return files[] with site.yml and roles/<role_name>/*
- If output mode is auto, use playbook_yaml_lines for simple tasks and files[] for reusable roles, templates, handlers, defaults, or multi-file work
- For files[], every path must be relative, use forward slashes, and include site.yml as the entrypoint
- Return JSON only
""".strip()

        return [
            {"role": "system", "content": self.runtime_settings.get_prompt_settings().generation_system_prompt},
            {"role": "user", "content": user_prompt},
        ]
