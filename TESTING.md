# Test

| Kontrol | Sådan køres den | Dækning |
|---|---|---|
| Kravregister | `python3 scripts/sync-feature-registry.py --check` | Specifikationens hash, krav 001–100 og genereret oversigt |
| Go | `go test ./...` | Blandt andet TLS, agenttoken, VM-definitioner, sessioner og krypterede credentials |
| Web | `npm run build` i `frontend` | TypeScript og versionsbuild |
| Kode og afhængigheder | GitHub Actions `go-quality` og `web-quality` | Go-formatering, modulintegritet, tests, statisk analyse og sårbarhedsscanning af Go- og npm-afhængigheder |
| Management | `tests/deployment_smoke.py` efter Compose-opstart | HTTPS, adminopsætning, lokal værtsregistrering via mTLS, session, CSRF, adgangskontrol og persistens efter genstart. CI kontrollerer også deduplikering af VM-job, journal og en afvisning fra værten uden QEMU. |
| QEMU | `BBHYPER_TEST_QEMU=1 go test -v ./compute-engine -run TestNativeQEMU` på Linux med QEMU, binutils og xorriso | QCOW2-oprettelse, boot fra skrivebeskyttet test-ISO i bibliotek og katalogcache, serielt output, QMP-pause og genoptagelse. CI kræver både TCG og KVM |
| Image | GitHub Actions `native-iso` | Build fra Debian, BIOS- og EFI-bootposter samt start af det byggede system til konsollen uden netværk |
| Installeret appliance | `tests/iso_install_smoke.sh` | Offline-installation, HTTPS, lokal node, delt ISO-cache, oprydning efter sidste VM- og opgavereference og bevaring ved eksplicit valg. Med eksponeret KVM kontrolleres frakobling under drift og efter genstart. |
| Ubuntu Server-gæst | `.github/workflows/ubuntu-autoinstall.yml` | Verificerer en officiel ISO og kører Subiquity offline i KVM via værtsagenten og den normale systemd-enhed. Kontrollerer systemd-credentials, første boot fra QCOW2 med den angivne identitet, persisteret ISO-frigivelse og genstart af gæsten. |
| Releaseintegritet | `go test ./update-engine` og Linux-jobbet `native-iso` | Ed25519-verifikation af manifest, SHA256 for alle releasefiler og separat kontrol af opdateringspakken i et nodemiljø. Linux-jobbet kontrollerer også versionssammenfald mellem de byggede dele. |
| ISO-download | `go test ./backend/media` og Compose-driftsprøven | Genoptagelse af afbrudt HTTPS-transfer, SHA256, genbrug og bevarelse af eksisterende filer. Compose afprøver batch, deduplikering, skjulte kildeparametre og netværksafgrænsning på agenten. |
| OS-katalog | `go test ./backend/catalog` med `gpgv` | Udgiversignatur, afvisning af ændret liste, annoncerede versioner, bortfaldne filer og godkendte spejlinger |

Sluttest for et krav registreres med kilde, commit, testmiljø, versionsforudsætninger og observeret resultat. Produktionsverifikation følger [§46 i Master-MVP](docs/specifikation.md).

## Verificeret på udviklingsgrenen

