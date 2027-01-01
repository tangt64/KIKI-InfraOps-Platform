"""Linux-only release manager checks. No systemd, database or live backups."""
import importlib.util
from pathlib import Path
import subprocess
import tempfile
import time
import unittest

spec = importlib.util.spec_from_file_location("admin", Path(__file__).resolve().parents[1] / "deploy/kiki-admin.py")
admin = importlib.util.module_from_spec(spec)
spec.loader.exec_module(admin)


class BackupTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        admin.root = self.base / "instance"
        self.folder = admin.root / "backups"
        self.folder.mkdir(parents=True)
        self.key = self.base / "key"
        self.key.write_text("a" * 64)
        self.key.chmod(0o600)

    def test_encrypted_service_config(self):
        key = self.base / ".instance.service-key"
        self.key.rename(key)
        self.assertEqual(admin.service_secrets(), {})
        data = {"LLM_API_KEY": "sample-for-roundtrip"}
        admin.service_secrets(data)
        store = admin.root / "service-secrets.gpg"
        self.assertNotIn(b"sample-for-roundtrip", store.read_bytes())
        self.assertEqual(admin.service_secrets(), data)
        with self.assertRaises(RuntimeError):
            admin.service_secrets({"PATH": "bad"})
        store.write_bytes(store.read_bytes()[:-8])
        with self.assertRaises(RuntimeError):
            admin.service_secrets()

    def make(self, date):
        plain = self.base / "plain.tar"
        with tempfile.TemporaryDirectory() as work:
            p = Path(work)
            (p / "release").mkdir()
            (p / "release/VERSION").write_text("1.0.0")
            admin.seal(p / "release")
            admin.seal(p)
            with admin.tarfile.open(plain, "w") as tar:
                for item in p.iterdir():
                    tar.add(item, item.name)
        dest = self.folder / (date + "T000000Z-abcdef.tar.gpg")
        admin.crypt(plain, dest, self.key)
        return dest

    def test_retention(self):
        now = admin.calendar.timegm(time.strptime("2026-12-27", "%Y-%m-%d"))
        recent = self.make("20261226")
        newest_old = self.make("20261101")
        held = self.make("20260101")
        expired = self.make("20260201")
        Path(str(held) + ".keep").touch()
        other = self.folder / "unrelated.tar.gpg"
        other.touch()
        link = self.folder / "20250101T000000Z-000001.tar.gpg"
        link.symlink_to(expired)
        self.assertEqual(admin.prune(self.folder, 30, 2, False, now), [expired])
        self.assertTrue(expired.exists())
        with self.assertRaises(RuntimeError):
            admin.prune(self.folder, 30, 0, True, now, self.key)
        admin.prune(self.folder, 30, 2, True, now, self.key)
        self.assertFalse(expired.exists())
        self.assertTrue(link.is_symlink())
        self.assertTrue(all(x.exists() for x in (other, held, recent, newest_old)))

    def test_reject_damaged_newest_and_wrong_key(self):
        older = self.make("20210101")
        encrypted = self.make("20260101")
        original = self.key.read_bytes()
        self.key.write_text("b" * 64)
        with tempfile.TemporaryDirectory() as folder:
            with self.assertRaises(subprocess.CalledProcessError):
                admin.unpack(encrypted, Path(folder), self.key)
        self.key.write_bytes(original)
        encrypted.write_bytes(encrypted.read_bytes()[:-4])
        with self.assertRaises(subprocess.CalledProcessError):
            admin.prune(self.folder, 1, 1, True, time.time(), self.key)
        self.assertTrue(older.exists())

    def test_reject_unsafe_permissions(self):
        self.key.chmod(0o644)
        with self.assertRaises(RuntimeError), admin.secret_fd(self.key):
            pass


if __name__ == "__main__":
    unittest.main()

