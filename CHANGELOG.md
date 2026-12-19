# Versionshistorik

## 1.0.0-beta.1

- Første offentlige testversion af BBHyper 1.0 til Debian 13 på amd64. Brug den på en isoleret testvært med separat backup.
- Opdateringscentret kan hente signerede pakker fra Beta via update.boltbytes.com. En ny betainstallation indeholder den aktuelle offentlige testnøgle. På dev.169 vælger du selv Beta under Opdateringer.
- VM-indstillinger viser den rapporterede PCI-, GPU- eller vGPU-reservation og IOMMU-gruppe. Flytteguiden advarer om reservationer på både kilde og mål, inden gæsterne berøres.
- Brugervejledningen forklarer, hvordan du kontrollerer reservationen og skifter fra udviklingskanalen til Beta.

Betaversion til afprøvning. Fysisk GPU, producenternes vGPU-profiler, HA ved fysisk værtsnedbrud og synkron Fault Tolerance er ikke produktionsvalideret. Brug ikke betaen til uerstattelige data. Tilbagevenden til en ældre version kræver en separat gendannelsesplan.

## 0.1.0-dev.169

- Når der er aktive VM’er, åbner opdateringscentret et vindue efter klargøring og ved **Genstart og installér**. Du kan vælge normal nedlukning eller en egnet destinationsnode for hver VM, inden du godkender genstarten.
- Vælg **Vent** eller tryk Escape for at lukke vinduet uden at sende opgaver. Når du åbner det igen, skal du vælge handlingerne på ny. En allerede planlagt installation bevares til næste genstart.
- Panelet ignorerer forsinkede statussvar fra før en handling. Ændres VM-listen, nulstilles tidligere valg, også hvis listen senere bliver den samme igen.
- Tidligere genstartsopgaver kræver ny godkendelse af den aktuelle plan. Panelet viser aktive LXC-containere og gæster med usikker status, og serveren afviser overlappende genstartsordrer på en enkelt vært.
- På små skærme deler knapperne til portgrupper og fysiske uplinks pladsen på samme række.
- Brugervejledningen forklarer, hvordan du fortsætter en planlagt opdatering uden at hente pakken igen.

Udviklingsversion. Det nye vindue vises først, når panelet er opdateret. På en enkelt vært er migrering ikke mulig. Flytning kræver en egnet vært i samme klynge, delt QCOW2-lager og en tilsvarende VM på målet. Kun VM’er med automatisk start starter selv efter nedlukning og genstart af værten.

## 0.1.0-dev.168

- Opdateringscentret henter fremover signerede pakker fra update.boltbytes.com. Opdatér alle paneler til denne overgangsversion, mens den tidligere udgivelseskilde stadig er tilgængelig.
- Under Værter → Værtens BBhyper-token kan en administrator vise og kopiere det lokale token. Panelet skjuler det igen efter et minut.
- Vælg Importér VM for at overføre en diskfil fra computeren eller hente den fra en offentlig HTTPS-adresse. Guiden kontrollerer disken og hjælper med valg af vært, lager, CPU, hukommelse og netværk.
- Brugervejledningen har fået 22 danske trin-for-trin-vejledninger med tjeklister og genveje til de relevante sider.
- Ved gendannelse følger panelet den konkrete opgave og holder kildernes historik adskilt. Gendannelse bevarer CPU-profilen og diskcontrolleren og afviser uforenelige disklayout.
- Opdateringsplanen kontrollerer flytninger, før den starter, og afslutter dem inden nedlukning. Panelet følger opdateringsopgaver efter id og viser også ældre opgaver, der kræver kontrol.

Udviklingsversion. Paneler med en manuelt valgt udgivelseskilde skal gennemgå deres indstillinger. Ældre paneler uden adgang til den tidligere kilde kan kræve en offlineopdatering. Signerede opdateringspakker og udgivelsesnoter er offentligt tilgængelige. Kontrollér ledig plads før diskimport, og ryd op i kildefilen, når den ikke længere skal bruges. Fysiske fejlprøver for strømsvigt og diskudfald udestår.

## 0.1.0-dev.167

- Guidet opdatering viser aktive VM’er og forklarer, hvad der forhindrer en genstart. Vælg normal nedlukning eller en egnet destinationsvært for hver VM, og godkend den samlede plan.
- Under Værter → Forbind værter kan to installerede BBHyper-servere kobles sammen med en tidsbegrænset registreringskode og lokal godkendelse. To fritstående værter i samme datacenter kan derefter samles i en klynge.
- Under Snapshots kan du gendanne en separat VM eller vælge Denne VM. Ved udskiftning kontrolleres en separat diskkopi før skiftet. VM-id, netkort og bevarede snapshotgenerationer følger med.
- Opgavetælleren medtager aktive gendannelser mellem værtens statusmeldinger. Se løbende varighed, aktuelt trin og målt fremdrift, når den findes. Find på siden viser opgavenavn og dato uden overlappende rækker.
- Brugervejledningen har fået 117 danske opslag, søgning i de tekniske vejledninger, en interaktiv CPU-beregner og direkte hjælp fra CPU-indstillinger og Snapshots.

Udviklingsversion. Gendannelse på samme VM overskriver nyere diskændringer og kræver en stoppet, ubeskyttet, fritstående VM med én lokal QCOW2-systemdisk, ledig plads og rettigheder til gendannelse og disksletning. Tag en separat backup først. Værtsparring kræver opdaterede paneler og opretter ikke automatisk delt lager, quorum eller HA. Flytning ved opdatering kræver en kompatibel målopsætning og delt QCOW2. Ved manglende livekompatibilitet kan der være nedetid. Fysiske fejlprøver for bl.a. strømsvigt og diskudfald udestår.

## 0.1.0-dev.166

- BBHyper Studio giver webpanelet et fælles lyst og mørkt design, søgning på den åbne side og en interaktiv vejledning på dansk og engelsk.
- Netværkskortet viser forbindelser gennem Open vSwitch og værtens trafikmålinger. Du kan flytte primære og ekstra netkort mellem portgrupper på stoppede VM’er og planlægge VLAN-tilknytning på fysiske porte.
- Træk og slip hjælper med VM-placering, opstartsorden, gendannelsesplaner, Docker-images, ZFS-puljer og flytning af diske. Du kan også bruge knapper eller lister. Ændringer kræver fortsat godkendelse i formularen.
- Nye kort og tidslinjer viser blandt andet lager, backup, alarmer, opgaver og adgang. Du kan fastholde et kort til sammenligning.
- Kvitterede opgavealarmer forsvinder fra Kræver kontrol. Opgavehistorik og muligheder for genoptagelse bevares.
- VM-vinduet følger ISO-frakobling, viser eventuelle fejl og venter på værtens bekræftelse af et tomt drev. Under Gæsteagent findes installationshjælp til Ubuntu og Debian.

Udviklingsversion. De animerede netværkslinjer viser konfigurationen. Trafikgrafen viser hele værtens trafik. Pladsestimatet ved diskflytning udelader metadata og snapshots. Låste DVD-drev skal frigives i gæsten. Fysiske fejlprøver for bl.a. strømsvigt og diskudfald udestår.

## 0.1.0-dev.165

- Internet til VM’en viser først utagget LAN med routerens DHCP. Guiden vælger det konfigurerede standard-LAN, også til nye Docker-VM’er. På en tom gæsteswitch klargøres portgruppen LAN med internt nummer 2. Tilslutning af en fysisk port kræver fortsat godkendelse.

- Opdateringspakken medbringer slirp4netns og libslirp0 til offline aktivering af gæste-NAT på eksisterende computeværter.
- Lokale diske kan oprettes med ext4 eller XFS. Omformatering af en frakoblet hel disk kræver bekræftelse med gammelt UUID, nyt navn og filsystem.

- Lokal lageroprettelse har sin egen tidsgrænse. Samme job kan kun starte formatering én gang. Ved genoptagelse kontrolleres filsystemet skrivebeskyttet. Eksisterende UUID-links til den valgte disk accepteres uden et ekstra udev-kald.

- Værtskonsollen kan fordele en krypteret backupstrøm over mærkede arkivmedier og begrænse samtidighed, overførsel og I/O på den lokale proxy.


- På værten opretter bbhyper-compute template create UUID /sti/til/klargjort.raw en skrivebeskyttet skabelon af en offline, generaliseret rå disk i hele GiB. Fjern maskin-id og nøgler i gæsten før klargøring. Brug template deploy UUID med et JSON-array på standardinput, fx [{"name":"web1","linked":true,"vcpus":2,"memoryMiB":1024,"vlan":1}]. Op til 128 VM’er, fire samtidige kopier, individuelle UUID’er og afledte MAC-adresser. template remove UUID afviser aktive afhængigheder.
- bbhyper-compute host-profile FIL sammenligner en versionsprofil som {"revision":1,"modules":{"kvm":"loaded"},"services":{"nginx.service":"active"}} med værten. Kontrollér changes, og tilføj værdien fra approval som sidste argument for at rette og genkontrollere. Uden argumenter kontrolleres seneste anvendte profil. Pakker kræver en tilgængelig præcis version. Kerneafvigelser kræver signeret opdatering.
- bbhyper-compute guest-health VM-UUID FIL overvåger en gæst med QEMU Guest Agent. Eksempel på FIL er {"interval":30,"failures":3,"check":{"timeoutSeconds":5,"application":"/usr/bin/true"},"onHeartbeat":"bbh-health-agent.service","onApplication":"bbh-health-app.service"}. Brug egen applikationskontrol og lokale reaktionsenheder. Udelad en enhed for kun at logge hændelsen. Kør overvågningen som en systemd-tjeneste.

- Klyngeadministratorer kan oprette en række i cluster_policy med cluster_id, actor_id og reserve_mib. Se decision før skift fra advisory til automatic. high og low er RAM-procenter med hysterese. cooldown_seconds adskiller flytninger. evacuate_hardware prioriterer kritiske hardwarealarmer. consolidate konsoliderer VM’er og kan sætte en tom compute-vært i standby via Redfish. Ny efterspørgsel vækker værten. Kun separat tilmeldte statsløse værter uden stemme i quorum er egnede. BBHYPER_STANDBY_DIR skal pege på en beskyttet mappe med en fil AGENT-UUID.json pr. vært i tilstand 0600. Se docs/standby.md.
- VM-værtsregler læses ved oprettelse, start, migrering og HA. Distribuer samme /etc/bbhyper/affinity.json på alle værter, fx [{"vm":"VM-UUID","require":["AGENT-UUID"],"exclude":["ANDEN-AGENT-UUID"]}]. Udelad require for kun at udelukke værter.

- BBHYPER_SERVICE_NETWORKS vælger den fysiske TCP-adresse pr. tjeneste uden at ændre TLS-navn eller tillid. Eksempel for management og agent er {"node.example:9443":{"management":"10.1.0.2:9443","storage":"10.2.0.2:9443","migration":"10.3.0.2:9443","backup":"10.4.0.2:9443"}}. Tilmeldte adresser uden gyldig rute afvises. Eksterne lagre og backupservere skal tilsvarende bruge deres tjenesteadresse.
- Kør bbhyper-compute fabric /etc/bbhyper/fabric.json som root i forgrunden. Brug kun ledige porte uden adresser. Se tests/native-fabric.sh for profiler med active-backup, LACP, fire separate VLAN og to WireGuard-forbindelser med eksplicitte BGP-præfikser. Vælg den relevante tjenestes IP-adresse på det tilsvarende VLAN ved opsætning af endepunkter. SIGTERM fjerner de oprettede forbindelser. Til routing kræves wireguard-tools og bird2 uden anden aktiv BGP-lytter på tunneladresserne. Brug en separat managementforbindelse ved opsætning.

- På en stoppet lokal VM læser bbhyper-compute reservation VM-UUID JSON fra standardinput, fx {"cpus":"2,3","nodes":"0","memoryMinMiB":512,"memoryLowMiB":768,"memoryMaxMiB":1536} ved 1024 MiB gæste-RAM. Brug {} til nulstilling. Vælg én CPU pr. vCPU. NUMA-noder deler CPU og RAM ligeligt. CPU-numre er unikke mellem reservationer, øvrige processer kan stadig bruge kernerne. RAM-minima må højst udgøre 90 procent af værts-RAM. CPU-vægt og loft vælges i VM-indstillingerne.
- På kompatible værter af samme processorfamilie kan administratoren vælge qemu64-v1 i /etc/bbhyper/migration-cpu. Begge ender skal have samme profil, accelerator og QEMU-binær. Uden fælles profil kræver liveflytning fortsat ens processorer.

