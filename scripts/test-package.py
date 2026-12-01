#!/usr/bin/env python3
"""Regression test for scripts/package.sh: macOS/editor junk already in an extension's source tree must never
land in the package tarball (issue #99). A small declarative extension (no runtime, so no Go toolchain needed)
is staged in a temp directory with copies of the packaging scripts; ._* AppleDouble files, .DS_Store and a
__pycache__ directory are planted under skills/ and assistant/, and the built tarball is inspected.

Run: python3 -I scripts/test-package.py
"""
import importlib.util
import json
import pathlib
import shutil
import subprocess
import tarfile
import tempfile
import unittest

REPO = pathlib.Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location('manifest', pathlib.Path(__file__).with_name('manifest.py'))
manifest = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(manifest)
_cf_spec = importlib.util.spec_from_file_location('config_form', pathlib.Path(__file__).with_name('config_form.py'))
config_form = importlib.util.module_from_spec(_cf_spec)
_cf_spec.loader.exec_module(config_form)
_cat_spec = importlib.util.spec_from_file_location('catalog', pathlib.Path(__file__).with_name('catalog.py'))
catalog = importlib.util.module_from_spec(_cat_spec)
_cat_spec.loader.exec_module(catalog)

EXT_ID = 'starter-kit'
# Junk planted in the source tree: every basename here must be filtered out by scripts/package.sh.
JUNK = [
    'skills/._SKILL.md',
    'skills/.DS_Store',
    'skills/weekly-review/._SKILL.md',
    'skills/weekly-review/__pycache__/mod.pyc',
    'assistant/.DS_Store',
    'assistant/._answer-style.md',
    'assets/.DS_Store',
    'assets/._icon.png',
    'l10n/._en.json',
]
# Real files that must still ship despite the exclusions.
KEEP = [
    'skills/weekly-review/SKILL.md',
    'assistant/answer-style.md',
    'l10n/en.json',
]
# Names that look like junk but must NOT be matched by the basename patterns (no prefix/glob over-reach).
NEAR_MISS = [
    'skills/weekly-review/my._keep',
    'skills/.DS_Store.bak',
    'skills/__pycache__old/note.txt',
]


# Independent oracle for tar members: written from the issue text, not from manifest.is_junk, so a shared
# pattern bug cannot make both the exclusion and its test green together.
def _is_junk_entry(part):
    return part == '.DS_Store' or part == '__pycache__' or part.startswith('._')


class PackageJunkTests(unittest.TestCase):
    def setUp(self):
        self.tmp = pathlib.Path(tempfile.mkdtemp())
        (self.tmp / 'scripts').mkdir()
        (self.tmp / 'extensions').mkdir()
        # package.sh invokes manifest.py, which shares version validation with catalog.py.
        for name in ('package.sh', 'manifest.py', 'catalog.py', 'config_form.py', 'icons.py'):
            shutil.copy2(REPO / 'scripts' / name, self.tmp / 'scripts' / name)
        shutil.copytree(REPO / 'extensions' / EXT_ID, self.tmp / 'extensions' / EXT_ID)
        ext = self.tmp / 'extensions' / EXT_ID
        (ext / 'l10n').mkdir()
        (ext / 'l10n/en.json').write_text(json.dumps({'name': 'Starter kit'}))
        for rel in JUNK + NEAR_MISS:
            p = ext / rel
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_bytes(b'junk')
        self.addCleanup(shutil.rmtree, self.tmp)

    def test_junk_planted_in_source_never_lands_in_tarball(self):
        r = subprocess.run(['bash', 'scripts/package.sh', EXT_ID], cwd=self.tmp,
                           capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr + r.stdout)
        version = json.loads((self.tmp / 'extensions' / EXT_ID / manifest.NEW).read_text())['version']
        tarball = self.tmp / 'dist' / ('%s-%s.tar.gz' % (EXT_ID, version))
        self.assertTrue(tarball.is_file())
        with tarfile.open(tarball, 'r:gz') as t:
            names = t.getnames()
            with t.extractfile(f'{EXT_ID}/l10n/en.json') as translation:
                self.assertEqual(json.load(translation), {'name': 'Starter kit'})
        # No path component is a junk name: catches files and excluded directories at every depth.
        for n in names:
            for part in n.split('/'):
                self.assertFalse(_is_junk_entry(part), 'junk entry in tarball: %s' % n)
        members = {n.split('/', 1)[1] for n in names if '/' in n}
        for rel in KEEP + NEAR_MISS + ['persona-extension.json', 'persona-plugin.json']:
            self.assertIn(rel, members)
        # The junk really was in the source tree, so the tar flags did the filtering (not an empty fixture).
        for rel in JUNK:
            self.assertTrue((self.tmp / 'extensions' / EXT_ID / rel).is_file(), rel)


