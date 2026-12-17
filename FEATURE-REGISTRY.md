# BBHyper kravregister

De 100 funktioner følger [Master-MVP v1.0](docs/specifikation.md).
Kompatibilitetskrav angiver forudsætninger. Versionsstøtte og verifikationsbeviser registreres efter test.

## 001 · Fælles administrationsinterface

Administrer alle hosts, VM'er, containere, storage og netværk på tværs af clusters og datacentre.

- Implementering — Implemented
- Test — To datacentre med ens klyngenavne og VLAN er afprøvet med PostgreSQL, tre virtuelle TLS-agenter og to organisationer. Webpanelets filtrering er afprøvet med Node.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, authorization, jobs, BBHyper Universal Backup Engine
- Kompatibilitet — BBHyper-værter og understøttede agentversioner
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/2)
- Verifikationsbevis — Chrome på Windows ved 390 og 1440 px åbnede vejledningen fra både CPU-indstillinger og snapshotfanen. Indtastet CPU-vægt var bevaret ved lukning. Fire hurtige lukninger med straksgenåbning mellem CPU og snapshots viste fortsat det valgte opslag i begge størrelser.
- Verifikationsbevis — Lokal Chrome på produktionsbuild ved 1440 og 390 px med simuleret API. 117 danske opslag dækker alle 100 krav-id’er. Kontrollerede søgning på cpu vaegt, vægtforhold 100/200, tomgang, loft, nulstilling, emneskift og opslag om værtsparring og snapshots.
- Verifikationsbevis — Lokal Chrome med testdata ved 390 og 1440 px viste 30 opgaver med navn og dato i sidesøgningen uden overlappende rækker.
- Verifikationsbevis — CI 46517905927 registrerede en lokal node via mTLS og læste inventaret gennem management.
- Verifikationsbevis — På gamer-PC’ens isolerede Chromium-build viser panelet den registrerede vært på forsiden og samler arbejdsområder for værtsstatus og netværksinventar. Installationsprøven af det samlede build køres særskilt.
- Verifikationsbevis — Chromium på gamer-PC’en afprøvede den kompakte venstremenu, foldning med tastatur og automatisk åbning af den aktive undermenu på dansk desktop og engelsk mobil mod simuleret API.
- Verifikationsbevis — Kørsel 49600085710 på 5a48541 omfattede TestDatacenterInventoryAcrossRegistrations. Efter genoprettelse af tjenesten havde hver vært egne VM’er, containere, lager og portgruppe. Den anden organisation så kun sin egen vært. Panelet afgrænser efter id og bevarer placeringen ved skift til containere.

**Acceptkriterier**

- Registrér to klynger i forskellige datacentre. Find værter, VM’er, containere, lager og netværk, og afgræns visningen efter placering og adgang.

## 002 · KVM

Native virtualisering af Windows og Linux.

- Implementering — Implemented
- Test — Den installerede CI-prøve verificerede Linux-livscyklussen. En installeret dev.154-vært på gamer-pc’en verificerede hele Windows Server 2025-forløbet fra VM-guide og ISO til drift, redigering og sletning. QMP og HTML5-konsollen verificerede tilstand og genstart, inklusive ny opstart fra systemdisken efter ISO-frakobling.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, authorization, jobs
- Kompatibilitet — Linux-vært med KVM og QEMU samt understøttede gæstedrivere
- Rolle — Infrastructure Operator
- Verificerede versioner — BBHyper 0.1.0-dev.154 på Debian 13 med direkte KVM, Windows Server 2025 Standard Evaluation 24H2 (26100.32230)
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/3)
- Verifikationsbevis — CI 46516600518 oprettede disk og verificerede pause og genoptagelse i QEMU under både TCG og KVM.
- Verifikationsbevis — På Gamer-PC’en fjernede en isoleret KVM-vært en valgt, frakoblet QCOW2-datadisk efter genoptagelse. Prøven afviste sletning af en tilsluttet disk, en disk med interne snapshots og en erstatningsfil. Systemdiskens SHA-256 og den efterfølgende VM-start blev verificeret. En særskilt prøve fjernede en datadisk med VM’ens filrettigheder på lokalt værtslager. PostgreSQL 17 verificerede sletterettighed og genoptagelse af samme opgave.
- Verifikationsbevis — Motorprøven på BB kontrollerede, at flere VM-netkort får særskilte QEMU-enheder, og at den primære MAC, PXE-prioritet og definition bevares. Den videre native prøve og migrationsforløbet følges i #278.
- Verifikationsbevis — CI 46527156111 bootede en BIOS-testgæst fra BBHypers skrivebeskyttede ISO-drev og læste gæstens serielle output med både TCG og KVM.
- Verifikationsbevis — CI 46529991347 oprettede og startede en VM via management på den offlineinstallerede vært og verificerede aktiv QMP-tilstand efter genstart af management.
- Verifikationsbevis — En HTTPS-prøve i Chrome sendte start, nedlukning, pause, fortsættelse, hård genstart og tvunget stop gennem management og en testagent med rolle- og bekræftelseskontrol.
- Verifikationsbevis — TestVMPowerQueue verificerede genbrug af opgave-id samt afvisning af en anden organisation og konkurrerende handlinger. Værtsagentens kvitteringsprøve afviste genafsendelse af et reset med ukendt udfald.
- Verifikationsbevis — Den lokale redigeringsprøve gemte en ny VM-revision og afviste redigering af en kørende VM og fra en forældet revision. Chrome afprøvede navn, vCPU, RAM og portgruppe med testagent.
- Verifikationsbevis — CI 46578262464 observerede, at en KVM-gæst lukkede ned efter ACPI-signalet. En efterfølgende falsk crashalarm ved et planlagt systemd-stop standsede resten af prøven.
- Verifikationsbevis — CI 46579935902 bestod de installerede strøm-, crashalarm- og redigeringsprøver. Kørslens grafiske testgæst meldte ikke klar.
- Verifikationsbevis — Chrome-prøven med testagent afprøvede begge diskvalg, navnebekræftelse og fjernelse fra inventaret med de relevante roller. Lokale værts- og databaseprøver afprøvede genoptagelse af samme diskvalg og blokering af konkurrerende arbejde.
- Verifikationsbevis — En disponibel Debian 13-maskine afprøvede Linux-agentens sletning under systemd-sandboxen. Én QCOW2-disk blev bevaret byte for byte, mens en separat testdisk blev fjernet efter SIGKILL af testtjenesten. Det permanente ISO-medie var uændret.
- Verifikationsbevis — På Debian 13 med systemd 257 gengav en isoleret prøve GitHub-fejlen fra kørsel 46774215063 ved at skjule D-Bus-systemstikket. Den opdaterede oprydning fjernede en fejlet testgæsts tilstand via systemd. Et gentaget kald var vellykket, efter at testdisken var fjernet.
- Verifikationsbevis — På gamer-pc’en installerede BBHypers compute-CLI Windows Server 2025 Standard Evaluation med aktiv KVM. QMP bekræftede SSE4.2, POPCNT og en SATA-systemdisk på 64 GiB. Efter normal nedlukning startede Windows fra samme disk med ISO’en frakoblet.
- Verifikationsbevis — Browserprøven på gamer-pc’en bekræftede forslag til SATA, 4 GiB RAM og CPU-valget med Microsofts originale SERVER_EVAL_x64FRE-filnavn og med det lokale navn WindowsServer2025.iso. Prøven dækkede dansk desktop, engelsk mobil og en ældre værtsagent.
- Verifikationsbevis — Browserprøven på gamer-pc’en afprøvede valget af SSE4.2 og POPCNT ved Windows-diskimport på dansk desktop og engelsk mobil. PostgreSQL-prøven afviste indstillingen på en ældre agent, bevarede den på en kompatibel agent og genbrugte det accepterede job ved gentagelse.
- Verifikationsbevis — CI 48222115508 verificerede strømstyring, redigering, sletning og grafisk konsol for Linux på en installeret KVM-vært.
- Verifikationsbevis — En 64 GiB Windows Server 2025-import på en isoleret dev.153-installation genoptog med samme opgave-id efter afbrudt værtsdrift. QEMU verificerede identiske logiske sektorer i kildedisken og den importerede QCOW2-disk før første opstart.
- Verifikationsbevis — De installerede BBHyper-services kørte i et isoleret Linux-miljø med direkte KVM på gamer-pc’en. Chrome startede Windows fra VM-siden, Administrator loggede ind i HTML5-konsollen, og webpanelet gennemførte normal nedlukning. Pause og genoptagelse blev bekræftet via QMP. Samme QEMU-proces fortsatte under genstart af management, og Server Manager var igen synlig i konsollen.
- Verifikationsbevis — Efter redigering til tre vCPU’er viste QMP alle tre processorer. Management gennemførte reset, Windows vendte tilbage til låseskærmen, og en ny normal nedlukning bestod. Ved en særskilt sletningsprøve på den installerede vært blev testkopien fjernet, og kildefilens revision blev bevaret.
- Verifikationsbevis — Chrome oprettede Windows Server 2025 med UEFI og 64 GiB SATA på en installeret dev.154-vært med direkte KVM. Administrator loggede ind via HTML5, og winver viste 24H2 (26100.32230). Management genstartede med uændret QEMU-proces. Pause, genoptagelse, ISO-frakobling, normal nedlukning, redigering til tre vCPU’er, ny start, reset og sletning bestod. QMP viste tre vCPU’er og ingen ISO. Den stoppede disk bestod integritetskontrollen, og det permanente ISO var uændret. [Verifikationslog](https://github.com/skovhuus1/BBhyper/issues/3#issuecomment-7544406625)

**Acceptkriterier**

- Opret, redigér, start, luk ned, genstart, sæt på pause, genoptag og slet en Linux-VM og en Windows-VM. Kontrollér fra QMP og gæsten, og genstart management mens gæsterne kører.

## 003 · LXC

Native systemcontainere med egen lifecycle management.

- Implementering — Implemented
- Test — Alle syv livscyklushandlinger er afprøvet gennem management og mTLS-agenten mod native LXC. En frisk offlineinstallation fra PR #419 håndhævede AppArmor-profilerne og verificerede UID- og GID-isolering, kloning, sletning og eksplicit godkendelse af en privilegeret container.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, authorization, jobs
- Kompatibilitet — Linux-navnerum, cgroups v2 samt LXC og liblxc
- Rolle — Infrastructure Operator
- Verificerede versioner — BBHyper-ISO 50692e9c på Debian 13 med AppArmor
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/4)
- Verifikationsbevis — Go-tests dækker statusserne running, stopped og frozen fra LXC-inventaret.
- Verifikationsbevis — Go-tests afviser overlappende UID- og GID-reservationer, brug af vilkårlige skabelonstier og privilegeret oprettelse eller sletning uden eksplicit godkendelse.
- Verifikationsbevis — På Debian 13 afprøvede en native LXC-prøve hele den lokale livscyklus, særskilte UID-områder og filisolation for en klonet container samt eksplicit godkendelse og start af en privilegeret container.
- Verifikationsbevis — Værtsagenten læste separate inventarposter og cgroup-målinger ved samme lokale UUID for en BBHyper-container og en ekstern container. Sletning afviste et aktivt bind-mount.
- Verifikationsbevis — På Debian 13 kørte værtsagentens systemd-jobenhed alle syv operationer, og en ny HTTPS-forbindelse læste det samme gemte svar. Den afviste forkert privilegietype og ændret jobinput.
- Verifikationsbevis — Chrome-prøven med testagent afprøvede rollekrav, genoptagelse, blokering af klonekilden og eksplicit bekræftelse af privilegeret oprettelse. Databasetesten afprøvede, at en uafklaret opgave beholdt begge reservationer frem til genoptagelse.
- Verifikationsbevis — Den samlede lokale Chrome-prøve kørte alle syv handlinger gennem HTTPS, management-jobkøen, mTLS-agenten og de native systemd- og LXC-enheder på Debian 13.
- Verifikationsbevis — På gamer-pc’en oprettede den installerede dev.154-vært en uprivilegeret container, men LXC-start fejlede, fordi AppArmor-profilen lxc-container-default-cgns ikke var indlæst. Efter installation af Debians AppArmor 4.1.0-1 var profilerne håndhævet. Det samme management-API og de installerede systemd-enheder afprøvede oprettelse, start, frysning, fortsættelse, stop, kloning og sletning. Prøven verificerede adskilte UID- og GID-områder og kildefiler, afviste privilegeret oprettelse uden bekræftelse og startede en udtrykkeligt godkendt privilegeret container.
- Verifikationsbevis — GitHub installerede ISO fra commit 50692e9c offline på en tom testdisk. Efter genstart bekræftede BBHYPER_INSTALLED_LXC_OK det installerede AppArmor og den native containerlivscyklus. [Installationsprøve](https://github.com/skovhuus1/BBhyper/actions/runs/48245989921/job/148112727637)

**Acceptkriterier**

- Opret, start, stop, klon og fjern en uprivilegeret systemcontainer. Afprøv en udtrykkeligt godkendt privilegeret container og verificér isoleringen.

## 004 · VM-templates

Full clones, linked clones og masseudrulning.

- Implementering — Implemented
- Test — Samtidig fuld og linket klon havde unikke VM-id’er og MAC-adresser, identisk diskindhold og beskyttet grunddisk.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, authorization, jobs
- Kompatibilitet — Understøttet snapshot- og klonfunktion på destinationslageret
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/5)
- Verifikationsbevis — GitHub Actions 49857471570. Samtidig fuld og linket klon havde unikke VM-id’er og MAC-adresser, identisk diskindhold og beskyttet grunddisk.

**Acceptkriterier**

- Byg en skabelon. Udrul samtidigt fulde og linkede kloner, kontrollér identiteter og bekræft, at en linket klon beskytter sine afhængigheder.

## 005 · Dynamisk ISO-katalog

Automatisk download fra officielle kilder, batch-download, manuel filsti, upload, storage browser og automatisk oprydning.

- Implementering — Implemented
- Test — Katalog, URL, upload, kildevært, browser og manuel sti er afprøvet. Separat lager, genstart og oprydning er verificeret på en installeret virtuel vært.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, authorization, jobs, content-sources, verified-downloads
- Kompatibilitet — Godkendt kilde, understøttet ISO-format og autoriseret destinationslager
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/6)
- Verifikationsbevis — Isoleret agent hentede Alpine Virtual 3.24.4, verificerede offentlig SHA256 for 70.254.592 bytes og genbrugte ISO'en i en ny importanmodning.
- Verifikationsbevis — TestNativeManagedISODatastore på Gamer-PC’en importerede en separat ext4-testdisk. En HTTPS-testdownload og en permanent upload lå begge på den valgte disk. QEMU startede fra den midlertidige ISO. Efter frakobling fjernede cacheoprydningen den midlertidige fil, og den permanente upload beholdt sine bytes og var synlig i ISO-biblioteket.
- Verifikationsbevis — Samme native prøve afviste frakobling med en uafsluttet upload og med en aktiv ISO-skrivelås. Da kun afsluttede upload- og downloadkvitteringer var tilbage, kunne det valgte lager frakobles og genimporteres med samme UUID. Begge kvitteringer beholdt deres bytes.
- Verifikationsbevis — Transporttest afbrød HTTPS download og genoptog fra den bevarede byteposition. Forkert SHA256 og indgreb i et eksisterende ISO blev afvist.
- Verifikationsbevis — Lokal liveprøve verificerede signaturer og opslag af 12 tilgængelige amd64-medier fra Ubuntu 22.04, 24.04 og 26.04 LTS samt Debian 13.
- Verifikationsbevis — En liveprøve verificerede signaturer, SHA-256 og filstørrelser for seks officielle Fedora 44- og 45-ISO'er. Chrome køsatte Server DVD og Workstation Live ISO samlet og brugte Server Netinstallation i VM-guiden med simuleret nodehåndtering.
- Verifikationsbevis — En liveprøve verificerede signerede SHA-256-værdier og HTTPS-tilgængelighed for 21 ISO'er fra AlmaLinux og Rocky Linux i serierne 8, 9 og 10. Prøven omfattede begge x86-varianter til AlmaLinux 10 og den nyeste signerede build af Rocky Linux 9.9 til netinstallation. Chrome afprøvede supportdatoer, batchimport på tværs af udgiverne og VM-guiden med simuleret nodehåndtering.
- Verifikationsbevis — En liveprøve fandt 14 ISO'er for CentOS Stream 9 og 10, openSUSE Leap 16.0 og 16.1 samt Tumbleweed. Den verificerede ti udgiversignaturer og fire checksums fra CentOS’ officielle HTTPS-kilder. BBHyper hentede hele Leap 16.1-netinstallationsmediet, verificerede SHA-256 og SHA-512 og genbrugte den verificerede cachefil i en permanent import. Chrome og management afviste en ældre testvært og gennemførte batchimport og VM-oprettelse med en kompatibel, simuleret vært.
- Verifikationsbevis — En liveprøve fandt 20 Mint- og Alpine-medier. Den godkendte tre signerede Mint-manifester og læste checksums og separate Alpine-signaturer. BBHypers downloader verificerede hele Alpine Virtual 3.24.4 og genbrugte den verificerede cachefil i en permanent import. En anden gyldig Alpine-signatur blev afvist for mediet med den korrekte SHA-256. Chrome og management gennemførte batchimport og VM-oprettelse med en kompatibel, simuleret vært og afviste en ældre vært.
- Verifikationsbevis — En liveprøve fandt den aktuelle Arch ISO og ni officielle FreeBSD-medier med tre verificerede manifester. BBHyper hentede hele Arch Linux 2026.12.01 og FreeBSD 15.1 Netinstallation, verificerede SHA-256 og genbrugte begge medier. En ændret Arch-signatur blev afvist. Chrome og management kontrollerede udgivernøgler pr. simuleret vært, batchimport og Arch-VM-oprettelse.
- Verifikationsbevis — En liveprøve læste 76 sprogchecksums til Windows 10 og 11 og kontrollerede 16 officielle evalueringslinks til Windows Server 2022 og 2025. Chrome og management afprøvede dansk Windows 11 og engelsk Server 2025 med simuleret ISO-hentning, afviste ukendte kilder og kontrollerede, at den midlertidige URL ikke fremgik af jobhistorikken.
- Verifikationsbevis — Browserprøve valgte Ubuntu Server 24.04 i VM-guiden. Med en testagent fortsatte oprettelsen efter fejl uden et ekstra downloadtrin, og mediets checksum blev bevaret i jobhistorikken.
- Verifikationsbevis — Agenttest afviste et ændret eller låst ISO og bekræftede, at en gentaget afslutning genbrugte den persistente bekræftelse, efter at bootkonfigurationen var opdateret.
- Verifikationsbevis — Linux-test af cacheoprydning bevarede permanente hardlinks, ukendt eller ændret filidentitet og en senere udgave med samme SHA256.
- Verifikationsbevis — Prøve af oprydningskøen i PGlite bekræftede, at køsatte opgaver, opgaver til manuel kontrol og afventende bevaringsvalg blokerede oprydning. En ny manager fortsatte den persisterede kandidat.
- Verifikationsbevis — Agenttest kontrollerede, at et mislykket bevaringsvalg ikke frakoblede ISO’en, og at genforsøg pegede på den samme cachefil.
- Verifikationsbevis — Chrome valgte en ISO fra en mappe og via en absolut sti gennem management og en testagent over TLS. API’et afviste en bruger uden vms.create og en sti uden for de registrerede lagre.
- Verifikationsbevis — I en Debian 13-prøve med systemds dynamiske bruger startede værtsagenten en QEMU-gæst med en ekstern ISO. Agenten frakoblede den uden genstart. Frakobling kunne gentages, og kildefilens bytes matchede efter VM-sletning.
- Verifikationsbevis — Offlineprøven for 8ee2c00 installerede BBHyper på en tom testdisk. HTTPS-API’et valgte samme ISO-revision via den registrerede mappe og den fulde sti. KVM startede gæsten med det eksterne medie. Kildefilens SHA-256 matchede efter frakobling og VM-sletning.
- Verifikationsbevis — I Chrome sendte træk og slip første del til værten. Prøven fjernede svaret til browseren for at simulere en afbrudt forbindelse. Genoptagelse sendte kun resten. Samme prøve valgte den færdige ISO i VM-guiden og gennemførte et VM-job mod en isoleret testagent.
- Verifikationsbevis — Offlineprøven for 8355c69 uploadede en ISO via HTTPS med to dele. Efter genstart af værtsagenten returnerede den samme position og accepterede en identisk gentagelse. Den publicerede fil havde den forventede SHA-256, og filens bytes stemte efter frakobling og sletning af KVM-gæsten.
- Verifikationsbevis — I Chrome fortsatte køen efter et tabt svar og et filnavn i konflikt. Genforsøget sendte resten af den afbrudte fil og ISO’en med det ændrede navn. Prøven bevarede den eksisterende fil, og et VM-job brugte mediet valgt fra de færdige uploads.
- Verifikationsbevis — Chrome brugte to TLS-testagenter med særskilte lager-ID’er og det samme fælles UUID. VM-jobbet brugte destinationsværtens filrevision. Linux-prøven afviste et link uden for lageret, en udskiftet fil og en fil med samme størrelse og anden SHA-256.
- Verifikationsbevis — To agenter i en isoleret Linux-prøve genoptog en direkte TLS-overførsel efter 512 KiB. Forbindelsen afviste en anden destinationsidentitet og et forsøg på at bruge destinationscertifikatet til et managementkald. Oprydning ventede på VM’ens reference og fjernede derefter kun den midlertidige kopi.
- Verifikationsbevis — Chrome gennemførte VM-job med destinationsværtens fælles filrevision og VM-job med midlertidig kopiering fra en kilde uden brugbart fælles lager. Management gemte SHA-256, fremdrift og den registrerede cacheidentitet i jobhistorikken.
- Verifikationsbevis — En BBHyper-agent på Debian 13 hentede medie over privat HTTPS med HTTP Basic og Bearer-token, verificerede SHA-256 og gemte begge filer permanent. Agenten afviste en anden port som kilde og som omdirigering.
- Verifikationsbevis — Chrome gennemførte VM-oprettelse med en manuel URL og batchimport af to ISO'er i en isoleret jobdatabase med en TLS-testagent. API'et afviste VM-download uden media.import. Jobhistorikken skjulte den fulde URL og login, og genforsøg med ændret adgangskode gav konflikt.
- Verifikationsbevis — Chrome afprøvede datacenter, klynge, vært, lager, multivalg og bekræftet sletning med en TLS-testagent. Et ventende VM-job beskyttede den ene fil. Brugeren uden media.delete fik afslag, og genoptagelse beholdt opgave-ID'et.
- Verifikationsbevis — En isoleret Debian 13-vært kørte den almindelige agent over mTLS. Sletning bevarede et ISO tilkoblet en VM, en udskiftet fil og en ekstern fil. Den valgte ledige ISO-revision blev fjernet, og gentagelsen bekræftede, at filen allerede var væk.
- Verifikationsbevis — Chrome skjulte og gendannede to eksterne henvisninger gennem management, en isoleret PGlite-database og to TLS-testagenter. Nye VM-opgaver, direkte stier og fælles lager respekterede skjulningen. Et allerede ventende VM-job blev gennemført, og en ny filrevision samt den anden værts katalog var tilgængelige.
- Verifikationsbevis — Databaseprøven bekræftede, at en ny managementinstans læste den lagrede skjulning, og kunne gendanne henvisningen med frakoblet TLS-testagent.
- Verifikationsbevis — GitHub Actions 49800995064, job 153445976863, bestod installation på alle fire roller efter rettelsen af oprydning af lagerkvitteringen. Den installerede VM gennemførte cachebeskyttelse, genstart og oprydning.
- Verifikationsbevis — GitHub Actions 49808038495, job 153471719973, gennemførte installation med separat virtio-disk, vedvarende upload, kontrol af valgt ISO efter genstart, opstartsorden og beskyttelse af aktiv cache. TestInstalledSelectedISOSources anvender URL, katalog og kildevært med lokale prøvedata på CiStore.

**Acceptkriterier**

- Find Ubuntu 24.04 automatisk og download flere valgte medier. Afvis forkert checksum. Afprøv upload, URL, filsti og filbrowser. Vælg et særskilt fysisk lager til ISO via katalog, URL, upload og kildevært. Kontrollér placering og tilslutning efter genstart, og bekræft fejl ved utilgængeligt lager. Genbrug en aktiv ISO og ryd kun platformejede midlertidige filer efter verificeret installation.

## 006 · Cloud-init

Automatisk gæstekonfiguration med brugere, SSH-nøgler og netværk.

- Implementering — Implemented
- Test — Ubuntu 24.04 er afprøvet både fra cloud-image og med automatisk ISO-installation på isolerede KVM-værter.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, authorization, jobs
- Kompatibilitet — Kompatibelt image med cloud-init og understøttet datasource
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/7)
- Verifikationsbevis — Chrome-prøve med management, PGlite og testagent genoptog installationsjobbet efter genstart af worker. Profilen forblev krypteret, gentagelser var idempotente, og oprydning blev først køsat ved testagentens verificerede kvittering.
- Verifikationsbevis — Commit 40ba3be installerede Ubuntu 24.04.5 fra Canonicals signerede ISO i KVM. Værtsagenten modtog begge kvitteringer, registrerede ISO-frigivelsen, bevarede bibliotekets ISO og verificerede gæsten efter genstart af VM-tjenesten.
- Verifikationsbevis — Browserens fejlprøve simulerede en afvist kvittering fra den installerede gæst. Opgaven meldte fejl og køsatte ingen ISO-oprydning.
- Verifikationsbevis — GitHub Actions 49634537371, job 152864444961. TestNativeCloudInitImport importerede samme cloud-image to gange og bekræftede bruger, offentlig nøgle via SSH, statisk IPv4 og DNS ved begge starter samt bevarede lokale ændringer i authorized_keys og hjemmemappen. Job 152864444482 afprøvede separat ISO-installation.

**Acceptkriterier**

- Opret en VM fra cloud image med bruger, SSH-nøgle, DNS og statisk IP. Kontrollér værdierne i gæsten og gentag uden at ændre eksisterende konfiguration.

## 007 · UEFI og vTPM

UEFI, Secure Boot, EFI-diske og virtuel TPM.

- Implementering — Implemented
- Test — BIOS samt UEFI med Secure Boot og vedvarende TPM NV og EFI-data er testet i separate KVM-gæster.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, authorization, jobs, OVMF, swtpm
- Kompatibilitet — OVMF, kompatibel virtuel disk og vTPM-backend
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/8)
- Verifikationsbevis — Chrome sendte UEFI, Secure Boot og virtuel TPM 2.0 fra VM-guiden. Management gemte indstillingerne i opgaven, afviste samme indstillinger på en ældre værtsprofil og afleverede den gyldige opgave til en simuleret agent.
- Verifikationsbevis — På Debian 13 med QEMU og TCG startede en separat BIOS-VM, og OVMF nåede Debian-bootloaderen med Secure Boot aktiv. En separat genstartsprøve så tpm-tis ved begge opstarter og bekræftede genbrug af EFI-filen og swtpm-processens permanente tilstand.
- Verifikationsbevis — GitHub Actions 49633492969, job 152860705842. TestNativeSecureBootGuest bekræftede Secure Boot to gange fra gæsten og genlæste både EFI-variabel og TPM NV efter genstart. En separat BIOS-gæst bekræftede opstart. TestNativeGuestFirmwareRestart bestod også.

**Acceptkriterier**

- Start en UEFI-gæst med Secure Boot og vTPM. Kontrollér EFI- og TPM-tilstand efter genstart og afprøv BIOS-valget på en separat gæst.

## 008 · Import

Guidet import fra VMware, XCP-ng, Proxmox og andre kompatible formater.

- Implementering — Implemented
- Test — Guidet import via VMDK, XVA, QCOW2 og VHDX er afprøvet med genererede gæster. OVF og OVA kan desuden importere op til otte VMDK-datadiske med entydige slots og størrelser i hele GiB. Kørsel 49652272879 kontrollerede genimport, identiteter og oprydning ved fejl på sidste disk. Valgte eksterne QCOW2-lag konverteres til en selvstændig disk. Direkte leverandør-API’er og leverandørernes egne eksportmiljøer er ikke afprøvet.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, authorization, jobs, import-adapter, disk-conversion
- Kompatibilitet — Dokumenteret kildeformat, kompatibel konvertering og destinationsdrev
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/9)
- Verifikationsbevis — Værtskonsollen konverterede RAW, QCOW2, VHD, VHDX, VMDK monolithicSparse og VMDK streamOptimized til QCOW2 på Debian 13. QEMU sammenlignede diskindholdet, og kildefilernes SHA-256 var uændret. Disk med backing-fil, snapshot eller forkert format samt et eksisterende destinationsnavn blev afvist.
- Verifikationsbevis — QEMU med TCG startede en VMDK-import via SATA og modtog bootmarkøren. Gæsten kørte videre mens systemdisken blev udvidet fra 12 MiB til 1 GiB. Efter en simuleret afbrydelse blev den samme disk registreret uden adgang til kilden. En separat prøve med systemd DynamicUser læste det importerede image fra VM’ens private StateDirectory.
- Verifikationsbevis — Agentens TLS-API på Debian 13 gennemførte forhåndsvisning og import i en separat systemd-tjeneste. Gentaget afsendelse fik samme resultat, og en disk ændret efter forhåndsvisningen blev afvist før VM-publicering.
- Verifikationsbevis — Chrome sendte den kontrollerede diskrevision og de valgte CPU-, RAM-, firmware- og netværksindstillinger til en simuleret node. En ny jobarbejder fortsatte den samme opgave fra databasen, og kvitteringen blev vist i jobdetaljen.
- Verifikationsbevis — En disponibel Debian 13-node importerede en genereret VMDK fra OVF og OVA via agentens TLS-API og systemd. QEMU sammenlignede destinationsdiskens indhold med kilden. En ændret OVF-disk og en OVA med forkert manifest-checksum blev afvist.
- Verifikationsbevis — Chrome forhåndsviste OVA med foreslået navn, CPU, RAM, UEFI, Secure Boot og kildens netværksnavn. Manuelle ændringer blev bevaret efter ny kontrol, og resultatet blev hentet efter en genstart af jobarbejderen.
- Verifikationsbevis — En disponibel Debian 13-node importerede et eksisterende eksportjob via mTLS og systemd. QEMU sammenlignede den nye disk med kilden. PGlite-prøven af jobkøen afviste en anden organisation eller vært, manglende eksportrettighed, uoverensstemmende kvittering og en ældre værtskapabilitet.
- Verifikationsbevis — Debian 13 importerede en Zstandard-komprimeret XVA-testgæst gennem systemd. QEMU matchede hele disken og modtog bootmarkøren via serieporten. En ændret kildefil blev afvist, og den færdige opgave kunne genafsendes. En forhåndsvisning læste desuden metadata fra Vates’ offentlige XOA-arkiv.
- Verifikationsbevis — To mTLS-agenter på en disponibel Debian 13-node genoptog en OVA-overførsel efter genstart af modtagerserveren. Modtageren afviste den ufuldstændige blok, og SHA-256-kontrollen afviste ændrede arkivdata. Med kildeserveren frakoblet importerede systemd det færdige arkiv, QEMU matchede destinationsdisken, og agenten ryddede den midlertidige kopi. Managements range-test afviste forkert byteinterval.
- Verifikationsbevis — Chromium på gamer-pc’en foreslog CPU-valget fra BBHypers OVA på dansk desktop. På engelsk mobil blokerede guiden afsendelse til en vært uden CPU-kapabiliteten og sendte først importen, da operatøren fjernede markeringen. Browserprøverne brugte simuleret API. En separat mTLS-prøve sendte det valgte CPU-valg uden det ekstra forhåndsvisningsfelt til agenten.
- Verifikationsbevis — GitHub Actions 49764175621, job 153306310862. TestNativeImportFormats kontrollerede diskindhold, uændret SHA-256 og to opstarter uden kilden med aflæsning af CPU, RAM og VirtIO-netkort via QMP for VMDK, XVA, QCOW2 og VHDX. TestNativeQCOWChain og TestNativeMountedVMDiskMoves bestod også med tre disklag, import på monteret lager, afvisning af forkert eller manglende kvittering og frakoblet lager samt flytning og genstart. Prøverne anvendte genererede formatfiler.

**Acceptkriterier**

- Importér testgæster fra VMware, XCP-ng, Proxmox og Hyper-V gennem dokumenterede formater eller API’er. Verificér boot, disksnapshotkæde, CPU, RAM og netværk, og sammenlign kilderne før og efter. Importér til et monteret destinationslager, og kontrollér placering og genstart efter flytning til et andet lager. Afvis manglende eller forkert importkvittering samt et frakoblet destinationslager.

## 009 · Eksport

Eksport af VM-diske og konfiguration i transportable formater.

