# Drift af update.boltbytes.com

Den isolerede del af Management API giver anonym læseadgang til signerede BBHyper-opdateringer for stable, beta og development. Alle med URL’en kan hente den aktive opdateringspakke og læse udgivelsesnoterne. Skriv kun offentlig tekst i noterne. Ingen kildekodearkiver, ISO’er, GitHub-legitimationsoplysninger eller administrative API’er distribueres. Manifestet indeholder buildets commit-id. Serveren har ingen GitHub-adgang. Efter signering og publicering sender Actions pakken med en særskilt signatur over kanal, manifest-id og offentlige noter. Kun en gyldig udgivelse nyere end den aktuelle kan overtage kanalen. Genforsøg med samme manifest er tilladt. Bevar ledig plads til nye pakker og overvåg plads i /var/lib/bbhyper-distribution. Tidligere versioner bevares lokalt.

## Installation på Linux med systemd

1. Byg i en betroet arbejdskopi med `CGO_ENABLED=0 go build -trimpath -o bbhyper-distribution ./backend/cmd/bbhyper-distribution`. Installér binærfilen i `/usr/local/bin` og `packaging/bbhyper-distribution.service` i `/etc/systemd/system`.
2. Opret `/etc/bbhyper-distribution/update-keys` med søge- og læseadgang for tjenesten. Kopiér kun de godkendte offentlige PEM-nøgler fra installationens tillidsmappe.
3. Kør `systemctl daemon-reload` og `systemctl enable --now bbhyper-distribution.service`. Til førstegangsindlæsning af en allerede signeret udgivelse kan administratoren midlertidigt angive `BBHYPER_SEED_MANIFEST` med det kontrollerede manifests SHA-256 og bruge en tom autorisationsfil. Fjern indstillingen efter indlæsning. Den almindelige signatur og pakkens kontrolsum kræves altid.
4. Tilføj `packaging/bbhyper-distribution.conf` til HTTPS-serveren for update.boltbytes.com. Begræns trafik ved proxyen efter kapacitet. Kontrollér med `nginx -t` inden genindlæsning. Tjenesten lytter kun på loopback.
5. Hvis upload fejler efter GitHub-udgivelsen, skal du genkøre det samme udgivelsesjob på samme tag. Kontrollér den offentlige kanal før fejlen kvitteres.

## Overgang før kildekoden gøres privat

1. Kontrollér `curl -fsS https://update.boltbytes.com/api/v1/distribution/development/latest` uden cookies, adgangsnøgle eller deaktivering af TLS. Forvent JSON med manifest og signatur ved en aktiv udgivelse. HTTP 204 betyder, at kanalen er tom. HTTP 502 kræver kontrol af proxy og tjeneste.
2. Test fra en isoleret ældre version med den nye klient. Blokér direkte GitHub-adgang på kunden. Søg, hent, verificér og kontrollér pakken i panelet. Signaturfejl eller ændret pakke skal stoppe installationen.
3. Udgiv overgangsversionen mens kildekoden er offentlig. Opdatér hvert eksisterende panel, også installationer som har været offline. Ældre versioner uden den nye klient skal efter et privat skift opgraderes via et godkendt offline-medie eller en midlertidigt autoriseret managementserver.
4. Afprøv en efterfølgende version via den centrale tjeneste, før ejeren skifter synlighed. Gentag efter skiftet. Kontrollér også tillidsnøgler og udløb af HTTPS-certifikat. Ved udfald på tjenesten bevares den installerede version og kunden kan prøve igen.