class MontereyPackageTests(unittest.TestCase):
    def test_darwin_hook_manager_and_worker_use_a_monterey_toolchain(self):
        with tempfile.TemporaryDirectory() as work:
            root = pathlib.Path(work)
            (root / 'scripts').mkdir()
            for name in ('package.sh', 'manifest.py', 'catalog.py', 'config_form.py', 'icons.py'):
                shutil.copy2(REPO / 'scripts' / name, root / 'scripts' / name)
            for extension in ('agent-bypass-allow', 'ats'):
                with self.subTest(extension=extension):
                    src = root / 'extensions' / extension
                    src.mkdir(parents=True)
                    shutil.copy2(REPO / 'extensions' / extension / 'go.mod', src / 'go.mod')
                    (src / 'main.go').write_text('package main\n\nfunc main() {}\n')
                    m = json.loads((REPO / 'extensions' / extension / manifest.NEW).read_text())
                    command = {platform: path for platform, path in m['runtime']['command'].items()
                               if platform.startswith('darwin-')}
                    self.assertEqual(set(command), {'darwin-amd64', 'darwin-arm64'})
                    m['runtime']['command'] = command
                    m['node']['command'] = command
                    (src / manifest.NEW).write_text(json.dumps(m))
                    r = subprocess.run(['bash', 'scripts/package.sh', extension], cwd=root,
                                       capture_output=True, text=True, timeout=300)
                    self.assertEqual(r.returncode, 0, r.stderr + r.stdout)
                    archive = root / 'dist' / f"{extension}-{m['version']}.tar.gz"
                    with tarfile.open(archive, 'r:gz') as package:
                        for path in command.values():
                            binary = root / pathlib.Path(path).name
                            binary.write_bytes(package.extractfile(f'{extension}/{path}').read())
                            version = subprocess.check_output(['go', 'version', str(binary)], text=True)
                            self.assertRegex(version, r'\bgo1\.26\.\d+\b')


class LooksPackageTests(unittest.TestCase):
    """A looks extension's package holds every avatar and status-dot image its manifest names, under looks/."""

    def test_custom_looks_package_has_every_referenced_image(self):
        tmp = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, tmp)
        (tmp / 'scripts').mkdir()
        for name in ('package.sh', 'manifest.py', 'catalog.py', 'config_form.py', 'icons.py'):
            shutil.copy2(REPO / 'scripts' / name, tmp / 'scripts' / name)
        shutil.copytree(REPO / 'extensions' / 'custom-looks', tmp / 'extensions' / 'custom-looks')
        r = subprocess.run(['bash', 'scripts/package.sh', 'custom-looks'], cwd=tmp, capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr + r.stdout)
        m = json.loads((tmp / 'extensions' / 'custom-looks' / manifest.NEW).read_text())
        wanted = {p for _, p, _ in manifest.referenced(m)}
        self.assertEqual(len(wanted - {m.get('icon')}), 45)  # five looks, four avatar sizes and five dot states each
        with tarfile.open(tmp / 'dist' / ('custom-looks-%s.tar.gz' % m['version']), 'r:gz') as t:
            files = {n.name.split('/', 1)[1] for n in t.getmembers() if n.isfile()}
        self.assertLessEqual(wanted, files)
        self.assertFalse([f for f in files if not f.startswith(('looks/', 'assets/')) and f not in (manifest.NEW, manifest.OLD)])


