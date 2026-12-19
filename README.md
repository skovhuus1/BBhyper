# BBHyper

BBHyper er en selvhostet virtualiseringsplatform baseret på Debian Stable, Linux KVM, QEMU og LXC. Samme distribution er grundlaget for management, compute, storage og backup. Det fulde produktgrundlag og alle 100 krav står i [Master-MVP v1.0](docs/specifikation.md) og [kravregistret](FEATURE-REGISTRY.md).

## BBHyper 1.0 beta

Betaen er til isolerede testmiljøer. [Start her med installation, opgradering og kendte begrænsninger](docs/beta.md). Se [udgivelser](https://github.com/skovhuus1/BBhyper/releases) for offentliggjorte filer.

## Status på udviklingsgrenen

BBHypers BIOS- og UEFI-menu starter en guidet offlineinstallation med netværk, lokal konto, valg af systemfilsystem og eksplicit diskbekræftelse. Den lokale konsol viser management-IP og HTTPS-adresse, og tastaturmenuen åbner netværksoplysninger, tjenestestatus og administratorlogin. [Installationsguide](INSTALLATION.md#afprøv-et-udviklingsimage) [Testresultater](TESTING.md#verificeret-på-udviklingsgrenen)

Installationsguiden tilbyder **Alt-i-én**, **Virtualiseringsvært** og **Backupvært** fra samme ISO. Backupværten kører modtagertjenesten, når den er aktiveret i managementpanelet. [Vælg værtsrolle](INSTALLATION.md#vælg-værtsrolle)

OpenSSH starter som standard efter ISO-installation. En superadministrator kan ændre og kontrollere SSH-adgangen under **Værtstilslutning → SSH**. BBHyper gemmer indstillingen til næste opstart og registrerer ændringen i revisionsloggen. [SSH i webpanelet](INSTALLATION.md#ssh-i-webpanelet)

Superadministratorer kan åbne **Værtskonsol** på den valgte vært. Terminalen kører som root via den aktive BBHyper-session og den registrerede værtsagents mTLS-forbindelse. BBHyper registrerer åbning og lukning. [Åbn værtskonsollen](INSTALLATION.md#åbn-værtskonsollen)

En administrator kan vælge **Genstart vært** under **Værtstilslutning**. Agenten reserverer gæstestart, kontrollerer aktive gæster og bekræfter genstarten i den samme opgave efter en ny Linux-opstart. Kvitteringen bevares, hvis nedlukningen afbryder svaret fra systemd. [Genstart en vært](INSTALLATION.md#genstart-en-vært)

På en installation med én vært åbner forsiden værtens driftsoversigt. Den viser forbindelsesstatus, målt CPU-, RAM- og lagerforbrug, VM’er og seneste opgaver. Brug **Alle datacentre** til den samlede visning. Under **Værter** kan du vælge en anden vært og se dens rapporterede hardware, temperatur, oppetid, gæster og opgaver. Klik på en VM for at åbne dens arbejdsflade med overblik, konsol, statistik, indstillinger, netværk og lager. Overblikket viser et aktuelt billede af en kørende gæsts skærm, og et klik åbner den centrerede interaktive konsol. Statistik viser historik for CPU, RAM, diskaktivitet og netværkstrafik. Højreklik og menuen med tre prikker åbner handlinger for den valgte ressource, hvor rollen og værten understøtter dem. [VM-konsol og zoom](INSTALLATION.md#åbn-en-vm-konsol-i-browseren) [Forbrugshistorik](INSTALLATION.md#se-forbrugshistorik)

**Indstillinger**, **Netværk** og **Lager** bruger hele arbejdsområdet i VM-vinduet. Når du redigerer VM’en, vises felterne i to kolonner på brede skærme og én kolonne på mobil.

En tilsluttet QEMU Guest Agent viser gæstens status under **Overblik** og dens rapporterede IP-adresser under **Netværk**. **Luk gæsten ned** bruger gæsteagenten, når den understøtter handlingen, og følger VM’en, indtil værten har observeret et stop. Aktivér kanalen ved oprettelse eller på en stoppet VM under **Indstillinger**. [Tilslut QEMU Guest Agent](INSTALLATION.md#tilslut-qemu-guest-agent)

På værten kan en administrator tage et filsystemkonsistent snapshot af en kørende gæsts lokale QCOW2-systemdisk. Systemd lader en ny proces optø gæstens filsystemer, hvis snapshotprocessen stopper. En snapshotkørsel kan bevare de seneste generationer for en bestemt plan. Værtsagenten kan modtage den revisionsbundne kørsel over mTLS og genfinde dens kvittering. En bekræftet generation kan senere gendannes som en selvstændig disk. [Tag et aktivt disksnapshot](INSTALLATION.md#tag-et-aktivt-disksnapshot) · [Bevar de seneste generationer](INSTALLATION.md#bevar-de-seneste-snapshotgenerationer) · [Gendan disksnapshottet](INSTALLATION.md#gendan-et-disksnapshot)

Værtens CLI og managements API kan gendanne en bekræftet generation som en selvstændig, stoppet VM med frakoblet netværk. Nye generationer bevarer VM-konfiguration, EFI-variabler og den vedvarende tilstand for virtuel TPM. Den gendannede VM beholder ekstra netkorts model og placering, så de kan tilsluttes igen under **VM → Netværk**. Management bruger en systemd-opgave på værten med en varig kvittering. **Opgaver** viser kilde, generation og destination og kan genoptage en uafklaret gendannelse. [Gendan snapshotgenerationen som en VM](INSTALLATION.md#gendan-snapshotgenerationen-som-en-vm) · [Følg snapshotgendannelse i management](INSTALLATION.md#følg-snapshotgendannelse-i-management)

Under **Backup og gendannelse → Snapshotplaner** kan en backupadministrator vælge en VM, indstille tidsplan og opbevaring og pausere planen. Panelet viser næste kørsel, opgavestatus og tidspunktet for det seneste bekræftede snapshot. Fra samme plan kan du vælge en generation, som værten stadig har på disken, og gendanne den som en ny VM, når kilden er stoppet. [Planlæg snapshotkørsler fra management](INSTALLATION.md#planlæg-snapshotkørsler-fra-management) · [Gendan fra webpanelet](INSTALLATION.md#følg-snapshotgendannelse-i-management)

Installationsprøven verificerede tre planlagte snapshotkørsler, oprydning af den udløbne generation og opstart af en gendannet VM med bevarede diskdata, EFI-variabler og TPM-tilstand. [Installeret snapshotprøve](TESTING.md#planlæg-og-gendan-gennem-installeret-management)

Under **Infrastruktur → Lager** viser BBHyper det lokale ISO-lager og de ZFS-puljer, som OpenZFS har indlæst på hver vært. Værtsagenten læser puljernes GUID, sundhed og kapacitet gennem OpenZFS. Installationsmediet leverer værktøjerne og en ZFS-driver til den medfølgende Linux-kernel. På eksisterende værter kan du installere OpenZFS fra den signerede Debian-standardprofil. Panelet viser tidspunktet for seneste kontakt og markerer sundhedsstatus som ukendt for ældre observationer. [Offlinepakker til en eksisterende vært](INSTALLATION.md#installér-debian-pakker-manuelt) · [Test af ZFS-inventar](TESTING.md#test-af-zfs-inventar)

Hver ny installation får sit eget OpenZFS-værts-id. Ved genstart importerer værten puljerne i sin lokale ZFS-cache. [OpenZFS om værts-id og import](https://openzfs.github.io/openzfs-docs/Basic%20Concepts/Operations/Boot%20Process.html)

På samme lageroversigt viser **SAN-multipath** én række pr. indlæst Linux device-mapper LUN med WWID, kapacitet og de tilhørende stier. Lageradministratorer kan tage en sti ud af drift eller genaktivere den. Værtsagenten kontrollerer stiens identitet og beskytter den sidste brugbare sti. ISO’en indeholder Debian-pakken `multipath-tools`. På ældre installationer kræver administrationen en kørende `multipathd` og allerede konfigurerede SAN-forbindelser. [Multipath-kravet](FEATURE-REGISTRY.md#028--multipath)

Med `zfs` tilgængelig på værten åbner **Datasæt** puljens filsystemer, volumener og snapshots. Visningen viser komprimering og lagerforbrug og kan filtreres efter navn. Management beder den valgte vært om en aktuel aflæsning over mTLS og binder svaret til puljens GUID.

Lageradministratorer og superadministratorer kan ændre komprimering og oprette snapshots for filsystemer og zvols i en skrivbar pulje. Komprimering gælder nye skrivninger. Underdatasæt kan arve indstillingen. BBHyper registrerer ændringen under **Opgaver** og knytter den til puljens og datasættets GUID. Hvis udfaldet er usikkert, kan administratoren genoptage samme opgave med dens oprindelige ændring.

**Scrub** viser en puljes aktuelle eller senest rapporterede kontrol. På en skrivbar pulje kan en lageradministrator starte kontrol af checksums. **Opgaver** viser fremskridt, eventuel estimeret tid, repareret datamængde og rapporterede fejl. Værten gemmer opgavens ID før start og følger scanningen via dens native starttid. Genoptagelse af et ubekræftet job undersøger samme scanning.

**Opret ZFS-pulje** viser de diske, som den valgte vært kan identificere og kontrollere. Understøttede opsætninger er én disk, spejl, RAIDZ1, RAIDZ2 og RAIDZ3. Lageradministratorer vælger diske og skriver puljens navn for at bekræfte. Værten kontrollerer diskrevision, aktive referencer og kendte signaturer fra filsystemer, RAID og partitionstabeller igen før oprettelsen. OpenZFS skriver konfigurationen i sin startcache, og opgaven viser puljens GUID. Funktionen kræver OpenZFS på værten, udev-links til diskene og den lokale konfigurationsmappe i `/etc/zfs`.

Hvis oprettelsen er ubekræftet, kan administratoren genoptage det oprindelige job. Efter manuel kontrol kan administratoren afslutte jobbet med en ny bekræftelse af puljens navn. BBHyper registrerer afslutningen i revisionsloggen og frigiver jobkøen på værten.

I **Opret VM → Systemdisk** kan VM-operatører vælge en online, skrivbar OpenZFS-pulje, når værten har en aktiv ZFS-driver og BBHypers diskservice. OpenZFS reserverer plads og gemmer disken som et native blokvolumen. VM’en kan starte fra en hentet ISO, og værten viser volumenets allokerede plads. En stoppet VM kan sikkerhedskopieres til et selvstændigt QCOW2-gendannelsespunkt eller eksporteres som OVA, når dens firmware understøtter eksport. Ved VM-sletning kan operatøren beholde volumenet eller fjerne det, når snapshots og kloner er håndteret. [Prøver for ZFS-systemdiske](TESTING.md#test-af-zfs-systemdiske)

Under **Lager → Lagerpolitikker** kan lageradministratorer oprette, redigere og arkivere navngivne regler til OpenZFS-systemdiske. Reglerne kan kræve en bestemt redundans, SSD, en liste over tilladte puljer og et minimum af ledig plads efter oprettelse og udvidelse. Vælg en politik i VM-guiden. BBHyper vælger som udgangspunkt puljen med mest ledig plads blandt dem på den valgte vært, der opfylder reglerne. Værtens agent kontrollerer puljen igen efter eventuel ISO-download og gemmer den anvendte revision med VM’en.

På en stoppet VM med OpenZFS-systemdisk kan du tildele, skifte eller fjerne en politik via **Redigér VM**. Værten kontrollerer reglerne mod VM’ens nuværende pulje. En eventuel flytning til en anden pulje er en særskilt lageroperation. Ved udvidelse beregner OpenZFS den nye reservation, og BBHyper reserverer pladsen, før den virtuelle disk vokser.

Med **Flyt systemdisk** kan lageradministratorer flytte en stoppet VM mellem OpenZFS-puljer på samme vært. Vælg en målpulje, eller lad BBHyper vælge en pulje efter lagerpolitik og plads. Værten kopierer og kontrollerer systemdisken og dens snapshots, før den skifter VM’ens aktive volumen og frigiver pladsen i kildepuljen. Hvis kilden stadig har beskyttede snapshots, bogmærker eller afhængige kloner, bevarer BBHyper den og viser en pause i opgaven. Den samme opgave kan genoptages, når spærringen er væk.

Under **VM → Lager → Lokal replikering** kan du vælge en anden OpenZFS-pulje på samme vært og følge systemdiskens replikering i opgavekøen. Første overførsel opretter et separat, skrivebeskyttet volumen. Den næste inkrementelle overførsel bruger det senest bekræftede fælles snapshot. En replikeringsplan kan køre med et fast interval og vise alderen på det senest bekræftede snapshot i forhold til RPO-målet. [Lokal replikering af en OpenZFS-systemdisk](INSTALLATION.md#replikér-en-openzfs-systemdisk-lokalt)

I VM’ens lagerfane kan du replikere QCOW2-system- og datadiske til et andet lokalt lager. Du kan starte en kopi under drift på en understøttet BIOS-VM eller tillade det i planen og følge alderen på det senest bekræftede punkt i forhold til RPO-målet. Fra værtskonsollen kan du eksportere en verificeret disk fra den valgte generation. [Lokal QCOW2-replikering](INSTALLATION.md#replikér-lokale-qcow2-diske)

Fra værtskonsollen kan du overføre et færdigt QCOW2-punkt til et datastore på en anden vært over SSH. Ved næste overførsel bruges en fælles generation til at sende færre blokke. Målværten verificerer og kvitterer for hver generation. [Overfør et QCOW2-replikapunkt til en anden vært](INSTALLATION.md#overfør-et-qcow2-replikapunkt-til-en-anden-vært)

Under **VM → Lager → Replikering mellem værter** opretter BBHyper et QCOW2-punkt, overfører det direkte over mTLS og gemmer målværtens kvittering. En plan kan køre med fast interval og viser alderen på det senest bekræftede punkt i forhold til RPO-målet. Planen kan sættes på pause fra samme fane. [Replikering mellem værter i webpanelet](INSTALLATION.md#replikér-mellem-værter-fra-webpanelet)

Under **Gendannelsescenter → Isolerede replikaøvelser** kan en administrator vælge et bekræftet QCOW2-punkt og starte en midlertidig gendannet gæst uden netkort. Opgaven gemmer opstartsstatus, resultatet af et valgfrit helbredstjek og målt RPO og RTO. [Isoleret øvelse fra et replikapunkt](INSTALLATION.md#kør-en-isoleret-øvelse-fra-et-replikapunkt)

Under **Gendannelsescenter → Gendannelsesplaner** kan en administrator samle flere VM’er fra samme primære lokation, vælge deres målværter og mållagre og gemme opstartsrækkefølge og afhængigheder. En isoleret planøvelse gemmer de valgte replikapunkter og viser målt RPO og RTO for planen. [Afprøv en gendannelsesplan](INSTALLATION.md#afprøv-en-gendannelsesplan-for-flere-vmer)

Med **Planlæg replikering** kan gendannelsesplanen oprette det første replikapunkt og planlægge efterfølgende replikering på de valgte mållagre. Oversigten viser næste forsøg og det senest bekræftede punkt for hver VM. [Replikering fra gendannelsesguiden](INSTALLATION.md#afprøv-en-gendannelsesplan-for-flere-vmer)

Med **Brug isoleret øvelsesnet** i gendannelsesguiden kan en administrator tildele replikerede gæster segment og IPv4-adresse på én eller flere understøttede målværter. En fælles opgave bevarer forbindelsen mellem afhængige tjenester på samme segment og viser målværter og bekræftede adresser. Segmenterne har ingen uplinks. [Afprøv en gendannelsesplan](INSTALLATION.md#afprøv-en-gendannelsesplan-for-flere-vmer)

På en kørende VM kan klyngeadministratorer med organisationsadgang vælge **Flyt systemdisk under drift** i fanen **Lager** eller i højrekliksmenuen. Det kræver en administreret OpenZFS-systemdisk og en kompatibel, skrivbar målpulje på samme vært. QEMU spejler gæstens skrivninger, mens den kopierer disken. BBHyper holder gæsten kortvarigt på pause ved diskskiftet, gemmer den nye disktilknytning og fortsætter VM’en. I **Opgaver** kan du anmode om annullering, indtil diskskiftet begynder. Når værten har stoppet spejlingen og ryddet op, viser opgaven **Annulleret**. [Prøver for ZFS-systemdiske](TESTING.md#test-af-zfs-systemdiske)

Med **Automatisk balancering** i en lagerpolitik kan BBHyper selv køsætte den samme flytning for stoppede VM’er. Funktionen starter slået fra. Når kildepuljen er under den ledige plads, som VM’ens tildelte politikrevision kræver, vælger køen en anden pulje på samme vært. Valget skal opfylde revisionens redundans, medietype, puljeliste og plads efter flytningen. Hvis kapaciteten mangler, viser **Opgaver** pausen og kan genoptage samme flytning. Før arbejdet startes på værten, kontrollerer management det friske inventar og rettigheden hos den administrator, der aktiverede politikken.

VM’er med en tildelt politik fra før den historiske revisionstabel kan kræve, at en administrator tildeler en eksisterende politikrevision igen før flytning. Så kan BBHyper slå de tilladte puljer op.

Redundansen måles på de synlige OpenZFS-enheder i de holdbare vdevs. SSD-kravet bygger på Linux’ observation af ikke-roterende blokmedier. Ved oprettelse kontrollerer værten den faktiske resterende kapacitet, efter at OpenZFS har reserveret systemdisken. [Lagerpolitikkens acceptkriterier](FEATURE-REGISTRY.md#025--storage-policies)

Klik på et lager i **Lager** for at se de tilknyttede VM-diske, den samlede virtuelle tildeling og den plads, diskene optager. Lageret viser ledig plads og fremhæver tildeling over kapaciteten. Standardlagerets tal kommer fra værtens VM-filsystem. OpenZFS bruger roddatasættets kapacitetsbudget. [Fysiske diske og lagre](INSTALLATION.md#se-værtens-fysiske-diske)

Diskrækkerne viser interne QCOW2-snapshots og OpenZFS-afhængigheder på det valgte lager og under **VM → Lager**. Kendte interne snapshots vises før liveflytning, udvidelse eller sletning af en datadisk, så lagerbegrænsningen er synlig ved handlingen. [Diskinventar](INSTALLATION.md#se-værtens-fysiske-diske)

Management har lokal administration, HTTPS, krypteret opbevaring af agentcredentials og organisationsbaseret adgangskontrol. Værtsagenten læser BBHyper-VM’er via QMP og opdager LXC og det lokale ISO-lager. Compute-motoren kan definere en VM, oprette dens QCOW2-disk og styre den gennem en lokal systemd-enhed. Udviklings-ISO'en er installeret offline på en tom QEMU-testdisk med KVM. På det installerede system er HTTPS, første login, lokal værtsregistrering og genstart af management verificeret. [Installationsguide](INSTALLATION.md) [Offline-installationsprøve](https://github.com/skovhuus1/BBhyper/actions/runs/46522396631)

ISO-bygget kontrollerer ejer og rettigheder for rodmappen og de systemmapper, Redis og PostgreSQL bruger under opstart. Installationsprøven gentager kontrollen efter opstart på den nye disk. [Testresultater](TESTING.md#verificeret-på-udviklingsgrenen)

Installationsguiden tilbyder **Alt-i-én** til første server og **Virtualiseringsvært** til ekstra kapacitet under et eksisterende BBHyper-panel. På den dedikerede vært kører BBHypers agent og lokale konsol. Tilslut værten med en godkendt værtsprofil. [Vælg værtsrolle](INSTALLATION.md#vælg-værtsrolle)

Det signerede ISO kan klargøres til BIOS- og UEFI-PXE. Værten bruger samme installationsguide efter en verificeret HTTP-overførsel fra installationsnetværket. Isolerede BIOS- og UEFI-prøver installerede BBHyper på tomme diske og bekræftede diskopstart med netkortet frakoblet. [Klargør installationsmediet til PXE](INSTALLATION.md#klargør-installationsmediet-til-pxe) · [Testresultat](https://github.com/skovhuus1/BBhyper/actions/runs/47465341377)

Ved installation af en ekstra vært kan en superadministrator udstede en tidsbegrænset registreringskode fra en BMC-opgave eller fra PXE-registreringen i webpanelet. Installeren bruger koden til at verificere managements HTTPS-certifikat og hente den godkendte profil. Efter første opstart bekræfter management værtens identitet og version over mTLS og registrerer den i det valgte datacenter og den valgte klynge. [Registrér den installerede vært](INSTALLATION.md#registrér-den-installerede-vært-med-en-værtsprofil)

På et betroet PXE-net kan en godkendt TPM 2.0-vært hente sin krypterede profil automatisk. Administratoren bekræfter TPM-fingeraftrykket i panelet og klargør installationsmediet med managements HTTPS-certifikatfingeraftryk. [Automatisk PXE-registrering med TPM 2.0](INSTALLATION.md#registrér-en-pxe-vært-automatisk-med-tpm-20)

Under **Værtstilslutning** kan en administrator verificere en ny nodes SSH-fingeraftryk og undersøge dens kompatibilitet og eksisterende arbejdsbelastning. BBHyper gemmer rapporten med organisationsafgrænset historik. SSH-adgangsoplysninger bruges til det enkelte kald. [Kontrollér en ny node](INSTALLATION.md#kontrollér-en-ny-node)

Med en godkendt nodekontrol kan management sende den signerede BBHyper-applikationspakke fra sin cache over SSH. Noden gentager signatur- og SHA-256-kontrollen, gemmer pakken privat og returnerer en kvittering til rapporten. Overførslen fungerer med en lokal release uden internet på noden. [Klargør pakken på den nye node](INSTALLATION.md#klargør-pakken-på-den-nye-node)

Med `bbhyper-release install-bootstrap` kan en ny Debian-node installere BBHypers signerede applikationsfiler fra sin lokale cache. Installationen afviser filkonflikter, kan fortsættes med samme manifest og gemmer versionsfilen til sidst. [Installér applikationsfiler manuelt](INSTALLATION.md#installér-applikationsfiler-manuelt)

Med `install-dependencies` kan en node installere kernel, virtualisering, netværk og øvrige Debian-pakker fra et signeret lokalt pakkesæt. Værktøjet bruger et isoleret netværksnavnerum og en midlertidig APT-konfiguration. [Byg og installér Debians offlinepakker](INSTALLATION.md#byg-og-installér-debians-offlinepakker)

Med et signeret Debian-pakkesæt på management kan en administrator gennemgå profilen i **Værtstilslutning**. Management sender sættet direkte til noden over SSH. Noden verificerer og installerer pakkerne lokalt, og panelet gemmer kvitteringen. Hvis pakkesættet indeholder standardkernelen, viser kvitteringen den installerede kernel og eventuelt behov for genstart. [Installér Debian-pakker via management](INSTALLATION.md#installér-debian-pakker-via-management)

Når Debian-pakkerne er installeret, kan en administrator aktivere en klargjort node fra **Værtstilslutning**. Noden opretter sin egen agentidentitet og starter værtsagenten. Management registrerer værten og placeringen i inventaret efter en vellykket mTLS-kontrol. [Aktivér og registrér noden](INSTALLATION.md#aktivér-og-registrér-noden)

Ved et godkendt kernelskift kan management forberede en engangsopstart i GRUB og genoptage registreringen efter genstart. Den gemte rapport viser, hvilken kernel management venter på. [Genstart som del af nodeaktivering](INSTALLATION.md#aktivér-og-registrér-noden)

Værtsagentens systemd-watchdog kan genstarte en fastlåst agent. Den indgår i appliance-installationen og på nye SSH-tilsluttede noder, når den signerede udgivelse indeholder watchdogkonfigurationen. På en isoleret Debian 13-node kom mTLS-inventaret tilbage med samme nodeidentitet efter agentgenstart. [Nodeaktivering](INSTALLATION.md#aktivér-og-registrér-noden) [Testresultater](TESTING.md#verificeret-på-udviklingsgrenen)

Udviklingsgrenens implementering og teststatus registreres i [kravregistret](FEATURE-REGISTRY.md) og [testdokumentationen](TESTING.md). [Roadmap](ROADMAP.md) følger alle syv milepæle frem til fysisk produktionsvalidering.

I Linux CI bootede en BIOS-testgæst fra et skrivebeskyttet ISO under KVM, og BBHyper modtog gæstens serielle output. Webpanelet opretter VM-definitioner via en persistent jobkø og kan anmode værten om at starte VM’en. Opgavevisningen læser status og journal fra management. Med `bbhyper-release verify --artifact` kan en node kontrollere et opdateringsarkiv offline mod det signerede manifest. [Gæsteboot med KVM](https://github.com/skovhuus1/BBhyper/actions/runs/46527156111/job/142231101161) [Offline-verifikation](CONTRIBUTING.md)

Management finder ventende jobs og udløbne jobreservationer i ét samlet PostgreSQL-opslag. Hver opgavetype behandles uafhængigt. Ændringer af jobstatus og journal gemmes i samme transaktion.

Med `bbhyper-release check` og `fetch` kan managementserveren finde en egnet signeret udgivelse på GitHub, læse dens release notes og gemme pakken i den lokale cache efter kontrol af SHA-256. Ved GitHubs grænse for anonyme API-kald kan BBHyper bruge offentlige releasefiler med samme signaturkontrol. `bbhyper-release stage` importerer en signeret pakke fra et lokalt medie. [GitHub Releases](CONTRIBUTING.md#find-og-hent-en-udgivelse-på-github) [Offline-import](CONTRIBUTING.md#importér-en-signeret-opdateringspakke-offline)

`bbhyper-release plan-node` genverificerer en hentet eller importeret pakke mod nodens installerede version og Debian-udgave. Kommandoen viser planlagte filændringer og markerer konfigurationsforskelle til gennemgang. [Forhåndsvisning på en node](CONTRIBUTING.md#forhåndsvis-en-opdatering-på-en-node)

`bbhyper-release prepare-node` samler en godkendt plan, den signerede pakke, kandidatfilerne og en backup af de berørte filer i en privat mappe på noden. Ændringer i de eksisterende filer kræver en ny godkendelse. [Klargøring på en node](CONTRIBUTING.md#forhåndsvis-en-opdatering-på-en-node)

`bbhyper-release install-node` installerer den godkendte pakke på en monteret systemdisk fra en nedlukket node. `recover-node` kan gendanne de berørte filer efter en afbrydelse, før den nye version er trådt i kraft. [Offlineinstallation og gendannelse](CONTRIBUTING.md#installér-en-godkendt-opdatering-på-en-nedlukket-node)

Eksisterende TLS-certifikater og matchende private nøgler bevares ved genstart og nodeopdatering. Hvis en backupvært har et midlertidigt BBHyper-certifikat, der kun dækker 127.0.0.1, genbruger BBHyper nøglen og udsteder backupcertifikatet til værtens aktive adresse. Efter en registreret installation rydder værten forældede lokale opdateringspakker og transaktioner på samme kanal. Den seneste gendannelsestransaktion og klargjorte nyere opdateringer bevares. [Bekræft den installerede version](INSTALLATION.md#bekræft-den-installerede-version)

Opdateringscenteret gemmer den første bekræftede kontakt, når en opdateret vært svarer over mTLS med sin installationskvittering og den nye version. Historikken viser værten, versionsskiftet, kanalen og den kørende kernel. [Bekræft den installerede version](INSTALLATION.md#bekræft-den-installerede-version)

Hvis forbindelsen afbrydes under en godkendt opstartshandling, kan et senere inventarsvar fra den samme vært afslutte opgaven. Svaret skal matche det registrerede job og opdateringsplanen.

Når opdatereren understøtter det, genereres værtens GRUB-menu fra den installerede version efter den signerede opdatering og før genstarten tilbage til normal drift. [Bekræft den installerede version](INSTALLATION.md#bekræft-den-installerede-version)

Med `bbhyper-release schedule-node` kan en administrator godkende en klargjort plan til installation på værtens egen systemdisk ved næste genstart. BBHyper genkontrollerer den signerede plan og systemfilerne i systemds opdateringstilstand. [Installér under værtens opstart](CONTRIBUTING.md#installér-under-værtens-opstart)

Med **Planlæg til næste genstart** kan en administrator reservere en allerede klargjort plan fra webpanelet. Planlægning og annullering køres som jobs over mTLS. Panelet viser den seneste reservation rapporteret af værten og det efterfølgende installationsresultat. [Planlæg opdatering fra webpanelet](INSTALLATION.md#planlæg-opdatering-fra-webpanelet)

Med **Genstart og installér** kan en administrator godkende genstart af den valgte vært i panelet. Værten kontrollerer sine gæsteprocesser og systemd-opgaver og blokerer nye BBHyper-gæstestarter, mens genstarten behandles. [Godkend genstart fra webpanelet](INSTALLATION.md#godkend-genstart-fra-webpanelet)

Opdateringscentret viser værtens seneste observation og dens tidspunkt ved hver opstartopgave. Administratoren kan følge opgaven og den aktive reservation på mobil, hvor hver tabelrække vises med sine feltoverskrifter. [Planlæg opdatering fra webpanelet](INSTALLATION.md#planlæg-opdatering-fra-webpanelet)

I **Opdateringer** kan en superadministrator se management- og agentversioner, vælge kanal, søge efter en signeret udgivelse og køsætte hentning. **Downloadhistorik** og **Opgaver** viser status og fejl. Ventende hentninger kan annulleres, og en tidligere hentning kan prøves igen med samme manifest. [Konfigurér og brug opdateringscentret](INSTALLATION.md#find-og-hent-opdateringer-fra-webpanelet)

Brug **Tilbage til opgaver** fra en opgaves detaljer for at vende tilbage til listen. Med **Se opgave** fra Opdateringscentret giver **Tilbage til opdateringer** adgang til samme visning igen. Browserens Tilbage og Frem følger opgavens detaljer. På mobil åbner detaljerne øverst og fylder arbejdsområdet.

Vælg en vært i ressourcetræet og klik **Hent diagnostikpakke**. Superadministratorer og infrastrukturoperatører kan også hente ZIP-filen fra værtens handlingsmenu. Pakken indeholder senest registrerede vært- og VM-data og opgavehændelser fra de seneste 24 timer. Download virker også, hvis værten er offline. Pakken bruger et fast sæt felter og udelader legitimationsoplysninger, adresser, navne, stier og fritekst. Hentningen registreres i revisionsloggen.

Management kan sende en signeret pakke fra sin cache til en valgt node via mTLS. Noden genverificerer pakken og returnerer en kvittering til opgavehistorikken. [Distribuér pakken til en node](INSTALLATION.md#distribuér-pakken-til-en-node)

Efter levering kan Opdateringscenteret forhåndsvise kompatibilitet og systemfilændringer på noden. En særskilt godkendelse gemmer pakken, kandidatfilerne og backup på noden. Hvis filerne har ændret sig, kræver noden en ny plan. [Forhåndsvis og klargør på noden](INSTALLATION.md#forhåndsvis-og-klargør-på-noden)

Det manuelle workflow **Udgiv signeret BBHyper** forbinder SemVer-tagget med den testede commit. Det bygger og tester ISO og opdateringspakke, signerer de godkendte filer og kontrollerer dem i GitHub Release-kladden før publicering. [Signering og udgivelse](CONTRIBUTING.md#publicér-en-signeret-release)

Ved opgradering fra `0.1.0-dev.83` klargør den opdaterede agent VM-import og -eksport, første gang den starter. [Klargøring efter opdatering](ARCHITECTURE.md#vm-overførsel-efter-opdatering)

Versionsbundne udviklingsbuilds kontrollerer, at updateren fra `0.1.0-dev.83` kan planlægge installation af den nye pakke. [Bagudkompatibel pakkekontrol](CONTRIBUTING.md#byg-og-publicér-en-lokal-udviklingsrelease)

`bbhyper-release fetch-iso` henter en valgt GitHub-udgivelse som én verificeret `BBHyper-amd64.iso`, også når udgivelsen er delt på grund af GitHubs filgrænse. [Hent og saml installations-ISO](CONTRIBUTING.md#saml-et-opdelt-installations-iso)

`bbhyper-release inspect-bmc` finder optiske mediepladser på et identificeret fysisk Redfish-system. `stage-bmc-media` verificerer et signeret BBHyper-ISO over HTTPS og monterer det skrivebeskyttet på en slukket vært. På understøttede BMC’er kan værktøjet vælge mediet til næste boot og tænde værten. En lokal startfil bevarer forsøget, så strømstatus kan læses igen efter en afbrydelse. [Klargør installationsmedie via Redfish](INSTALLATION.md#klargør-installationsmedie-via-redfish)

**Værtstilslutning → Kontrollér BMC** giver en administrator med nodekontrol en bekræftet Redfish-rapport med system-UUID, hardware, strømstatus og optiske mediepladser. Management kontrollerer TLS-certifikatet og gemmer en revisionspost for den bekræftede identitet. [BMC-kontrol i webpanelet](INSTALLATION.md#klargør-installationsmedie-via-redfish)

En superadministrator kan efter klargøring af et signeret ISO starte installationsguiden fra **Installation fra BMC**. Management gemmer tændforsøget, fjerner de midlertidige BMC-adgangsoplysninger efter brug og aflæser strømstatus ved genoptagelse af et registreret forsøg. Diskvalg og installation fortsætter i værtens konsol. [Start installationsguiden fra webpanelet](INSTALLATION.md#start-installationsguiden-fra-webpanelet)

En værtsprofil forbinder en BMC- eller PXE-opstart med et eksisterende datacenter og en eventuel klynge. BMC’er med en separat virtuel USB-plads kan montere en skrivebeskyttet registreringsdisk, som installeren læser automatisk, når værtsregistrering er valgt. Registreringskode, særskilt FAT-partition og lokal værtskommando er også tilgængelige. Management bekræfter identitet og inventar over mTLS og rydder den midlertidige profil efter kvittering. [Registrér den installerede vært](INSTALLATION.md#registrér-den-installerede-vært-med-en-værtsprofil)

**Fysiske diske** viser læste serienumre, modeller, hardwarestier, fysiske slots, Linux-software-RAID og SMART-resultater. Management gemmer den seneste observation fra værten. Visningen kræver `hardware.disks.read`. Fysiske slots og controllerens SMART-passthrough afhænger af hardwaren. [Diskoversigt](INSTALLATION.md#se-værtens-fysiske-diske)

ISO-downloads kan køsættes samlet fra webpanelet ved at vælge udgaver i OS-kataloget eller indsætte offentlige HTTPS-adresser. Kataloget kontrollerer signerede checksums fra Ubuntu, Debian, Fedora, AlmaLinux, Rocky Linux, openSUSE, Linux Mint og FreeBSD. For CentOS Stream henter kataloget SHA-256 fra CentOS’ officielle HTTPS-kilde og viser kontrolmetoden. Alpine Linux og Arch Linux leverer separate signaturer, som destinationsværten verificerer på selve ISO-filen. Ved katalogvalg i VM-guiden henter eller genbruger værten den verificerede fil og tilslutter den skrivebeskyttet i samme opgave. [Installationsmedier](INSTALLATION.md#første-vm-gennem-webpanelet)

For Windows 10, Windows 11 og Windows Server 2022/2025 kan du hente et ISO-link gennem Microsofts downloadforløb og sætte det ind i OS-kataloget. Destinationsværten henter filen til ISO-biblioteket. BBHyper bruger Microsofts sprogafhængige SHA-256 for Windows 10 og 11. [Windows-medier](INSTALLATION.md#windows-installationsmedier)

**Gennemse ISO-lager** i VM-guiden åbner den valgte værts registrerede mapper. Operatøren kan søge i en mappe eller angive en absolut sti. Værten kontrollerer filen igen ved oprettelse og opstart og tilslutter kilden skrivebeskyttet. [Vælg en ISO fra værtens lager](INSTALLATION.md#vælg-en-iso-fra-værtens-lager)

Under **Installationsmedier → ISO-bibliotek** kan du vælge op til 30 filer ad gangen. Lageradministratorer kan bekræfte manuel sletning i det indbyggede bibliotek. BBHyper beskytter medier, der kan være i brug, og sletter kun den bekræftede filrevision. [Administrér ISO-biblioteket](INSTALLATION.md#administrér-iso-biblioteket)

Lageradministratorer kan skjule og gendanne eksterne ISO-henvisninger i biblioteket. BBHyper gemmer valget for den pågældende vært og filrevision og bevarer kildefilen. [Administrér ISO-biblioteket](INSTALLATION.md#administrér-iso-biblioteket)

VM-guiden og ISO-importen kan hente en permanent ISO fra en manuel HTTPS-adresse. En kilde kan bruge HTTP Basic eller Bearer-token, når destinationsværten har godkendt kildeværten og porten. [Hent en ISO fra en privat HTTPS-kilde](INSTALLATION.md#hent-en-iso-fra-en-privat-https-kilde)

Med **Kildevært** kan VM-guiden vælge medier fra en anden vært. Hvis begge værter registrerer samme fælles lager og læser den samme SHA-256, bruger VM’en filen direkte fra destinationsværtens monteringspunkt. Ellers kan destinationsværten hente en verificeret, midlertidig kopi direkte fra kildeværten som del af VM-jobbet. [Brug en ISO fra en anden vært](INSTALLATION.md#brug-en-iso-fra-en-anden-vært)

Med **Upload ISO** kan operatøren vælge eller trække flere ISO-filer fra egen computer til værtens permanente bibliotek. Værten gemmer hver fils fremdrift, validerer formatet og beregner SHA-256. En afbrudt fil kan genoptages fra samme panel. [Upload en ISO fra din computer](INSTALLATION.md#upload-en-iso-fra-din-computer)

Administratoren kan bekræfte en manuel gæsteinstallation fra VM’ens detaljer, frakoble ISO’en og vælge at beholde mediet. BBHyper rydder en midlertidig ISO, når sidste VM-reference og aktive opgave er væk. Opgavehistorikken viser, om filen afventer oprydning, blev ryddet eller blev bevaret. [Afslut en manuel gæsteinstallation](INSTALLATION.md#afslut-en-manuel-gæsteinstallation)

**Opret VM** kan vælge BIOS eller UEFI med Secure Boot og virtuel TPM 2.0, når værten understøtter valget. VM’en gemmer sine EFI-variabler og TPM-tilstand i sit private lager. [Vælg gæstefirmware](INSTALLATION.md#vælg-gæstefirmware)

Værtskonsollen kan konvertere selvstændige RAW-, QCOW2-, VHD-, VHDX- og VMDK-diske til lokale QCOW2-filer og kontrollere deres læsbare indhold mod kilden. [Konvertér en eksisterende virtuel disk](INSTALLATION.md#konvertér-en-eksisterende-virtuel-disk)

`bbhyper-compute import-vm` opretter en stoppet VM fra den verificerede disk med valg af firmware, SATA eller VirtIO og en lokal portgruppe. [Opret en VM fra en eksisterende virtuel disk](INSTALLATION.md#opret-en-vm-fra-en-eksisterende-virtuel-disk)

På en vært med KVM kan du oprette en Windows Server 2025-VM fra en ISO og gennemføre installationen i HTML5-konsollen. På den afprøvede dev.154-installation fandt Windows Setup SATA-systemdisken, og gæsten startede igen efter **Afslut installation og frakobl ISO**. [Verificeret Windows-forløb](https://github.com/skovhuus1/BBhyper/issues/3#issuecomment-7544406625)

I **Opret VM** kan operatøren vælge **Importér eksisterende disk**, få kontrolleret diskens virtuelle kapacitet og følge konverteringen hos destinationsværten under **Opgaver**. På kompatible værter kan nyere Windows-gæster få SSE4.2 og POPCNT ved import. [Importér en virtuel disk fra VM-guiden](INSTALLATION.md#importér-en-virtuel-disk-fra-vm-guiden)

På værter med pakkeimport kan VM-guiden også læse en OVF- eller OVA-eksport med én selvstændig systemdisk. Guiden foreslår de tilgængelige VM-indstillinger, herunder CPU-valget til nyere Windows fra en BBHyper-eksport, og viser kildenetværk og destinationsvalg pr. ekstra netkort. [Importér en OVF- eller OVA-eksport](INSTALLATION.md#importér-en-ovf--eller-ova-eksport)

VM-guiden kan importere en XVA-fil fra XCP-ng med én HVM-gæst, én systemdisk og højst ét virtuelt netkort. BBHyper læser metadata og kontrollerer diskblokkene på destinationsværten. [Importér en XVA-eksport fra XCP-ng](INSTALLATION.md#importér-en-xva-eksport-fra-xcp-ng)

Du kan eksportere en stoppet VM til OVA fra webpanelet eller værtskonsollen. Webpanelet følger opgaven og giver adgang til det færdige arkiv og dets SHA-256. Brug **Importér som ny VM** på det færdige job for at oprette en ny VM på eksportværten eller overføre arkivet til en anden kompatibel BBHyper-vært. [Eksportér en VM som OVA](INSTALLATION.md#eksportér-en-vm-som-ova)

På værten kan `bbhyper-compute metadata capture` gemme konfiguration og nøgler i et krypteret arkiv. På en managementvært omfatter arkivet også PostgreSQL-data. På en vært med registreret quorumadministrator omfatter det desuden et verificeret snapshot af den aktive quorumdatabase. På et registreret lokalt backupmål, NFS, SMB, SFTP, S3 eller en dedikeret BBHyper-backupnode publiceres arkiv og kvittering under et generations-id. S3-mål med Object Lock kan beskytte arkivet og kvitteringen med målets opbevaringsperiode. Aktivér den daglige backup med `bbhyper-compute metadata schedule`. Gendannelsesværten kan hente arkivet fra et registreret netværksmål, verificere det med den oprindelige kvittering og klargøre indholdet i en privat mappe til gennemgang. En SFTP-gendannelsesvært kan bruge sit eget login. [Krypteret backup af platformmetadata](INSTALLATION.md#krypteret-backup-af-platformmetadata)

**Drift → Gendannelsescenter** samler diskgenfinding og status for klyngegendannelse. Fra en fundet systemdisk kan du oprette en stoppet VM med frakoblet netværk og følge kopieringen under **Opgaver**. Quorumadministratoren kan se, hvilke VM’er der mangler en kontrol, og bede den registrerede ejer kontrollere den oprindelige disk. Efter verifikation frigives klyngen på quorumværten med en frisk isoleringskvittering. [Gennemgå VM’erne før normal drift](INSTALLATION.md#gennemgå-vmerne-før-normal-drift)

På en ny Alt-i-én-installation kan `bbhyper-compute metadata recover-management` aktivere arkivets managementdatabase med de oprindelige konti, adgangspolitikker og nøgler. Det lokale agent-id og værtsregistreringen bevares. [Gendan management på en ny installation](INSTALLATION.md#gendan-management-på-en-ny-installation)

På en geninstalleret vært kan `bbhyper-compute metadata recover-vm` læse en lokal VM fra det krypterede arkiv og genregistrere den med samme id og oprindelige OpenZFS-volumen eller QCOW2-systemdisk. Gennemgå lageret skrivebeskyttet før bekræftelse. Den genregistrerede VM er stoppet og kan startes manuelt efter kontrol af dens tilslutninger. [Genregistrér en lokal VM fra bevaret lager](INSTALLATION.md#genregistrér-en-lokal-vm-fra-bevaret-lager)

Værtskonsollen kan oprette og verificere lokale gendannelsespunkter for stoppede VM’er. En ny VM kan gendannes fra systemdisk, definition og gemt EFI- og vTPM-tilstand, også når management er utilgængeligt. Konsollen kan også gendanne systemdisken som en selvstændig QCOW2-fil eller hente en valgt fil fra et gæstefilsystem i backupen. [Lokal VM-backup og gendannelse](INSTALLATION.md#lokal-vm-backup-og-gendannelse)

Backupjob for stoppede VM’er med QCOW2-systemdisk genbruger uændrede blokke fra separate QEMU-ændringskort for systemdisken og selvstændige QCOW2-datadiske. Et ugyldigt kort udløser en fuld læsning af den pågældende disk. Datadiske med interne snapshots gemmes som komplette QCOW2-filer. Panelet viser status på hver række under **VM → Lager → Virtuelle diske**. [Lokal VM-backup og gendannelse](INSTALLATION.md#lokal-vm-backup-og-gendannelse)

Backupadministratorer kan nulstille ændringssporingen på rækken for den valgte QCOW2-systemdisk eller datadisk under VM’ens **Lager**. Næste backup læser den valgte disk fuldt, og de øvrige diske kan fortsætte inkrementelt. Eksisterende gendannelsespunkter bevares. [Nulstil ændringssporing](INSTALLATION.md#nulstil-ændringssporing)

Ved en BBHyper-styret flytning mellem kompatible QCOW2-lagre kan den enkelte disk fortsætte med inkrementel backup, når værten kan validere diskens oprindelse og ændringskortet. [Flytning af VM-diske](INSTALLATION.md#se-systemdiskens-lagerforbrug)

En gendannelsestest starter en midlertidig kopi på et isoleret netværk, kontrollerer opstart og QEMU Guest Agent og kan køre en applikationskontrol. Testkopien bruger én gæsteagentkanal, også når gæsteagenten allerede er aktiveret i backupen. Rapporten gemmer resultaterne særskilt. [Gendannelsestest på værten](INSTALLATION.md#lokal-vm-backup-og-gendannelse)

**Backup og gendannelse** viser værtens registrerede backupmål, fri plads, gendannelsespunkter og gemte testrapporter. En backupadministrator kan sætte lokal backup, integritetskontrol, gendannelse som ny VM og en isoleret opstartstest i kø på samme vært. En testplan kan løbende vælge det seneste læsbare gendannelsespunkt for en VM på et bestemt backupmål. [Registrér og vis et backupmål](INSTALLATION.md#vis-lokale-backupmål-i-management)

Ved gendannelse som ny VM kan du vælge en anden vært med adgang til samme krypterede backup. En bruger med adgang til at administrere backupmål kan tilslutte det eksisterende mål direkte fra gendannelsesdialogen. Med det publicerede dev.148-image er registrering, gendannelse af VM og disk, fildownload og gæsteopstart afprøvet mellem to installerede BBHyper-værter via SFTP. [Prøve på to installerede værter](TESTING.md#gendannelse-mellem-to-installerede-værter)

Under **Gendan som ny VM → Lager til systemdisk** kan du vælge en skrivbar OpenZFS-pulje på en kompatibel destinationsvært. BBHyper reserverer et eget volumen og sammenligner indholdet med den verificerede systemdisk, før VM’en registreres. En blokbaseret backup skriver systemdisken direkte til OpenZFS. Under **Lager til datadiske** kan du vælge et monteret ext4-, XFS- eller Btrfs-lager på destinationsværten. Det samme valg findes på værtskonsollen. [Vælg lager ved gendannelse](INSTALLATION.md#vælg-lager-til-systemdisken-ved-gendannelse)

**Kontrollér backup** kan også kontrollere et eksternt gendannelsespunkt direkte på et registreret SFTP-, NFS- eller SMB-mål. Værten læser og dekrypterer arkivet og kontrollerer manifest, filer og diskblokke. [Kontrollér et eksternt gendannelsespunkt](INSTALLATION.md#kontrollér-integriteten-af-en-ekstern-backup)

En separat privat offline-nøgle kan dekryptere nye fjernkopier uafhængigt af backupværtens nøgle. Værten kan rotere nøgler og verificere tidligere kopier. En separat gendannelsesvært kan importere et krypteret arkiv med den relevante private nøgle, dokumenteret punkt-id og manifest-SHA-256. [Opsæt og rotér offline-nøgler](INSTALLATION.md#separate-offline-nøgler-og-nøglerotation)

En backupplan kører lokale backups af stoppede VM’er efter et UTC-cronudtryk. Planen verificerer punktet, kopierer det til de valgte lokale eller eksterne backupmål i rækkefølge og kan derefter køre en isoleret gendannelsestest fra det valgte mål. [Konfigurér en backupplan](INSTALLATION.md#planlæg-lokal-vm-backup)

Under **Backupbevaring** eller fra værtskonsollen kan du forhåndsvise en opbevaringspolitik pr. VM eller for et helt lokalt backupmål. Udløb kræver en godkendt forhåndsvisning, kan genoptages efter en afbrydelse og respekterer beskyttede punkter. Blokoprydning kontrollerer referencerne fra de tilbageværende gendannelsespunkter. [Bevar og ryd op i gendannelsespunkter](INSTALLATION.md#bevar-og-ryd-op-i-lokale-gendannelsespunkter)

**Planlagt backupbevaring** gemmer opbevaringspolitikker med UTC-tidsplan og viser næste kørsel, seneste resultat og opgaver for udløb og blokoprydning. [Planlæg backupbevaring](INSTALLATION.md#planlæg-backupbevaring)

Superadministratorer kan registrere lokale backupmål på værtens eget backupområde eller et monteret datalager og vælge en grænse for gemte backupdata. Panelet viser ledig plads under den valgte grænse, og værtens katalog kontrollerer lagerets identitet, når målet genåbnes. [Registrér lokalt backupmål](INSTALLATION.md#registrér-lokalt-backupmål)

Superadministratorer kan teste og registrere et SFTP-mål fra webpanelet med et bekræftet SSH-fingeraftryk, separat gendannelsesnøgle og valgfri båndbreddegrænse. Registrerede SFTP-mål kan modtage krypterede kopier og bruges til lokal gendannelse og automatiske gendannelsestests. [Registrér SFTP som backupmål](INSTALLATION.md#registrér-sftp-som-backupmål)

En almindelig BBHyper-vært kan fungere som backupnode for andre BBHyper-værter, også på et andet site. Backuprollen aktiveres i webpanelet. Separate eksporter har deres egne adgangstokens og kan modtage krypterede kopier til verifikation og gendannelse. [Aktivér en BBHyper-backupnode](INSTALLATION.md#aktivér-en-bbhyper-backupnode)

WebDAV over HTTPS kan modtage krypterede backupkopier og bruges til integritetskontrol og lokal gendannelse. Backupguiden understøtter login med adgangskode eller token og afprøver publicering uden overskrivning. [Registrér WebDAV som backupmål](INSTALLATION.md#registrér-webdav-som-backupmål)

Et monteret USB-drev med ext4 eller XFS kan registreres som et lokalt backupmål med en kapacitetsgrænse. Værten kontrollerer drevets tilknytning og filsystemets identitet, når målet åbnes. Panelet viser status, når drevet afmonteres eller kommer tilbage. [Registrér et eksternt USB-drev](INSTALLATION.md#registrér-et-eksternt-usb-drev)

BBHyper kan sende krypterede kopier til et FTPS-mål med eksplicit eller implicit TLS. Guiden afprøver certifikat, login, krypteret læsning og skrivning samt publicering uden overskrivning. [Registrér FTPS som backupmål](INSTALLATION.md#registrér-ftps-som-backupmål)

Rsync over SSH kan modtage krypterede backupkopier på en Linux-server med standard-Rsync. Guiden kontrollerer serverens SSH-fingeraftryk, overførsel i begge retninger og publicering uden overskrivning. [Registrér Rsync som backupmål](INSTALLATION.md#registrér-rsync-som-backupmål)

Superadministratorer kan teste og registrere et NFSv4.1- eller NFSv4.2-mål i backupguiden. Værten afprøver læsning og atomisk filpublicering og genopretter monteringen, når agenten starter. Brug målet til krypterede kopier, lokal hentning og isoleret gendannelsestest. [Registrér NFS som backupmål](INSTALLATION.md#registrér-nfs-som-backupmål)

Superadministratorer kan registrere et SMB3-share i backupguiden med domæne eller arbejdsgruppe og valgfri undermappe. Værten afprøver login og atomisk filpublicering. Krypteret SMB-transport er slået til som standard. Brug målet til krypterede kopier og gendannelse. [Registrér SMB som backupmål](INSTALLATION.md#registrér-smb-som-backupmål)

Superadministratorer kan teste og registrere et S3-kompatibelt backupmål fra panelet. Adgangs- og gendannelsesmateriale gemmes privat på den valgte vært. Målet kan modtage krypterede kopier og bruges til integritetskontrol og lokal gendannelse. Store arkiver gemmes i dele, læses tilbage med deres afgrænsede version og bliver synlige efter en betinget katalogskrivning. [Registrér S3 som backupmål](INSTALLATION.md#registrér-s3-som-backupmål)

Et S3-mål med Object Lock kan kræve en COMPLIANCE-lås på de objektversioner, der udgør et gendannelsespunkt. Backuphistorikken viser den bekræftede beskyttelsesdato efter kopiering eller integritetskontrol. [Konfigurér tidslåste S3-kopier](INSTALLATION.md#registrér-s3-som-backupmål)

**Opret VM** kan køre unattended Ubuntu Server 24.04 med en privat NoCloud-profil. Installeren og den første opstart fra systemdisken sender hver sin validerede kvittering. Opgavehistorikken følger forløbet og viser den efterfølgende ISO-oprydning. [Ubuntu Autoinstall i VM-guiden](INSTALLATION.md#installér-ubuntu-server-automatisk-fra-vm-guiden)

**Netværksadministration** viser værternes rapporterede portgrupper, VLAN, tilsluttede VM’er og fysiske adaptere. Fysiske adaptere viser linkhastighed og duplex, når driveren rapporterer værdierne. Brugere med adgang til målinger ser trafik ind og ud efter to målinger fra samme adapter. Topologien forbinder adaptere med de VLAN, som værterne har bekræftet. Du kan styre lokale og fælles portgrupper, dedikerede gæsteporte, VXLAN og management-gateway fra samme side. En netværksadministrator kan oprette, omdøbe og fjerne ubrugte grupper efter forhåndsvisning. Under en stoppet VM’s **Netværk** kan du tilslutte, skifte eller frakoble portgruppen og se VLAN’et. Tre KVM-gæster har verificeret trafik og VLAN-adskillelse på samme vært før og efter genstart. [Lokalt gæstenetværk](INSTALLATION.md#tilslut-et-lokalt-gæstenetværk) [KVM-prøve](https://github.com/skovhuus1/BBhyper/actions/runs/46553399088/job/142322281801)

På en fjernvært kan en administrator prøve en statisk IPv4-management-gateway under **Gæstenetværk → Management-gateway**. En ny godkendt forbindelse mellem managementserver og vært kræves for at gemme ændringen. Ved manglende bekræftelse gendanner værten den tidligere gateway. [Gatewayændring](INSTALLATION.md#skift-den-statiske-management-gateway-fra-værtskonsollen)

I **Opret VM** viser feltet **Netværk** portgrupperne på den valgte vært. Du kan vælge **Uden netværk** og tilslutte netværk senere. Hvis værten mangler portgrupper, viser feltet næste trin. Skift af vært nulstiller netværksvalget.

På en stoppet VM kan du vælge netværk direkte under **VM → Netværk** og trykke **Tilslut netværk**. Brug **Skift netværk**, når VM’en allerede har et primært netværk. Hvis værten mangler portgrupper, kan en netværksadministrator vælge **Klargør netværk** og oprette gruppen på den forvalgte vært, også mens VM’en kører. **Tilbage til VM-netværk** åbner den samme VM. Stop VM’en, før du tilslutter netværket.

**Brug internetdeling (NAT)** i VM-guiden eller VM’ens netværksfane bruger værtens internetforbindelse. Gæsten får IPv4, gateway og DNS via DHCP. Panelet forklarer, hvis værtens NAT-portgruppe mangler. [Internetdeling til VM’er](INSTALLATION.md#tilslut-et-lokalt-gæstenetværk)

Netkortets model, portgruppe, VLAN, MAC, IP-adresser og linkstatus vises samlet. På mobil vises de som felter under netkortet. IP-feltet viser blandt andet, om gæsteagenten er deaktiveret, eller om VM’en skal startes. Udvid **Avancerede netværksindstillinger** for at se switch, værts-MTU, udgående grænse, kilde-IP’er og trafikregler.

På en stoppet VM med et netkort kan du vælge **Tilføj netkort** øverst i fanen. Formularen åbner over netkortlisten. Brug **Redigér netkort** på rækken til at skifte portgruppe eller frakoble netkortet. Hvis en tilknyttet portgruppe er ændret eller fjernet, viser rækken **Portgruppe utilgængelig**. Vælg den aktuelle portgruppe for at gemme tilknytningen, også når den bruger samme VLAN. Ændringer træder i kraft ved næste VM-start. Netkortene beholder deres MAC-adresser mellem opstarter, og IP-adresser vises pr. netkort, når gæsteagenten rapporterer dem.

Brugere med `audit.read` kan åbne **Auditlog** under **Opgaver og hændelser**. Vælg en hændelse for at se aktør, tidspunkt, mål og resultat. Søg efter aktør, handlingskode eller mål, eller filtrér på resultat. Oversigten viser poster fra brugerens organisation. Oprettelse og ændring af lokale konti registreres ved gennemførelse, afvisning og fejl.

På en lokal installation samler **Oversigt** værtens ressourceforbrug, VM’er, genveje og seneste opgaver. Vælg en vært under **Værter** for at se dens rapporterede hardware, lager og netværk. I en VM ligger et centreret billede af gæstens skærm i overblikket. Klik på billedet eller **Konsol** for at åbne den interaktive konsol. Netværkstopologiens uplinks åbner den valgte værts portindstillinger.

Netværksfanen viser, om en ændring er i kø, gemt eller kræver handling. Når opgaven er færdig, henter panelet VM’ens aktuelle netkort fra inventaret. Brug **Se opgave** for at åbne detaljerne og **Tilbage** for at vende tilbage til fanen. Brugere uden opgavelæseadgang får bekræftet, at anmodningen er sendt. Hvis en VM skal stoppes, eller en rolle mangler adgang, viser fanen årsagen ved netværksvalget.

Under **Gæstenetværk → Fælles portgrupper** kan netværksadministratoren oprette én portgruppe på op til otte kompatible værter i samme klynge. Alle værter får samme portgruppegeneration på det valgte eksisterende VLAN. Opgaven viser bekræftelsen pr. vært og kan genoptages med samme identitet ved delvis gennemførelse. [Opret en fælles portgruppe](INSTALLATION.md#opret-en-fælles-portgruppe)

Under **Gæstenetværk → Fysiske porte (uplinks)** kan netværksadministratoren forbinde udvalgte VLAN-portgrupper til en dedikeret fysisk Ethernet-port. En utagget LAN-uplink kan vælges som standard for nye VM’er, så gæster med DHCP får en adresse fra LAN-routeren. Forhåndsvisningen viser port, portgrupper og forbindelsestype. [Forbind gæstenetværk til en fysisk port](INSTALLATION.md#forbind-gæstenetværk-til-en-fysisk-port)

I **Gæstenetværk → Portspegling** kan netværksadministratoren spejle et aktivt VM-netkort til et separat netkort på en anden VM på samme vært. [Portspegling til en analysemaskine](INSTALLATION.md#portspejling-til-en-analysemaskine)

Tabellen knytter IPv4- og IPv6-adresser til netkortet via den MAC-adresse, som QEMU Guest Agent aflæser. Øvrige rapporterede adresser vises særskilt. Oversigten viser gæsteagentens status og fjerner tidligere adresser ved et mislykket opslag, eller når værten eller VM’en skifter tilstand.

På en stoppet VM kan en netværksadministrator vælge **Redigér grænse** under det ønskede netkort i de avancerede netværksindstillinger og sætte en udgående grænse i kB/s. Open vSwitch installerer grænsen på det valgte netkorts port ved næste start. Værdien 0 fjerner grænsen ved næste start.

Under **VM → Netværk → Avancerede netværksindstillinger** kan en netværksadministrator vælge **Redigér politik** for et netkort og gemme tilladte IPv4- og IPv6-kildeadresser og regler for indgående og udgående IP-trafik. Reglerne afprøves i den viste rækkefølge og kan matche alle IP-pakker eller TCP/UDP med valgfri modpart i CIDR-format og destinationsport. En tom adresseliste lader alle kildeadresser passere. Vælg også de IPv6-link-local-adresser, som gæsten skal sende fra. Kildeadressefilteret håndterer DHCP-opstart på IPv4 og adresseopslag for de valgte adresser særskilt fra trafikreglerne. Værten installerer politikken på det valgte netkort før opstart og afviser opstarten, hvis installationen ikke lykkes. Netværksfanen viser, når værten har observeret den gemte politik på netkortet. Konfigurationen kræver en værtsversion med nftables-understøttelse.

Under **VM → Indstillinger** kan en stoppet VM på en understøttet vært få en brugerdefineret opstartsorden for systemdisk, ISO og PXE. Automatisk opstart prioriterer et monteret ISO foran systemdisken. Ved brugerdefineret opstart springes manglende medier og frakoblede netkort over. PXE kræver et tilsluttet netkort og en bootserver på netværket. Gæsteagenten leverer operativsystem, kernel og agentversion, når gæsten understøtter opslagene.

Under **VM → Indstillinger** kan en stoppet VM også få en fast CPU-topologi. Antal sokler × kerner pr. sokkel × tråde pr. kerne skal være lig med antallet af vCPU’er. Automatisk topologi bruger QEMU’s standard. Den gemte indstilling anvendes ved næste VM-start og bevares i BBHyper-backup.

Under **VM → Indstillinger → Netkorttype** kan en stoppet VM vælge VirtIO, Intel PRO/1000 MT, Intel 82574L eller Realtek RTL8139, når modellen findes i værtens QEMU. VirtIO er standard for eksisterende og nye VM’er. Det valgte netkort beholder VM’ens MAC-adresse og portgruppe og anvendes ved næste opstart. BBHyper-backup bevarer den gemte model.

**VM → Indstillinger → Oprettet af** viser brugernavnet fra det gennemførte oprettelses-, import- eller gendannelsesjob i organisationen. VM’er uden et kendt job eller en konto med brugernavn vises som **Ukendt**.

På værter med cgroup v2 kan en stoppet VM få en relativ CPU-vægt og et CPU-loft. Vægt 100 er standard. Loftet 100 % svarer til én logisk værtskerne og værdien 0 giver ubegrænset CPU-tid. Værten kontrollerer cgroup-værdierne før QEMU-opstart.

Under **VM → Indstillinger** kan en stoppet VM vælges til automatisk opstart ved næste værtsstart. Forsinkelsen på op til 3.600 sekunder regnes fra det tidspunkt, hvor værtsagenten er klar. Hver VM forsøges startet én gang pr. værtsopstart. Deaktivering inden en planlagt start annullerer den. Ved gendannelse til en ny VM skal automatisk opstart vælges igen.

Angiv et positivt **Minimum for dynamisk RAM** ved oprettelse eller på en stoppet VM. Den sædvanlige RAM-værdi er maksimum, og 0 som minimum vælger fast RAM. Efter opstart kan du ændre RAM-målet inden for intervallet under **VM → Indstillinger → VM-grænser**. VirtIO-balloon-driveren i gæsten skal kunne bekræfte ændringen. Panelet viser det gemte mål og den målte tildeling hver for sig. Det gemte mål bruges igen efter en genstart.

På en kompatibel KVM-vært kan du også tilføje virtuelle RAM-moduler til en kørende VM. Gem et **RAM-loft efter næste opstart** på den stoppede VM, og vælg derefter **Udvid RAM** under **VM-grænser**. Værten kontrollerer ledig RAM og klyngens eventuelle HA-budget. Gæste-OS’et skal kunne tage de ekstra RAM-moduler i brug. Den bekræftede tildeling bevares efter næste opstart. [Udvid RAM på en kørende VM](INSTALLATION.md#udvid-ram-på-en-kørende-vm)

Slå **Virtualisering inde i VM’en** til under VM-oprettelsens avancerede indstillinger eller under **VM → Indstillinger** på en stoppet VM. VM’en får værtens CPU-profil ved næste opstart. Værten skal have adgang til KVM, eksponere Intel VT-x eller AMD-V og have nested-funktionen aktiveret i KVM-modulet. Når en VM har funktionen slået til, kræver opstart fortsat en kompatibel vært.

Under **Opstart og nedlukning → Start efter** vælger du de VM’er på samme vært, der skal køre først. Slå automatisk opstart til på dem, hvis værten skal starte hele kæden. Værten tager højde for de valgte VM’ers startforsinkelse. Hvis en nødvendig VM stadig er stoppet efter yderligere 60 sekunder, springes den afhængige start over, og årsagen registreres på værten. Indbyrdes afhængigheder, der danner en cyklus, afvises.

Ved systemnedlukning beder værten gæsterne i afhængighedskæden om at lukke ned i omvendt rækkefølge. Kommandoen `sudo /usr/lib/bbhyper/bbhyper-compute vm-shutdown-plan` kan også afvikle rækkefølgen separat før vedligeholdelse. Hvis en gæst ikke stopper, beder planen ikke dens nødvendige VM’er om at stoppe og returnerer en fejl. En allerede igangsat systemnedlukning kan fortsætte efter tidsfristen.

Under **VM → Indstillinger → Driftsbeskyttelse** kan en bruger med ret til at redigere VM’er blokere sletning og operatørens nedlukning, tvungne stop eller hårde genstart. Værten håndhæver beskyttelsen. Brugeren kan ændre den, mens VM’en kører. Gæstens egne handlinger og fysisk værtsstrøm følger deres normale adfærd.

**VXLAN mellem værter** forbinder to portgrupper fra webpanelet. Den fælles opgave kontrollerer begge aktive tunnelporte efter anvendelse. **Tjek forbindelse** viser aktuelle VNI’er, transportveje, MTU og pakketal. Værts-CLI’en kan også konfigurere et lokalt tunnelendepunkt. [Forbind to værter med VXLAN](INSTALLATION.md#forbind-to-værter-med-vxlan)

VM’ens detaljer giver adgang til **grafisk konsol** med tastatur og mus og **seriel konsol** til opstartsoutput og tekstlogin. Begge forbindelser går gennem management og værtsagent til VM’ens QEMU-proces. De virker også for gæster uden netkort. [VM-konsol i browseren](INSTALLATION.md#åbn-en-vm-konsol-i-browseren)

**Se forbrugshistorik** viser målte CPU-, RAM-, disk- og netværksserier for værter, VM’er og LXC-containere. Management gemmer målingerne i PostgreSQL og markerer både manglende intervaller og forældede data. [Forbrugshistorik og opbevaring](INSTALLATION.md#se-forbrugshistorik)

**API-tokens** oprettes under Administration → API-tokens med en gyldighed på 1–365 dage. Superadministratorer har som standard `api.tokens.manage`. Rollen kan kun udstede et token med én læserettighed, som ejeren selv har i organisationen. Gem værdien ved oprettelse og send den i HTTP-headeren `Authorization: Bearer <token>` over HTTPS uden sessionscookie. Et token har ikke skriveadgang. Det kan ikke bruges til målingseksport, konsol eller download.

| Rettighed | Tilladte GET-kald under `/api/v1` |
| --- | --- |
| `inventory.read` | `/inventory` |
| `metrics.read` | `/inventory/{id}/metrics` |
| `tasks.read` | `/jobs`, `/jobs/running-count`, `/jobs/{id}` |
| `features.read` | `/features` |
| `audit.read` | `/audit` |

Administratorer med `api.tokens.manage` kan se og tilbagekalde organisationens tokens. Brug en aktiv session til `GET /api/v1/tokens`. Oprettelse via `POST /api/v1/tokens` med `{"name":"Inventar","scope":"inventory.read","days":30}` og tilbagekaldelse via `POST /api/v1/tokens/{id}/revoke` kræver også korrekt Origin og CSRF-token. Begge handlinger logges. Adgangen suspenderes, mens brugeren er deaktiveret eller mangler læse- eller administrationsrettigheden. Tilbagekaldelse er permanent.

**Målingseksport** forbinder BBHyper med Prometheus og Grafana. En superadministrator kan oprette og tilbagekalde tidsbegrænsede tokens. Eksporten viser organisationens aktuelle målinger via HTTPS og leverer et importérbart Grafana-dashboard. [Prometheus og Grafana](INSTALLATION.md#eksportér-målinger-til-prometheus-og-grafana)

**Alarmer** viser utilgængelige værter, fejlede job, uventede VM-stop, fejl og kapacitet på ISO-lageret samt CPU- og hukommelsespres. Operatører kan kvittere og åbne den berørte ressource fra alarmen. En superadministrator kan planlægge vedligeholdelse og vælge SMTP, HTTPS-webhooks, Microsoft Teams, Slack eller Discord til ekstern levering. [Alarmer og notifikationer](INSTALLATION.md#alarmer-og-notifikationer)

**VM-styring** i inventaret kan starte, lukke ned, sætte på pause og fortsætte en VM. Hård genstart og tvunget stop kræver bekræftelse. En stoppet VM kan få ændret navn, vCPU, RAM og portgruppe. Handlingerne journalføres i **Opgaver** og udføres af BBHypers værtsagent. [Styr virtuelle maskiner](INSTALLATION.md#styr-virtuelle-maskiner)

**Slet VM** fjerner en stoppet VM fra værten og inventaret. Infrastrukturoperatøren kan bevare systemdisken og se dens sti i opgaven. En superadministrator kan vælge at slette disken og den lokale VM-tilstand. Værtsagenten beder systemd om at fjerne VM’ens tilstand og kontrollerer, at den er fjernet. Ved en afbrydelse kan sletteopgaven genoptages med det oprindelige diskvalg. [Slet en virtuel maskine](INSTALLATION.md#slet-en-virtuel-maskine)

**Virtuelle diske** under VM’ens lagerfane tilføjer lokal kapacitet under drift efter klargøring af diskkontrolleren. På en stoppet VM kan du frakoble en datadisk og tilslutte den igen. Disken beholder sit lager, sine data og sin SCSI-plads. En kold backup inkluderer også frakoblede datadiske. [Tilføj en lokal datadisk](INSTALLATION.md#tilføj-en-lokal-datadisk)

**Tilslut eksisterende disk** overdrager en frakoblet datadisk mellem to stoppede VM’er på samme vært. Den oprindelige QCOW2-fil bliver på lageret, og BBHyper kan genoptage overdragelsen fra den samme opgave.

**Slet** i datadiskens række fjerner én frakoblet datadisk ad gangen. BBHyper kræver en stoppet VM, det bekræftede VM-navn og sletterettighed. [Slet en datadisk](INSTALLATION.md#slet-en-datadisk)

Fra webpanelet og værtskonsollen kan en administrator montere et filsystem fra systemdisken eller en datadisk i en verificeret VM-backup. Panelet viser en privat, skrivebeskyttet sti på værten og lader administratoren afmontere eller lade monteringen udløbe efter 15 minutter. [Montér en backupdisk skrivebeskyttet](INSTALLATION.md#montér-en-backupdisk-skrivebeskyttet)

Under **Lager → VM-diske til gendannelse** kan en administrator finde BBHyper-diske uden aktiv VM-konfiguration og se deres tidligere VM-id. Søgningen bevarer kildefiler og puljeindstillinger. Vælg **Gendan som ny VM** i panelet eller brug `bbhyper-compute recovery-import` på værten for at kopiere systemdisken til en ny, stoppet VM med frakoblet netværk. [Find VM-diske til gendannelse](INSTALLATION.md#find-vm-diske-til-gendannelse) · [Gendan en systemdisk som en ny VM](INSTALLATION.md#gendan-en-systemdisk-som-en-ny-vm)

**Overskriv en eksisterende VM** fra gendannelsesguiden ved at vælge destinations-VM’en og bekræfte dens navn. En stoppet VM med lokale QCOW2-diske eller en OpenZFS-systemdisk beholder sit id og navn. Et OpenZFS-systemvolumen klargøres på VM’ens eksisterende pulje. Datadiske på de samme SCSI-pladser beholder deres monterede lager. Værten klargør de nye diske, før den gemmer konfigurationen og fjerner de gamle. Ved et afbrudt skift kan du genmontere lageret og genoptage fra opgaven eller værtskonsollen. [Overskriv fra webpanelet](INSTALLATION.md#overskriv-en-eksisterende-vm-fra-webpanelet) · [Overskriv fra værtskonsollen](INSTALLATION.md#overskriv-en-eksisterende-vm-fra-værtskonsollen)

**Udvid systemdisk** giver lager- og superadministratorer adgang til at øge en kørende VM’s lokale QCOW2-disk. Værtsagenten verificerer kapaciteten hos QEMU, før opgaven afsluttes. [Udvid en systemdisk](INSTALLATION.md#udvid-en-systemdisk)

Ved lokale QCOW2-datadiske kan du vælge **Udvid** i den enkelte diskrække på en stoppet VM eller for en tilsluttet disk under drift. En afbrudt udvidelse kan genoptages fra den samme opgave. Efter et tvunget stop kan BBHyper fjerne sine ugyldige ændringskort, når du udvider disken. [Udvid en datadisk](INSTALLATION.md#udvid-en-datadisk)

**I/O-grænser for systemdisk** giver lager- og superadministratorer separate grænser for læsning og skrivning i byte/s og IOPS på lokale QCOW2-systemdiske. En kørende VM får ændringen via QMP. En stoppet VM får sine gemte grænser, før gæsten begynder at køre ved næste start. [Indstil I/O-grænser for en systemdisk](INSTALLATION.md#indstil-io-grænser-for-en-systemdisk)

Lokale QCOW2-systemdiske allokerer fysisk plads efter behov. Inventaret viser diskens logiske kapacitet og de blokke, filsystemet har allokeret. BBHyper kontrollerer pladsen til diskens metadata før første opstart og stiller TRIM til rådighed efter en frigivelsesprøve på diskens filsystem. [Se systemdiskens lagerforbrug](INSTALLATION.md#se-systemdiskens-lagerforbrug)

BBHyper kan oprette, starte, stoppe, fryse, fortsætte, klone og slette LXC-containere fra webpanelet og værtskonsollen. En normal container får sit eget UID- og GID-område. Installationsmediet medtager Debians AppArmor, så LXC kan indlæse sine sikkerhedsprofiler ved opstart. Webpanelet viser de lokale rootfs-skabeloner på den valgte vært. **Opgaver** følger værtsagentens arbejde og tilbyder genoptagelse med samme opgave-id, hvis resultatet er uafklaret. [Styr LXC-containere](INSTALLATION.md#styr-lxc-containere)

Lokale kommandoer kan starte en ny quorumtjeneste med mTLS og overdrage klyngebeskyttet VM-ejerskab efter bekræftet Redfish-fencing. Efter tab af systemdisken kan en erstatningsvært genregistrere en klynge-VM fra dens metadataarkiv med et gennemført ejerskifte i det fungerende quorum. Efter tab af hele quorum kan det tidligere ejerskab læses fra det verificerede snapshot og opbevares i et nyt quorum med opstart og ejerskifte i bero. På erstatningsværten kan en administrator bruge en tidsbegrænset isoleringskvittering til at genregistrere en enkelt VM med dens oprindelige disk. BBHyper kontrollerer de tidligere diskbrugere igen, før quorum tildeler skriveejerskab. Den genregistrerede VM kan derefter startes manuelt fra den validerede vært og opstart. En planlagt værtsgenstart kan forberedes med et genstartspunkt i quorum, så den samme vært efter genstart kan genoptage ejerskabet med en frisk isoleringskvittering. Efter et uplanlagt værtsudfald kan en anden tilmeldt erstatningsvært genregistrere den berørte VM, når den aktuelle ejer er isoleret, og den oprindelige disk er verificeret. Hver ejer kan bekræfte den gendannede VM under drift, og quorum viser, hvilke VM’er der mangler en kontrol. Når alle aktuelle ejere er verificeret og de tidligere diskbrugere er isoleret, kan en administrator genoptage normal ejerskabsstyring med den eksisterende generation for hver VM. [Gendan ejerskabsdata](INSTALLATION.md#gendan-ejerskabsdata-efter-tab-af-quorum) Quorumtjenestens eksekverbare fil følger med ISO’en og kan importeres fra en signeret offlinepakke på eksisterende værter. Automatisk certifikatudstedelse, automatisk failover og fysisk BMC-validering er under udvikling. [Klargøring af quorumtjenesten](INSTALLATION.md#klargør-en-nodes-quorumtjeneste) · [Redfish-fencing](INSTALLATION.md#manuel-overtagelse-med-redfish-fencing)

I **Klyngequorum** kan man vælge en tilsluttet vært og følge stemmer, den bekræftede leder og kontakt til hvert medlem. Administratorer kan tilføje medlemmer, give stemmeret og fjerne medlemmer via den vedvarende opgavekø. Ved tab af quorum skjuler panelet den hidtidige medlemsstatus. [Læs quorumstatus](INSTALLATION.md#læs-quorumstatus) · [Medlemsadministration](INSTALLATION.md#administrér-quorumets-stemmer)

Vælg **Quorumvært** i BBHyper-installationsguiden for at dedikere en separat vært til en stemme. Den kører værtsagent, SSH og den klargjorte quorumtjeneste. Registrér værten i management, tilføj den som medlem uden stemmeret, og tildel den stemmeret, når klargøringen er bekræftet. [Klargør et quorum-medlem](INSTALLATION.md#klargør-et-reserveret-medlem-fra-panelet)

Et reserveret medlem kan klargøres fra den afsluttede medlemsopgave. Destinationsværten danner sine egne nøgler, og certifikatadministratoren underskriver de offentlige anmodninger på sin signeringsmaskine. BBHyper afslutter opgaven, når den kørende tjeneste bekræfter det reserverede medlems-id. [Klargør et reserveret medlem](INSTALLATION.md#klargør-et-reserveret-medlem-fra-panelet)

Efter bekræftet fencing kan destinationsværten starte en overtaget BIOS-VM fra dens oprindelige OpenZFS-volumen. Aktiveringen kontrollerer definitionens revision, lageridentitet og quorumets ejerskab og bekræfter resultatet gennem QEMU. [Start den overtagne VM](INSTALLATION.md#start-den-overtagne-vm)

HA kan registrere værters Linux-boot-id med leases i quorum. Hver vært holder sin egen lease aktiv, så en udløbet lease kan skelnes fra en mislykket quorumaflæsning. [Registrér værtens heartbeat](INSTALLATION.md#registrér-værters-heartbeat-i-quorum)

En klyngeadministrator kan registrere en VM til HA med dens aktuelle ejer, diskidentitet og godkendte destinationsværter. Quorum gemmer politikken og dens kvitteringer, så registreringen kan læses ved afbrudt forbindelse til management. [Registrér en VM til HA](INSTALLATION.md#registrér-en-vm-til-ha)

En tilsluttet vært kan opdage en manglende heartbeat for HA-beskyttede VM’er ved at læse politik, ejerskab og leases ved samme quorumrevision. Resultatet viser, hvilke godkendte destinationsværter der havde en aktiv heartbeat ved aflæsningen. [Se udfald for HA-beskyttede VM’er](INSTALLATION.md#se-udfald-for-ha-beskyttede-vmer)

Godkendte destinationsværter kan afgive en tidsbegrænset parathedsmelding efter kontrol af disk, netværk, CPU og RAM. Ved udfald kan quorum vælge den første validerede destination efter rækkefølgen i politikken. En værtstimer kan gennemføre en på forhånd godkendt automatisk overtagelse, også når managementserveren er offline. En N+1- eller N+2-kapacitetspolitik kan afvise nye HA-godkendelser, hvis den krævede reserve overskrides. En godkendt destinationsvært kan gennemføre en HA-overtagelse med én konsolkommando. Quorum afstemmer kilde, destination og politik, før Redfish må isolere kilden. Efter bekræftet isolering kontrollerer værten det oprindelige OpenZFS-volumen og starter VM’en med dens nye ejerskab. En værtstimer kan genoptage opstart efter ejerskifte, og quorum gemmer den bekræftede VM-opstart. [Overtag en HA-beskyttet VM](INSTALLATION.md#overtag-en-ha-beskyttet-vm)

Med en aktiv N+1- eller N+2-politik indregner quorum eksisterende VM-reservationer og ejerskifter, før det vælger en destination til HA-overtagelse. Det beskytter den afsatte CPU og RAM til øvrige berørte VM’er. [Kapacitet for HA](INSTALLATION.md#kontrollér-n1--og-n2-kapacitet-for-ha)

Et konfigureret gæstebudget beskytter også HA-reserven mod nye almindelige VM-starter. Værten afviser VM’en før QEMU-opstart og viser årsagen i **Opgaver**. [Gæstebudget og HA-reserve](INSTALLATION.md#kontrollér-n1--og-n2-kapacitet-for-ha)

Panelet viser bekræftede HA-overtagelser i alarmer og historik. På VM’er med gæsteagent kontrollerer destinationsværten, om agenten svarer efter opstarten, og gemmer resultatet i quorum. Efter et udfald indhenter management de gemte hændelser og køer dem til aktive notifikationskanaler. [Overtag en HA-beskyttet VM](INSTALLATION.md#overtag-en-ha-beskyttet-vm)

Hvis en gemt tidsplan ikke kan fortolkes eller mangler et muligt næste tidspunkt, sætter BBHyper den berørte backup-, snapshot- eller oprydningsplan på pause. Ret tidsplanen og aktivér den igen. Andre planer kan fortsætte.

Vælg en placering i ressourcetræet og brug genvejene øverst i arbejdsområdet for at beholde placeringen, når du skifter mellem værter, VM’er, containere, lager og netværk. Klynger med samme navn i to datacentre har hvert sit id.

### Værtssensorer

Kolonnen **Sensorer** viser CPU-temperatur, blæserhastigheder og netstrøm på tilgængelige værter. Agenten læser op til 64 blæsere via Linux hwmon og 64 netindgange af typen Mains via power_supply. Ved sensorfejl udelades hastigheden. En måling på 0 RPM udløser ikke i sig selv en alarm. Netstrøm viser den rapporterede indgangsstatus og kan ikke afgøre, om en redundant strømforsyning er defekt.

Prometheus og OpenMetrics viser I/O-ventetid som `bbhyper_resource_cpu_iowait_ratio`. Grafana viser forholdet i procent. Hvis tælleren mangler, er nulstillet, eller der er gået over 90 sekunder mellem målingerne, udelades værdien.

### Opgavehistorik og alarmer

Under **Opgaver** kan du bladre mellem sider med 30 job. Statusfilteret gælder hele historikken. Tekstsøgning og optællinger gælder den viste side, som opdateres hvert andet sekund. Vælg **Nyeste** for at komme tilbage fra en ældre side.

`GET /api/v1/jobs?view=history` kræver `tasks.read` og giver `jobs` og `next`. Brug værdien fra `next` som `before` på næste side, og behold et eventuelt `status`-filter. En tom `next` afslutter listen. Uden `view=history` er svaret fortsat en liste over de seneste 30 job.

Brugere med både `notifications.read` og `tasks.read` kan se den aktuelle fejl i notifikationscenteret og på den aktive jobalarm. Afsluttede alarmer viser aldrig en fejl fra et senere forsøg. Se opgavens journal for de enkelte forsøg.

## Start udviklingsmiljøet

Kør på en Linux-testmaskine med Docker og Docker Compose. Installer og verificér adgang til den lokale testinstans.

```bash
bash scripts/install.sh
python3 tests/deployment_smoke.py
```

Installeren viser adressen til webpanelet. Kopiér den offentlige TLS-certifikatfil fra `.bbhyper/tls.crt` til den klient, der skal verificere forbindelsen. Ved standardopsætning på loopback opretter du den første administrator med brugernavn og en adgangskode på mindst otte tegn. Skripter og Compose-installationer med en ekstern lytteadresse kan fortsat indsende det eksisterende installationstoken direkte til setup-API’et.

På en vært installeret med den guidede ISO logger du ind i panelet med det brugernavn og den adgangskode, du valgte under installationen. Første login opretter webadministratoren og registrerer værten. Eksisterende webkonti med e-mail kan fortsat logge ind med e-mail.

Udvikling og test af appliance-imaget kræver en amd64 Linux-vært. Se [ISO-build, boot og første login](INSTALLATION.md). Passwords, private nøgler og lokale buildresultater holdes uden for Git.

På en vært fra den nye ISO viser den lokale grafiske fuldskærmskonsol webpanelets adresse, forbindelsesstatus og værtsressourcer. Åbn netværksdiagnostik, tjenestestatus eller lokalt login med mus eller tastatur. Værter uden understøttet grafik bruger terminalkonsollen.

## Projekt

- [Arkitektur](ARCHITECTURE.md)
- [Bidrag og review](CONTRIBUTING.md)
- [Versionshistorik](CHANGELOG.md)
- [Sikkerhed](SECURITY.md)
- [Gendannelse](RECOVERY.md)

### Prioritet for udgående VM-trafik

Vælg en stoppet VM og åbn netkortets trafikpolitik. Høj og lav prioritet markerer udgående trafik på værtens TAP med henholdsvis Linux-prioritet 6 og 2. Standard fjerner markeringen ved næste start. Hastighedsgrænsen i kB/s gælder uafhængigt af prioriteten. Funktionen kræver en opdateret agent og en udgangskø, der bruger prioriteten, eksempelvis Linux [PRIO](https://man7.org/linux/man-pages/man8/tc-prio.8.html). BBHyper ændrer ikke kødisciplinen på eksisterende fysiske uplinks. Prioritet reserverer ingen båndbredde og overføres ikke til næste fysiske switch.

### Driftsalarmer

Værtsoversigten viser tællere fra [Linux EDAC](https://docs.kernel.org/admin-guide/RAS/main.html) og manglende eller fejlramte medlemmer af [Linux MD](https://docs.kernel.org/admin-guide/md.html). ECC-visningen er kumulativ siden seneste nulstilling. En positiv tæller holder alarmen åben, indtil tælleren igen er nul. En manglende aflæsning lukker ingen alarm. CPU-temperatur åbner en advarsel ved 90 °C og lukker den ved 85 °C eller lavere. Det er BBHypers visningsgrænser. Andre kilder er SMART-fejl, fejl i ZFS-puljer, blæserfejl og afbrudt netstrøm.

Når agenten afgiver en gyldig quorumobservation uden bekræftet quorum, viser systemet en kritisk alarm for den pågældende vært. Agentens TLS-certifikat giver en advarsel 30 dage før udløb og en kritisk alarm fra syv dage før udløb. En vellykket kontrol i opdateringscenteret opdaterer alarmen for den valgte kanal. En fejlet kontrol bevarer den tidligere alarm.

Replikering kontrolleres hvert minut. Tiden måles fra seneste bekræftede optagelse for samme mål. Før første punkt får planen ét RPO-interval fra aktivering. Pause og sletning lukker den aktive alarm. Manglende målinger og tidsstempler i fremtiden tæller ikke som en vellykket overførsel.

### Statisk IPv4 ved Ubuntu Autoinstall

Vælg et primært VLAN og en vært med `ubuntuStaticNetwork`. Lad netværksfelterne stå tomme for standardopsætningen. API-feltet `autoinstall.network` kan eksempelvis være `{"address":"192.0.2.10/24","gateway":"192.0.2.1","dns":["192.0.2.53"]}`. Gateway er valgfri og skal ligge på samme subnet. Angiv en til tre forskellige DNS-servere. Installationsprogrammet finder kortet på MAC-adressen. Gæsten kontrollerer adressen, eventuel standardrute, de angivne DNS-servere og SSH-nøgler før kvittering. Kontrollen tester opsætningen lokalt og kræver ingen kontakt med en ekstern DNS-server. En eksisterende profil kan ikke overskrives ved at gentage samme job med andre adresser.

### Cloud-init ved diskimport

Vælg en frisk Linux-disk med NoCloud-understøttelse i QCOW2- eller RAW-format. Brug kun et image, du har tillid til. Vælg cloud-init ved import, og angiv værtsnavn, bruger og én offentlig SSH-nøgle. Brugeren får sudo uden adgangskode. Profilen er synlig i job og VM-definition. Indsæt aldrig en privat nøgle. Vælg eventuelt statisk IPv4 og DNS på det primære VLAN. Værten skal have `vmCloudInit` og xorriso. Gæsten startes efter import som øvrige importerede VM’er. Der genereres et skrivebeskyttet CIDATA-medie i VM’ens kørselsmappe ved hver start. VM-id’et angiver den samme instans ved genstart. Cloud-init i gæsten bestemmer, hvilke moduler der køres igen. En eksport af systemdisken indeholder ikke det separate CIDATA-medie.

### Automatisering af lagerpolitikker

Se [CLI, Terraform og Ansible](automation/README.md) for håndtering af VM-lagerpolitikker med BBHypers HTTPS-API. Værktøjerne bruger samme rettigheder og versionskontrol som panelet.

### Følg en snapshotgendannelse

Åbn **Opgaver → Alle igangværende inkl. kø**. Tallet i menuen tæller åbne opgaver, også mens en vært arbejder mellem to forespørgsler. Find den nye VM ved navn. Under **Find på siden** står navn og handling over tidspunktet. Kopiering og sammenligning har hver sin procent fra qemu-img. Ved klargøring og registrering viser panelet aktivitet uden at gætte på resttiden. Kun en bekræftet gendannelse har slutstatus Fuldført. På ældre værter kan målingen mangle. Et spørgsmålstegn ved menuen betyder at status ikke kunne hentes.

API-kaldet `GET /api/v1/jobs/running-count` beholder `running` og giver også `active` for organisationens opgaver med status queued, running eller retrying. Brug `GET /api/v1/jobs?view=history&status=active` for at finde dem på tværs af historikken. Ved snapshotgendannelse er `progress.stage` det sidst modtagne trin og `progress.percent` gælder kun dette trin.

### Brugervejledning i panelet

Åbn **?** øverst. Vælg en kort øvelse, søg fx efter **CPU-vægt**, **VLAN**, **Guest Tools** eller **gendan denne VM**, eller filtrér på et område. Enter åbner det bedst matchende opslag. Under **Teknisk vejledning** findes de lokale afsnit fra INSTALLATION.md. Det udvidede opslagsværk er på dansk og hentes først, når vejledningen åbnes. Øvelser og beregnere bruger eksempeldata. Knapperne ved CPU-indstillinger og snapshotgenerationer åbner det relevante opslag direkte.
