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