- Implementering — Implemented
- Test — Bestået for OVA med selvstændig systemdisk og tilsluttede datadiske til kompatibel QEMU-destination. Værten afviser frakoblede datadiske og VM’er med vTPM. Eksporten indeholder ingen snapshothistorik.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, authorization, jobs, export-adapter
- Kompatibilitet — QEMU-diskformat og kompatibel eksportdestination
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/10)
- Verifikationsbevis — Debian 13 eksporterede én VM til OVA og kontrollerede SHA-256, diskindhold, kildens uændrede disk og bevaret definition. BBHyper importerede pakken og startede en gæst via VirtIO til den forventede serielle markør. En kørende VM og et eksisterende destinationsnavn blev afvist.
- Verifikationsbevis — En separat CLI-prøve eksporterede og genimporterede en UEFI-konfiguration med Secure Boot og sammenlignede diskindholdet med QEMU. DMTF DSP8023 1.1.1 validerede den eksporterede beskrivelse.
- Verifikationsbevis — Chrome genkendte en eksports VirtIO-controller og bevarede et manuelt SATA-valg ved ny kontrol og afsendelse af importjobbet.
- Verifikationsbevis — Agenten kørte eksporten i en rigtig systemd-tjeneste på Debian 13, hentede det verificerede arkiv over mTLS og læste et byteinterval. En mistet kvittering blev genskabt fra samme arkiv, og en forældet VM-revision blev afvist.
- Verifikationsbevis — Chrome køsatte eksport i inventaret, blokerede en samtidig VM-start, genoptog status efter genstart af jobarbejderen og hentede den færdige fil fra en testagent over mTLS. SHA-256, byteinterval og HEAD blev verificeret, og en læser uden eksportrettighed fik afslag.
- Verifikationsbevis — TestNativeVMExport på gamer-pc’en eksporterede og importerede to ekstra netkort med deres pladser og modeller. Den ene fik en ny portgruppe, den anden forblev frakoblet. Prøven afviste uoverensstemmende eksportmetadata og sammenlignede den importerede disks indhold med kilden.
- Verifikationsbevis — TestNativeVMExport på Debian 13 på gamer-pc’en eksporterede og genimporterede CPU-valget med SSE4.2 og POPCNT. QEMU sammenlignede hele disken og modtog testgæstens bootmarkør via serieporten. En separat OVF-prøve læste både ældre arkiver uden feltet og arkiver med eksplicit false og afviste en ugyldig værdi. Prøvedisken havde samme separate ejerskab som en systemd DynamicUser-gæst. Værtens isolerede diskværktøj læste den som ejeren, og diskens oprindelige adgangsrettigheder var uændrede.
- Verifikationsbevis — GitHub Actions 49651048719, TestNativePortableDisks, kontrollerede SHA-256 på konfigurationen og tre VMDK-filer. En uafhængig QEMU-destination konverterede alle diske, sammenlignede hele indholdet med kilderne og startede gæsten med alle tre diske. En manglende datadisk forhindrede publicering.

**Acceptkriterier**

- Eksportér VM-konfiguration og diske med checksum. Importér materialet i en kompatibel destination og verificér boot samt indhold på alle eksporterede diske.

## 010 · PXE

Netværksinstallation og konfigurerbar bootrækkefølge.

- Implementering — Implemented
- Test — Netværksopstart og ændring af bootrækkefølgen er afprøvet i QEMU. Tidligere ISO-prøver dækker installation med BIOS og UEFI. Fysisk validering udestår.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, authorization, jobs
- Kompatibilitet — Kontrolleret PXE-netværk og PXE-kompatibel gæst eller værtsfirmware
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/11)
- Verifikationsbevis — TestNativeVMBootOrder bekræftede i QEMU på buildbærbaren, at BIOS valgte systemdisk, ISO og et PXE-program fra en isoleret TFTP-server i tre særskilte starter. TestVMBootOrderArguments bekræftede automatisk rækkefølge og fravalg af de enheder, der manglede.
- Verifikationsbevis — Chromium på buildbærbaren bekræftede, at den valgte rækkefølge sendes med VM-konfigurationens revision, og at ældre værtsagenter fortsat viser automatisk rækkefølge.
- Verifikationsbevis — GitHub-kørsel 47465341377 brugte klargøringskommandoen og et isoleret QEMU-netværk til SeaBIOS og OVMF. Begge hentede det signerede dev.122-ISO, installerede på en tom disk og bekræftede korrekt BBHyper-version og aktiv webtjeneste ved diskopstart uden netkort.
- Verifikationsbevis — Kørsel 49628721544 på 1d35c12 bekræftede BBHYPER_PXE_TO_SYSTEM_DISK_OK. Samme VM valgte først PXE og derefter sin disk, mens TFTP og ISO fortsat var tilgængelige. Tidligere kørsel 47465341377 installerede dev.122 fra PXE med både SeaBIOS og OVMF.

**Acceptkriterier**

- Boot en gæst fra PXE og en forberedt server til installation. Skift bootrækkefølge og bekræft, at næste opstart bruger valgt disk.

## 011 · Resource policies

CPU- og RAM-reservationer, prioritering og grænser.

- Implementering — Implemented
- Test — Systemd håndhævede CPU-vægt og loft under CPU-belastning. Cgroup v2 bekræftede RAM-minimum, prioritet og maksimum. Overbookede reservationer blev afvist.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, authorization
- Kompatibilitet — QEMU, cgroups v2 og scheduler med admission control
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/12)
- Verifikationsbevis — Lokal Chrome på produktionsbuild ved 1440 og 390 px med simuleret API. 117 danske opslag dækker alle 100 krav-id’er. Kontrollerede søgning på cpu vaegt, vægtforhold 100/200, tomgang, loft, nulstilling, emneskift og opslag om værtsparring og snapshots.
- Verifikationsbevis — GitHub Actions 49859722540. Systemd håndhævede CPU-vægt og loft under CPU-belastning. Cgroup v2 bekræftede RAM-minimum, prioritet og maksimum. Overbookede reservationer blev afvist.

**Acceptkriterier**

- Definér reservationer, prioriteter og grænser. Fremprovokér ressourcekonkurrence, mål håndhævelsen og kontrollér, at overbookede reservationer afvises.

## 012 · Hotplug

Tilføj CPU, RAM, NIC og diske under drift, hvor understøttet.

- Implementering — Implemented
- Test — Den versionsbundne KVM-installationsprøve verificerede hotplug gennem management-API, jobkø og værtsagent med målinger inde i den kørende Linux-gæst.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, authorization
- Kompatibilitet — Gæste-OS, virtuel maskintype og enheder med den enkelte hotplugfunktion
- Rolle — Infrastructure Operator
- Verificerede versioner — 0.1.0-dev.145
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/13)
- Verifikationsbevis — Den signerede dev.145-kilde bestod den installerede KVM-prøve. Samme Linux-opstart registrerede flere vCPU’er, 128 MiB ekstra RAM, et nyt netkort og to SCSI-datadiske. Prøven afviste hotplug på en VM uden understøttelse og læste begge diskes skrivninger efter kold opstart. [Versionsbundet installationsprøve](https://github.com/skovhuus1/BBhyper/actions/runs/47758229328/job/146426423716)
- Verifikationsbevis — Debian 13 på Gamer-PC’ens KVM registrerede et VirtIO-netkort på en reserveret PCIe-port uden at ændre gæstens opstarts-id. QEMU afviste samme handling på Q35-rodbussen.
- Verifikationsbevis — Dansk desktop og engelsk mobil sendte klargøring og live-tilslutning for første og ekstra netkort til test-API’et. Browseren viste de tilknyttede VLAN efter opgaven.
- Verifikationsbevis — Installeret QEMU-vært bekræftede live-tilslutning til to VLAN med samme proces. Samme job blev bekræftet igen efter genforsøg og genstart.
- Verifikationsbevis — Gamer-PC’ens KVM-prøve tilføjede to CPU’er til en Debian-baseret Linux-gæst med samme opstarts-id. En ny VM-opstart havde samme gemte kapacitet.
- Verifikationsbevis — På gamer-pc’en registrerede samme kørende Linux-gæst to ekstra vCPU’er, 128 MiB ekstra RAM, et VirtIO-netkort og to SCSI-datadiske med uændret opstarts-id. Værten rapporterede begge diske som tilsluttet. Gæsten læste begge diskskrivninger efter en kold opstart. QEMU afviste netkortet på Q35-rodbussen. [Samlet hotplug-prøve](https://github.com/skovhuus1/BBhyper/pull/341)

**Acceptkriterier**

- Tilføj vCPU, RAM, NIC og disk til en kørende kompatibel VM. Mål ressourceændringer fra gæsten og verificér et kontrolleret afslag på en inkompatibel VM.

## 013 · Memory ballooning

Dynamisk hukommelsesstyring.

- Implementering — Implemented
- Test — Versionsbundet QEMU/KVM-test verificerede ændring via QMP og inde i samme kørende Linux-gæst samt afslag under konfigureret minimum.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, authorization
- Kompatibilitet — Gæstedriver og VirtIO-balloon
- Rolle — Infrastructure Operator
- Verificerede versioner — 0.1.0-dev.145
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/14)
- Verifikationsbevis — I dev.145 bekræftede TestNativeMemoryBalloon, at RAM kunne sænkes og hæves i samme opstart, at et mål under minimum blev afvist, og at det gemte mål blev brugt ved næste opstart. [Versionsbundet KVM-prøve](https://github.com/skovhuus1/BBhyper/actions/runs/47758229328/job/146426423716)
- Verifikationsbevis — TestNativeMemoryBalloon bekræftede 384 → 256 → 384 MiB i QMP og målte ændringen i Linux MemTotal. En ny gæsteboot brugte det gemte mål på 288 MiB. BB med WSL2, Debian 6.12.118 og QEMU 10.0.13, commit a40605c695684e6886515346e94cfcc74a2cbb30.

**Acceptkriterier**

- Sænk og hæv RAM-tildeling uden nedlukning. Kontrollér ændringen i QMP og gæsten og bekræft, at konfigureret minimums-RAM overholdes.

## 014 · NUMA

CPU-affinitet og NUMA-konfiguration.

- Implementering — Implemented
- Test — QEMU-trådens CPU-sæt blev genlæst. Alle 32.768 sider lå på NUMA-node 0. Ugyldige CPU-numre blev afvist.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, authorization
- Kompatibilitet — NUMA-vært med passende CPU-topologi og QEMU-understøttelse
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/15)
- Verifikationsbevis — GitHub Actions 49854878645. QEMU-trådens CPU-sæt blev genlæst. Alle 32.768 sider lå på NUMA-node 0. Ugyldige CPU-numre blev afvist.

**Acceptkriterier**

- Konfigurér vNUMA og pin vCPU-tråde. Kontrollér faktisk trådaffinitet og hukommelsesplacering og afvis ugyldige CPU-sæt.

## 015 · CPU compatibility

CPU-profiler til migration mellem kompatible processorer.

- Implementering — Implemented
- Test — To virtuelle kerner med forskellige CPU-flag flyttede live på qemu64-v1 og koldt efter profilændring. Manglende popcnt blev identificeret på CPU 1.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, authorization
- Kompatibilitet — Værter med kompatibel CPU-model, microcode og gæstemaskintype
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/16)
- Verifikationsbevis — TestMigrationCPUProfile afviste CPU 1 uden popcnt i lokal Go-prøve.
- Verifikationsbevis — GitHub Actions 49854878645. To virtuelle kerner med forskellige CPU-flag flyttede live på qemu64-v1 og koldt efter profilændring. Manglende popcnt blev identificeret på CPU 1.

**Acceptkriterier**

- Udrul en fælles CPU-profil på to værter. Gennemfør migration på profilen og verificér en præcis afvisning ved manglende CPU-feature.

## 016 · GPU

GPU-passthrough og vGPU på understøttet hardware.

- Implementering — In development
- Test — Bochs og Linux mdpy bestod framebuffer-læsning og skrivning i virtuelle gæster med separate brugere. Andre brugere og den tidligere ejer efter frigivelse blev afvist. Test med fysisk GPU og leverandørprofil mangler.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, authorization, compatible-GPU, vendor-drivers
- Kompatibilitet — Understøttet IOMMU, GPU, driver og eventuel vGPU-licens
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/17)
- Verifikationsbevis — GitHub Actions 49932602319. VFIO bestod skrive- og læseprøve i QEMU med emuleret Bochs-skærm. Kort uden nulstilling bindes til samme VM. Fysisk GPU og hardwarebaseret vGPU er ikke afprøvet.
- Verifikationsbevis — GitHub Actions 49933411915. Bochs via VFIO og Linux mdpy via mdev bestod skrive- og læseprøver med særskilt reservation og frigivelse i QEMU. Fysisk GPU og producenternes vGPU-profiler er ikke afprøvet.
- Verifikationsbevis — GitHub Actions 49938284622. Bochs og Linux mdpy bestod framebuffer-læsning og skrivning i virtuelle gæster med separate brugere. Andre brugere og den tidligere ejer efter frigivelse blev afvist. Test med fysisk GPU og leverandørprofil mangler.

**Acceptkriterier**

- Tildel fysisk GPU og en understøttet vGPU til testgæster. Kør en arbejdsbelastning i gæsten og bekræft isolering samt korrekt frigivelse.

## 017 · Nested virtualization

Virtualisering inde i virtuelle maskiner.

- Implementering — Implemented
- Test — Den versionerede ISO-prøve har kørt en indre KVM-gæst med CPU-virtualisering slået til og verificeret standardprofilen med skjulte flag. Kontrollen er udvidet til samtlige synlige processorer. Fysisk Intel-hardware er ikke afprøvet i denne gennemgang.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, authorization
- Kompatibilitet — KVM med eksponeret nested virtualization og kompatibel CPU
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/18)
- Verifikationsbevis — TestNativeNestedVirtualization på BB med WSL2, Debian 6.12.118 og QEMU 10.0.13 observerede begge forventede serielle markører på commit be50f924fda5f4c7593eaa1c7ad5d1f5a2a5e8f0.
- Verifikationsbevis — Kørsel 49616413281, job 152810874047, registrerede BBHYPER_NESTED_CPU_HIDDEN og BBHYPER_NESTED_KVM_EXECUTED fra den indre VM. Værten rapporterer særskilt manglende KVM, CPU-understøttelse og deaktiveret kernelmodul.

**Acceptkriterier**

- Start en VM inde i en BBHyper-VM og verificér hardwareaccelerationen. Vis den konkrete begrænsning, når nested-funktionen mangler.

## 018 · SR-IOV

Direkte adgang til understøttede virtuelle PCI-funktioner.

- Implementering — Implemented
- Test — KVM med emuleret Intel SR-IOV, IOMMU og to indlejrede Linux-gæster. Begge gæster fik 2 af 2 svar. Grupper, dobbeltreservation, frigivelse og fjernelse af VF’er blev kontrolleret. Fysisk netkort er ikke afprøvet.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, authorization, IOMMU
- Kompatibilitet — SR-IOV-kompatibel PCI-enhed, IOMMU og fungerende VF-drivere
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/19)
- Verifikationsbevis — GitHub Actions 49932602319. KVM med emuleret Intel SR-IOV, IOMMU og to indlejrede Linux-gæster. Begge gæster fik 2 af 2 svar. Grupper, dobbeltreservation, frigivelse og fjernelse af VF’er blev kontrolleret. Fysisk netkort er ikke afprøvet.

**Acceptkriterier**

- Opret og tildel to virtuelle funktioner til separate gæster. Verificér trafik, isolation, reservation og frigivelse af VF’er efter stop.

## 019 · Guest Agent

IP-adresser, gæstestatus, shutdown og filesystem freeze.

- Implementering — Implemented
- Test — Gæsteagentens IP-adresser, tilstand, kontrolleret nedlukning, filsystemfrysning, optøning og konsol uden gæstenet er afprøvet i QEMU. Planlagte backupjob med frysning er ikke omfattet.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, authorization, QEMU Guest Agent
- Kompatibilitet — Installeret QEMU Guest Agent med godkendt og tilsluttet kanal
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/20)
- Verifikationsbevis — TestGuestAgentAddressesIdentifyObservedAdapter på buildbærbaren skelnede et observeret netkort uden adresser fra en fremmed MAC. Chrome med kontrollerede management-svar viste gæsteagentens status direkte i IP-feltet og fjernede tidligere adresser efter afbrudt opslag eller svar for en anden VM.
- Verifikationsbevis — Chromium med simuleret management-API viste IPv4 og IPv6 ved matchende MAC i VM’ens netværkstabel. Prøven viste ingen netkort-IP ved en fremmed MAC eller en pauset VM og kontrollerede dansk og engelsk uden vandret rulning fra 320 til 1536 px.
- Verifikationsbevis — TestNativeGuestAgentChannel bekræftede i QEMU på buildbærbaren, at IPv4 og IPv6 knyttes til det konfigurerede MAC, og at gæsteagenten rapporterer agentversion, OS og kernel. Chromium afprøvede dansk, engelsk, mobilvisning og ældre agenters gæsteadresser uden MAC-kobling.
- Verifikationsbevis — TestNativeGuestAgentChannel afprøvede en virkelig Linux-gæst i QEMU på buildbærbaren med et isoleret netkort og uden netkort. BBHyper aflæste den statiske gæsteadresse, viste svarstatus uden netkort og fjernede den aktuelle observation, da VM’en blev sat på pause.
- Verifikationsbevis — TestVMGuestAgentRequiresHostAndVMIdentity bekræftede, at den valgte værts identitet, VM-id og klientcertifikat kræves, før en observation kan læses.
- Verifikationsbevis — TestNativeGuestAgentChannel bekræftede via QEMU, at begge gæster stoppede efter nedlukningsanmodningen. TestGuestAgentShutdownSkipsDisabledCommand bekræftede, at en deaktiveret kommando ikke sendes.
- Verifikationsbevis — TestNativeGuestFilesystemSnapshot frøs et monteret ext4-filsystem i en QEMU-gæst på buildbærbaren og tog et aktivt QCOW2-snapshot. Prøven optøede efter annullering og genoptog optøningen fra journalen efter et tvunget processtop. Snapshottet viste den tidligere tekst, og den aktive disk viste den efterfølgende skrivning.
- Verifikationsbevis — En fremmed opgave kunne ikke optø et filsystem. TestGuestFilesystemRecoveryRejectsReplacementSocket bekræftede, at genoptagelse ikke overføres til en erstattet gæsteagentsocket.
- Verifikationsbevis — På buildbærbaren stoppede systemd snapshotprøvens proces med SIGKILL. Den automatiske stopkommando optøede den samme QEMU-gæst, og efterfølgende skrivning på gæstens ext4-disk lykkedes.
- Verifikationsbevis — En disponibel, installeret BBHyper-vært med den nye compute-binær oprettede snapshotet gennem den faste systemd-tjeneste. Gæsten skrev igen, efter at værtskommandoen bekræftede snapshotet.
- Verifikationsbevis — Job 152843580436 på 1d35c12 bestod TestNativeGuestAgentChannel med og uden netkort. Gæsten leverede IPv4 og IPv6, skjulte adresser under pause, skrev til seriel konsol uden net og lukkede kontrolleret. TestNativeGuestFilesystemSnapshot verificerede skrivning efter udløb, annullering og afbrudt worker.

**Acceptkriterier**

- Vis gæstens IP og status, aktiver kontrolleret shutdown og afprøv filesystem freeze og thaw med timeout. Bekræft, at VM-konsollen fungerer uden gæstenet.

## 020 · Startup order

Automatisk opstarts- og nedlukningsrækkefølge.

- Implementering — Implemented
- Test — Afhængig opstart og omvendt nedlukning er verificeret på installeret KVM. Linux-testene dækker timeout og cykler.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, authorization
- Kompatibilitet — Definerede VM-afhængigheder og tilgængelige lokale værtsservices
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/21)
- Verifikationsbevis — Kørsel 49590121166 på 5635d37 bekræftede BBHYPER_VM_DEPENDENCY_ORDER_OK og BBHYPER_VM_AUTOSTART_REBOOT_OK efter genstart. Prøven kontrollerede tre tidsstempler og nedlukning i modsat rækkefølge. Kørsel 49590120994 omfattede TestOrderedVMStartupAndShutdown og TestEditVMStartDependenciesRejectsCyclesAndMissingGuests.

**Acceptkriterier**

- Gennemfør kontrolleret opstart og nedlukning af tre afhængige gæster. Genstart værten og verificér rækkefølge, timeouts og afvisning af cykler.

## 021 · ZFS

Lokal storage med checksums, komprimering og redundans.

- Implementering — Implemented
- Test — Verificeret med OpenZFS-spejl, cacheimport, komprimering, snapshot og reparation af en korrumperet spejlblok. En offline ISO-installation med OpenZFS oprettede et spejl, genimporterede samme pulje efter genstart og bekræftede særskilte værts-id'er på separat installerede roller.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, jobs
- Kompatibilitet — OpenZFS og kompatibel redundant diskopsætning
- Rolle — Storage Administrator
- Verificerede versioner — 0.1.0-dev.98
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/22)
- Verifikationsbevis — CI 47031894105 afprøvede oprettelse og cacheimport af et OpenZFS-spejl, komprimering og data fra et snapshot. Scrub fandt og reparerede en korrumperet blok og bekræftede de reparerede bytes.
- Verifikationsbevis — Den versionsbundne ISO-prøve i 47032343590 bestod for commit 1dc1c129d0644dfc57002445a19c6dec9a8bd1fb. Den signerede dev.97 til dev.98-opdatering blev installeret og verificeret på en disponibel Debian-systemrod.
- Verifikationsbevis — Agentens mTLS-prøve bevarede puljens GUID og kapacitet og afprøvede en gyldig ældre agentbesked uden ZFS-felt.
- Verifikationsbevis — CI 47671027964 installerede den signerede Debian-standardprofil med BBHypers offlineværktøj. Installationen leverede zpool og et OpenZFS-modul til 6.12.118+deb13-amd64 og bekræftede, at den nye kernel kræver en genstart.
- Verifikationsbevis — CI 47679359347 installerede og genstartede alle fire værtsroller offline. Alt-i-én-værten oprettede et OpenZFS-spejl med et komprimeret datasæt og genimporterede samme pulje-GUID. Prøven bekræftede forskellige OpenZFS-værts-id'er og RAID 1-opstart med hvert systemmedlem via BIOS og UEFI i QEMU.
- Verifikationsbevis — Chrome-prøven mod et isoleret API-fixture viste pulje-GUID og kapacitet, bevarede ukendt kapacitet for en fejlramt pulje, skiftede sundhed til ukendt ved forældet værtskontakt og verificerede værtsfilter, dansk og engelsk samt skjult navigation for en rolle uden inventaradgang.
- Verifikationsbevis — Den monterede OpenZFS-prøve i en isoleret KVM-vært på Gamer-PC’en aflæste et administreret volumen med et snapshot, en afhængig klon, slettebeskyttelse og et bogmærke. Samme volumen rapporterede nul afhængigheder efter oprydning. Chrome med simuleret API knyttede oplysningerne til den valgte systemdisk.

**Acceptkriterier**

- Opret et testpool, brug komprimering og snapshots, detektér korrupte data under scrub og kontrollér gendannelse på redundant lager.

## 022 · Ceph

Distribueret storage med redundans.

- Implementering — Implemented
- Test — En KVM-gæst skrev til RBD før, under og efter tab af én af tre virtuelle OSD’er. Kontrol af klynge-id, fejlmelding, genopretning til active+clean og læsning af gemte data efter genmontering bestod på en isoleret runner.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, jobs, Ceph
- Kompatibilitet — Ceph-klynge med quorum, tilstrækkelig redundans og kompatibel RBD-klient
- Rolle — Storage Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/23)
- Verifikationsbevis — GitHub Actions 49927227590. En KVM-gæst skrev til RBD før, under og efter tab af én af tre virtuelle OSD’er. Kontrol af klynge-id, fejlmelding, genopretning til active+clean og læsning af gemte data efter genmontering bestod på en isoleret runner.

**Acceptkriterier**

- Skriv og læs en VM-disk via RBD. Afbryd en lagerkomponent og verificér gæstens adgang, helbredsmelding og efterfølgende rebalancering.

## 023 · NAS og SAN

NFS, SMB, iSCSI og Fibre Channel.

- Implementering — Implemented
- Test — NFS og SMB bestod i 49922686891, iSCSI i 49925162685. Virtuel Fibre Channel over FCoE mellem to isolerede Linux-porte bekræftede plads, skrivning, utilgængelighed og genlæsning efter genopkobling.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, jobs
- Kompatibilitet — Godkendt NFS-, SMB-, iSCSI- og Fibre Channel-server eller udstyr
- Rolle — Storage Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/24)
- Verifikationsbevis — GitHub Actions 49922139383. På virtuelle Linux-værter registrerede både NFS og krypteret SMB afmontering og genforbindelse med skrive- og læseprøve. Den efterfølgende metadataprøve krævede en ren mappe. SAN mangler særskilt prøve.
- Verifikationsbevis — GitHub Actions 49922686891. NFS og SMB bestod registrering, kapacitet, synkroniseret skrivning, læsning og genopkobling. iSCSI- og FC-status kontrolleres i sysfs. Test af Fibre Channel udestår.
- Verifikationsbevis — GitHub Actions 49925162685. NFS og SMB bestod i 49922686891. Virtuelt iSCSI-mål med kapacitetskontrol, varig skrivning, afbrydelse og genopkobling bestod. Fibre Channel kræver stadig udstyr eller et virtuelt fabric.
- Verifikationsbevis — GitHub Actions 49933411849. NFS og SMB bestod i 49922686891, iSCSI i 49925162685. Virtuel Fibre Channel over FCoE mellem to isolerede Linux-porte bekræftede plads, skrivning, utilgængelighed og genlæsning efter genopkobling.

**Acceptkriterier**

- Registrér hver protokol med det relevante udstyr. Kontrollér læse-/skriveadgang, tilgængelig plads og fejlvisning efter afbrudt forbindelse.

## 024 · Thin provisioning

Dynamisk fysisk allokering.

- Implementering — Implemented
- Test — Verificeret for lokal QCOW2 med KVM, Linux-gæst, ext4 og det offlineinstallerede Debian 13-appliance. Fysisk pladsfrigivelse afhænger af filsystemets målte understøttelse.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, jobs
- Kompatibilitet — Tyndt provisioneret LVM-, QCOW2-, RBD- eller anden valideret backend
- Rolle — Storage Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/25)
- Verifikationsbevis — KVM-prøven i GitHub-kørsel 46795303541 for commit 68eb712 startede en Linux-gæst på en tynd systemdisk. Efter 9 MiB skrivning og 8 MiB discard faldt filsystemets fysiske allokering. Gæsten læste det bevarede datamønster tilbage.
- Verifikationsbevis — Samme kørsel bootede det offlineinstallerede appliance. En tmpfs på 128 KiB gav vm_disk_capacity gennem det installerede HTTPS-API. Samme VM startede efter genopretning af lageret, og inventaret rapporterede 1 GiB logisk kapacitet, fysisk allokering og aktiv discard.
- Verifikationsbevis — På en isoleret Debian 13-vært oprettede diskprovisioneringen et image på 1 GiB med 8 MiB ledig plads. Imaget optog 200.704 byte. Prøven med 128 KiB ledig plads afviste oprettelsen og bevarede en eksisterende fil.
- Verifikationsbevis — En Chrome-prøve med BBHypers webpanel, det migrerede databaseskema og en testagent viste kapacitet, fysisk lagerforbrug og TRIM-status fra HTTPS-inventaret.
- Verifikationsbevis — På Gamer-PC’ens isolerede KVM-installation rapporterede agentprøven kapacitet og fri plads fra den særskilte VM-mappe. OpenZFS-målingen stemte med de aflæste værdier for roddatasættet under en kvote. Chrome med simuleret API viste logisk tildeling, observeret allokering og 116 procent tildeling på det valgte lager. To lagre med samme navn viste hver deres data på dansk desktop og engelsk mobil.

**Acceptkriterier**

- Opret en tynd disk og skriv en kendt datamængde. Sammenlign fysisk og logisk plads, og test kapacitetsafslag samt discard på backenden.

## 025 · Storage policies

Krav til redundans, ydelse og placering pr. VM.

- Implementering — Implemented
- Test — Verificeret med navngivne OpenZFS-politikker ved oprettelse, tilknytning til eksisterende VM’er og diskudvidelse.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, jobs
- Kompatibilitet — Storage med kendt redundans, ydelse og placeringsstatus
- Rolle — Storage Administrator
- Verificerede versioner — 0.1.0-dev.100
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/26)
- Verifikationsbevis — Chrome-prøven med et isoleret API placerede to VM-opgaver på forskellige puljer og dokumenterede afvisning, når 4 GiB af puljen skulle forblive ledig.
- Verifikationsbevis — Chrome-prøven på en eksisterende VM deaktiverede et krav om tre diskfejl på et tovejs spejl, gemte revision 3 og fjernede derefter tilknytningen.
- Verifikationsbevis — PostgreSQL 17 på buildbærbaren afviste en uforenelig politik på en eksisterende VM og bevarede puljen og politikrevisionen ved genafsendelse efter arkivering.
- Verifikationsbevis — CI 47047368864 afviste onlineudvidelse, når den ville bruge den krævede reserve. En mindre udvidelse bevarede diskens data gennem backup, gendannelse og OVA-import.

**Acceptkriterier**

- Tildel VM’er to forskellige politikker. Verificér korrekt placering og blokering, når en destination bryder krav til redundans eller kapacitet.

## 026 · I/O limits

Begræns IOPS og throughput pr. disk.

- Implementering — Implemented
- Test — Verificeret for understøttede lokale QCOW2-systemdiske med Linux, KVM, installeret Debian 13-appliance og BBHypers HTTPS-API.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, jobs
- Kompatibilitet — Backend understøtter den valgte QEMU- eller lagerbaserede throttle
- Rolle — Storage Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/27)
- Verifikationsbevis — KVM-prøven i GitHub-kørsel 46791730971 med commit db4a638 målte læse- og skrivehastighed samt IOPS fra en kørende Linux-gæst med direkte blok-I/O. Den ændrede grænserne og fjernede dem under drift og målte de gemte grænser efter en ny opstart.
- Verifikationsbevis — Den samme kørsel installerede appliance offline. HTTPS-API og opgavekø gemte og genbrugte ændringen, bekræftede uændret QEMU-proces ved ændring under drift, konfigurerede nye grænser i stoppet tilstand og startede VM'en med de gemte grænser.
- Verifikationsbevis — Chrome-prøven med BBHypers webpanel, det migrerede databaseskema og en testagent afprøvede lageradministratorens rettighed, HTTP 403 for læserollen, HTTP 400 for ugyldige værdier, HTTP 409 for en konkurrerende VM-opgave og genoptagelse med samme opgave-id.

**Acceptkriterier**

- Kør reproducerbare disk-I/O-tests. Mål IOPS og throughput før og efter grænser for læsning og skrivning og ændr grænsen under drift.

## 027 · Physical disk inventory

Model, serienummer, placering og SMART-status.

- Implementering — Implemented
- Test — Diskidentitet, placering, SMART og målt aktivitet er efterprøvet i separate virtuelle værter. Fysisk inventarsammenligning af enkeltstående diske, RAID-medlemmer og kabinetpladser udestår.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, jobs
- Kompatibilitet — OS- og hardwareadgang til SMART, diskslots og bloktællere
- Rolle — Storage Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/28)
- Verifikationsbevis — smartctl 7.4 rapporterede model og serienummer og et bestået SMART-resultat for SATA- og NVMe-testdiskene. Linux-agentens test afviste at udlede SMART fra standby, kommunikationsfejl eller ufuldstændig JSON.
- Verifikationsbevis — En Debian 13-vært rapporterede to SATA-diske i et Linux RAID1-array, en NVMe-enhed og en VirtIO-disk via mTLS. PostgreSQL og webpanelet viste de rapporterede værdier. Ved afbrudt kontakt beholdt panelet diskidentiteten og viste SMART som ukendt.
- Verifikationsbevis — Chrome og HTTPS-API'et gav Storage Administrator adgang til diskoversigten og afviste den for Read Only.
- Verifikationsbevis — En disponibel KVM-vært på Gamer-PC’en importerede en ext4-partition og rapporterede både partition og fysisk disk. Agenten registrerede direkte læsning og skrivning på partitionen, viste lageret som utilgængeligt efter afmontering og skiftede måleseriens identitet efter genmontering.
- Verifikationsbevis — KVM-prøven viste, at det registrerede ext4-lager og VM-lagervælgeren rapporterede samme placerings-id før og efter genmontering. PostgreSQL bevarede den kendte placering under afmontering, men afviste at overføre den til et nyt montagenavn.
- Verifikationsbevis — Go-prøven læste optagne blokke fra en sparsom testfil med QCOW2-header og afviste filen efter ændring af diskidentiteten. Chrome viste adskilte disklister for to enslydende lagre og åbnede den valgte datadisk og dens liveflyttehandling med simulerede API-svar.
- Verifikationsbevis — GitHub Actions 49806596438 bestod Go-prøverne med kontrol af enhedssekvens efter SMART og identitet ved udskiftning af serienummer på samme controllerplads. Ingen fysiske diske er udskiftet.
- Verifikationsbevis — GitHub Actions 49844008517, job 153584928903, sammenlignede fire emulerede NVMe-diske på to selvstændige Linux-kerner med serienumre, PCI-placering, SMART og MD-medlemskab. PostgreSQL matchede målt skriveaktivitet for IOPS, byte pr. sekund og svartid og afviste rater over et skift af kilde. Job 153487856511 afprøvede separat monterede diske, gendannelse og gentilslutning.
- Verifikationsbevis — GitHub Actions 49845330896, job 153589638635, afprøvede separat monteret systemdisk og datadisk. Start med frakoblet systemlager blev afvist, VM’en forblev stoppet, og begge kontrolsummer og systemdiskens identitet var uændrede efter genmontering. Målinger og diskidentitet på to separate virtuelle værter er dokumenteret i job 153584928903.

