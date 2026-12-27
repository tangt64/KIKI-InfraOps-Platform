from dataclasses import dataclass, field
from pathlib import Path
import re

from app.services.artifact_store import ArtifactStore


LOG_FILE_PATTERN = "*.log"
TAIL_LIMIT = 80
SIGNIFICANT_LIMIT = 40

ERROR_PATTERNS = ("error", "fatal", "failed", "unreachable", "traceback", "exception")
WARNING_PATTERNS = ("warning", "warn", "deprecated", "skipping")
SUCCESS_PATTERNS = ("ok:", "changed:", "success", "passed")
ANSIBLE_RECAP_RE = re.compile(
    r"(?P<host>\S+)\s*:\s*ok=(?P<ok>\d+)\s+changed=(?P<changed>\d+)\s+"
    r"unreachable=(?P<unreachable>\d+)\s+failed=(?P<failed>\d+)\s+"
    r"skipped=(?P<skipped>\d+)\s+rescued=(?P<rescued>\d+)\s+ignored=(?P<ignored>\d+)"
)


@dataclass
class LogFileAnalysis:
    filename: str
    line_count: int = 0
    error_count: int = 0
    warning_count: int = 0
    success_count: int = 0
    recent_lines: list[str] = field(default_factory=list)
    significant_lines: list[str] = field(default_factory=list)
    recap: dict[str, dict[str, int]] = field(default_factory=dict)


@dataclass
class JobLogAnalysis:
    job_id: str
    log_count: int
    total_lines: int
    error_count: int
    warning_count: int
    success_count: int
    status: str
    files: list[LogFileAnalysis]


class LogAnalyzerService:
    def __init__(self) -> None:
        self.artifacts = ArtifactStore()

    def analyze(self, job_id: str) -> JobLogAnalysis:
        job_dir = self.artifacts.job_dir(job_id)
        files = [self._analyze_file(path) for path in sorted(job_dir.glob(LOG_FILE_PATTERN))]
        error_count = sum(item.error_count for item in files)
        warning_count = sum(item.warning_count for item in files)
        success_count = sum(item.success_count for item in files)
        total_lines = sum(item.line_count for item in files)

        if not files:
            status = "no_logs"
        elif error_count > 0:
            status = "needs_attention"
        elif warning_count > 0:
            status = "warnings"
        else:
            status = "healthy"

        return JobLogAnalysis(
            job_id=job_id,
            log_count=len(files),
            total_lines=total_lines,
            error_count=error_count,
            warning_count=warning_count,
            success_count=success_count,
            status=status,
            files=files,
        )

    def _analyze_file(self, path: Path) -> LogFileAnalysis:
        text = path.read_text(encoding="utf-8", errors="replace")
        lines = text.splitlines()
        analysis = LogFileAnalysis(filename=path.name, line_count=len(lines), recent_lines=lines[-TAIL_LIMIT:])

        for index, line in enumerate(lines, start=1):
            lowered = line.lower()
            match = ANSIBLE_RECAP_RE.search(line)
            if match:
                counts = match.groupdict()
                has_error = int(counts["failed"]) > 0 or int(counts["unreachable"]) > 0
                has_warning = int(counts["rescued"]) > 0 or int(counts["ignored"]) > 0
                has_success = not has_error and int(counts["ok"]) > 0
            else:
                has_error = any(pattern in lowered for pattern in ERROR_PATTERNS)
                has_warning = any(pattern in lowered for pattern in WARNING_PATTERNS)
                has_success = any(pattern in lowered for pattern in SUCCESS_PATTERNS)

            if has_error:
                analysis.error_count += 1
            if has_warning:
                analysis.warning_count += 1
            if has_success:
                analysis.success_count += 1
            if (has_error or has_warning) and len(analysis.significant_lines) < SIGNIFICANT_LIMIT:
                analysis.significant_lines.append(f"{index}: {line}")

            match = ANSIBLE_RECAP_RE.search(line)
            if match:
                values = match.groupdict()
                host = values.pop("host")
                analysis.recap[host] = {key: int(value) for key, value in values.items()}

        return analysis
