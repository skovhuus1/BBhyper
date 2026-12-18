#!/usr/bin/env python3

import argparse
import hashlib
import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location("publish_release", Path(__file__).with_name("publish-github-release.py"))
publisher = importlib.util.module_from_spec(spec)
spec.loader.exec_module(publisher)

COMMIT = "a" * 40
PREVIOUS_COMMIT = "b" * 40
REPO = "example/BBHyper"


class FixtureGitHub:
    def __init__(self):
        self.tag_commit = COMMIT
        self.main = PREVIOUS_COMMIT
        self.branch_comparison = "ahead"
        self.main_updates = []
        self.reject_main_update = False
        self.release = None
        self.assets = {}
        self.interrupt_upload = False
        self.uploads = []
        self.publications = 0
        self.expected_assets = set(publisher.ASSET_NAMES)
        self.older_releases = []
        self.deleted = []
        self.hidden_draft_lookups = 0
        self.cache_cleanup_calls = 0
        self.fail_cache_cleanup = False

    def call(self, *args: str) -> str:
        if args[0] == "api":
            endpoint = next(arg for arg in args[1:] if arg.startswith(f"repos/{REPO}/"))
            path = endpoint.removeprefix(f"repos/{REPO}/")
            if path == "git/ref/tags/v1.1.0":
                return json.dumps({"object": {"type": "tag", "sha": "c" * 40}})
            if path == f"git/tags/{'c' * 40}":
                return json.dumps({"object": {"type": "commit", "sha": self.tag_commit}})
            if path == "git/ref/heads/main":
                return json.dumps({"object": {"type": "commit", "sha": self.main}})
            if path == f"compare/{self.main}...{COMMIT}":
                return json.dumps({"status": self.branch_comparison})
            if path == "git/refs/heads/main" and "PATCH" in args:
                assert f"sha={COMMIT}" in args and "force=false" in args
                assert self.release["draft"] and set(self.assets) == self.expected_assets
                if self.reject_main_update:
                    raise subprocess.CalledProcessError(1, args)
                self.main = COMMIT
                self.main_updates.append(COMMIT)
                return ""
            if path == "releases?per_page=100":
                if self.release and self.release["draft"] and self.hidden_draft_lookups:
                    self.hidden_draft_lookups -= 1
                    return json.dumps([self.older_releases])
                return json.dumps([self.older_releases, [self.release] if self.release else []])
            if path == "releases/17/assets?per_page=100":
                return json.dumps([list(self.assets.values())])
            if path == "releases/17":
                return json.dumps(self.release)
            if "DELETE" in args:
                release_id = int(path.removeprefix("releases/"))
                assert self.release is not None and not self.release["draft"]
                self.older_releases = [release for release in self.older_releases if release["id"] != release_id]
                self.deleted.append(release_id)
                return ""
        if args[:2] == ("release", "create"):
            assert self.release is None and "--draft" in args
            if self.expected_assets == set(publisher.UPDATE_FILES):
                assert "--verify-tag" not in args and self.main in args and COMMIT not in args
            else:
                assert "--verify-tag" in args
            notes = Path(args[args.index("--notes-file") + 1]).read_text(encoding="utf-8")
            self.release = {"id": 17, "draft": True, "prerelease": False, "tag_name": "v1.1.0",
                            "body": notes, "html_url": f"https://github.com/{REPO}/releases/tag/v1.1.0"}
            return ""
        if args[:2] == ("release", "upload"):
            assert self.release["draft"] and "--clobber" not in args
            paths = tuple(map(Path, args[5:]))
            self.uploads.append(tuple(path.name for path in paths))
            for path in paths:
                assert path.name not in self.assets
                data = path.read_bytes()
                self.assets[path.name] = {"name": path.name, "state": "uploaded", "size": len(data),
                                          "digest": "sha256:" + hashlib.sha256(data).hexdigest()}
                if self.interrupt_upload:
                    self.interrupt_upload = False
                    raise subprocess.CalledProcessError(1, args)
            return ""
        if args[:2] == ("release", "edit"):
            assert self.release["draft"] and "--draft=false" in args
            assert set(self.assets) == self.expected_assets
            self.release["draft"] = False
            self.release["published_at"] = "2026-12-01T10:00:00Z"
            self.publications += 1
            return ""
        if args[:2] == ("cache", "delete"):
            assert args == ("cache", "delete", "--repo", REPO, "--all", "--succeed-on-no-caches")
            assert self.release is not None and not self.release["draft"]
            assert set(self.assets) == self.expected_assets
            assert sum(not release["draft"] for release in self.older_releases) < 3
            self.cache_cleanup_calls += 1
            if self.fail_cache_cleanup:
                raise subprocess.CalledProcessError(1, args)
            return ""
        raise AssertionError(f"Unexpected GitHub CLI call: {args}")


class PublishTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.directory = Path(temporary.name)
        for name in publisher.ASSET_NAMES[:-1]:
            (self.directory / name).write_bytes(f"fixture-{name}".encode())
        manifest = {"version": "1.1.0", "commit": COMMIT, "channel": "stable"}
        (self.directory / "release-manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
        sums = "".join(
            f"{hashlib.sha256((self.directory / name).read_bytes()).hexdigest()}  {name}\n"
            for name in publisher.ASSET_NAMES[:-1]
        )
        (self.directory / "SHA256SUMS").write_bytes(sums.encode())
        notes = self.directory / "notes.md"
        notes.write_text("Test release notes", encoding="utf-8")
        self.args = argparse.Namespace(repository=REPO, directory=self.directory, notes=notes, tag="v1.1.0",
                                       commit=COMMIT, channel="stable", public_key=Path("fixture.pem"),
                                       release_tool=Path("bbhyper-release"), advance_main=False)
        self.github = FixtureGitHub()
        self.addCleanup(patch.stopall)
        patch.object(publisher, "gh", self.github.call).start()
        self.verify = patch.object(publisher.subprocess, "run").start()

    def test_distribution_only_publishes_verified_update_assets(self):
        self.args.distribution = True
        with self.assertRaises(ValueError):
            publisher.update_release(self.args)
        self.github.expected_assets = set(publisher.UPDATE_FILES)
        with patch.object(publisher, "DISTRIBUTION", REPO):
            self.github.interrupt_upload = True
            with self.assertRaises(subprocess.CalledProcessError):
                publisher.update_release(self.args)
            publisher.update_release(self.args)
            publisher.update_release(self.args)
            self.assertEqual(self.github.publications, 1)
            self.assertEqual(set(self.github.assets), set(publisher.UPDATE_FILES))
            self.assertFalse(self.github.cache_cleanup_calls or self.github.main_updates or self.github.deleted)
            self.github.assets["release-manifest.sig"]["digest"] = "sha256:wrong"
            with self.assertRaises(ValueError):
                publisher.update_release(self.args)

    def test_publisher_retries_cache_cleanup_after_successful_publication(self):
        self.github.fail_cache_cleanup = True
        with self.assertRaisesRegex(ValueError, "The release is published"):
            publisher.update_release(self.args)
        self.assertEqual(self.github.publications, 1)
        self.assertEqual(self.github.cache_cleanup_calls, 1)

        self.github.fail_cache_cleanup = False
        self.assertEqual(publisher.update_release(self.args), self.github.release["html_url"])
        self.assertEqual(self.github.publications, 1)
        self.assertEqual(self.github.cache_cleanup_calls, 2)

    def test_large_iso_uses_parts_and_one_signed_manifest(self):
        complete = b"fixture-data" * 150
        (self.directory / publisher.IMAGE).write_bytes(complete)
        checksums = self.directory / "SHA256SUMS"
        checksums.write_bytes(
            (f"{hashlib.sha256(complete).hexdigest()}  {publisher.IMAGE}\n"
             + "".join(checksums.read_text().splitlines(keepends=True)[1:])).encode()
        )
        manifest = (self.directory / "release-manifest.json").read_bytes()
        first = publisher.IMAGE + ".part0001"
        second = publisher.IMAGE + ".part0002"
        self.github.expected_assets.remove(publisher.IMAGE)
        self.github.expected_assets.update((first, second))

        def verify_or_split(arguments, **_):
            if arguments[1] == "split-iso":
                parts = Path(arguments[arguments.index("--output") + 1])
                parts.mkdir()
                (parts / first).write_bytes(complete[:900])
                (parts / second).write_bytes(complete[900:])

        self.verify.side_effect = verify_or_split
        with patch.object(publisher, "GITHUB_ASSET_LIMIT", 1024):
            publisher.update_release(self.args)
        self.assertIn("Saml og verificér én ISO-fil", self.github.release["body"])
        self.assertEqual(self.github.publications, 1)
        self.assertEqual(self.github.assets["release-manifest.json"]["digest"], "sha256:" + hashlib.sha256(manifest).hexdigest())
        self.assertEqual((self.directory / publisher.IMAGE).read_bytes(), complete)

    def test_interrupted_upload_resumes_before_publication(self):
        self.github.interrupt_upload = True
        with self.assertRaises(subprocess.CalledProcessError):
            publisher.update_release(self.args)
        self.assertTrue(self.github.release["draft"])
        self.assertEqual(len(self.github.assets), 1)
        result = publisher.update_release(self.args)
        self.assertEqual(result, self.github.release["html_url"])
        self.assertEqual(self.github.uploads[1], publisher.ASSET_NAMES[1:])
        self.assertEqual(publisher.update_release(self.args), result)
        self.assertEqual(self.github.publications, 1)
        self.assertEqual(len(self.github.uploads), 2)

    def test_waits_until_new_draft_appears_in_release_list(self):
        self.github.hidden_draft_lookups = 2
        with patch.object(publisher.time, "sleep") as wait:
            result = publisher.update_release(self.args)
        self.assertEqual(wait.call_count, 2)
        self.assertEqual(result, self.github.release["html_url"])
        self.assertEqual(self.github.publications, 1)

    def test_wrong_tag_is_rejected_before_creating_a_release(self):
        self.github.tag_commit = "b" * 40
        with self.assertRaisesRegex(ValueError, "remote release tag"):
            publisher.update_release(self.args)
        self.assertIsNone(self.github.release)

    def test_main_confirmation_retries_only_stale_reads(self):
        with patch.object(publisher, "main_commit", side_effect=[PREVIOUS_COMMIT] * 3 + [COMMIT]), \
                patch.object(publisher.time, "sleep") as sleep, patch.object(publisher, "gh") as write:
            publisher.advance_main(REPO, COMMIT)
        write.assert_called_once()
        self.assertEqual(sleep.call_count, 2)

    def test_unconfirmed_or_divergent_main_stops_publication(self):
        for observed, waits in [(PREVIOUS_COMMIT, 4), ("c" * 40, 0)]:
            with self.subTest(observed=observed), patch.object(publisher, "gh"), patch.object(publisher, "main_commit",
                    side_effect=[PREVIOUS_COMMIT] + [observed] * 5), patch.object(publisher.time, "sleep") as sleep:
                with self.assertRaisesRegex(ValueError, "not confirmed main"):
                    publisher.advance_main(REPO, COMMIT)
                self.assertEqual(sleep.call_count, waits)

    def test_publisher_advances_main_once_after_asset_verification(self):
        self.args.advance_main = True
        self.github.interrupt_upload = True
        with self.assertRaises(subprocess.CalledProcessError):
            publisher.update_release(self.args)
        self.assertEqual(self.github.main, PREVIOUS_COMMIT)
        self.assertTrue(self.github.release["draft"])

        publisher.update_release(self.args)
        publisher.update_release(self.args)
        self.assertEqual(self.github.main_updates, [COMMIT])
        self.assertEqual(self.github.publications, 1)

    def test_cannot_publish_older_or_divergent_commit_as_main(self):
        self.args.advance_main = True
        for comparison in ("behind", "diverged"):
            with self.subTest(comparison=comparison):
                self.github.branch_comparison = comparison
                with self.assertRaisesRegex(ValueError, "cannot fast-forward main"):
                    publisher.update_release(self.args)
                self.assertIsNone(self.github.release)
                self.assertEqual(self.github.main, PREVIOUS_COMMIT)

    def test_ref_update_rejection_keeps_the_verified_release_in_draft(self):
        self.args.advance_main = True
        self.github.reject_main_update = True
        with self.assertRaises(subprocess.CalledProcessError):
            publisher.update_release(self.args)
        self.assertTrue(self.github.release["draft"])
        self.assertEqual(self.github.main, PREVIOUS_COMMIT)
        self.assertEqual(self.github.publications, 0)
        self.assertEqual(self.github.deleted, [])
        self.github.reject_main_update = False
        publisher.update_release(self.args)
        self.assertEqual(self.github.uploads, [publisher.ASSET_NAMES])
        self.assertEqual(self.github.main_updates, [COMMIT])

    def test_bad_signature_is_rejected_before_upload(self):
        self.verify.side_effect = subprocess.CalledProcessError(1, ["bbhyper-release", "verify"])
        with self.assertRaises(subprocess.CalledProcessError):
            publisher.update_release(self.args)
        self.assertIsNone(self.github.release)

    def test_wrong_remote_digest_leaves_release_in_draft(self):
        self.github.interrupt_upload = True
        with self.assertRaises(subprocess.CalledProcessError):
            publisher.update_release(self.args)
        self.github.assets[publisher.ASSET_NAMES[0]]["digest"] = "sha256:" + "f" * 64
        with self.assertRaisesRegex(ValueError, "does not match the signed release"):
            publisher.update_release(self.args)
        self.assertTrue(self.github.release["draft"])
        self.assertEqual(self.github.publications, 0)

    def test_retention_keeps_three_published_versions_and_drafts(self):
        self.github.older_releases = [
            {"id": 13, "draft": False, "tag_name": "v1.0.3", "published_at": "2026-11-30T13:00:00Z"},
            {"id": 12, "draft": False, "tag_name": "v1.0.2", "published_at": "2026-11-27T13:00:00Z"},
            {"id": 11, "draft": False, "tag_name": "v1.0.1", "published_at": "2026-11-25T13:00:00Z"},
            {"id": 10, "draft": False, "tag_name": "v1.0.0", "published_at": "2026-11-22T13:00:00Z"},
            {"id": 19, "draft": True, "tag_name": "v1.2.0", "published_at": None},
        ]
        self.github.interrupt_upload = True
        with self.assertRaises(subprocess.CalledProcessError):
            publisher.update_release(self.args)
        self.assertEqual(self.github.deleted, [])
        publisher.update_release(self.args)
        self.assertEqual(self.github.deleted, [10, 11])
        self.assertEqual({release["id"] for release in self.github.older_releases}, {12, 13, 19})
        publisher.update_release(self.args)
        self.assertEqual(self.github.deleted, [10, 11])


if __name__ == "__main__":
    unittest.main()