- Commit `f5b735d` bestod gennem HTTPS med oprindelig adminopsætning, automatisk lokal værtsregistrering via mTLS, CSRF og persistens af etableret installation efter restart af database, Redis og management. [Linux-driftsprøve](https://github.com/skovhuus1/BBhyper/actions/runs/46517905927)
- Commit `b81a31f` bestod oprettelse af QCOW2-disk, QMP-tilstand, pause og genoptagelse i QEMU med softwareaccelerering. KVM-delen blev sprunget over i det forsøg på grund af runnerens enhedsrettigheder. [Første QEMU-test](https://github.com/skovhuus1/BBhyper/actions/runs/46515591033)
- Commit `ba0b530` bestod samme QEMU-test med både TCG og KVM. Debian-bygget producerede ISO med BIOS- og EFI-bootposter og bestod checksumkontrollen. Det forsøg stoppede under opslagsfasen i bootprøven. [ISO-byg og KVM-test](https://github.com/skovhuus1/BBhyper/actions/runs/46516600518)
- Lokal analyse med `govulncheck v1.10.0` fandt ingen sårbare symboler eller pakker i den analyserede Linux-kode. Analysen rapporterede 18 sårbarheder i refererede moduler uden påvist kald fra BBHyper. `npm audit --omit=dev` rapporterede 0 sårbarheder for produktionsafhængigheder.
- Efter opdatering af Vite og esbuild rapporterede `npm audit` 0 kendte sårbarheder i webprojektets afhængigheder.
- Commit `7900be2` bestod CI-jobbene for Go og web. Den tilhørende Linux-driftsprøve bekræftede, at første login kan gennemføres efter et afvist opsætningsforsøg, hvor den lokale agent var nede. [Kodetest og sikkerhed](https://github.com/skovhuus1/BBhyper/actions/runs/46520621854) [Driftsprøve med genforsøg](https://github.com/skovhuus1/BBhyper/actions/runs/46520621502)
- `bbhyper-release` signerede og verificerede en lokal testpakke med en midlertidig Ed25519-nøgle. En efterfølgende ændring af pakkefilen blev afvist.
- Udviklings-ISO'en fra `8e4bc0a` bestod checksum, live-boot uden netværkskort i QEMU/KVM og installation fra samme medie til en tom virtuel disk. Det installerede system bestod HTTPS, lokal værtsregistrering og genstart af management. [Offline-installationsprøve](https://github.com/skovhuus1/BBhyper/actions/runs/46522396631)
- To lokale testbyg med identiske Linux-binarier og samme webfixture gav samme SHA256 for opdateringsarkivet. Indhold og versionsfil blev kontrolleret. En separat CycloneDX-test med en Debian-tekstfixture og de faktiske Go- og npm-metadata fandt komponenter fra alle tre kilder uden dubletter.
- Commit `84455d4` bootede en BIOS-testgæst fra et administreret ISO under både TCG og KVM. Testen modtog et serielt signal fra gæsten, bekræftede skrivebeskyttelse via QMP og gennemførte pause og genoptagelse. [Gæsteboot i Linux-jobbet](https://github.com/skovhuus1/BBhyper/actions/runs/46527156111/job/142231101161)
- Det lokale releaseværktøj verificerede en udviklingspakke i en mappe med kun opdateringsarkivet. Efter ændring af arkivet afviste værktøjet filen. Forsøget brugte en midlertidigt genereret Ed25519-nøgle og et ISO-fixture til manifestet.
- Commit `05f7232` bestod den samlede offline-installation. Den installerede vært oprettede og startede en VM gennem HTTPS-API’et. VM’en var fortsat aktiv efter genstart af management, og opgavehistorikken blev bevaret. Manifestet og det separate opdateringsarkiv bestod også signatur- og checksumkontrollen. [Offline-test på installeret KVM-vært](https://github.com/skovhuus1/BBhyper/actions/runs/46529991347)
- Værtsagentens mTLS-endpoint hentede Alpine Virtual 3.24.4 fra Alpine Linux, matchede udgiverens SHA256 for alle 70.254.592 bytes og genbrugte derefter den verificerede fil. Forsøget brugte en isoleret agentproces og et midlertidigt ISO-lager. [Alpine Linux-downloads](https://alpinelinux.org/downloads/)
- En lokal liveprøve af katalogets kildehentning bestod for Ubuntu 22.04, 24.04 og 26.04 LTS samt Debian 13. Prøven validerede signaturerne og læste filstørrelser for 12 tilgængelige amd64-medier via HTTPS. [Ubuntu ISO-kilder](https://releases.ubuntu.com/) [Debian 13](https://www.debian.org/releases/trixie/)
- En browserprøve med den byggede klient, BBHypers API og en isoleret PostgreSQL-kompatibel database valgte Ubuntu Server 24.04 og Debian i samme batch. Kataloget bevarede de verificerede udgaver i databasen, og begge ISO-opgaver blev gemt med udgave, signeringsnøgle og SHA256.
- En lokal browserprøve valgte Ubuntu Server 24.04 i VM-guiden og sendte samme bestilling igen. Arbejderen brugte en testagent til at simulere en afbrudt VM-oprettelse. Det persistente job fortsatte fra den verificerede ISO-reference, udførte kun ét downloadtrin og bevarede udgave og SHA256 i historikken.
