"""Explicit GGUF download from a pinned Hugging Face repository revision."""
import argparse
import hashlib
import json
import re
from pathlib import Path


def validate(repo, revision, filename):
    if not re.fullmatch(r'[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+', repo):
        raise ValueError('repo must be owner/repository')
    if not re.fullmatch(r'[0-9a-f]{40}', revision):
        raise ValueError('revision must be an immutable 40-character commit SHA')
    if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]*\.gguf', filename):
        raise ValueError('filename must be a GGUF basename, not a path')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--repo', required=True)
    parser.add_argument('--revision', required=True)
    parser.add_argument('--filename', required=True)
    parser.add_argument('--directory', type=Path, default=Path('models'))
    parser.add_argument('--accept-license', action='store_true', help='Confirm you reviewed the model license')
    args = parser.parse_args()
    try:
        validate(args.repo, args.revision, args.filename)
    except ValueError as exc:
        parser.error(str(exc))
    if not args.accept_license:
        parser.error('Review the model license, then pass --accept-license')
    from huggingface_hub import hf_hub_download
    directory = args.directory.resolve()
    directory.mkdir(parents=True, exist_ok=True)
    # Never replace a user-supplied model silently.
    if (directory / args.filename).exists():
        parser.error('Destination already exists; use a new directory or reuse the existing model')
    path = Path(hf_hub_download(repo_id=args.repo, revision=args.revision,
                              filename=args.filename, local_dir=directory))
    digest = hashlib.sha256()
    with path.open('rb') as stream:
        if stream.read(4) != b'GGUF':
            raise ValueError('Downloaded file is not GGUF; do not deploy it')
        stream.seek(0)
        for chunk in iter(lambda: stream.read(1024 * 1024), b''):
            digest.update(chunk)
    manifest = dict(repo=args.repo, revision=args.revision, filename=args.filename,
                    sha256=digest.hexdigest(), bytes=path.stat().st_size)
    with (directory / (args.filename + '.manifest.json')).open('x', encoding='utf-8') as out:
        json.dump(manifest, out, indent=2)
    print(json.dumps(manifest, indent=2))
    print('Set LLAMA_MODEL_FILE=' + args.filename)


if __name__ == '__main__':
    main()
