# BBhyper

BBhyper er en selvhostet administrationsplatform til Proxmox VE, Datacenter Manager og Backup Server. Den fælles driftsskærm viser datacentre, klynger, værter, VM’er, containere og tilgængelige lager- og statusdata fra de tilsluttede systemer.

Platformen er under udvikling. Krav og testbeviser følges i [specifikationen](docs/specifikation.md) og [kravregistret](backend/features/registry.json).

## Installation med Docker Compose

Brug en Linux-vært eller Linux-containerbackend med Docker og Compose-plugin, Bash og OpenSSL. Installationen bygger frontend og API, opretter PostgreSQL- og Redis-volumener og starter Nginx med HTTPS.

```bash
bash scripts/install.sh
```

Åbn `https://localhost:8443`. Standardinstallationen lytter på loopback og opretter et certifikat til lokal brug. Certifikatet ligger i `.bbhyper/tls.crt`. Brug det som lokal tillidskilde. Første administrator oprettes i browseren med tokenet fra `.bbhyper/bootstrap-token`.

Til en installation på det private net kan du angive et TLS-certifikat til installationens DNS-navn, den tilhørende private nøgle og serverens lytteadresse på første kørsel.

```bash
BBHYPER_PUBLIC_ORIGIN=https://bbhyper.example.net:8443 \
BBHYPER_LISTEN_ADDRESS=192.0.2.10 \
BBHYPER_TLS_CERT=/etc/tls/bbhyper-fullchain.pem \
BBHYPER_TLS_KEY=/etc/tls/bbhyper.key \
bash scripts/install.sh
```

`--prepare-only` klargør installationsfilerne. En ny kørsel med den eksisterende `.bbhyper`-mappe bruger de samme nøgler og den samme database. `.bbhyper/compose.env` indeholder adressen og porten. Beskyt mappen, som indeholder installationsnøgler og adgangsoplysninger.

## Tilslut Proxmox

Vælg **Forbindelser** og **Tilslut server** i webpanelet. Angiv PVE, PDM eller PBS, en HTTPS-adresse, token-ID og tokenets hemmelighed. Angiv den lokale CA som PEM, hvis den pågældende Proxmox-forbindelse bruger egen CA. Discovery læser inventaret gennem Proxmox-API’erne. Vælg et datacenter, en vært eller en gæst i ressourcetræet for at afgrænse visningen.

## Drift

- Kør `docker compose --env-file .bbhyper/compose.env ps` for at se containertilstanden.
- Kør `docker compose --env-file .bbhyper/compose.env logs api web` for at se loggen.
- Kør `bash scripts/install.sh` fra den opdaterede kode for at bygge og genstarte installationen med de tilhørende databasemigrationer.
- Kør `docker compose --env-file .bbhyper/compose.env down` for at afinstallere de kørende tjenester og bevare data. Databasen og Redis ligger i de navngivne volumener, som fremgår af `compose.yaml`. Bevar også `.bbhyper/master-key` sammen med databasebackuppen for at kunne læse de krypterede Proxmox-forbindelser efter gendannelse.

PostgreSQL og Redis kører på et internt Compose-netværk. API’et tilgås gennem Nginx. PVE, PDM og PBS er særskilte systemer og tilgås med verificeret HTTPS.

## Verificering

Docker-bygget kører Go-testene og bygger React-frontenden med TypeScript. [Installationsprøven](tests/deployment_smoke.py) afprøver HTTPS, frontend-assets, førstegangsopsætning, sessions, CSRF, inventar og kravregistret i en ny Compose-installation. Den kan køres med `python3 tests/deployment_smoke.py` i et frisk testmiljø.

Den nye inventarskærm er afprøvet i Chrome med testdata, herunder datacenterskift, VM-valg, søgning, temaer, forbindelsesformular og mobil layoutbredde. Gennemført driftsvalidering på fysiske Proxmox-installationer registreres særskilt for de enkelte funktioner.
