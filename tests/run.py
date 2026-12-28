#!/usr/bin/env python3
"""Runs the extension in a headless flint: usage tests/run.py [FLINT] (default: flint on the PATH).
The tools are real where this machine has them (gofmt, shellcheck: their tests are skipped
otherwise) and small shell scripts where the test is about where a tool is found."""
import os, shutil, subprocess, sys, tempfile, unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
FLINT = None
CONFIG = ('[files]\nrestore_session = false\nrestore_project = false\nformat_on_save = true\n[updates]\ncheck = false\n'
          '[git]\nenabled = false\n[ui]\nsidebar = false\nagents_panel = false\n[editor]\ncursor_blink = false\n')
UGLY = 'package main\nfunc main(){\nprintln("x")\n}\n'
TIDY = 'package main\n\nfunc main() {\n\tprintln("x")\n}\n'
# a formatter made of shell builtins only: the sandbox lets a project's tool start nothing else
FAKE = '#!/bin/sh\nwhile IFS= read -r line; do printf "%s;\\n" "$line"; done\n'


class Base(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.built = Path(tempfile.mkdtemp())
        target = {('Darwin', 'arm64'): 'macos-arm64', ('Linux', 'x86_64'): 'linux-x86_64'}.get((os.uname().sysname, os.uname().machine))
        if not target:
            raise unittest.SkipTest('no target for this machine')
        cls.ext = cls.built / 'exts/flint-editor/format'
        (cls.ext / 'bin').mkdir(parents=True)
        subprocess.run(['sh', 'tests/layout.sh', str(cls.ext)], cwd=ROOT, check=True)
        subprocess.run(['go', 'build', '-o', str(cls.ext / 'bin' / ('format-' + target)), '.'], cwd=ROOT, check=True,
                       env={**os.environ, 'CGO_ENABLED': '0'})

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.built, ignore_errors=True)

    def setUp(self):
        self.work = Path(tempfile.mkdtemp()).resolve()
        self.addCleanup(shutil.rmtree, self.work, True)
        self.proj = self.work / 'proj'
        self.state = self.work / 'state/flint/extensions/flint-editor--format'
        for d in (self.proj / '.flint', self.state, self.work / 'config/flint'):
            d.mkdir(parents=True)
        (self.work / 'config/flint/config').write_text(CONFIG)

    def choose(self, text, project=False):
        (self.proj / '.flint/format.ini' if project else self.state / 'format.ini').write_text(text)

    def run_flint(self, lines):
        script = self.work / 'script.txt'
        script.write_text('\n'.join(lines) + '\n')
        env = {**os.environ, 'HOME': str(self.work), 'XDG_CONFIG_HOME': str(self.work / 'config'), 'XDG_STATE_HOME': str(self.work / 'state')}
        out = subprocess.run([FLINT, str(self.proj), '--headless', '1000x600', '--scale', '1', '--extensions', str(self.built / 'exts'),
                              '--script', str(script)], env=env, capture_output=True, text=True, timeout=120)
        return out.stdout.splitlines()

    def need(self, program):
        if not shutil.which(program):
            self.skipTest(program + ' is not installed')