**Acceptkriterier**

- Sammenlign model, serienummer, placering og SMART med fysisk inventar for enkeltstående og RAID-tilknyttede diske. Sammenlign VM-diskes og ISO-lagerets viste placering med værtens aktive enheder. Vælg to særskilte monterede lagre til en systemdisk og en datadisk. Kontrollér placering og indhold efter genstart, og prøv VM-opstart med systemdiskens lager frakoblet. Importér et eksisterende ext4- eller XFS-filsystem med kendt indhold, og kontrollér UUID og filernes kontrolsummer efter genstart. Efterlign en dubleret UUID eller en partition monteret af en anden tjeneste og kontrollér, at den ikke kan importeres. Kontrollér IOPS, gennemstrømning og svartid ved målt diskaktivitet. Vis ukendte værdier ved manglende adgang og afvis rater hen over en udskiftning.

## 028 · Multipath

Administration og overvågning af SAN-forbindelser.

- Implementering — Implemented
- Test — Værtsagentens mTLS, native Linux-failover, PostgreSQL-job og webflow er verificeret med disponible SAN-stier.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, jobs, SAN, multipath
- Kompatibilitet — Understøttede SAN-paths og Linux device-mapper multipath
- Rolle — Storage Administrator
- Verificerede versioner — 0.1.0-dev.102
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/29)
- Verifikationsbevis — GitHub-kørsel 47066247231 kontrollerede frakobling, genaktivering, den sidste brugbare sti og fortsat direkte læsning og skrivning gennem den tilbageværende sti på én LUN.
- Verifikationsbevis — PostgreSQL afprøvede køen og genoptagelse af samme job. Chrome afprøvede lagerpanelets handlinger og status med et isoleret API.

**Acceptkriterier**

- Registrér mindst to stier til samme LUN. Fjern en sti under I/O, bekræft fejlhåndtering og kontrollér, at LUN’en kun registreres én gang.

## 029 · Storage balancing

Automatisk placering og flytning efter politikker og kapacitet.

- Implementering — Implemented
- Test — Automatisk køsætning og datavalideret flytning af stoppede VM’er mellem administrerede OpenZFS-puljer på samme vært er verificeret samlet.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, jobs
- Kompatibilitet — Flere kompatible puljer med målbar kapacitet og dataflytning
- Rolle — Storage Administrator
- Verificerede versioner — 0.1.0-dev.103
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/30)
- Verifikationsbevis — Native OpenZFS- og QEMU-prøve i GitHub-kørsel 47054946004 afprøvede kapacitetspause, en beskyttet kilde, snapshot-GUID ved frigivelse af kilden og gæsteopstart fra målvolumenet.
- Verifikationsbevis — PostgreSQL 17 på buildbærbaren afviste puljer med forkert redundans eller for lidt plads, fastholdt den tildelte politikrevision og genoptog samme opgave efter både lokal pause og værtspause.
- Verifikationsbevis — Chrome-prøven med et isoleret API viste automatisk puljevalg, pause og en kvittering efter genoptagelse fra VM’ens højrekliksmenu.
- Verifikationsbevis — PostgreSQL 17 afprøvede opt-in, kapacitetsgrænsen for den tildelte politikrevision, samtidige planlæggere, pause og genoptagelse samt bortfald af adgang før flytning.
- Verifikationsbevis — GitHub-kørsel 47064414619 satte automatisk en native diskflytning på pause og genoptog samme job gennem systemd. Snapshot-GUID og diskbytes stemte efter flytningen, og kildepladsen blev frigivet.

**Acceptkriterier**

- Fyld en pulje til politikgrænsen. Kontrollér placering og kontrolleret migration med datavalidering samt pause ved manglende redundant plads.

## 030 · Disk resize

Udvidelse af virtuelle diske under drift, hvor understøttet.

- Implementering — Implemented
- Test — Udvidelse af lokale, selvstændige QCOW2-system- og datadiske er verificeret med QEMU og KVM. En Linux-gæst skrev i det udvidede område på sin datadisk og læste dataene efter genstart. Den samme diskudvidelse kan genoptages fra opgavekøen efter en afbrydelse.
- Afhængigheder — BBHyper Node Agent, inventory, capability-discovery, jobs
- Kompatibilitet — Gæstedisk, diskformat, hypervisor og lager understøtter udvidelse
- Rolle — Storage Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/31)
- Verifikationsbevis — Agentens Go-prøve efterligner en mistet kvittering fra QEMU. Samme opgave genoptages med den allerede observerede kapacitet, og genbrug af opgave-id med en anden størrelse afvises.
- Verifikationsbevis — En Linux-gæst i QEMU med TCG observerede en udvidelse fra 1 til 2 GiB via QMP uden genstart. Gæsten læste sine data tilbage fra den oprindelige disk og læste også en ny skrivning tilbage fra det udvidede område.
- Verifikationsbevis — GitHub-kørsel 46784926043 med commit f6a1d17 bekræftede samme kapacitet og bevarede data fra en Linux-gæst i KVM. Prøven afviste en disksti uden for den forventede VM-konfiguration og forsøg på at gøre disken mindre. Det offlineinstallerede appliance gennemførte udvidelse gennem HTTPS, opgavekø og værtsagent og genbrugte det afsluttede opgave-id.
- Verifikationsbevis — En Chrome-prøve med HTTPS, migrationsskema og testagent bekræftede lageradministratorens rettighed, afslag til brugeren med læseadgang, blokering af en konkurrerende opgave og genoptagelse med samme opgave-id.
- Verifikationsbevis — På Gamer-PC’en udvidede TestNativeMountedVMDiskMoves datadisken fra 1 til 2 GiB under drift efter en lagerflytning. QEMU beholdt proces og SCSI-plads. Prøven afviste udvidelse med et internt snapshot og genoptog en stoppet udvidelse til 3 GiB efter en afbrudt konfigurationsopdatering. Systemdiskens kapacitet blev bevaret.
- Verifikationsbevis — TestNativeVMDataDiskHotplug på Gamer-PC’en skrev i datadiskens nye område i den kørende Linux-gæst og læste de samme data efter kold genstart. Chrome afprøvede valg af den enkelte datadisk på dansk desktop og engelsk mobil. PostgreSQL 17 afprøvede værtens understøttelse og opgavekøens disk-id.
- Verifikationsbevis — På en isoleret dev.158-vært med den nye compute-kode tvang TestNativeMountedVMDiskMoves QEMU til at efterlade ugyldige ændringskort. Datadisken voksede både stoppet og under drift, og systemdisken voksede under drift. En fremmed ugyldig bitmap blokerede udvidelsen, et gyldigt fremmed kort blev bevaret, og datadiskens næste backup læste den fuldt, mens systemdisken fortsatte inkrementelt.

**Acceptkriterier**

- Udvid en testdisk på en kørende VM. Verificér ny kapacitet og bevarede data fra gæsten samt afvisning af en ikke-understøttet udvidelse. Kontrollér, at udvidelse efter et tvunget stop bevarer gyldige ændringskort, at næste backup kan læse den udvidede disk fuldt, og at et ugyldigt kort fra et andet værktøj spærrer udvidelsen.

## 031 · Distributed Virtual Switch

Central administration af virtuelle switches, uplinks og portgrupper.

- Implementering — Implemented
- Test — Bestået på to isolerede KVM-miljøer med virtuelle uplinks
- Afhængigheder — BBHyper Node Agent, inventory, network-validation, authorization
- Kompatibilitet — Open vSwitch på kompatible noder og tilgængelige uplinks
- Rolle — Network Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/32)
- Verifikationsbevis — CI 46553399088 verificerede trafik på samme vært, fjernelse af TAP ved stop og gendannelse af switchport efter VM-genstart.
- Verifikationsbevis — CI 46554611424 verificerede forhåndsvisning, gentaget oprettelse og afvisning af en modstridende lokal portgruppedefinition.
- Verifikationsbevis — CI 46554611352 oprettede en portgruppe over HTTPS på en offline-installeret vært og valgte den i en katalogbaseret KVM-gæst.
- Verifikationsbevis — CI 46556754130 verificerede omdøbning under drift, beskyttelse af VM-referencer og switchporte samt afvisning af ældre VM-anmodninger ved genbrug af et VLAN.
- Verifikationsbevis — CI 47674987291 verificerede i en Linux-vært med Open vSwitch og KVM, at agenten genkender den oprindelige fælles portgruppe, afviser et andet opgave-id med samme VLAN og navn og bevarer den eksisterende adfærd for lokale portgrupper.
- Verifikationsbevis — CI 47679309514 verificerede en begrænset Open vSwitch-trunk via et disponibelt veth-par, gæstetrafik på det tilladte VLAN og bekræftet frakobling. Den almindelige forhåndsvisning afviste det virtuelle interface som fysisk port.
- Verifikationsbevis — Open vSwitch-trinnet i CI 47683578655 aktiverede en oprindeligt slukket, disponibel port. Den tilladte VLAN-trafik kom igennem både efter første aktivering og efter at linket var sænket og aktiveret igen.
- Verifikationsbevis — ISO-prøven i CI 47684583148 afprøvede en separat virtio-Ethernet-port via HTTPS. Agentgenstart lod den beskyttede port med værts-IP være slukket. Efter fjernelse af adressen gendannede næste agentopstart den godkendte VLAN-trunk.
- Verifikationsbevis — Chrome med simuleret management-API kontrollerede beskyttede porte, forhåndsvisning af tilslutning og frakobling samt genafsendelse med samme identitet. Prøverne dækkede dansk desktop, engelsk mobil ved 320 px og skrivebeskyttet visning.
- Verifikationsbevis — Chromium med simuleret management-API forhåndsviste og godkendte en fælles portgruppe på dansk desktop og engelsk mobil. Jobvisningen viste delvis bekræftelse og efter genoptagelse bekræftelse på begge værter.
- Verifikationsbevis — Chromium på BB i CI 47529502180 tilsluttede en portgruppe fra VM’ens netværksfane på dansk desktop og frakoblede den på engelsk mobil. Værtens simulerede API modtog den valgte generation og VM-revision. Genafsendelse brugte samme opgave-id.
- Verifikationsbevis — Chromium på BB med produktionsbuild fra f1204a6 viste det første netværksvalg direkte i fanen på dansk og engelsk ved 390 og 1440 px. Et tastaturvalg sendte den valgte portgruppegeneration til det simulerede API, mens annullering nulstillede vælgeren uden at sende en ændring.
- Verifikationsbevis — Chrome med simuleret management-API åbnede portgrupper på den rigtige vært, oprettede en gruppe, vendte tilbage til samme VM og tilsluttede gruppen med korrekt generation og VM-revision. Prøven kørte på dansk og engelsk ved 390 og 1440 px og dækkede tastaturbetjening samt beskeder ved kørsels- og rettighedsblokering.
- Verifikationsbevis — Chrome fulgte netværksopgaven på samme VM-fane ved genforsøg, gemt ændring og afvisning. Prøven åbnede også opgavedetaljerne særskilt og vendte tilbage til fanen. Management-API’et var simuleret.
- Verifikationsbevis — Chrome med simuleret management-API afprøvede dansk desktop ved 1440 px og engelsk mobil ved 390 px. Det primære netværk kunne tilknyttes en ny portgruppe på samme VLAN efter et aktivt valg. Et ændret portgruppevalg for et ekstra netkort blokerede indsendelse, indtil brugeren valgte igen.
- Verifikationsbevis — Chrome med simuleret management-API klargjorde den rigtige værts portgruppe under VM-drift og bekræftede, at tilslutningen forblev låst. Prøven dækkede dansk desktop, engelsk mobil og en afsendelseskvittering uden opgavelæseadgang.
- Verifikationsbevis — Chrome med simuleret API viste netværksfeltet i VM-oprettelsen på dansk og engelsk ved 320, 390 og 1440 px. Valg med tastatur sendte den aktuelle portgruppegeneration, mens skift til en vært uden portgrupper bevarede VM-navn og vCPU og sendte ingen portgruppe.
- Verifikationsbevis — En lokal Chrome-prøve på 7089180 viste oprettelse, omdøbning og fjernelse i jobhistorikken. PGlite gemte den valgte portgruppes identitet i VM-opgaven.
- Verifikationsbevis — En lokal Chrome-prøve på a8a653c afprøvede styring af to HTTPS-testagenter, herunder modstridende opgaver, rollback og genoptagelse fra panelet.
- Verifikationsbevis — Chromium på BB afprøvede tastaturbetjening af netværksfanerne, bevarede en portgruppekladde ved faneskift og åbnede de rigtige uplinks på to simulerede værter. Prøven kørte på dansk desktop og engelsk mobil.
- Verifikationsbevis — Chromium på BB viste en eksisterende port og tilbød kun den ledige port ved tilføjelse. Dansk desktop og engelsk mobil forhåndsviste og godkendte VLAN-tilknytningen og viste begge bekræftede porte efter tilbagevenden fra opgaven. Management-API’et var simuleret.
- Verifikationsbevis — På gamer-pc’en skiftede en installeret, disponibel KVM-vært en dedikeret virtio-port fra trunk til standard-LAN. Inventaret beholdt LAN-valget ved tab af link, og porten kunne genaktiveres og frakobles. Værtens separate standardrute var identisk før og efter.
- Verifikationsbevis — Forhåndsvisningen af fælles LAN læste port, MAC, IP og gateway på to installerede KVM-værter med ét netkort, en med DHCP og en med fast IPv4. Den afviste en ukendt portgruppe og en konfigureret gateway, som ikke svarede til den aktive rute. Konfigurationsfiler, rute og OVS-porte var ens før og efter forhåndsvisningen.
- Verifikationsbevis — Den lokale aktivering af fælles LAN bevarede værtens managementadresse og MAC, mens en separat klient fik en anden DHCP-adresse fra testens router. To installerede KVM-værter afprøvede henholdsvis DHCP og fast IPv4. Værtens netværk overlevede en bekræftet genstart. Manuel gendannelse, genstart med uafsluttet aktivering og watchdog efter udløb gendannede den oprindelige ifupdown-profil.
- Verifikationsbevis — På Gamer-PC aktiverede og bekræftede det installerede webpanels HTTPS-API fælles LAN på en vært med ét virtio-netkort. Standardportgruppen blev straks synlig i inventaret. Maskinen, der blev oprettet fra det almindelige VM-API på portgruppen, fik 192.0.2.16 fra QEMU-testens router. Værten beholdt 192.0.2.15, sin MAC og gateway.
- Verifikationsbevis — GitHub Actions 49639708661 bekræftede samme portgruppeidentitet på to switche og VM-trafik på VLAN 203 med isolation fra VLAN 204 før og efter genstart af begge ovs-vswitchd-processer. Trunkprøven brugte virtuelle veth-porte.

**Acceptkriterier**

- Konfigurér en switch og portgruppe på to værter. Kør VM-trafik gennem de rigtige uplinks og verificér konsistent konfiguration efter en genstart.

## 032 · SDN

VLAN, VXLAN og EVPN.

- Implementering — Implemented
- Test — VLAN, VXLAN og EVPN bestod i virtuelle netværk. NAT leverede DHCP, DNS og HTTPS før og efter genstart og var isoleret fra en anden portgruppe. FRR og adgangsporte administreres på gatewayen.
- Afhængigheder — BBHyper Node Agent, inventory, network-validation, authorization, SDN
- Kompatibilitet — OVS og FRRouting med kompatibelt undernet, VTEP og EVPN
- Rolle — Network Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/33)
- Verifikationsbevis — CI 46553399088 viste to Linux-gæster med trafik på VLAN 203 og isolation mod en gæst på VLAN 204 før og efter genstart.
- Verifikationsbevis — CI 46558039442 viste gæstetrafik over VXLAN mellem to Linux-netværksmiljøer med dedikerede OVS-dæmoner, VNI-isolation, persistering og rollback.
- Verifikationsbevis — CI 46558516680 leverede tre 1500-byte IP-pakker til en KVM-gæst via en IPv6-tunnel og afviste både en for lav rute-MTU og modstridende tunnelparametre.
- Verifikationsbevis — GitHub Actions 49648344924 afprøvede separat VLAN og VXLAN i KVM. I 49653854940 udvekslede to FRR-instanser type 2- og type 3-ruter med dynamiske fjernadresser. Ping virkede begge veje på VNI 7020, mens VNI 7030 forblev isoleret. Nedtagning blev afvist med en tilsluttet adgangsport og lykkedes efter frakobling.
- Verifikationsbevis — GitHub Actions 49870321012. VLAN, VXLAN og EVPN bestod i virtuelle netværk. NAT leverede DHCP, DNS og HTTPS før og efter genstart og var isoleret fra en anden portgruppe. FRR og adgangsporte administreres på gatewayen.

**Acceptkriterier**

- Demonstrér VLAN-adskillelse og VXLAN-forbindelse mellem værter. Bekræft korrekte EVPN-ruter samt isolation mellem testsystemer.

## 033 · Firewall

Firewall pr. VM, container, host og cluster.

- Implementering — Implemented
- Test — Afprøvet med nftables på VM, Docker-container og værtsport samt en fælles klyngefil på to isolerede Linux-værter. Aktivering sker pr. vært via CLI. Regler skal genanvendes ved genskabelse af porte.
- Afhængigheder — BBHyper Node Agent, inventory, network-validation, authorization
- Kompatibilitet — Kontrollerede firewall- og dataplanregler til alle fire ressourceomfang
- Rolle — Network Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/34)
- Verifikationsbevis — Chromium med simuleret management-API åbnede aktiv politik i netværkstabellen, viste reglen og indsendte en ny IPv4- og IPv6-kildeliste med en TCP-regel og VM-konfigurationens revision. Redigeringen var skjult ved ren læseadgang.
- Verifikationsbevis — TestEditVMAdditionalAdapterTrafficControls gemte en selvstændig politik for det valgte netkort og afviste et netkort, som manglede. Chromium med simuleret API sendte en politik for VIF #1 fra dansk desktop og engelsk mobil med netværkstilladelse.
- Verifikationsbevis — GitHub Actions 49656631944, trin 5 og 6 i guest-vlan, kontrollerede trafik og tællere på Docker-veth og isolerede værtsporte samt prioritet mellem fælles regler, værtsregler og portregler. På Open vSwitch blev en manglende port afvist og det aktive trafikfilter bevaret efter en afvist nft-transaktion. Kørsel 49655906601 bestod også den samlede netværksprøve.

**Acceptkriterier**

- Anvend forskellige regler på VM, container, vært og klynge. Verificér godkendt og afvist trafik, prioritetsregler og rollback ved fejlet aktivering.

## 034 · Bonding

Active-backup og LACP.

- Implementering — Implemented
- Test — Ved virtuelt kabelbrud fik active-backup 100/100 svar og LACP 99/100. Begge porte genindtrådte.
- Afhængigheder — BBHyper Node Agent, inventory, network-validation, authorization
- Kompatibilitet — To egnede fysiske interfaces og LACP-kompatibel switch
- Rolle — Network Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/35)
- Verifikationsbevis — GitHub Actions 49856214212. Ved virtuelt kabelbrud fik active-backup 100/100 svar og LACP 99/100. Begge porte genindtrådte.

**Acceptkriterier**

- Afprøv active-backup og LACP. Afbryd et kabel under belastning, mål tjenestekontinuitet og kontrollér genindtræden af forbindelsen.

## 035 · Dedicated networks

Separate management-, storage-, migrations- og backupnetværk.

- Implementering — Implemented
- Test — HTTPS-kald til inventar, replika, flytning og backup ramte 10.1.0.2, 10.2.0.2, 10.3.0.2 og 10.4.0.2 på hver sit VLAN i to Linux-netværksnavnerum. TLS-navnet blev bevaret.
- Afhængigheder — BBHyper Node Agent, inventory, network-validation, authorization
- Kompatibilitet — Adskilte interfaces, VLAN eller VRF med dokumenteret routing
- Rolle — Network Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/36)
- Verifikationsbevis — GitHub Actions 49856214212. Fire VLAN med separate net og målt trafik på hver tjenesteadresse i Linux-netværksnavnerum. Tjenester skal bruge den tildelte adresse.
- Verifikationsbevis — GitHub Actions 49859722212. HTTPS-kald til inventar, replika, flytning og backup ramte 10.1.0.2, 10.2.0.2, 10.3.0.2 og 10.4.0.2 på hver sit VLAN i to Linux-netværksnavnerum. TLS-navnet blev bevaret.

**Acceptkriterier**

- Konfigurér management-, lager-, migration- og backupnet. Bekræft med trafikmålinger, at hver arbejdsbelastning bruger det tildelte net.

## 036 · IPAM og DHCP

Subnet, puljer og reservationer.

- Implementering — Implemented
- Test — Bestået for undernet, adressepuljer og statiske reservationer på isoleret IPv4. Den lokale internetdeling har separat DHCP og DNS. IPv6 og administration af eksterne DHCP-servere er ikke omfattet.
- Afhængigheder — BBHyper Node Agent, inventory, network-validation, authorization
- Kompatibilitet — Understøttet DHCP-tjeneste og isoleret IPv4- eller IPv6-netværk
- Rolle — Network Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/37)
- Verifikationsbevis — En ny offlineinstalleret BBHyper-vært i QEMU på BB kørte NAT-tjenesten med ét virtuelt Ethernet-kort som uplink. Et separat Linux-netværksnamespace på gæsteswitchen fik IPv4 via DHCP, slog et offentligt navn op og hentede indhold over certifikatverificeret HTTPS. Værtens standardrute og NAT-gruppens generation blev bevaret efter genstart af tjenesten.
- Verifikationsbevis — På den installerede vært oprettede og startede BBHypers compute-CLI en softwareemuleret Linux-VM med NAT-portgruppen. Gæsten modtog 172.30.254.15 via DHCP og hentede en offentlig side via DNS og certifikatverificeret HTTPS. Værtens standardrute forblev den samme.
- Verifikationsbevis — På gamer-pc’en kørte dev.151 en Linux-gæst med QMP-bekræftet KVM-acceleration i et disponibelt Linux-netværksnamespace med Open vSwitch og ét uplink. Gæsten på NAT-portgruppen fik IPv4, gateway og DNS gennem DHCP og hentede indhold fra Debian over certifikatverificeret HTTPS. Gæsten på et andet VLAN fik ingen lease fra NAT. Efter genstart af gatewaytjenesten fungerede HTTPS igen, og standardrute og TCP-lyttere var uændrede.
- Verifikationsbevis — På en opgraderet dev.154-testvært aktiverede BBHypers compute-kommando internetdeling efter installation af Debians slirp4netns. Værten rapporterede NAT-portgruppen i management-inventaret. En isoleret klient fik IPv4, gateway og DNS via DHCP, hentede en side med certifikatverificeret HTTPS og efterlod værtens standardrute uændret.
- Verifikationsbevis — En isoleret klient på gæsteswitchen fik 192.0.2.15/24 fra den eksterne QEMU-test-router og pingede 192.0.2.2 gennem den utaggede uplink på gamer-pc’en. Chrome med simuleret API verificerede standardvalget, dansk og engelsk samt manuelle valg af NAT og frakobling.
- Verifikationsbevis — GitHub Actions 48291431554 verificerede udskiftning til et udpeget utagget LAN over HTTPS på en offlineinstalleret vært. Gæsteklienten fik DHCP fra den eksterne test-router gennem gæsteswitchen.
- Verifikationsbevis — GitHub Actions 49647453007 afprøvede overlap, samtidige reservationer, organisationsgrænser, observerede adresser og afvisning uden rettighed i PostgreSQL. KVM-gæsten brugte importjobbets 192.0.2.20/24, standardrute og DNS på to opstarter. Den lokale browserprøve med simulerede data kontrollerede reservation og næste ledige adresse.

**Acceptkriterier**

- Opret subnet, pool og reservation. Tildel gæster adresser og verificér, at overlappende pools, dubletter og uautoriseret tildeling afvises.

## 037 · Network QoS

Båndbreddebegrænsning og trafikprioritering.

- Implementering — Implemented
- Test — Konkurrerende trafik, ombytning og fjernelse af politik er afprøvet på Linux med prioriterede udgangskøer.
- Afhængigheder — BBHyper Node Agent, inventory, network-validation, authorization
- Kompatibilitet — Trafikstyring understøttet af OVS- eller Linux-dataplan
- Rolle — Network Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/38)
- Verifikationsbevis — Open vSwitch-prøven på buildbærbaren bekræftede, at 1250 kB/s installerede en 10 Mbit/s Linux-policer, som droppede overskydende testpakker. En værdi uden for intervallet ændrede ikke OVS-konfigurationen, og porten blev genskabt uden policeren efter nulstilling.
- Verifikationsbevis — Chromium på buildbærbaren afprøvede dansk, engelsk, mobilvisning og ændring af hastighedsgrænsen med VM-konfigurationens revision.
- Verifikationsbevis — Chromium med simuleret management-API indsendte 1250 kB/s fra netværksfanen og genbrugte job-id og revision, da den første forespørgsel gav et midlertidigt serverproblem.
- Verifikationsbevis — TestEditVMAdditionalAdapterTrafficControls bekræftede, at en udgående grænse kunne gemmes og genforsøges på ét ekstra netkort uden at ændre de øvrige porte. Chromium med simuleret API redigerede VIF #1 på dansk desktop og engelsk mobil.
- Verifikationsbevis — GitHub Actions 49630750854, job 152850856937. TestNativeGuestPolicyPriority målte 5,86 og 1,87 Mbit/s, derefter 1,87 og 5,86 ved byttet prioritet og over 35 for begge efter fjernelse. Den native gæsteprøve afprøvede politik på et ekstra netkort.

**Acceptkriterier**

- Kør båndbreddetest på konkurrerende VM-trafik. Bekræft rategrænser og prioritet under belastning samt korrekt fjernelse af politik.

## 038 · Routing

BGP og WireGuard mellem lokationer.

- Implementering — Implemented
- Test — BIRD udvekslede tilladte præfikser over to WireGuard-forbindelser. Det uønskede præfiks blev afvist og trafikken skiftede tunnel efter linktab.
- Afhængigheder — BBHyper Node Agent, inventory, network-validation, authorization, BGP, WireGuard
- Kompatibilitet — FRRouting, kompatible BGP-peers og WireGuard-endpoints
- Rolle — Network Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/39)
- Verifikationsbevis — GitHub Actions 49856214212. BIRD udvekslede tilladte præfikser over to WireGuard-forbindelser. Det uønskede præfiks blev afvist og trafikken skiftede tunnel efter linktab.

**Acceptkriterier**

- Opbyg en krypteret forbindelse mellem to lokationer, udveksl tilladte præfikser og verificér filtrering og routing ved tab af et link.

## 039 · Port mirroring

Kopiér virtuel netværkstrafik til autoriseret analyse.

- Implementering — Implemented
- Test — Den fulde offlineinstallation og den native Open vSwitch-prøve er bestået. Trafik bliver spejlet til den valgte analyseport, og start, stop og afviste godkendelser kan verificeres i auditloggen.
- Afhængigheder — BBHyper Node Agent, inventory, network-validation, authorization, compatible-switch-or-host
- Kompatibilitet — Understøttet portmirroring og særskilt autoriseret analyseport
- Rolle — Network Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/40)
- Verifikationsbevis — På gamer-pc’en kørte TestNativeGuestPortMirror på en isoleret BBHyper-vært med rigtig Linux-kerne og Open vSwitch. Seks TAP-porte viste ind- og udgående kopier på analyseporten, almindelig levering til den oprindelige modtager, isolation fra et andet VLAN og afvisning af trafik sendt fra analyseporten. Samme prøve bekræftede, at stop fjernede kopier fra eksisterende dataplaneflows, og at frakobling af kilden fjernede spejlingen.
- Verifikationsbevis — Chrome med simuleret management-API afprøvede dansk ved 1440 px og engelsk ved 390 px. Fanen var skjult uden tilladelse. En netværksadministrator valgte to forskellige VM’er, godkendte de viste porte og stoppede spejlingen fra listen.
- Verifikationsbevis — Go-prøven af forhåndsvisning afviste genbrug fra en anden bruger, organisation eller vært samt et ændret netkort og et udløbet godkendelsestoken.
- Verifikationsbevis — På gamer-pc’en brugte en netværksadministrator HTTPS til at forhåndsvise to kørende VM-netkort, godkende, genafspille og stoppe spejlingen på en disponibel installeret KVM-vært. Open vSwitch viste den valgte VLAN-konfiguration. En manipuleret plan og replay efter stop blev afvist, og PostgreSQL indeholdt start, stop og afvisning for den samme handling.
- Verifikationsbevis — GitHub Actions 48291331653 bestod den native trafikprøve. Den fulde ISO-prøve 48291431554 startede og stoppede spejling gennem det installerede HTTPS-panel og kontrollerede portkonfiguration, afvisning og audit i PostgreSQL.

**Acceptkriterier**

- Spejl valgt virtuel port til isoleret analysemaskine. Verificér, at spejlingen kun vedrører valgte porte, og at ændringer logges.

## 040 · Network health check

Valider VLAN, MTU, uplinks og netværksforbindelser.

- Implementering — Implemented
- Test — Bestået for sammenligning af VM-netkort og automatisk gendannelse af management-ruten i virtuelle miljøer.
- Afhængigheder — BBHyper Node Agent, inventory, network-validation, authorization
- Kompatibilitet — Adgang til validerede VLAN-, MTU-, uplink- og konsolkontroller
- Rolle — Network Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/41)
- Verifikationsbevis — CI 46561695221 viste aktive tunnelporte, pakketal og MTU-fejl på virkelige Open vSwitch-endepunkter før og efter rollback.
- Verifikationsbevis — CI 46562070926 registrerede tab og genoprettelse af transportlinket mellem to Linux-netværksmiljøer.
- Verifikationsbevis — En lokal Chrome-prøve af cfa2f36 viste status fra to HTTPS-testagenter og genoptog verifikation efter et simuleret rutesvigt.
- Verifikationsbevis — Netværksoverblikket læser de fysiske adaptere via værtsagentens eksisterende mTLS-inventar og sammenholder bekræftede uplinks med VLAN og VM-inventar. Manglende adaptermålinger vises særskilt.
- Verifikationsbevis — På gamer-PC’en kontrollerede Go-prøven Linux-værdier for hastighed, duplex og trafik. Chromium viste 2,5 Gbit/s og målte trafik ind og ud i en simuleret adaptervisning på dansk desktop og engelsk mobil. Efter nulstilling af tællerne viste panelet ingen hastighed for det berørte interval.
- Verifikationsbevis — Netværkstesten sammenlignede primære og ekstra netkort. Den lokale browserprøve viste manglende VLAN 30, MTU 1500 mod 1400 og et afbrudt uplink. I GitHub Actions 49643265781 afbrød en forkert gateway management-forbindelsen. Systemd-timeren gendannede ruten, og både timer- og socketprøven bestod. Kontrollen er rådgivende og starter ingen migration.

**Acceptkriterier**

- Opdag inkonsekvent MTU, forkert VLAN og fejlet uplink før migration. Afprøv sikker tilbagerulning efter tab af management-forbindelsen.

## 041 · Live migration

Flyt aktive VM'er mellem kompatible hosts.

- Implementering — Implemented
- Test — Separat QEMU-vært overtog aktiv gæst med liveflytning. 106 og 104 skrivninger verificeret under genstarterne. Ejerskab og mistet svar indgik i prøven.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, jobs, capability-discovery
- Kompatibilitet — Kompatible CPU’er, netværk, lager og migrerbar QEMU-maskine
- Rolle — Cluster Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/42)
- Verifikationsbevis — Chrome afprøvede dansk mobil og desktop med simuleret API. Klyngeprøven i 49844008517 afprøvede liveflytning på to separate Linux-kerner.
- Verifikationsbevis — GitHub Actions 49854878645. Separat QEMU-vært overtog aktiv gæst med liveflytning. 106 og 104 skrivninger verificeret under genstarterne. Ejerskab og mistet svar indgik i prøven.

**Acceptkriterier**

- Flyt en aktiv VM under læse-/skrivebelastning. Mål afbrydelsen, bekræft integritet og kontrollér, at kun destinationsværten fortsætter med skriveadgang.

