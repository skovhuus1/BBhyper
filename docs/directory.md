# Katalogkonti

Opret først en lokal superadministrator og behold adgangen til denne konto under indkøring. Find organisationens UUID i PostgreSQL med `SELECT id,name FROM organizations`. Gem en JSON-fil i `/etc/bbhyper/directory.json` som root med rettigheder 0600. Brug en separat læsekonto. Erstat alle eksempelværdier.

```json
{
  "organization": "<uuid>",
  "mode": "ldap",
  "server": "ldaps://directory.example.test:636",
  "ca": "/etc/bbhyper/directory-ca.pem",
  "bindDN": "cn=reader,dc=example,dc=test",
  "password": "<læsekontoens adgangskode>",
  "groups": {"cn=operators,dc=example,dc=test": "read-only"}
}
```

Vælg `ad` for Active Directory. Udelad `ca` for systemets CA-lager. Ellers skal tjenestebrugeren bbhyper kunne læse CA-certifikatet. Tilføj følgende under `systemctl edit bbh-manager.service` og genstart tjenesten.

```ini
[Service]
LoadCredential=directory:/etc/bbhyper/directory.json
Environment=BBHYPER_DIRECTORY_FILE=%d/directory
```

Brug direkte medlemmer med entydig mailadresse. Læsekontoen skal kunne læse member samt mail og enten entryUUID eller objectGUID og userAccountControl. Brugerne skal selv kunne læse deres identifikator. Der understøttes ét katalog, 64 grupper og 5000 personer. Undgå indlejrede grupper og AD-grupper med intervalopdelt medlemsliste. Ufuldstændige opslag eller navnekollisioner afviser synkroniseringen. Superadministrator kan ikke tildeles via gruppen.

Kontrollér kontolisten efter et minut og log ind med mailadresse. Rolleændringer og fjernelse af medlemmer afbryder sessioner ved næste opdatering. En fejlet opdatering spærrer katalogsessioner. Ved tab af databaseforbindelse udløber adgangen senest to minutter efter sidste synkronisering. Kontrollér journalen for bbh-manager ved driftsfejl. Ændring af serveradresse, organisation eller tilstand opretter en ny identitet for kataloget og kræver afklaring af eksisterende konti før import.
