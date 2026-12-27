import re
import unittest
from pathlib import Path

from jinja2 import Environment, FileSystemLoader


ROOT = Path(__file__).resolve().parents[1]
CONSOLE = ROOT / 'apps/kiki-infra-agent/Containers/kiki-web/templates'


class UnifiedLayoutTests(unittest.TestCase):
    def setUp(self):
        self.env = Environment(loader=FileSystemLoader([CONSOLE, ROOT / 'app/templates']))

    def test_common_navigation_is_used_by_both_layouts(self):
        for path in (ROOT / 'app/templates/base.html', CONSOLE / 'index.html'):
            self.assertIn('include "shared_header.html"', path.read_text(encoding='utf-8'))
        for page, target in [('main', '/main'), ('rag', '/rag'), ('console', '/console/')]:
            html = self.env.get_template('shared_header.html').render(active_page=page)
            self.assertEqual(html.count('aria-current="page"'), 1)
            self.assertIn(f'href="{target}" aria-current="page"', html)

    def test_every_menu_has_contextual_help(self):
        for page, title in [('login', '시작하기'), ('prompt', 'LLM 대화'),
                            ('rag', '로그 분석'), ('main', '자동화'), ('jobs', '작업'),
                            ('console', '연결'), ('nodes', 'VM 상태'),
                            ('terminal', '터미널'), ('settings', '설정')]:
            with self.subTest(page=page):
                html = self.env.get_template('menu_guide.html').render(active_page=page)
                self.assertIn(title + ' 사용법', html)
                self.assertIn('준비사항', html)
                self.assertEqual(html.count('<li>'), 3)
                self.assertEqual(html.count('<a href='), 8)
                self.assertNotIn(' open', html)

    def test_console_advanced_and_raw_details_are_collapsed(self):
        html = self.env.get_template('index.html').render(active_page='console')
        self.assertEqual(html.count('id="menu-guide"'), 1)
        self.assertIn('<details class="console-advanced">', html)
        self.assertEqual(html.count('<details class="diagnostic-details">'), 5)
        for target in re.findall(r'aria-controls="([^"]+)"', html):
            self.assertIn(f'id="{target}"', html)
        self.assertIn('window.location.hash.slice(1)', html)
        self.assertIn('section.hidden = !active', html)

    def test_incident_controls_and_participant_labels(self):
        env = Environment(loader=FileSystemLoader(ROOT / 'app/templates'))
        html = env.get_template('rag.html').render(active_page='rag', jobs=[])
        self.assertIn('aria-describedby="autonomy-safety-note"', html)
        self.assertNotRegex(html, r'type="checkbox"[^>]*checked')
        for label in ['장애 분석', '진단 검토', '조치 계획·실행 Gate', 'Runbook 실행', '역할 안내이며 실행 상태가 아닙니다']:
            self.assertIn(label, html)
        css = (ROOT / 'app/static/shell.css').read_text(encoding='utf-8')
        self.assertIn('#autonomy-form input[type="checkbox"] { width:18px; height:18px;', css)
        self.assertIn('#autonomy-result-box { margin-top:24px; }', css)
        self.assertIn('#autonomy-form { gap:20px 24px;', css)

    def test_advanced_pages_share_scoped_layout(self):
        for name in ('nodes', 'terminal', 'settings'):
            source = (ROOT / 'app/templates' / (name + '.html')).read_text(encoding='utf-8')
            self.assertIn('{% block main_class %}advanced-page{% endblock %}', source)
        css = (ROOT / 'app/static/shell.css').read_text(encoding='utf-8')
        self.assertIn('.kiki-header .nav-more { position:relative; margin:0;', css)
        self.assertIn('.kiki-header .nav-more > summary::-webkit-details-marker', css)
        self.assertIn('.advanced-page input[type=checkbox] { width:18px;', css)

    def test_console_has_no_duplicate_forms(self):
        html = self.env.get_template('index.html').render(active_page='console')
        for form in ['login-form', 'register-form', 'chat-form', 'ansible-ai-form',
                     'runner-form', 'logops-create-form', 'logops-action-form']:
            self.assertNotIn(f'id="{form}"', html)
        for target in ['/main', '/jobs', '/rag', '/prompt']:
            self.assertIn(f'href="{target}"', html)

    def test_console_dom_references_and_tabs_exist(self):
        html = self.env.get_template('index.html').render(active_page='console')
        ids = re.findall(r'\bid="([^"]+)"', html)
        self.assertEqual(len(ids), len(set(ids)), 'Duplicate element IDs')
        for target in re.findall(r'getElementById\("([^"]+)"\)', html):
            self.assertIn(target, ids)
        for tab in re.findall(r'data-tab="([^"]+)"', html):
            self.assertIn('tab-' + tab, ids)


if __name__ == '__main__':
    unittest.main()
