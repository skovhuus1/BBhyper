#!/usr/bin/env python3
"""Collect installed Debian packages and the actual Go and npm build inputs."""

import argparse
import json
from pathlib import Path
from urllib.parse import quote

BINARIES = ("bbhyper", "bbhyper-agent", "bbhyper-compute", "bbhyper-release")


def component(ecosystem, name, version, *, scope="required", qualifier=""):
    purl = f"pkg:{ecosystem}/{quote(name, safe='/')}@{quote(version, safe='')}{qualifier}"
    return {"type": "library", "name": name, "version": version, "purl": purl, "scope": scope, "bom-ref": purl}


def debian_components(manifest):
    with manifest.open(encoding="utf-8") as file:
        for line in file:
            if not line.strip():
                continue
            package, version = line.split()
            name, marker, architecture = package.partition(":")
            qualifiers = "?distro=trixie"
            if marker:
                qualifiers = f"?arch={quote(architecture, safe='')}&distro=trixie"
            yield component("deb", f"debian/{name}", version, qualifier=qualifiers)


def go_components(appliance):
    for binary in BINARIES:
        metadata = json.loads((appliance / (binary + ".build.json")).read_bytes())
        yield component("golang", "go", metadata["GoVersion"].removeprefix("go"))
        for module in (metadata.get("Deps") or []):
            source = module.get("Replace", module)
            yield component("golang", source["Path"], source["Version"])


def npm_components(lock):
    for path, package in json.loads(lock.read_bytes())["packages"].items():
        if not path or "version" not in package:
            continue
        name = package.get("name") or path.rsplit("node_modules/", 1)[-1]
        scope = "optional" if package.get("dev") or package.get("optional") else "required"
        yield component("npm", name, package["version"], scope=scope)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--debian-manifest", required=True, type=Path)
    parser.add_argument("--appliance", required=True, type=Path)
    parser.add_argument("--npm-lock", required=True, type=Path)
    parser.add_argument("--version", required=True)
    args = parser.parse_args()
    components = {}
    for source in (debian_components(args.debian_manifest), go_components(args.appliance), npm_components(args.npm_lock)):
        for item in source:
            key = item["bom-ref"]
            if key not in components or item["scope"] == "required":
                components[key] = item
    print(json.dumps({
        "$schema": "https://cyclonedx.org/schema/bom-1.6.schema.json",
        "bomFormat": "CycloneDX",
        "specVersion": "1.6",
        "version": 1,
        "metadata": {"component": {"type": "application", "name": "BBHyper", "version": args.version}},
        "components": [components[key] for key in sorted(components)],
    }, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
