from __future__ import annotations

from datetime import UTC, datetime, timedelta
import json
from typing import Any

from sqlalchemy import text

from app.core.config import get_settings
from app.core.db import engine
from app.services.artifact_store import ArtifactStore
from app.services.embedding_service import EmbeddingService
from app.services.log_redactor import redact_sensitive_text


class LogVectorStore:
    def __init__(self) -> None:
        self.settings = get_settings()
        self.artifacts = ArtifactStore()

    @property
    def enabled(self) -> bool:
        backend = self.settings.rag_backend.strip().lower()
        return backend in {"auto", "pgvector"} and engine.dialect.name == "postgresql"

    def sync_json_index(self, job_id: str) -> int:
        if not self.enabled:
            return 0
        index_path = self.artifacts.job_dir(job_id) / "log_vector_index.json"
        payload = json.loads(index_path.read_text(encoding="utf-8"))
        dimensions = int(payload.get("dimensions") or 0)
        if dimensions != self.settings.embedding_dimensions:
            raise ValueError(
                f"pgvector dimension mismatch: expected {self.settings.embedding_dimensions}, got {dimensions}"
            )
        model = str(payload.get("model") or self.settings.embedding_model)
        chunks = payload.get("chunks") or []
        rows = []
        for item in chunks:
            vector = item.get("vector")
            if not isinstance(vector, list) or len(vector) != dimensions:
                continue
            rows.append(
                {
                    "job_id": job_id,
                    "filename": str(item.get("filename") or ""),
                    "start_line": int(item.get("start_line") or 0),
                    "end_line": int(item.get("end_line") or 0),
                    "model": model,
                    "content": redact_sensitive_text(str(item.get("text") or "")),
                    "embedding": self._vector_literal(vector),
                }
            )
        with engine.begin() as connection:
            connection.execute(
                text("DELETE FROM log_embeddings WHERE job_id = :job_id"),
                {"job_id": job_id},
            )
            if rows:
                connection.execute(
                    text(
                        """
                        INSERT INTO log_embeddings
                            (job_id, filename, start_line, end_line, model, content, embedding)
                        VALUES
                            (:job_id, :filename, :start_line, :end_line, :model, :content,
                             CAST(:embedding AS vector))
                        """
                    ),
                    rows,
                )
        return len(rows)

    def retrieve(self, job_id: str, query: str, limit: int) -> list[dict[str, Any]]:
        if not self.enabled:
            return []
        with engine.connect() as connection:
            model = connection.execute(
                text(
                    "SELECT model FROM log_embeddings "
                    "WHERE job_id = :job_id ORDER BY id LIMIT 1"
                ),
                {"job_id": job_id},
            ).scalar()
            if not model:
                return []
            query_vector = EmbeddingService(
                model_name=str(model),
                dimensions=self.settings.embedding_dimensions,
                device=self.settings.embedding_device,
            ).encode_query(redact_sensitive_text(query))
            rows = connection.execute(
                text(
                    """
                    SELECT filename, start_line, end_line, content,
                           1 - (embedding <=> CAST(:embedding AS vector)) AS score
                    FROM log_embeddings
                    WHERE job_id = :job_id
                    ORDER BY embedding <=> CAST(:embedding AS vector)
                    LIMIT :limit
                    """
                ),
                {
                    "job_id": job_id,
                    "embedding": self._vector_literal(query_vector),
                    "limit": max(1, min(int(limit), 50)),
                },
            ).mappings()
            return [
                {
                    "filename": row["filename"],
                    "start_line": row["start_line"],
                    "end_line": row["end_line"],
                    "text": redact_sensitive_text(row["content"]),
                    "score": round(float(row["score"] or 0), 4),
                }
                for row in rows
            ]

    def apply_retention(self) -> int:
        if not self.enabled:
            return 0
        cutoff = datetime.now(UTC) - timedelta(days=self.settings.embedding_retention_days)
        with engine.begin() as connection:
            result = connection.execute(
                text("DELETE FROM log_embeddings WHERE created_at < :cutoff"),
                {"cutoff": cutoff},
            )
        return int(result.rowcount or 0)

    @staticmethod
    def _vector_literal(vector: list[float]) -> str:
        return "[" + ",".join(f"{float(value):.8f}" for value in vector) + "]"
