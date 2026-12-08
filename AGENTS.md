# Arbejdet i BBHyper

Læs [Master-MVP v1.0](docs/specifikation.md) før ændringer i produktets scope. Kravregisteret forbinder hvert krav med dets acceptkriterier og GitHub-sag. [Roadmap](ROADMAP.md) styrer rækkefølgen.

Byg ny funktionalitet på almindelige Linux-komponenter og BBHypers egne services. Test normale brugerflows og håndtér afbrudte operationer, genstart og tidligere data. Gem produktionsdata og hemmeligheder uden for Git. Opret additive databasemigrationer.

Opdatér dokumentation og relevant status i `backend/features/registry.json` sammen med en funktionsændring. Kør `python3 scripts/sync-feature-registry.py` efter ændringer i specifikationen, acceptkriterierne eller status. Testbeviser skal beskrive observeret adfærd og det afprøvede miljø.

Brug udviklingsbranch og review for produktionsændringer. Se [CONTRIBUTING.md](CONTRIBUTING.md) og [TESTING.md](TESTING.md).

Tilføj en versionspost i `CHANGELOG.md` til hver release og brug den i GitHub-release-noterne. Når releasens build og installationsprøve er bestået, fremfør `main` til den præcise testede commit. Udgivelsen skal efterlade højst tre publicerede releases på GitHub og rydde GitHub Actions-cachen efter bekræftet publicering.
