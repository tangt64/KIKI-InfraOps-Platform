import json
import re
from dataclasses import dataclass

from app.services.artifact_store import ArtifactStore
from app.services.embedding_service import EmbeddingService
from app.services.log_redactor import redact_sensitive_text
from app.services.log_vector_store import LogVectorStore


CHUNK_SIZE = 80
CHUNK_OVERLAP = 12
MAX_CHUNKS = 8
TOKEN_RE = re.compile(r"[A-Za-z0-9_.:/-]+")


@dataclass
class LogChunk:
    filename: str
    start_line: int
    end_line: int
    score: float
    text: str


class LogRagService:
    def __init__(self) -> None:
        self.artifacts = ArtifactStore()
        self.vector_store = LogVectorStore()

    def retrieve(self, job_id: str, query: str, limit: int = MAX_CHUNKS) -> list[LogChunk]:
        try:
            stored = self.vector_store.retrieve(job_id, query, limit)
        except Exception:
            stored = []
        if stored:
            return [
                LogChunk(
                    filename=item["filename"],
                    start_line=item["start_line"],
                    end_line=item["end_line"],
                    score=item["score"],
                    text=item["text"],
                )
                for item in stored
            ]
        indexed = self._retrieve_from_vector_index(job_id, query, limit)
        if indexed:
            return indexed

        query_terms = self._terms(query)
        chunks: list[LogChunk] = []
        for path in sorted(self.artifacts.job_dir(job_id).glob("*.log")):
            lines = path.read_text(encoding="utf-8", errors="replace").splitlines()
            step = max(1, CHUNK_SIZE - CHUNK_OVERLAP)
            for start in range(0, len(lines), step):
                selected = lines[start:start + CHUNK_SIZE]
                if not selected:
                    continue
                text = redact_sensitive_text("\n".join(selected))
                score = self._score(text, query_terms)
                if score > 0:
                    chunks.append(
                        LogChunk(
                            filename=path.name,
                            start_line=start + 1,
                            end_line=start + len(selected),
                            score=score,
                            text=text,
                        )
                    )
        return sorted(chunks, key=lambda item: item.score, reverse=True)[:limit]

    def build_context(self, job_id: str, query: str, limit: int = MAX_CHUNKS) -> str:
        chunks = self.retrieve(job_id, query, limit=limit)
        if not chunks:
            return ""

        sections = []
        for chunk in chunks:
            sections.append(
                f"File: {chunk.filename} lines {chunk.start_line}-{chunk.end_line} score={chunk.score}\n{chunk.text}"
            )
        return "\n\n---\n\n".join(sections)

    def _terms(self, text: str) -> set[str]:
        terms = {token.lower() for token in TOKEN_RE.findall(text)}
        return {term for term in terms if len(term) >= 3}

    def _score(self, text: str, query_terms: set[str]) -> int:
        lowered = text.lower()
        score = sum(1 for term in query_terms if term in lowered)
        for marker in ("error", "failed", "fatal", "exception", "traceback", "unreachable", "denied", "timeout"):
            if marker in lowered:
                score += 3
        return score

    def _retrieve_from_vector_index(self, job_id: str, query: str, limit: int) -> list[LogChunk]:
        index_path = self.artifacts.job_dir(job_id) / "log_vector_index.json"
        if not index_path.exists():
            return []

        try:
            payload = json.loads(index_path.read_text(encoding="utf-8"))
        except json.JSONDecodeError:
            return []

        dimensions = int(payload.get("dimensions") or 0)
        if dimensions <= 0:
            return []

        query_terms = self._terms(query)
        model_name = str(payload.get("model") or "")
        if not model_name:
            return []
        try:
            query_vector = EmbeddingService(
                model_name=model_name,
                dimensions=dimensions,
            ).encode_query(redact_sensitive_text(query))
        except (RuntimeError, OSError, ValueError):
            return []
        chunks: list[LogChunk] = []
        for item in payload.get("chunks", []):
            vector = item.get("vector")
            if not isinstance(vector, list):
                continue

            text = redact_sensitive_text(str(item.get("text", "")))
            vector_score = sum(float(left) * float(right) for left, right in zip(query_vector, vector))
            keyword_score = self._score(text, query_terms)
            score = vector_score + keyword_score
            if score <= 0:
                continue

            chunks.append(
                LogChunk(
                    filename=str(item.get("filename", "")),
                    start_line=int(item.get("start_line", 0)),
                    end_line=int(item.get("end_line", 0)),
                    score=round(score, 4),
                    text=text,
                )
            )

        return sorted(chunks, key=lambda item: item.score, reverse=True)[:limit]