## 042 · Live storage migration

Flyt virtuelle diske mellem storage under drift.

- Implementering — Implemented
- Test — Liveflytning og annullering er verificeret mellem OpenZFS-puljer. Flytning mellem diskformater og flytning af system- og datadiske mellem monterede lagre er verificeret offline og med en skrivende QEMU-gæst på samme vært.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, jobs, capability-discovery
- Kompatibilitet — Understøttede lagerpar og QEMU block jobs
- Rolle — Cluster Administrator
- Verificerede versioner — 0.1.0-dev.110
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/43)
- Verifikationsbevis — GitHub-kørsel 47116375646 flyttede en kørende gæst mellem disponible OpenZFS-puljer. Samme VM-proces skrev videre, og SHA-256, snapshot-GUID samt snapshotbeskyttelse stemte.
- Verifikationsbevis — QEMU- og OpenZFS-prøver kontrollerede fortsatte skrivninger på kilden ved annullering, oprydning af replikaen og bevarelse af brugerens snapshotbeskyttelse.
- Verifikationsbevis — PostgreSQL 17 på buildbærbaren afprøvede kø, annullering, genoptaget oprydning og en annullering modtaget efter diskskiftets start.
- Verifikationsbevis — Chrome med et isoleret API afprøvede start via højreklik, puljevalg og bekræftet annullering i opgavevisningen.
- Verifikationsbevis — GitHub-kørsel 47566586639 kontrollerede, at en kold diskflytning bevarede VM’ens to netkort, og at en live diskflytning bevarede de samme to aktive Open vSwitch-porte og den gemte konfiguration.
- Verifikationsbevis — TestNativeSystemDiskMovesBetweenFormats på Gamer-PC’en kørte de nye compute- og systemd-filer på en isoleret dev.158-installation. Prøven bestod med begge flytteretninger mellem monteret ext4/QCOW2 og et rigtigt OpenZFS-volumen, både offline og under drift. QEMU beholdt samme proces. Efter genstart skrev gæsten igen, og SHA-256 for testdata stemte. Prøven afviste begge snapshottyper og en tildelt ZFS-lagerpolitik.
- Verifikationsbevis — TestNativeMountedVMDiskMoves på Gamer-PC’en flyttede en systemdisk og en datadisk offline mellem monterede ext4-lagre med identiske QCOW2-filer og bevarede interne snapshots. Begge diske blev flyttet tilbage under drift med samme QEMU-proces og SCSI-adresse. Kildediskene blev frigivet, og testen verificerede gæstens skrivninger og testdata på begge måldiske efter genstart. Diskinventaret viste antallet af interne snapshots før og efter hver offlineflytning.
- Verifikationsbevis — Den samme native prøve startede gæsten med en frakoblet datadisk på et afmonteret lager. Efter genmontering tilsluttede den datadisken med uændret id, SCSI-plads og SHA-256. Den kolde backups kilde inkluderede den frakoblede disk.
- Verifikationsbevis — På Gamer-PC’en genoptog TestNativeMountedVMDiskMoves en afbrudt overdragelse af en datadisk mellem to stoppede VM’er. Begge starter var spærret, indtil overdragelsen var afsluttet. QEMU startede mål-VM’en med samme QCOW2-inode, disk-id, SHA-256 og internt snapshot på samme ext4-lager. PostgreSQL 17 og Chrome afprøvede adgangskontrol, valg af kilde og genoptagelse af samme opgave.
- Verifikationsbevis — Den native prøve på Gamer-PC’en genoptog et live formatskift fra to gemte tilstande tæt på diskskiftet. Systemd genoptog jobbet med samme id og gemte placeringen eller frigav kilden efter behov. QEMU beholdt samme proces, gæsten skrev videre, og genforsøg returnerede samme kvittering. Begge forsøg afviste annullering efter QEMU havde skiftet disk.
- Verifikationsbevis — Annulleringsprøven på Gamer-PC’en fjernede et synkroniseret OpenZFS-spejl før diskskiftet og bevarede gæstens skrivninger på kilden. Ved bortfald af mållageret beholdt jobbet sin identitet og ventede med at bekræfte annulleringen. Efter genmontering fjernede samme job den foreløbige QCOW2-fil.

**Acceptkriterier**

- Flyt en aktiv systemdisk mellem kompatible OpenZFS-puljer og flyt en systemdisk og en datadisk mellem monterede lokale lagre, mens gæsten skriver. Kontrollér korrekt disk og lager efter pivot og genstart. Verificér datakonsistens, bevaret SCSI-adresse, afbrudt cutover, annullering og genoptagelse. Kontrollér, at offlineflytning bevarer interne QCOW2-snapshots. Flyt en systemdisk begge veje mellem QCOW2 og OpenZFS offline og under drift. Sammenlign diskindholdet, kontrollér genstart fra målet og bekræft, at snapshots og uforenelige lagerpolitikker forhindrer et skift mellem formater.

## 043 · Dynamic load balancing

Automatisk ressourceoptimering.

- Implementering — Implemented
- Test — PostgreSQL og virtuel agent viste anbefaling, stop under cooldown, gennemført automatisk flytning og blokering ved utilstrækkelig HA-reserve. Hysterese målt i Go-test.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, jobs, capability-discovery
- Kompatibilitet — Valid metrics, placeringsregler, migration og valgt schedulertilstand
- Rolle — Cluster Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/44)
- Verifikationsbevis — GitHub Actions 49856516126. Skæv RAM-belastning gav anbefaling, automatiske beslutninger og stop ved utilstrækkelig reserve. Hysterese og cooldown afprøvet i Go.
- Verifikationsbevis — GitHub Actions 49859722203. PostgreSQL og virtuel agent viste anbefaling, stop under cooldown, gennemført automatisk flytning og blokering ved utilstrækkelig HA-reserve. Hysterese målt i Go-test.

**Acceptkriterier**

- Skab skæv belastning. Kontrollér anbefaling i advisory, faktisk flytning i automatic og hysterese, cooldown og HA-kapacitet i begge.

## 044 · Placement rules

Affinity og anti-affinity.

- Implementering — Implemented
- Test — Isoleret Linux-vært afviste udelukket vært ved oprettelse, start, migrering og HA-forberedelse med VM-id i fejlbeskeden. Tilladt placering lykkedes.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, jobs, capability-discovery
- Kompatibilitet — Scheduler med konsistent placering og aktuelle værtskapaciteter
- Rolle — Cluster Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/45)
- Verifikationsbevis — GitHub Actions 49859722540. Isoleret Linux-vært afviste udelukket vært ved oprettelse, start, migrering og HA-forberedelse med VM-id i fejlbeskeden. Tilladt placering lykkedes.

**Acceptkriterier**

- Opret affinity- og anti-affinity-regler. Verificér ved oprettelse, migration og HA, at reglerne håndhæves eller at en umulig placering forklares.

## 045 · Rolling updates

Evakuer og opdater én node ad gangen.

- Implementering — Implemented
- Test — Virtuelt afprøvet med to separate Linux-kerner, PostgreSQL og en indlejret QEMU-gæst under skrivebelastning. Testadapteren styrer kontrolkald og installationskvitteringer. Signeret installation, mTLS og quorum afprøves separat.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, update-engine, inventory, jobs, capability-discovery, maintenance-engine, backup-verification
- Kompatibilitet — Flere kompatible noder, signeret pakke og tilstrækkelig HA-reserve
- Rolle — Cluster Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/46)
- Verifikationsbevis — Chrome med simulerede API-svar afprøvede samlet klargøring, konfigurationsvalg, normal nedlukning og valg af to forskellige mål for tre VM’er. Ændret gæsteliste, nedlukningsbeskyttelse og pauseret flytning forhindrede genstart. Prøven udførte ingen fysisk genstart eller reel migrering.
- Verifikationsbevis — En disponibel Debian 13-VM importerede opdateringspakken fra 0.1.0-dev.81 offline med en midlertidig signeringsnøgle. Prøven verificerede genbrug og afviste ændrede pakkebytes og en ældre version.
- Verifikationsbevis — På Debian 13 valgte GitHub-klienten en signeret udgivelse fra flere HTTPS-sider og gemte pakken i den lokale cache. Prøven verificerede kanalvalg, tokenafgrænsning, genbrug og oprydning efter afbrudt hentning.
- Verifikationsbevis — En lokal Chrome-prøve med HTTPS og PGlite kontrollerede rolle og CSRF, opslag af en signeret udgivelse, annullering, afvisning af en ændret pakke, genforsøg og cachegenbrug via Update Center og Opgaver.
- Verifikationsbevis — Det eksisterende test-ISO og opdateringspakken fra 0.1.0-dev.81 blev signeret og verificeret lokalt med en midlertidig nøgle. Genkørsel gav samme signatur, en forkert nøgle blev afvist, og pakkeimporten genkendte signaturen.
- Verifikationsbevis — BBHypers udgivelsesværktøj genverificerede den signerede 0.1.0-dev.81-pakke fra GitHub i en Debian 13-VM uden netværkskort. Prøven gennemgik alle 26 filer og markerede den lokalt ændrede nginx-konfiguration uden at skrive til den disponerede systemrod.
- Verifikationsbevis — En ny offline Debian 13-prøve klargjorde alle 26 filer fra den signerede GitHub-pakke, kontrollerede private backups og bevarede nodens systemfiler. Klargøringen genbrugte den verificerede mappe og afviste en ændring i nginx-konfigurationen med uændret filstørrelse.
- Verifikationsbevis — En Debian 13-VM uden netværkskort installerede de 26 signerede releasefiler på en disponibel systemrod og kontrollerede SHA-256 og filmetadata. Native prøver verificerede opstartsspærring med systemd, gendannelse efter afbrydelse og afvisning af ændrede kandidatfiler og lokale ændringer uden for planen.
- Verifikationsbevis — Chrome og PGlite distribuerede den faktiske 0.1.0-dev.81-pakke fra en offline-import via mTLS. En afbrudt kvittering gav et genforsøg på samme node. Jobmotoren bekræftede SHA-256 i nodens cache uden en ny overførsel, og læserrollen og et kald uden CSRF blev afvist.
- Verifikationsbevis — Chrome og PGlite forhåndsviste pakken på en separat Debian 13-node via mTLS. En filændring med samme størrelse gjorde forhåndsvisningen ugyldig. Efter en ny godkendelse matchede plan-id’et i opgavehistorikken den private backup for 26 filer. Debian kontrollerede backupens konfiguration samt den bevarede konfiguration og version i systemroden.
- Verifikationsbevis — En isoleret Debian 13-VM installerede en signeret testpakke på en separat, slukket nodes systemdisk. Efter opstart leverede nodens agent den samme kvittering og den kørende kernel over mTLS. En separat PostgreSQL 17-prøve gemte første observation én gang og afgrænsede den til værtsorganisationen.
- Verifikationsbevis — En isoleret Debian 13-node afviste en ændring efter godkendelsen under systemds opdateringsopstart og vendte tilbage til den gamle version. Efter gendannelse af de godkendte filer installerede samme node den signerede plan på sin egen systemdisk, genstartede til normal drift og meldte den nye version og kvittering over mTLS.
- Verifikationsbevis — Chrome og PostgreSQL 17 planlagde og annullerede en signeret værtsopdatering over mTLS på en isoleret Debian 13-vært. Panelet krævede konfigurationsgodkendelse, og API'et afviste manglende CSRF og en forældet reservation. Efter ny reservation og genstart viste panelet den installerede version og den bekræftede kvittering for samme værtsplan og manifest.
- Verifikationsbevis — En isoleret Debian 13-vært med en aktiv QEMU-gæst afviste godkendt genstart over mTLS og beholdt opdateringsreservationen og boot-id. Chrome viste den gemte fejl fra PostgreSQL, og API’et afviste genforsøg uden en ny godkendelse.
- Verifikationsbevis — Chrome godkendte genstart af en enkelt Debian 13-vært. Systemd installerede den signerede testpakke og vendte tilbage til normal drift. Chrome viste den installerede version og kvitteringen for samme vært, job, plan og manifest. Gentagelse af job-id gav samme resultat.
- Verifikationsbevis — På Debian 13 med PostgreSQL 17 afsluttede et sent inventarsvar et opdateringsjob markeret til gendannelse. Prøven verificerede værts- og planmatch, en aktiv joblås og præcis én afslutningspost ved gentagelse.
- Verifikationsbevis — Opdateringsmotoren fra den signerede 0.1.0-dev.83 afviste en pakke, der medtog nye VM-overførselsenheder direkte. Den planlagde, klargjorde og installerede en signeret pakke med det eksisterende layout på en disponibel systemrod. Den installerede agent klargjorde import- og eksporttjenesterne fra den tidligere agenttjenestes sandbox. Release-kontrollen genbrugte den tidligere updater på Debian 13 og skelnede mellem de to layouts.
- Verifikationsbevis — Linux-prøven bevarede SHA-256 for et brugerinstalleret TLS-certifikat og privat nøgle ved ændret IP, genbrugte nøglen ved manglende certifikat og afviste et uoverensstemmende nøglepar. En disponibel opdateringstest fjernede den brugte nodecache og en ældre transaktion, mens nyere klargøring og den aktuelle gendannelsestransaktion blev bevaret.
- Verifikationsbevis — GitHub Actions 49810162725, job 153464795976, testede to QEMU-processer på samme QCOW2, 210 ms mellem gæstens bekræftede skrivninger på hver side og korrekt diskindhold. En separat prøve med systemd og tre etcd-stemmer skiftede mellem to nodeidentiteter på én runner. Job 153473263392 afprøvede dansk mobil og desktop i Chrome med simuleret API. TestLiveRolloutRelay bestod lokalt med to mTLS-testagenter og afviste både manglende slutkvittering og forkert mål.
- Verifikationsbevis — GitHub Actions 49814699992, job 153480741916, gennemførte QEMU-prøven med konkurrerende skrivelåse, normal overdragelse og TestNativeIncomingRollout med systemd og tre etcd-stemmer. Den modtagende VM måtte først fortsætte efter ejerskiftet. To værtsidentiteter delte én runner.
- Verifikationsbevis — GitHub Actions 49844008517, job 153584929230, bekræftede fire forskellige boot-id’er, versionsskift på begge værter, liveflytning ved ens profil og normal flytning efter ændret CPU-profil. VM’en kvitterede for 105 og 107 skrivninger under de respektive genstarter. Mistet svar og en pauseret gæst stoppede fremdrift indtil genoptagelse. Testen kontrollerede til sidst QCOW2 og gæstens sidste byte.

**Acceptkriterier**

- Opgradér én node ad gangen gennem en travl klynge. Verificér evakuering og helbred før næste node og stop udrulningen ved en kontrolleret fejl.

## 046 · Host compliance

Versions-, driver- og softwareprofiler.

- Implementering — Implemented
- Test — En ændret systemd-tjeneste gav præcis afvigelse, afviste forældet godkendelse og blev genoprettet efter ny godkendelse.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, jobs, capability-discovery
- Kompatibilitet — Valideret pakke-, kernel-, driver- og konfigurationsinventar
- Rolle — Cluster Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/47)
- Verifikationsbevis — GitHub Actions 49857471570. En ændret systemd-tjeneste gav præcis afvigelse, afviste forældet godkendelse og blev genoprettet efter ny godkendelse.

**Acceptkriterier**

- Anvend en versioneret værtsprofil. Ændr en driver eller tjeneste uden for profilen og verificér detektion, præcis forskel og godkendt genopretning.

## 047 · Cross-cluster migration

Live migration mellem kompatible clusters.

- Implementering — Implemented
- Test — En aktiv QEMU-gæst blev flyttet mellem to etcd-kvorummer med Open vSwitch fra VLAN 1 til 28. Forkert klynge, forældet portgruppe og for tidlig genoptagelse blev afvist. Testen brugte to nodeidentiteter på én runner.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, jobs, capability-discovery, compatible-clusters
- Kompatibilitet — To klynger med kompatible CPU’er, lager og tilladte netværk
- Rolle — Cluster Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/48)
- Verifikationsbevis — GitHub Actions 49927826406. Liveflytning med to separate etcd-kvorummer og afvisning af forkert klynge-id bestod. Tilsluttet netkort med ændret VLAN afventer prøven.
- Verifikationsbevis — GitHub Actions 49932051061. En aktiv QEMU-gæst blev flyttet mellem to etcd-kvorummer med Open vSwitch fra VLAN 1 til 28. Forkert klynge, forældet portgruppe og for tidlig genoptagelse blev afvist. Testen brugte to nodeidentiteter på én runner.

**Acceptkriterier**

- Migrér en aktiv VM mellem klynger med netværksmapping og ejerskabskontrol. Verificér korrekt afslag ved manglende kompatibilitet.

## 048 · Automated node installation

Automatisk installation gennem SSH, PXE og kompatibelt BMC.

- Implementering — Implemented
- Test — Installation og tilmelding er afprøvet i virtuelle miljøer. SSH, PXE og Redfish er testet i separate forløb med simuleret BMC.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, jobs, capability-discovery, bare-metal-installer
- Kompatibilitet — Kompatibel Debian Stable eller tom server med PXE eller BMC
- Rolle — Datacenter Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/49)
- Verifikationsbevis — Chrome med simulerede API-svar afprøvede to paneler på 1280 og 390 px, afvisning af samme vært, udveksling af værtsdata og kode, registreringskvittering, genindlæsning og oprettelse af klynge. Testen forbandt ikke to fysiske maskiner.
- Verifikationsbevis — GitHub-kørsel 47522400829 på BB brugte dev.129-installatørens kernel og initramfs med den ændrede finish-hook og release-CLI i en disponibel QEMU-gæst med TPM CRB. Installeren gemte den godkendte profil uden kodeprompt. Ved utilgængelig management gemte den genoptagelsestilstanden til root, og første nye forsøg hentede profilen og fortsatte til IPv4-kontrollen.
- Verifikationsbevis — GitHub-kørsel 47521445487 på den selvhostede runner BB afprøvede TPM-godkendelsen med to uafhængige swtpm-instanser og PostgreSQL 17. Management afviste forkert certifikat, værtsidentitet, ISO-version, anden TPM og dobbeltgodkendelse. Den anden TPM kunne heller ikke åbne den indfangede profil. Efter mTLS-registrering returnerede management den samme kvittering ved genforsøg og fjernede den midlertidige profil.
- Verifikationsbevis — Redfish-simulatoren mod PostgreSQL 17 på buildbærbaren hentede registreringsdisken via TLS og Basic-godkendelse. Et forkert kodeord blev afvist, og byteintervaller matchede hele disken. Ugyldig placering efterlod ingen opstartsopgave. En bekræftet gendannelse gentog ikke tændkommandoen. mTLS-registreringen gemte værten i det valgte datacenter og fjernede diskens adgang. Linux læste de genererede FAT-filer med blkid og mcopy.
- Verifikationsbevis — QEMU med KVM på buildbærbaren brugte den signerede dev.128-installatørkerne og initramfs med den ændrede finish-hook. Debian Installer læste en skrivebeskyttet virtuel USB-disk, hentede en profil med verificeret HTTPS og gemte profilen til root uden at åbne kodeprompten. Testen brugte en disponibel TLS-server og en prøvechroot.
- Verifikationsbevis — Chrome mod management-API og en disponibel PGlite-database valgte USB-plads og datacenter i det danske panel. Det engelske mobilpanel viste den registrerede agent efter TLS-bekræftelse.
- Verifikationsbevis — En PostgreSQL 17-database oprettet fra dev.128 bevarede de eksisterende BMC- og PXE-registreringer med deres oprindelige værter og placeringer efter migration 074 og en ny registrering fra den virtuelle USB-disk.
- Verifikationsbevis — PostgreSQL 17 på buildbærbaren afprøvede separat BMC- og PXE-godkendelse gennem management-API og en mTLS-agent. Begge forløb afviste forkert certifikat, fremmed system-UUID, forkert ISO-version og en erstattet kode. Management ryddede den krypterede profil efter registrering og genbrugte kvitteringen efter tabt svar.
- Verifikationsbevis — Management-API-prøven med disponibel PGlite og en separat mTLS-agent afviste en udskiftet profil, forkert version, forkert datacenter og adgang uden rettighed eller CSRF. Den registrerede den godkendte vært i den valgte klynge, ryddede bevillingen og returnerede samme kvittering fra en ny managementinstans.
- Verifikationsbevis — Management-API-prøven med disponibel PGlite-database og HTTPS-Redfish-simulator kontrollerede separat opstartsrettighed og CSRF, organisationsafgrænset historik, krypterede legitimationsoplysninger i køen og oprydning. En ny worker genoptog et allerede registreret tændforsøg efter simuleret managementstop uden en ekstra Reset-kommando. Et ændret ISO blev afvist før montering.
- Verifikationsbevis — Chrome-prøven startede en Redfish-opgave fra den danske formular og genåbnede opgaven i den engelske mobilvisning. Et afvist tændsvar blev fulgt af en ny aflæsning af Off og dernæst On. Genoptagelse udløste ingen ekstra Redfish-skrivninger.
- Verifikationsbevis — Redfish-prøver over TLS bandt et fysisk system til dets UUID, kontrollerede den signerede ISO og bekræftede den skrivebeskyttede montering via direkte og managerbaserede VirtualMedia-pladser. De afviste forkerte identiteter, optagne pladser, ændret strømtilstand, viderestilling og et ændret ISO.
- Verifikationsbevis — Redfish-kommandoprøven satte og bekræftede ét optisk engangsvalg med If-Match efter montering. Gentagelse gav ingen ekstra skrivning. Prøverne bekræftede afvisning af et eksisterende PXE-valg, en ubetinget ETag-værdi og en tændt vært.
- Verifikationsbevis — Chrome-prøven brugte management-API’et, en disponibel PGlite-database og en separat HTTPS-Redfish-simulator. Dansk og engelsk viste værtsidentitet og optiske pladser, og begge opslag blev journalført. Forkert UUID, manglende CSRF-token og en konto med læseadgang blev afvist.
- Verifikationsbevis — Redfish-kommandoprøven gemte startforsøget før ResetType On. Den genlæste On efter et afbrudt svar og sendte ingen ny tændkommando, da den samme operation blev genoptaget efter slukning.
- Verifikationsbevis — CI 47475260313 brugte den byggede ISO med en testsignatur. Redfish over TLS monterede det samme ISO i en QEMU-værts CD/DVD-drev og nåede BBHypers guidede velkomst via både BIOS og UEFI. Genoptagelse efter slukning sendte ingen ny tændkommando.
- Verifikationsbevis — En QEMU-prøve med Debian Installer fra dev.81 og et separat initramfs-tillæg fandt systemdisken via en stabil enhedssti. Systemdisken forblev skrivbar, og den separate datadisk blev skrivebeskyttet før partitionering med uændret SHA-256. Byggets filkontrol accepterede et test-ISO med de forventede installerfiler og afviste en ændret skabelon.
- Verifikationsbevis — BBHypers oversigt blev vist med installatørens cdebconf og simulerede systemoplysninger for UEFI og Legacy. En prøve med simulerede blokenheder genoptog en valgt disk med samme kernelidentitet og afviste ændret identitet eller eksisterende lager uden godkendelse. Et stabilt disk-ID autoriserede eksplicit geninstallation.
- Verifikationsbevis — CI 46516600518 byggede hybrid-ISO og verificerede BIOS- og EFI-bootposter samt SHA256.
- Verifikationsbevis — CI 46522396631 installerede udviklings-ISO fra 8e4bc0a uden netværkskort på en tom QEMU-disk og verificerede HTTPS, lokal værtsregistrering og genstart af management.
- Verifikationsbevis — Det installationstestede ISO fra 0.1.0-dev.81 blev delt og rekonstrueret byte for byte mod det signerede manifest. Samme prøve afviste en ændret del og samlede en separat signeret testfil over GitHubs grænse.
- Verifikationsbevis — En lokal SSH-protokolprøve kontrollerede, at forespørgslen om værtsnøglen og en forkert godkendt værtsnøgle aldrig sendte en adgangskode. Den afviste en konto uden root og markerede gæster, aktive tjenester og eksisterende datamonteringer i testinventaret.
- Verifikationsbevis — Chrome og PGlite kontrollerede en separat Debian 13-node over OpenSSH med fingeraftryk fra nodens konsol og krypteret privat nøgle. Rapporten foreslog det anvendte management-interface og bevarede systemdisken uden for lagerforslaget. Historik, CSRF og organisationsafgrænsning blev verificeret, og SSH-adgangsoplysninger fandtes ikke i den gemte rapport.
- Verifikationsbevis — Chrome klargjorde den signerede 0.1.0-dev.81-applikationspakke på en isoleret Debian 13-node ud fra en lokal managementcache. Et ændret gæsteinventar stoppede den første overførsel. Debian verificerede en efterfølgende overførsel, genbrugte samme pakke og beholdt kun en privat cachekopi. Panelet bevarede kvitteringen efter genindlæsning.
- Verifikationsbevis — En isoleret Debian 13-node installerede den signerede 0.1.0-dev.81-applikationspakke fra lokal cache. En eksisterende konfigurationsfil stoppede installationen. Efter et tvunget processtop kunne samme manifest fortsætte, og alle 26 filer matchede SHA-256 og filmetadata. En gentagelse genkendte den gennemførte installation.
- Verifikationsbevis — En Debian 13-buildvært signerede en lokal kilde med 216 Debian-arkiver. En separat Debian 13-VM afviste et ændret indeks og installerede alle 74 manglende pakker fra den godkendte kilde i et isoleret netværksnavnerum. Prøven verificerede en tom dpkg-audit og kontrollerede, at de nye tjenester var stoppet.
- Verifikationsbevis — Med Debian-afhængighederne installeret på forhånd aktiverede Chrome den signerede 0.1.0-dev.81-pakke på en isoleret Debian 13-VM. Management læste agentens identitet og inventar over mTLS og gemte placering og kvittering. Agenten afviste et kald uden controllerens certifikat.
- Verifikationsbevis — Nodeagenten genbrugte samme identitet ved gentagen aktivering og afviste et andet node-id. Efter sluk og ny opstart var systemd-enheden aktiv, og identitetsfilerne var uændrede. Prøven kørte med Debian-cloud-kernen.
- Verifikationsbevis — Chrome sendte 216 signerede Debian-arkiver fra management til en frisk Debian 13-VM uden ekstern netadgang. APT installerede kernelpakken, QEMU, LXC og Open vSwitch. Efter en afbrudt kvittering genbrugte noden de lokale filer og kvitterede til management. Prøven fortsatte med aktivering og mTLS-registrering fra samme rapport.
- Verifikationsbevis — Offlineinstallationens kvittering skelnede mellem Debian 13 cloud-kernen og den installerede standardkernel. Efter en manuelt valgt engangsopstart i GRUB viste den, at standardkernelen kørte. Chrome og PGlite viste kernelstatus efter genindlæsning og kunne stadig læse gamle kvitteringer.
- Verifikationsbevis — Chrome-prøven afviste genstart før særskilt godkendelse og genstart ved afvist databasekvittering. En QEMU-VM skiftede derefter fra cloud- til standardkernel og ryddede GRUBs engangsvalg. En ny inventarservice genoptog registreringen fra databasen, bekræftede identitet og kernel over mTLS og ryddede de midlertidige, krypterede oplysninger.
- Verifikationsbevis — En isoleret Debian 13-VM aktiverede en signeret pakke med watchdog. Efter SIGSTOP registrerede systemd timeout og genstartede agenten. Den præsenterede samme nodeidentitet over mTLS, og værten beholdt sit boot-id.
- Verifikationsbevis — Installationsprøven af dev.82 fandt 0700 på rodmappen, /etc, /usr og /usr/lib. Systemds journal på installationsdisken viste, at Redis og PostgreSQL manglede adgang til deres systemstier.
- Verifikationsbevis — QEMU med dev.86 og et separat installer-initramfs viste BBHypers spørgsmål om netværk og konto samt diskvalget med den tomme systemdisks enhedsnavn og størrelse. En separat Debian 13-VM viste BBHyper-menuen med sin lokale IPv4-adresse.
- Verifikationsbevis — GitHub Actions 49760356023 gennemførte PXE med BIOS og UEFI. Kørsel 49806596438 bestod den udvidede prøve af registrering med virtuel Redfish, certificeret agent og afvisning af genbrug.
- Verifikationsbevis — GitHub Actions 49808038495, job 153471719973, installerede alle fire roller offline. Den installerede compute-vært gennemførte BBHYPER_COMPUTE_MEDIA_ENROLLMENT_OK med virtuel registreringsdisk, isoleret netværk, mTLS og kontrol af fjernede bootstrap-data. Suppleret af PXE på BIOS og UEFI i 49760356023 og Redfish-simulering i 49806596438.

**Acceptkriterier**

- Installér første vært offline fra det samlede ISO. Tilføj en node fra panelet over fingerprint-verificeret SSH med signeret lokal pakke, genoptag efter reboot og verificér mTLS samt fjernelse af bootstrap-credentials. Gentag på PXE og BMC.

## 049 · Maintenance mode

Automatisk evakuering af egnede VM'er.

- Implementering — Implemented
- Test — PostgreSQL-prøven flyttede en egnet VM forbi en bundet gæst, standsede med no_target og spærrede placering frem til afsluttet vedligeholdelse.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, jobs, capability-discovery
- Kompatibilitet — Klynge med ledig HA-kapacitet og migrerbare gæster
- Rolle — Cluster Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/50)
- Verifikationsbevis — Chrome kontrollerede valg af vedligeholdelse og afslutning i dansk mobil- og desktopvisning med simuleret API.
- Verifikationsbevis — GitHub Actions 49858833226. PostgreSQL-prøven flyttede en egnet VM forbi en bundet gæst, standsede med no_target og spærrede placering frem til afsluttet vedligeholdelse.

**Acceptkriterier**

- Sæt en vært i vedligeholdelse. Verificér evakuering af egnede gæster, forklaring ved bundne gæster, spærring for ny placering og korrekt udtræden.

## 050 · Power management

Konsolidering, standby og automatisk opvågning.

- Implementering — Implemented
- Test — Tre logiske noder i PostgreSQL og simuleret Redfish over TLS. En tom compute-vært gik i standby med to quorum-bekræftede naboer og vågnede ved RAM-behov. Reservationen blev først frigivet efter ny agentkontakt.
- Afhængigheder — BBHyper Node Agent, BBHyper Cluster Engine, inventory, jobs, capability-discovery, BMC-or-Wake-on-LAN, quorum
- Kompatibilitet — Understøttet Wake-on-LAN eller BMC samt bevaret quorum
- Rolle — Cluster Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/51)
- Verifikationsbevis — GitHub Actions 49858833226. Tre logiske noder i PostgreSQL og simuleret Redfish over TLS. En tom compute-vært gik i standby med to quorum-bekræftede naboer og vågnede ved RAM-behov. Reservationen blev først frigivet efter ny agentkontakt.

**Acceptkriterier**

- Konsolidér belastning, sæt tom vært i standby, fremprovokér kapacitetsbehov og verificér automatisk start uden tab af redundans eller quorum.

## 051 · HA

Automatisk sikker genstart ved hostnedbrud.

- Implementering — Implemented
- Test — Automatisk overtagelse er afprøvet med en afbrudt virtuel Linux-vært, rigtig ZFS-disk på testlager, simuleret Redfish og tre etcd-stemmer. Fysisk værtsudfald og BMC-isolering udestår.
- Afhængigheder — BBHyper Node Agent, inventory, jobs, capability-discovery
- Kompatibilitet — Quorum, verificerbar fencing, redundant lager og kompatibel destination
- Rolle — Datacenter Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/52)
- Verifikationsbevis — TestFailoverAdoptsOnlyTheOriginalDefinition kontrollerer at genforsøg bruger samme definition og at ændret volumen eller tidligere boot afvises.
- Verifikationsbevis — TestNativeHostPresence anvendte tre etcd-stemmer med mTLS og aktive roller. Testen bekræftede afslag ved tab af quorum og på en anden værts heartbeat eller VM-ejerskab. På buildbærbaren udløb heartbeaten for en suspenderet systemd-proces, og tjenesten registrerede samme boot igen efter genstart.
- Verifikationsbevis — TestNativeHAProtection bekræftede revisionskontrol, samtidige genforsøg, oplistning på tværs af sider og afslag under pågående fencing. CLI-prøven på buildbærbaren registrerede og deaktiverede beskyttelse gennem de lokale quorumcertifikater.
- Verifikationsbevis — TestNativeHAOutages aflæste et faktisk leaseudløb og godkendte destinationsværter ved samme revision på tre etcd-medlemmer. En ny kildeopstart og et igangværende handoff blev udeladt. Uden quorum returnerede prøven ingen gyldig observation.
- Verifikationsbevis — TestNativeHAFencingGate bestod på buildbærbaren med tre etcd 3.6.16-medlemmer. Én af to samtidige destinationer fik reservationen. Kildeopstart og ændret destinationsboot stoppede overdragelsen, og genforsøg bekræftede samme afsluttede ejerskifte.
- Verifikationsbevis — TestNativeHAEventJournal og TestNativeHAFencingGate bekræftede journal og opstart i samme quorumrevision, bevarelse af 35 hændelser over flere sider og en særskilt journal pr. destination.
- Verifikationsbevis — TestInventoryHAFailoverEvents og TestNotificationLifecycle bekræftede PostgreSQL 17-import, originalt tidsstempel, én alarm og én levering ved genforsøg, organisationsisolering og historik ved kvittering.
- Verifikationsbevis — TestNativeHAGuestCheck afprøvede atomisk kø, afgrænset skriverolle, udløb og afvisning af et positivt svar efter ændret ejerskab eller Linux-opstart med etcd 3.6.16 på buildbærbaren.
- Verifikationsbevis — GitHub-kørsel 47566586639 afviste HA-overtagelse før den simulerede Redfish-fencing, da destinationsværten manglede VM’ens ekstra portgruppe eller dens identitet var ændret. Med den validerede portgruppe startede QEMU fra destinationsvolumenet, og Open vSwitch viste begge korrekte VLAN.
- Verifikationsbevis — GitHub Actions 49806596438, job 153452228977, bestod TestNativeClusterVMFailover med manuel, godkendt og automatisk overtagelse samt gendannelse af quorum. Den virtuelle skriveproces blev afbrudt, og den sidste bekræftede blok blev kontrolleret.
- Verifikationsbevis — GitHub Actions 49844492734, job 153586682877, bestod TestNativeClusterVMFailover/automatic_HA_recovery. Kilden var en selvstændig Linux-VM med adgang til testvolumenet. Den blev stoppet brat efter 136 synkrone skrivekvitteringer. Prøven afviste aktivering uden bekræftet isolering, kontrollerede ejerskab før overtagelsen og verificerede systemd-opstart, HA-hændelse og hele den sidste kvitterede blok på destinationen.

