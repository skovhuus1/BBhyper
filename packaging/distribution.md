# Drift af update.boltbytes.com

Den isolerede del af Management API giver anonym læseadgang til signerede BBHyper-opdateringer for stable, beta og development. Alle med URL’en kan hente den aktive opdateringspakke og læse udgivelsesnoterne. Skriv kun offentlig tekst i noterne. Ingen kildekodearkiver, ISO’er, GitHub-legitimationsoplysninger eller administrative API’er distribueres. Manifestet indeholder buildets commit-id. Serveren genbruger den verificerede udgivelsesoversigt i op til ét minut pr. kanal.

## Installation på Linux med systemd

1. Byg i en betroet arbejdskopi med `CGO_ENABLED=0 go build -trimpath -o bbhyper-distribution ./backend/cmd/bbhyper-distribution`. Installér binærfilen i `/usr/local/bin` og `packaging/bbhyper-distribution.service` i `/etc/systemd/system`.
2. Opret `/etc/bbhyper-distribution/update-keys` med søge- og læseadgang for tjenesten. Kopiér kun de godkendte offentlige PEM-nøgler fra installationens tillidsmappe. Opret `/etc/bbhyper-distribution/github-token` med ejer root og tilstand 0600 via serverens sikre secret-håndtering. Brug et separat token begrænset til læsning af det ene kilderepos indhold. [GitHubs adgangskrav](https://docs.github.com/en/rest/releases/releases#list-releases)
3. Kør `systemctl daemon-reload` og `systemctl enable --now bbhyper-distribution.service`. Ved tokenrotation skal tjenesten genstartes.
4. Tilføj blokken til den eksisterende HTTPS-server for update.boltbytes.com. Begræns trafik ved proxyen efter kapacitet. Kontrollér med `nginx -t` inden genindlæsning. Tjenesten lytter kun på loopback.

```nginx
location ^~ /api/v1/distribution/ {
    proxy_pass http://127.0.0.1:9462;
    proxy_set_header Authorization "";
    proxy_set_header Cookie "";
    proxy_buffering off;
    proxy_read_timeout 65m;
}
```

## Overgang før kildekoden gøres privat

1. Kontrollér `curl -fsS https://update.boltbytes.com/api/v1/distribution/development/latest` uden cookies, adgangsnøgle eller deaktivering af TLS. Forvent JSON med manifest og signatur ved en aktiv udgivelse. HTTP 204 betyder, at kanalen er tom. HTTP 502 kræver kontrol af token, GitHub-adgang og tillidsnøgler.
2. Test fra en isoleret ældre version med den nye klient. Blokér direkte GitHub-adgang på kunden. Søg, hent, verificér og kontrollér pakken i panelet. Signaturfejl eller ændret pakke skal stoppe installationen.
3. Udgiv overgangsversionen mens kildekoden er offentlig. Opdatér hvert eksisterende panel, også installationer som har været offline. Ældre versioner uden den nye klient skal efter et privat skift opgraderes via et godkendt offline-medie eller en midlertidigt autoriseret managementserver.
4. Afprøv en efterfølgende version via den centrale tjeneste, før ejeren skifter synlighed. Gentag efter skiftet. Kontrollér også udløb af token og HTTPS-certifikat. Ved udfald på tjenesten bevares den installerede version og kunden kan prøve igen.