- PostgreSQL samler ændringer af værtsstatus og jobhændelser i node_history med agent-id og UTC-tid. Sæt BBHYPER_SYSLOG_TCP til en betroet lokal relæadresse som 127.0.0.1:601 på managementtjenesten. TCP bruger RFC 5424 med længdepræfiks uden TLS. Køen genforsøges efter 30 sekunder. Modtageren kan fjerne dubletter på sequence. Historikken bevares også uden relæ.
- Administratorer kan i PostgreSQL bruge SELECT * FROM capacity_projection(organisations_uuid, klynge_uuid, 60, ARRAY[1024,2048]::bigint[], 1, 1) til en RAM-prognose en time frem med to ekstra VM’er, ét udfald og én yderligere reservevært. De største værter fratrækkes først. Mindst ti samtidige femminutters vinduer kræves. De seneste 20 procent bruges til at måle fejl før genberegning på hele serien. Intervallet viser største observerede testfejl, uden garanti for fremtidig belastning.

- Under planlagte backups viser Beskyttelse og tags pr. VM seneste job, lokale og eksterne replikaer, checksum og gendannelsestest på denne vært. Angiv RPO i minutter og kommaseparerede tags med små bogstaver. En plan med tag erstatter valget af én VM med alle aktuelle matches på samme vært. For aktive VM’er med understøttede QCOW2-diske og separat destinationsfilsystem bruger tagplaner QEMU-transaktioner uden at stoppe gæsten. Det er en diskbaseret kopi uden applikationsfrysning. Aktive VM’er på ældre værter springes over. UEFI, TPM og ZFS kræver en stoppet VM i denne arbejdsgang. Resultater pr. kørsel findes i backup_selections.

- Under Opdateringer kan administratorer flytte én VM eller tømme en vært og reservere den til vedligeholdelse uden at planlægge en værtsgenstart. Panelet oplyser om mulig nedetid ved forskellige profiler.

## 0.1.0-dev.164

- Diskoversigten bruger samme identitet, når serienummeret for en disk med kendt placering først bliver tilgængeligt via SMART. Temperaturfølernes separate grænsealarmer bevares hver for sig, så en normal maksimumværdi ikke lukker en kritisk alarm.

- Når StorCLI64 allerede er installeret på værten, kan panelet vise RAID-tilstand og kabinetpladser fra controlleren. En bekræftet degradering eller frakobling udløser en alarm. Ved manglende data bevares eksisterende alarmer.

- Klyngeopdatering kan efter særskilt valg flytte egnede VM’er live mellem kompatible værter via de krypterede agentforbindelser. Ved forskellige CPU- eller QEMU-profiler vælges en normal flytning med nedetid. En påbegyndt liveflytning fortsætter aldrig automatisk som en kold flytning. Begge værter skal have matchende definitioner, klyngeejerskab og samme delte QCOW2 med udvidede attributter og fillåse. Flytningen gemmes før nedlukning. Udrulningen afventer bekræftet opstart på målet og nye observationer fra begge værter.

- Strømforsyninger kan vise tilstedeværelse og fejl uafhængigt af netstrøm. En manglende måling lukker ikke en eksisterende alarm. Ved diskskift kontrolleres enhedens sekvens igen efter SMART-aflæsning. RAID-medlemmer med serienummer får en identitet, der skelner udskiftninger på samme controllerplads.

- Opdateringscentret kan gennemføre allerede planlagte opdateringer i rækkefølge. Det kontrollerer installationskvittering og aktiv version før næste vært. Aktive gæster sætter forløbet på pause, og operatøren kan stoppe eller genoptage det.

- Administratorer kan uddelegere VM-styring for et datacenter, en klynge, en vært eller en enkelt VM. Eksisterende læseadgang ændres ikke. Jobkøen kontrollerer rettigheden igen inden afsendelse.
- Installationsprøven rydder kontrolsumfilen efter genstart. En separat gendannelsesprøve kontrollerer arkivstrømme via kommandolinjen.

- Backup kan sende ét krypteret gendannelsespunkt til et eksternt båndprogram gennem et rør. Tilbagelæsning kan verificeres uden lokalt lager eller importeres med kontrol af ID og manifest.

- Hardwarevisningen adskiller temperaturkanaler for CPU, NVMe og drev, markerer følerfejl og udelader målinger fra deaktiverede kanaler. En direkte kabinetforbindelse kan rapportere slotfejl uden serienummer.

- Opdateringscentret viser klyngen og årsagen til en blokeret genstart. En almindelig genstart og en opdateringsgenstart kan ikke længere reservere forskellige værter i samme klynge samtidigt. Ved manuel genstart kontrolleres klyngen og jobbets lås igen lige før afsendelse.

- Ressourceoversigten skelner mellem direkte og arvet læseadgang på datacentre, klynger, værter, VM’er, containere, lager og backupværter. CLI viser den med `bbhyper-access --inventory`. Adgang til én gren giver ingen globale rettigheder. Administratoren kan tilbagekalde direkte læseadgang, mens en ressource er utilgængelig.

- Krypteret eksport til et særskilt monteret filsystem kontrollerer monterings-id og genlæser kopien før publicering.

- PXE-prøven bruger udviklingsnøglen fra dev.162 til nyere medier. Det virtuelle ISO-lager har nu plads til både testmediet og den krævede reserve på 256 MiB.

- Klienten bbhyper-access viser effektive rettigheder og kan søge i organisationens brugerkatalog via HTTPS.

- Diskkonvertering kan samle en udtrykkeligt valgt ekstern QCOW2-kæde to til 32 lag dyb i en uafhængig disk.

- En genstart reserverer klyngen, indtil værten har meldt resultatet for samme opgave, plan, opstart og version. En tom status eller en kvittering fra en anden genstart frigiver ikke reservationen.

- Klyngeværter kontrolleres før kø, genforsøg og udførelse af en opdateringsgenstart. Kørende gæster, en anden genstart, fejlet installation eller forældet værtsstatus blokerer næste trin.

- Firewall på aktive porte kan kontrolleres og anvendes i én nftables-transaktion med fælles klyngeregler, værtsregler og lokale regler for VM-, veth- og værtsporte.

- Kabinetpladser kan forbindes med SMART-inventaret via et entydigt SCSI-serienummer. Kabinetfejl vises særskilt fra SMART-status.

- Værtsoversigten viser effekt og individuelle alarmer fra hwmon samt model og serienummer fra Linux-strømforsyninger. Manglende målinger lukker ikke en igangværende alarm.

- Værtskonsollen kan klargøre separate IPv4-baserede EVPN-gateways og generere iBGP-konfiguration til FRRouting. Eksisterende porte flyttes ikke.

- Installationsprøven kontrollerer ISO-upload og efterfølgende VM-opstart fra separat ext4-lager efter værtsgenstart.

- OVF/OVA-guiden viser antal og kapacitet for ekstra VMDK-diske. Importen bevarer ledige pladser, giver diskene nye identiteter og publicerer først efter fuld konvertering.

- PostgreSQL afviser tildeling af en standardrolle i en anden organisation end brugerens. Testen af kombinerede roller bruger samme aktive session før og efter tilbagekaldelse.

- OVA-eksport medtager tilsluttede datadiske i deres egne slots, kontrollerer indholdet og gemmer SHA-256 for både OVF og alle diske. Frakoblede diske og vTPM blokerer eksporten.

- Gendannelsesprøven bruger nu platformens SQL-migrationer og sammenligner roller, IP-pulje, VM-reference og nøglemateriale med en separat gendannet instans.

- Oversigten skelner mellem Docker-VM’er og LXC. Tryk på Docker-VM’er for at åbne appoversigten.
- Docker viser også lokale images uden containere. Søg efter navn, tag eller ID, start direkte fra valgt ID eller bekræft fjernelse uden tvang.
- Docker-panelet kan begrænse CPU og RAM pr. app ved oprettelse. Tomme felter bevarer standardindstillingerne.
- Netværk viser IPv4-puljer og reservationer. VM-guiden kan hente IP, gateway og DNS til cloud-init og automatisk Ubuntu-installation. Adresser kontrolleres igen ved oprettelse af jobbet.

- Topologi sammenligner en VM’s netkort med målværtens VLAN, generation, tagging, NAT, uplinks og MTU før en planlagt flytning.

- Netværkskortet forbinder VM’er med portgrupper, VLAN og uplinks. Docker-panelet viser containere, TCP-porte, log og handlinger. LXC forbliver tilgængelig.

- Docker kan installeres i en særskilt Linux-VM med cloud-init og styres via gæsteagenten uden en åben Docker-API-port.

- Nodeaktivering kræver nu slirp4netns. Installationsprøven kontrollerer internetdeling på compute-noder.

- Værtsoversigten samler kapacitet, handlinger og opgaver. Grafen har valg af 1, 6 og 24 timer og kan aflæses med piletaster. Navigationspanelet kan skjules.
- VM-guiden får sin egen arbejdsflade og samler IP og DNS under Netværk. Nye brugere starter i lyst tema. Tidligere temavalg bevares.

- Import af et nyt QCOW2- eller RAW-cloud-image kan vedhæfte en skrivebeskyttet NoCloud-profil med SSH-nøgle og valgfri IPv4. Den samme VM bruger samme instance-id ved genstart.

- ISO-upload genoptages automatisk op til tre gange fra værtens bekræftede position ved midlertidigt forbindelsestab.
- Ved BMC-installation skelner alarmer mellem en mislykket start og en start, der kræver manuel kontrol.

- Ubuntu Autoinstall kan sætte statisk IPv4, gateway og DNS på det primære netkort. Første opstart kontrollerer netværk og SSH-nøgler.

- Alarmer omfatter også SMART, ECC, software-RAID, ZFS, blæsere, netstrøm, CPU-temperatur, quorum og agentens TLS-certifikat.
- Forsinkede replikeringsplaner opretter alarmer efter deres RPO. Opdateringskontrol viser nye signerede versioner pr. kanal.

- Virtuelle netkort kan vælge høj, normal eller lav prioritet for udgående trafik på værter med prioriterede udgangskøer.
- Ved virtualisering i en VM kontrollerer værten CPU-flag på alle synlige processorer.
- KVM- og QEMU-prøver dækker skift fra PXE til disk, seriel konsol uden netværk og optøning efter tidsudløb.

- Administration kan oprette og tilbagekalde tidsbegrænsede API-tokens med én læserettighed pr. token.

- Replikering skelner mellem et manglende replikapunkt og en utilgængelig mappe til koordinering af genstart og overførsel.
- GitHub Actions afprøver lokal og fjern replikering, tilladelser ved VM-overskrivning, gendannelsesplaner samt jobhistorik efter genstart.
- En ugyldig gemt tidsplan sætter den berørte backup- eller oprydningsplan på pause, så efterfølgende planer kan køre.
- Målinger med fremtidige tidsstempler kan ikke længere få gamle værts- og diskmålinger til at se aktuelle ud.
- Prometheus, OpenMetrics og Grafana viser målt I/O-ventetid fra værterne.
- Værtsoversigten viser blæserhastigheder, sensoralarm og netstrøm, når Linux rapporterer dem.
- Supportpakken bevarer kendte fejlkoder for lokalt lager og ZFS uden at medtage diskoplysninger fra jobanmodningen.
- Aktive jobalarmer viser årsagen til fejlen for brugere med adgang til opgaver. Ukendte koder vises i journalen.
- Ressourcevisningerne åbner containere i det valgte datacenter, den valgte klynge eller på den valgte vært.
- Opgaver viser målt ZFS-fremdrift, løbende varighed, bruger-id og tidspunkter. Ukendt fremdrift vises uden gættede procenter.
- Opgaver viser hele historikken i sider med 30 job. Statusfilteret gælder hele historikken, og tekstsøgning gælder den viste side.
- Jobkøen håndterer udløbne genforsøg og viser den konkrete fejl ved ugyldig VM-eksport, lagerflytning og ubekræftet ISO-sletning.
- Udgivelsen afventer kort bekræftelse af main, hvis GitHub stadig viser den forrige commit.

## 0.1.0-dev.163

- Agenten stopper genoptagelse af lokale lagerændringer og ZFS-oprettelser, hvis den gemte jobfil mangler oplysninger om den oprindelige anmodning.
- Notifikationscenteret og alarmlisten viser, når en opgave kræver kontrol. De viser også læsbare navne for lokale lagerændringer og oprettelse af ZFS-puljer.
- Lageroversigten tæller de viste rækker for den valgte vært eller alle værter, inklusive værtslager og ZFS-puljer.
- Prometheus-eksport og TPM-validering bruger de aktuelle Go-funktioner.

## 0.1.0-dev.162

