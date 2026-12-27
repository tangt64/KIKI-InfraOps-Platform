"""Verify llama.cpp readiness, alias and a minimal chat completion."""
import argparse
import json
import urllib.request


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--url', default='http://127.0.0.1:8080')
    args = parser.parse_args()
    base = args.url.rstrip('/')
    for route in ['/health', '/v1/models']:
        with urllib.request.urlopen(base + route, timeout=30) as r:
            payload = json.load(r)
        if route.endswith('models'):
            assert any(m['id'] == 'kiki-ops' for m in payload['data']), 'Model alias mismatch'
        print(route + ': OK')
    body = json.dumps(dict(model='kiki-ops', messages=[dict(role='user', content='Reply OK')],
                           max_tokens=16, stream=False)).encode()
    req = urllib.request.Request(base + '/v1/chat/completions', data=body,
                                 headers={'Content-Type': 'application/json'})
    with urllib.request.urlopen(req, timeout=180) as r:
        result = json.load(r)
    assert result.get('choices'), 'No completion choices'
    print('/v1/chat/completions: OK')


if __name__ == '__main__':
    main()
