"""Observable coverage checks, not a probability of diagnostic correctness."""
from datetime import datetime
import re


def assess_quality(events, metadata=None):
    metadata = metadata or {}
    times = []
    for event in events:
        stamp = event.timestamp or event.message.split(' ', 1)[0]
        try:
            dt = datetime.fromisoformat(stamp.replace('Z', '+00:00'))
            if dt.tzinfo is not None:
                times.append(dt)
        except (ValueError, TypeError):
            pass
    notes = []
    if not events:
        notes.append('분석할 로그가 없습니다.')
    if events and len(times) < len(events) * .8:
        notes.append('시각을 해석하지 못한 로그가 있어 실제 수집 범위를 확인하기 어렵습니다.')
    concentrated = len(times) >= 10 and (max(times) - min(times)).total_seconds() <= 1
    if concentrated:
        notes.append('로그가 동일 시각에 편중되어 현재 장애를 판단하기 어렵습니다.')
    boot = concentrated and sum('kernel:' in e.message for e in events) >= len(events) * .5
    if boot:
        notes.append('커널 부팅 메시지에 편중된 자료입니다. 현재 서비스 실패 로그를 추가 확인하세요.')
    limit = metadata.get('line_limit')
    if isinstance(limit, int) and len(events) >= limit:
        notes.append('요청한 줄 수 한도에 도달했습니다. 전체 기간을 포함한다는 의미는 아닙니다.')
    if any('수집 용량 제한' in e.message for e in events):
        notes.append('수집 용량 제한으로 일부 로그가 생략됐습니다.')
    insufficient = not events or concentrated or len(times) < len(events) * .8
    return {'status': 'insufficient' if insufficient else 'limited',
            'label': '부족' if insufficient else '제한된 로그 근거',
            'start': min(times).isoformat() if times else '',
            'end': max(times).isoformat() if times else '',
            'timestamp_count': len(times), 'event_count': len(events),
            'requested_hours': metadata.get('hours'), 'line_limit': limit,
            'node_id': metadata.get('node_id', ''), 'boot_only': boot,
            'notes': notes or ['로그만으로 원인 확정은 불가합니다. 현재 상태와 교차 확인하세요.']}


def adviser_text_valid(content):
    if not isinstance(content, str) or len(content.strip()) < 30:
        return False
    lines = [re.sub(r'^[\s#*\d.\-]+', '', line).strip() for line in content.splitlines()]
    lines = [line for line in lines if len(line) > 20]
    if len(lines) >= 4 and len(set(lines)) / len(lines) < .65:
        return False
    # Detect repeated prose even when each line uses a different numbered prefix.
    chunks = [content[i:i+70] for i in range(max(0, len(content)-69))]
    counts = {}
    for chunk in chunks:
        counts[chunk] = counts.get(chunk, 0) + 1
        if counts[chunk] >= 3:
            return False
    return True
