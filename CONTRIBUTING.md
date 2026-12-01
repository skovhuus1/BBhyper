# Bidrag

Arbejd på en branch med en entydig GitHub-sag som reference. Genbrug de eksisterende labels og forklar ændring, verifikation og relevante begrænsninger i pull request. Produktbranch `main` er mål for gennemgåede ændringer, og `development` samler integration.

Serverhåndhævet branchbeskyttelse af `main` afventer understøttelse på repositoryets GitHub-plan. GitHub afviste opsætningen med HTTP 403 for det private repository.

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

### Importér en signeret opdateringspakke offline

Læg `bbhyper-update-amd64.tar.zst`, `release-manifest.json` og `release-manifest.sig` i en mappe på managementserveren. Hent den betroede offentlige nøgle gennem en separat kanal.

```bash
sudo -u bbhyper /usr/lib/bbhyper/bbhyper-release stage \
  --directory /mnt/release --public-key /etc/bbhyper/trust/release.pem
```

Kommandoen bruger `/etc/bbhyper/version` og kan også få en bestemt målversion med `--installed-version`. Kanalen er som standard `stable`. Vælg `--channel beta` eller `--channel development` for en testinstallation. Under nøglerotation kan administratoren angive flere betroede nøgler ved at gentage `--public-key`.

Kommandoen tjekker versionsrækkefølgen, signaturen og pakkens SHA-256, før den publicerer pakken og det signerede manifest samlet i `/var/lib/bbhyper/update-cache`. En ny import af samme manifest genbruger den verificerede kopi. Kommandoen forbereder pakken til senere distribution og installation.

Brug managementservicens bruger `bbhyper` til `stage` og `fetch`, når de deler standardcachen med webpanelet. Giv brugeren læseadgang til de nødvendige pakke- og nøglefiler. Brug `--cache` for en selvstændig cache i et andet miljø.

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

For private repositories skal tokenfilen have afgrænset læseadgang til det valgte repository med *Contents: Read*. Gem den i en mappe med begrænset adgang og f.eks. filrettighed `0600` på Debian. Offentlige repositories kan læses uden tokenfil. [GitHubs adgangskrav for releasefiler](https://docs.github.com/en/rest/releases/assets#get-a-release-asset)

GitHub-tagget skal svare til den signerede version med valgfrit `v`-præfiks. Udgivelsen skal indeholde `release-manifest.json`, `release-manifest.sig` og `bbhyper-update-amd64.tar.zst`. Beta- og udviklingsudgivelser markeres som prerelease på GitHub. Manifestet angiver kanalen.

## Kilder til OS-kataloget

Udgivelsesserier er versionsstyret i `backend/catalog/sources.json`. Signaturverifikatoren bruger de offentlige nøgler i `backend/catalog/trust`. Ubuntu bruger nøgle `843938DF228D22F7B3742BC0D94AA3F0EFE21092`, og Debian bruger `DF9B9C49EAA9298432589D76DA87E80D6294BE9B`. Ved nøglerotation skal kildens dokumenterede fingeraftryk kontrolleres sammen med aktuelle signerede checksums. [Canonical](https://documentation.ubuntu.com/security/software-integrity/image-verification/) [Debian](https://www.debian.org/CD/verify)