def _assert_pre_section_strict_schema(schema):
    """Independent pre-section strict form check matching Persona Hub before nwverse/persona#14833."""
    if not schema:
        return
    allowed_describing = {'type', 'title', 'description', 'default', 'x-confirm'}
    allowed_by_type = {
        'string': {'enum', 'oneOf', 'format', 'x-os', 'pattern', 'minLength', 'maxLength'},
        'integer': {'enum', 'oneOf', 'minimum', 'maximum'},
        'number': {'enum', 'oneOf', 'minimum', 'maximum'},
        'boolean': set(),
        'array': {'items', 'minItems', 'maxItems', 'uniqueItems'},
        'object': {'properties', 'required'},
    }

    def walk(node, path):
        props = node.get('properties') or {}
        for name, spec in props.items():
            t = spec.get('type')
            if t not in allowed_by_type:
                raise ValueError('%s%s: unsupported type %r' % (path, name, t))
            unknown = set(spec) - allowed_describing - allowed_by_type[t]
            if unknown:
                raise ValueError('%s%s: unknown pre-section keys %r' % (path, name, sorted(unknown)))
            if t == 'object':
                walk(spec, path + name + '.')
            elif t == 'array' and isinstance(spec.get('items'), dict):
                item = spec['items']
                item_unknown = set(item) - allowed_describing - allowed_by_type.get(item.get('type'), set())
                if item_unknown:
                    raise ValueError('%s%s.items: unknown pre-section keys %r' % (path, name, sorted(item_unknown)))

    walk(schema, '')


class PreSectionHubCompatibilityTests(unittest.TestCase):
    """Check the published LarkX compatibility manifest and both names of the current package manifest."""

    def test_larkx_package_and_catalog_entry_pass_pre_section_strict_schema(self):
        tmp = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, tmp)
        (tmp / 'scripts').mkdir()
        for name in ('package.sh', 'manifest.py', 'catalog.py', 'config_form.py', 'icons.py'):
            shutil.copy2(REPO / 'scripts' / name, tmp / 'scripts' / name)
        shutil.copytree(REPO / 'extensions' / 'larkx', tmp / 'extensions' / 'larkx')
        r = subprocess.run(['bash', 'scripts/package.sh', 'larkx'], cwd=tmp, capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr + r.stdout)

        source = json.loads((tmp / 'extensions' / 'larkx' / manifest.NEW).read_text())
        catalog_manifest = catalog.source_entry(source)['manifest']
        tarball = tmp / 'dist' / ('larkx-%s.tar.gz' % source['version'])
        with tarfile.open(tarball, 'r:gz') as t:
            ext_manifest = json.loads(t.extractfile('larkx/persona-extension.json').read().decode('utf-8'))
            legacy_manifest = json.loads(t.extractfile('larkx/persona-plugin.json').read().decode('utf-8'))

        self.assertEqual(ext_manifest, catalog_manifest)
        self.assertEqual(legacy_manifest, ext_manifest)
        _, market = catalog.verified()
        previous = next(entry for entry in market['extensions'] if entry['manifest']['id'] == 'larkx')
        catalog.check_source_release(ext_manifest, previous)

        compatibility = [previous['manifest']]
        if not catalog.needs_fallback(ext_manifest, previous):
            compatibility.extend((ext_manifest, legacy_manifest))
        for item in compatibility:
            config_form.check(item, allow_section=False)
            _assert_pre_section_strict_schema(item['configuration'])

        # Sanity check: injecting section into a copy is caught by both pre-section checks.
        with_section = json.loads(json.dumps(previous['manifest']))
        with_section['configuration']['properties']['region']['section'] = 'connection'
        config_form.check(with_section)
        with self.assertRaises(config_form.Refused):
            config_form.check(with_section, allow_section=False)
        with self.assertRaises(ValueError):
            _assert_pre_section_strict_schema(with_section['configuration'])


if __name__ == '__main__':
    unittest.main()
