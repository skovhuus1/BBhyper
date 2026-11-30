# Bidrag

Arbejd på en branch med en entydig GitHub-sag som reference. Genbrug de eksisterende labels og forklar ændring, verifikation og relevante begrænsninger i pull request. Produktbranch `main` er mål for gennemgåede ændringer, og `development` samler integration.

```bash
python3 scripts/sync-feature-registry.py --check
go test ./...
cd frontend
npm ci
npm run build
```

Versionsnumre følger SemVer. Release workflows skal reproducere det versionsbundne installationsimage, opdateringspakke og manifest, og produktionsudgivelse skal have godkendelse i GitHub.
