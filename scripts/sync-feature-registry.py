#!/usr/bin/env python3
"""Synchronize the versioned specification, API registry and review document."""

import argparse
import csv
import hashlib
import json
import re
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
SPEC = ROOT / "docs/specifikation.md"
ACCEPTANCE = ROOT / "docs/feature-acceptance.tsv"
REGISTRY = ROOT / "backend/features/registry.json"
DOCUMENT = ROOT / "FEATURE-REGISTRY.md"
IDS = [f"{number:03d}" for number in range(1, 101)]
REPLACED_DEPENDENCIES = {
    "PVE": "BBHyper Node Agent",
    "PDM": "BBHyper Cluster Engine",
    "PBS": "BBHyper Universal Backup Engine",
    "PBS-live-restore": "BBHyper Live Restore Gateway",
}


def load_registry():
    specification = SPEC.read_bytes()
    scope = specification.decode("utf-8").split("## 10. Samtlige 100", 1)[1]
    scope = scope.split("## 11. Native Compute Engine", 1)[0]
    rows = re.findall(r"^\| (\d{3}) \| ([^|]+) \| ([^|]+) \|\r?$", scope, re.MULTILINE)
    if [row[0] for row in rows] != IDS:
        raise ValueError("specifikationen skal indeholde ID 001–100 i rækkefølge")
    with ACCEPTANCE.open(encoding="utf-8", newline="") as src:
        tests = list(csv.DictReader(src, delimiter="\t"))
    if [test["ID"] for test in tests] != IDS:
        raise ValueError("acceptkriterierne skal dække ID 001–100")
    registry = json.loads(REGISTRY.read_bytes())
    if [feature["id"] for feature in registry["features"]] != IDS:
        raise ValueError("kravregistret skal indeholde ID 001–100 i rækkefølge")
    for (feature_id, name, requirement), feature, test in zip(rows, registry["features"], tests, strict=True):
        if not test["Kompatibilitetskrav"] or not test["Acceptkriterier"]:
            raise ValueError("mangler kriterier for krav " + feature_id)
        feature.update(name=name, requirement=requirement, compatibility=test["Kompatibilitetskrav"],
                       acceptanceCriteria=[test["Acceptkriterier"]])
        feature["dependencies"] = list(dict.fromkeys(
            REPLACED_DEPENDENCIES.get(dependency, dependency) for dependency in feature["dependencies"]
        ))
    registry["specificationSHA256"] = hashlib.sha256(specification).hexdigest()
    return registry


def render_document(registry):
    lines = [
        "# BBHyper kravregister", "",
        "De 100 funktioner følger [Master-MVP v1.0](docs/specifikation.md).",
        "Kompatibilitetskrav angiver forudsætninger. Versionsstøtte og verifikationsbeviser registreres efter test.", "",
    ]
    for feature in registry["features"]:
        prefix = feature["id"] + " · " + feature["name"]
        lines += ["## " + prefix, "", feature["requirement"], "",
                  "- Implementering — " + feature["status"], "- Test — " + feature["testStatus"],
                  "- Afhængigheder — " + ", ".join(feature["dependencies"]),
                  "- Kompatibilitet — " + feature["compatibility"],
                  "- Rolle — " + feature["requiredPermissions"]["platformRole"]]
        if feature["supportedVersions"]:
            lines.append("- Verificerede versioner — " + ", ".join(feature["supportedVersions"]))
        issue = feature.get("githubIssue")
        if issue:
            lines.append("- [GitHub Issue](" + issue + ")")
        for item in feature["validationEvidence"]:
            lines.append("- Verifikationsbevis — " + item)
        lines += ["", "**Acceptkriterier**", "", *["- " + item for item in feature["acceptanceCriteria"]], ""]
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="kontrollér artefakter uden at ændre dem")
    args = parser.parse_args()
    registry = load_registry()
    artifacts = {
        REGISTRY: json.dumps(registry, ensure_ascii=False, indent=2) + "\n",
        DOCUMENT: render_document(registry),
    }
    for path, content in artifacts.items():
        expected = content.encode()
        if args.check:
            if not path.exists() or path.read_bytes() != expected:
                raise SystemExit(f"{path.relative_to(ROOT)} er forældet. Kør python3 scripts/sync-feature-registry.py.")
        else:
            path.write_bytes(expected)


if __name__ == "__main__":
    main()