- **Opret lokalt lager** frigiver agentens eksklusive adgang, før `mkfs.ext4` selv tager eksklusiv adgang til disken. Agenten fastholder den valgte enhed og kontrollerer fortsat signaturer, diskidentitet og filsystemets UUID.
- ISO'en installerer systemd-generatoren til lokale lagre med kørselsrettigheder. Ved opgradering reparerer BBHyper den kendte, uændrede fil fra tidligere ISO'er. Lokale tilpasninger bevares.
- Hvis formateringen fejler, skriver værtsagenten fejlbeskeden fra `mkfs.ext4` i journalen sammen med enhed og job-id.
- Gæstenetværk springer opslag af den valgfrie port `bbh-mgmt` over, når grænsefladen mangler. Det fjerner gentagne fejl i journalen på værter uden delt LAN.
- Byg og test bruger Go 1.27.5 og `golang.org/x/net` 0.64.0 med sikkerhedsrettelser.
- Udviklings-ISO'en indeholder både den hidtidige og den nye offentlige Ed25519-nøgle. På ældre installationer skal administratoren [tilføje den nye offentlige nøgle](INSTALLATION.md#ny-udviklingsnøgle-fra-dev162) før opdatering.

## 0.1.0-dev.161

- **VM-lager** viser system- og datadiskens lagerplacering, værtsenhed og snapshotafhængigheder. Vælg lager til nye diske og installationsmedier. Flyt kompatible diske under drift, og udvid, frakobl eller overdrag datadiske, hvor konfigurationen understøtter det.
- **Lager** viser, hvilke VM-diske der bruger hvert datastore, hvor meget plads de optager, og hvor meget der er tildelt. Se målinger for fysiske diske og OpenZFS, når værten rapporterer dem.
- **VM-netværk** viser MAC- og kendte IP-adresser. BBHyper bruger gæsteagenten, når den svarer, og viser også de oplysninger, værten kan fastslå uden agenten. Opgavekøen viser bekræftede trin ved gæstenedlukning.
- **Snapshots** kan oprettes fra VM-fanen, hvor lagerplaceringen også vises. Administratorer kan oprette brugerdefinerede roller og styre tilladelserne, som håndhæves af serveren.
- **Backup** kan spore ændrede blokke separat på understøttede QCOW2-diske, også efter kompatible diskflytninger. Nulstil sporingen for én disk ad gangen.
- **Replikering og gendannelsesplaner** understøtter planlagte lokale kopier og kopier mellem værter. Afprøv bekræftede QCOW2-replikaer i et isoleret netværk på en eller flere målværter med opstartsrækkefølge, helbredstjek og målt RPO og RTO.

## 0.1.0-dev.158

- **Fysiske uplinks** kan dele managementportens utaggede LAN med VM’er. Panelet viser port, IP-adresse, gateway og portgruppe før aktivering. Værten gendanner den tidligere profil, hvis ændringen udløber uden bekræftelse.
- Efter bekræftelse vælger VM-guiden den delte portgruppe til **LAN (routerens DHCP)** for nye VM’er.
- Test af et Rsync- eller SFTP-backupmål viser serverens SSH-fingeraftryk, før du godkender det og afprøver login og adgang til mappen.

## 0.1.0-dev.157

- VM-guiden vælger **LAN (routerens DHCP)**, når værten har en portgruppe markeret som LAN-standard. Gæsten kan få en IP-adresse fra LAN-routeren. NAT og frakobling kan stadig vælges i guiden.
- Under **Fysiske uplinks** kan en administrator forbinde en portgruppe til et utagget LAN og vælge den som standard for nye VM’er. Panelet viser, hvis uplinket mister link.
- En gennemført uplink-ændring opdaterer værtens netværksinventar med det samme, så VM-guiden kan bruge det nye LAN-valg.
- **Internetdeling (NAT)** har en genvej i oprettelsesguiden og under VM’ens netværk. Panelet viser, hvis værten mangler en nødvendig komponent til internetdeling.
- Under **Gæstenetværk → Portspegling** kan netværksadministratorer forhåndsvise og spejle trafikken fra et VM-netkort til et netkort på en anden VM på samme vært. Start og stop registreres i auditloggen.

## 0.1.0-dev.155

- Nye BBHyper-installationer medtager AppArmor, så LXC kan indlæse sine sikkerhedsprofiler ved opstart.
- BBHyper bevarer CPU-valget til nyere Windows i nye OVA-eksporter og foreslår det i VM-guiden ved genimport. Værtskonsollen kan vælge samme indstilling med `import-vm --modern-cpu`.

## 0.1.0-dev.154

- VM-guiden kan vælge en CPU med SSE4.2 og POPCNT ved import af en eksisterende Windows-disk på en kompatibel vært.

## 0.1.0-dev.153

- VM-guiden kan oprette en SATA-systemdisk og give nyere Windows-udgaver adgang til SSE4.2 og POPCNT. Guiden genkender blandt andet Microsofts originale Windows Server-evalueringsfiler og foreslår valgene på kompatible værter.
- VM-indstillinger viser den gemte systemdiskcontroller og CPU-model fra værten.

## 0.1.0-dev.152

- Overvågning kan afgrænse værter og VM’er efter datacenter og klynge. Den valgte måleperiode bevares, når du skifter placering.
- Venstremenuen har faste genveje til værter, VM’er, gæstenetværk, overvågning og opgaver. Øvrige arbejdsområder ligger i foldbare undermenuer til infrastruktur, drift og administration. Inventartræet starter sammenfoldet på mobil.
- VM’ens primære netkort viser det oversatte navn på Internetdeling (NAT) under Netværk.

## 0.1.0-dev.151

- GitHub Actions bygger ISO’et én gang og afprøver værtsinstallation, opstart og RAID parallelt på separate runnere. Alle prøver skal bestå før udgivelse.
- VM’er kan vælge **Internetdeling (NAT)** under **Netværk** og få IPv4, gateway og DNS via DHCP.
- **Fysiske uplinks** viser de tilsluttede porte og har en tydelig handling til at vælge endnu en ledig, dedikeret port.
- Alarmklokken viser antallet af ukvitterede alarmer. Notifikationscenteret åbner i topbjælken og lader brugere med alarmrettigheder kvittere direkte.
- SFTP- og Rsync-mål henter serverens SSH-fingeraftryk ved forbindelsestest og viser det til godkendelse, før loginoplysninger sendes. Eksisterende backupmål har én handling til tilknytning via id.
- Overvågning har særskilte CPU-, RAM-, disk- og netværksgrafer med akser, synkroniseret tidsmarkør, værts- og VM-filtre, periodevalg og CSV-eksport.
- Diskfilbrowseren og filgendannelse skifter til softwarevirtualisering, hvis hjælpe-VM’en hænger under opstart. Valget genbruges frem til næste værtsgenstart.

## 0.1.0-dev.150

- Forsiden og værtsoversigten samler værtsstatus, ressourceforbrug, VM’er og seneste opgaver. Inventartræet grupperer VM’er og containere pr. vært.
- VM-overblikket viser et centreret billede af gæstens skærm med detaljer og ressourceforbrug ved siden af. Klik på billedet for at åbne den interaktive konsol med tilpasning og zoom.
- Netværksadministrationen har særskilte faner til overblik, portgrupper, fysiske uplinks, VXLAN og topologi. Overblikket viser VLAN, VM-tilknytninger og de linkmålinger, værterne rapporterer. Topologien åbner den valgte værts uplinks, og en portgruppekladde bevares ved faneskift.
- Opdateringscenteret viser udgivelsen ved siden af dens kilde på brede skærme. Ved en signeret nodeopdatering bevarer værten TLS-certifikatet og nøglen. Efter bekræftet installation rydder værten brugte opdateringsfiler op, bevarer den seneste gendannelsestransaktion og viser den opdaterede version i bootmenuen.
- Under **Opgaver og hændelser** kan brugere med auditadgang søge i organisationens hændelser og se aktør, tidspunkt, mål og resultat. Auditloggen registrerer gennemførte, afviste og fejlede kontohandlinger.
- Med ændringerne fra dev.149 kan du montere et verificeret backupfilsystem skrivebeskyttet og vælge systemdisken eller en datadisk. En aktiv montering kan findes igen efter genindlæsning og udløber efter 15 minutter.
- Gendan system- og datadiske til administreret OpenZFS eller monteret lokalt lager, hvor gendannelsestypen understøtter det. Ved godkendt overskrivning af en stoppet VM klargør værten diskene før skiftet og kan genoptage et afbrudt skift.
- GitHub kører QEMU-prøven og offlineinstallationen parallelt med de samme verificerede binærfiler. Udgivelsen afventer begge prøver.
- ISO-byggeren sætter en lavere grænse for åbne filer i Docker, så APT kan afslutte oprydningen hurtigt, når `/proc` er afmonteret.
- GitHub Actions-cachen tømmes efter hver bekræftet udgivelse, både ved publicering fra GitHub og ved lokal publicering.

## 0.1.0-dev.149

- Montér og afmontér et skrivebeskyttet filsystem fra et gendannelsespunkt i webpanelet. En aktiv montering kan findes igen efter genindlæsning og udløber efter 15 minutter.

- Montér et filsystem fra en verificeret VM-backup skrivebeskyttet på værten med `backup mount-read-only`. Du kan vælge systemdisken eller en bestemt datadisk.

- Ved godkendt overskrivning af en stoppet VM bevarer gendannelsen lageret for de tilsvarende datadiske. Værten klargør diskene, før den skifter konfigurationen, og kan genoptage et afbrudt skift efter genmontering.

- Vælg et monteret lager til datadiskene, når du gendanner som ny VM i webpanelet eller fra værtskonsollen. BBHyper genkender lageret, når du monterer det igen. Lokal backup kan læse den private QCOW2-systemdisk efter en VM-opstart.

- Blokbaserede backups skriver systemdisken direkte til den valgte OpenZFS-pulje, når du gendanner som ny VM. Det sparer plads på værtens lokale lager.
- Vælg en OpenZFS-pulje til systemdisken, når en lokal eller krypteret ekstern backup gendannes som en ny VM.
- Overskriv en stoppet VM med lokale QCOW2-diske eller en OpenZFS-systemdisk fra gendannelsesguiden eller værtskonsollen. OpenZFS klargør et nyt volumen på samme pulje. En afbrudt udskiftning kan genoptages fra opgaven.

## 0.1.0-dev.148

- Ved gendannelse til en anden vært kan du registrere det eksisterende krypterede backupmål direkte i gendannelsesdialogen. Panelet bevarer det valgte gendannelsespunkt og bruger automatisk backupmålets oprindelige id.
- Under **Backup og gendannelse** kan en administrator se backupmålets id og bruge det til at registrere samme eksterne mål på en anden vært. Angiv backupplacering og gendannelsesnøgle på destinationsværten.

## 0.1.0-dev.147

- Opdateringscenteret bruger GitHubs offentlige releasefiler, når det anonyme API rammer forespørgselsgrænsen. Signatur og pakkens kontrolsum verificeres stadig.
- Panelet får fælles navigation, datacenter- og værtsoversigter og et filtreret VM-inventar. Lager, backup, netværk, overvågning, opdateringer og de øvrige administrationssider bruger samme layout på desktop og mobil.
- VM-guiden viser valg og ressourcebehov under oprettelsen. VM-vinduet samler indstillinger, netværk, lager, statistik, konsol og snapshots.
- Åbn **Snapshots** i VM-vinduet for at se bevarede generationer og gendanne en valgt generation som en ny VM.
- Vælg et gendannelsespunkt i en krypteret ekstern backup for at hente en enkelt fil eller gendanne en hel VM. Ved VM-gendannelse kan du vælge en anden vært med adgang til samme kopi og vælge dens portgrupper.
- Under **Brugere og rettigheder** kan en superadministrator oprette lokale konti, ændre deres organisationsrolle og deaktivere konti. Deaktivering afslutter kontoens aktive websessioner.
- Opgaver viser målt ISO-downloadfremdrift, varighed og løbende antal aktive jobs.

## 0.1.0-dev.146

- **Drift → Gendannelsescenter** samler de fundne VM-diske og status for klyngegendannelse. Vælg en systemdisk for at oprette en stoppet VM fra en verificeret kopi med frakoblet netværk. Følg opgaven i panelet.
- Planlæg daglig krypteret backup af platformens metadata til lokale og registrerede mål, herunder SFTP, NFS, SMB, S3 og en dedikeret BBHyper-backupnode. En vært med quorumadministration kan medtage et verificeret quorumsnapshot.
- Efter tab af en systemdisk kan værten genregistrere en VM fra bevaret OpenZFS eller lokal QCOW2 med det oprindelige VM-id. En ny Alt-i-én-installation kan genoprette managementdatabasen og agentidentiteten fra samme arkiv.
- Ved tab af quorum kan en erstatningsklynge indlæse ejerskabsdata under en spærring. Gendannelsescentret viser status pr. VM og kan sende en kontrol til den registrerede ejer. Frigivelsen kræver en frisk isoleringskvittering på quorumværten.