**Acceptkriterier**

- Sluk en fysisk vært under belastning. Verificér fencing, entydigt skriveejerskab, sikker genstart og hændelse. Afvis failover ved ukendt fencing.

## 052 · Admission control

N+1- og N+2-kapacitetsreservation.

- Implementering — Implemented
- Test — N+1 og N+2 er verificeret mod konfigurerede værtsbudgetter med tre etcd-medlemmer og virtuelle gæster. Fysisk validering afventer.
- Afhængigheder — BBHyper Node Agent, inventory, jobs, capability-discovery
- Kompatibilitet — Valideret ressourcekapacitet og klynge med redundans til det valgte N-niveau
- Rolle — Datacenter Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/53)
- Verifikationsbevis — Tre etcd 3.6.16-medlemmer på buildbærbaren afviste en manuel overtagelse, der ville bruge den eneste egnede vært for en anden VM. To samtidige overtagelser fik én reservation, og den anden VM kunne vælge en alternativ vært efter bekræftet ejerskifte.
- Verifikationsbevis — Debian med systemd og QEMU på buildbærbaren afviste én af to samtidige almindelige VM-starter, startede den HA-beskyttede gæst i den afsatte reserve og startede derefter den afviste VM, efter at den første blev stoppet.
- Verifikationsbevis — Kørsel 49600085710 på 5a48541 bestod TestNativeHAAdmission, TestNativeHATakeoverCapacity og TestNativeHAStartupAdmission. Testene afviste utilstrækkelig kapacitet ved simuleret tab af to værter og forhindrede to samtidige godkendelser i at bruge samme reserve. Kun én af to almindelige gæster fik lov at starte under systemd.

**Acceptkriterier**

- Afprøv både N+1 og N+2, inklusive tab af reserverede værter og afslag på en VM, der bruger den krævede reserve.

## 053 · Fault Tolerance

Synkronisering og overtagelse af aktiv VM-kørselstilstand.

- Implementering — Implemented
- Test — CPU, RAM, netkort, disk og UART blev afprøvet særskilt og samlet ved QEMU-procestab. Gendannelse tog 36–42 ms i de små testgæster. Én bekræftet handling efter sidste punkt gik tabt. Periodisk systemd-job og kvorumstyret overdragelse til en anden nodeidentitet bestod. Genoptagelse er manuel.
- Afhængigheder — BBHyper Node Agent, inventory, jobs, capability-discovery, R&D, runtime-state-replication, failure-isolation
- Kompatibilitet — Teknisk valideret understøttelse af aktiv tilstand og entydig primær
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/54)
- Verifikationsbevis — GitHub Actions 49930358333. QEMU-processen blev dræbt. CPU, RAM, netkortkonfiguration, serielport og disk blev gendannet på 76 ms med én tabt bekræftet skrivning. Netværkstrafik og overtagelse af roterede kontrolpunkter afventer.
- Verifikationsbevis — GitHub Actions 49933411849. QEMU-processtop med to Linux-gæster gendannede netkort og adresse. To nye svar efter 296 ms. Én bekræftet skrivning og ét svar lå efter seneste punkt. Valgfri systemd-timer og overdragelse af kontrolpunkt afprøves.
- Verifikationsbevis — GitHub Actions 49935166745. Efter tre rotationer og SIGKILL overtog en anden nodeidentitet det seneste punkt via etcd, med blokeret tidligere skriver. Gæsten blev først genoptaget efter bekræftet pausetilstand. Opdelte fejlprøver og service afventer.
- Verifikationsbevis — GitHub Actions 49935848867. CPU, RAM, netkort, disk og UART blev afprøvet særskilt og samlet ved QEMU-procestab. Gendannelse tog 36–42 ms i de små testgæster. Én bekræftet handling efter sidste punkt gik tabt. Periodisk systemd-job og kvorumstyret overdragelse til en anden nodeidentitet bestod. Genoptagelse er manuel.

**Acceptkriterier**

- Valider særskilt overtagelse af CPU-, RAM-, disk-, enheds- og netværkstilstand under injicerede fejl. Mål tabt tilstand og kontrollér skriveejerskab i hvert scenarie.

## 054 · Local replication

Inkrementel replikering af lokale VM-diske.

- Implementering — Implemented
- Test — Inkrementel lokal replikering er afprøvet med OpenZFS og QCOW2 gennem PostgreSQL, agent og systemd. Livekopiering gælder kompatible BIOS-gæster. UEFI, vTPM, frakoblede datadiske, interne snapshots og backingfiler kræver fortsat stoppet VM.
- Afhængigheder — BBHyper Node Agent, inventory, jobs, capability-discovery, ZFS
- Kompatibilitet — ZFS eller anden backend med valideret inkrementel ændringsregistrering
- Rolle — Datacenter Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/55)
- Verifikationsbevis — På en isoleret dev.158-vært med OpenZFS 2.3.9 afprøvede TestNativeZFSVolumeCopy to samtidige konsolkald mod samme replikapunkt. Ét kald overførte den fulde disk, og det andet genbrugte kvitteringen. Den næste inkrementelle overførsel sendte 20.528 bytes mod 2.139.944 bytes ved første overførsel. Prøven læste begge generationers diskdata tilbage, verificerede snapshot-GUID'erne og afviste en forældet base uden at oprette et nyt kildesnapshot.
- Verifikationsbevis — TestNativeLocalReplicationQueue gennemførte fuld og inkrementel replikering på Gamer-PC’en gennem PostgreSQL-køen, agentdispatch og systemd. Den genbrugte volumen og job-id, afviste en konkurrerende opgave og skjulte historikken for en anden organisation. Chrome med simuleret API kontrollerede valg af målpulje, genafsendelse og rettigheder i lagerfanen på dansk desktop og engelsk mobil.
- Verifikationsbevis — To samtidige planlæggere oprettede én inkrementel opgave på den isolerede vært. Prøven målte RPO fra det bekræftede kildesnapshot, afviste en køet opgave efter pause og satte planen på pause ved tilbagekaldt adgang. Chrome med simuleret API afprøvede planens interval, RPO-mål, pause og visning af overskredet RPO.
- Verifikationsbevis — På Gamer-PC’ens isolerede dev.158-vært brugte TestNativeMountedVMDiskMoves værtskommandoen til QCOW2-replikering mellem to ext4-filsystemer. Kildelæsningen faldt fra 2 GiB til 8 MiB efter ændring af begge diske. Eksport af begge diske matchede kilden. Prøven læste den tidligere generation, afviste et forkert manifest og samme filsystem, genbrugte job-id og læste kun datadisken fuldt efter tab af dens ændringskort.
- Verifikationsbevis — TestNativeLocalReplicationQueue/QCOW2 opgraderede den tidligere systemd-enhed og gennemførte to opgaver via PostgreSQL og værtsagenten. Første opgave læste 1 GiB og næste 4 MiB. Den eksporterede disk matchede kilden. En kørende VM og kildelageret blev afvist. Chrome med simuleret API prøvede valg af lager og genafsendelse af samme job på dansk desktop og engelsk mobil, samt blokering for kørende VM'er.
- Verifikationsbevis — QCOW2-planen i TestNativeLocalReplicationQueue ventede på nedlukning og på et manglende mållager. Efter nedlukning køede planlæggeren én inkrementel kørsel, som læste 4 MiB. Prøven målte RPO fra både et manuelt og et planlagt bekræftet punkt, afviste den køede opgave efter pause og deaktiverede planen ved tilbagekaldt adgang. Chrome med simuleret API viste ventende nedlukning, overskredet RPO og pause på dansk og engelsk.
- Verifikationsbevis — TestNativeMountedVMDiskMoves/live_QCOW2_replica kørte sync-live på Gamer-PC’ens isolerede KVM-vært. System- og datadisken gav korrekte sektorer fra begge generationer, herunder en overskrivning med nul. Anden kørsel læste 8 MiB af de midlertidige kopier. Efter tab af datadiskens ændringskort blev kun den disk læst fuldt. Genafsendelse returnerede det samme manifest, og QEMU beholdt samme proces-id.
- Verifikationsbevis — TestNativeLocalReplicationQueue/QCOW2 gennemførte manuel og planlagt livekørsel gennem den installerede systemd-enhed. Prøven afviste en stoppet VM til manuel livekørsel, en vært uden liveunderstøttelse og en uegnet kørende VM. Den planlagte kørsel brugte det eksisterende replikapunkt, opdaterede RPO, og den eksporterede disk indeholdt de forventede bytes. VM’en beholdt samme QEMU-proces.
- Verifikationsbevis — I job 152756715252 på 9877c25 bestod TestNativeZFSVolumeCopy/replicate-locally, TestNativeMountedVMDiskMoves og TestNativeLocalReplicationQueue. QCOW2 læste 1 GiB og derefter 4 MiB. Liveprøven gendannede nuloverskrivning, kontrollerede begge diske efter tab af et ændringskort og beholdt QEMU-processen. Manuel og planlagt kørsel, gentaget id, målt RPO, pause og tilbagekaldt adgang bestod.

**Acceptkriterier**

- Replikér en disk lokalt, skriv kendte blokke, mål ændringsmængden i næste overførsel og verificér replikaens data og kæde. Afprøv QCOW2 med system- og datadisk på et separat målfilsystem, genbrug af opgave-id og fuld læsning af den enkelte disk ved tab af ændringskort. Afprøv generering af flere punkter for en kørende VM, kontrollér en overskrivning med nul i den gendannede disk og bekræft uændret QEMU-proces. Afprøv manuelt livevalg, planens tilvalg, pause, tilbagekaldte rettigheder og måling af RPO fra det senest bekræftede replikapunkt.

## 055 · Cross-site replication

Replikering mellem geografiske lokationer.

- Implementering — Implemented
- Test — Overførsel mellem to virtuelle lokationer med separate lagre, to agentidentiteter og direkte mTLS er verificeret. En fysisk WAN-forbindelse og produktionsfailover er ikke afprøvet.
- Afhængigheder — BBHyper Node Agent, inventory, jobs, capability-discovery, replication-target
- Kompatibilitet — To adskilte lokationer med krypteret dataforbindelse og replikerbare medier
- Rolle — Datacenter Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/56)
- Verifikationsbevis — TestDiskReplicaTransfer verificerede system- og datadisk i begge generationer, afviste forkert eller beskadiget base og bekræftede atomisk publicering efter en afbrydelse.
- Verifikationsbevis — To isolerede dev.158-installationer på Gamer-PC’en med den nye compute-binær kørte send, receive, points og restore over SSH med verificeret værtsnøgle. Det andet punkt brugte 13.405 bytes efter 4.213.341 bytes for det første. En afbrudt overførsel gjorde intet punkt synligt. Genforsøg bevarede tidspunkt og manifest, og QEMU læste de forventede blokke fra begge diske på målværten.
- Verifikationsbevis — TestNativeReplicaPeerTransfer på Gamer-PC’ens isolerede dev.158-installation brugte produktionshandlere med to mTLS-agentidentiteter og to ext4-lagre. Prøven afviste forkert certifikat og adgangsnøgle, udløbne og tilbagekaldte bevillinger, forkert punkt og reservation af genstart. En afbrudt overførsel efterlod intet ekstra punkt. Samme id gav en verificeret generation efter genforsøg, og gentagelse markerede samme generation som genbrugt. Begge diske beholdt de forventede data.
- Verifikationsbevis — TestNativePeerReplicationQueue på Gamer-PC’en brugte PostgreSQL, den installerede systemd-enhed, en kørende QEMU-gæst og to mTLS-agentidentiteter. Efter afbrudt overførsel genstartede arbejderen og sendte det gemte kildepunkt uden ny optagelse. RPO blev først opdateret efter kvitteringen. Ved manglende base sendte jobbet hele samme kildepunkt, og en tilbagekaldt rettighed standsede et køet job før optagelse. Første overførsel brugte 2.114.141 bytes og den næste 13.917 bytes. Gendannede systemdiske indeholdt de forventede bytes, og gæstens proces-id blev bevaret.
- Verifikationsbevis — Chrome-prøven med et simuleret API dækkede dansk desktop og engelsk mobil, udelukkede kildens diske og fyldt mållager, blokerede opstart til en utilgængelig vært, viste målets seneste RPO og genbrugte job-id efter mistet svar.
- Verifikationsbevis — Den planlagte kørsel i TestNativePeerReplicationQueue brugte to samtidige planlæggere mod PostgreSQL 17. Planen ventede på stoppet VM og frisk målkontakt, oprettede én køpost, afviste forældet redigering, stoppede en køet opgave efter pause og deaktiverede planen efter tilbagekaldt adgang. Efter aktivering gennemførte køen inkrementel livekopiering og målte RPO efter målets mTLS-kvittering.
- Verifikationsbevis — Chrome på dansk desktop og engelsk mobil afprøvede interval, RPO-mål, livevalg, pause og bevaret visning af overskredet RPO, inklusive pause da kilden ikke længere annoncerede replikering.
- Verifikationsbevis — Kørsel 49606239977 på 4c7cd9c bestod TestNativeReplicaPeerTransfer og TestNativePeerReplicationQueue. Begge diske blev kontrolleret. Fuld overførsel brugte 2.114.141 byte og næste overførsel 13.917 byte. Afbrydelse gav intet gyldigt nyt punkt. Efter genoptagelse bekræftede målet punktet, og QEMU beholdt sit proces-id. Testen afviste en anden agent og kontrollerede to samtidige planlæggere, pause, tilbagekaldt adgang og målt RPO.

**Acceptkriterier**

- Replikér en VM under drift, simuler tab og genopretning af forbindelsen og verificér konsistent recovery point samt faktisk RPO. Kontrollér både system- og datadisk, genbrug af blokke fra en fælles verificeret base, binding til målagentens certifikat og en kvittering fra målværten. Afprøv samme måls planlagte replikering med to samtidige planlæggere, pause, tilbagekaldt adgang og et målt RPO fra den senest bekræftede overførsel.

## 056 · Recovery plans

Testbare failover-planer med opstartsafhængigheder.

- Implementering — Implemented
- Test — Gendannelsesplaner med afhængigheder, valg af replika og isolerede øvelser er afprøvet med PostgreSQL, to virtuelle målagenter og tidligere KVM-prøver. Fysisk failover mellem separate værter er ikke afprøvet.
- Afhængigheder — BBHyper Node Agent, inventory, jobs, capability-discovery, replication, network-isolation
- Kompatibilitet — Isoleret testnet, recovery points og replikerede eller gendannede gæster
- Rolle — Datacenter Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/57)
- Verifikationsbevis — TestNativeReplicaRestoreCheck på Gamer-PC’en afprøvede CLI, installeret systemd-enhed, et administreret ext4-lager og en reel KVM-gæst. Gæsten bestod et helbredstjek gennem QEMU-gæsteagenten med kun loopback. Øvelsen målte RPO på 75 sekunder og RTO på 173 sekunder, afviste forkert manifest, genbrugte samme rapport og fjernede testdiskene efter både verificeret opstart og timeout.
- Verifikationsbevis — TestReplicaExerciseAPI brugte PostgreSQL 17 og en mTLS-testagent til at afprøve organisationsgrænser, CSRF, tilbagekaldt rolle, binding til målværtens kvittering, utilgængelig vært, samtidighed, genoptagelse og RPO og RTO i resultatet.
- Verifikationsbevis — Chrome med simuleret API afprøvede dansk desktop og engelsk mobil, utilgængelige mål, helbredstjek, genafsendelse med samme opgave-id og målinger både i jobdetaljerne og gendannelsescenteret.
- Verifikationsbevis — TestReplicaExerciseAPI/recovery_plan afprøvede to samtidige planlæggere, genstart med samme job-id, uændret planrevision og replikapunkt efter redigering, målt RPO og RTO samt overspring af en afhængig VM efter fejl. En uafhængig VM gennemførte stadig.
- Verifikationsbevis — Chrome kontrollerede guiden med to VM’er på dansk desktop og engelsk mobil, inklusive lokationer og mållager, rækkefølge, afhængighed, helbredstjek, genafsendelse med samme øvelses-id og målinger i historikken.
- Verifikationsbevis — TestReplicaExerciseSegmentIsolation bekræftede, at et Ethernet-broadcast når porte på det samme øvelsesnet og ikke et andet segment. Prøven bestod med Go-racedetektoren på Gamer-PC’en.
- Verifikationsbevis — Den installerede systemd-prøve TestNativeReplicaNetworkExercise på en disponibel dev.158-installation afviste et forkert replikamanifest, sprang den afhængige gæst over og ryddede arbejdsfilerne. Det positive forløb standsede i SeaBIOS i det ekstra KVM-lag.
- Verifikationsbevis — TestNativeReplicaNetworkExercise bestod på 30,28 sekunder på testværtens KVM, hvor forsøgsprogrammet startede den almindelige gendannelsesworker direkte i private mount-, proces- og netværksnavnerum. Prøven bekræftede begge adresser, trafik mellem afhængige gæster, afvisning af trafik uden for øvelsesnettet, RPO på 77 sekunder, RTO på 25 sekunder, genbrug af rapporten, fravær i inventaret, oprydning og uændrede replikapunkter.
- Verifikationsbevis — TestReplicaExerciseAPI/recovery_plan/exercise_network kørte mod PostgreSQL 17.12 og en mTLS-testagent. Prøven afviste ugyldig mapping, manglende værtsunderstøttelse og adgang fra en anden organisation, håndhævede én aktiv replikaøvelse per vært og bevarede id og mapping ved genoptagelse efter udløbet lease. Den gemte testagentens RPO på 60 sekunder og RTO på 8 sekunder.
- Verifikationsbevis — Chrome-prøven med simuleret API bestod på dansk desktop og engelsk mobil. Guiden gemte IPv4-adresser, segment og afhængighed, genbrugte kørslens id efter mistet svar og åbnede den fælles opgave fra historikken.
- Verifikationsbevis — TestReplicaExerciseAPI/scheduled_recovery_replication brugte PostgreSQL 17.12 til at kontrollere aktiv konflikt, overtagelse af pauseret plan-id, køsætning af første replika, intervalændring, rettigheder og frigivelse ved pause. Chrome kontrollerede interval og valg af kildelager og VM før første replikapunkt.
- Verifikationsbevis — TestReplicaExerciseParticipantStream bekræftede klientcertifikat, værts-id, én samtidig session, kontroltrafik og Ethernet på 65.536 bytes over agentens mTLS-forbindelse.
- Verifikationsbevis — TestNativeReplicaExerciseParticipant bestod på 23,95 sekunder på testværten med KVM og private mount-, proces- og netværksnavnerum. Gæsten svarede på ARP gennem værtskanalen. Afslutning og tab af forbindelsen fjernede arbejdsdiskene, og replikapunktets integritet blev bekræftet.
- Verifikationsbevis — Den midlertidige systemd-enhed startede på en disponibel dev.158-installation, tog imod en lokal Unix-forbindelse, afviste en opstartskommando før initialisering og fjernede sit runtime-bibliotek.
- Verifikationsbevis — TestReplicaExerciseAPI/recovery_plan/exercise_across_hosts bestod på 25,02 sekunder med PostgreSQL 17.12 og to mTLS-testagenter. Den afprøvede reservation af begge værter, fornyelse af kølås, tab af en vært, genbrug af opgave-id og frosne punkter, forskellige ure og overspring efter fejlet helbredstjek eller en stoppet afhængighed.
- Verifikationsbevis — To gendannede KVM-gæster på testværten brugte separate mount-, proces- og netværksnavnerum og ext4-lagre. Den anden gæsts helbredstjek nåede den første via management og afviste trafik uden for øvelsesnettet. RPO var 76 sekunder og RTO 23 sekunder. Replikapunkter og oprydning blev kontrolleret.
- Verifikationsbevis — Chrome-prøven viste workflowet med to kompatible målværter på dansk desktop og engelsk mobil, udelod en inkompatibel ekstra vært og viste begge værter i den fælles opgave.
- Verifikationsbevis — Kørsel 49608254306 på e1b0412 bestod TestReplicaExerciseAPI med separat PostgreSQL, planlagt replikering, genoptagelse, adgang, fastholdt revision, opstartsorden, øvelsesnet og to mål. Den tidligere KVM-prøve med to gendannede gæster bekræftede intern trafik, afvisning uden for segmentet, oprydning og uændrede punkter med RPO 76 og RTO 23 sekunder.

**Acceptkriterier**

- Byg en plan med afhængigheder og netværksmapping. Afprøv valg af replikeringsinterval, kildelager og mållager før første replikapunkt. Kontrollér køsætning, rettigheder, konflikter med eksisterende planer og pause. Kør en isoleret øvelse, bekræft opstartsorden og mål opnået RPO og RTO. Bekræft, at afhængige gæster kan nå hinanden på de angivne øvelsesadresser, og at trafik ikke forlader det valgte segment. Kontrollér en enkelt replikeret gæst fra et præcist manifest, gæstens helbredstjek, uændrede kildedata, oprydning og genbrug af rapporten ved genafsendelse. Bestil øvelsen fra gendannelsescenteret, følg den i opgavekøen, og bekræft organisation, adgang og binding til målværtens kvittering. Genstart planlæggeren, redigér planen under en øvelse, og kontrollér bevaret revision, valgte replikapunkter og afhængigheder ved fejl.

## 057 · Quorum og fencing

Forebyg split-brain og samtidige writes.

- Implementering — Implemented
- Test — Ejerskab ved netværksbrud, tab af stemmer, manglende fencing og genoptagelse er testet med tre etcd-medlemmer, Redfish-simulator og virtuelle gæster. Fysisk BMC-validering afventer.
- Afhængigheder — BBHyper Node Agent, inventory, jobs, capability-discovery
- Kompatibilitet — etcd/Raft-stemmer, witness ved behov og dokumenteret fencing
- Rolle — Datacenter Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/58)
- Verifikationsbevis — TestNativeOwnershipQuorum på buildbærbaren brugte tre etcd 3.6.16-processer med mTLS på klientforbindelsen. Prøven afviste et forkert etcd-cluster-id og manglende fencingbevis. Den genoptog samme overdragelse, efter at de to tabte stemmer og senere de afbrudte TCP-forbindelser var gendannet.
- Verifikationsbevis — TestNativeClusterStartup på buildbærbaren brugte BBHypers opstartskommandoer og en rigtig QEMU-proces som uprivilegeret bruger i et isoleret filsystem. Prøven afviste genbrug af opstartsbeviset og opstart fra den tidligere ejer efter en simuleret fencing.
- Verifikationsbevis — TestNativeRedfishFencing på buildbærbaren brugte tre etcd-medlemmer og en lokal Redfish-simulator over HTTPS. Prøven afviste forkert maskinidentitet, forkert strømkonfiguration, viderestilling og en accepteret slukning uden slukket vært. Den godkendte ejerskifte efter to slukkede observationer og genbrugte det afsluttede overdragelses-id uden en ny slukning.
- Verifikationsbevis — TestNativeOwnershipEnrollment på buildbærbaren afprøvede en privat mTLS-konfiguration mod tre etcd-medlemmer, rotation for samme quorum, afvisning af forkert node eller quorum og en efterfølgende VM-ejerskabskontrol.
- Verifikationsbevis — TestNativeQuorumMembership på buildbærbaren brugte fire etcd-processer med mTLS og rollebaseret adgangskontrol. En observatør og en samtidig ændring blev afvist. En indhentet node fik stemmeret, en eksisterende stemme blev erstattet, og et afbrudt medlemsskifte bevarede VM-ejerskabet. Efter lederskifte kunne den nye leder genfinde kvitteringen.
- Verifikationsbevis — TestNativeQuorumNodeService anvendte buildbærbarens Debian 13-systemd og den faktiske Debian-pakke med etcd 3.5.16. En signeret import uden netværk afviste forkert manifest-id. En uprivilegeret tjeneste beholdt medlems-id'et efter genstart og fik stemmeret. Et separat quorum blev startet med den angivne første stemme.
- Verifikationsbevis — TestNativeQuorumObservation bestod med etcd 3.5.16 og 3.6.16 på buildbærbaren. Den viste bekræftet leder og majoritet med værtens læserolle og fjernede medlemslisten, mens to af tre medlemmer var afbrudt. Chrome og PGlite afprøvede dansk og engelsk over management og mTLS-agent, skjulte en fremmed organisations værtsnavn og fjernede en tidligere leder og medlemsliste ved næste observation efter quorumtab.
- Verifikationsbevis — Browser- og databaseprøven afprøvede medlemsændringer gennem management og mTLS-agent, herunder rettigheder, én aktiv opgave pr. klynge og eksplicit genoptagelse. TestNativeQuorumMembership afprøvede med etcd 3.5.16 og 3.6.16, at en automatisk genopretning bevarede en reserveret stemme og kunne genskabe en mistet kvittering for en allerede anvendt ændring.
- Verifikationsbevis — TestNativeQuorumNodeService startede et reserveret medlem gennem systemd på buildbærbaren og bekræftede samme medlems-id ved genforsøg og efter tildeling af stemmeret. Browser- og databaseprøven afprøvede upload gennem management og en mTLS-testagent. Den afviste forkert vært og reservation, gemte materialet krypteret under genforsøg og fjernede den private kopi ved en bekræftet afslutning.
- Verifikationsbevis — TestNativeQuorumNodeService dannede destinationsværtens tre private nøgler i en separat systemd-proces, afviste en ændret reservation og gennemførte tilslutningen med den offentlige fil fra signeringskommandoen. Den slettede de midlertidige nøglekopier ved bekræftet opstart og genbrugte den fuldførte konfiguration efter genstart og tildeling af stemmeret. Chrome og mTLS-testagenten kontrollerede, at et etcd-id over JavaScripts sikre heltalsgrænse nåede uændret frem.
- Verifikationsbevis — Kørsel 49600085710 på 5a48541 bestod TestNativeOwnershipQuorum, TestNativeRedfishFencing, TestNativeHAFencingGate og TestNativeClusterVMFailover. Under afbrudt overdragelse afviste quorum en ny skriver uden gyldigt bevis. Efter ejerskiftet blev den gamle ejers krav afvist. Manuel og automatisk overtagelse samt genstart fra gendannet quorum bestod i det virtuelle miljø.

**Acceptkriterier**

- Afprøv netværkspartition, tab af stemmer og fejlet fencing. Kontrollér, at kun gyldig ejer har skriveadgang i alle sekvenser.

## 058 · Proactive HA

Evakuering ved kritiske hardwarealarmer.

- Implementering — Implemented
- Test — Kritisk RAID-alarm gav stop ved utilstrækkelig reserve og efterfølgende gennemført flytning med simuleret agent i PostgreSQL.
- Afhængigheder — BBHyper Node Agent, inventory, jobs, capability-discovery, hardware-health-provider
- Kompatibilitet — Understøttet helbredstelemetri og egnede migrationsmål
- Rolle — Datacenter Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/59)
- Verifikationsbevis — GitHub Actions 49856516126. Kritisk RAID-alarm gav stop ved utilstrækkelig reserve og efterfølgende gennemført flytning med simuleret agent i PostgreSQL.

**Acceptkriterier**

- Udløs en testalarm fra hardware, verificér proaktiv flytning og valider stop ved utilstrækkelig kapacitet eller inkompatibel destination.

## 059 · Application monitoring

Guest heartbeat og applikations-health checks.

- Implementering — Implemented
- Test — QEMU-gæster med og uden netkort gav adskilte reaktioner på applikationsfejl og mistet QGA-socket. Genopretning og dubletfiltrering blev verificeret.
- Afhængigheder — BBHyper Node Agent, inventory, jobs, capability-discovery
- Kompatibilitet — Tilgængelig guest-agent eller forud godkendt health check
- Rolle — Datacenter Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/60)
- Verifikationsbevis — GitHub Actions 49857471436. QEMU-gæster med og uden netkort gav adskilte reaktioner på applikationsfejl og mistet QGA-socket. Genopretning og dubletfiltrering blev verificeret.

**Acceptkriterier**

- Udløs tab af agent-heartbeat og separat applikationsfejl. Bekræft forskellige hændelser og den konfigurerede reaktion på hver.

## 060 · Failback

Reverse replication og kontrolleret tilbageflytning.

- Implementering — Implemented
- Test — To nodeidentiteter med etcd og QEMU gennemførte overtagelse og tilbageflytning. Nye data fra sekundær blev verificeret på primær. Forkert ejer og ugyldig kontrolværdi blev afvist, og kun én ejer havde skriveret.
- Afhængigheder — BBHyper Node Agent, inventory, jobs, capability-discovery, reverse-replication, fencing
- Kompatibilitet — Reverserbar replikering og sikker, verificeret primærisolering
- Rolle — Datacenter Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/61)
- Verifikationsbevis — GitHub Actions 49934440980. To nodeidentiteter med etcd og QEMU gennemførte overtagelse og tilbageflytning. Nye data fra sekundær blev verificeret på primær. Forkert ejer og ugyldig kontrolværdi blev afvist, og kun én ejer havde skriveret.

**Acceptkriterier**

- Gennemfør failover, skriv nye data på sekundær og failback. Verificér inklusive disse data og bekræft entydigt skriveejerskab.

## 061 · Rolling snapshots

Automatiske snapshots med retention.

