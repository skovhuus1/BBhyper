#!/usr/bin/env python3
"""Publish a previously signed, checked BBHyper build as a GitHub Release."""

import argparse
from datetime import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
from urllib.parse import quote

ASSET_NAMES = (
    "BBHyper-amd64.iso", "bbhyper-update-amd64.tar.zst", "SBOM.json",
    "release-manifest.json", "release-manifest.sig", "SHA256SUMS",
)
GITHUB_ASSET_LIMIT = 2 * 1024**3
PUBLISHED_RELEASE_LIMIT = 3
IMAGE = ASSET_NAMES[0]
DISTRIBUTION = "skovhuus1/BBHyper-Updates"
UPDATE_FILES = ("bbhyper-update-amd64.tar.zst", "release-manifest.json", "release-manifest.sig")


def gh(*arguments: str) -> str:
    return subprocess.check_output(["gh", *arguments], encoding="utf-8")


def api(repository: str, resource: str, paginate: bool = False):
    flags = ["--paginate", "--slurp"] if paginate else []
    return json.loads(gh("api", *flags, f"repos/{repository}/{resource}"))


def commit_at_tag(repository: str, tag: str) -> str:
    ref = api(repository, f"git/ref/tags/{quote(tag, safe='')}")
    target = ref["object"]
    # Git permits annotated tags to point to other annotated tags.
    seen = set()
    while target["type"] == "tag":
        sha = target["sha"]
        if sha in seen or not re.fullmatch(r"[a-f0-9]{40}", sha):
            raise ValueError("Invalid annotated release tag.")
        seen.add(sha)
        target = api(repository, f"git/tags/{sha}")["object"]
    if target["type"] != "commit":
        raise ValueError("The release tag does not reference a commit.")
    return target["sha"]


def main_commit(repository: str) -> str:
    return api(repository, "git/ref/heads/main")["object"]["sha"]


def require_main_fast_forward(repository: str, commit: str) -> None:
    current = main_commit(repository)
    if current != commit and api(repository, f"compare/{current}...{commit}")["status"] != "ahead":
        raise ValueError("The tested release commit cannot fast-forward main.")


def advance_main(repository: str, commit: str) -> None:
    previous = main_commit(repository)
    if previous == commit:
        return
    gh("api", "--method", "PATCH", f"repos/{repository}/git/refs/heads/main",
       "-f", f"sha={commit}", "-F", "force=false", "--silent")
    # A successful ref update can be followed by a stale read. Never repeat the write.
    for delay in (0, 1, 2, 4, 8):
        if delay:
            time.sleep(delay)
        current = main_commit(repository)
        if current == commit:
            return
        if current != previous:
            break
    raise ValueError("GitHub has not confirmed main at the tested release commit.")


def inspect_asset(path: Path, allow_large: bool = False) -> tuple[int, str]:
    if path.is_symlink() or not path.is_file():
        raise ValueError(f"Missing regular release file {path.name}.")
    size = path.stat().st_size
    if size <= 0 or (not allow_large and size >= GITHUB_ASSET_LIMIT):
        raise ValueError(f"{path.name} must be nonempty and smaller than GitHub's 2 GiB per-file limit.")
    with path.open("rb") as file:
        return size, hashlib.file_digest(file, "sha256").hexdigest()


def local_assets(directory: Path) -> dict[str, tuple[int, str]]:
    assets = {}
    for name in ASSET_NAMES:
        assets[name] = inspect_asset(directory / name, allow_large=name == IMAGE)
    canonical = "".join(f"{assets[name][1]}  {name}\n" for name in ASSET_NAMES[:-1])
    if (directory / "SHA256SUMS").read_text(encoding="ascii") != canonical:
        raise ValueError("The final checksum list does not match the release files.")
    return assets


