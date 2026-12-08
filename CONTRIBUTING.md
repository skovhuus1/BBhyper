# Bidrag

Arbejd på en branch med en entydig GitHub-sag som reference. Genbrug de eksisterende labels og forklar ændring, verifikation og relevante begrænsninger i pull request. Produktbranch `main` er mål for gennemgåede ændringer, og `development` samler integration.

GitHub beskytter `main` mod sletning og historikomskrivning. Før den præcise udgivelsescommit kan fremføres, skal GitHub Actions have gennemført `go-quality`, `web-quality`, `compose` og `native-iso` på samme commit. Udgivelsesworkflowet verificerer derudover det versionsbundne installationsmedie og opdateringspakken. Kodegennemgang sker på pull requests til `development`. [Regelsæt for main](https://github.com/skovhuus1/BBhyper/rules/28838036)

```bash
python3 scripts/sync-feature-registry.py --check
go test ./...
cd frontend
npm ci
npm run build
```

Versionsnumre følger SemVer. Release workflows skal reproducere det versionsbundne installationsimage, opdateringspakke og manifest, og produktionsudgivelse skal have godkendelse i GitHub.

## Signering og offline-verifikation

Udviklingsværktøjet `bbhyper-release` danner manifestet ud fra `BBHyper-amd64.iso`, `bbhyper-update-amd64.tar.zst` og `SBOM.json`. Det signerer de præcise manifestbytes med Ed25519. Verifikatoren bruger den betroede offentlige nøgle, filstørrelserne og de underskrevne SHA256-værdier.

Kør `bash packaging/build-update.sh .bbhyper-build/appliance release 0.1.0-dev.1` for at bygge opdateringsarkivet af de samme byggede programmer, det statiske webpanel og de versionsstyrede systemfiler. Pakken bygges med sorteret filrækkefølge og Git-committens tidsstempel. Linux-jobbet kontrollerer ISO, opdateringsarkiv og CycloneDX-SBOM samlet. Jobbet signerer manifestet med en midlertidig nøgle til testen og udgiver udviklingsfilerne uden den midlertidige signatur.

```bash
bbhyper-release manifest --version 0.1.0-dev.1 --channel development \
  --commit "$(git rev-parse HEAD)" --directory release > release/release-manifest.json
bbhyper-release sign --manifest release/release-manifest.json \
  --private-key /secure/release-key.pem > release/release-manifest.sig
bbhyper-release verify --manifest release/release-manifest.json \
  --signature release/release-manifest.sig --directory release \
  --public-key /trusted/bbhyper-release.pem
```

En node kan verificere en separat opdateringspakke offline med `--artifact bbhyper-update-amd64.tar.zst`. Pakken kontrolleres mod det fulde signerede manifest med den samme betroede offentlige nøgle.

### Publicér en signeret release

Workflowet **Udgiv signeret BBHyper** køres manuelt fra et eksisterende SemVer-tag som `v0.2.0-beta.1`. Stable bruger en commit fra `main`. Beta og Development bruger en prerelease fra `development`. Kodetest og installationsprøve skal være bestået for samme commit, før workflowet bygger og tester det versionsbundne ISO og opdateringspakken.

Konfigurér GitHub-miljøet `bbh-release` med `BBHYPER_RELEASE_SIGNING_KEY` som en Ed25519-privatnøgle i PKCS#8-PEM og `BBHYPER_RELEASE_PUBLIC_KEY` som den separate, betroede offentlige PEM-nøgle. Angiv godkendere og tilladte tags i miljøbeskyttelsen, når repositoryets GitHub-plan understøtter det. Både ændringer og kendte begrænsninger er påkrævet ved start af en udgivelse. [GitHub-miljøer og adgangsregler](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments)

Workflowet signerer manifestet efter de native tests. Det opretter en kladde, uploader ISO, opdateringspakke, manifest, signatur, SHA-256-liste og SBOM og kontrollerer filstørrelser og SHA-256 i GitHubs svar. En afbrudt upload kan genoptages med den allerede testede buildartefakt. Udgivelsen publiceres først, når alle filer matcher og tagget stadig peger på den testede commit. [GitHub Releases](https://cli.github.com/manual/gh_release_create)

Tilføj en versionspost i [versionshistorikken](CHANGELOG.md) som del af den commit, der skal bygges og testes. Workflowet afviser et tag uden en entydig versionspost. Brug samme ændringer i GitHub-release-noterne, og link til de beståede prøver. Når GitHub har bekræftet de signerede filer i kladden, fremfører workflowet `main` med fast-forward til den testede commit og kontrollerer referencen før publicering.

Efter vellykket publicering bevarer udgivelsesværktøjet de tre senest publicerede releases på tværs af kanalerne, målt efter GitHubs publiceringstidspunkt. Det sletter overskydende GitHub-releases og bevarer kladder og Git-tags.

### Byg og publicér en lokal udviklingsrelease

Hvis udviklingsnøglen opbevares lokalt, kan du starte **Udgiv signeret BBHyper** fra versions-tagget med `channel=development` og `signing=local`. Workflowet kontrollerer tag og branch, kræver bestået kodetest og driftsprøve for den præcise commit og kører den versionsbundne offlineinstallation. Hent det godkendte artefakt `BBHyper-amd64-release-<version>` fra den afsluttede kørsel til lokal signering og publicering.

Versionsbundne udviklingsbuilds bygger også updateren fra den fastlåste `0.1.0-dev.83`-commit. Den gamle updater læser den nye opdateringspakke med en midlertidig testsignatur og skal kunne planlægge versionsskiftet på en disponibel systemrod. Lokalt kan du køre den samme kontrol med `packaging/check-upgrade-plan.sh` og det tidligere udgivelsesværktøj.

Brug en ren checkout af udgivelsescommittet på en Linux-buildvært. Skriv versionsposten i changelog før buildet, og vælg samme SemVer-version i binarier, ISO, manifest og tag. Kør kodetest og installationsprøverne fra `.github/workflows/native-iso.yml` lokalt. Workflowet viser kommandoerne til at bygge de versionsbundne filer, kontrollere BIOS- og UEFI-bootposterne og afprøve installationen uden netværk. Gem testloggen for den præcise commit og det SHA-256-verificerede ISO.

En ny commit på en pull request erstatter dens tidligere native ISO-kørsel. Push til de faste grene og en versionsbundet release får hver sin kørsel med den fulde ISO-prøve. [ISO-build og installationsprøver](.github/workflows/native-iso.yml)

GitHub bygger binærfiler og webpanel én gang. QEMU-prøverne og ISO-bygningen kontrollerer kildecommit, version og SHA-256 på samme arkiv. Værtsinstallation, opstarts- og gæsteprøver samt RAID kører parallelt på hver sin runner med det samme ISO, som hver runner kontrollerer med SHA-256. Hvis runnerens Ubuntu-spejl overskrider tidsgrænsen under download, prøver jobbet Ubuntu-arkivet over HTTPS. Den krævede kontrol `native-iso` frigiver først det versionsbundne artefakt, når alle prøver er bestået.


Kør `packaging/sign-release.sh` på de testede filer med den eksisterende nøgle til udviklingskanalen. Bevar den private nøgle i den lokale signeringsopsætning, og brug den offentlige nøgle som tillidsanker på værterne. Forbered release-noterne fra changelog med testmiljø, testresultater og kendte begrænsninger.

Push tagget til GitHub, når det matcher det verificerede manifest. Kør `packaging/publish-github-release.py` med repository, filmappe, tag, commit, kanal, noter, verifikationsværktøj og den betroede offentlige nøgle. Brug `--advance-main`, når build og installationsprøve er bestået for committet. Værktøjet verificerer filerne i en kladde, fast-forwarder `main`, publicerer releasen og håndhæver grænsen på tre publicerede releases.

Efter bekræftet publicering tømmes repositoryets GitHub Actions-cache. Brug en konto med Actions-skriveadgang ved lokal publicering. Hvis oprydningen fejler, genoptager samme publiceringskommando fra den verificerede udgivelse.

Ved lokal publicering bruges GitHub til tag, versionshistorik og download. [ISO-build og installationsprøver](.github/workflows/native-iso.yml) [Signeringsværktøj](packaging/sign-release.sh) [Publiceringsværktøj](packaging/publish-github-release.py)

GitHub kræver, at hver releasefil er under 2 GiB. Hvis ISO'et når grænsen, deler workflowet det i nummererede dele på højst 1 GiB. Det signerede manifest beskriver stadig den komplette, officielle ISO-fil med dens størrelse og SHA-256. [GitHubs grænser for releasefiler](https://docs.github.com/en/repositories/releasing-projects-on-github/about-releases#storage-and-bandwidth-quotas)

### Saml et opdelt installations-ISO

`bbhyper-release fetch-iso` henter en publiceret release fra GitHub. Det finder automatisk den komplette ISO eller de nummererede dele, validerer signaturen og skriver én `BBHyper-amd64.iso`. Brug `--token-file` med et afgrænset læsetoken til private repositories. Værktøjet kan bygges med `go build -o bbhyper-release ./backend/cmd/bbhyper-release` fra releasetagget før første installation.

```bash
./bbhyper-release fetch-iso --tag v0.2.0-beta.1 \
  --public-key /trusted/bbhyper-release.pem --output verified
```

Hvis filerne allerede er hentet, skal de nummererede dele, `release-manifest.json` og `release-manifest.sig` ligge i samme mappe.

```bash
./bbhyper-release assemble-iso --directory downloads \
  --public-key /trusted/bbhyper-release.pem --output verified
```

Kommandoen publicerer mappen `verified` med `BBHyper-amd64.iso`, når hele imagefilen matcher det signerede manifest. Gennemført samling kan gentages på samme destination, hvor den eksisterende ISO verificeres og genbruges. Kommandolinjen bevarer en eksisterende fil, der har andre bytes.

### Importér en signeret opdateringspakke offline

Læg `bbhyper-update-amd64.tar.zst`, `release-manifest.json` og `release-manifest.sig` i en mappe på managementserveren. Hent den betroede offentlige nøgle gennem en separat kanal.

```bash
sudo -u bbhyper /usr/lib/bbhyper/bbhyper-release stage \
  --directory /mnt/release --public-key /etc/bbhyper/trust/release.pem
```

Kommandoen bruger `/etc/bbhyper/version` og kan også få en bestemt målversion med `--installed-version`. Kanalen er som standard `stable`. Vælg `--channel beta` eller `--channel development` for en testinstallation. Under nøglerotation kan administratoren angive flere betroede nøgler ved at gentage `--public-key`.

Kommandoen tjekker versionsrækkefølgen, signaturen og pakkens SHA-256, før den publicerer pakken og det signerede manifest samlet i `/var/lib/bbhyper/update-cache`. En ny import af samme manifest genbruger den verificerede kopi. Kommandoen forbereder pakken til senere distribution og installation.

Brug managementservicens bruger `bbhyper` til `stage` og `fetch`, når de deler standardcachen med webpanelet. Giv brugeren læseadgang til de nødvendige pakke- og nøglefiler. Brug `--cache` for en selvstændig cache i et andet miljø.

### Forhåndsvis en opdatering på en node

Kør `plan-node` med den hentede eller offline-importerede pakke, det signerede manifest og den betroede offentlige nøgle.

```bash
sudo /usr/lib/bbhyper/bbhyper-release plan-node \
  --directory /mnt/release --public-key /etc/bbhyper/trust/release.pem
```

Planen læser nodens BBHyper-version og Debian-udgave, kontrollerer maskinarkitekturen og genverificerer arkivets SHA-256. Den rapporterer filer relativt til systemroden og viser `add`, `replace`, `keep` eller `review-config`. `review-config` betyder, at den eksisterende konfigurationsfil afviger fra pakkens version. Kommandoen er skrivebeskyttet for nodens systemfiler og fungerer uden internet. Brug `--channel development` til udviklingsreleases. Brug `--system-root` til at inspicere et monteret system.

Godkend `planId` fra den gennemgåede plan for at klargøre filerne på Debian.

```bash
sudo /usr/lib/bbhyper/bbhyper-release prepare-node \
  --directory /mnt/release --public-key /etc/bbhyper/trust/release.pem \
  --expect-plan "$PLAN_ID"
```

Brug samme kanal og systemrod som ved forhåndsvisning. Klargøring gemmer den signerede pakke, kandidatfilerne og en kopi af de berørte eksisterende filer med hashes, filtilstand, ejer og gruppe i planen. En redigering mellem forhåndsvisning og klargøring kræver en ny plan. Den færdige mappe publiceres samlet i `/var/lib/bbhyper/update-transactions/<planId>` med adgang begrænset til brugeren, der kører kommandoen. Vælg om nødvendigt en anden privat placering med `--transaction-dir`. Klargøring ændrer hverken nodens version, konfiguration eller kørende services.

### Installér en godkendt opdatering på en nedlukket node

Luk noden ned, og montér dens systemrod med skriveadgang i et separat Linux-vedligeholdelsesmiljø. Kør forhåndsvisning og klargøring mod den monterede systemrod som root. Brug et vedvarende, privat område til transaktionen, så backup og pakkedata er tilgængelige efter et strømsvigt.

```bash
sudo /usr/lib/bbhyper/bbhyper-release install-node \
  --system-root /mnt/bbhyper --transaction-dir /mnt/maintenance/bbhyper-transactions \
  --public-key /etc/bbhyper/trust/release.pem --expect-plan "$PLAN_ID"
```

Brug samme kanal og transaktionsmappe som ved klargøring. Hvis planen viser `review-config`, sammenlign den eksisterende konfiguration med den signerede kandidat. Tilføj `--replace-config`, når du har godkendt udskiftning af de markerede filer i denne plan. Installation afviser eksisterende filer med hardlinks eller udvidede attributter, når de skal overskrives og backupformatet ikke kan genskabe deres metadata.

Installationen låser systemroden, verificerer den signerede pakke og de lokale filer igen og udskifter filerne atomisk på deres destination. Versionsfilen er den sidste fil fra pakken, der skrives. Når filerne er verificeret, gemmes en privat kvittering på systemdisken, før opstartsspærringen ophæves. Spærringen beskytter management samt den lokale og den SSH-tilsluttede værtsagent, så længe en uafsluttet opdatering er markeret. [Systemd-enheders startbetingelser](https://www.freedesktop.org/software/systemd/man/latest/systemd.unit.html#AssertArchitecture=)

Ved en afbrydelse kan det samme `install-node`-kald fortsætte installationen. Brug `recover-node` med de samme argumenter uden `--replace-config` for at gendanne de berørte filer før den nye versionsfil er skrevet. Gendannelse fjerner filer, der er tilføjet af planen. Behold transaktionsmappen til alle kontroller er gennemført. [Bekræft den installerede version](INSTALLATION.md#bekræft-den-installerede-version)

Når den nye versionsfil er skrevet, færdiggør et genforsøg en uafsluttet installation efter verifikation af de installerede filer. Rollback af en startet node med databasemigreringer kræver separat kompatibilitetskontrol og er endnu under udvikling.

### Installér under værtens opstart

Brug den godkendte `planId` fra en klargjort transaktion på værten i `/var/lib/bbhyper/update-transactions`. Læg de betroede offentlige Ed25519-nøgler i `/etc/bbhyper/update-keys` som root-ejede `.pem`-filer, som kun root kan ændre. Følgende eksempel vælger udviklingskanalen.

```bash
sudo /usr/lib/bbhyper/bbhyper-release schedule-node --channel development --expect-plan "$PLAN_ID"
sudo /usr/lib/bbhyper/bbhyper-release scheduled-node
```

Tilføj `--replace-config` efter gennemgang og godkendelse af en plan, der vil udskifte lokal konfiguration. Mens reservationen er aktiv, kan du annullere den med `sudo /usr/lib/bbhyper/bbhyper-release cancel-scheduled-node --expect-plan "$PLAN_ID"`.

Stop eller evakuér kørende gæster, og genstart værten i vedligeholdelsesvinduet. Systemd starter BBHypers opdateringsenhed før normal opstart. Enheden genverificerer den lokale pakke, signaturen og de godkendte filer. Efter opdateringen genstarter værten i normal tilstand. [Systemds opdateringstilstand](https://www.freedesktop.org/software/systemd/man/latest/systemd.offline-updates.html)

Brug `scheduled-node` efter opstart for at se resultatet. Ved `failed` viser feltet `error` årsagen. Ved `recovery_required` beskytter opstartsspærringen management og agenten, indtil den samme transaktion er genoptaget eller de berørte filer er gendannet. [Installér eller gendan fra en monteret systemdisk](#installér-en-godkendt-opdatering-på-en-nedlukket-node)

### Find og hent en udgivelse på GitHub

`bbhyper-release check` finder den højeste signerede SemVer-udgivelse, der er nyere end den installerede version og passer til den valgte kanal. Svaret indeholder manifest, release notes og et manifest-id. Svaret er `null`, når der ikke findes en passende udgivelse. `fetch` henter og verificerer opdateringspakken og bruger samme lokale cache som `stage`.

```bash
sudo /usr/lib/bbhyper/bbhyper-release check \
  --public-key /etc/bbhyper/trust/release.pem \
  --token-file /etc/bbhyper/credentials/github-update-token
sudo -u bbhyper /usr/lib/bbhyper/bbhyper-release fetch \
  --public-key /etc/bbhyper/trust/release.pem \
  --token-file /etc/bbhyper/credentials/github-update-token \
  --expect "$MANIFEST_ID"
```

Sæt `MANIFEST_ID` til feltet `id` fra svaret på `check` for at godkende den konkrete udgivelse. Begge kommandoer bruger `stable` som standard og `skovhuus1/BBhyper` som kilde. Med `--channel` vælger administratoren kanal, og med `--repository` vælges et andet GitHub-repository.

For private repositories skal tokenfilen have afgrænset læseadgang til det valgte repository med *Contents: Read*. Gem den i en mappe med begrænset adgang og f.eks. filrettighed `0600` på Debian. Offentlige repositories kan læses uden tokenfil. Hvis GitHub midlertidigt begrænser de anonyme API-kald, bruger BBHyper det offentlige releasefeed og de direkte releasefiler. BBHyper verificerer stadig manifestets signatur samt pakkens størrelse og SHA-256. [GitHubs adgangskrav for releasefiler](https://docs.github.com/en/rest/releases/assets#get-a-release-asset)

GitHub-tagget skal svare til den signerede version med valgfrit `v`-præfiks. Udgivelsen skal indeholde `release-manifest.json`, `release-manifest.sig` og `bbhyper-update-amd64.tar.zst`. Beta- og udviklingsudgivelser markeres som prerelease på GitHub. Manifestet angiver kanalen.

## Kilder til OS-kataloget

Udgivelsesserier er versionsstyret i `backend/catalog/sources.json`. Signaturverifikatoren bruger de offentlige nøgler i `backend/catalog/trust`. Ubuntu bruger nøgle `843938DF228D22F7B3742BC0D94AA3F0EFE21092`, og Debian bruger `DF9B9C49EAA9298432589D76DA87E80D6294BE9B`. Ved nøglerotation skal kildens dokumenterede fingeraftryk kontrolleres sammen med aktuelle signerede checksums. [Canonical](https://documentation.ubuntu.com/security/software-integrity/image-verification/) [Debian](https://www.debian.org/CD/verify)