- Implementering — Implemented
- Test — Chromium oprettede en snapshotplan på en disponibel, installeret BBHyper-vært. Tre planlagte UTC-intervaller blev gennemført, og planen beholdt de to seneste generationer. Gendannelse fra panelet oprettede en selvstændig VM med den valgte generations diskdata, EFI-variabler og vedvarende TPM-tilstand. VM’en startede og læste de bevarede værdier. Samme gendannelsesanmodning genbrugte job og destination.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, authorization
- Kompatibilitet — Snapshot-understøttet gæst, disk og storage backend
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/62)
- Verifikationsbevis — Chrome med simuleret API ved 1440 og 390 px afprøvede begge destinationsvalg, forkert VM-navn og nulstilling af bekræftelsen ved skift af generation. Mobilprøven indsendte samme VM-id og et separat opgave-id. Begge visninger indsendte også en ny VM.
- Verifikationsbevis — Lokal Chrome med simulerede API-svar viste en ventende snapshotgendannelse i opgavetælleren, skift mellem kopiering, kontrol og registrering samt afslutning. Linux-programmerne er krydskompileret på Windows.
- Verifikationsbevis — Chromium viste VM’ens bevarede snapshotgenerationer på dansk desktop og engelsk mobil mod et simuleret API. Prøven bevarede valget ved genopslag, viste kravet om en stoppet kilde og sendte den valgte generation og dens bekræftede kilderevision. En rolle med læseadgang kunne se generationen uden skrivehandlinger.
- Verifikationsbevis — PostgreSQL-prøven på buildbærbaren kontrollerede genbrug af opgave-id, rettigheder og separat opbevaring for manuelle snapshots. Chromium prøvede oprettelse fra VM-fanen og viste placeringen af lokale snapshots og eksterne backuppunkter mod et simuleret API.
- Verifikationsbevis — TestNativeGuestFilesystemSnapshot oprettede et internt QCOW2-snapshot, verificerede genkørsel med samme opgave-id og læste forskellige filversioner fra snapshot og aktiv disk.
- Verifikationsbevis — Prøven kontrollerede, at kold backup og VMDK-eksport fortsat kopierer den aktive diskvisning, mens det interne snapshot bevares.
- Verifikationsbevis — På buildbærbaren tog en installeret BBHyper-vært med den ændrede compute-binær snapshotet fra den dokumenterede værtskommando. Samme UUID blev genbrugt, og offline-aflæsning bekræftede forskellen mellem snapshot og aktiv disk.
- Verifikationsbevis — Native gendannelse på buildbærbaren læste den bekræftede generation gennem en skrivebeskyttet Unix-socket. Gendannelsen bevarede ejerskabet og snapshottet på en kildedisk med et UID uden for sandkassen. Den nye disk indeholdt generationens ext4-data. En eksisterende destination og et ukendt opgave-id blev afvist.
- Verifikationsbevis — En disponibel, installeret dev.113-vært med den nye compute-binær gendannede den valgte generation fra systemd-VM’ens egen disk. Prøven læste det tidligere ext4-indhold på den gendannede disk og importerede disken som en selvstændig VM med nyt UUID og en kapacitet på 1 GiB.
- Verifikationsbevis — Den native QEMU-prøve kørte tre generationer for én plan og en generation for en anden plan. Retention blev genoptaget efter bekræftelsen af den tredje generation. Første plans to seneste snapshots, den anden plans snapshot og et manuelt snapshot blev bevaret. Genbrug af en udløbet opgave genskabte ingen generation.
- Verifikationsbevis — Den disponible dev.113-installation med den nye compute-binær kørte retention gennem CLI’en, genbrugte en udløbet operation med både kørende og stoppet gæst og gendannede den bevarede generation. Offlinelæsning bekræftede det tidligere ext4-indhold, og VM-import gav den gendannede disk et selvstændigt VM-id.
- Verifikationsbevis — Agentens protokolprøve bekræftede køstatus og en operationsbundet kvittering. En kvittering for en anden plan samt anmodninger rettet mod en forkert vært og uden klientcertifikat blev afvist.
- Verifikationsbevis — Den disponible dev.113-installation med de nye agent- og compute-binærer kørte snapshotretention over mTLS. En forældet revision og genbrug af et opgave-id med en anden retentionværdi blev afvist. Efter tab af resultatfilen, ændring af VM-definitionen og genstart af værtsagenten blev den oprindelige kvittering genoprettet. Den bevarede generation blev gendannet og importeret med et nyt VM-id.
- Verifikationsbevis — En disponibel PostgreSQL-instans på buildbærbaren afprøvede to samtidige planlæggere, efterfølgende intervaller, ventetid for stoppet eller optaget VM, genoptagelse med samme opgave-id og tilbagekaldelse af planejerens rettigheder.
- Verifikationsbevis — Managements HTTP-prøve oprettede en snapshotplan og fulgte kørslen fra PostgreSQL over mTLS til en testagent og tilbage til planens afsluttede status. Prøven afgrænsede kilde-VM’er efter organisation, rettigheder og snapshotunderstøttelse.
- Verifikationsbevis — Produktionsbuildet blev afprøvet i Chrome mod et simuleret API. Planen blev oprettet, pauseret og genaktiveret med korrekt revision. Den uafklarede kørsel blev genoptaget fra Opgaver, og resultatet blev vist efter retur. På mobil forblev tabellen i panelet, og læserollen så ingen skrivehandlinger.
- Verifikationsbevis — Den disponible dev.113-installation på buildbærbaren gendannede en bevaret generation direkte som en selvstændig VM. Den afviste en kørende kilde, en forældet revision, en udløbet generation og genbrug af destinations-id’et med en anden generation. Den nye disk indeholdt generationens ext4-data, kildediskens SHA-256 var uændret, og genforsøg genoprettede VM-definitionen fra den allerede publicerede disk.
- Verifikationsbevis — TestFilesystemSnapshotRestoreBindsDestinationAndGeneration afprøvede køstatus, en gyldig kvittering og afvisning af forkert vært, forkert destinations-id, en kvittering for en anden generation og manglende klientcertifikat.
- Verifikationsbevis — Den disponible dev.113-installation med nye binærer klargjorde systemd-enheden ved agentopstart. Den gendannede generationen over mTLS, afviste ændrede parametre og genoprettede VM-definition og samme kvittering efter agentgenstart og tab af resultatfilen. Diskprøven bekræftede den tidligere ext4-markør samt uændrede checksums på kilden og den første gendannede disk.
- Verifikationsbevis — PostgreSQL-prøven på buildbærbaren afviste en bruger med tilbagekaldt tilladelse før afsendelse, fastholdt reservationen af kilde-VM’en ved et uafklaret svar og genoptog samme generation og VM-id. Managements HTTP-prøve afviste en kørende kilde, gammel revision, manglende CSRF-token og en anden organisation. Den fulgte samme gendannelse over mTLS til en testagent efter et afbrudt svar.
- Verifikationsbevis — Chrome mod produktionsbuild og simuleret API viste generation, destination og gendannelsesstatus. Prøven genoptog opgaven med samme id og viste afsluttet status. Engelsk mobilvisning skjulte genoptagelsen for læseren.
- Verifikationsbevis — Managements HTTP-prøve med PostgreSQL og en mTLS-testagent returnerede kun generationen med en kvittering fra den rigtige plan. Prøven hentede kilde-VM’ens aktuelle strømtilstand og afviste adgang fra en anden organisation og fra en rolle uden backuplæsning.
- Verifikationsbevis — Den disponible dev.113-installation med nye agent- og compute-binærer på buildbærbaren returnerede over mTLS den bevarede generation for en kørende, pauseret og stoppet VM. Den udelod en udløbet generation, et manuelt snapshot og en anden plans generation. Den stoppede kilde havde et ikke-root disk-UID. Efter katalogopslaget bekræftede prøven gendannelse og tidligere ext4-indhold.
- Verifikationsbevis — Chrome mod produktionsbuild og simuleret API valgte en ældre generation og krævede en stoppet kilde. Ved genforsøg efter en fejl blev det samme opgave-id sendt. Prøven genåbnede generationen og genoptog opgaven fra backupvisningen. En bruger med opgaveadgang kom direkte til opgavedetaljerne.
- Verifikationsbevis — Den native BIOS-prøve på buildbærbaren genskabte en mistet kvittering med samme QEMU-snapshot-id, fjernede en udløbet generations private data og bekræftede uændret snapshotkatalog efter diskeksport og gendannelse.
- Verifikationsbevis — På en disponibel dev.113-installation med de nye værtsbinærer ændrede kilde-VM’en en EFI-variabel, en vedvarende TPM-værdi og indhold på sin ext4-disk efter den bevarede generation. Gendannelse via mTLS oprettede en ny VM med samme firmwarefiler og den tidligere RAM-indstilling. Den startede som UEFI-gæst og læste den oprindelige EFI-variabel og TPM-værdi. Offlinelæsning af destinationsdisken bekræftede det tidligere ext4-indhold.
- Verifikationsbevis — På buildbærbaren oprettede Chromium en plan med tre almindelige cron-kørsler med ét minuts mellemrum på en disponibel dev.113-installation med aktuelle management-, agent- og compute-binærer og aktuelt webpanel. Management og QCOW2 viste kun de to bevarede generationer, og den udløbne generations firmwarefiler var fjernet. Browseren valgte den ældste bevarede generation og fulgte gendannelsen i Opgaver. Prøven bekræftede genbrug af opgaven, uændret kildedisk, tidligere ext4-indhold og opstart med de tidligere EFI- og TPM-værdier.
- Verifikationsbevis — TestReadQCOW2SnapshotTable afviser en afkortet post og læser en gyldig tabel, der ender ved det sidste snapshotnavn. QEMU 10.0.13 producerede denne diskstruktur gennem den almindelige QMP-snapshotkommando.
- Verifikationsbevis — På gamer-pc’en gendannede en disponibel dev.113-installation med agent- og compute-binærer fra 103695e en snapshotgeneration efter fjernelse af netkortene fra kilden. Den nye VM beholdt to frakoblede netkort med de gemte pladser og modeller. Den installerede prøve bestod også over mTLS og startede UEFI-gæsten med de gemte EFI- og TPM-værdier.

**Acceptkriterier**

- Kør snapshots gennem flere planlagte intervaller, kontroller retention og gendan en valgt generation med dens afhængigheder.

## 062 · Incremental backup

CBT, deduplikering og komprimering.

- Implementering — Implemented
- Test — Backupjob for en VM med QCOW2-systemdisk bruger separate ændringskort og fuld fallback pr. understøttet disk. Nulstilling kan vælges pr. disk. Datadiske med interne snapshots gemmes som fulde QCOW2-filer. Repositorylaget gemmer, kopierer og gendanner komprimerede, deduplikerede blokke. Flere diske i samme punkt er verificeret med den native backupmotor, arkivimport og gendannelse på en disponibel vært.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, authorization
- Kompatibilitet — Valid QEMU-dirty-bitmap eller backend med dokumenterede ændringsdata
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/63)
- Verifikationsbevis — En disponibel QEMU 10.0.13-prøve på buildbærbaren udlæste de to forventede ændrede diskintervaller og afviste et inkonsistent ændringskort efter et tvunget stop. En fuld fallback-kopi matchede kilden.
- Verifikationsbevis — TestChunkedDiskBackup læste kun den ændrede diskblok ved en inkrementel repositoryopdatering, gendannede disken byte for byte og afviste en manglende blok. Skriveren genskabte derefter den manglende blok med en fuld scanning.
- Verifikationsbevis — TestChunkedDiskOffsiteRoundTrip verificerede import af et krypteret arkiv med komprimerede blokke, genbrug af dubletter, samme manifestdigest og identiske diskdata på målet.
- Verifikationsbevis — TestNativeChunkedBackupDiskRestore bestod på buildbærbaren med QEMU og Bubblewrap. BBHypers diskgendannelse publicerede en selvstændig QCOW2-disk, der matchede kilden byte for byte, og afviste en allerede optaget destination.
- Verifikationsbevis — TestNativeScheduledBackupCBT kørte den almindelige værtsbackup på buildbærbaren med systemd, QEMU, Bubblewrap og nbdinfo. En disk med ikke-root-ejerskab fik først en fuld backup, dernæst en inkrementel backup og til sidst fuld fallback efter deaktivering af ændringskortet. Samme backup-id genbrugte den tidligere kvittering. QEMU sammenlignede begge gendannelser byte for byte.
- Verifikationsbevis — En disponibel, installeret Debian 13-vært med BBHyper-agent og PostgreSQL tog fuld backup, inkrementel backup og fuld fallback gennem management-API’et. Agenten rapporterede sporingens faktiske tilstand uden D-Bus. Begge gendannede diske matchede kilden i qemu-img compare, og EFI- og TPM-filerne matchede byte for byte.
- Verifikationsbevis — Manuel nulstilling i #194 bevarede et fremmed ændringskort og tidligere gendannelsespunkter, afviste en forældet nulstilling efter nye kort og udløste en fuld backup på næste kørsel. Den native test brugte en stoppet og en kørende QEMU-VM, og PostgreSQL-prøven verificerede autorisation og revisionslog.
- Verifikationsbevis — En Chromium-prøve mod en disponibel installeret vært verificerede, at Annullér ikke sender en ændring, og at bekræftelse nulstiller sporingen og giver én revisionspost. Derefter gennemførte værten en fuld backup og gendannede disk, EFI og TPM med samme indhold som kilden.
- Verifikationsbevis — En disponibel, installeret dev.113-vært på buildbærbaren modtog den signerede dev.116-testpakke gennem sin eksisterende updater. Værten krævede godkendelse af konfigurationsændringer og startede på dev.116 uden libnbd-bin. Backup gennem den installerede agent var inkrementel efter en kendt diskændring og faldt sikkert tilbage til fuld backup efter invalidation. QEMU sammenlignede begge diske med kilden, og EFI og TPM matchede byte for byte.
- Verifikationsbevis — På Gamer-PC’ens isolerede vært gendannede samme gendannelsespunkt den inkrementelle QCOW2-systemdisk og den fulde kopi af en frakoblet datadisk. QEMU sammenlignede diskindholdet med begge kilder. mTLS-testen bevarede disk-id og kopitype. Chrome med simuleret API viste status ved hver disk og bekræftede systemdiskens nulstilling på dansk desktop og engelsk mobil.
- Verifikationsbevis — Den native flerdisksprøve på Gamer-PC’en gendannede en inkrementel datadisk enkeltvis og som del af en ny VM. Afvisning af systemdiskens ændringskort udløste fuld backup af systemdisken, mens datadisken forblev inkrementel. Et internt snapshot udløste fuld QCOW2-kopi af datadisken. Repositoryprøven læste kun det ændrede blokinterval, importerede det krypterede arkiv uden basispunkt og verificerede data igen efter blokoprydning.
- Verifikationsbevis — Den installerede systemd-vært på Gamer-PC’en nulstillede en monteret QCOW2-datadisk offline og via QMP under drift. Begge nulstillinger bevarede systemdiskens ændringskort. Backupprøven verificerede fuld læsning af den nulstillede disk samtidig med fortsat inkrementel backup af systemdisken. PostgreSQL-prøven verificerede rettigheder, CSRF og revisionsloggen for det berørte disk-id. Chrome med simuleret API verificerede valget og bekræftelsen på dansk desktop og engelsk mobil.
- Verifikationsbevis — På en isoleret KVM-vært med to monterede ext4-lagre fortsatte begge QCOW2-diske inkrementelt efter offline- og liveflytning. QEMU sammenlignede gendannelserne med kilderne. En kopieret markør blev afvist på en ny inode. En beskadiget markør udløste en fuld læsning af den berørte disk og satte derefter en ny sporingsidentitet.

**Acceptkriterier**

- Kør fuld og inkrementel backup, ændr kendte blokke, bekræft deduplikering og komprimering og sammenlign gendannede data. Nulstil én QCOW2-datadisk, kontrollér revisionsloggen og verificér, at den anden disk fortsætter inkrementelt. Flyt QCOW2-system- og datadiske mellem kompatible lagre offline og under drift. Sammenlign inkrementelle gendannelser og verificér fuld fallback ved en ugyldig sporingsidentitet.

## 063 · Backup verification

Kontrol af backupdata og checksums.

- Implementering — Implemented
- Test — Værtskonsol og webpanel kontrollerer manifest, deklarerede filer og diskblokke i lokale VM-backupper og krypterede kopier på SFTP, NFS, SMB, S3 og WebDAV. Værtstjenesten og fejl ved beskadigede arkiver er verificeret på en disponibel installeret Debian 13-vært for de lokale og monterede mål. Planlagte backupjob verificerer det primære punkt, før kopiering og gendannelsestest kan starte.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, authorization
- Kompatibilitet — Gyldigt backupmanifest og tilgængelige data samt nøgler
- Rolle — Backup Administrator
- Verificerede versioner — 0.1.0-dev.117, 0.1.0-dev.118
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/64)
- Verifikationsbevis — TestNativeVMBackup på en disponibel Debian 13-node afviste ændrede disk- og manifestbytes og verificerede en intakt backup. Prøven afviste gendannelse af den beskadigede disk uden at registrere en VM.
- Verifikationsbevis — En disponibel Debian 13-node kørte den installerede systemd-tjeneste og gemte en kvittering. Den afviste forkert manifestdigest og ændrede diskbytes og genbrugte kvitteringen for samme opgave-id. Managementprøven med PGlite og mTLS afprøvede køstatus, afvisning efter organisation og rettighed samt både et afsluttet og et fejlet resultat.
- Verifikationsbevis — Prøver på buildbærbaren læste en krypteret SFTP-backup uden at oprette et lokalt gendannelsespunkt. Prøverne afviste ændrede diskblokke og et ændret manifest i særskilt krypterede testarkiver. Managementprøven med PostgreSQL og mTLS afprøvede capability, rettigheder, CSRF, organisationsadskillelse, genafsendelse og en kvittering adskilt fra lokal verifikation. Chromium afprøvede visning og genafstemning mod et simuleret API.
- Verifikationsbevis — En disponibel, installeret Debian 13-vært på buildbærbaren brugte den aktuelle agent til at klargøre off-site-verifikationstjenesten. CLI og systemd verificerede en krypteret SFTP-kopi fra en SFTP-server samt kopier på monterede NFS 4.2- og krypterede SMB 3.1.1-mål. Monteringsprøven afviste beskadigede arkiver og genbrugte kvitteringen ved samme opgave-id. Den almindelige planprøve bekræftede, at en verifikationsfejl afbrød kæden før kopiering.
- Verifikationsbevis — S3-prøven verificerede det låste punkt efter nyere objektversioner og slettemarkører. TestNativeWebDAVRepository verificerede og hentede samme krypterede punkt over HTTPS med uændret manifest og samme diskindhold.

**Acceptkriterier**

- Verificér samtlige data i en backup. Manipulér en blok og et manifest i et testrepository og kontrollér detektion og korrekt afslagsstatus.

## 064 · Restore

Gendan VM, virtuel disk eller enkelte filer.

- Implementering — Implemented
- Test — Værtskonsol og webpanel kan gendanne en hel VM som ny VM på samme vært med valg af portgruppe for hvert netkort. Værtskonsollen kan gendanne systemdisken eller en valgt datadisk som en selvstændig QCOW2. Fra et lokalt backuplager kan konsollen bruge lagerets UUID og gendannelsespunktets SHA-256 ved disk- og filgendannelse. Konsollen kan desuden montere et filsystem fra den verificerede systemdisk eller en valgt datadisk skrivebeskyttet på værten, mens kommandoen kører. Gendannelsesguiden kan starte, genfinde og afslutte en tidsbegrænset montering på værten for den godkendte bruger. Panelet kan gendanne en valgt disk fra en lokal backup til værtens diskimportområde eller et valgt, tilgængeligt lokalt lager. Den samme funktion kan hente en krypteret offsite-backup med kendt punkt-id og manifest, verificere kilden og udtrække systemdisken eller en valgt datadisk. Fra en bevaret selvstændig QCOW2-disk kan konsollen liste filsystemer og hente enkelte filer uden VM-konfiguration. Afprøvede gæstefilsystemer er ext4, NTFS, FAT, exFAT, XFS og Btrfs samt ext4 på LVM. Panelet kan vise filsystemer og mapper fra en bevaret selvstændig QCOW2-disk eller fra systemdisken og de registrerede datadiske i et lokalt gendannelsespunkt og hente en valgt almindelig fil i den aktive session. Panelet kan desuden klargøre en krypteret offsite-backup midlertidigt, gennemse den valgte disks filsystem og hente en enkelt fil. Panelet kan bestille en ny VM på en anden vært i samme organisation fra et registreret backup-lager med en kopi af samme punkt. Brugeren kan registrere det samme krypterede backupmål på destinationsværten uden at forlade gendannelsespunktet. En krypteret kopi verificeres på destinationen, som gendanner system- og datadiske, fjerner den dekrypterede arbejdskopi og gemmer resultatet. Dev.148 er afprøvet mellem to installerede BBHyper-værter med en krypteret OpenSSH SFTP-kopi. Den gendannede VM startede fra disken, og systemdisk, datadisk, separat QCOW2 og en hentet fil matchede deres kilder. For systemdisken kan operatøren vælge en verificeret OpenZFS-pulje på destinationsværten eller lokal QCOW2. Ved gendannelse som ny VM skriver blokbaserede backups systemdisken direkte til puljen. En administrator kan godkende overskrivning af en stoppet VM med lokal QCOW2 eller en OpenZFS-systemdisk. Værtskonsollen og webpanelet kan gendanne en ny VM med datadiske på et valgt monteret lokalt lager. Panelet viser destinationsværtens lagre. Lageret genkendes ved genmontering, og et andet filsystem på samme sti blokerer opstart. Ved godkendt overskrivning beholder datadiske på de samme SCSI-pladser deres monterede lager. En afbrudt udskiftning blokerer opstart indtil lageret er genmonteret og skiftet færdiggjort.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, authorization
- Kompatibilitet — Forstået backupformat, understøttet filsystem og destinationslager
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/65)
- Verifikationsbevis — Chrome med simuleret API ved 1440 og 390 px afprøvede begge destinationsvalg, forkert VM-navn og nulstilling af bekræftelsen ved skift af generation. Mobilprøven indsendte samme VM-id og et separat opgave-id. Begge visninger indsendte også en ny VM.
- Verifikationsbevis — TestNativeVMBackup sammenlignede den gendannede disk med den oprindelige RAW-testdisk via QEMU og læste den gendannede BIOS-gæsts serielle bootmarkør i Debian 13. En separat UEFI-VM med swtpm fik EFI- og TPM-tilstanden tilbage byte for byte.
- Verifikationsbevis — Den lokale restore-disk-kommando skrev en selvstændig QCOW2 til en separat mappe. QEMU sammenlignede diskindholdet med den oprindelige disk. CLI-prøven afviste forkert manifestdigest samt optaget fil eller link og bekræftede, at backupen og VM-inventaret var uændrede.
- Verifikationsbevis — På Gamer-PC’en gendannede TestNativeBackupDataDiskFileRecovery datadiske på 1 og 2 GiB til separate QCOW2-filer og sammenlignede hver med dens RAW-kilde i QEMU. Værtskommandoen brugte lagerets UUID og manifestets SHA-256. Den afviste en ukendt disk, forkert manifest og to samtidige kildevalg. Prøven bevarede en optaget destination, kontrollerede fravær af resultat efter afbrydelse og verificerede backupen igen.
- Verifikationsbevis — På Gamer-PC’en gendannede værtsprøven en valgt datadisk til diskimport og sammenlignede resultatet med RAW-kilden. Den genbrugte samme fil efter en mistet kvittering og afviste ændret kilde, forkert manifest og et symbolsk destinationslink. Managementprøven med PostgreSQL, Redis og mTLS afprøvede tilladelser, CSRF, organisationer, genforsøg og jobresultater. Chromium med simuleret API afprøvede dansk desktop og engelsk mobil, herunder samme opgave-id ved genforsøg og udfyldt diskimport.
- Verifikationsbevis — På Gamer-PC’ens ext4-lager afviste værtsprøven et symbolsk link, en udskiftet monteringsidentitet og en mappe med åben adgang. Managementprøven med PostgreSQL og mTLS kontrollerede, hvem der kan se destinationslagrene og hvilket lager kvitteringen angiver. Chromium med simuleret API afprøvede lagerlisten og den fulde sti på dansk desktop og engelsk mobil.
- Verifikationsbevis — En frisk offline testinstallation på Gamer-PC’en gendannede en datadisk via HTTPS til et emuleret USB-lager med ext4. QEMU sammenlignede den med RAW-kilden. Efter afmontering af samme lager fik det tidligere lager-id en lagerfejl, og prøven bekræftede, at der ikke blev oprettet en disk på værten.
- Verifikationsbevis — GitHub Actions 46888814138 afprøvede commit 9cc4172 på Debian 13 med KVM. Prøven listede mapper og sammenlignede filbytes og SHA-256 fra NTFS, FAT, exFAT, XFS, Btrfs og ext4 på LVM. Den særskilte ext4-prøve uden LVM afprøvede et navn med Unicode og linjeskift, en optaget destination, et symbolsk link og en tom fil via den byggede restore-file-kommando. Begge prøver verificerede backupen igen.
- Verifikationsbevis — I en disponibel Debian 13-test på gamer-PC’en monterede den byggede værtskommando ext4 fra en QCOW2-systemdisk, en blokbaseret systemdisk og en valgt datadisk. Filerne matchede kilden. Prøven afviste forældet manifest, skrivning og åbning af et symbolsk link. Efter SIGTERM forsvandt monteringen og dens private mappe, og backupens integritetskontrol bestod.
- Verifikationsbevis — På gamer-PC’ens disponible dev.148-installation monterede Chromium et lokalt ext4-punkt i det faktiske webpanel. Værtskonsollen bekræftede filen og skrivebeskyttede monteringsflag. Panelet fandt samme sti efter genstart af agenten og genindlæsning og fjernede monteringen. En systemd-prøve kontrollerede automatisk udløb. Managementprøven med PostgreSQL, Redis og mTLS afprøvede separat ejerskab, auditloggen og offsite-klargøringsbinding.
- Verifikationsbevis — En disponibel Debian 13-node gendannede via systemd, sammenlignede den nye disk med QEMU og læste BIOS-gæstens serielle bootmarkør. Prøven afviste forkert digest og portgrupperevision og genbrugte disken efter en fjernet kvittering. Managementprøven med PGlite og mTLS afprøvede tilladelser, omvalg af portgruppe og opdatering af inventaret.
- Verifikationsbevis — TestNativeBackupRestoreMappedAdapters på udviklingsmaskinen gendannede en QCOW2 med samme indhold som kildedisken, bevarede to netkort med faste pladser, genererede ny MAC-adresse og afviste en ændret portgruppe. Den gendannede gæst startede med begge frakoblede netkort synlige i QEMU. Chromium med simuleret API afprøvede individuelle netværksvalg og gentagelse af samme bestilling på dansk desktop og engelsk mobil.
- Verifikationsbevis — Gamer-PC’en læste et ext4-filsystem og hentede en fil fra en selvstændig QCOW2-disk ejet af et tidligere VM-bruger-id. Den native prøve og værtskommandoen bekræftede uændret kildedisk. Prøven afviste forældet revision, optaget destination og symbolsk link.
- Verifikationsbevis — På Gamer-PC’en afprøvede Chromium filbrowseren på dansk desktop og engelsk mobil gennem et simuleret API. PostgreSQL-prøven afprøvede adgang til værtsagenten over mTLS og afviste forkert organisation og rolle, manglende CSRF, forældet diskrevision og ugyldig gæstesti.
- Verifikationsbevis — På Gamer-PC’en gemte Chromium de forventede binære bytes på dansk desktop og engelsk mobil. PostgreSQL og Redis afprøvede et downloadlink over management og mTLS. Prøven afviste den samme brugers anden session og en fremmed organisation og verificerede en genoptaget del af filen.
- Verifikationsbevis — På Gamer-PC’en bestod HTTPS-prøven på en installeret BBHyper-vært. Den afviste download uden login, hentede en fil fra en bevaret ext4-gæstedisk, kontrollerede SHA-256 og et byteinterval og bekræftede uændret kildedisk. Den særskilte systemd-prøve stoppede læseprocessen ved et afbrudt kald.
- Verifikationsbevis — TestBackupCatalogOrganizationAccess brugte PostgreSQL, Redis og to mTLS-testagenter på Gamer-PC’en. Den nye VM blev registreret hos destinationsagenten med destinationens portgruppe og backup-lager. Prøven afviste en anden organisation, en læserrolle og en forældet portgrupperevision. Chromium afprøvede valg af destinationsvært, lager og netkort med et simuleret API på dansk desktop og engelsk mobil.
- Verifikationsbevis — TestNativeManagedSFTPBackup på Gamer-PC’en registrerede et allerede fyldt OpenSSH-lager med samme id og separate loginoplysninger. Et andet lager-id blev afvist, og den anden værtskonfiguration verificerede og hentede det oprindelige manifest og dets data. Chromium med simuleret API bevarede id og manifest ved registrering fra gendannelsesdialogen og ved manuelt genbrug af id på dansk desktop og engelsk mobil.
- Verifikationsbevis — På gamer-PC’en registrerede Chromium samme OpenSSH SFTP-mål fra gendannelsesdialogen mellem to værter installeret fra det signerede dev.148-image. Management og destinationsagenten brugte mTLS. QEMU sammenlignede systemdisk, datadisk og en separat gendannet QCOW2 med kilden. Fildownloaden matchede 32.787 byte og SHA-256, og den gendannede gæst svarede fra systemdisken via serieporten.
- Verifikationsbevis — På gamer-PC’en valgte Chromium en OpenZFS-pulje på en separat installeret destinationsvært og gendannede fra en krypteret OpenSSH SFTP-kopi. Ukendt pulje blev afvist. QEMU sammenlignede systemvolumen og den lokale datadisk med kilden. Gæsten startede fra volumenet og genforsøg uden de gemte jobkvitteringer beholdt samme volumen-GUID og diskbytes. Værtskonsollens gendannelse fra lokal backup bevarede samme volumen ved gentagelse og afviste ændret bestilling med samme VM-id.
- Verifikationsbevis — På gamer-PC’en afbrød TestBackupReplacementRecoversPublication VM-udskiftningen før og efter mappeudveksling, efter definitionsskift og efter oprydning. Prøven bekræftede opstartsspærringen, gendannet diskindhold og korrekt frigivelse. En forkert stagingmappe bevarede den oprindelige disk og spærringen.
- Verifikationsbevis — På en disponibel KVM-vært installeret fra dev.148 afprøvede gamer-PC’en godkendt overskrivning fra værtskonsollen. QEMU sammenlignede systemdisk og datadisk med deres RAW-kilder. Samme VM-id startede og svarede fra den gendannede disk. Gentagelse bevarede inoden. En kørende eller slettebeskyttet mål-VM, manglende godkendelse, en ændret revision og snapshots blev afvist.
- Verifikationsbevis — På gamer-PC’en afprøvede PostgreSQL, Redis og to mTLS-testagenter godkendt overskrivning fra webpanelets API. Prøven afviste forkert navn, forældet revision, manglende rolle eller CSRF og en parallel bestilling. Efter uafklaret resultat genoptog panelet samme opgave-id. Chromium med simuleret API afprøvede den fornyede godkendelse og genoptagelse på dansk desktop og engelsk mobil.
- Verifikationsbevis — På gamer-PC’ens disponible dev.148-installation bestilte Chromium godkendt overskrivning i det faktiske webpanel. Management, agent og systemd gendannede den eksisterende VM. QEMU bekræftede begge diske, og gæsten startede. Med værtskvitteringen fjernet og backupmålet frakoblet genskabte samme job kvitteringen med samme disk og VM-id.
- Verifikationsbevis — På gamer-PC’ens disponible dev.148-installation overskrev Chromium en stoppet VM med en systemdisk på et to-diskes OpenZFS-spejl. QEMU bekræftede system- og datadisk, og gæsten startede med samme VM-id fra det nye volumen på samme pulje. Samme job genskabte kvitteringen uden backupmålet og bevarede volumen-GUID. Den native OpenZFS-prøve afviste snapshots og forkert godkendelse og genoptog skiftet ved begge navneskift.
- Verifikationsbevis — På gamer-PC’ens disponible dev.148-installation gendannede TestNativeChunkedRestoreToZFSWithLimitedLocalSpace en blokbaseret systemdisk på 1 GiB med 80 MiB ukomprimerbare data. VM-state lå på en tmpfs med 64 MiB. Da den afsluttende blok manglede, ryddede gendannelsen det klargjorte volumen før registrering. Efter genforsøg bekræftede QEMU alle rå diskbytes, og gentagelse bevarede volumen-GUID.
- Verifikationsbevis — På gamer-PC’ens disponible dev.148-installation gendannede værtskonsollen to datadiske til det valgte ext4-lager. QEMU sammenlignede diske med RAW-kilderne og bekræftede SCSI-plads 1 og 3 efter opstart. Prøven tog og verificerede en ny backup, afviste et andet filsystem på samme sti, genstartede gæsten fra de oprindelige diske efter genmontering og gentog fjernelse af datadiskene.
- Verifikationsbevis — På gamer-PC’ens disponible dev.148-installation valgte Chromium et monteret ext4-lager i gendannelsesguiden. Management og agent gemte lager-id’et i opgaven og kvitteringen. QEMU sammenlignede systemdisk og datadisk med deres RAW-kilder, og gæsten svarede på serieporten. PostgreSQL- og Redis-prøven afprøvede to mTLS-testagenter, afviste den anden værts lager og skjulte et forsvundet lager. Chromium med simuleret API afprøvede værtskift og genvalg efter konflikt på dansk desktop og engelsk mobil.
- Verifikationsbevis — På gamer-PC’ens disponible værtsinstallation fra dev.148 godkendte Chromium overskrivning med en monteret ext4-datadisk og en OpenZFS-systemdisk. QEMU sammenlignede begge diske med kilderne og startede samme VM-id. Samme job bevarede diskens inode og systemvolumenets GUID, da backupmålet var fjernet. En separat native prøve afmonterede datalageret efter konfigurationsskiftet, afviste opstart og verificerede pladsfordeling og data efter genmontering.
- Verifikationsbevis — Kørsel 49602048497 på bb6a739 omfattede TestBackupReplacementConsent, TestNativeRestoreVMWithMountedDataDisks og TestNativeMountedReplacementRecoversAfterDefinition. Forkert id, navn, revision, en kørende eller beskyttet VM og utilstrækkelige rettigheder gav ingen job. Gentaget godkendelse gav ét job. KVM-kørsel 49590121166 sammenlignede filer og diskindhold fra et backuppunkt på to mål. Den tidligere installerede prøve på dev.148 bekræftede også VM-opstart.

**Acceptkriterier**

- Gendan en hel VM, en disk og enkelte filer til forskellige godkendte placeringer. Verificér data og boot samt eksplicit godkendelse af overskrivning.

## 065 · Restore health check