class Format(Base):
    def test_saving_formats_with_the_chosen_formatter(self):
        self.need('gofmt')
        self.choose('[formatters]\nGo = gofmt\n')
        f = self.proj / 'main.go'
        f.write_text(UGLY)
        out = self.run_flint(['open %s' % f, 'wait 1500', 'cmd save', 'wait 1500', 'print-toast'])
        self.assertEqual(f.read_text(), TIDY)
        self.assertIn('toast=Saved', out)

    def test_no_choice_leaves_the_file_alone(self):
        self.need('gofmt')
        f = self.proj / 'main.go'
        f.write_text(UGLY)
        out = self.run_flint(['open %s' % f, 'wait 1500', 'cmd save', 'wait 1500', 'print-toast'])
        self.assertEqual(f.read_text(), UGLY)
        self.assertIn('toast=Saved', out)       # and no "choose a formatter": the extension claims nothing

    def test_the_projects_choice_wins(self):
        self.need('gofmt')
        self.choose('[formatters]\nGo = gofmt\n')
        self.choose('[formatters]\nGo = off\n', project=True)
        f = self.proj / 'main.go'
        f.write_text(UGLY)
        self.run_flint(['open %s' % f, 'wait 1500', 'cmd save', 'wait 1500'])
        self.assertEqual(f.read_text(), UGLY)

    def test_a_file_the_formatter_refuses_is_saved_as_it_is(self):
        self.need('gofmt')
        self.choose('[formatters]\nGo = gofmt\n')
        f = self.proj / 'main.go'
        f.write_text('package main\nfunc main( {\n')
        out = self.run_flint(['open %s' % f, 'wait 1500', 'cmd format_document', 'wait 1500', 'print-toast'])
        self.assertEqual(f.read_text(), 'package main\nfunc main( {\n')
        self.assertTrue([l for l in out if l.startswith('toast=gofmt: ')], out)

    def test_the_projects_own_tool_is_used(self):
        tool = self.proj / 'node_modules/.bin/prettier'
        tool.parent.mkdir(parents=True)
        tool.write_text(FAKE)
        tool.chmod(0o755)
        self.choose('[formatters]\nJSON = prettier\n')
        f = self.proj / 'data.json'
        f.write_text('{"a":1}\n')
        self.run_flint(['open %s' % f, 'wait 1500', 'cmd save', 'wait 1500'])
        self.assertEqual(f.read_text(), '{"a":1};\n')

    def test_a_chosen_tool_that_is_nowhere_formats_nothing(self):
        self.choose('[formatters]\nLua = stylua\n')
        if shutil.which('stylua'):
            self.skipTest('stylua is installed')
        f = self.proj / 'a.lua'
        f.write_text('x=1\n')
        out = self.run_flint(['open %s' % f, 'wait 1500', 'cmd save', 'wait 1500', 'print-toast'])
        self.assertEqual(f.read_text(), 'x=1\n')
        self.assertIn('toast=Saved', out)

    def test_linter_problems_reach_flint(self):
        self.need('shellcheck')
        self.choose('[linters]\nShell = shellcheck\n')
        f = self.proj / 'run.sh'
        f.write_text('#!/bin/sh\necho $1\n')
        out = self.run_flint(['open %s' % f, 'wait 2500', 'print-file-diagnostics'])
        self.assertEqual(out, ['problem path=%s line=2 col=6 end=2:8 severity=info code=shellcheck(SC2086) source=flint-editor/format '
                               'message=Double quote to prevent globbing and word splitting.' % f])

    def test_saving_lints_again(self):
        self.need('shellcheck')
        self.choose('[linters]\nShell = shellcheck\n')
        f = self.proj / 'run.sh'
        f.write_text('#!/bin/sh\necho hi\n')
        out = self.run_flint(['open %s' % f, 'wait 2000', 'print-file-diagnostics', 'key ctrl+End', 'type echo $1', 'key Return',
                              'cmd save', 'wait 2500', 'print-file-diagnostics'])
        problems = [l for l in out if l.startswith('problem ')]
        self.assertEqual(len(problems), 1, out)
        self.assertIn('line=3 ', problems[0])


