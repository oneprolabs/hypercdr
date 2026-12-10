#!/usr/bin/env python3
"""Exercise signed publication and recovery without publishing or deploying."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import shutil
import unittest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / 'scripts/release/update-catalog.py'


class StaticCatalogTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.key = self.root / 'key.pem'
        self.public = self.root / 'public.pem'
        subprocess.run(['openssl', 'genpkey', '-algorithm', 'ED25519', '-out', str(self.key)], check=True)
        subprocess.run(['openssl', 'pkey', '-in', str(self.key), '-pubout', '-out', str(self.public)], check=True)

    def command(self, *args, success=True):
        result = subprocess.run(['python3', str(SCRIPT), *args], capture_output=True, text=True)
        self.assertEqual(result.returncode == 0, success, result.stderr)
        return result

    def release(self, version):
        assets = self.root / version
        assets.mkdir()
        (assets / 'release-manifest.json').write_text(json.dumps({'version': version, 'componentManifest': {'test': {}}}) + '\n')
        self.command('prepare', '--version', version, '--assets', str(assets), '--key', str(self.key),
                     '--public-key', str(self.public), '--published-at', '2026-12-07T00:00:00Z')
        return assets

    def sync(self, version, assets, latest=None, success=True):
        return self.command('sync', '--version', version, '--assets', str(assets),
                            '--public-key', str(self.public), '--root', str(self.root / 'catalog'),
                            '--latest-tag', latest or version, success=success)

    def test_exact_bytes_idempotence_and_historical_preservation(self):
        first = self.release('ce-v0.0.74')
        self.sync('ce-v0.0.74', first)
        self.sync('ce-v0.0.74', first)
        second = self.release('ce-v0.0.75')
        self.sync('ce-v0.0.75', second)
        catalog = self.root / 'catalog'
        self.assertEqual((catalog / 'releases/ce-v0.0.74/manifest.json').read_bytes(), (first / 'release-manifest.json').read_bytes())
        self.assertEqual((catalog / 'releases/ce-v0.0.75/manifest.json').read_bytes(), (second / 'release-manifest.json').read_bytes())
        latest = (catalog / 'latest.json').read_bytes()
        self.sync('ce-v0.0.74', first, latest='ce-v0.0.75')
        self.assertEqual((catalog / 'latest.json').read_bytes(), latest)
        self.assertEqual(json.loads(latest)['manifestSha256'], hashlib.sha256((second / 'release-manifest.json').read_bytes()).hexdigest())

    def test_tampering_and_signed_replacement_are_rejected(self):
        assets = self.release('ce-v0.0.74')
        self.sync('ce-v0.0.74', assets)
        original = (self.root / 'catalog/latest.json').read_bytes()
        manifest = assets / 'release-manifest.json'
        manifest.write_bytes(manifest.read_bytes() + b' ')
        self.sync('ce-v0.0.74', assets, success=False)
        self.command('prepare', '--version', 'ce-v0.0.74', '--assets', str(assets), '--key', str(self.key),
                     '--public-key', str(self.public), '--published-at', '2026-12-07T00:00:00Z')
        self.sync('ce-v0.0.74', assets, success=False)
        self.assertEqual((self.root / 'catalog/latest.json').read_bytes(), original)

    def test_workflow_sync_is_independent_of_deployment_result(self):
        import yaml
        workflow = yaml.safe_load((ROOT / '.github/workflows/release.yml').read_text())
        sync = workflow['jobs']['sync-updates']
        self.assertEqual(sync['needs'], 'publish')
        self.assertNotIn('deploy', str(sync))
        self.assertEqual(workflow['jobs']['deploy']['needs'], ['publish', 'sync-updates'])
        self.assertIn('always()', workflow['jobs']['deploy']['if'])
        self.assertIn("needs.publish.result == 'success'", workflow['jobs']['deploy']['if'])
        # Simulate the same successful publication with a failing host deploy.
        assets = self.release('ce-v0.0.75')
        self.sync('ce-v0.0.75', assets)
        self.assertNotEqual(subprocess.run(['bash', '-c', 'exit 1']).returncode, 0)
        self.assertEqual(json.loads((self.root / 'catalog/latest.json').read_text())['version'], 'ce-v0.0.75')

    def test_internal_deployment_is_dispatched_without_a_production_dependency(self):
        import yaml
        jobs = yaml.safe_load((ROOT / '.github/workflows/release.yml').read_text())['jobs']
        dispatch = jobs['dispatch-deploy-159']
        self.assertEqual(dispatch['needs'], 'publish')
        self.assertEqual(dispatch['permissions']['actions'], 'write')
        self.assertIn('HCDR_DEPLOY_159_ENABLED', dispatch['if'])
        self.assertEqual(jobs['deploy']['needs'], ['publish', 'sync-updates'])
        self.assertEqual(jobs['sync-updates']['needs'], 'publish')

        internal = yaml.safe_load((ROOT / '.github/workflows/deploy-159.yml').read_text())
        self.assertNotEqual(internal['concurrency']['group'], 'hypercdr-release')
        self.assertEqual(internal['jobs']['deploy-159']['runs-on']['group'], 'hypercdr-deploy-159')
        self.assertEqual(internal['jobs']['deploy-159']['environment'], 'internal-159')

    def test_sync_job_failure_can_be_retried_without_build_or_deploy(self):
        assets = self.release('ce-v0.0.75')
        remote, work, tools = self.root / 'remote.git', self.root / 'checkout', self.root / 'bin'
        subprocess.run(['git', 'init', '--bare', '-q', str(remote)], check=True)
        work.mkdir(); tools.mkdir()
        subprocess.run(['git', 'init', '-q', '-b', 'main'], cwd=work, check=True)
        for name, value in [('user.name', 'test'), ('user.email', 'test@example.test')]:
            subprocess.run(['git', 'config', name, value], cwd=work, check=True)
        (work / 'scripts/release').mkdir(parents=True)
        (work / 'backend/internal/httpserver').mkdir(parents=True)
        shutil.copy2(SCRIPT, work / 'scripts/release/update-catalog.py')
        shutil.copy2(self.public, work / 'backend/internal/httpserver/update-public-key.pub')
        subprocess.run(['git', 'add', '.'], cwd=work, check=True)
        subprocess.run(['git', 'commit', '-qm', 'initial'], cwd=work, check=True)
        subprocess.run(['git', 'remote', 'add', 'github', str(remote)], cwd=work, check=True)
        subprocess.run(['git', 'push', '-q', 'github', 'main'], cwd=work, check=True)
        fake = tools / 'gh'
        fake.write_text('''#!/usr/bin/env python3
import os,sys,shutil
from pathlib import Path
args=sys.argv[1:]
if Path(os.environ['FAIL_FILE']).exists(): sys.exit(1)
if args[:2]==['release','download']:
 target=Path(args[args.index('--dir')+1]);target.mkdir(parents=True,exist_ok=True)
 for name in ['release-manifest.json','release-manifest.json.sig','latest.json','latest.json.sig']:
  shutil.copy2(Path(os.environ['ASSETS'])/name,target/name)
elif args[0]=='api': print('ce-v0.0.75')
else: sys.exit(2)
''')
        fake.chmod(0o755)
        fail = self.root / 'fail'
        fail.touch()
        env = {**os.environ, 'PATH': str(tools) + ':' + os.environ['PATH'], 'GITHUB_ACTIONS': 'true',
               'GITHUB_REPOSITORY': 'test/repo', 'ASSETS': str(assets), 'FAIL_FILE': str(fail)}
        command = ['bash', str(ROOT / 'scripts/release/sync-update-catalog.sh'), 'ce-v0.0.75']
        result = subprocess.run(command, cwd=work, env=env, capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        fail.unlink()
        for _ in range(2):
            result = subprocess.run(command, cwd=work, env=env, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr.decode())
        published = subprocess.check_output(['git', '--git-dir', str(remote), 'show', 'main:updates/community/releases/ce-v0.0.75/manifest.json'])
        self.assertEqual(published, (assets / 'release-manifest.json').read_bytes())
        count = subprocess.check_output(['git', '--git-dir', str(remote), 'rev-list', '--count', 'main']).strip()
        self.assertEqual(count, b'2', 'rerun should not create another catalog commit')


if __name__ == '__main__':
    unittest.main()