def prepare_upload(args: argparse.Namespace, assets: dict, work: Path) -> tuple[dict, dict, bool]:
    paths = {name: args.directory / name for name in assets}
    if assets[IMAGE][0] < GITHUB_ASSET_LIMIT:
        return paths, assets, False
    parts_directory = work / "parts"
    subprocess.run([
        os.fspath(args.release_tool.resolve()), "split-iso", "--directory", os.fspath(args.directory),
        "--output", os.fspath(parts_directory), "--public-key", os.fspath(args.public_key),
    ], check=True, stdout=subprocess.DEVNULL)
    paths = {}
    physical = {}
    for index, part in enumerate(sorted(parts_directory.iterdir()), start=1):
        name = f"{IMAGE}.part{index:04d}"
        if part.name != name:
            raise ValueError("The ISO splitter produced an unexpected part sequence.")
        paths[name] = part
        physical[name] = inspect_asset(part)
    if not physical or sum(size for size, _ in physical.values()) != assets[IMAGE][0]:
        raise ValueError("The split ISO does not cover the signed image size.")
    for name in ASSET_NAMES[1:-1]:
        paths[name] = args.directory / name
        physical[name] = assets[name]
    sums = work / "SHA256SUMS"
    sums.write_bytes("".join(f"{digest}  {name}\n" for name, (_, digest) in physical.items()).encode("ascii"))
    paths[sums.name] = sums
    physical[sums.name] = inspect_asset(sums)
    if len(physical) > 1000:
        raise ValueError("The split release exceeds GitHub's 1000-asset limit.")
    return paths, physical, True


def list_releases(repository: str) -> list[dict]:
    pages = api(repository, "releases?per_page=100", paginate=True)
    return [release for page in pages for release in page]


def lookup_release(repository: str, tag: str) -> dict | None:
    matches = [release for release in list_releases(repository) if release["tag_name"] == tag]
    if len(matches) > 1:
        raise ValueError("Multiple GitHub releases have this tag.")
    return matches[0] if matches else None


def verified_remote_assets(repository: str, release_id: int, expected: dict) -> set[str]:
    pages = api(repository, f"releases/{release_id}/assets?per_page=100", paginate=True)
    present = set()
    for page in pages:
        for asset in page:
            name = asset["name"]
            if name in present or name not in expected:
                raise ValueError(f"Unexpected or duplicate GitHub asset {name!r}.")
            size, digest = expected[name]
            if asset["state"] != "uploaded" or asset["size"] != size or asset.get("digest") != f"sha256:{digest}":
                raise ValueError(f"GitHub asset {name!r} does not match the signed release.")
            present.add(name)
    return present


def prune_releases(repository: str, current_id: int) -> None:
    published = [release for release in list_releases(repository) if not release["draft"]]
    if not any(release["id"] == current_id for release in published):
        raise ValueError("The verified release is missing from GitHub's published release list.")
    if len(published) <= PUBLISHED_RELEASE_LIMIT:
        return
    published.sort(
        key=lambda release: (datetime.fromisoformat(release["published_at"]), release["id"]),
        reverse=True,
    )
    kept = published[:PUBLISHED_RELEASE_LIMIT]
    if not any(release["id"] == current_id for release in kept):
        raise ValueError("The confirmed release is outside the three most recently published versions.")
    for release in reversed(published[PUBLISHED_RELEASE_LIMIT:]):
        gh("api", "--method", "DELETE", f"repos/{repository}/releases/{int(release['id'])}", "--silent")
        print(f"Removed old GitHub release {release['tag_name']}.", file=sys.stderr)
    remaining = [release for release in list_releases(repository) if not release["draft"]]
    if len(remaining) > PUBLISHED_RELEASE_LIMIT or not any(release["id"] == current_id for release in remaining):
        raise ValueError("GitHub has not confirmed the expected release retention state.")


def update_release(args: argparse.Namespace) -> str:
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", args.repository):
        raise ValueError("Expected a GitHub repository in owner/name form.")
    if not re.fullmatch(r"v[0-9][A-Za-z0-9.+-]*", args.tag) or not re.fullmatch(r"[a-f0-9]{40}", args.commit):
        raise ValueError("Invalid release tag or commit.")
    assets = local_assets(args.directory)
    subprocess.run([
        os.fspath(args.release_tool.resolve()), "verify", "--directory", os.fspath(args.directory),
        "--manifest", os.fspath(args.directory / "release-manifest.json"),
        "--signature", os.fspath(args.directory / "release-manifest.sig"),
        "--public-key", os.fspath(args.public_key),
    ], check=True, stdout=subprocess.DEVNULL)
    manifest = json.loads((args.directory / "release-manifest.json").read_bytes())
    if (manifest["version"], manifest["channel"], manifest["commit"]) != (args.tag[1:], args.channel, args.commit):
        raise ValueError("Release tag, channel or commit differs from the verified manifest.")
    if getattr(args, "distribution", False):
        if args.repository != DISTRIBUTION or args.advance_main:
            raise ValueError("Invalid distribution destination or mode.")
        selected = {name: assets[name] for name in UPDATE_FILES}
        paths = {name: args.directory / name for name in UPDATE_FILES}
        with tempfile.TemporaryDirectory() as work:
            return publish_assets(args, paths, selected, False, Path(work), distribution=True)
    if commit_at_tag(args.repository, args.tag) != args.commit:
        raise ValueError("The remote release tag does not point to the verified commit.")
    if args.advance_main:
        require_main_fast_forward(args.repository, args.commit)
    with tempfile.TemporaryDirectory() as work:
        paths, physical, split = prepare_upload(args, assets, Path(work))
        return publish_assets(args, paths, physical, split, Path(work))


