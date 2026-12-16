# OpenID Connect

Brug en fortrolig klient med HTTPS, authorization code, client_secret_basic og S256. Registrér præcis `/api/v1/oidc/callback` på BBHypers offentlige HTTPS-adresse. Konfigurér to separate politikker hos identitetsudbyderen. Den første skal kræve adgangskode og TOTP, den anden WebAuthn med brugerverifikation. Politikkernes entydige værdier skal fremgå af `acr` i det signerede ID-token. Brug en enkelt audience og RS256 eller ES256. Udbyderen håndterer registrering og genoprettelse af faktorer.

Gem `/etc/bbhyper/oidc.json` som root med rettigheder 0600. Erstat alle eksempelværdier med udbyderens værdier.

```json
{
 "Issuer":"https://id.example.test",
 "ClientID":"bbhyper",
 "ClientSecret":"<klienthemmelighed>",
 "Authorization":"https://id.example.test/authorize",
 "Token":"https://id.example.test/token",
 "JWKS":"https://id.example.test/keys",
 "TOTP":"urn:example:password-totp",
 "WebAuthn":"urn:example:webauthn-uv"
}
```

Angiv følgende med `systemctl edit bbh-manager.service` og genstart tjenesten.

```ini
[Service]
LoadCredential=oidc:/etc/bbhyper/oidc.json
Environment=BBHYPER_OIDC_FILE=%d/oidc
```

Behold en separat lokal superadministrator. Opret først en konto med den ønskede rolle. Tilknyt i PostgreSQL med kontoens UUID og udbyderens verificerede `sub` for denne klient. Kontrollér at præcis én konto returneres. Dette erstatter adgangskoden permanent og tilbagekalder kontoens sessioner og API-tokens.

```sql
UPDATE users SET oidc_issuer='https://id.example.test',
 oidc_subject='<sub>',password_hash='!oidc'
WHERE id='<uuid>' AND directory_id IS NULL AND oidc_issuer IS NULL
 AND NOT EXISTS (SELECT FROM role_assignments WHERE user_id=users.id AND role_id='super-admin')
RETURNING id;
```

Ved tab af faktor skal administratoren deaktivere kontoen i BBHyper, verificere identiteten og nulstille faktoren hos udbyderen før genaktivering. Kodeord virker ikke for en tilknyttet konto. Login kræver en frisk bekræftelse af faktoren. Loginforsøget udløber efter fem minutter. Sessionen udløber senest samtidig med ID-tokenet og højst efter 12 timer. En spærring alene hos udbyderen lukker ikke en igangværende BBHyper-session før udløb.
