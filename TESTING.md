# Test

| Kontrol | Sådan køres den | Dækning |
|---|---|---|
| Kravregister | `python3 scripts/sync-feature-registry.py --check` | Specifikationens hash, krav 001–100 og genereret oversigt |
| Go | `go test ./...` | Blandt andet TLS, agenttoken, VM-definitioner, sessioner og krypterede credentials |
| Web | `npm run build` i `frontend` | TypeScript og versionsbuild |
| Management | `tests/deployment_smoke.py` efter Compose-opstart | HTTPS, adminopsætning, lokal værtsregistrering via mTLS, session, CSRF, adgangskontrol og persistens efter genstart |
| QEMU | `BBHYPER_TEST_QEMU=1 go test -v ./compute-engine -run TestNativeQEMU` på Linux | Faktisk QEMU-proces, diskoprettelse, pause og genoptagelse. KVM-delen afhænger af en tilgængelig KVM-enhed |
| Image | GitHub Actions `native-iso` | Build fra Debian, BIOS- og EFI-bootposter samt start af det byggede system til konsollen uden netværk |
| Installeret appliance | `tests/iso_install_smoke.sh` | Offline-installation på en tom QEMU-testdisk, første login, lokal node og genstart af management |

Sluttest for et krav registreres med kilde, commit, testmiljø, versionsforudsætninger og observeret resultat. Produktionsverifikation følger [§46 i Master-MVP](docs/specifikation.md).

## Verificeret på udviklingsgrenen

- Commit `f5b735d` bestod gennem HTTPS med oprindelig adminopsætning, automatisk lokal værtsregistrering via mTLS, CSRF og persistens af etableret installation efter restart af database, Redis og management. [Linux-driftsprøve](https://github.com/skovhuus1/BBhyper/actions/runs/46517905927)
- Commit `b81a31f` bestod oprettelse af QCOW2-disk, QMP-tilstand, pause og genoptagelse i QEMU med softwareaccelerering. KVM-delen blev sprunget over i det forsøg på grund af runnerens enhedsrettigheder. [Første QEMU-test](https://github.com/skovhuus1/BBhyper/actions/runs/46515591033)
- Commit `ba0b530` bestod samme QEMU-test med både TCG og KVM. Debian-bygget producerede ISO med BIOS- og EFI-bootposter og bestod checksumkontrollen. Det forsøg stoppede under opslagsfasen i bootprøven. [ISO-byg og KVM-test](https://github.com/skovhuus1/BBhyper/actions/runs/46516600518)
