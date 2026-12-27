"""Encode one query using the existing configured embedding model."""
import json
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from app.services.embedding_service import EmbeddingService
from app.services.log_redactor import redact_sensitive_text


def main():
    request = json.load(sys.stdin)
    model = EmbeddingService(model_name=request["model"], dimensions=request["dimensions"])
    print(json.dumps(model.encode_query(redact_sensitive_text(request["query"]))))


if __name__ == "__main__":
    main()
