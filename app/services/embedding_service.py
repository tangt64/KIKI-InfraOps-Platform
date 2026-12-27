from __future__ import annotations

from functools import lru_cache
import os
from pathlib import Path
from typing import Iterable

from app.core.config import get_settings


DEFAULT_EMBEDDING_MODEL = "intfloat/multilingual-e5-small"
DEFAULT_EMBEDDING_DIMENSIONS = 384


@lru_cache(maxsize=4)
def _load_model(model_name: str, device: str, cache_folder: str):
    try:
        from sentence_transformers import SentenceTransformer
    except ImportError as exc:
        raise RuntimeError(
            "sentence-transformers is required for semantic log embeddings"
        ) from exc
    return SentenceTransformer(
        model_name,
        device=device or None,
        cache_folder=cache_folder or None,
    )


class EmbeddingService:
    def __init__(
        self,
        model_name: str | None = None,
        dimensions: int | None = None,
        device: str | None = None,
        cache_folder: str | Path | None = None,
    ) -> None:
        settings = get_settings()
        self.model_name = model_name or os.getenv("EMBEDDING_MODEL", DEFAULT_EMBEDDING_MODEL)
        self.dimensions = dimensions or int(
            os.getenv("EMBEDDING_DIMENSIONS", str(DEFAULT_EMBEDDING_DIMENSIONS))
        )
        self.device = device if device is not None else os.getenv("EMBEDDING_DEVICE", "cpu")
        self.cache_folder = str(
            Path(cache_folder).resolve()
            if cache_folder
            else (settings.hf_home / "hub").resolve()
        )

    def encode_passages(self, texts: Iterable[str], batch_size: int = 16) -> list[list[float]]:
        return self._encode([f"passage: {text}" for text in texts], batch_size=batch_size)

    def encode_query(self, text: str) -> list[float]:
        vectors = self._encode([f"query: {text}"], batch_size=1)
        return vectors[0] if vectors else [0.0] * self.dimensions

    def _encode(self, texts: list[str], batch_size: int) -> list[list[float]]:
        if not texts:
            return []
        model = _load_model(self.model_name, self.device, self.cache_folder)
        encoded = model.encode(
            texts,
            batch_size=max(1, int(batch_size)),
            normalize_embeddings=True,
            show_progress_bar=False,
        )
        vectors = [vector.tolist() for vector in encoded]
        if vectors and len(vectors[0]) != self.dimensions:
            raise RuntimeError(
                f"Embedding dimension mismatch for {self.model_name}: "
                f"expected {self.dimensions}, got {len(vectors[0])}"
            )
        return vectors
