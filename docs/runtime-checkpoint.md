# Kontrolpunkter for aktive klyngegæster

Brug på testværter med én selvstændig QCOW2-systemdisk, fælles lager med OFD-låse og trusted-xattr samt samme CPU-profil og QEMU-version. Kontrollér plads til to kopier af RAM og ændrede diskblokke. VM'en holder kort pause ved hvert kontrolpunkt. Et kontrolpunkt indeholder gæstens hukommelse og skal beskyttes som diskdata.

På den aktive ejer kan root køre følgende med et nyt, fast UUID for serien.

```sh
bbhyper-compute runtime-checkpoint watch "$vm" "$serie" 60s
```

Processen gemmer straks og venter derefter 60 sekunder efter hver gennemført skrivning. Den stopper ved fejl. Brug `rotate` uden interval til et enkelt skift. Den senest bekræftede plads bevares, mens næste plads skrives. Brug et separat UUID til et manuelt punkt med `save`.

## Fast plan på værten

Med gæsten kørende kan root aktivere den medfølgende systemd-timer. Den bruger VM-id som serie-id. Vælg enten denne timer eller `watch` til samme serie. Kontroller altid, at der er taget et punkt, før du bruger serien til gendannelse.

```sh
serie="$vm"
systemctl start "bbhyper-checkpoint@$vm.service"
systemctl enable --now "bbhyper-checkpoint@$vm.timer"
systemctl list-timers "bbhyper-checkpoint@$vm.timer"
journalctl -u "bbhyper-checkpoint@$vm.service" -n 20
```

Timeren forsøger første gang efter 15 sekunder og derefter ét minut efter hvert afsluttet job. Ved stop eller værtsopdatering springes optagelsen over. Ved fejl bevares sidste publicerede kontrolpunkt. Stop med `systemctl disable --now "bbhyper-checkpoint@$vm.timer"`, og afvent et eventuelt igangværende job. Planen er lokal og skal aktiveres på den nye ejer efter flytning.

## Gendannelse

Efter et nedbrud skal den tidligere skriver isoleres, ejerskabet bekræftes i kvorummet, og den korrekte disk og VM-definition være på plads hos den nye ejer. Hold almindelig autostart slået fra. Med tjenesten stoppet køres følgende på den autoriserede ejer.

```sh
bbhyper-compute runtime-checkpoint takeover "$vm" "$serie"
bbhyper-compute status "$vm"
```

Overtagelsen starter tjenesten med standsede CPU'er, kontrollerer skrivelåsen, indlæser det seneste publicerede punkt og kontrollerer ejerskab igen. Efter kontrol af netværk og gæstens eksterne afhængigheder kan administrator køre `bbhyper-compute resume "$vm"`. Ved afbrudt overtagelse stoppes tjenesten og samme kommando gentages. `cancel` med samme id og stoppet tjeneste frigiver startspærren uden at gendanne tidligere diskindhold. `restore` kræver allerede pauseret gæst. `forget` fjerner seriens kontrolpunkter.

Skrivninger efter sidste kontrolpunkt kan gå tabt. Eksterne tjenester og netværksforbindelser rulles ikke tilbage. Der er ingen garanti for ubrudte TCP-sessioner eller automatisk overtagelse.

## Overdragelse til en anden node

Ved en stoppet kilde med fungerende kontrolplan kan `rollout-move` bruges til `prepare` på målet og `release` på kilden. Brug samme manuelle, ikke-live overdragelse som i [tilbageflytning](replica-release.md). Er disken fælles, bruges `rollout-move` i stedet for `replica-release` på kilden. Giv overdragelsen med `phase` sat til `activate` som standardinput til `bbhyper-compute checkpoint-activate "$serie"` på målet. Det kontrollerer kvorummets godkendelse, opretter startspærren og indlæser kontrolpunktet på den nye ejer. Kontrollér status og genoptag eksplicit. Ved et forkert eller manglende punkt forbliver gæsten standset. Brug kun kontrolpunkter med kendt datatab og efter kontrol af den gamle skriver.
