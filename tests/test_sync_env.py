import hashlib
import io
import os
import sys
import tempfile
import types
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest.mock import MagicMock, patch

if "requests" not in sys.modules:
    try:
        import requests  # noqa: F401
    except ModuleNotFoundError:
        fake_requests = types.ModuleType("requests")
        fake_requests.RequestException = Exception
        fake_requests.post = MagicMock()
        sys.modules["requests"] = fake_requests

SCRIPTS_DIR = Path(__file__).resolve().parent.parent / "scripts"
sys.path.insert(0, str(SCRIPTS_DIR))

import graph_common  # noqa: E402
import sync_env  # noqa: E402


class FakeResponse:
    def __init__(self, payload, status_code=200):
        self._payload = payload
        self.status_code = status_code

    def raise_for_status(self):
        if self.status_code >= 400:
            raise RuntimeError(f"HTTP {self.status_code}")

    def json(self):
        if isinstance(self._payload, Exception):
            raise self._payload
        return self._payload


class TestSyncEnvCache(unittest.TestCase):
    def setUp(self):
        self.tmpdir = tempfile.TemporaryDirectory()
        self.env_file = Path(self.tmpdir.name) / ".env"
        self.cache_file = Path(self.tmpdir.name) / ".env.cache"
        self._env_patch = patch.dict(
            os.environ,
            {
                "GSHEET_SYNC_URL": "",
                "GSHEET_CLIENT_ID": "",
                "GSHEET_SYNC_TOKEN": "",
                "GSHEET_WORKSHEET": "",
                "GSJEET_WORKSHEET": "",
            },
            clear=False,
        )
        self._env_patch.start()
        for k in (
            "GSHEET_SYNC_URL",
            "GSHEET_CLIENT_ID",
            "GSHEET_SYNC_TOKEN",
            "GSHEET_WORKSHEET",
            "GSJEET_WORKSHEET",
        ):
            os.environ.pop(k, None)

    def tearDown(self):
        self._env_patch.stop()
        self.tmpdir.cleanup()

    def test_sync_writes_cache_and_leaves_bootstrap_env_untouched(self):
        bootstrap_content = (
            "GSHEET_SYNC_URL=https://script.google.com/macros/s/test/exec\n"
            "GSHEET_CLIENT_ID=vps-scorex-prod\n"
            "GSHEET_SYNC_TOKEN=local-secret-token\n"
            "GSHEET_WORKSHEET=scorex\n"
        )
        self.env_file.write_text(bootstrap_content, encoding="utf-8")
        self.cache_file.write_text("POSTGRES_HOST=old-host\n", encoding="utf-8")

        api_payload = {
            "ok": True,
            "project": "scorex",
            "env": {
                "POSTGRES_HOST": "db.internal",
                "POSTGRES_PASS": "p@ss$word with 'quote'",
                "BACKUP_PROJECT_NAME": "scorex",
            },
        }
        stdout = io.StringIO()
        with patch.object(sys.modules["requests"], "post", return_value=FakeResponse(api_payload)) as mock_post:
            with redirect_stdout(stdout):
                rc = sync_env.main(["--env-file", str(self.env_file)])

        self.assertEqual(rc, 0)
        mock_post.assert_called_once()
        _, kwargs = mock_post.call_args
        self.assertEqual(kwargs["json"]["action"], "get")
        self.assertEqual(kwargs["json"]["project"], "scorex")
        self.assertEqual(kwargs["json"]["client_id"], "vps-scorex-prod")
        self.assertEqual(kwargs["json"]["token"], "local-secret-token")

        # Server .env must stay untouched with only the 4 bootstrap lines.
        self.assertEqual(self.env_file.read_text(encoding="utf-8"), bootstrap_content)

        # Cache file gets the sheet keys.
        parsed_cache = sync_env.parse_env_file(self.cache_file)
        self.assertEqual(parsed_cache["BACKUP_PROJECT_NAME"], "scorex")
        self.assertEqual(parsed_cache["POSTGRES_HOST"], "db.internal")
        self.assertEqual(parsed_cache["POSTGRES_PASS"], "p@ss$word with 'quote'")
        self.assertNotIn("GSHEET_SYNC_TOKEN", parsed_cache)

        # Previous cache backed up to .env.cache.bak.
        bak_file = self.cache_file.with_name(".env.cache.bak")
        self.assertTrue(bak_file.exists())
        self.assertIn("old-host", bak_file.read_text(encoding="utf-8"))

        # Sensitive values must be masked in stdout.
        self.assertNotIn("p@ss$word", stdout.getvalue())
        self.assertIn("POSTGRES_PASS", stdout.getvalue())
        self.assertIn("***", stdout.getvalue())

    def test_supports_gsjeet_worksheet_typo_with_warning(self):
        self.env_file.write_text(
            "GSHEET_SYNC_URL=https://script.google.com/exec\n"
            "GSHEET_CLIENT_ID=vps-legacy\n"
            "GSHEET_SYNC_TOKEN=tok123\n"
            "GSJEET_WORKSHEET=scorex_legacy\n",
            encoding="utf-8",
        )
        api_payload = {
            "ok": True,
            "project": "scorex_legacy",
            "env": {"POSTGRES_DATABASE": "scorex_db"},
        }
        stderr = io.StringIO()
        with patch.object(sys.modules["requests"], "post", return_value=FakeResponse(api_payload)) as mock_post:
            with redirect_stdout(io.StringIO()), redirect_stderr(stderr):
                rc = sync_env.main(["--env-file", str(self.env_file)])

        self.assertEqual(rc, 0)
        self.assertIn("GSJEET_WORKSHEET", stderr.getvalue())
        self.assertEqual(mock_post.call_args.kwargs["json"]["project"], "scorex_legacy")
        parsed_cache = sync_env.parse_env_file(self.cache_file)
        self.assertEqual(parsed_cache["BACKUP_PROJECT_NAME"], "scorex_legacy")

    def test_dry_run_compares_against_cache_without_modifying_files(self):
        bootstrap = (
            "GSHEET_SYNC_URL=https://script.google.com/exec\n"
            "GSHEET_CLIENT_ID=vps-scorex\n"
            "GSHEET_SYNC_TOKEN=super-secret-token\n"
            "GSHEET_WORKSHEET=scorex\n"
        )
        old_cache = "CLIENT_SECRET=old-secret-value\nPOSTGRES_PORT=5432\n"
        self.env_file.write_text(bootstrap, encoding="utf-8")
        self.cache_file.write_text(old_cache, encoding="utf-8")

        api_payload = {
            "ok": True,
            "project": "scorex",
            "env": {"CLIENT_SECRET": "new-secret-value", "POSTGRES_PORT": "5432"},
        }
        stdout = io.StringIO()
        with patch.object(sys.modules["requests"], "post", return_value=FakeResponse(api_payload)):
            with redirect_stdout(stdout):
                rc = sync_env.main(["--env-file", str(self.env_file), "--dry-run"])

        self.assertEqual(rc, 0)
        self.assertEqual(self.env_file.read_text(encoding="utf-8"), bootstrap)
        self.assertEqual(self.cache_file.read_text(encoding="utf-8"), old_cache)
        self.assertFalse(self.cache_file.with_name(".env.cache.bak").exists())
        out = stdout.getvalue()
        self.assertNotIn("old-secret-value", out)
        self.assertNotIn("new-secret-value", out)
        self.assertIn("***", out)

    def test_validate_rejects_invalid_keys_and_control_chars(self):
        with self.assertRaises(ValueError):
            sync_env.validate_env_entries({"BAD-KEY": "val"})
        with self.assertRaises(ValueError):
            sync_env.validate_env_entries({"1INVALID": "val"})
        with self.assertRaises(ValueError):
            sync_env.validate_env_entries({"GOOD_KEY": "line1\nEVIL=1"})
        with self.assertRaises(ValueError):
            sync_env.validate_env_entries({"GOOD_KEY": "line1\rline2"})

    def test_graph_common_prefers_cache_over_env_and_unquotes(self):
        special_val = "my $ecret 'pass' with spaces & symbols"
        formatted = sync_env.format_env_value(special_val)
        self.cache_file.write_text(f"TEST_PRECEDENCE={formatted}\n", encoding="utf-8")
        self.env_file.write_text("TEST_PRECEDENCE=from-env\n", encoding="utf-8")

        with patch.dict(os.environ, {}, clear=False):
            os.environ.pop("TEST_PRECEDENCE", None)
            graph_common.load_env(self.cache_file)
            graph_common.load_env(self.env_file)
            self.assertEqual(os.environ["TEST_PRECEDENCE"], special_val)

    def test_api_error_keeps_existing_cache_intact_for_fallback(self):
        self.env_file.write_text(
            "GSHEET_SYNC_URL=https://script.google.com/exec\n"
            "GSHEET_CLIENT_ID=vps-scorex\n"
            "GSHEET_SYNC_TOKEN=wrong-token\n"
            "GSHEET_WORKSHEET=scorex\n",
            encoding="utf-8",
        )
        existing_cache = "POSTGRES_HOST=cached-db\nBACKUP_PROJECT_NAME=scorex\n"
        self.cache_file.write_text(existing_cache, encoding="utf-8")
        for error_msg in (
            "Unauthorized: access denied",
            "Forbidden: project not allowed for this client",
        ):
            stderr = io.StringIO()
            with patch.object(
                sys.modules["requests"],
                "post",
                return_value=FakeResponse({"ok": False, "error": error_msg}),
            ):
                with redirect_stderr(stderr):
                    rc = sync_env.main(["--env-file", str(self.env_file)])

            self.assertEqual(rc, 1)
            self.assertIn(error_msg.split(":")[0], stderr.getvalue())
            self.assertEqual(self.cache_file.read_text(encoding="utf-8"), existing_cache)

    def test_missing_client_id_returns_error(self):
        self.env_file.write_text(
            "GSHEET_SYNC_URL=https://script.google.com/exec\n"
            "GSHEET_SYNC_TOKEN=tok\n"
            "GSHEET_WORKSHEET=scorex\n",
            encoding="utf-8",
        )
        stderr = io.StringIO()
        with redirect_stderr(stderr):
            rc = sync_env.main(["--env-file", str(self.env_file)])

        self.assertEqual(rc, 1)
        self.assertIn("GSHEET_CLIENT_ID", stderr.getvalue())

    def test_cli_client_id_overrides_env_file(self):
        self.env_file.write_text(
            "GSHEET_SYNC_URL=https://script.google.com/exec\n"
            "GSHEET_CLIENT_ID=from-env\n"
            "GSHEET_SYNC_TOKEN=tok\n"
            "GSHEET_WORKSHEET=scorex\n",
            encoding="utf-8",
        )
        api_payload = {"ok": True, "project": "scorex", "env": {"POSTGRES_PORT": "5432"}}
        with patch.object(sys.modules["requests"], "post", return_value=FakeResponse(api_payload)) as mock_post:
            with redirect_stdout(io.StringIO()):
                rc = sync_env.main(["--env-file", str(self.env_file), "--client-id", "from-cli"])

        self.assertEqual(rc, 0)
        self.assertEqual(mock_post.call_args.kwargs["json"]["client_id"], "from-cli")

    def test_generate_token_works_without_env_file(self):
        missing_env = Path(self.tmpdir.name) / "nonexistent.env"
        stdout = io.StringIO()
        with redirect_stdout(stdout):
            rc = sync_env.main(
                ["--generate-token", "--client-id", "vps-test", "--env-file", str(missing_env)]
            )

        self.assertEqual(rc, 0)
        out = stdout.getvalue()
        kv = {}
        for line in out.splitlines():
            if "=" in line:
                k, _, v = line.partition("=")
                kv[k.strip()] = v.strip()

        self.assertEqual(kv["GSHEET_CLIENT_ID"], "vps-test")
        token = kv["GSHEET_SYNC_TOKEN"]
        self.assertEqual(len(token), 64)
        expected_hash = "sha256:" + hashlib.sha256(token.encode("utf-8")).hexdigest()
        self.assertEqual(kv["token_hash"], expected_hash)

    def test_list_action_prints_project_tabs(self):
        self.env_file.write_text(
            "GSHEET_SYNC_URL=https://script.google.com/exec\n"
            "GSHEET_CLIENT_ID=vps-scorex\n"
            "GSHEET_SYNC_TOKEN=tok\n",
            encoding="utf-8",
        )
        stdout = io.StringIO()
        with patch.object(
            sys.modules["requests"],
            "post",
            return_value=FakeResponse({"ok": True, "projects": ["scorex", "billing"]}),
        ) as mock_post:
            with redirect_stdout(stdout):
                rc = sync_env.main(["--list", "--env-file", str(self.env_file)])

        self.assertEqual(rc, 0)
        self.assertEqual(mock_post.call_args.kwargs["json"]["client_id"], "vps-scorex")
        self.assertIn("scorex", stdout.getvalue())
        self.assertIn("billing", stdout.getvalue())


if __name__ == "__main__":
    unittest.main()