## 0.1.0-dev.145

- Reservér ekstra vCPU og RAM under **VM → Indstillinger**, mens VM’en er stoppet. Efter opstart kan du øge tildelingen på en kørende KVM-gæst inden for den gemte reservation.
- Tilføj en lokal datadisk under **VM → Lager → Datadiske**. Klargjorte VM’er kan få disken tilsluttet under drift. En gentaget opgave bruger samme disk, og diskene bevares ved genstart og indgår i lokal backup af en stoppet VM.
- Et afbrudt håndtryk med QEMU genopretter forbindelsen, før VM-kommandoen sendes.
- Planlæg daglig krypteret backup af platformens konfiguration til et registreret lokalt backupmål. Gendannelses-CLI’en kan verificere arkivet offline og pakke konfigurationen samt et eventuelt PostgreSQL-udtræk ud til gennemgang.

## 0.1.0-dev.144

- Under **VM → Netværk** kan du tilslutte det første eller et ekstra VirtIO-netkort til en kørende, klargjort VM. Vælg portgruppen, og følg tilslutningen fra samme fane.
- Klargør live-tilslutning én gang, mens VM’en er stoppet. Efter opstart bevarer værten netkortenes pladser ved genforsøg, genstart og isoleret gendannelse.

## 0.1.0-dev.143

- Den lokale værtskonsol kan prøve en ny statisk IPv4-gateway. Værten vender selv tilbage til den tidligere rute, hvis ændringen afbryder managementadgangen og aldrig bekræftes.
- Under **Gæstenetværk → Management-gateway** kan en administrator forhåndsvise, prøve og gemme gatewayen på en fjernvært. Panelet viser resultatet, når værten kan kontaktes igen.
- Isolerede gendannelsestests starter testkopier med én QEMU Guest Agent-kanal, også når gæsteagenten allerede er aktiveret i den gemte VM-konfiguration.

## 0.1.0-dev.142

- Under **VM → Netværk** åbner **Tilføj netkort** formularen over netkortlisten. Hvis en portgruppe er genskabt på samme VLAN, kan du vælge den aktuelle gruppe igen. Panelet beder om et nyt valg, hvis portgruppen ændrer sig, mens formularen er åben.
- **Gæstenetværk** viser fysiske Ethernet-porte, deres MAC-adresser og linkstatus. En netværksadministrator kan forhåndsvise og godkende de VLAN-portgrupper, der må bruge en dedikeret port. Værten aktiverer en godkendt port og gendanner linket ved agentens opstart, når porten stadig opfylder sikkerhedskontrollen.
- **Klargør netværk** fra en VM viser kun den relevante værts lokale portgrupper og vejen tilbage til VM’en. Fysiske porte og VXLAN ligger på den almindelige side for gæstenetværk.
- **Gæstenetværk → Fælles portgrupper** forhåndsviser og opretter samme portgruppe på flere værter i en klynge. Du kan se, hvilke værter der har bekræftet ændringen, og genoptage en delvist gennemført opgave.

## 0.1.0-dev.141

- Installationsmediet medtager OpenZFS-værktøjer og en driver til den leverede Linux-kernel. Offlineprøven opretter et spejl efter installation og kontrollerer automatisk import af samme pulje efter genstart.
- Nye værter får hver sit OpenZFS-værts-id. Ved opstart importeres puljerne i værtens lokale ZFS-cache.
- Den signerede Debian-standardprofil kan hente OpenZFS fra Debian og levere driver og værktøjer til eksisterende værter gennem den normale offlineinstallation.

## 0.1.0-dev.140

- **VM → Netværk** viser **Klargør netværk**, når værten mangler et netværk til VM’en. En netværksadministrator kan klargøre det, mens VM’en kører, og vende direkte tilbage til samme VM.
- Vælg et netværk og tilslut netkortet fra samme fane. Fanen forklarer, hvis VM’en først skal stoppes, og viser status, mens ændringen gemmes.
- Netkortoversigten viser netværk, MAC-adresse, IP-adresser og forbindelsesstatus. Hvis IP-adresserne mangler, viser fanen den kendte årsag. Avancerede indstillinger kan foldes ud efter behov.

## 0.1.0-dev.139

- **Opret VM** viser netværksvalget blandt de grundlæggende felter. Hvis værten mangler portgrupper, viser feltet, at VM’en oprettes uden netværk, og hvor du kan tilslutte det bagefter.
- En eksisterende VM uden netværk kan åbne den rigtige værts portgrupper og vende tilbage til samme VM. Netværksfanen viser, hvad der blokerer tilslutning, og lader dig følge ændringen på samme fane.
- Installationsprøven for tidslåst S3-backup opdaterer værtsstatus efter agentgenstart og viser fejltrin og API-fejlkode ved et afvist kald.

## 0.1.0-dev.138

- Hvis en VM mangler netværk og værten ingen portgrupper har, kan netværksadministratoren åbne den rigtige værts portgrupper direkte og vende tilbage til samme VM.
- Netværksfanen viser, hvad der blokerer tilslutning, og lader dig følge en ændring på samme fane. Efter en bekræftet ændring opdateres netkortoversigten. **Se opgave** åbner detaljerne ved behov.

## 0.1.0-dev.137

- Vælg og tilslut det første netværk direkte på VM’ens netværksfane. Vælgeren er synlig, så snart en stoppet VM kan tilsluttes.
- På desktop står vælgeren og tilslutningsknappen på samme række. På mobil vises de over hinanden, og tastaturbrugere vender tilbage til vælgeren, når de annullerer.

## 0.1.0-dev.136

- Tilføj, redigér, frakobl og fjern ekstra netkort under **VM → Netværk** på en stoppet VM. Hvert netkort viser sin portgruppe, MAC, IP og forbindelsesstatus.
- Vis og redigér hastighedsgrænse, tilladte kilde-IP’er og trafikregler pr. netkort under **Avancerede netværksindstillinger**.
- Vælg destinationsnetværk pr. ekstra netkort, når en VM gendannes fra backup. Frakoblede netkort bevarer deres model og placering. Ved gendannelse fra et lokalt snapshot starter de ekstra netkort frakoblet.
- OVA-eksport bevarer ekstra netkorts placering, model og kildenetværk. Ved import kan du vælge en portgruppe pr. netkort eller lade det være frakoblet.
- Denne prerelease samler også opstartsrækkefølge for afhængige VM’er, nested virtualisering, dynamisk RAM og diagnostikpakker fra værtens oversigt.
- ISO-prøven giver langsomme testgæster en særskilt opstartsfrist. Den kontrollerer billede, tastatur og mus og gemmer QEMU-status og gæstens skærmbillede ved fejl.

## 0.1.0-dev.135

- Vælg **Start efter** under VM’ens opstartsindstillinger for at starte afhængige VM’er i rækkefølge ved værtsopstart. Værten bruger omvendt rækkefølge til kontrolleret nedlukning.
- Aktivér **Virtualisering inde i VM’en** under oprettelse eller på en stoppet VM. Panelet viser, hvis værten mangler KVM, CPU-understøttelse eller en aktiv nested-indstilling.
- Angiv et minimum for dynamisk RAM, og justér RAM-målet for en kørende VM fra dens indstillinger. Panelet viser både det gemte mål og den bekræftede tildeling.
- Hent en diagnostikpakke fra værtens oversigt eller handlingsmenu. ZIP-filen samler værtens senest kendte status, VM-konfiguration og opgavehændelser med følsomme felter udeladt.
- Netværksvælgeren fortæller, hvornår ændringen træder i kraft.

## 0.1.0-dev.134

- Vælg **Quorumvært** i installationsguiden, og klargør stemmen fra den eksisterende quorumopgave i panelet. Den lokale konsol viser tjenestens status.
- GitHub Actions kan afprøve installationen af Alt-i-én samtidig med de dedikerede værtsroller. Alle rolle- og RAID-prøver skal stadig bestå.

## 0.1.0-dev.133

- Tilslut eller skift netværk øverst i VM’ens netværksfane. Se netværk, VLAN, MAC, IP og status sammen, og åbn de avancerede indstillinger for MTU, udgående grænse og trafikpolitik.
- Vælg **Backupvært** i installationsguiden, og aktivér backupmodtageren fra managementpanelet. Den dedikerede vært modtager backups med BBHypers native protokol og reserverer sin kapacitet til backup.
- Aktive overførsler gennem BBHyper-backupmodtageren blokerer værtsgenstart og genstart til opdatering. Panelet viser årsagen til afvisningen.

## 0.1.0-dev.132

- Vælg **Alt-i-én** eller en dedikeret **Virtualiseringsvært** i den samme installationsguide. Virtualiseringsværten bruger et eksisterende managementpanel og viser IP, MAC og registreringsstatus i værtskonsollen.
- Installationsguiden skifter sprog med det samme. Registreringsskærmen bruger også det valgte sprog.

## 0.1.0-dev.131

- Tilslut, skift eller frakobl en portgruppe direkte under **Netværk** på en stoppet VM.

## 0.1.0-dev.130