def publish_assets(args: argparse.Namespace, paths: dict, assets: dict, split: bool, work: Path, distribution: bool = False) -> str:
    prerelease = args.channel != "stable"
    marker = f"<!-- BBHyper signed manifest {assets['release-manifest.json'][1]} -->"
    release = lookup_release(args.repository, args.tag)
    if release is None:
        notes = args.notes.read_text(encoding="utf-8").strip()
        if not notes:
            raise ValueError("Release notes are required.")
        if split:
            guide = f"https://github.com/{args.repository}/blob/{args.commit}/CONTRIBUTING.md#saml-et-opdelt-installations-iso"
            notes += f"\n\nInstallations-ISO'et hentes i dele. [Saml og verificér én ISO-fil]({guide})."
        body = work / "notes.md"
        body.write_text(f"{notes}\n\n{marker}\n", encoding="utf-8")
        # A distribution tag belongs to the standalone feed's own history.
        target = ["--target", main_commit(args.repository)] if distribution else ["--target", args.commit, "--verify-tag"]
        gh("release", "create", args.tag, "--repo", args.repository, *target,
           "--draft", f"--prerelease={str(prerelease).lower()}",
           "--title", f"BBHyper {args.tag[1:]}", "--notes-file", os.fspath(body))
        release = lookup_release(args.repository, args.tag)
        # GitHub can acknowledge creation before the draft appears in the release list.
        for delay in (1, 2, 4):
            if release is not None:
                break
            time.sleep(delay)
            release = lookup_release(args.repository, args.tag)
    if release is None:
        raise ValueError("The created draft is not yet visible on GitHub. Retry to resume it.")
    if release["prerelease"] != prerelease or not (release["body"] or "").rstrip().endswith(marker):
        raise ValueError("An existing release with this tag belongs to a different signed build.")

    release_id = release["id"]
    present = verified_remote_assets(args.repository, release_id, assets)
    missing = [os.fspath(paths[name].resolve()) for name in assets if name not in present]
    if missing and not release["draft"]:
        raise ValueError("The published release is missing assets.")
    if missing:
        gh("release", "upload", args.tag, "--repo", args.repository, *missing)
    if verified_remote_assets(args.repository, release_id, assets) != set(assets):
        raise ValueError("GitHub has not confirmed the full release.")
    if not distribution and commit_at_tag(args.repository, args.tag) != args.commit:
        raise ValueError("The remote release tag changed before publication.")
    if args.advance_main:
        advance_main(args.repository, args.commit)
    if release["draft"]:
        gh("release", "edit", args.tag, "--repo", args.repository, "--draft=false")
    published = api(args.repository, f"releases/{release_id}")
    if (published["draft"] or published["tag_name"] != args.tag or published["prerelease"] != prerelease
            or not (published["body"] or "").rstrip().endswith(marker)):
        raise ValueError("GitHub has not confirmed publication of the expected release.")
    if distribution:
        return published["html_url"]
    prune_releases(args.repository, release_id)
    try:
        gh("cache", "delete", "--repo", args.repository, "--all", "--succeed-on-no-caches")
    except subprocess.CalledProcessError as error:
        raise ValueError("The release is published. Retry the publication command to finish clearing the GitHub Actions cache.") from error
    print(f"GitHub Actions cache cleared for {args.repository}.", file=sys.stderr)
    return published["html_url"]


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("repository")
    parser.add_argument("directory", type=Path)
    parser.add_argument("tag")
    parser.add_argument("commit")
    parser.add_argument("channel", choices=("stable", "beta", "development"))
    parser.add_argument("notes", type=Path)
    parser.add_argument("--release-tool", type=Path, required=True)
    parser.add_argument("--public-key", type=Path, required=True)
    parser.add_argument("--advance-main", action="store_true", help="Fast-forward main to the verified commit before making the release public.")
    parser.add_argument("--distribution", action="store_true", help="Publish only the signed update files to the standalone feed.")
    args = parser.parse_args()
    try:
        print(update_release(args))
    except (ValueError, KeyError, OSError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))


if __name__ == "__main__":
    main()