Automatisk gendannelse og opstartstest.

- Implementering — Implemented
- Test — Planlægning, isoleret opstart, gæsteagent, applikationskontrol og oprydning er verificeret. Rapporten viser hvert trin separat. Den udvidede regressionsprøve dækker backup med en allerede aktiveret QEMU Guest Agent.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, authorization, isolated-test-network
- Kompatibilitet — Isoleret testnetværk, kompatibel VM og helbredskontrol
- Rolle — Backup Administrator
- Verificerede versioner — 0.1.0-dev.118, 0.1.0-dev.119
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/66)
- Verifikationsbevis — GitHub Actions 46891222618 afprøvede commit ad62c6e på Debian 13 med KVM og en BIOS-gæst med QEMU Guest Agent. Testgæsten havde ny MAC og kunne ikke nå en lyttende tjeneste på værten. En applikationsfejl bevarede den selvstændige status for bestået VM-gendannelse.
- Verifikationsbevis — CI 47684615067 startede en isoleret KVM-testkopi fra en backup med gæsteagenten aktiveret. Den almindelige QEMU-kanal var tilgængelig til kontrol af gæst og applikation, og prøven bekræftede isolation og oprydning. Alle seks job i gendannelseskørslen bestod.
- Verifikationsbevis — Samme kørsel afviste en beskadiget backup og afprøvede en intakt disk, hvor opstart og gæsteagent aldrig blev bekræftet. Arbejdsområdet blev tømt, og test-results læste gemte rapporter via den byggede CLI.
- Verifikationsbevis — Managementprøven over mTLS med PGlite afprøvede adgang, CSRF, organisation, jobgentagelse og afvisning af en ekstra test på samme vært. Den bevarede en bestået opstart ved applikationsfejl. Chrome afprøvede indsendelse og opdatering af rapportlisten med testdata.
- Verifikationsbevis — TestNativeBackupCheckJournal bestod på en disponibel Debian 13-node med systemd og indlejret KVM. Tjenesten afviste et ændret manifest, startede testgæster med QEMU Guest Agent, skelnede mellem bestået opstart og fejlet applikationskontrol, genbrugte den publicerede rapport og fjernede arbejdsfilerne.
- Verifikationsbevis — Planlægningsprøven med PGlite afprøvede fast interval, en travl eller utilgængelig vært, udløbet lease, pause under opslag, deduplikering og bortfald af adgang. Managementprøven oprettede et testjob fra en gemt plan gennem katalog og jobkø over mTLS med en testagent.
- Verifikationsbevis — På Debian 13 valgte det native backupkatalog seneste læsbare punkt for den valgte VM, selv om en anden VM havde en nyere backup. Chrome afprøvede oprettelse og pause af en plan samt visning af jobstatus med testdata.
- Verifikationsbevis — TestNativeSFTPRestoreCheck bestod på en disponibel Debian 13-node med systemd, OpenSSH og indlejret KVM. Tjenesten startede en isoleret gæst fra SFTP-kopien uden adgang til det oprindelige backupmål, kontrollerede gæsteagent og applikation, fjernede midlertidige filer, afviste beskadiget ciphertext før opstart og genbrugte en gemt rapport efter mistet kvittering.
- Verifikationsbevis — TestNativeNFSRestoreCheck bestod med NFSv4.2, root_squash, systemd og indlejret KVM på Debian 13. Tjenesten startede en isoleret gæst fra kopien med det oprindelige backupmål utilgængeligt, kontrollerede gæsteagent og applikation, ryddede op, afviste beskadiget ciphertext og genbrugte den tidligere rapport.
- Verifikationsbevis — TestNativeSMBRestoreCheck bestod med Samba, krypteret SMB 3.1.1, systemd og indlejret KVM på Debian 13. Værten startede en isoleret gæst fra kopien, mens originalen var utilgængelig. Prøven bekræftede gæsteagent, applikation, oprydning, afvisning af beskadiget ciphertext før opstart og genbrug af den gemte rapport.
- Verifikationsbevis — Den bærbare bestod TestScheduledBackupChecks mod PostgreSQL og TestNativeRestoreHealthCheck med KVM fra dev.118-kilden. [Tilsvarende native prøve i GitHub Actions](https://github.com/skovhuus1/BBhyper/actions/runs/47391752337/job/145246663985).

**Acceptkriterier**

- Gendan test-VM automatisk, verificér boot og gæsteservice, mål isolation, registrér separate verifikationstrin og fjern tildelte testressourcer.

## 066 · Immutable backup

Tidslåste backups på understøttet storage.

- Implementering — Implemented
- Test — S3 Object Lock i COMPLIANCE-tilstand er verificeret på en installeret vært. Almindelig SFTP rapporterer ingen tidslås. Særskilt WORM-lager afventer.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, authorization, storage-enforced-retention
- Kompatibilitet — S3 Object Lock, WORM eller tilsvarende reel slettebeskyttelse
- Rolle — Backup Administrator
- Verificerede versioner — 0.1.0-dev.118, 0.1.0-dev.119
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/67)
- Verifikationsbevis — TestNativeImmutableS3Backup afviste sletning og forkortelse af retention for arkiv, gendannelsesreference og repository-id. Efter nyere versioner og slettemarkører kunne samme backup verificeres og gendannes med det oprindelige manifest. En bucket uden Object Lock blev afvist.
- Verifikationsbevis — GitHub Actions 47365250185 installerede BBHyper, registrerede MinIO og kopierede et faktisk VM-gendannelsespunkt. Prøven afviste direkte sletning af tre objektversioner med COMPLIANCE-lås.
- Verifikationsbevis — Den versionsbundne ISO-prøve i dev.119 kontrollerede, at sletning af de låste versioner blev afvist. [Installeret MinIO-prøve](https://github.com/skovhuus1/BBhyper/actions/runs/47405431323/job/145294822880).
- Verifikationsbevis — En lokal prøve af S3-fixturens HTTP-kontrol verificerede en accepteret kopi, en struktureret 409-fejlkode og en afvisning uden JSON. Loggen medtog fejltrin og kode og bevarede selve svarteksten i fixturens midlertidige arbejdsmappe.
- Verifikationsbevis — Den native OpenSSH-prøve gennemførte en almindelig kopiering og bekræftede, at kvitteringen var uden beskyttelsesdato. [SFTP-prøve](https://github.com/skovhuus1/BBhyper/actions/runs/47399527313/job/145273879162).

**Acceptkriterier**

- Forsøg ændring og sletning af låst recovery point før udløb på en understøttet destination. Kontrollér korrekt capability på en almindelig filserver.

## 067 · Off-site backup

Krypteret backup til anden lokation.

- Implementering — Implemented
- Test — Krypteret fjernbackup og gendannelse er verificeret med separate, isolerede testmiljøer. S3-prøven afprøvede TLS-tillid, krypteret lagring og uafhængig gendannelse.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, authorization
- Kompatibilitet — Krypteringsnøgle og separat godkendt fjernplacering
- Rolle — Backup Administrator
- Verificerede versioner — 0.1.0-dev.119
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/68)
- Verifikationsbevis — Debian 13-prøven brugte OpenSSH SFTP-subsystemet og en anden gendannelseskonfiguration med egen loginfil. Den afviste forkert serverfingeraftryk, forkert age-nøgle og ændret ciphertext før publicering.
- Verifikationsbevis — Værtsprøven registrerede målet med CLI, verificerede en eksisterende SFTP-kopi gennem den installerede systemd-tjeneste og hentede punktet til et særskilt lokalt repository med recovery-CLI’en.
- Verifikationsbevis — Debian 13-prøven gemte en krypteret kopi over NFSv4.2 og hentede den til et nyt lokalt backupmål efter at have flyttet det oprindelige mål. Gendannelsen bevarede samme manifest og checksums.
- Verifikationsbevis — Samba og Linux CIFS på samme disponible Debian 13-node gemte den krypterede kopi i sharets valgte undermappe og hentede den til lokal gendannelse med samme manifest og verificerede checksums.
- Verifikationsbevis — En isoleret MinIO-server over HTTPS på buildbærbaren gemte et krypteret arkiv i flere dele og gendannede det til et særskilt lokalt repository. Gendannelsen bevarede det oprindelige manifest og dets checksums.
- Verifikationsbevis — MinIO afviste forbindelse uden den betroede CA. Den versionsbundne krypterede kopi blev gendannet på et system uden netværk, og diskens SHA-256 matchede. Prøven bestod på den bærbare og i GitHub Actions. [S3 og isoleret gendannelse](https://github.com/skovhuus1/BBhyper/actions/runs/47400055831/job/145275757646).

**Acceptkriterier**

- Overfør til fjernrepository, verificér TLS og krypteret lagring og gendan med godkendt nøgle fra en anden lokation.

## 068 · Metadata backup

Backup af hele platformens konfiguration.

- Implementering — Implemented
- Test — Bestået i separate virtuelle prøver med krypteret metadataarkiv, ny PostgreSQL-instans og genregistrering fra bevarede diske. Fysisk Redfish og lagerisolation er ikke afprøvet.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, authorization
- Kompatibilitet — Tilgængelige metadata, krypteret backup og uafhængig gendannelsesvej
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/69)
- Verifikationsbevis — På gamer-pc’en fandt den native prøve en bevaret systemdisk og datadisk og markerede en manglende backing-fil til analyse. Den udelod aktive VM’er og symbolske disklinks. Kildens diskbytes var uændrede.
- Verifikationsbevis — Den native OpenZFS-prøve genimporterer en disponibel spejlet pulje skrivebeskyttet. Den bekræftede oprindelig pulje-, volumen- og snapshot-GUID samt de samme diskbytes. Volumenet med en migrationsmarkør var synligt til analyse. [OpenZFS-prøven](https://github.com/skovhuus1/BBhyper/actions/runs/47736328621/job/146357120591).
- Verifikationsbevis — På gamer-pc’en startede QEMU en ny VM uden netværk fra en selvstændig kopi af en lokal systemdisk. Prøven bekræftede uændret kilde og sikker gentagelse med samme nye UUID.
- Verifikationsbevis — Gamer-PC’en genregistrerede den samme VM fra arkivet på OpenZFS, ext4 og XFS og startede en KVM-gæst fra originaldisken. Den native ISO-kørsel bestod med den seneste QCOW2-kandidat. [Native installationsprøve](https://github.com/skovhuus1/BBhyper/actions/runs/47771953320/job/146470241576).
- Verifikationsbevis — Chromium på Gamer-PC’en afprøvede dansk desktop og engelsk mobil. Panelet sendte den valgte systemdisk og dens revision med samme opgave-id ved genforsøg. En rolle uden VM-oprettelsesrettighed kunne stadig søge, og panelprøven brugte test-API. Linux-prøven afviste forældet diskrevision og ændret kapacitet, før den kopierede og startede en VM med netværket frakoblet.
- Verifikationsbevis — Den samlede ISO-prøve med quorumsnapshot bestod offlineinstallation og genstart af alle fire værtsroller samt RAID 1 i BIOS og UEFI. [Native installationsprøve](https://github.com/skovhuus1/BBhyper/actions/runs/47760746563/job/146434369324).
- Verifikationsbevis — På Gamer-PC’en afprøvede Chromium den nye quorumrapport på dansk desktop og engelsk mobil med test-API. En separat PostgreSQL 17-prøve med testagent over mTLS afviste forkert organisation og rolle, manglende CSRF samt kontrol af en VM, der ikke var registreret hos ejeren.
- Verifikationsbevis — GitHubs native OpenZFS-prøve læste værtsagentens quorumrapport før og efter kontrol af den kørende VM, bekræftede begrænsningen for en vært uden administratorprofil og læste inaktiv status efter frigivelse. [OpenZFS-prøven](https://github.com/skovhuus1/BBhyper/actions/runs/47807868755/job/146590375844).
- Verifikationsbevis — På gamer-pc’en gendannede den native prøve et verificeret, krypteret PostgreSQL-udtræk på en separat PostgreSQL 17-instans og bekræftede den samme VM-lagerkobling og adgangspolitik.
- Verifikationsbevis — Prøverne afviste en forkert checksum og et beskadiget arkiv, holdt gendannelsesfiler private og bevarede en tidligere backup ved en afbrydelse.
- Verifikationsbevis — Gamer-pc’en verificerede en atomisk publiceret generation med arkiv og kvittering på et lokalt backupmål. Genforsøg med samme id genbrugte generationen, og et forsøg over målets grænse efterlod den tidligere backup intakt.
- Verifikationsbevis — På gamer-pc’en startede en rigtig systemd-timer backupen på et registreret mål. Da målet var optaget, prøvede systemd igen. En gentagelse samme UTC-dag genbrugte den verificerede generation, og VM-definitionen blev gendannet fra den krypterede kopi.
- Verifikationsbevis — Gamer-pc’en publicerede via en rigtig systemd-timer til OpenSSH SFTP og genbrugte generationen ved gentagelse. En særskilt SSH-adgang hentede den krypterede backup, og prøven afviste forkert checksum og ændret arkiv.
- Verifikationsbevis — Gamer-pc’en brugte et registreret NFS 4.2-mål og et krypteret SMB 3.1.1-mål med Samba. Den rigtige systemd-timer publicerede én generation pr. mål ved genforsøg. CLI’en hentede, verificerede og dekrypterede begge kopier. Prøverne afviste afbrudt publicering, ændrede bytes og ændret kvittering.
- Verifikationsbevis — På Gamer-pc’en verificerede en TLS-forbindelse til MinIO multipart-upload, samtidige genforsøg, afbrudt overførsel og gendannelse fra en betroet kvittering. Med Object Lock overlevede den beskyttede generation en slettemarkør. Den faktiske systemd-timer publicerede én S3-generation ved to gennemførte kørsler.
- Verifikationsbevis — Gamer-pc’en afprøvede backupnodens TLS-modtager, eksporttoken og lagergrænse. Samme backup kunne hentes efter genforsøg fra en selvstændig registrering. Modtageren afviste overskrivning og et token fra en anden eksport. CLI’en afviste ændrede bytes og verificerede en daglig generation oprettet af den faktiske systemd-timer.
- Verifikationsbevis — Gamer-PC’en tog et krypteret snapshot fra en autentificeret quorumleder med to af tre medlemmer tilgængelige. Både etcd 3.5.16 og 3.6.16 bevarede VM’ens ejerskab efter gendannelse i en uafhængig instans. Prøven afviste en ny generation, da kun én stemme var tilbage.
- Verifikationsbevis — GitHub Actions 49650500417 gendannede den migrerede database med kilden slukket. Organisationsdata, IPv4-pulje, rolletilladelser, node-id, VM-reference, nøgleindhold og filrettigheder blev kontrolleret. Kørsel 49650500027 genregistrerede arkiverede VM’er fra eksisterende ZFS og QCOW2 på ext4 og XFS i en separat virtuel prøve.

**Acceptkriterier**

- Gendan konfiguration, politikker og nøglemateriale efter tab af masterens systemdisk. Genregistrér VM’er fra eksisterende lager uden formatering.

## 069 · Retention

Daglige, ugentlige, månedlige og årlige recovery points.

- Implementering — Implemented
- Test — Lokale opbevaringspolitikker, manuel tilbageholdelse, beskyttelse, godkendt udløb og blokoprydning er verificeret i backupmotoren og på en installeret vært. Gemte, planlagte politikker og genoptagelse er afprøvet med PostgreSQL, mTLS og Chromium.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, authorization
- Kompatibilitet — Gyldige recovery points med dokumenteret referencegraf
- Rolle — Backup Administrator
- Verificerede versioner — 0.1.0-dev.118
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/70)
- Verifikationsbevis — Buildbærbaren kørte kalender- og afbrudsprøverne mod et root-ejet Linux-repository. Den byggede CLI afviste ændrede og forældede godkendelser, genbrugte sin kvittering og verificerede de bevarede punkter efter frigivelse af en ubrugt blok.
- Verifikationsbevis — Managementprøven med PostgreSQL og mTLS afprøvede rettigheder, CSRF, organisationsadskillelse og genoptagelse med samme opgave-id og godkendelse. Chromium afprøvede manuelle opbevaringshandlinger på desktop og mobil mod et simuleret API.
- Verifikationsbevis — To samtidige planlæggere brugte samme PostgreSQL-skema og oprettede én udløbsopgave. En uafklaret kørsel ventede med blokoprydning, til den oprindelige opgave var bekræftet. Prøven dækkede også pausering, utilgængelig vært, inddraget rettighed og genbesøg af et afsluttet tidspunkt. Chromium oprettede og pauserede en individuel politik ved mobilbredde.
- Verifikationsbevis — En disponibel BBHyper-vært installeret fra dev.116 brugte grenens agent og compute-binær til at gennemføre TestNativeBackupRetentionJournal. Systemd-tjenesten bekræftede beskyttelse og udløb, genbrugte kvitteringen efter tab af jobresultatet og frigav én ubrugt blok. Begge bevarede punkter bestod integritetskontrol.

**Acceptkriterier**

- Kør retention over time-, dags-, uge-, måneds- og årsgrænser. Verificér holds, beskyttede generationer og at refererede blokke overlever oprydning.

## 070 · Live Restore

Start VM, mens gendannelse fortsætter.

- Implementering — Implemented
- Test — Debian 13 med QEMU 10 startede den isolerede BIOS-gæst fra et verificeret blokindeks. Gæsten skrev under materialisering og igen efter frakobling. QCOW2-kontrol og bytevis sammenligning af hele disken bestod. Understøtter én VirtIO-systemdisk.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, authorization, BBHyper Live Restore Gateway
- Kompatibilitet — Dokumenteret block gateway med læsning og nye writes under restore
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/71)
- Verifikationsbevis — GitHub Actions 49919240062. Debian 13 med QEMU 10 startede den isolerede BIOS-gæst fra et verificeret blokindeks. Gæsten skrev under materialisering og igen efter frakobling. QCOW2-kontrol og bytevis sammenligning af hele disken bestod. Understøtter én VirtIO-systemdisk.

**Acceptkriterier**

- Start en gæst fra backup, læs og skriv mens materialisering kører, og kontrollér dataintegritet og fortsat drift efter afsluttet overtagelse.

## 071 · Universal backup destinations

BBHyper, SFTP, SMB/Samba, NFS, S3, lokale diske og alternative backupmål.

- Implementering — Implemented
- Test — Lokalt lager, virtuelt USB-drev, SFTP, NFS, SMB, S3, WebDAV, FTPS, Rsync, BBHyper-backupnoden og krypteret eksport er afprøvet. En sekventiel datastrøm kan afleveres til en ekstern medieproces. Fysisk LTO, rotation og båndbiblioteker hører under krav 072 og er ikke afprøvet.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, capability-discovery
- Kompatibilitet — Godkendte BBHyper-, fil-, objekt- og bånddestinationer
- Rolle — Backup Administrator
- Verificerede versioner — 0.1.0-dev.118, 0.1.0-dev.119, 0.1.0-dev.120
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/72)
- Verifikationsbevis — TestNativeVMBackup afprøvede backup, verifikation og gendannelse på Debian 13. Det lokale repository skjulte skrivekladden og afviste en samtidig skriver.
- Verifikationsbevis — GitHub Actions 46893727429 afprøvede kataloget på Debian 13. En anden mappe med repositoryformat v1 på den samme sti blev afvist, og et ulæseligt punkt blokerede ikke de øvrige. En separat managementprøve med PGlite og mTLS afviste læserollen og en fremmed organisation og gav backupadministratoren adgang til eget katalog.
- Verifikationsbevis — En disponibel Debian 13-node oprettede backup via systemd, sammenlignede disken med QEMU og afviste en forældet revision. Genstart af opgaven efter fjernet kvittering genskabte samme resultat. Managementprøven med PGlite og mTLS afprøvede reservation mod VM-start samt genbrug af opgave-id.
- Verifikationsbevis — TestNativeManagedSFTPBackup gemte og hentede et krypteret punkt via OpenSSH. Chrome-prøven viste registreret SFTP, valg af kopimål og hentning via punkt-id og SHA-256 med testdata.
- Verifikationsbevis — TestNativeSFTPRepositorySetup på BB hentede SSH-serverens Ed25519-fingeraftryk for SFTP og Rsync, afviste loginoplysninger i første trin og afviste en anden nøgle ved login. Chromium afprøvede godkendelse af det hentede fingeraftryk og én tilknytningshandling på dansk desktop og engelsk mobil med simuleret API.
- Verifikationsbevis — På Debian 13 afprøvede kørslen NFSv4.2-kopiering, lokal gendannelse og kapacitetsmåling mod Linux’ NFS-server på samme testvært. En særskilt NFSv4.1-prøve mod en undermappe bestod og afviste den lokale sti efter afmontering.
- Verifikationsbevis — Samba og Linux CIFS på Debian 13 afviste forkert adgangskode. SMB 3.0, 3.02 og 3.1.1 bestod forbindelsesprøven med krypteret transport og afviste den lokale sti efter afmontering.
- Verifikationsbevis — TestNativeManagedS3Backup verificerede HTTPS mod en isoleret MinIO-server med egen CA. Prøven dækkede betinget publicering, samtidige kopier, versioneret multipart-upload, afbrud og lokal gendannelse.
- Verifikationsbevis — GitHub Actions 47380206365 bestod registrering mod OpenSSH, Linux NFS og Samba samt kapacitetsafvisning på lokalt lager. WebDAV-prøven afviste forkert login og en server, der tilsidesatte overskrivningsbeskyttelsen. Chrome på buildbærbaren afprøvede alle seks guider mod et simuleret management-API.
- Verifikationsbevis — USB-kopi, afmontering og genmontering bestod på en installeret vært. [USB-prøve](https://github.com/skovhuus1/BBhyper/actions/runs/47405431323/job/145294822880).
- Verifikationsbevis — Backup, verifikation og gendannelse bestod mod ProFTPD og en separat OpenSSH/Rsync-tjeneste. [FTPS](https://github.com/skovhuus1/BBhyper/actions/runs/47400055831/job/145275757808) · [Rsync](https://github.com/skovhuus1/BBhyper/actions/runs/47400055831/job/145275757756).
- Verifikationsbevis — Den installerede Debian 13-appliance aktiverede BBHypers backuprolle, registrerede en eksport, genstartede modtageren, kopierede et VM-punkt og verificerede det efter hentning til et nyt lokalt mål. Linux-prøven afviste overskrivning og et roteret token og hentede samme arkiv med adskilt gendannelseskonfiguration. [Native appliance](https://github.com/skovhuus1/BBhyper/actions/runs/47418392454/job/145340098301).
- Verifikationsbevis — Kørsel 49764175894 bestod alle syv jobs med separate protokoltjenester og de virtuelle prøver af afmontering, medieskift, krypterede arkiver og korruption. Kørsel 49801425138, job 153434292100, eksporterede et punkt gennem kommandolinjen til et virtuelt sekventielt medie med dd, afviste et afkortet arkiv ved verifikation og import og gendannede disken med korrekt SHA-256 i et isoleret Debian-miljø uden netværk.

**Acceptkriterier**

- Afprøv hver understøttet protokol separat med backup, verifikation og restore. Bekræft, at ekstern filserver kan bruges med protokoltjenesten alene.

## 072 · Tape backup

Mediesæt, rotation og langtidsarkivering.

- Implementering — Implemented
- Test — LTFS-referencedriveren skiftede mellem to virtuelle kassetter. Efter afmontering og tab af lokalt katalog blev næste medie, katalog og disk gendannet med identisk SHA-256. Fysiske LTO-drev er ikke afprøvet.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, capability-discovery, tape-hardware
- Kompatibilitet — Kompatibelt LTO-drev eller tape library
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/73)
- Verifikationsbevis — GitHub Actions 49866061263. Virtuelle mediemapper viste rotation og afvisning af beskadigede data. Fysisk bånd og drevskift er ikke afprøvet.
- Verifikationsbevis — GitHub Actions 49872973248. BBHypers CLI gendannede en krypteret disk fra to virtuelle medier uden adgang til kilden. Forkert mærkning og beskadigelse blev afvist. Fysisk bånd er ikke afprøvet.
- Verifikationsbevis — GitHub Actions 49929669478. Genopbygning af katalog og gendannelse fra krypterede virtuelle medier bestod. Fysisk LTO-drev og medieskift er ikke afprøvet.
- Verifikationsbevis — GitHub Actions 49934001857. LTFS-referencedriveren skiftede mellem to virtuelle kassetter. Efter afmontering og tab af lokalt katalog blev næste medie, katalog og disk gendannet med identisk SHA-256. Fysiske LTO-drev er ikke afprøvet.

**Acceptkriterier**

- Skriv mediesæt, kør rotation, læs første og sidste volume og verificér katalog og langtidsarkiverede data ved gendannelse.

## 073 · Backup proxies

Lokal dataoverførsel under central styring.

- Implementering — Implemented
- Test — Den installerede KVM-vært gennemførte kopien med agenten stoppet. Efter genstart matchede controllerens resultat den lokale kvittering, og destinationens manifest blev verificeret.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, capability-discovery
- Kompatibilitet — BBHyper-backupgateway med lokalt net og afgrænsede credentials
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/74)
- Verifikationsbevis — GitHub Actions 49881735272. Den installerede KVM-vært gennemførte kopien med agenten stoppet. Efter genstart matchede controllerens resultat den lokale kvittering, og destinationens manifest blev verificeret.

**Acceptkriterier**

- Kør transfer via en lokal proxy under central styring, afbryd controllerforbindelse og verificér konsistent genoptagelse og korrekt rapportering.

## 074 · Backup sequences

Afhængigheder mellem backup, verificering og kopiering.

- Implementering — Implemented
- Test — Planlagte backupsekvenser gennemfører backup, verifikation, ordnet kopiering til flere registrerede lokale mål, SFTP, NFS eller SMB og isoleret gendannelsestest fra valgt mål. Afbrydelse ved fejl, fastholdelse af mål efter redigering og genoptagelse med to planlæggere er verificeret med PostgreSQL og mTLS.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, capability-discovery
- Kompatibilitet — Persistent jobmotor med afhængigheder og idempotency
- Rolle — Backup Administrator
- Verificerede versioner — 0.1.0-dev.117
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/75)
- Verifikationsbevis — Managementprøven med PGlite og en mTLS-testagent bekræftede backup, verifikation og gendannelsestest i jobkøen samt at en verifikationsfejl afbrød kæden før gendannelsestesten. Prøven afviste et ugyldigt cronudtryk, kontrollerede adgang og sprang en aktiv VM over.
- Verifikationsbevis — Chrome-prøven oprettede og pauserede en plan med testdata og viste den fejlede verifikation.
- Verifikationsbevis — To native prøver på Debian 13 afprøvede backupkopi med uændret manifest og checksums, disk- og firmwarefiler, afbrud, beskadiget kilde, konflikt på destinationen og genbrug efter mistet kvittering.
- Verifikationsbevis — Managementprøven over mTLS afprøvede, at fejl i verifikation stopper kopiering, fejl i kopiering stopper gendannelsestest, og at et gennemført job sender destinationens id og manifestets SHA-256 til gendannelsestesten. Den er kørt med SFTP-, NFS- og SMB-testdestinationer. Chrome afprøvede alle tre som planlagte kopimål og viste trinnene i den manuelle rapport med testdata.
- Verifikationsbevis — Managementprøven med PostgreSQL og mTLS afprøvede tre ordnede kopimål og en gendannelsestest fra det valgte mål. En fejl på det andet mål bevarede den første kopis kvittering og afsluttede de efterfølgende trin. Chromium viste udfaldet pr. mål og gemte en ændret rækkefølge og et valgt testmål mod et simuleret API. Planlæggeren blev stoppet midt i anden kopi, og planen blev redigeret. To samtidige planlæggere genoptog det samme opgave-id og fuldførte kørslen med dens oprindelige rækkefølge og testmål.

**Acceptkriterier**

- Følg backup med verifikation, kopi og restore-test. Simulér fejl i verifikationen og bekræft, at afhængige jobs venter eller afbrydes korrekt.

## 075 · Backup Fleecing

Midlertidigt hurtigt storage til reduceret backupbelastning.

- Implementering — Implemented
- Test — Livebackup og oprydning efter processtop bestod. 24 skrivninger pr. prøve tog i snit 0,604 og 0,751 ms direkte mod 0,697 og 0,806 ms på separat virtuelt lager. Backup sluttede 8–11 ms tidligere. Ingen målt gevinst for gæstens svartid.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, capability-discovery
- Kompatibilitet — QEMU blockjob- og storageunderstøttelse til fleecing
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/76)
- Verifikationsbevis — GitHub Actions 49875698725. QEMU-gæsten fortsatte skrivning under backup med og uden separat virtuelt lager. Oprydning efter processtop og gendannelse bestod. De separate virtuelle medier gav højere gennemsnitlig skrivetid i begge målinger.
- Verifikationsbevis — GitHub Actions 49930358333. Livebackup og oprydning efter processtop bestod. 24 skrivninger pr. prøve tog i snit 0,604 og 0,751 ms direkte mod 0,697 og 0,806 ms på separat virtuelt lager. Backup sluttede 8–11 ms tidligere. Ingen målt gevinst for gæstens svartid.

**Acceptkriterier**

- Kør livebackup med og uden hurtig midlertidig storage under samme I/O-belastning. Mål effekt på gæsten og kontrollér sikker oprydning efter afbrudt job.

## 076 · Recovery keys

Separate offline recovery keys.

- Implementering — Implemented
- Test — Separat offline-modtager, nøglerotation og import uden management er verificeret. Den private offline-nøgle kan holdes på et separat system.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, capability-discovery
- Kompatibilitet — Krypteringsformat med offline recovery og dokumenteret nøglerotation
- Rolle — Backup Administrator
- Verificerede versioner — 0.1.0-dev.119
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/77)
- Verifikationsbevis — To nøglegenerationer bestod. Værten verificerede begge arkiver efter rotation, og gendannelsesværten afviste den forkerte nøgle for begge versioner. Genimport kontrollerede det publicerede punkt, og en blokdelt disk blev rekonstrueret med identiske data. [Gendannelsesprøve](https://github.com/skovhuus1/BBhyper/actions/runs/47400055831/job/145275757543).

**Acceptkriterier**

- Gendan med offline recovery key uden master. Verificér afslag med forkert nøgle, rotation og læsning af tidligere snapshots med tilsvarende nøgler.

## 077 · Backup throttling

Styr samtidighed, båndbredde og I/O.

- Implementering — Implemented
- Test — Linux-prøver kontrollerede to samtidige Go-overførsler med delte og individuelle grænser for byte og logiske I/O-operationer, ventetid og frigivelse ved afbrydelse. Arkivgrænser blev også afprøvet i separate processer. Grænserne gælder per udførende vært.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, capability-discovery
- Kompatibilitet — Transfer- og lagertjenester med målbar båndbredde og håndhævelige grænser
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/78)
- Verifikationsbevis — GitHub Actions 49866061263. Virtuelle arkivprøver bekræftede samtidighedsgrænse, fælles båndbredde og blokgrænse pr. job. Andre backupjob er ikke dækket.
- Verifikationsbevis — GitHub Actions 49872972740. To Linux-processer delte en blokgrænse. Samtidighed og båndbredde blev afprøvet for arkivjob. Andre backupjob er ikke dækket.
- Verifikationsbevis — GitHub Actions 49920175298. Linux-prøver kontrollerede to samtidige Go-overførsler med delte og individuelle grænser for byte og logiske I/O-operationer, ventetid og frigivelse ved afbrydelse. Arkivgrænser blev også afprøvet i separate processer. Grænserne gælder per udførende vært.

**Acceptkriterier**

- Kør flere samtidige jobs og verificér grænser for samtidighed, båndbredde og I/O pr. job og repository under belastning.

## 078 · Backup namespaces

Adskilte områder, brugere og retention policies.

- Implementering — Implemented
- Test — To konti med separate backupområder og opbevaringsregler fik afvist krydslæsning og krydssletning. Nedgradering og tilbagekaldelse blev kontrolleret med PostgreSQL og HTTPS-handlerne.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, capability-discovery
- Kompatibilitet — Repository med namespaces, separerede credentials og adgangskontrol
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/79)
- Verifikationsbevis — GitHub Actions 49878638097. Adskilte brugerkonti, katalogadgang, opbevaring, nedgradering og tilbagekaldelse er testet. Chrome viser kun egne backupområder i dansk og engelsk visning.
- Verifikationsbevis — GitHub Actions 49881735147. To konti med separate backupområder og opbevaringsregler fik afvist krydslæsning og krydssletning. Nedgradering og tilbagekaldelse blev kontrolleret med PostgreSQL og HTTPS-handlerne.

**Acceptkriterier**

- Brug separate backupområder og retention for to grupper. Forsøg krydslæsning og krydssletning med de afgrænsede roller og verificér afvisning.

## 079 · Protection status

RPO, backupstatus, replikering og restore-test pr. VM.