- En PXE-vært med TPM 2.0 kan automatisk hente sin godkendte registreringsprofil under installationen. Panelet godkender system-UUID, TPM-fingeraftryk, ISO-version, management-IPv4 og placering. Disk og netværk vælges stadig i guiden.
- PXE-opstartskonfigurationen fastlåser managements HTTPS-certifikat. Profilen krypteres til den godkendte TPM, og værten kan genoptage registreringen efter genstart. [Klargør automatisk PXE-registrering](INSTALLATION.md#registrér-en-pxe-vært-automatisk-med-tpm-20)

## 0.1.0-dev.129

- **Installation fra BMC** kan levere registreringskoden på en midlertidig, skrivebeskyttet USB-disk via godkendt HTTPS. Vælg den dedikerede USB-plads og værtens placering i panelet. Installeren læser koden automatisk efter valg af installation med værtsregistrering.
- BBHyper godkender profil og opstart samlet, stopper ved en afvist USB-montering og tilbagekalder diskens adgang efter den verificerede mTLS-registrering.

### Kompatibilitet

- BMC’en skal understøtte en separat, skrivebeskyttet virtuel USB-disk via godkendt HTTPS. Diskvalget sker i den guidede installation. BMC og PXE kan fortsat bruge registreringskode i guiden. [Registrér en installeret vært](INSTALLATION.md#registrér-den-installerede-vært-med-en-værtsprofil)

## 0.1.0-dev.128

- En superadministrator kan oprette en registreringskode til en ekstra vært fra en BMC-opgave eller fra **Værtstilslutning → PXE-registrering**. Godkendelsen binder den fysiske identitet, ISO-version, management-IPv4 og det valgte datacenter og den valgte klynge.
- **Install BBHyper with host registration** henter profilen efter kontrol af managements HTTPS-certifikat. Den installerede vært registreres over mTLS ved første opstart, og panelet viser den bekræftede agentstatus.
- Registreringskoden kan bruges ved genforsøg inden udløb. Management sletter den krypterede profil, når værten er registreret, godkendelsen erstattes eller koden udløber.

### Kompatibilitet

- Det samme ISO bruges til selvstændig installation, BMC og PXE. Koden indtastes i installationsguiden, og installeren skal kunne nå management over HTTPS. Management skal kunne nå agenten på TCP 9450. [Registrér en installeret vært](INSTALLATION.md#registrér-den-installerede-vært-med-en-værtsprofil)

## 0.1.0-dev.127

- **VM → Netværk** viser gæsteagentens status ved IP-adresserne. Tidligere adresser fjernes ved et mislykket opslag, og en rapporteret MAC knyttes til netkortet, når gæsteagenten observerer den.
- En superadministrator kan hente en tidsbegrænset engangsprofil til et godkendt BMC-system og en eksisterende klynge. Profilen kan overføres fra en valgt FAT-partition under installationen eller klargøres lokalt på en installeret vært.
- Management verificerer værtens system-UUID, installerede version og agentens TLS-identitet før registrering. Registreringen kan genoptages efter en mistet kvittering, og panelet viser senest bekræftede agentstatus.

### Kompatibilitet

- Netkortets IP-adresser kræver en svarende QEMU Guest Agent. Portgruppe, VLAN, MAC og værtslink kommer fra værtsagenten.
- Værtsprofilen kræver en godkendt management-TLS-identitet og adgang fra management til værtens agent på TCP 9450. Første administrators konto oprettes i den guidede installation. [Registrér en ISO-installeret vært](INSTALLATION.md#registrér-den-installerede-vært-med-en-værtsprofil)

## 0.1.0-dev.126

- En superadministrator kan starte den guidede installation på en slukket fysisk vært fra **Værtstilslutning → Kontrollér BMC → Installation fra BMC**. Management verificerer det konfigurerede, signerede HTTPS-ISO, monterer det skrivebeskyttet og bekræfter optisk engangsopstart.
- Panelet gemmer tændforsøget før Redfish-kommandoen. Opgaven følger strømstatus efter genindlæsning eller genstart af management uden at gentage en registreret tænding. Midlertidige BMC-adgangsoplysninger krypteres og ryddes efter brug.

### Kompatibilitet

- BMC’en skal støtte optisk engangsopstart og den almindelige Redfish-tændkommando. Den signerede installation skal kunne hentes fra en fast HTTPS-adresse af både management og BMC’en. [Opsætning](INSTALLATION.md#start-installationsguiden-fra-webpanelet)
- Bekræftet tænding vises i panelet. Diskvalg og gennemførelse foregår i værtens installationskonsol.

## 0.1.0-dev.125

- Udgivelsesværktøjet kan læse optiske Redfish-pladser, montere et signaturverificeret BBHyper-ISO skrivebeskyttet over HTTPS og vælge mediet til næste værtsopstart.
- Et godkendt Redfish-forløb kan tænde en slukket vært fra det valgte ISO og bruge en lokal startfil til at genoptage statuskontrollen efter et forbindelsesbrud.
- I Værtstilslutning kan en administrator verificere en BMC og læse værtens identitet, strømstatus og optiske mediepladser.

### Kompatibilitet

- BMC-kontrollen bruger en betroet TLS-identitet og det fysiske system-UUID. Optisk opstart og tænding kræver, at BMC’en annoncerer de tilsvarende funktioner.
- Genoptagelse af et registreret startforsøg læser værtens aktuelle strømstatus. Installationsguiden følger i værtskonsollen med særskilt valg og bekræftelse af måldisken.

## 0.1.0-dev.124

- VM’ens netværksfane samler enhed, MAC, værts-MTU, portgruppe, IP-adresser, udgående grænse, kilde-IP’er, trafikregler og linkstatus pr. netkort. På mobil vises felterne uden vandret rulning, og udgående grænse og trafikpolitik åbner i egne formularer i samme fane.
- Det officielle signerede ISO kan klargøres til BIOS- og UEFI-PXE med den normale BBHyper-installationsguide.

### Kompatibilitet

- IP-adresser kræver en svarende QEMU-gæsteagent. BBHyper knytter en adresse til netkortets rapporterede MAC. Hastighedsgrænse og trafikpolitik kræver understøttelse på værten.
- BIOS- og UEFI-PXE bruger den samme installationsguide som ISO. Et klargjort, kontrolleret PXE-net med TFTP og HTTP skal være tilgængeligt for værten under installationen.

## 0.1.0-dev.123

- VM-indstillinger kan aktivere automatisk opstart når værten starter og tilføje en forsinkelse. Planen gemmes for den aktuelle værtsopstart.
- VM-indstillinger kan vælge et VirtIO-, Intel- eller Realtek-netkort, som værten understøtter. Netværksfanen viser den valgte model.
- VM-indstillinger viser brugernavnet fra det gennemførte oprettelses-, import- eller gendannelsesjob.

### Kompatibilitet

- Automatisk opstart aktiveres pr. VM. Værten forsøger én opstart pr. værtsopstart med den valgte forsinkelse.
- VM’en skal være stoppet for at ændre netkortmodellen. Værten bruger den nye model ved næste start og bevarer MAC-adresse og portgruppe.
- En VM uden et gennemført oprettelsesjob med et kendt brugernavn vises med **Ukendt** i feltet **Oprettet af**.

## 0.1.0-dev.122

- En stoppet VM kan få en bestemt CPU-topologi, når antallet af sokler, kerner og tråde matcher de konfigurerede vCPU’er. Den gemte topologi vises under VM-grænser.
- Under VM-indstillinger kan en stoppet VM få en CPU-vægt og et CPU-loft, som værten håndhæver med Linux cgroup v2 ved næste opstart.
- VM’ens netværksfane kan vise og ændre tilladte kilde-IP’er og ordnede trafikregler. Værten håndhæver den gemte politik på det virtuelle netkort ved næste opstart.

### Kompatibilitet

- Værten skal understøtte nftables til trafikpolitik og cgroup v2 til CPU-vægt og CPU-loft.
- VM’en skal være stoppet for at ændre trafikpolitik, CPU-topologi og CPU-grænser. Værten anvender indstillingerne ved næste start.
- CPU-topologiens sokler × kerner × tråde skal matche antallet af vCPU’er. For CPU-loftet svarer 100 % til én logisk værtskerne, og 0 er ubegrænset.

## 0.1.0-dev.121

- VM’ens netværksfane viser netkortets MAC-adresse, portgruppe, VLAN, værts-MTU, forbindelsesstatus og de IPv4- og IPv6-adresser, som gæsteagenten rapporterer for det samme netkort.
- VM-indstillinger samler opstartsorden, firmware, ressourcegrænser og oplysninger om gæste-OS. På understøttede værter kan operatøren vælge rækkefølgen for systemdisk, ISO og PXE på en stoppet VM.
- En værtsgenstart, der er blokeret af en planlagt opdatering, viser en genvej til den berørte vært under Opdateringer. Genstart og installation skal stadig bekræftes dér.
- En VM kan beskyttes mod sletning, nedlukning, tvungent stop og hård genstart. En bruger med adgang til VM-konfigurationen kan ændre beskyttelsen, mens VM’en kører.
- En stoppet VM kan få en udgående netværksgrænse i kB/s. Netværksfanen viser den gemte grænse, og Open vSwitch anvender den, når netkortet tilsluttes ved opstart.

### Kompatibilitet

- IP-adresser, operativsystem og kernelversion kommer fra en aktiv QEMU Guest Agent i gæsten. Ældre agenter kan vise gæstens samlede adresseliste.
- Opstartsorden og driftsbeskyttelse kræver en opdateret værtsagent. PXE kræver en tilsluttet portgruppe og en bootserver. BIOS-opstart fra systemdisk, ISO og PXE er afprøvet.
- Netværksgrænsen kræver Open vSwitch på værten og tilladelse til at administrere gæstenetværk. Værdien 0 fjerner den udgående begrænsning ved næste VM-start.

## 0.1.0-dev.120

- BBHyper-værter kan aktiveres som backupnoder i webpanelet. Separate eksporter med hvert sit token modtager krypterede, verificerede kopier fra BBHyper-værter på samme netværk eller et andet site. Kopierne kan hentes tilbage til et lokalt gendannelsesmål.
- Adgang til eksporter kan deaktiveres, og tokens kan roteres. Panelet viser ledig plads under forbindelsesprøven. Modtageren håndhæver en valgfri lagergrænse pr. eksport.
- Kravregistret viser de verificerede versioner og prøver for gendannelsestest, tidslåste kopier, fjernbackup og separate offline-nøgler.
- GitHub Actions stopper et forældet ISO-job, når samme pull request får en ny commit. Udgivelser kører deres fulde ISO-prøve på den præcise version.

### Kompatibilitet

| Område | Forudsætninger |
|---|---|
| Installationsmedie | En amd64-vært med BIOS eller UEFI og BBHypers Debian 13-system. |
| Backupnode | En BBHyper-vært med en management-IP, ledig diskplads og en rute fra afsenderen til TCP 9452. |
| Offline-opdatering | Signeret pakke og betroet udviklingsnøgle. Godkend den viste plan før genstart. |

## 0.1.0-dev.119

- Fjernkopier kan krypteres til en separat offline-gendannelsesnøgle. Værten kan skifte til nye nøgler, beholde læseadgang til tidligere kopier og importere en verificeret arkivfil på en isoleret gendannelsesvært.
- BBHyper kontrollerer ZFS-diskens identitet igen og gentager sletningen i kort tid, hvis en bloklæser holder disken åben.
- Backupguiden kan teste og registrere et monteret ext4- eller XFS-formateret USB-drev. Panelet viser målet som utilgængeligt, når drevet fjernes, og genkender det efter genmontering.
- Backupguiden kan teste og registrere FTPS med eksplicit eller implicit TLS. BBHyper publicerer krypterede kopier efter verifikation og afprøver serverens beskyttelse mod overskrivning.
- Backupguiden kan teste og registrere Rsync over SSH med serverfingeraftryk, valgfri båndbredde og adgangskode eller SSH-nøgle. Krypterede kopier læses tilbage og verificeres før publicering.

## 0.1.0-dev.118

- Værtskonsollen kan forhåndsvise en lokal opbevaringspolitik, beskytte individuelle gendannelsespunkter, gennemføre godkendt oprydning og frigøre blokke, som ingen aktive punkter refererer til.
- Backupadministratorer kan se den samme forhåndsvisning fra webpanelet og sætte udløb, beskyttelse og blokoprydning i kø. En uafklaret opgave kan genoptages med sit eksisterende opgave-id.
- Gem opbevaringspolitikker og kør dem efter en UTC-tidsplan. Planlæggeren kan frigive ubrugte blokke efter bekræftet udløb og viser seneste status og næste kørsel i panelet.
- Registrerede S3-kompatible backupmål kan modtage krypterede kopier og bruges til integritetskontrol og lokal gendannelse. Store arkiver uploades i dele og bliver synlige, når den verificerede arkivversion er gemt i kataloget.
- Superadministratorer kan teste en S3-forbindelse og registrere backupmålet direkte fra panelet. Adgangs- og gendannelsesmateriale gemmes på den valgte vært.
- S3-mål med Object Lock kan kræve tidslåste kopier. BBHyper verificerer COMPLIANCE-låsen på objektversionerne og viser den bekræftede beskyttelsesdato i backuphistorikken.
- Backupguiden kan teste og registrere SFTP-mål med bekræftet serverfingeraftryk, adgangskode eller SSH-nøgle og valgfri båndbreddegrænse.
- Backupguiden kan afprøve en NFSv4-eksport, vise ledig plads og registrere den som krypteret kopimål. Værten monterer registrerede eksporter igen efter genstart.
- Backupguiden kan teste og registrere SMB3-mål med domæne eller arbejdsgruppe, valgfri undermappe og krypteret transport som standard.
- Backupguiden kan teste og oprette et lokalt backupmål på det valgte lager. Målet viser sin ledige plads og kan håndhæve en valgt grænse for gemte backupdata.
- Backupguiden kan registrere WebDAV over HTTPS med adgangskode eller token. BBHyper verificerer de krypterede arkiver før publicering og kan hente dem tilbage til lokal gendannelse.

### Kompatibilitet

| Område | Forudsætninger |
|---|---|
| Installationsmedie | En amd64-vært med BIOS eller UEFI og BBHypers Debian 13-system. |
| Offline-opdatering | Signeret pakke og betroet offentlig nøgle til kanalen **Udvikling**. Godkend den viste plan, før værten genstartes. |
| Nye backupmål | Lokalt lager, OpenSSH-kompatibel SFTP, NFSv4.1/4.2, SMB3, S3-kompatibelt lager og WebDAV over HTTPS. |
| Tidslåste kopier | Versioneret S3-bucket med Object Lock i COMPLIANCE-tilstand. |
| Planlagte lokale backups | En stoppet VM med en administreret lokal disk. |

## 0.1.0-dev.117

- Backupadministratorer kan verificere krypterede gendannelsespunkter direkte på registrerede SFTP-, NFS- og SMB-mål. Panelet viser resultatet af integritetskontrollen under punktet.
- Planlagte backups kan kopiere det verificerede punkt til flere backupmål i rækkefølge. Panelet viser resultatet for hvert mål, og gendannelsestesten kan bruge den oprindelige backup eller en valgt kopi.
- En igangværende backupplan beholder sine oprindelige kopimål og det aktive kopijob, hvis planlæggeren genstartes eller planen redigeres. En fejlet kopi bevarer tidligere vellykkede kopier og stopper resten af kørslen.

### Kompatibilitet

| Område | Forudsætninger |
|---|---|
| Installationsmedie | En amd64-vært med BIOS eller UEFI og BBHypers Debian 13-system. |
| Offline-opdatering | Brug den signerede pakke og den betroede offentlige nøgle til kanalen **Udvikling**. |
| Ekstern integritetskontrol | Et registreret SFTP-, NFS- eller SMB-mål, et læsbart backupmanifest og den tilhørende gendannelsesnøgle. |
| Planlagte kopier | Lokal backup af en stoppet VM og registrerede lokale mål, SFTP, NFS eller SMB. |

## 0.1.0-dev.116

- Backupjob for stoppede VM’er med lokal QCOW2 bruger QEMUs vedvarende ændringskort, når det seneste gendannelsespunkt kan genbruges. Værten tager automatisk en fuld backup, hvis ændringskortet mangler eller er ugyldigt, og gemmer komprimerede blokke, som gendannelsespunkter kan dele.
- VM’ens **Lager** viser status for ændringssporing. Opgavehistorik og gendannelsespunkter viser, om backupkørslen var fuld eller inkrementel.
- Backupadministratorer kan nulstille ændringssporingen fra **VM → Lager**. BBHyper bruger en fuld læsning næste gang disken sikkerhedskopieres, og eksisterende gendannelsespunkter bevares.
- Backupmotoren læser ændringskort gennem værtens eksisterende QEMU-installation efter en offline opgradering.

### Kompatibilitet

| Område | Forudsætninger |
|---|---|
| Nyt installationsmedie | En amd64-vært med BIOS eller UEFI. ISO’en indeholder BBHypers Debian 13-system. |
| Offline opgradering | Brug den signerede opdateringspakke på kanalen **Udvikling**. En ældre installation skal have udviklingskanalens betroede offentlige nøgle. Ved konfigurationsændringer skal opdateringsplanen godkendes før genstart. |
| Inkrementel backup | En stoppet VM med en administreret lokal QCOW2-systemdisk og værtens eksisterende QEMU og Bubblewrap. |
| Nulstilling af ændringssporing | En administreret lokal QCOW2-systemdisk, en tilsluttet vært og en bruger med backuprettigheder. |

## 0.1.0-dev.115

- **Snapshotplaner** kan læse generationerne på en stoppet VM, når QCOW2-filen ender ved den sidste post i snapshottabellen.
- Nye lokale snapshotgenerationer gemmer VM-konfiguration, EFI-variabler og vedvarende TPM-tilstand sammen med systemdisken. Gendannelse af en generation bruger dens gemte konfiguration og firmware.
- **Snapshotplaner → Gendan VM** viser generationer, som stadig findes på kildedisken. Vælg en generation, opret en ny VM, og følg eller genoptag opgaven fra panelet.
- Management kan bestille snapshotgendannelse fra en bekræftet generation gennem API’et. **Opgaver** viser destinationen og kan genoptage en uafklaret gendannelse med samme VM-id.
- Værtsagenten kan køre snapshotgendannelse som en vedvarende systemd-opgave over mTLS. Den binder anmodningen til generationen og den nye VM og gemmer resultatet til genforsøg.
- Værtens CLI kan oprette en selvstændig VM direkte fra en bekræftet QCOW2-snapshotgeneration. Samme destinations-id genoptager gendannelsen ved et processtop.
- Under **Backup og gendannelse → Snapshotplaner** kan backupadministratorer vælge en VM, angive tidsplan og opbevaring, pausere planen og genoptage en uafklaret kørsel. Panelet viser næste kørsel og seneste bekræftede snapshot.
- Værtsagenten kan modtage snapshotkørsler over mTLS, kontrollere VM-revisionen og genfinde afsluttede opgaver efter genstart.
- Værtens CLI kan oprette en ny snapshotgeneration og håndhæve planens antal bevarede generationer i samme kørsel.
- En bekræftet snapshotgeneration kan gendannes til en ny, selvstændig QCOW2-disk til VM-import.
- Værtskonsollen kan tage et filsystemkonsistent snapshot af en kørende gæsts lokale QCOW2-systemdisk. Systemd starter optøningen igen, hvis snapshotprocessen stopper.
- **Luk gæsten ned** bruger QEMU Guest Agent, når den kan udføre handlingen. BBHyper bekræfter opgaven, når VM’en er stoppet.

### Kompatibilitet

| Område | Forudsætninger |
|---|---|
| Nyt installationsmedie | En amd64-vært med BIOS eller UEFI. ISO’en indeholder BBHypers Debian 13-system. |
| Opgradering | BBHyper dev.112, dev.113 og dev.114 bruger den signerede opdateringspakke på kanalen **Udvikling**. En ældre installation skal have udviklingskanalens betroede offentlige nøgle. |
| Automatiske snapshotplaner | En registreret VM med lokal QCOW2-systemdisk og QEMU Guest Agent på en vært med snapshotunderstøttelse. |
| Gendannelse af en snapshotgeneration | Kilde-VM’en skal være stoppet. Generationen skal stadig findes på værten. Nye generationer indeholder de EFI- og TPM-data, som var aktive på VM’en. |

## 0.1.0-dev.114

- Efter HA-overtagelse af en VM med QEMU Guest Agent kontrollerer destinationen gæstens svar og gemmer resultatet i quorum. Et udløbet eller afbrudt gæstetjek giver en advarsel i alarmerne.
- BBHypers VM-panel kan vise QEMU Guest Agents svarstatus og de IPv4- og IPv6-adresser, gæsten rapporterer. Kanalen vælges ved VM-oprettelse eller i indstillingerne for en stoppet VM.
- En vært med konfigureret HA-opstartsbudget afviser almindelige VM-starter, hvis de vil bruge den afsatte CPU- og RAM-reserve. Opgaven viser årsagen til afslaget.
- Quorum beskytter den konfigurerede CPU- og RAM-reserve ved en HA-overtagelse og kan vælge en anden godkendt vært for at bevare pladsen til de øvrige berørte VM’er.
- Et reserveret quorum-medlem danner sine private nøgler på destinationsværten. Panelet henter de offentlige certifikatanmodninger og modtager de signerede certifikater til klargøringen.
- En destinationsvært kan aktivere en overtaget BIOS-VM fra dens oprindelige OpenZFS-volumen efter bekræftet fencing og ejerskab i quorum.
- Værter kan registrere deres aktuelle Linux-boot-id i quorum med en lease, så HA kan skelne tab af heartbeat fra tab af quorum.
- Quorum gemmer de HA-beskyttede VM’er, deres godkendte disk og listen over destinationsværter sammen med revisionskontrol og kvitteringer for ændringer.
- En tilsluttet vært kan aflæse udfald for HA-beskyttede VM’er og se, hvilke godkendte destinationer der har en aktiv heartbeat.
- En godkendt destinationsvært kan gennemføre HA-overtagelse med én konsolkommando. Quorum kontrollerer politikken, den fraværende kilde og destinationens aktuelle Linux-opstart før fencing og ejerskifte. Destinationen afviser fencing ved forkert diskidentitet, forkert størrelse eller skrivebeskyttelse. Samme destinationsvært kan genoptage reservationen efter genstart, så længe ejerskabet er hos kilden.
- Efter godkendt fencing og ejerskifte kan en værtstimer genoptage en VM-opstart. Quorum gemmer den bekræftede opstart, så et senere genforsøg respekterer en bevidst nedlukning.
- Godkendte destinationsværter kan afgive tidsbegrænsede parathedsmeldinger. Quorum kan vælge den første validerede destination efter rækkefølgen i HA-politikken og håndhæve valget ved fencing.
- Værter kan gennemføre på forhånd godkendt HA-failover uden managementserveren. Quorum reserverer en valideret destination, Redfish bekræfter isoleringen, og værten starter VM’en med det bekræftede skriveejerskab.
- **Opgaver** bekræfter en værtsgenstart, når værten sender sin autentificerede slutkvittering, også hvis opgavekøen stadig har en aktiv lease fra før genstarten.
- Værtsgenstart bevarer sin kvittering, hvis nedlukningen afbryder svaret fra systemd. Den nye Linux-opstart kan derefter bekræfte samme opgave.
- Klyngen kan kontrollere N+1- og N+2-reserven for godkendte HA-VM’er. Quorum afviser en ny HA-godkendelse, hvis et af de tilladte udfald ikke kan dækkes af de godkendte destinationsværter.
- Bekræftede HA-overtagelser vises i alarmer og kan leveres via aktive notifikationskanaler. Hændelser fra perioder uden management indlæses, når destinationsværten igen kan kontaktes.

### Opgradering

- Vælg **Udvikling** i opdateringspanelet. En installation fra dev.111 eller dev.112 kan kræve godkendelse af ændringen til `nginx.conf` for at aktivere WebSocket-ruten til værtskonsollen.
- Giv hver konfigureret HA-destination adgang til sin egen etcd-journal og kø til gæstetjek før aktivering. [Klargør HA-rettigheder](INSTALLATION.md#overtag-en-ha-beskyttet-vm)

## 0.1.0-dev.113

- Superadministratorer kan åbne **Værtskonsol** som root på den valgte vært med deres aktive BBHyper-login. BBHyper registrerer åbning og lukning i revisionsloggen.

## 0.1.0-dev.112

- **VM-indstillinger** bruger hele VM-vinduet. Felterne flugter i to kolonner på brede skærme og én kolonne på mobil, hvor alle faner er synlige.
- Ved en signeret opstartsopdatering opdaterer værten sin GRUB-menu med den installerede version før genstarten tilbage til normal drift.

## 0.1.0-dev.111

- **Opgaver** har en tilbageknap til opgavelisten eller det arbejdsområde, opgaven blev åbnet fra. Browserens Tilbage og Frem virker også. På mobil vises opgavens detaljer alene med tilbageknappen øverst.

## 0.1.0-dev.110

- **Flyt systemdisk under drift** flytter en kørende VM mellem kompatible OpenZFS-puljer på samme vært. Klyngeadministratorer vælger en målpulje fra VM’ens lagervisning eller højrekliksmenu og kan annullere fra **Opgaver** indtil diskskiftet.
- BBHyper bekræfter den aktive disktilknytning og oprydningen på værten. Opgaven skelner mellem en anmodning om annullering og en bekræftet annullering. Gæsten kan fortsætte med at skrive, og brugerens snapshots og snapshotbeskyttelse bevares.

## 0.1.0-dev.109

- **Genstart vært** starter en bekræftet vedligeholdelsesgenstart fra værtstilslutningen. BBHyper spærrer nye gæstestarter, kontrollerer aktive gæster og bekræfter en ny Linux-opstart i **Opgaver**.

## 0.1.0-dev.108

- Opdateringscentret viser opgaverne i læsbare rækker med feltoverskrifter på mobil. Ved opstartopgaver vises værtens seneste status, versionen for den bekræftede plan og observationens tidspunkt.
- Højreklik og trepunktsmenuen giver adgang til den valgte værts status, forbindelse, lager og gæstenetværk.
- **Opgaver** viser det aktuelle antal kørende opgaver.
- Klik på en VM for at åbne dens arbejdsflade med **Overblik**, **Konsol**, **Statistik**, **Indstillinger**, **Netværk** og **Lager**. Den grafiske konsol kan udvides og zoomes. Statistik viser historik for CPU, RAM, disk og netværk. Klik på baggrunden for at lukke VM-vinduet.
- Værter installeret fra denne ISO holder den lokale grafiske konsol synlig ved inaktivitet.
- Installerede værter har en egen BBHyper-menu i GRUB med adskilte felter til navn, version og opstartsvalg. Menuen aflæser den installerede version efter opdatering.
- Forsidens **I/O** viser værternes I/O-ventetid i procent fra Linux’ CPU-tællere.
- Værtsagenten kan planlægge og annullere en opdatering ved genstart på en installation uden D-Bus-systembussen.

## 0.1.0-dev.103

- Lageradministratorer kan aktivere **Automatisk balancering** pr. OpenZFS-lagerpolitik. BBHyper køsætter flytning af en stoppet VM, når kildepuljen kommer under den tildelte revisions pladskrav. Opgaven vises i **Opgaver** og sættes på pause, hvis de andre puljer mangler kompatibel kapacitet.

## 0.1.0-dev.102

- **SAN-multipath** viser hver device-mapper LUN én gang med kapacitet og status for de tilhørende SAN-stier. Lageradministratorer kan tage en sti ud af drift og genaktivere den. Værten beskytter den sidste brugbare sti og bekræfter ændringen i opgaven.
- Installations-ISO’en indeholder Debian-pakken `multipath-tools`.

## 0.1.0-dev.101

- **Flyt systemdisk** flytter en stoppet VM mellem kompatible OpenZFS-puljer på samme vært. Opgaven bruger VM’ens lagerpolitik, verificerer diskdata og snapshots før skiftet og frigiver pladsen i kildepuljen. Opgaven kan genoptages efter kapacitetsmangel eller en afhængighed på kildevolumenet.
- Værtsagenten klargør tjenesten til diskflytning ved første opstart efter en signeret opdatering. Det bevarer kompatibiliteten med den installerede updater.

## 0.1.0-dev.100

- Lageradministratorer kan oprette, redigere og arkivere navngivne lagerpolitikker for nye VM’er. En politik kan angive redundans, SSD, tilladte OpenZFS-puljer og minimum ledig plads efter oprettelsen.
- VM-guiden kan automatisk vælge en kompatibel pulje på den valgte vært. Opgaven fastholder den valgte politikrevision, mens installationsmediet hentes. Værten kontrollerer reglerne før oprettelsen, og panelet viser politikken i VM-detaljerne.
- På en stoppet VM med OpenZFS-systemdisk kan du tildele, skifte eller fjerne en lagerpolitik. Ved diskudvidelse håndhæver værten politikken og reserverer pladsen, før den gør disken større.

## 0.1.0-dev.99

- VM-guiden kan reservere en native systemdisk i en skrivbar OpenZFS-pulje. Valget følger med ved download eller overførsel af installationsmedier. Værten kontrollerer puljens og volumenets identitet ved opstart og udvidelse.
- En stoppet VM med en OpenZFS-systemdisk kan sikkerhedskopieres eller eksporteres til et selvstændigt format. VM-sletning kan bevare volumenet eller fjerne det efter kontrol af snapshots og afhængigheder.
- Efter opdatering installerer den signerede værtssoftware systemtjenesterne til OpenZFS-diske ved første start. Det gør pakken kompatibel med den installerede updater.

## 0.1.0-dev.98

- **Infrastruktur → Lager** kan oprette en ZFS-pulje på valgte lokale diske med bekræftelse af puljens navn. Jobbet kontrollerer diskrevisioner, viser den nye puljes GUID og verificerer dens konfiguration i OpenZFS’ startcache.

## 0.1.0-dev.97

- **Infrastruktur → Lager → Scrub** viser seneste scrub og kan starte en checksumkontrol i en skrivbar OpenZFS-pulje. Jobhistorikken viser fremskridt, repareret datamængde og eventuelle fejl.

## 0.1.0-dev.96

- **Datasæt** kan ændre komprimering og oprette snapshots for filsystemer og volumener i skrivbare OpenZFS-puljer. Opgaven viser resultatet og kan genoptages med samme identitet, hvis værten ikke kunne bekræfte ændringen.

## 0.1.0-dev.95

- **Datasæt** under **Infrastruktur → Lager** viser filsystemer, volumener, snapshots, komprimering og pladsforbrug for en valgt OpenZFS-pulje.

## 0.1.0-dev.94

- **Infrastruktur → Lager** viser indlæste OpenZFS-puljer pr. vært med GUID, sundhed, kapacitet, allokeret plads og ledig plads. Værtsagenten bruger en skrivebeskyttet aflæsning.

## 0.1.0-dev.93

- **Hent ISO’er** åbner OS-kataloget og HTTPS-valget i VM-guiden. Navn, ressourcer og andre indtastninger bevares. VM-opgaven venter på den valgte ISO og starter med ISO’en monteret, når automatisk opstart er valgt.
- Højreklik og menuen med tre prikker viser handlinger til den valgte VM. Menuen kan bruges i oversigten, inventaret og i VM-vinduet. Hårdt stop og hård genstart kræver bekræftelse.

## 0.1.0-dev.92

- Den lokale værtskonsol åbner et centreret BBHyper-panel med konfigurationsmenu til venstre og status eller handlinger til højre. Netværk, tjenester, gatewaykontrol og lokalt login kan betjenes med mus og tastatur. Konsollen husker sprogvalget mellem dansk og engelsk. Værter uden understøttet grafik bruger terminalkonsollen.
- Værtskonsollen viser management-netkortets MAC-adresse ved siden af oplysningerne om management-IP.
- Den guidede offlineinstallation tilbyder ext4 og, når installerens værktøjer og kernel understøtter det, XFS til systemdisken. Bekræftelsesskærmen viser det valgte filsystem, før installationen ændrer disken.
- Guiden kan installere system og swap som RAID 1 på to kompatible, tomme diske efter eksplicit bekræftelse af begge diskstier. På UEFI spejler BBHyper opstartsfilerne mellem de to registrerede EFI-partitioner.
- Første administrator kan oprettes direkte fra en privat IPv4-adresse på et andet subnet, eksempelvis via WireGuard.
- Kontoen fra den guidede installation kan bruges til første login i webpanelet. Nye konti bruger brugernavn og en adgangskode på mindst otte tegn. Eksisterende konti med e-mail kan fortsat logge ind.

## 0.1.0-dev.91

- ISO’en starter BBHypers egen installationsguide fra de nye BIOS- og UEFI-menuer. Guiden indsamler netværks- og kontooplysninger og kræver den valgte systemdisks enhedsnavn, før den formateres.
- Den lokale BBHyper-konsol giver adgang til netværksoplysninger, tjenestestatus, ping af standardgatewayen og administratorlogin. Konsollen viser værtens lokale IP og webadresse, og management kan skifte til en IP, som bliver tildelt efter opstart.
- Nye installationer starter OpenSSH med individuelle værtsnøgler og adgang for lokale sudo-brugere. Superadministratorer kan se den aktuelle status og aktivere eller deaktivere SSH under **Værtstilslutning**. Valget gemmes til næste opstart, og ændringen registreres i revisionsloggen.
- Den første administrator oprettes med e-mail og adgangskode. På en ISO-installation godkender BBHyper opsætningen fra værtens private managementsubnet og registrerer værten i baggrunden.
- Webpanelet har en mørk BBHyper-driftsoversigt med statuskort, målte ressourcer, inventarlister og hurtighandlinger. Klik på en VM for at åbne dens vindue. Højreklik og knappen med tre prikker åbner handlinger efter brugerens rettigheder.
- VM-opgaver viser **Afventer ISO**, mens en download eller overførsel klargøres. Guiden vælger automatisk opstart efter hentning. QEMU kan starte almindelige VM’er med softwareemulering, hvis KVM er utilgængelig.
- Udviklings-ISO’en installerer BBHypers offentlige signeringsnøgle. Opdateringscenter og værtsagent vælger udviklingskanalen som udgangspunkt på udviklingsversioner.

- Den lokale backupmotor kan sikkerhedskopiere en stoppet VM og gendanne en selvstændig VM fra en verificeret kopi af systemdisk, definition, EFI-variabler og eventuel vTPM-tilstand.
- Værtskonsollen kan gendanne systemdisken fra et lokalt gendannelsespunkt til en selvstændig QCOW2-fil og bevare en eksisterende destinationsfil.
- Værtskonsollen kan finde filsystemer, vise mapper og gendanne indholdet af en valgt fil fra et lokalt gendannelsespunkt med libguestfs.
- Værtskonsollen kan starte en isoleret testgæst fra backup og gemme særskilte resultater for integritet, opstart, gæsteagent og en valgfri applikationskontrol.
- Backup og gendannelse viser registrerede lokale backupmål, gendannelsespunkter og gemte testrapporter gennem værtens mTLS-forbindelse.
- Backupadministratorer kan sætte integritetskontrol i kø fra webpanelet. Værten gemmer en versionsbundet kvittering, og webpanelet viser resultatet i gendannelsespunktets historik.
- Backupadministratorer kan oprette en lokal backup af en stoppet VM fra webpanelet. VM-revision og backupmål er bundet til opgaven, og en gentagelse genbruger det samme gendannelsespunkt.
- Webpanelet kan gendanne et lokalt gendannelsespunkt som en ny stoppet VM på samme vært. Netværket er frakoblet som standard, og en valgt portgruppe bindes til sin revision.
- Backupadministratorer kan starte en isoleret gendannelsestest fra webpanelet. Jobbet registrerer opstart, gæsteagent, valgfri applikationskontrol og oprydning særskilt og genbruger en allerede gemt rapport ved gentagelse.
- Backupadministratorer kan planlægge tilbagevendende gendannelsestests pr. VM og backupmål, vælge starttidspunkt og interval og se seneste jobstatus. Planlæggeren bruger det seneste læsbare gendannelsespunkt og venter, hvis værten allerede har en aktiv gendannelsestest.
- Backupadministratorer kan planlægge lokale VM-backups med cron i UTC. Kørslen verificerer det nye punkt og kan derefter køre en isoleret gendannelsestest. Webpanelet viser seneste backup, næste kørsel og fejltrin.
- Et gendannelsespunkt kan kopieres til et andet registreret backupmål på samme vært. Backupplaner kan kopiere et verificeret punkt og køre en efterfølgende gendannelsestest fra kopien.
- BBHyper kan gemme krypterede backupkopier på et registreret SFTP-mål og hente dem tilbage til lokal gendannelse. Overførslen kontrollerer serverens SSH-fingeraftryk og bruger en separat age-gendannelsesnøgle.
- Backupplaner og webpanelet kan starte en isoleret gendannelsestest fra en krypteret SFTP-kopi. Værten henter og verificerer punktet, starter testgæsten og fjerner midlertidige data efter testen.
- Krypterede backupkopier kan gemmes på registrerede NFSv4.1- og NFSv4.2-eksporter fra webpanelet eller en backupplan. Værtskonsollen tester eksporten før registrering. Et punkt kan hentes til lokal gendannelse eller bruges til en isoleret gendannelsestest.
- Registrerede SMB3-shares kan bruges til krypteret kopiering, lokal hentning og isoleret gendannelsestest. Værtskonsollen afprøver monteringen og den valgte undermappe, og webpanelet gør målet tilgængeligt for backupplaner.

## 0.1.0-dev.86

- Et færdigt OVA-job kan bruges til at oprette en VM på en anden BBHyper-vært. Overførslen genoptages fra den senest gemte blok, og destinationsværten kontrollerer arkivets SHA-256 før import.
- Værtsagentens OVA-download og opdateringsmodtagelse accepterer controllerens certifikat gennem samme mTLS-kontrol som de øvrige managementkald.
- VM-guiden kan importere XVA-eksporter fra XCP-ng med én HVM-gæst, én systemdisk og højst ét virtuelt netkort. Værten læser også gzip- og Zstandard-komprimerede arkiver og kontrollerer diskblokkenes checksums.
- Et færdigt OVA-eksportjob kan åbne VM-guiden og bruges direkte til at oprette en ny VM på samme vært.
- Versionsbundne udviklingsbuilds afprøver opdateringspakken med updateren fra `0.1.0-dev.83` og kontrollerer den foreslåede versionsændring.

## 0.1.0-dev.85

- Opdateringspakken bruger det filformat, som opdateringsmotoren i `0.1.0-dev.83` kan installere. Ved første opstart opretter værtsagenten de nye tjenester for VM-import og -eksport samt importmappen.
- Inventaret kan eksportere en stoppet VM til OVA via jobkøen. Opgaven viser arkivets SHA-256 og lader en bruger med eksportrettighed hente filen fra værten.
- Værtskonsollen kan eksportere en stoppet VM som OVA med konfiguration, verificeret systemdisk og SHA-256. BBHypers importguide foreslår også den oprindelige SATA- eller VirtIO-controller, når pakken kommer fra BBHyper.
- VM-guiden kan importere en OVF- eller OVA-eksport med én systemdisk. Guiden foreslår navn, CPU, RAM og gæstefirmware ud fra eksporten. Værten kontrollerer filernes checksums, hvis pakken indeholder et manifest.
- VM-guiden kan kontrollere en eksisterende virtuel disk på destinationsværten og importere den som systemdisk via jobkøen. Importen gemmer diskrevisionen og værtskvitteringen og kan afstemmes igen efter en afbrydelse.
- `bbhyper-compute import-vm` kan oprette en native VM fra en selvstændig virtuel disk. Importen bevarer kilden, gemmer den verificerede systemdisk i VM’ens private lager og understøtter valg af SATA eller VirtIO, BIOS eller UEFI og en lokal portgruppe.
- Værtskonsollen kan konvertere selvstændige RAW-, QCOW2-, VHD-, VHDX- og VMDK-diske til verificeret QCOW2. Kilden åbnes skrivebeskyttet, og en eksisterende måldisk beskyttes mod overskrivning.
- VM-guiden kan vælge BIOS eller UEFI og aktivere Secure Boot og virtuel TPM 2.0 på kompatible værter. EFI-variabler og TPM-tilstand gemmes pr. VM og bruges igen ved næste opstart.
- OS-kataloget tilbyder Microsofts Windows 10-, Windows 11- og Windows Server 2022/2025-medier med direkte hentning på destinationsværten, når brugeren har valgt udgave og fået ISO-linket hos Microsoft. Kataloget henter sprog og offentliggjorte SHA-256-værdier, og lokale ISO-filer kan uploades fra samme arbejdsgang.
- OS-kataloget finder den aktuelle Arch Linux Live ISO og understøttede FreeBSD-udgaver med netinstallation, Disc 1 og DVD. Management verificerer FreeBSDs checksum-manifester, og værtsagenten verificerer Arch-signaturen på selve ISO-filen.
- OS-kataloget finder de aktuelle, understøttede serier af Linux Mint, Linux Mint Debian Edition og Alpine Linux. Værten verificerer Alpines separate OpenPGP-signatur på selve ISO-filen før import, genbrug og VM-oprettelse.
- OS-kataloget finder CentOS Stream 9 og 10, openSUSE Leap 16.0 og 16.1 samt Tumbleweed med live- og redningsmedier. Værtsagenten verificerer den signerede SHA-512 og filens SHA-256, før et Leap-medie kan genbruges eller tilsluttes en VM.
- OS-kataloget tilføjer AlmaLinux og Rocky Linux 8, 9 og 10 med signeret SHA-256, DVD, Minimal ISO, netinstallation og supportdatoer. AlmaLinux 10 har også ISO’er til x86-64-v2.
- OS-kataloget finder Fedora Server DVD, Server Netinstallation og Workstation Live ISO fra Fedoras officielle udgaveregister. BBHyper verificerer den valgte udgavenøgle, SHA-256 og den signerede filstørrelse før katalogvisning.
- Lageradministratorer kan skjule og gendanne eksterne ISO-henvisninger i biblioteket. BBHyper bevarer kildefilerne og registrerer ændringen pr. vært og filrevision.
- **ISO-bibliotek** samler valg af datacenter, klynge, vært og lager med multivalg. Lageradministratorer kan bekræfte permanent sletning af udvalgte biblioteksfiler. Opgaverne genoptages med den valgte filrevision og beskytter VM’er og aktive opgaver.
- VM-guiden kan hente installationsmediet fra en manuelt angivet HTTPS-adresse og gemme det permanent. VM-guiden og batchimporten understøtter HTTP Basic og Bearer-token for HTTPS-kilder, der er godkendt på destinationsværten.
- VM-guiden kan kopiere et ISO-medie direkte fra en anden vært, når mediet ikke er tilgængeligt via fælles lager. VM-jobbet verificerer kopien og gemmer den midlertidigt på destinationsværten.
- VM-guiden kan bruge en ISO fra en anden vært, når begge værter har registreret det samme fælles lager og læser den samme SHA-256. Gæsten bruger filen fra destinationsværtens eget monteringspunkt.
- Upload flere ISO’er fra din computer med filvælgeren eller træk og slip. Hver fil har sin egen fremdrift, SHA-256 og mulighed for genoptagelse. Når filerne er gemt permanent på værten, kan du vælge installationsmediet direkte i VM-guiden.
- **Gennemse ISO-lager** i VM-guiden viser mapper og ISO-filer på den valgte vært. En direkte filsti kan bruges inden for registrerede lagre. Kilden tilsluttes skrivebeskyttet og bevares efter frakobling.
- VM-panelet viser logisk størrelse og fysisk forbrug for lokale QCOW2-systemdiske. BBHyper holder nye systemdiske tyndt allokerede, tjekker ledig plads til metadata og aktiverer TRIM, når disklageret kan frigive blokke.
- Lageradministratorer kan gemme uafhængige grænser for læse- og skrivehastighed samt IOPS på VM’ens lokale systemdisk. En kørende VM kan ændre eller fjerne grænserne under drift.
- Lageradministratorer kan udvide en kørende VM’s lokale QCOW2-systemdisk fra VM-panelet. Opgaven viser den bekræftede størrelse og kan genoptages med samme opgave-id.
- Sletning af en VM og dens systemdisk bruger værtens direkte forbindelse til systemd. En afbrudt sletning kan genoptages på en installation uden en D-Bus-systemtjeneste.
- Installationsguiden viser hardwareoplysninger og registreret lager før partitioneringen. Ved automatisk installation kræver BBHyper et eksplicit diskvalg og gør de øvrige fundne diske skrivebeskyttede i installatøren.
- **Fysiske diske** viser diskmodel, serienummer, identifikatorer, placering, RAID-medlemskab og SMART, når værten kan aflæse dem. Oversigten er tilgængelig for lager- og superadministratorer.
- En forsinket kvittering fra værten kan afslutte et opdateringsjob, som er markeret til genforsøg eller gendannelse. Management kontrollerer værten, jobbet og planen.

## 0.1.0-dev.83

- Retter VM-opstart efter den første VM-sletning. Værten kontrollerer det private slettearkiv i tjenestens klargøring med de nødvendige rettigheder.

- Opdaterer SSH-biblioteket til `golang.org/x/crypto` v0.59.0. Opdateringen retter to fejl, der kan låse SSH-forbindelsen under nodeklargøring (GO-2026-6354 og GO-2026-6355).

- Denne prerelease omfatter også ændringerne fra udviklingsbygget `0.1.0-dev.82`.

- Installations-ISO’en bygges med faste rettigheder for systemets rodmappe og de systemmapper, tjenesterne skal have adgang til. Bygget og installationstesten kontrollerer rettighederne, så Redis og PostgreSQL kan starte som systembrugere.

- Management finder alle køreklare opgavetyper med ét opslag. Opgavetyperne kan fortsat køre parallelt, og udløbne jobs undersøges også, når der ikke er nye jobs i køen.

- En administrator kan godkende **Genstart og installér** for en planlagt værtsopdatering. Værten blokerer genstart ved aktive gæster eller igangværende gæsteopgaver og spærrer gæstestart, mens den godkendte genstart behandles.

- Opdateringscenteret kan planlægge og annullere en godkendt værtsopdatering til næste genstart. Panelet viser både opgaven og den seneste status fra værten.

- En godkendt værtsopdatering kan planlægges til næste genstart fra BBHypers kommandolinje. Systemd kører den signerede opdatering før normal opstart og gemmer resultatet lokalt.

- Opdateringscenteret viser første bekræftede kontakt efter en offline-nodeopdatering med versionsskift, kanal og den faktisk kørende kernel.
- Opstartsspærringen ved en afbrudt offline-opdatering beskytter også værtsagenten på SSH-tilsluttede noder.

- En systemd-watchdog genstarter værtsagenten, hvis den holder op med at sende livstegn. Den følger med i appliance-installationen og aktiveres ved SSH-tilslutning med en signeret udgivelse, der understøtter watchdoggen.
- ISO- og opdateringsbygget fastsætter filrettighederne for webfiler, systemkonfiguration og programmer, også ved overførsel fra Windows.

- En SSH-installation kan efter særskilt godkendelse vælge den installerede Debian-kernel til næste GRUB-opstart. Management kan genoptage registreringen over mTLS efter genstart uden at genbruge SSH-oplysninger.

- Nodekontrollen gemmer, hvilken Debian-kernel pakkesættet installerede, hvilken kernel der kørte, og om der skulle genstartes for at skifte kernel.

## 0.1.0-dev.82

- Management kan sende et signeret Debian-pakkesæt direkte til en ny node over SSH. Noden verificerer og installerer pakkerne offline, og den gemte nodekontrol viser installationskvitteringen.

- En klargjort Debian-node kan installere BBHyper og starte en værtsagent med sin egen identitet fra **Værtstilslutning**. Management verificerer agenten over mTLS, indlæser inventaret og gemmer registreringen.

- BBHyper kan bygge og signere en Debian-pakkekilde med kernel og nodeafhængigheder. `install-dependencies` kontrollerer kilden og kører APT med den lokale pakkekilde i et isoleret netværksnavnerum.
- En frisk Debian-node kan installere BBHypers signerede applikationsfiler fra sin lokale bootstrap-cache. En afbrudt installation kan fortsættes med samme manifest, og versionsfilen skrives til sidst.
- En godkendt nodekontrol kan overføre den signerede BBHyper-pakke fra managementcachen via SSH. Noden genverificerer pakken og kan genbruge en allerede bekræftet kopi.
- Værtstilslutning kan kontrollere en ny Debian-node via SSH med bekræftet værtsnøgle. Nodekontrollen gemmer inventar, kompatibilitetsvurdering og risici med revisionsspor.
- GitHub-publiceringen bevarer de tre seneste publicerede releases. Kladder og Git-tags bevares.
- En node kan forhåndsvise en signeret opdateringspakke offline. Planen tjekker platform og versionsrækkefølge og fremhæver konfiguration, der kræver gennemgang.
- En godkendt nodeplan kan klargøres lokalt med den signerede pakke, kandidatfiler og backup af de berørte filer. Ændrede filer kræver en ny plan.
- En godkendt opdatering kan installeres på en nedlukket nodes systemdisk. En afbrudt installation kan fortsættes eller gendannes frem til versionsskiftet.
- Opdateringscenteret kan sende en hentet eller offline-importeret pakke til en valgt node. Noden genverificerer pakken via det signerede manifest og kvitterer i opgavehistorikken.
- Opdateringscenteret viser kompatibilitet og filændringer på destinationsnoden og kan klargøre en godkendt plan med lokal backup. Ændringer på noden kræver en ny forhåndsvisning.
- Webpanelet har grafisk browserkonsol, vedvarende VM-job til strømstyring, redigering og sletning samt LXC-styring.
- Management kan vise ressourcehistorik, eksportere Prometheus-målinger og oprette alarmer for gæstefejl og ressourcepres. Repositoryet indeholder et Grafana-dashboard.

## Lokalt testbuild 0.1.0-local.6b94f9c · 1. december 2026

- Tilføjer grafisk browserkonsol, vedvarende job til strømstyring, redigering og sletning af VM’er samt LXC-styring fra webpanelet.
- Tilføjer ressourcehistorik, Prometheus-målinger, Grafana-dashboard og alarmer for gæstefejl og ressourcepres.
- ISO’et fra `6b94f9c` bestod kontrol af filerne, opstart uden netværk og installation til en tom virtuel disk. Efter opstart fra disken bestod HTTPS-prøverne for portgrupper, VXLAN, VM-oprettelse og katalogmedier. Nyt gæsteboot med KVM fra dette ISO afventer.

## 0.1.0-dev.81 · 1. december 2026

- Første BBHyper-installations-ISO til amd64. Offline-installationen indeholder Debian 13, BBHyper Management, værtsagenten og webinterfacet. Den understøtter opstart med BIOS og UEFI.
- Management opretter den første administrator over HTTPS og registrerer den lokale BBHyper-vært med mTLS.
- Webinterfacet kan oprette og styre QEMU/KVM-gæster med QCOW2-diske, seriel konsol og vedvarende opgavehistorik.
- ISO-kataloget kan hente flere installationsmedier i én arbejdsgang og verificere udgivernes checksums. Manuel HTTPS-hentning og automatiseret installation af Ubuntu Server 24.04 er også tilgængelige.
- Portgrupper kan forhåndsvises og knyttes til VM'er med lokal VLAN-isolation. Værtsagenten understøtter desuden VXLAN-net på tværs af noder.
- Udgivelsen indeholder en separat opdateringspakke, et Ed25519-signeret manifest, SHA-256-checksums og en CycloneDX-softwarestykliste.

Commit `f90439d` bestod kodetesten, HTTPS-driftsprøven og offline-installation på en tom virtuel disk under QEMU/KVM. [Kodetest](https://github.com/skovhuus1/BBhyper/actions/runs/46564164387) · [HTTPS-driftsprøve](https://github.com/skovhuus1/BBhyper/actions/runs/46564164536) · [Offline-installation](https://github.com/skovhuus1/BBhyper/actions/runs/46564164411)

Hardwarekompatibilitet på fysiske værter afventer afprøvning. Opdateringscentret i webinterfacet og styring af LXC-containere hører til nyere udviklingsbuilds.

Den offentlige Ed25519-nøgle til signaturen er gemt i [udviklingsgrenens signeringsnøgler](security/release-trust/bbh-development-ed25519.pem).

## Før første release

- Master-MVP v1.0 styrer alle 100 funktioner og deres GitHub-sager.
- Management registrerer BBHyper-noder med verificeret HTTPS og krypterede credentials.
- Compute bruger QEMU, private QMP-sockets og selvstændige systemd-enheder til VM-processer.
- ISO-pipelinen samler Debian Stable og BBHyper i `BBHyper-amd64.iso`.
