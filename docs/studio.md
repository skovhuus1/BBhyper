# BBHyper Studio

Studio bruger samme adgangsrettigheder og opgavekø som de eksisterende formularer. Det valgte lyse eller mørke tema bevares.

## Find en indstilling

Åbn **Find på siden** ved siden af hjælpen eller i VM-vinduet. Søg efter en synlig overskrift, et afsnit eller første kolonne i en tabel. Enter flytter fokus til det første resultat. Åbn først den relevante fane og eventuelle lukkede sektioner.

## Følg en forbindelse

Vælg en vært under **Gæstenetværk** og klik på et netkort, en portgruppe, Open vSwitch eller en fysisk port. Markeringen viser den konfigurerede vej. En slukket VM kan stadig have en konfigureret vej. En portgruppe uden tilknyttet uplink kan være et internt net.

Med målerettigheder viser grafen historiske målinger for hele værten. Træk i tidslinjen for at aflæse en måling. Vælg **Følg seneste** for at vende tilbage. Manglende målinger vises som mellemrum. Tal ved den enkelte fysiske port beregnes separat fra portens tællere.

Træk et primært VM-netkort til en anden portgruppe, eller brug listen i detaljepanelet. Kontrollér forslaget. Stop VM’en hvis det kræves, og vælg derefter forbindelsen igen. **Gem netværk** sender ændringen. **Annullér** fjerner forslaget.

## Undersøg og flyt en disk

Åbn **Lagerkort** for at se kendte fysiske diske og tilknyttede VM-diske. Vælg lagerdetaljer og åbn en VM-disk. Vælg den tilgængelige flyttehandling og træk disken til et mål, eller vælg målet med knap eller liste. Pladsestimatet forudsætter fuld allokering og udelader snapshots og metadata. Bekræft først efter kontrol af kilden, destinationen og diskstørrelsen.

## Kort og tidslinjer

Ressourcekort, Docker-kort og de øvrige kort følger sidens aktive filtre. Brug kortets søgefelt og vælg et element for at se dets sammenhæng. I Docker kan du åbne den valgte containers log.

Tidslinjerne for backup, opgaver, alarmer og auditlog viser de indlæste poster på den aktuelle side. Brug sidens knapper til at hente ældre eller nyere poster. Valg af et gendannelsespunkt starter ingen gendannelse.

## Adgang og gendannelse

Adgangskortet viser brugere og roller fra den aktuelle side. På tokensiden følger tidslinjen udløbsdatoerne og viser navn og status. Selve tokenværdien indgår ikke i tidslinjen. På mediekortet kan du gennemgå mapper og ISO-filer. Gendannelseskortet viser ejerskab og kontrolstatus for den viste side af rapporten.

## Træk og slip

Brug pileknapperne eller træk rækkerne i VM’ens opstartsorden og i gendannelsesplaner. Afhængigheder kan blokere en flytning. På et kort kan du fastholde et element til sammenligning ved at trække det til sammenligningsfeltet eller bruge knappen.

Ved oprettelse af en VM med flere tilgængelige værter kan du placere udkastet på en vært. Værtsskift nulstiller værtsafhængige valg. I Docker kan du vælge image til en ny container, og i ZFS kan du samle de tilgængelige diske i en foreslået pulje.

På netværkskortet kan du også flytte ekstra netkort på stoppede VM’er. Under fysiske porte kan du placere portgrupper på et uplink og se forslaget, før du godkender det. Under **Tilslut eksisterende disk** kan du vælge en frakoblet datadisk fra en anden VM. Når du bruger touch eller tastatur, vælger du først kilden og derefter målet.