- Implementering — Implemented
- Test — PostgreSQL skilte ubeskyttede VM’er, overskredet backup-RPO og aktuel ekstern replika fra hinanden. Checksum og gendannelsestest blev vist separat. Lokal Chrome-prøve i 390 og 1440 px.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, capability-discovery
- Kompatibilitet — Tilgængelige backup-, replika- og restore-testhændelser
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/80)
- Verifikationsbevis — GitHub Actions 49859722203. PostgreSQL skilte ubeskyttede VM’er, overskredet backup-RPO og aktuel ekstern replika fra hinanden. Checksum og gendannelsestest blev vist separat. Lokal Chrome-prøve i 390 og 1440 px.

**Acceptkriterier**

- Kontrollér status for en beskyttet og en ubeskyttet VM, udløb aftalt RPO og bekræft synlig forskel mellem checksumverifikation og restore-test.

## 080 · Live Mount

Skrivebeskyttet adgang til understøttede backupdiske.

- Implementering — Implemented
- Test — Tre monteringer på en virtuel Linux-vært gav de forventede filbytes, afviste oprettelse og skrivning og bestod integritetskontrol efter afmontering.
- Afhængigheder — BBHyper Node Agent, BBHyper Universal Backup Engine, jobs, capability-discovery
- Kompatibilitet — Kompatibel backupdisk og understøttet filsystem
- Rolle — Backup Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/81)
- Verifikationsbevis — GitHub Actions 49864410931. Tre monteringer på en virtuel Linux-vært gav de forventede filbytes, afviste oprettelse og skrivning og bestod integritetskontrol efter afmontering.

**Acceptkriterier**

- Montér en backupdisk i skrivebeskyttet tilstand, læs udvalgte filer, forsøg skrivning og verificér uændret checksum ved afmontering.

## 081 · SSO og 2FA

OpenID Connect, TOTP og WebAuthn.

- Implementering — Implemented
- Test — OIDC med delegeret TOTP og WebAuthn bestod i Chrome med virtuel autentifikator, PostgreSQL og Redis. Afvist genbrug, tabt faktor, ugyldig signatur og udløbet session blev kontrolleret.
- Afhængigheder — database, authorization, audit, secure-credentials, OIDC-provider, 2FA
- Kompatibilitet — OIDC-udbyder, TOTP-enhed og kompatibel WebAuthn-browser
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/82)
- Verifikationsbevis — GitHub Actions 49924790836. OIDC med PKCE og binding til issuer og subject. Underskrevne TOTP- og WebAuthn-politikker, afvist replay, forkert faktor, tab af faktor, fjernet binding og udløb bestod mod TLS-testudbyder. Fuld faktorafprøvning udestår.
- Verifikationsbevis — GitHub Actions 49930156125. OIDC med delegeret TOTP og WebAuthn bestod i Chrome med virtuel autentifikator, PostgreSQL og Redis. Afvist genbrug, tabt faktor, ugyldig signatur og udløbet session blev kontrolleret.

**Acceptkriterier**

- Afprøv login med OIDC, TOTP og WebAuthn samt tab af faktor, udløb af session og afvist replay af udfordring.

## 082 · RBAC

Granulære adgangsrettigheder.

- Implementering — Implemented
- Test — Standardroller, arv, tilbagekaldelse og isolation er afprøvet i Chrome, HTTPS-API og CLI. Delegeret VM-styring kræver særskilt tildeling.
- Afhængigheder — database, authorization, audit, secure-credentials
- Kompatibilitet — Organisationer, ressourcetræ og versioneret rettighedsmodel
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/83)
- Verifikationsbevis — CI 46517905927 afprøvede autentifikation, CSRF og sessioner gennem HTTPS.
- Verifikationsbevis — TestLocalAccountDirectory afprøvede brugeroprettelse, rolleændring, organisationsadskillelse, CSRF, revisionslog og tilbagekaldelse af sessioner i PostgreSQL på buildmaskinen.
- Verifikationsbevis — En brugerdefineret rolle gav adgang til netværks-API’et. Efter at administratoren fjernede rettigheden, afviste API’et den samme aktive session med HTTP 403. Prøven afviste ændring på tværs af organisationer, tildeling af en privilegeret rolle uden tilsvarende rettigheder, forældet revision og sletning af en tildelt rolle.
- Verifikationsbevis — Chromium oprettede, ændrede og slettede en brugerdefineret rolle på dansk desktop og engelsk mobil mod simuleret management. En læser kunne åbne rolleafsnittet uden skrivehandlinger.
- Verifikationsbevis — GitHub Actions 49805759926, job 153449310487, og 49806596438, job 153452229139, bestod TestLocalAccountDirectory med PostgreSQL, Redis og Chrome. Testen omfatter roller på syv ressourceniveauer, to organisationer, nedarvning, afvisning af adgang uden for tildelingen og tilbagekaldelse med åben session.

**Acceptkriterier**

- Test alle standardroller på de aftalte niveauer. Bekræft arv og isolation mellem to organisationer gennem web, API og CLI.

## 083 · Self-service

VM-oprettelse med ressourcekvoter.

- Implementering — Implemented
- Test — Installeret virtuel vært oprettede, startede og slettede VM fra godkendt skabelon med begrænset konto og frigav kvoten. Samtidige bestillinger og afviste rettigheder er desuden kontrolleret i 49881735147.
- Afhængigheder — database, authorization, audit, secure-credentials
- Kompatibilitet — Godkendte templates samt håndhævede CPU-, RAM- og lagerkvoter
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/84)
- Verifikationsbevis — GitHub Actions 49881735147. PostgreSQL-prøven accepterede én af to samtidige bestillinger, afviste uautoriserede ændringer og bevarede kvoten ved uafklaret fejl. Opstart via begrænset bruger afventer installationsprøven.
- Verifikationsbevis — GitHub Actions 49917459600. Installeret virtuel vært oprettede, startede og slettede VM fra godkendt skabelon med begrænset konto og frigav kvoten. Samtidige bestillinger og afviste rettigheder er desuden kontrolleret i 49881735147.

**Acceptkriterier**

- Opret VM fra godkendt template som self-service-bruger. Afvis udtømt kvote og uautoriseret net, image eller konsoladgang.

## 084 · Automation

REST API, CLI, Terraform og Ansible.

- Implementering — Implemented
- Test — Terraform oprettede og arkiverede en VM-lagerpolitik. CLI, Ansible og Terraform ændrede samme UUID via HTTPS. Genkørsler gav ingen ekstra revisioner. PostgreSQL bekræftede fem loggede ændringer og afvist adgang for en læser.
- Afhængigheder — database, authorization, audit, secure-credentials
- Kompatibilitet — Understøttede API-versioner, CLI og gængse Terraform- og Ansible-runtimeversioner
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/85)
- Verifikationsbevis — GitHub Actions 49876958305. Terraform oprettede og arkiverede en VM-lagerpolitik. CLI, Ansible og Terraform ændrede samme UUID via HTTPS. Genkørsler gav ingen ekstra revisioner. PostgreSQL bekræftede fem loggede ændringer og afvist adgang for en læser.

**Acceptkriterier**

- Opret og opdatér samme testressource via API, CLI, Terraform og Ansible. Verificér ens RBAC, identitet og idempotent genkørsel.

## 085 · Audit log

Logning af administrative handlinger.

- Implementering — Implemented
- Test — Kontohandlinger, organisationsadgang og sideinddeling er verificeret i PostgreSQL. Auditvisningen er afprøvet i Chromium.
- Afhængigheder — database, authorization, audit, secure-credentials
- Kompatibilitet — Identificerede aktører og sikkert opbevaret auditlog
- Rolle — Auditor
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/86)
- Verifikationsbevis — TestLocalAccountDirectory afprøvede en gennemført, en afvist og en fejlet kontohandling med aktør, tidspunkt, mål og resultat. API-prøven kontrollerede, at adgangskode, sessionstoken og CSRF-token ikke fremgik af svaret, og at en fremmed organisation ikke kunne læse poster eller bruge deres sidecursor.
- Verifikationsbevis — Browserprøven på buildbærbaren BB åbnede Auditlog med auditrettighed, valgte en post, filtrerede og hentede næste side. En bruger med opgavelæseadgang så sit arbejdsområde uden auditadgang.
- Verifikationsbevis — TestLocalAccountDirectory i 49590120994 på 5635d37 kontrollerede aktør, mål, tidspunkt, udfald og fravær af adgangskode, sessionstoken og CSRF-token ved vellykket, afvist og fejlet kontohandling.

**Acceptkriterier**

- Gennemfør en godkendt, en afvist og en fejlet handling. Kontrollér aktør, tidspunkt, mål, resultat og at loggen udelader hemmeligheder.

## 086 · API tokens

Afgrænsede rettigheder, udløb og tilbagekaldelse.

- Implementering — Implemented
- Test — Fem separate læserettigheder til API, udløb, tilbagekaldelse og kontrol af den aktuelle rolle er verificeret på PostgreSQL og i Compose via HTTPS. Administrationen er bygget med TypeScript. Interaktiv browserprøve af det nye menupunkt udestår.
- Afhængigheder — database, authorization, audit, secure-credentials
- Kompatibilitet — Tokenmotor med håndhævet scope, tidskilde og tilbagekaldelse
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/87)
- Verifikationsbevis — En lokal Chrome-prøve verificerede en enkelt visning af hemmeligheden, afvisning af skrivning, udløb og tilbagekaldelse uden at lukke websessionen.
- Verifikationsbevis — Kørsel 49628721686 på 1d35c12 verificerede en token til inventar, afvisning af opgaver, oprettelse og blandet sessionslogin, genkaldelse to gange samt fortsat adgang for den oprindelige session. TestScopedAPITokens i 49628721546 kontrollerede udløb, deaktivering, ændret rolle, to organisationer, audit og et andet aktivt token.

**Acceptkriterier**

- Opret token med læserettighed, afvis ændringer, kontrollér udløb og tilbagekald aktivt token uden at berøre andre sessioner.

## 087 · AD og LDAP

Synkronisering af brugere og grupper.

- Implementering — Implemented
- Test — OpenLDAP og Samba AD over LDAPS bestod import, gruppeskift, tilbagekaldelse af sessioner, domænespærring, udfald, lokal nødkonto og genopkobling med PostgreSQL. Direkte grupper er understøttet.
- Afhængigheder — database, authorization, audit, secure-credentials, AD-or-LDAP
- Kompatibilitet — Tilgængelig AD- og LDAP-testserver over verificeret TLS
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/88)
- Verifikationsbevis — GitHub Actions 49924790836. LDAPS med direkte grupper. Import, rolleændringer, spærring, udfald, lokal nødkonto og genopkobling bestod med OpenLDAP. AD-attributter testet isoleret, domænetest udestår.
- Verifikationsbevis — GitHub Actions 49927031872. OpenLDAP og Samba AD over LDAPS bestod import, gruppeskift, tilbagekaldelse af sessioner, domænespærring, udfald, lokal nødkonto og genopkobling med PostgreSQL. Direkte grupper er understøttet.

**Acceptkriterier**

- Importér grupper fra AD og LDAP, afprøv ændring og fjernelse af bruger, og verificér korrekt adgang og sikker fejl ved tab af katalogserver.

## 088 · ACME

Automatisk TLS-certifikatfornyelse.

- Implementering — Implemented
- Test — Debian 13, Pebble og Certbot udstedte og fornyede DNS-certifikatet. Systemd validerede service, timer og de næste to kørsler. Samme PostgreSQL-bruger og CSRF-værdi blev bekræftet via nye TLS-forbindelser efter fornyelse og tilbagerulning. Testen kaldte timerens kommando direkte.
- Afhængigheder — database, authorization, audit, secure-credentials
- Kompatibilitet — Tilgængelig ACME-autoritet og understøttet challenge-metode
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/89)
- Verifikationsbevis — GitHub Actions 49874103152. Pebble og Certbot gennemførte HTTP-01 og fornyelse i en isoleret Debian-container. Nginx bevarede en aktiv HTTPS-anmodning med testcookie, IP-certifikatet og gyldig DNS-adgang ved tab af udstederen. Tidsstyring og en fuld panelsession mangler særskilt prøve.
- Verifikationsbevis — GitHub Actions 49919518108. Debian 13, Pebble og Certbot udstedte og fornyede DNS-certifikatet. Systemd validerede service, timer og de næste to kørsler. Samme PostgreSQL-bruger og CSRF-værdi blev bekræftet via nye TLS-forbindelser efter fornyelse og tilbagerulning. Testen kaldte timerens kommando direkte.

**Acceptkriterier**

- Registrér og forny testcertifikat automatisk. Bekræft sikker certifikatudskiftning uden sessionstab og bevar gyldigt certifikat ved fejl.

## 089 · VM encryption

Diskkryptering og central nøglestyring.

- Implementering — Implemented
- Test — To Linux-opstarter i KVM med samme LUKS2-disk. QCOW2 fik 1 MiB testdata. Efter nøgleskift og ny opstart blev adgang uden udbyder afvist, og alle testdata blev verificeret med den roterede nøgle.
- Afhængigheder — database, authorization, audit, secure-credentials, key-provider
- Kompatibilitet — Understøttet krypteret lager og separat nøgleudbyder
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/90)
- Verifikationsbevis — GitHub Actions 49920868782. Linux-prøven med LUKS2, ekstern HTTPS-testudbyder og QCOW2 gennemførte lukning, genåbning, nøgleskift og genoptagelse af afbrudt rotation. Forkert adgang blev afvist. Genstart af hele værten mangler.
- Verifikationsbevis — GitHub Actions 49935166717. Begge afbrydelser under oprettelse og afbrudt nøglerotation bestod uden ændret filidentitet. Kontrol af mapper-enheder via kernenummer og genstart af testvært afventer.
- Verifikationsbevis — GitHub Actions 49937353311. To Linux-opstarter i KVM med samme LUKS2-disk. QCOW2 fik 1 MiB testdata. Efter nøgleskift og ny opstart blev adgang uden udbyder afvist, og alle testdata blev verificeret med den roterede nøgle.

**Acceptkriterier**

- Opret krypteret VM-disk, roter nøgle og gendan adgangen efter genstart. Verificér, at disken er utilgængelig for ubemyndiget læser.

## 090 · Encrypted migration

Krypteret overførsel af VM-data.

- Implementering — Implemented
- Test — TestLiveRolloutRelay afviste uautoriseret og afbrudt mTLS. TestNativeReplicaPeerTransfer verificerede diskdata mellem to agenter, og QEMU gennemførte liveflytning.
- Afhængigheder — database, authorization, audit, secure-credentials
- Kompatibilitet — Kompatible migrationsværter med betroede certifikater
- Rolle — Super Administrator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/91)
- Verifikationsbevis — TestLiveRolloutRelay afviste lokalt manglende klientcertifikat ved både kilde og mål, forkert vært og manglende slutkvittering.
- Verifikationsbevis — GitHub Actions 49854878900. TestLiveRolloutRelay afviste uautoriseret og afbrudt mTLS. TestNativeReplicaPeerTransfer verificerede diskdata mellem to agenter, og QEMU gennemførte liveflytning.

**Acceptkriterier**

- Migrér VM og disk med krypteret transport. Verificér autentificering, afslag ved ugyldigt certifikat og integritet på destinationen.

## 091 · Browser console

HTML5-konsol med tastatur og mus.

- Implementering — Implemented
- Test — Grafisk og seriel HTTPS-konsol på installeret KVM er efterprøvet med adgangskontrol, billede, input og seriel genforbindelse. Bred browser- og operativsystemvalidering udestår.
- Afhængigheder — inventory, authorization, monitoring, BBHyper Node Agent, noVNC, xterm.js
- Kompatibilitet — QEMU-konsolkanal og understøttet browser
- Rolle — Support Technician
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/92)
- Verifikationsbevis — CI 46564171348 verificerede serielt input og output, adgangskontrol og genforbindelse gennem installeret HTTPS-proxy, management og mTLS-agent på en KVM-gæst uden netkort.
- Verifikationsbevis — En lokal Chrome-prøve med PGlite og en RFB-testagent verificerede noVNC-billede, tastatur, museklik, Ctrl+Alt+Del, genforbindelse og journalføring.
- Verifikationsbevis — CI 46578262464 gennemførte den grafiske konsolprøve over installeret HTTPS. Den grafiske Debian-gæst viste billeddata og modtog tastatur- og museinput.
- Verifikationsbevis — CI 46579935902 åbnede den installerede serielle konsol, men den grafiske gæsts klarmelding nåede ikke testens tidsfrist.
- Verifikationsbevis — Gamer-PC’ens KVM-prøve startede en Linux-gæst, læste dens private VNC-håndtryk og kontrollerede, at QEMU returnerede synligt gæsteindhold som PNG. Den installerede HTTPS-prøve er udvidet med rettighedskontrol og hentning af PNG under en aktiv konsol.
- Verifikationsbevis — Kørsel 49590121166 på 5635d37 viste både BBHYPER_GRAPHICAL_CONSOLE_OK og BBHYPER_SERIAL_CONSOLE_OK. Testgæsten kvitterede for tastatur og mus. Læserollen blev afvist, og supportrollen kunne tilslutte. Den serielle forbindelse kunne åbnes igen efter afbrydelse.

**Acceptkriterier**

- Brug tastatur og mus i browseren på en gæst uden netværksforbindelse. Afprøv tilladte og afviste konsolroller samt afbrudte sessions.

## 092 · Historical metrics

Historiske CPU-, RAM-, disk- og netværksgrafer. Forsidens I/O-serie viser værternes I/O-ventetid i procent.

- Implementering — Implemented
- Test — KVM-prøven sammenlignede målt belastning og ressourcehistorik. PostgreSQL-prøven dækkede retention, nulstilling og forældelse.
- Afhængigheder — inventory, authorization, monitoring
- Kompatibilitet — Tilgængelige node-, gæste-, disk- og netværksmålinger
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/93)
- Verifikationsbevis — TestMetricHistoryDatabase verificerede fire måletyper, nulstillede tællere, forældelse, deduplikering, retention og organisationsafgrænsning i PGlite.
- Verifikationsbevis — En lokal Chrome-prøve gennem HTTPS viste CPU, RAM, disk og netværk. Panelet bevarede historikken og viste forældelse efter tab af testagenten.
- Verifikationsbevis — TestInstalledMetricHistory bestod på den offline-installerede KVM-vært i GitHub Actions 46572319636 på f2f80aa.
- Verifikationsbevis — PGlite beregnede 12,5 % og 0 % fra Linux-tællere i testdata. Chrome viste den CPU-vægtede værdi i begge sprog og en tankestreg ved manglende eller forældede data.
- Verifikationsbevis — Chromium på BB afprøvede fire grafer, tastaturbetjent tidsmarkør, valg af vært, VM og periode, forældelsesmarkering og CSV med de viste målinger. Prøven kørte på dansk desktop og engelsk mobil med simuleret management-API.
- Verifikationsbevis — Den udvidede Chromium-prøve i begge sprog afgrænsede klynger og værter efter datacenter, beholdt den valgte VM hvor den stadig var tilgængelig og hentede historik for den nye vært med den bevarede måleperiode.
- Verifikationsbevis — PostgreSQL 17 beregnede IOPS, overførselshastighed, latenstid, aktiv tid og kødybde fra særskilte datastoretællere. En ufuldstændig lagerobservation bevarede lageret med forældet status. Skift af tællerkilde gav ingen rate på tværs af skiftet, og en anden organisation fik afvist opslaget.
- Verifikationsbevis — Chrome-prøven viste de fem lagergrafer og kontrollerede aksernes placering, periodevalg, CSV og tastaturfokus på dansk desktop og engelsk mobil. Browseren brugte simulerede API-svar.
- Verifikationsbevis — OpenZFS 2.3.9 målte 1.252 skrivninger i sekundet, 24.378.237 byte/s og 0,133 ms gennemsnitlig skrivesvartid på et filbaseret testspejl i KVM på Gamer-PC’en.
- Verifikationsbevis — PostgreSQL 17 gemte særskilte IOPS-, overførsels-, svartids- og kømålinger for to ZFS-puljer. En måling, som blev modtaget i to værtsforespørgsler, indgik én gang. Chrome åbnede den valgte puljes grafer og eksporterede ventende og aktive I/O-forespørgsler i hver sin kolonne på dansk desktop og engelsk mobil.
- Verifikationsbevis — Kørslerne 49590120994 og 49590121166 på 5635d37 gennemførte TestMetricHistoryDatabase og den installerede BBHYPER_METRIC_HISTORY_OK. Fremtidige værts-, disk- og ZFS-prøver ændrede ikke seneste gyldige måling.

**Acceptkriterier**

- Skab kendt belastning, sammenlign tidsserier med lokale målinger og kontrollér retention og markering af forældede observationer efter afbrydelse.

## 093 · Notifications

Alarmer via e-mail, webhooks og webinterface.

- Implementering — Implemented
- Test — SMTP, webhooks og webpanel med deduplikering, kvittering, cooldown og vedligeholdelse er afprøvet. Der er tilføjet nye hændelseskilder.
- Afhængigheder — inventory, authorization, monitoring
- Kompatibilitet — Konfigureret SMTP, testwebhook og autoriseret bruger
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/94)
- Verifikationsbevis — TestNotificationLifecycle leverede samme alarm til SMTP og signeret HTTPS-webhook i PGlite og verificerede cooldown, kvittering, vedligeholdelsesvinduer, retry og genoptagelse af køen.
- Verifikationsbevis — TestSMTPRequiresTLS accepterede implicit TLS og STARTTLS og afviste SMTP uden TLS. TestWebhookProfilesAndBoundary kontrollerede profiler for Slack, Discord og Teams mod en lokal HTTPS-modtager.
- Verifikationsbevis — En Chrome-prøve med HTTPS og PGlite viste én dæmpet alarm efter to fejl fra testagenten, operatørens kvittering, afvisning af læserolle og manglende CSRF samt flytning til historik efter genoprettet kontakt.
- Verifikationsbevis — Compose bestod værts- og jobalarmforløbet på e51bf69 i GitHub Actions 46575039044. Leveringsprøven på PostgreSQL 17 bestod i kørsel 46575038885.
- Verifikationsbevis — TestInventoryResourceAlerts kontrollerede VM-fejl, utilgængeligt lager, lagerkapacitet, CPU-tærskler og PSI. Testen beviste, at manglende signaler og en ændret opstartsidentitet ikke lukker en aktiv alarm.
- Verifikationsbevis — Chrome-prøven viste VM-, lager- og hukommelsesalarmer fra testagenten og åbnede den berørte VM fra alarmen.
- Verifikationsbevis — PostgreSQL 17 på BB kontrollerede organisationsisolering, kritisk prioritet, antallet over én side og tællerens ændring efter kvittering. Chromium afprøvede klokke, kvittering og læserolle på dansk desktop og engelsk mobil med simuleret API.
- Verifikationsbevis — GitHub Actions 49631269634 og 49631269357 gennemførte PostgreSQL- og Compose-prøver. TestNotificationLifecycle, TestInventoryResourceAlerts og TestReplicationDelayAlerts dækker kanalernes livscyklus, versionsalarmer, værtsmålinger og forsinkelse. Job 152858416801 gennemførte også Go-testtrinnet med BMC-hændelser.

**Acceptkriterier**

- Generér en alarm i alle tre kanaler, verificér deduplikering, cooldown, kvittering og dæmpning i et vedligeholdelsesvindue.

## 094 · Tag-based backups

Automatisk backup baseret på VM-tags.

- Implementering — Implemented
- Test — PostgreSQL valgte nye medlemmer ved næste kørsel. En aktiv QCOW2-gæst fortsatte under kopiering af system- og datadisk. Begge blev gendannet med forventet indhold, og samme job kunne gentages.
- Afhængigheder — inventory, authorization, monitoring
- Kompatibilitet — VM-tags og fungerende backupplan
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/95)
- Verifikationsbevis — GitHub Actions 49854048762. PostgreSQL valgte den aktuelle taggruppe i to på hinanden følgende planlagte kørsler efter ændring af medlemmer.
- Verifikationsbevis — GitHub Actions 49861872345. PostgreSQL valgte nye medlemmer ved næste kørsel. En aktiv QCOW2-gæst fortsatte under kopiering af system- og datadisk. Begge blev gendannet med forventet indhold, og samme job kunne gentages.

**Acceptkriterier**

- Vælg en dynamisk taggruppe, ændr medlemmer og verificér næste jobs nøjagtige udvalg og fravalg.

## 095 · Task Manager

Samlet opgavehistorik og realtime-status.

- Implementering — Implemented
- Test — Kø, journal, historik, statusfilter og genetablering efter genstart er afprøvet på installeret KVM og med PostgreSQL. Fritekstsøgning gælder den viste side. Procenter vises, når jobbet leverer en måling.
- Afhængigheder — inventory, authorization, monitoring
- Kompatibilitet — Persistent jobmotor og understøttet realtime-forbindelse
- Rolle — Read Only
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/96)
- Verifikationsbevis — Lokal Chrome med simulerede API-svar viste en ventende snapshotgendannelse i opgavetælleren, skift mellem kopiering, kontrol og registrering samt afslutning. Linux-programmerne er krydskompileret på Windows.
- Verifikationsbevis — CI 46529991120 køsatte en VM-oprettelse én gang ved gentagelse og viste den faktiske afvisning fra agenten uden QEMU.
- Verifikationsbevis — CI 46529991347 læste den fuldførte oprettelsesjournal efter genstart af management og bekræftede, at VM'en fortsat kørte.
- Verifikationsbevis — PostgreSQL 17 på en isoleret Debian 13-vært registrerede et job med udløbet reservation til gendannelse, mens en anden jobtype kørte. Et job med fremtidig starttid ventede i køen.
- Verifikationsbevis — TestHostRestartQueue i PGlite afviste forældet boot-id og adgang fra en fremmed organisation, og afsluttede den ventende opgave med agentens kvittering for en ny opstart. Debian 13-prøven afviste bekræftelse på samme boot og respekterede en offline-opdateringsreservation.
- Verifikationsbevis — Kørsel 49608254322 på e1b0412 bekræftede BBHYPER_JOB_HISTORY_REATTACHED_OK og BBHYPER_HOST_RESTART_RECONCILED. Efter genstart gav samme anmodning samme job med identisk journal fra kø til kørsel og én afslutning, samme opstarts-id i kvitteringen og én post i den filtrerede historik. Genafsendelse udløste ingen ny genstart.

**Acceptkriterier**

- Følg et job fra kø til slutstatus, kontrollér operation journal og progress og genstart master undervejs. Verificér reattachment uden gentaget destruktiv handling.

## 096 · Metrics export

Prometheus, OpenMetrics og Grafana-integration.

- Implementering — Implemented
- Test — Prometheus og OpenMetrics er afprøvet med adgangskontrol. Grafana hentede målt RAM fra en BBHyper-vært i Compose. I/O-ventetid er desuden kontrolleret i begge eksportformater.
- Afhængigheder — inventory, authorization, monitoring, Prometheus
- Kompatibilitet — Prometheus-scraper og understøttet OpenMetrics-format
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/97)
- Verifikationsbevis — Prometheus 3.16.0 hentede de forventede målinger gennem HTTPS i Prometheus Text 0.0.4 og OpenMetrics 1.0.0.
- Verifikationsbevis — Chrome-prøven verificerede organisationernes afgrænsning, stabile labels og afvisning af udløbne og tilbagekaldte tokens.
- Verifikationsbevis — Grafana 13.3.2 indlæste dashboardet, hentede RAM-serien for den valgte test-VM fra Prometheus og viste dashboardet i Chrome.
- Verifikationsbevis — GitHub Actions 46572319755 på f2f80aa bekræftede begge scrape-formater og Grafana-forespørgslen mod den registrerede BBHyper-vært i Compose.
- Verifikationsbevis — Kørsel 49590120862 på 5635d37 kontrollerede tokenudstedelse og tilbagekaldelse, begge scrape-formater, tilladte labels og Grafana-forespørgsel på RAM. Kørsel 49590120994 kontrollerede I/O-ventetid 12,5 % som forholdet 0,125 og fravær ved nulstillet tæller.

**Acceptkriterier**

- Scrape de beskyttede metrics, vis testserier i Grafana og verificér formater, labels samt kontrol af følsomme metrics og adgang.

## 097 · Central logging

Central logopsamling og syslog.

- Implementering — Implemented
- Test — To agent-id’er i PostgreSQL og TCP-syslog. Uopnåelig port bevarede hændelsen til nyt forsøg med oprindeligt UTC-tidspunkt.
- Afhængigheder — inventory, authorization, monitoring, syslog
- Kompatibilitet — Understøttet syslog-destination og tilladelser pr. afsender
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/98)
- Verifikationsbevis — GitHub Actions 49854048762. To agent-id’er i PostgreSQL og TCP-syslog. Uopnåelig port bevarede hændelsen til nyt forsøg med oprindeligt UTC-tidspunkt.

**Acceptkriterier**

- Saml logs fra to noder og send til syslog. Verificér kildeidentitet, tidsstempel, historik samt kø ved kort afbrydelse.

## 098 · Support bundles

Diagnostikpakker med fjernelse af følsomme oplysninger.

- Implementering — Implemented
- Test — API, adgangskontrol, filtrering og ZIP-indhold er afprøvet med PostgreSQL 17 og installeret KVM. Chromium er prøvet på dansk desktop og engelsk mobil med simuleret API.
- Afhængigheder — inventory, authorization, monitoring
- Kompatibilitet — Tilgængelig afgrænset diagnostik og gennemprøvet redaktion
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/99)
- Verifikationsbevis — En disponibel database med en VM-opstartsfejl og indlagte testhemmeligheder gav et ZIP-arkiv med vært, VM-konfiguration og tidslinje. Adskillelse mellem værter og organisationer, CSRF, læserolle og revisionslog bestod.
- Verifikationsbevis — Produktionsbuildet blev afprøvet i Chromium på BB. Download, værtsmenu, fejlvisning og skjult handling for en læserolle bestod.
- Verifikationsbevis — TestHostSupportBundleExport i 49590120994 på 5635d37 bekræftede værtsdata, VM-konfiguration og tidslinje med korrekt lagerfejlkode, mens en udvidet kode med testhemmelighed blev udeladt. Installationsprøven 49590121166 kontrollerede ZIP-indholdet før genstart.

**Acceptkriterier**

- Generér pakke til en testfejl med indlagte testhemmeligheder. Verificér, at brugbare konfigurationer og tidslinje er med, og at hemmeligheder er fjernet.

## 099 · Hardware monitoring

RAID, diske, temperatur, strømforsyninger og sensorer.

- Implementering — Implemented
- Test — Virtuelt afprøvet med to Linux-kerner, NVMe, MD og simuleret strømforsyning. Kontrollerede fejl på fysisk RAID, strømforsyninger og sensorer er ikke produktionsvalideret.
- Afhængigheder — inventory, authorization, monitoring, Redfish-or-IPMI-or-iDRAC
- Kompatibilitet — Kompatibelt BMC, SMART, NVMe og controlleradgang
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/100)
- Verifikationsbevis — Agenten læser DMI, Linux-oppetid og tilgængelige CPU-sensorer. Værtsoversigten er afprøvet i Chromium med et testinventar for de felter. Fysisk sensorvalidering afventer.
- Verifikationsbevis — GitHub Actions 49809755991, job 153463359731, bestod Go-prøver med testdata for grupper og kabinetpladser, ufuldstændig controllerstatus, degradering, strømforsyninger og alarm ved frakobling. Prøverne anvendte ingen fysisk RAID-controller.
- Verifikationsbevis — GitHub Actions 49844008517, job 153584928903, verificerede NVMe-temperaturer mod sysfs på begge værter, kritisk alarm for md0 og medlemmet nvme1n1 ved fejl på A samt særskilte alarmer ved simuleret tab af strøm og forsyning på B. Alarmerne blev ophævet efter genopbygning og genetablering. Strømdata kom fra en prøvemappe. StorCLI og særskilte temperaturgrænser afprøves med testdata.

**Acceptkriterier**

- Sammenlign RAID, diskslots, temperatur, strømforsyninger og sensorer med hardwarekilder. Verificér alarm ved kontrolleret fejl på relevant udstyr.

## 100 · Capacity planning

Prognoser og kapacitetssimulering.

- Implementering — Implemented
- Test — Tre virtuelle værtsserier i PostgreSQL med holdout og to scenarier efter tab af en vært gav 4096 MiB råderum og derefter risiko.
- Afhængigheder — inventory, authorization, monitoring
- Kompatibilitet — Tilstrækkelig målehistorik og eksplicitte modelleringsantagelser
- Rolle — Infrastructure Operator
- [GitHub Issue](https://github.com/skovhuus1/BBhyper/issues/101)
- Verifikationsbevis — GitHub Actions 49854048762. Tre virtuelle værtsserier i PostgreSQL med holdout og to scenarier efter tab af en vært gav 4096 MiB råderum og derefter risiko.

**Acceptkriterier**

- Sammenlign prognoser mod holdout-målinger, simuler ekstra VM’er og nedbrud, og verificér synlige usikkerheder og HA-reserve i resultaterne.