class Page(Base):
    """flint's Formatters & Linters page, which this extension fills (needs a flint that has it)."""

    def setUp(self):
        super().setUp()
        # the registry as the extension keeps it, fresh: nothing is fetched
        shutil.copy(ROOT / 'tests/data/mason-registry.json', self.state / 'mason-registry.json')
        (self.state / 'mason-registry.json.release').write_text('2026-12-01T00-00-00\n2026-12-01\n')
        self.f = self.proj / 'main.go'
        self.f.write_text(UGLY)
        self.open = ['open %s' % self.f, 'wait 1500', 'tools-page', 'wait 4000']

    def rows(self, out):
        return {l.split()[0]: l for l in out if ' lang=' in l and ' path=' in l}

    def test_the_page_lists_what_is_here_and_the_registry(self):
        self.need('gofmt')
        out = self.run_flint([*self.open, 'print-code-tools', 'print-lsp-page', 'print-code-tools-catalog'])
        if 'unknown command' in ' '.join(out):
            self.skipTest('this flint has no Formatters & Linters page')
        rows = self.rows(out)
        self.assertIn('gofmt found lang=Go name=gofmt ', rows['gofmt'])
        self.assertIn('source=Formatter · on your PATH', rows['gofmt'])
        self.assertIn('registry:mason-registry registry lang=- name=mason-registry version=2026-12-01T00-00-00', rows['registry:mason-registry'])
        self.assertIn('tag=mason-registry 2026-12-01T00-00-00', out)
        self.assertTrue([l for l in out if l.startswith('stylua available desc=Formatter: ')], out)
        self.assertTrue([l for l in out if l.startswith('button Registries 1 ')], out)

    def test_use_chooses_the_tool_and_makes_it_the_default_formatter(self):
        self.need('gofmt')
        out = self.run_flint([*self.open, 'code-tool-action use gofmt', 'wait 1500', 'print-code-tools', 'print-providers',
                              'open %s' % self.f, 'cmd save', 'wait 1500'])
        self.assertEqual(self.f.read_text(), TIDY)
        self.assertEqual((self.state / 'format.ini').read_text(), '[formatters]\nGo = gofmt\n')
        self.assertIn('gofmt running lang=Go ', self.rows(out)['gofmt'])
        self.assertIn('format.Go = flint-editor/format', ' '.join(out))
        # and turning it off takes both back
        out = self.run_flint([*self.open, 'code-tool-action disable gofmt', 'wait 1500', 'print-code-tools', 'print-providers'])
        self.assertNotIn('Go = gofmt', (self.state / 'format.ini').read_text())
        self.assertIn('gofmt found ', self.rows(out)['gofmt'])
        self.assertNotIn('format.Go', ' '.join(out))

    def test_the_by_language_table_chooses_and_clears(self):
        self.need('gofmt')
        self.need('shellcheck')
        out = self.run_flint([*self.open, 'print-code-tools'])
        rows = self.rows(out)
        if 'lang:Go' not in rows:
            self.skipTest('this flint has no By language table')
        self.assertIn('lang:Go language lang=Go name=Go version=- ', rows['lang:Go'])
        options = rows['lang:Go'].split(' source=')[1].split(' path=')[0].split(',')
        n = options.index('gofmt') + 1
        out = self.run_flint([*self.open, 'code-tool-action format-%d lang:Go' % n, 'code-tool-action lint-1 lang:Shell',
                              'wait 1500', 'print-code-tools', 'print-providers'])
        text = (self.state / 'format.ini').read_text()
        self.assertIn('[formatters]\nGo = gofmt\n', text)
        self.assertIn('[linters]\nShell = shellcheck\n', text)
        rows = self.rows(out)
        self.assertIn(' version=gofmt ', rows['lang:Go'])
        self.assertIn('*gofmt', rows['lang:Go'])
        self.assertIn(' latest=shellcheck ', rows['lang:Shell'])
        self.assertIn('format.Go = flint-editor/format', ' '.join(out))
        # None, and the same linter again, take them back
        out = self.run_flint([*self.open, 'code-tool-action format-0 lang:Go', 'code-tool-action lint-1 lang:Shell', 'wait 1500',
                              'print-code-tools', 'print-providers'])
        text = (self.state / 'format.ini').read_text()
        self.assertNotIn('gofmt', text)
        self.assertNotIn('shellcheck', text)
        self.assertNotIn('format.Go', ' '.join(out))

    def test_a_linter_is_added_to_its_languages(self):
        self.need('shellcheck')
        self.run_flint([*self.open, 'code-tool-action use shellcheck', 'wait 1500'])
        self.assertEqual((self.state / 'format.ini').read_text(), '[linters]\nShell = shellcheck\n')

    def test_a_registry_in_the_project_adds_its_tools_and_can_be_removed(self):
        reg = self.proj / 'tools-registry'
        reg.mkdir()
        (reg / 'registry.json').write_text('[{"name":"acmefmt","description":"Acme formatter","languages":["Go"],"categories":["Formatter"],'
                                           '"source":{"id":"pkg:golang/example.com/acme/fmt@v1.2.0"},"bin":{"acmefmt":"golang:acmefmt"},'
                                           '"flint":{"format":["-"]}}]')
        add = ['lsp-page-tab registries', 'code-tool-action add-registry -', 'wait 600', 'type %s' % reg, 'key Return', 'wait 1500']
        out = self.run_flint([*self.open, *add, 'print-toast', 'print-lsp-page', 'print-code-tools-catalog'])
        self.assertIn('toast=Registry tools-registry added: 1 package', out)
        self.assertEqual((self.state / 'registries.ini').read_text().splitlines()[-1], 'tools-registry = %s' % reg)
        self.assertTrue([l for l in out if l.startswith('registry registry:tools-registry ')], out)
        self.assertTrue([l for l in out if l.startswith('button Remove ')], out)
        self.assertTrue([l for l in out if l.startswith('acmefmt available desc=Formatter: Acme formatter langs=Go ') and 'tools-registry' in l], out)
        out = self.run_flint([*self.open, 'code-tool-action remove registry:tools-registry', 'wait 1500', 'print-code-tools', 'print-code-tools-catalog'])
        self.assertNotIn('tools-registry =', (self.state / 'registries.ini').read_text())
        self.assertNotIn('registry:tools-registry', self.rows(out))
        self.assertFalse([l for l in out if l.startswith('acmefmt ')], out)

    def test_a_registry_that_cannot_be_read_is_not_added(self):
        out = self.run_flint([*self.open, 'code-tool-action add-registry -', 'wait 600', 'type http://example.com/registry.json', 'key Return',
                              'wait 1200', 'print-toast'])
        self.assertIn("toast=a registry's address is an https URL, or a folder or file on this machine", out)
        self.assertFalse((self.state / 'registries.ini').exists())


if __name__ == '__main__':
    if len(sys.argv) > 1 and not sys.argv[1].startswith('-') and os.path.exists(sys.argv[1]):
        FLINT = sys.argv.pop(1)
    FLINT = FLINT or shutil.which('flint')
    if not FLINT:
        sys.exit('no flint: tests/run.py FLINT')
    unittest.main()
