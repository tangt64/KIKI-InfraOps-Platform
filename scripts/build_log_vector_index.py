import argparse
import json
import os
from pathlib import Path
import sys

ROOT_DIR = Path(__file__).resolve().parents[1]
if str(ROOT_DIR) not in sys.path:
    sys.path.insert(0, str(ROOT_DIR))

from app.services.embedding_service import (
    DEFAULT_EMBEDDING_DIMENSIONS,
    DEFAULT_EMBEDDING_MODEL,
    EmbeddingService,
)
from app.services.log_redactor import redact_sensitive_text



def iter_log_chunks(job_dir: Path, chunk_size: int, chunk_overlap: int):
    step = max(1, chunk_size - chunk_overlap)
    for path in sorted(job_dir.rglob("*.log")):
        if path.name == "llm_log_fix_error.log":
            continue
        lines = path.read_text(encoding="utf-8", errors="replace").splitlines()
        for start in range(0, len(lines), step):
            selected = lines[start:start + chunk_size]
            if not selected:
                continue
            yield {
                "filename": str(path.relative_to(job_dir)).replace("\\", "/"),
                "start_line": start + 1,
                "end_line": start + len(selected),
                "text": redact_sensitive_text("\n".join(selected)),
            }


def main() -> None:
    parser = argparse.ArgumentParser(description="Build a lightweight vector index for job logs.")
    parser.add_argument("--job-dir", required=True)
    parser.add_argument("--output", required=True)
    parser.add_argument(
        "--model",
        default=os.getenv("EMBEDDING_MODEL", DEFAULT_EMBEDDING_MODEL),
    )
    parser.add_argument(
        "--dimensions",
        type=int,
        default=int(os.getenv("EMBEDDING_DIMENSIONS", str(DEFAULT_EMBEDDING_DIMENSIONS))),
    )
    parser.add_argument("--device", default=os.getenv("EMBEDDING_DEVICE", "cpu"))
    parser.add_argument("--batch-size", type=int, default=16)
    parser.add_argument("--chunk-size", type=int, default=80)
    parser.add_argument("--chunk-overlap", type=int, default=12)
    args = parser.parse_args()

    job_dir = Path(args.job_dir).resolve()
    chunks = list(iter_log_chunks(job_dir, args.chunk_size, args.chunk_overlap))
    embedder = EmbeddingService(
        model_name=args.model,
        dimensions=args.dimensions,
        device=args.device,
    )
    vectors = embedder.encode_passages(
        [str(chunk["text"]) for chunk in chunks],
        batch_size=args.batch_size,
    )
    for chunk, vector in zip(chunks, vectors):
        chunk["vector"] = [round(float(value), 7) for value in vector]

    payload = {
        "version": 2,
        "embedding": "sentence-transformers",
        "model": args.model,
        "dimensions": args.dimensions,
        "chunk_size": args.chunk_size,
        "chunk_overlap": args.chunk_overlap,
        "chunk_count": len(chunks),
        "chunks": chunks,
    }

    output = Path(args.output)
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"wrote {len(chunks)} chunks to {output}")


if __name__ == "__main__":
    main()
