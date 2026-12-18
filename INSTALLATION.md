# Installation

## Byg det samlede udviklingsimage

Kør kommandoerne fra repositoryets rod på en amd64 Linux-maskine med Docker. Isolér `live-build` på en disponibel buildmaskine. Containeren behøver rettighed til at montere og afmontere sit Debian-filsystem.

```bash
mkdir -p .bbhyper-build/image
docker build --platform linux/amd64 --target appliance-artifacts \
  --output type=local,dest=.bbhyper-build/appliance .
docker build -f iso-builder/Dockerfile -t bbhyper-iso-builder .
docker run --rm --privileged \
  --mount "type=bind,src=$PWD,dst=/src,readonly" \
  --mount "type=bind,src=$PWD/.bbhyper-build/appliance,dst=/appliance,readonly" \
  --mount "type=bind,src=$PWD/.bbhyper-build/image,dst=/output" \
  bbhyper-iso-builder
(cd .bbhyper-build/image && sha256sum --check SHA256SUMS)
```

Outputnavnet er `BBHyper-amd64.iso`. Bygget bruger Debian Live til at pakke de installerede grundpakker sammen med BBHypers binarier og webpanel. Installationsforløbet kopierer det lokale filsystem fra mediet. [Debian Live installationsdokumentation](https://live-team.pages.debian.net/live-manual/html/live-manual/customizing-installer.en.html)

De lokale kommandoer bruger version `0.1.0`. Ved et versionsbundet build sætter du `BBHYPER_VERSION` og sender variablen videre med `--build-arg BBHYPER_VERSION` til binærbygget og `--env BBHYPER_VERSION` til ISO-bygget. CI bruger samme versionsnummer til ISO, agent, opdateringspakke og manifest.

## Vælg værtsrolle

- **Alt-i-én** er standard for den første BBHyper-server. Værten kører webpanelet og kan afvikle VM’er og containere. Brug installationskontoen i panelet og på værten.
- **Virtualiseringsvært** tilføjer kapacitet til et eksisterende BBHyper-panel. Værten starter agenten, SSH og virtualiseringen. Den lokale konto bruges på værten, mens webpanelet på managementserveren bruger sine egne konti.
- **Backupvært** modtager backups fra platformens andre værter. Værten starter agenten og SSH, og konsollen viser registreringsstatus og status for backupmodtageren. Efter registrering kan du aktivere modtageren og oprette en eksport under **Backup og gendannelse → BBHyper-backupnode → Administrér**. [Klargør backupmodtageren](#aktivér-en-bbhyper-backupnode)
- **Quorumvært** reserverer værten til en stemme i klyngen. Værten starter agenten og SSH. Konsollen viser, om quorumtjenesten afventer klargøring eller kører. Når du har registreret værten, reserverer du et medlem og klargør det fra panelet. [Klargør quorumværten](#klargør-et-reserveret-medlem-fra-panelet)

Brug en godkendt værtsprofil fra managementserveren til at tilslutte en virtualiseringsvært, backupvært eller quorumvært. Guiden giver mulighed for at indtaste registreringskoden til sidst. Efter installationen viser den lokale konsol IP, MAC-adresse og registreringsstatus. I managementpanelet vises rollen under **Værtstilslutning**. [Registrér en installeret vært](#registrér-den-installerede-vært-med-en-værtsprofil)

Ved automatisk installation uden guiden kan du angive `bbhyper.role=compute`, `bbhyper.role=backup` eller `bbhyper.role=quorum` på installerens kernelkommandolinje og levere en godkendt værtsprofil separat. Uden rollevalg installeres **Alt-i-én**.

## Afprøv et udviklingsimage

Boot først i en disponibel test-VM med en tom systemdisk. **Install BBHyper** er standardvalget i både BIOS- og UEFI-menuen. BBHypers tekstbaserede guide spørger om sprog, tastatur, tidszone, værtsnavn, managementnetværk, værtsrolle og den lokale konto. Vælg DHCP eller fast IPv4 for adgang fra lokalnettet. Du kan også vælge at klargøre netværket senere.

Diskvalget viser firmwaretilstand, RAM, CPU-virtualisering, størrelse og registreret lagersignatur. Efter diskvalget vælger du systemfilsystem. Ext4 er standard, og XFS vises, når de lokale installerværktøjer og kernens XFS-understøttelse kan indlæses. Bekræftelsesskærmen viser filsystemet og kræver, at du skriver det nøjagtige enhedsnavn, før installationen ændrer disken. Guiden gør de øvrige fundne diske skrivebeskyttede under installationen. **Advanced install options** har tekstinstallation, eksperttilstand, automatisk profil og recovery. **BBHyper media status** åbner konsollen på selve mediet.

Når du vælger en tom systemdisk med mindst 10 GiB, tilbyder guiden **Spejl to systemdiske (RAID 1)**, hvis den finder en anden tom, fast disk med samme kapacitet og logiske sektorstørrelse. Vælg den anden disk og systemfilsystemet. Skriv derefter begge enhedsstier i den viste rækkefølge med ét mellemrum. System og swap installeres på hver sit RAID 1-array. Ved UEFI har hver disk sin egen EFI-partition. APT spejler BBHypers opstartsfiler, når begge systemdiske er tilgængelige. Efter en manuel ændring af opstartsfilerne kan en lokal administrator køre `sudo /usr/lib/bbhyper/bbhyper-raid-efi sync`. [Debians RAID-opskrifter](https://www.debian.org/releases/trixie/amd64/apbs04.en.html#preseed-partman-raid)

Ved første opstart åbner BBHypers grafiske værtskonsol som et centreret panel på den primære skærm. Konfigurationsmenuen står til venstre, og den valgte sides status eller handlinger vises til højre. Brug musen, piletasterne eller genvejene **1–5** for at skifte side. Brug **Tab** og **Enter** til handlinger i den valgte side. **DA**, **EN** og **F2** skifter mellem dansk og engelsk. Værten husker det valgte sprog ved næste opstart. **F5** opdaterer, og **Esc** åbner værtsstatus. **Lokalt login** åbner login på terminal 2. Tryk **Alt+F1** for at vende tilbage. Værter uden understøttet grafik bruger terminalkonsollen, hvor **F2** eller **L** skifter sprog, **R** opdaterer, og **Alt+F2** åbner terminal 2. Begge konsoller bruger værtens gemte sprogvalg.

Brug den lokale konto fra installationsforløbet og `sudo` til at hente det offentlige certifikat i `/var/lib/bbhyper/credentials/tls.crt`, når du skal verificere forbindelsen.

Åbn webpanelet direkte fra værten eller en privat IPv4-adresse, også over et routet privat net eller WireGuard. Log ind med administratorens brugernavn og adgangskode fra installationsguiden. Adgangskoden skal have mindst otte tegn. BBHyper opretter den første webadministrator og registrerer værten ved det første vellykkede login. På en automatisk eller avanceret installation uden en forberedt webkonto opretter du den første administrator i panelet. Eksisterende webkonti med e-mail kan fortsat logge ind med e-mail.

Management foretrækker den lokale IPv4-adresse på standardruten. Med én brugbar IPv4-adresse kan konsollen og webpanelet bruge den uden en standardrute. Ved en senere DHCP-tildeling eller ændring af adressen genstarter BBHyper sine managementtjenester på den nye adresse. Konsollen viser HTTPS-linket, når webtjenesten lytter på en aktiv lokal adresse. En lokal administrator kan fastlægge adressen i `/etc/bbhyper/management-address`. Et eksisterende system kan indlæse den valgte adresse med `sudo systemctl restart bbh-init bbh-agent bbh-manager bbh-web`.

Værtsstatus og netværkssiden viser MAC-adressen for interfacet med den valgte management-IP, når interfacet bruger Ethernet.

### Lokale brugere og rettigheder

Åbn **Brugere og rettigheder** for at finde en konto og se dens status, organisationsroller og seneste gennemførte login. Fanen **Roller** viser rettighederne i hver standardrolle. Superadministratorer og auditorer kan læse oversigten for deres egen organisation.

Som superadministrator kan du oprette en webkonto med brugernavn, en adgangskode på mindst otte tegn og en organisationsrolle. Vælg en konto for at skifte dens organisationsrolle eller deaktivere den. Deaktivering afslutter kontoens aktive websessioner. En genaktiveret konto skal logge ind på ny. Panelet registrerer ændringerne i revisionsloggen.

Åbn **Roller → Opret rolle**, giv rollen et navn, og vælg rettighederne i listen. Tildel rollen fra brugerens kontodetaljer. Når du ændrer rollen, bruger API’et de nye rettigheder ved næste anmodning, også fra en aktiv session. En bruger med delegeret brugeradministration kan kun administrere konti og tildele roller inden for sine egne rettigheder. Standardroller administreres af BBHyper. Før du sletter en brugerdefineret rolle, skal den fjernes fra de konti, der bruger den.

### SSH i webpanelet

OpenSSH starter på port 22 på en ny installation. Log ind med den lokale sudo-konto fra installationsguiden og kontrollér værtsnøglens fingeraftryk med `sudo ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` via den lokale konsol. Hver installation genererer sine egne værtsnøgler ved opstart. [Debians OpenSSH-manual](https://manpages.debian.org/trixie/openssh-server/sshd_config.5.en.html)

Åbn **Værtstilslutning → SSH** ved den valgte vært som superadministrator. Panelet viser både den aktuelle SSH-status og indstillingen for næste opstart. **Aktivér SSH** starter tjenesten og aktiverer den ved opstart. **Deaktivér SSH** lukker for nye forbindelser og fjerner automatisk opstart. Valget registreres i revisionsloggen. På en ældre installation skal OpenSSH være installeret, før den opdaterede agent kan styre det.

### Valg af diske ved automatisk installation

Angiv installationsdiskene i `partman-auto/disk` i profilen. Foretræk stabile stier under `/dev/disk/by-id/`. Hvis profilen må geninstallere en disk med registreret lager, angiv dens stabile sti i `bbhyper-installer/overwrite-disks`. Begge felter tager en mellemrumsepareret liste.

Installatøren kontrollerer måldiskene før partitioneringen og slår skrivebeskyttelse til på de øvrige fundne diske i installatørens kernel. Manglende mål, ukendte diskidentiteter og uoverensstemmelser stopper det automatiske forløb før partitioneringen. [Debian Installer-profiler](https://www.debian.org/releases/trixie/example-preseed.txt) [Linux-blokenheder](https://manpages.debian.org/trixie/util-linux/blockdev.8.en.html)

## Klargør installationsmedie via Redfish

Åbn **Værtstilslutning → Kontrollér BMC** som administrator med ret til nodekontrol. Angiv BMC’ens HTTPS-adresse, Redfish-systemstien, det fysiske system-UUID og et betroet TLS-certifikat. Indtast BMC-kontoen, og vælg **Læs BMC-status**. Rapporten viser strømstatus, hardwareidentitet, optiske mediepladser og adgang til engangsvalg af optisk opstart. Management registrerer den bekræftede identitet i revisionsloggen og bruger adgangskoden til den enkelte forespørgsel.

### Start installationsguiden fra webpanelet

Servér den komplette ISO på en fast, versionsbundet HTTPS-adresse, som både managementserveren og BMC’en kan hente direkte. BMC’en skal stole på medieserverens certifikat. Læg `release-manifest.json` og `release-manifest.sig` fra samme udgivelse i en mappe, som managementservicen kan læse. Management bruger de samme betroede offentlige nøgler som opdateringskanalen.

Angiv følgende i managementservicens miljø, for eksempel i en systemd-override for `bbh-manager.service`.

```ini
[Service]
Environment=BBHYPER_BMC_INSTALLER_BUNDLE=/srv/bbhyper/releases/dev.125
Environment=BBHYPER_BMC_INSTALLER_URL=https://provisioning.example.net/releases/dev.125/BBHyper-amd64.iso
```

Hvis medieserveren bruger en privat CA, angiv også en læsbar PEM-fil som `BBHYPER_BMC_INSTALLER_CA_FILE`. Genstart managementservicen efter opsætningen. Hold versionsadressen uforandret, mens en vært bruger mediet.

Log ind som superadministrator, læs BMC-status for den slukkede vært, og vælg den optiske medieplads under **Installation fra BMC**. Bekræft udgivelse og vært, indtast BMC-adgangskoden igen, og klik **Start installationsguiden**. Management verificerer HTTPS-filens størrelse og SHA-256 mod det underskrevne manifest, monterer ISO’en skrivebeskyttet og bekræfter optisk engangsopstart, før den registrerer og sender tændkommandoen. Følg opgaven efter genindlæsning eller genstart af management. Adgangsoplysninger krypteres under opgaven og fjernes ved afslutning, afbrudt tændbekræftelse eller udløb.

Hvis tændingen er registreret, og BMC’en endnu ikke har bekræftet resultatet, kan **Kontrollér opstart** læse strømstatus med den samme TLS-tillid. Læsningen sender ingen tændkommando. Efter fysisk kontrol kan du afslutte forsøget, når BMC’en læser `Off`, og mindst to minutter er gået. Åbn værtens konsol, når strømstatus er bekræftet, og gennemfør diskvalg og installation. Denne status bekræfter tændingen. Installationsforløbet og registrering i klyngen følges gennem værtskonsollen og værtsoversigten.

### Registrér den installerede vært med en værtsprofil

Med en kompatibel ISO fra dev.129 kan du vælge en ledig, separat virtuel USB-plads under **Automatisk værtsregistrering**, inden du starter BMC-opgaven. Vælg værtsnavn, management-IPv4 og placering. BMC’en skal kunne hente en USB-disk med HTTP Basic over HTTPS og stole på managementserverens certifikat. BBHyper monterer USB-disken skrivebeskyttet og bekræfter både USB-disken og det signerede optiske medie, før den tænder værten.

Vælg **Install BBHyper with host registration** i opstartsmenuen og brug den godkendte management-IPv4 i guiden. Efter diskvalget og installationen læser installeren automatisk koden fra den ene skrivebeskyttede USB-disk og kontrollerer managements certifikat, inden den henter profilen. USB-diskens midlertidige adgang udløber ved registrering, hvis BMC-opstartsopgaven fejler eller lukkes, eller efter 24 timer. Frakobl den virtuelle USB-disk i BMC’en efter installationen, så pladsen er ledig næste gang.

Ved manuel levering på BMC vælger du **Klargør værtsregistrering**. Management bruger det kontrollerede system-UUID og udgaven fra det signerede installationsmedie. På et PXE-net vælger du **Værtstilslutning → PXE-registrering → Godkend PXE-vært** og angiver det fysiske system-UUID og versionen på det signerede ISO. For begge forløb angiver du værtsnavn, management-IPv4, datacenter og eventuel klynge.

Vælg **Opret registreringskode** i panelet og **Install BBHyper with host registration** i bootmenuen. Brug samme management-IPv4 i guiden. Efter diskvalget og installationen viser guiden system-UUID og version og beder om koden. Installeren verificerer managements præcise HTTPS-certifikat, henter profilen og gemmer den med root-adgang til første opstart. Management skal være tilgængelig fra installeren over HTTPS og kunne nå værtens agent på TCP 9450.

Koden kan bruges igen ved mistet downloadkvittering, indtil profilen er registreret, erstattet eller udløbet efter 24 timer. Den optages aldrig i PXE-konfigurationen. Ved en ekstern TLS-proxy angives det servercertifikat, som installeren faktisk ser, først i PEM-filen til `BBHYPER_NODE_JOIN_WEB_CERT_FILE`. Certifikatet skal dække managements HTTPS-navn eller IP-adresse.

På en allerede installeret vært kan den lokale administrator gemme registreringskoden i en root-ejet fil med adgangstilstand `0600` og køre følgende. Fjern kodefilen efter brug.

```bash
sudo /usr/lib/bbhyper/bbhyper-release fetch-management-join --code-file /run/bbh-registreringskode
```

En BMC-opgave kan også levere profilen som JSON. **Hent værtsprofil** udsteder en ny profil og erstatter alle tidligere koder og profiler til samme opstart. Læg `bbhyper-management-join.json` i roden på en separat FAT-partition og tilføj `bbhyper.join-partuuid=<PARTUUID>` til installerens kernellinje. Læs PARTUUID for den særskilte profilpartition med `lsblk -o NAME,FSTYPE,PARTUUID`. Installeren monterer den valgte partition skrivebeskyttet. På en allerede installeret vært kan administrator klargøre JSON-profilen fra konsollen.

```bash
sudo /usr/lib/bbhyper/bbhyper-release stage-management-join \
  --profile /sti/til/bbhyper-management-join.json
```

Værten opretter en TLS-nøgle og særskilt agentadgang til managementforbindelsen og genoptager registreringen, når tjenesten og netværket er klar. Management læser hardwareidentitet, installeret version og inventar over mTLS, gemmer værten på den godkendte placering og sletter den krypterede profil samt registreringsbevillingen. Værten fjerner den midlertidige arbejdsprofil efter kvittering. **Registreret, agent online** viser den bekræftede agentforbindelse i BMC-opgaven eller PXE-registreringen.

### Klargør mediet fra kommandolinjen

Brug `bbhyper-release` fra en administrationsmaskine med adgang til BMC’ens HTTPS-interface. Sammenlign systemstien og UUID’et med den fysiske servers inventar. Brug et betroet BMC-certifikat og en særskilt Redfish-konto med adgang til systemstatus og virtuelt medie. Opbevar adgangskoden i en fil, som kun operatøren kan læse.

```bash
bbhyper-release inspect-bmc \
  --origin https://bmc.example.net \
  --system /redfish/v1/Systems/Node \
  --uuid 14e04c41-4d18-438e-a80a-86aba9c4a975 \
  --bmc-ca /trusted/bmc.pem --username operator \
  --password-file /private/bmc-password
```

Rapporten viser strømstatus og optiske pladser, som det valgte system ejer. En plads kan ligge på systemet eller på en BMC-manager, der entydigt er knyttet til det. Montér på en slukket vært. Vælg en tom plads med `inserted: false` og `canInsert: true` i JSON-rapporten. Hvis der er flere pladser, angiv den valgte sti med `--slot`.

Servér den komplette ISO på en fast, uforanderlig HTTPS-adresse, som både administrationsmaskinen og BMC’en kan hente. BMC’en skal stole på webserverens certifikat. Hvis administrationsmaskinen bruger et privat tillidsanker til ISO-serveren, angiv det med `--media-ca`. ISO-adressen skal returnere filen direkte. Hent den signerede udgivelses manifest og signatur fra samme release.

```bash
bbhyper-release stage-bmc-media \
  --origin https://bmc.example.net \
  --system /redfish/v1/Systems/Node \
  --uuid 14e04c41-4d18-438e-a80a-86aba9c4a975 \
  --bmc-ca /trusted/bmc.pem --username operator \
  --password-file /private/bmc-password \
  --iso-url https://provisioning.example.net/releases/BBHyper-amd64.iso \
  --manifest release-manifest.json --signature release-manifest.sig \
  --public-key /trusted/bbh-development-ed25519.pem
```

Kommandoen kontrollerer signaturen, ISO’ens størrelse og SHA-256 før montering. Den bekræfter derefter, at BMC’en har indsat den valgte ISO med skrivebeskyttelse. En gentagelse genkender samme bekræftede medie. Ved en afbrudt handling bruges en ny inspektion af pladsen før et nyt forsøg. [DMTF Redfish VirtualMedia](https://redfish.dmtf.org/schemas/v1/DSP0268_2025.3.pdf#page=1725)

Tilføj `--boot-once`, hvis BMC-rapporten viser `canSetBootOnce: true`, og næste boot skal bruge det monterede ISO. Bootvalget kræver, at BMC’en annoncerer optisk opstart og leverer en revisionsværdi til den betingede Redfish-opdatering. Engangsvalg af CD/DVD kræver en entydig optisk plads. En gentagelse genkender et allerede bekræftet valg af virtuel CD/DVD. På en BMC uden funktionen kan du selv vælge den virtuelle CD/DVD i BMC-konsollen. [DMTF Redfish BootSourceOverride](https://redfish.dmtf.org/schemas/v1/DSP0268_2025.3.pdf#page=452)

Tilføj `--boot-once --power-on --start-record /private/installation-start.json` til samme kommando for at tænde den slukkede vært fra det valgte ISO. BMC’en skal annoncere den almindelige `On`-handling. Værktøjet gemmer system-id, pladsti og udgivelsen i startfilen inden tændingen. Filen indeholder ingen adgangskode. Gentag kommandoen med samme startfil efter et forbindelsesbrud for at læse den aktuelle strømstatus. En rapporteret `On` bekræfter strømstatus. Åbn BMC-konsollen for at følge den guidede installation og bekræfte valget af systemdisk. [DMTF Redfish Reset](https://redfish.dmtf.org/schemas/v1/DSP0268_2025.3.pdf#page=449)

## Klargør installationsmediet til PXE

Brug udgivelsesmappen med `BBHyper-amd64.iso`, `release-manifest.json` og `release-manifest.sig` samt en separat betroet BBHyper-nøgle. Klargør mappen på en amd64 Linux-maskine med `bbhyper-release`, `binutils`, `busybox-static`, `cpio`, `dpkg-deb`, `grub-efi-amd64-bin`, `grub-pc-bin`, `kmod` og `xorriso`.

```bash
BBHYPER_RELEASE_TOOL=/usr/lib/bbhyper/bbhyper-release \
  bash packaging/prepare-pxe.sh /srv/bbhyper/release \
  /etc/bbhyper/update-keys/bbh-development-ed25519.pem \
  http://192.0.2.10/bbhyper /srv/bbhyper/pxe
```

Kommandoen verificerer signaturen og ISO-filen. Servér derefter outputmappen `http/` på den angivne HTTP-adresse og `tftp/` fra din TFTP-server. Giv BIOS-værter bootfilen `boot/grub/i386-pc/core.0` og x86-64 UEFI-værter `boot/grub/x86_64-efi/core.efi` i den eksisterende DHCP-konfiguration. Brug et kontrolleret installationsnetværk og tillad EFI-loaderen i værtens firmware med Secure Boot slået fra under PXE. [GRUB-netværksopstart](https://www.gnu.org/software/grub/manual/grub/html_node/Booting-GRUB-from-the-network.html)

Vælg **Install BBHyper** eller **Install BBHyper (serial console)**. Installeren bruger DHCP til medieoverførslen, kontrollerer ISO’ens SHA-256 og monterer den skrivebeskyttet. Den normale BBHyper-guide styrer valg af disk og permanent managementnetværk. På en vært med flere netkort kan du tilføje `bbhyper.pxe-mac=` efterfulgt af bootkortets MAC-adresse på menupunktets kernellinje. Værten skal have RAM til ISO-filen og den kørende installer.

Et installationsimage med **Install BBHyper with host registration** får også dette valg i den klargjorte PXE-menu, inklusive seriel konsol. [Registrér den installerede vært](#registrér-den-installerede-vært-med-en-værtsprofil)

### Registrér en PXE-vært automatisk med TPM 2.0

1. Start værten i et betroet Linux-miljø, og kør `sudo /usr/lib/bbhyper/bbhyper-release pxe-tpm-identity` med værktøjet fra dev.130 eller nyere. Det viser system-UUID og SHA-256-fingeraftrykket for værtens TPM 2.0-endorsementnøgle. BBHyper bruger standardprofilen ECC P-256 med RSA-2048 som reserve.
2. Åbn **Værtstilslutning → PXE-registrering → Godkend PXE-vært** som superadministrator. Vælg **Automatisk med TPM 2.0**, og angiv de to værdier fra værten, den signerede ISO-version, management-IPv4 og placeringen. Godkend værten, og kopiér PXE-opstartskonfigurationen.
3. Kør `prepare-pxe.sh` som vist ovenfor med opstartskonfigurationen som femte argument. Mediet skal være dev.130 eller nyere. Opstartskonfigurationen indeholder managements HTTPS-adresse og certifikatfingeraftryk. Du kan bruge den samme netværkskonfiguration til flere godkendte værter, som bruger samme managementserver og certifikat.
4. Start værten med **Install BBHyper with TPM host registration** eller det tilsvarende serielle valg. Vælg disk og brug den godkendte management-IPv4 i guiden. BBHyper henter den krypterede profil automatisk og prøver igen efter genstart, hvis TPM eller managementforbindelsen først bliver tilgængelig dér. Godkendelsen udløber efter 24 timer. Panelet viser **Registreret, agent online** efter bekræftet mTLS.

Installeren og den installerede vært skal kunne nå management over HTTPS, og management skal kunne nå agenten på TCP 9450. Brug en betroet DHCP-, TFTP- og HTTP-infrastruktur til den indledende netværksopstart. TPM-registreringen knytter profilen til den godkendte vært. Den godkender selve TPM-nøglen, mens stedets bootinfrastruktur kontrollerer opstartsprogrammerne.

## Forbind to installerede BBHyper-værter

Brug denne vej med to opdaterede alt-i-én-værter, der hver har et HTTPS-panel. Brug en superadministratorkonto i begge paneler. Vælg ét hovedpanel til den fælles drift. Den anden vært skal kunne nå hovedpanelet over HTTPS, og hovedpanelet skal kunne nå den anden værts management-IP på TCP 9450. Brug en stabil IPv4-adresse og et unikt system-UUID.

1. Åbn **Værter → Forbind værter** på begge servere. Vælg **Tilslut denne vært** på den anden server, vælg dens management-IP og kopiér værtsoplysningerne.
2. Vælg **Tilføj en anden vært** i hovedpanelet. Indsæt oplysningerne, kontrollér identitet og placering og vælg **Opret registreringskode**. Koden er privat og kan bruges til at hente profilen indtil bekræftelse eller udløb efter 24 timer.
3. Indsæt koden på den anden vært. Kontrollér adressen omhyggeligt. **Godkend og forbind** giver hovedpanelet vedvarende administratoradgang til denne vært og dens gæster. Den lokale administration bevares. Vælg kun et hovedpanel, du har tillid til.
4. Afvent **Registrering bekræftet** og **Agent online** i hovedpanelet. Registreringen bruger det eksisterende profilforløb med certifikatkontrol og gensidig TLS. Ved manglende svar skal du kontrollere IP, rute, HTTPS-certifikat, klokkeslæt og TCP 9450. En allerede bundet vært kan ikke overskrives gennem guiden.
5. Hvis hovedværten er i en klynge, bruges dens placering. Ellers kan du vælge **Opret klynge med begge værter**. Du kan også åbne **Forbind værter → Opret klynge** senere. Begge værter skal da være online, fritstående og i samme datacenter. Du kan administrere værterne sammen uden at oprette en klynge.

En inventarklynge flytter ingen VM’er og opsætter hverken delt lager, ejerskab eller quorum. Brug kun ét panel til ændringer af en given VM. På værter uden eget panel bruges den lokale registreringskode med `fetch-management-join` som beskrevet ovenfor.

## Kontrollér en ny node

Åbn **Værtstilslutning → Kontrollér ny node** som superadministrator eller datacenteradministrator med organisationsadgang. Angiv en IP-adresse eller et hostname og SSH-porten. Hent SSH-fingeraftrykket, og sammenlign det med værtsnøglens SHA-256-fingeraftryk via serverens konsol eller en betroet kanal. Hvis panelet viser en ECDSA-nøgle, kan du på værten køre `ssh-keygen -lf /etc/ssh/ssh_host_ecdsa_key.pub -E sha256`. Ved Ed25519 bruger du `ssh_host_ed25519_key.pub`.

Bekræft fingeraftrykket, og kør kontrollen med en root-konto via adgangskode eller privat SSH-nøgle. Rapporten viser system, CPU og adgang til `/dev/kvm`, RAM, diske og software-RAID synligt for Linux, netværkskort, ledig plads, tjenester og registrerede gæster. Forslaget til management-interface bruger det lokale interface, der modtog SSH-forbindelsen, eller nodens standardrute. Compute foreslås, når `/dev/kvm` er læsbar og skrivbar for kontoen. Lager foreslås, når en separat disk er synlig uden registrerede partitioner, filsystem eller monteringspunkt. Gennemgå markeringer om eksisterende installationer, gæster, tjenester og data før installation.

Nodekontrollen afvikler inventarkommandoer over SSH. Rapport og revisionsspor gemmes i management, mens adgangsoplysningerne bruges til det enkelte kald.

### Klargør pakken på den nye node

Hent pakkens manifest-id fra **Opdateringer** eller importér udgivelsen i managementcachen med `bbhyper-release stage`. Ved en offline-import til en ny node kan du angive `--installed-version 0.0.0`, også når management allerede kører samme version. Vælg pakkens kanal, og brug den samme betroede offentlige signeringsnøgle ved import og på managementserveren. [Offline-import](CONTRIBUTING.md#importér-en-signeret-opdateringspakke-offline)

Åbn **Klargør installationspakke** i den gemte nodekontrol. Angiv manifest-id og kanal, godkend overførslen og indtast SSH-adgangsoplysningerne. Management forbinder til rapportens IP-adresse og SSH-fingeraftryk og gentager inventarkontrollen i samme forbindelse. Hvis rapportens inventar eller risici har ændret sig, kræver BBHyper en ny nodekontrol.

Management sender sit eget verifikationsværktøj og de betroede offentlige signeringsnøgler via SSH. Noden kontrollerer Debian-udgave, arkitektur, signatur og SHA-256 og gemmer pakken i `/var/lib/bbhyper/bootstrap-cache/<manifest-id>`. Den gemte rapport viser kvitteringen. Et nyt forsøg genverificerer en allerede modtaget kopi og genbruger den, når den matcher.

### Byg og installér Debians offlinepakker

På en isoleret Debian 13 amd64-buildvært kan du hente og signere nodeprofilen fra repositoryet. Uden en alternativ pakkeliste bruger byggeren `host-os/packages.list.chroot` plus `linux-image-amd64`. Standardprofilen medtager OpenZFS-værktøjer, DKMS og kernel-headers. APT henter pakkerne og deres afhængigheder fra Debians signerede arkiver for `main` og `contrib`. [APT-manual](https://manpages.debian.org/trixie/apt/apt-get.8.en.html) · [OpenZFS-pakkerne i Debian](https://packages.debian.org/trixie/zfs-dkms)

```bash
sudo bash packaging/build-node-dependencies.sh \
  /sti/til/bbhyper-release /sti/til/release-signing.pem ./node-dependencies
sha256sum ./node-dependencies/node-dependencies.json
```

### Installér Debian-pakker via management

Placér det signerede pakkesæt fra buildværten i `/var/lib/bbhyper/node-dependencies` på managementserveren. Managementservicen skal kunne læse mappen, `node-dependencies.json`, `node-dependencies.sig`, `Packages` og arkiverne under `pool`. På en installation med en separat cache kan `BBHYPER_NODE_DEPENDENCIES_DIR` sættes i et drop-in til `bbh-manager.service`. Management skal have den offentlige signeringsnøgle i sin tillidsmappe.

Klargør først den signerede BBHyper-applikationspakke i nodens gemte kontrol. Åbn derefter **Installér Debian-afhængigheder**, vælg **Vis signeret pakkesæt**, og gennemgå manifest-id og pakkemål. Godkend installationen, og indtast SSH-adgangsoplysningerne. Management forbinder til det godkendte SSH-fingeraftryk, gentager nodekontrollen og sender de signerede arkiver. Noden kontrollerer hvert arkiv og afvikler APT mod den lokale kopi i et isoleret netværksnavnerum.

Kvitteringen vises i den gemte rapport. Når pakkesættet indeholder Debians standardkernel, viser kvitteringen den installerede og den kørende kernel på installationstidspunktet. Et kernelskift træder i kraft ved opstart med den installerede kernel.

Hvis forbindelsen afbrydes, åbn samme rapport og prøv samme manifest-id igen. En allerede modtaget kopi kan genbruges. Hvis pakken var under installation, forsøger værktøjet at færdigkonfigurere den tidligere transaktion.

### Installér Debian-pakker manuelt

Hvis du kører installationen fra nodens konsol, skal du først overføre mappen til noden. Brug manifest-id'et fra buildværten og den betroede offentlige nøgle. Kør først med `--simulate` for at kontrollere, at pakkesættet dækker nodens aktuelle afhængigheder.

```bash
sudo /sti/til/bbhyper-release install-dependencies \
  --directory /mnt/node-dependencies --expect-manifest "$DEPENDENCIES_MANIFEST_ID" \
  --public-key /sti/til/release-trust.pem --simulate
```

Kør samme kommando uden `--simulate` for at installere pakkesættet. Værktøjet verificerer Ed25519-signaturen, APT-indekset og hver `.deb` før brug. APT får kun adgang til den verificerede lokale pakkekilde. En midlertidig Debian-servicepolitik spærrer automatisk opstart under pakkekonfiguration. Ved et nyt forsøg med samme manifest forsøger værktøjet at færdigkonfigurere en afbrudt `dpkg`-transaktion før APT fortsætter. [Debians servicepolitik](https://manpages.debian.org/trixie/init-system-helpers/invoke-rc.d.8.en.html)

På en eksisterende BBHyper-vært kan du bruge den signerede standardprofil til at installere OpenZFS. Hvis kvitteringen viser et kernelskift, skal værten startes med den installerede kernel, før du kontrollerer ZFS under **Infrastruktur → Lager**. Se [ZFS-inventar](TESTING.md#test-af-zfs-inventar).

### Aktivér og registrér noden

Når Debian-afhængighederne er installeret, åbn den gemte nodekontrol og vælg **Aktivér og registrér node**. Vælg den klargjorte udgivelse, angiv navn og datacenter, og angiv en klynge, hvis værten skal grupperes med andre i inventaret. Godkend aktiveringen og indtast SSH-adgangsoplysningerne. Hvis installationskvitteringen viste et ventende kernelskift, kan du godkende en genstart særskilt.

Management gentager SSH-kontrollen på den godkendte adresse. Noden installerer applikationsfilerne fra sin cache, opretter sin egen agentidentitet og starter `bbh-remote-agent.service`. Sørg for, at management kan nå port 9450 på nodens godkendte IP-adresse. Efter en mTLS-kontrol af agentens identitet og inventar viser panelet **Registreret hos management**.

På en ny SSH-tilsluttet node aktiveres systemd-watchdoggen, når den signerede udgivelse indeholder dens konfiguration. Agenten melder klar, når HTTPS-serveren er startet. Hvis systemd mangler et livstegn i 30 sekunder, genstarter den agentprocessen på værten. Se hændelser med `journalctl -u bbh-remote-agent.service`. En ældre pakke anvender sin oprindelige servicekonfiguration. [Systemd-dokumentation](https://www.freedesktop.org/software/systemd/man/256/systemd.service.html)

Når kernelskiftet kræver genstart, gemmer management registreringen og agentoplysningerne krypteret, før noden kan planlægge genstarten. Debian-værten skal have en verificerbar GRUB-engangsopstart, hvor bootloaderen kan nulstille sit valg. Management fortsætter registreringen over mTLS, når agenten melder både den godkendte BBHyper-version og kernel. Du kan lukke browseren under genstarten. [GRUBs miljøblok og engangsvalg](https://www.gnu.org/software/grub/manual/grub/html_node/Environment-block.html)

Ved afbrudt aktivering kan du åbne den samme rapport og gentage godkendelsen. Noden genbruger den oprindelige identitet. Den gemte rapport viser kvitteringen efter registrering. Agentens private nøgle opbevares på noden. Management gemmer agenttokenet krypteret, og SSH-oplysninger bruges under aktiveringen. Øvrige noderoller er under udvikling.

### Installér applikationsfiler manuelt

Brug en betroet kopi af `bbhyper-release` fra managementinstallationen på den nye Debian 13-node. Kør kommandoen som root med det godkendte manifest-id, pakkens kanal og den betroede offentlige nøgle. Eksemplet viser en udviklingspakke.

```bash
sudo /sti/til/bbhyper-release install-bootstrap \
  --expect-manifest "$MANIFEST_ID" --channel development \
  --public-key /sti/til/bbhyper-release-trust.pem
```

Kommandoen genverificerer signaturen og pakkens SHA-256 før installation. Den afviser konflikt med en eksisterende applikationsfil og skriver versionsfilen efter de øvrige filer. Ved afbrydelse kan samme kommando fortsætte fra den private transaktion med det samme manifest. En gennemført installation genverificeres ved gentagelse. Fortsæt derefter med **Aktivér og registrér node** fra rapporten.

## Ny udviklingsnøgle fra dev.162

Nye udviklingsinstallationer fra dev.162 har begge offentlige nøgler. På en ældre installation skal en administrator tilføje [den nye offentlige nøgle](security/release-trust/bbh-development-dev162-ed25519.pem) på managementserver og berørte noder, før de kan verificere pakker signeret med den. Bevar den eksisterende nøgle til tidligere pakker.

Kontrollér filens SHA-256 mod en værdi bekræftet af udgiveren via en betroet kanal. Kør fra mappen med den originale PEM-fil som root på hver vært i et planlagt servicevindue. Genstart kun de tjenester, der findes på værten.

```bash
printf '%s  %s\n' f3139f7f4758f8e2104447975448569814e356ca52bbf83d5ca96efa8c0d4721 bbh-development-dev162-ed25519.pem | sha256sum -c - &&
  install -Dm0644 bbh-development-dev162-ed25519.pem /etc/bbhyper/update-keys/bbh-development-dev162-ed25519.pem
```

Genstart managementservicen og værtsagenten efter vellykket installation. Hvis kontrollen fejler, skal du stoppe og verificere filens oprindelse.

## Klyngeopdatering med automatisk flytning

For en flytning uden opdatering kan du i **Drift → Opdateringer** åbne **Flyt en VM eller sæt en vært i vedligeholdelse**. Vælg kilde, VM og mål. Valget **Vedligeholdelse** tømmer i stedet værten for egnede gæster. Hold øje med gæster, der kræver manuel håndtering. Ved en ubekræftet flytning skal begge værter kontrolleres før genoptagelse. Brug **Afslut vedligeholdelse** for at åbne for nye placeringer igen. Klyngekravene nedenfor gælder også ved selvstændig flytning.

Planlæg den samme signerede version på alle værter i klyngen. Under **Drift → Opdateringer** viser panelet rækkefølgen. **Opdatér én vært ad gangen** går på pause, hvis der er aktive gæster. **Flyt VM’er automatisk og opdatér** beder om godkendelse af både liveflytning og normal flytning med nedetid. Flytning kræver både opdateringsadgang og ret til VM-styring for organisationen.

- Begge værter skal være tilmeldt samme quorum og have en matchende VM-definition. Målet skal have tilstrækkelig hukommelse, CPU og samme netværksgrupper med samme generation. Systemdisken skal være den samme delte QCOW2-fil med understøttelse af udvidede attributter i `trusted` og OFD-låse mellem værterne. En kopi af disken er utilstrækkelig.
- BBHyper foretrækker et mål med samme CPU-profil, virtualiseringsform og QEMU-binærfil. Ved liveflytning går gæstens tilstand gennem managementtjenestens to mTLS-forbindelser. Ved forskellig profil eller en VM med eksempelvis CPU-hotplug vælges normal flytning med kontrolleret nedlukning. Gæsten skal kunne lukke ned via gæsteagent eller ACPI.
- Lokal firmwaretilstand, tilsluttet installationsmedie, nedlukningsbeskyttelse, ZFS-volumener og aktive containere kan blokere opdateringen. Der sker ingen automatisk tvangsslukning. En allerede påbegyndt liveflytning skifter aldrig automatisk til en kold flytning.
- I **VM-flytninger** vises kilde, mål, metode og status. Ved et mistet svar skal du kontrollere begge værter og bruge **Genoptag** på den samme plan. En igangværende overdragelse spærrer for annullering. Før genstart og næste vært kontrolleres VM-status igen. Efter genstart kræves den planlagte version og en installationskvittering fra den rigtige vært.

## Find og hent opdateringer fra webpanelet

Udviklings-ISO’en installerer BBHypers offentlige signeringsnøgler i `/etc/bbhyper/update-keys` og vælger kanalen **Udvikling**. Webpanelet viser **BBHyper · via Management API**. Management henter og signaturkontrollerer en udgivelse én gang og sender den til de valgte noder. Kun management skal have adgang til udgivelseskilden. Ved et andet repository installerer administratoren de relevante offentlige Ed25519-nøgler som `.pem`-filer i samme mappe. For et privat repository kan administratoren give management et afgrænset read-only token med en systemd-drop-in til `bbh-manager.service`.

```ini
[Service]
LoadCredential=github-update-token:/etc/bbhyper/credentials/github-update-token
Environment=BBHYPER_UPDATE_TOKEN_FILE=%d/github-update-token
```

### Tilslut en privat udgivelseskilde

1. Opret et separat token med læseadgang til udgivelsesrepoets indhold. Undgå personlige arbejdstokens, og hold nøglen ude af ISO, browser og versionsstyring.
2. Kør følgende på den centrale managementserver som root i Bash. Værdien indtastes skjult og gemmes i en fil, som kun root kan læse.

```bash
(
  set -eu
  set +x
  umask 077
  install -d -m 0700 /etc/bbhyper/credentials
  read -rsp 'Adgangsnøgle til udgivelser: ' key
  printf '\n'
  test -n "$key"
  tmp=$(mktemp /etc/bbhyper/credentials/.update.XXXXXXXX)
  trap 'rm -f -- "$tmp"' EXIT
  printf '%s' "$key" > "$tmp"
  unset key
  mv -fT -- "$tmp" /etc/bbhyper/credentials/github-update-token
)
```

3. Kør `systemctl edit bbh-manager.service` og indsæt de tre linjer i systemd-eksemplet ovenfor. Kør `systemctl restart bbh-manager.service`. Panelet kan afbrydes kortvarigt.
4. Åbn **Opdateringer**, vælg kanal og søg efter opdateringer. Vælg en udgivelse, og kontrollér at den kan hentes og valideres. Ved afvist adgang skal du kontrollere nøglens udløbsdato og adgang til det valgte repo. Ved rotation gentages trin 2 og genstarten i trin 3.
5. Forbind flere noder via **Værter → Forbind værter**. Ved manuel registrering skal en superadministrator åbne **Værter → Værtens BBhyper-token** via HTTPS på den nye server. Vis tokenet og kopiér det til **Tilføj vært** på managementserveren. Gentag for TLS-certifikatet, angiv agentens adresse med port 9450 og vælg **Validér og tilslut**. Kontrollér navnet og status under Værter. Faneskift skjuler værdien. Ryd udklipsholderen bagefter.

En bruger med root-adgang til managementserveren kan læse serverens konfiguration. Afgræns derfor adgang til denne server, hvis noderne drives af forskellige kunder.

Tokenet skal have læseadgang til repositoryets indhold. Administratoren kan vælge et andet GitHub-repository med `BBHYPER_UPDATE_REPOSITORY` i samme drop-in. Genstart managementservicen, når signeringsnøgler eller adgangsoplysninger er ændret. [GitHubs adgangskrav](https://docs.github.com/en/rest/releases/releases#list-releases)

En superadministrator kan åbne **Opdateringer**, vælge kanal og trykke **Søg efter opdateringer**. En matchende signeret udgivelse vises med version og release notes. **Hent opdatering** lægger den valgte pakke i managementserverens cache efter verifikation. Hentningens status vises i **Downloadhistorik** og **Opgaver**.

**Annuller** kan afbryde en ventende hentning. **Prøv igen** genoptager en annulleret eller fejlet hentning med samme opgave-id og manifest. Hvis udgivelsen er ændret på GitHub, skal den godkendes ved et nyt opslag. [Kommandoer til offline-import og hentning](CONTRIBUTING.md#find-og-hent-en-udgivelse-på-github)

### Distribuér pakken til en node

Managementserver og destinationsnode skal kunne verificere pakken med en nøgle i `/etc/bbhyper/update-keys`. Agenten vælger sin versionskanal ved opstart. Til en særskilt installationskanal kan du sætte `BBHYPER_NODE_UPDATE_CHANNEL` i en systemd-drop-in til `bbh-agent.service`.

```ini
[Service]
Environment=BBHYPER_NODE_UPDATE_CHANNEL=development
```

Genstart agenten, når kanal eller signeringsnøgler ændres. I **Opdateringer** kan en superadministrator vælge **Distribuér opdateringspakke**, vælge en node og vælge en hentet pakke. Ved offline-import kan administratoren angive kanal og manifest-id fra feltet `id` i svaret fra `bbhyper-release stage` på managementserveren.

Management sender cachepakken via nodens eksisterende mTLS-forbindelse. Noden verificerer signaturen, kanalen, versionsrækkefølgen og pakkens SHA-256 før den gemmes under `/var/lib/bbhyper/node-updates/<manifest-id>`. Leveringsopgaven viser kvitteringen. Et genforsøg kan genbruge en allerede verificeret kopi på noden. Leveringen fungerer med den lokale cache og kræver kun forbindelse mellem management og noden. Installationen har sit eget godkendelsestrin. [Offlineinstallation og gendannelse](CONTRIBUTING.md#installér-en-godkendt-opdatering-på-en-nedlukket-node)

### Forhåndsvis og klargør på noden

Vælg **Forhåndsvis på noden** ved en fuldført levering. Noden kontrollerer sin Debian-udgave, arkitektur, installerede version og den signerede pakke. **Nodeplaner** viser kompatibilitet, versioner, antal filændringer og navnene på konfigurationsfiler, der skal gennemgås. Konfigurationens indhold bliver på noden.

Gennemgå planen, og vælg **Godkend og klargør plan**. Noden genberegner plan-id’et og gemmer pakken, kandidatfilerne og backup af de berørte filer i sin private transaktionsmappe. Hvis en berørt fil har ændret sig siden forhåndsvisningen, vælg **Forhåndsvis på noden** igen for at få en ny plan. **Klargjort** betyder, at backup og kandidatfiler er verificeret og ligger klar. Selve offlineinstallationen køres fra et separat vedligeholdelsesmiljø. [Offlineinstallation og gendannelse](CONTRIBUTING.md#installér-en-godkendt-opdatering-på-en-nedlukket-node)

### Planlæg opdatering fra webpanelet

Åbn **Opdateringer → Nodeplaner** som superadministrator. Vælg **Planlæg til næste genstart** ved en færdig klargøring på en vært, der rapporterer understøttelse af opstartsopdateringer. Gennemgå eventuelle lokale konfigurationsfiler og godkend deres udskiftning i samme dialog, før du reserverer opstarten.

**Opstartopgaver** viser opgavestatus ved siden af værtens seneste observation. Hvis panelet mistede svaret ved planlægning, kan værten stadig have gemt planen. Se efter **Afventer genstart** for den ønskede version og tidspunktet for observationen. Under **Værternes opstartopdateringer** kan du styre en bekræftet reservation eller annullere den.

Værten skal have en BBHyper-agent med opstartsstyring, systemd og de offentlige signeringsnøgler i `/etc/bbhyper/update-keys`. Under genstart viser panelet seneste bekræftede observation med dens tidspunkt.

### Godkend genstart fra webpanelet

Stop eller evakuér aktive gæster i vedligeholdelsesvinduet. Vælg **Opdateringer → Værternes opstartopdateringer → Genstart og installér** ved den valgte vært, og vælg derefter **Bekræft genstart af vært**. Handlingen vises, når værten rapporterer understøttelse af genstart med gæstespærring.

Værten kontrollerer aktive QEMU- og LXC-processer samt igangværende eller aktive gæsteenheder i systemd. En afvisning på grund af gæster vises i **Opstartopgaver** og kræver en ny godkendelse, når gæsterne er stoppet eller flyttet. Under en godkendt genstart spærrer værten for nye gæstestarter i BBHypers VM- og containerenheder. Efter opstart viser panelet versionen og installationskvitteringen. [Systemd-job](https://www.freedesktop.org/software/systemd/man/257/systemctl.html#list-jobs)

### Åbn værtskonsollen

Vælg en vært, og klik **Åbn værtskonsol** i værtens oversigt eller handlingsmenu. Under **Værtstilslutning** kan du også vælge **Konsol** ved værten. Din aktive session som superadministrator åbner en terminal som root. En vært skal være tilsluttet og køre en agent med understøttelse af værtskonsol.

Management verificerer sessionsrettighed og værtens identitet. Agenten bruger en privat systemd-socket til at starte terminalen på værten. BBHyper logger bruger, vært og tidspunkt ved åbning og lukning. Forbindelsen lukkes ved logout, udløb eller tilbagekaldt adgang. Terminalen bruger agentforbindelsen og fungerer uafhængigt af værtens SSH-indstilling.

### Genstart en vært

Vælg **Værtstilslutning → Genstart vært** ved den ønskede vært, og bekræft værtsnavnet. Handlingen kræver adgang til værtsadministration. Værten kontrollerer igangværende gæsteprocesser og systemd-opgaver og blokerer nye BBHyper-gæstestarter under godkendelsen. Når en opdatering allerede har reserveret næste opstart, håndteres den under **Opdateringer**.

Følg genstarten i **Opgaver**. Værtsagenten bekræfter en ny Linux-opstart for samme opgave, også når management midlertidigt var nede sammen med værten.

### Bekræft den installerede version

En lokal administrator kan godkende den klargjorte plan til næste planlagte genstart med `bbhyper-release schedule-node`. Værten gennemfører installationen på sin egen systemdisk i systemds opdateringstilstand. Gennemgå lokale konfigurationsændringer og håndtér aktive gæster før genstart. [Installér under værtens opstart](CONTRIBUTING.md#installér-under-værtens-opstart)

Start værten efter en godkendt offline-opdatering. Når management får en inventarkvittering over mTLS fra den opdaterede agent, viser **Opdateringer → Bekræftede nodeopdateringer** tidligere og ny version, kanal, kørende kernel og tidspunktet for første kontakt med den nye version. **Se godkendt plan** åbner den tilsvarende opgave, hvis planen blev klargjort fra panelet og stadig er i opgavevisningen.

Den installerede BBHyper-menu i GRUB læser versionsfilen fra værtsdisken. Med den opdaterede opdateringsmotor genbygges menuen mellem installationen af den signerede pakke og genstarten tilbage til normal drift. Ved opgradering fra en ældre motor opdateres menuen under normal Linux-opstart, hvorefter den vises ved næste genstart.

Både installationsværktøjet og agenten i den nye pakke skal understøtte kvitteringen. Kørsel af `install-node` og gendannelse af afbrudte skrivninger er beskrevet i vejledningen til offlineinstallation. [Installér en godkendt opdatering på en nedlukket node](CONTRIBUTING.md#installér-en-godkendt-opdatering-på-en-nedlukket-node)

## Se værtens fysiske diske

Åbn **Fysiske diske** i webpanelet som Storage Administrator eller Super Administrator. Vælg en vært for at se model, serienummer, kapacitet og SMART-resultat. BBHyper viser en fysisk plads, når Linux eksponerer et slot fra diskens kabinet, og viser hardwarestien eller controlleradressen separat. Ukendte værdier fremgår, f.eks. når en controller skjuler SMART eller det fysiske slot.

Værtsagenten aflæser diskene hvert andet minut. Oversigten viser Linux-software-RAID for de diske, hvor systemet rapporterer medlemskab. Til hardware-RAID viser den de enkelte drev, som `smartctl` kan finde via controlleren. Understøttelse af skjulte drev og fysiske slots afhænger af controller, driver og kabinet. Ved manglende kontakt vises det senest modtagne inventar med aktuel SMART-status som ukendt. [Linux RAID](https://www.kernel.org/doc/html/latest/admin-guide/md.html) [smartmontools](https://github.com/smartmontools/smartmontools/blob/main/src/smartctl.8.in)

Vælg en disk for at se tilknyttede VM-diske og lagre. Med tilladelsen `metrics.read` vises også IOPS, overførselshastighed, gennemsnitlig svartid og diskens aktive tid. En disk bag en hardwarecontroller har kun målinger, hvis Linux eksponerer de nødvendige tællere. Ved genstart eller skift af enhed starter måleserien med en ny baseline. Diskens aktive tid vises for én blok­enhed ad gangen, mens CPU’ens I/O-ventetid fortsat vises i værtens overblik.

Med `storage.local.manage` kan du vælge **Opret lokalt lager** på en verificeret tom disk. Angiv og bekræft lagernavnet. Værten formaterer disken som ext4 og monterer den under `/mnt/bbhyper-backup-volumes`. BBHyper verificerer filsystemets UUID før automatisk montering ved opstart. Vælg lageret som destination, når du tilføjer en VM-datadisk. **Afmontér lager** kræver et tomt lager. Afmontering bevarer det oprettede filsystem og dets UUID.

Vælg **Tilslut eksisterende lager** for at montere en afmonteret lokal ext4- eller XFS-disk eller -partition med dens nuværende indhold. Knappen vises under den fysiske disk. Kontrollér enheden og UUID'et, vælg et lagernavn og bekræft det. BBHyper kontrollerer enhedens identitet og afviser filsystemer med dublerede UUID'er eller en enhed, der er kommet i brug. Eksisterende VM-imagefiler kan identificeres og importeres gennem VM-importen.

Åbn **Lager** for at se registrerede lokale datastores, deres filsystem, kapacitet, ledige plads til filer og de bagvedliggende diske, som værten kan identificere. Vælg **Ydeevne** ud for lageret med tilladelsen `metrics.read`. Grafen bruger Linux-tællere for den monterede blok-enhed og viser IOPS, overførselshastighed, gennemsnitlig svartid, aktiv tid og kødybde. Du kan vælge periode og eksportere målingerne til CSV. Manglende tællere giver huller i historikken. Ved genmontering, genstart eller skift af enhed begynder en ny måleserie.

**Ydeevne** på en ZFS-pulje viser OpenZFS' IOPS, overførselshastighed og gennemsnitlige svartid for læsning og skrivning. Agenten måler i intervaller på 30 sekunder. Køkurven viser antallet af ventende og aktive I/O-forespørgsler ved slutningen af hvert interval. Svartid vises, når OpenZFS har registreret I/O i den pågældende retning.

Vælg lagernavnet under **Lager** for at se de registrerede VM-diske på det valgte lager. Listen viser VM, logisk diskstørrelse, observeret pladsforbrug, format, status og de bagvedliggende diske, som værten kan identificere. Vælg en disk for at åbne dens række under **VM → Lager** og se de handlinger, værten og dine rettigheder tillader.

**Lokalt værtslager** viser kapacitet, forbrug og fri plads på filsystemet til VM’ernes system- og datadiskfiler. Under lagernavnet vises den samlede virtuelle tildeling, VM-diskenes observerede allokering og pladsen til nye diske. **Tildeling af lagerkapacitet** deler de registrerede VM-diskes logiske størrelse med det valgte lagers kapacitet. Over 100 procent vises som **Overprovisioneret**. OpenZFS bruger roddatasættets kapacitetsbudget efter redundans og eventuel kvote. Manglende kapacitets- eller diskmålinger fremgår af oversigten.

Under diskformatet viser **VM → Lager** og det valgte lagers diskliste antallet af interne QCOW2-snapshots eller ZFS-snapshots. For ZFS vises også, hvor mange snapshots der har afhængige kloner eller slettebeskyttelse, samt volumenets bogmærker. Når værten ikke kan bekræfte diskens metadata, vises **Snapshotstatus ukendt**. Interne QCOW2-snapshots kræver, at VM’en stoppes før lagerflytning. De blokerer udvidelse og sletning af den enkelte datadisk. Gendannelsespunkter fra snapshotplaner findes fortsat under **VM → Snapshots**. [QCOW2-format](https://www.qemu.org/docs/master/interop/qcow2.html)

I **Opret virtuel maskine** kan du vælge et monteret lokalt lager under **Systemdisk**. BBHyper opretter QCOW2-filen på det valgte lager og viser lagerets navn og observerede fysiske diske under **VM → Lager**. Værten skal kunne genfinde den samme disk ved opstart. Vælg **Gendan til ny VM** for en backup af en VM med systemdisk på monteret lager.

## Første VM gennem webpanelet
Vælg **Opret VM** i driftsoversigten. Guiden samler navn og vært, installationsmedie, CPU og RAM, lager og netværk. **Opsummering** følger dine valg, også når du går tilbage til et tidligere trin. Under **Gennemgang** kan du sende oprettelsen. Har du valgt et medie, der skal hentes, kan du følge opgaven i **Seneste opgaver**. Vælg værten i inventartræet for at se dens egne ressourcer og målinger.

Åbn **Installationsmedier** og vælg udgaver fra **OS-katalog**. BBHyper verificerer udgiverens checksummanifest og sender den forventede SHA-256 til destinationsværten. Markér flere udgaver for at hente dem samlet, og vælg destinationsvært og eventuel hastighedsgrænse. Kataloget finder amd64-udgaver af Ubuntu Server og Ubuntu Desktop for 22.04, 24.04 og 26.04 LTS, Debian 13 Netinst samt Fedora Server DVD, Fedora Server Netinstallation og Fedora Workstation Live ISO. [Ubuntu ISO-verifikation](https://documentation.ubuntu.com/security/software-integrity/image-verification/) [Debian ISO-verifikation](https://www.debian.org/CD/verify) [Fedora ISO-verifikation](https://fedoraproject.org/server/download/)

Fedora-udgaver findes automatisk i Fedoras officielle udgaveregister. Hver stabil x86-64-ISO kontrolleres mod et signeret manifest med den godkendte udgavenøgle, og det officielle HTTPS-lager kontrolleres for tilgængelighed. Udgavenøglerne styres i `backend/catalog/sources.json` og `backend/catalog/trust/fedora.gpg`. Udgaver med en godkendt nøgle dukker automatisk op, når Fedora publicerer dem som stabile. Kataloget linker til Fedoras livscyklus, hvis udgavens slutdato endnu ikke er fastlagt i kildekonfigurationen. [Fedora-udgaveregister](https://fedoraproject.org/releases.json) [Fedoras signeringsnøgler](https://fedoraproject.org/security/) [Fedoras udgivelsespolitik](https://docs.fedoraproject.org/en-US/releases/lifecycle/)

For AlmaLinux og Rocky Linux finder kataloget DVD, Minimal ISO og netinstallation for den seneste stabile udgave i hver af serierne 8, 9 og 10. Kataloget viser aktiv support, sikkerhedsvedligeholdelse og den planlagte slutdato for serien. For AlmaLinux 10 kan du vælge x86-64-v2 eller x86-64-v3. Rocky Linux 10 kræver x86-64-v3. Vælg et medie, der passer til værtsprocessoren. [AlmaLinux-udgivelser](https://wiki.almalinux.org/release-notes/) [Rocky Linux-udgivelser](https://docs.rockylinux.org/releases/)

CentOS Stream 9 og 10 tilbyder DVD og netinstallation fra den aktuelle produktionsbuild. BBHyper henter SHA-256 over HTTPS fra CentOS’ officielle kilde. Kataloget viser buildnummer, CPU-krav og planlagt supportdato. [CentOS Stream-downloads](https://www.centos.org/download/)

openSUSE Tumbleweed tilbyder DVD, netinstallation, GNOME Live, KDE Live, Xfce Live og en rednings-ISO med signeret SHA-256. Kataloget viser datoen for det aktuelle snapshot. openSUSE Leap 16.0 og 16.1 tilbyder offline- og netinstallation med signeret SHA-512. Leap kræver en værtsagent med SHA-512-verifikation. Værten kontrollerer både SHA-512 og SHA-256, før filen bliver gjort tilgængelig. [Tumbleweed](https://get.opensuse.org/tumbleweed/) [Leap](https://get.opensuse.org/leap/) [openSUSEs signeringsnøgle](https://build.opensuse.org/projects/openSUSE%3AFactory/signing_keys)

Linux Mint tilbyder Cinnamon, MATE, Xfce og Cinnamon Edge, hvor udgiveren tilbyder den. Kataloget vælger den nyeste udgave i hver understøttet LTS-serie og viser Linux Mint Debian Edition med Cinnamon. Management verificerer Mint-projektets SHA-256-manifest før katalogvisning. [Understøttede Linux Mint-udgivelser](https://linuxmint.com/download_all.php) [Linux Mint-verifikation](https://linuxmint-installation-guide.readthedocs.io/en/latest/verify.html)

Alpine Linux tilbyder Standard, Extended, Virtual og Xen for de stabile serier med aktiv vedligeholdelse. Kataloget viser, hvilke pakkesamlinger der er understøttet, og hvornår hovedpakkernes support slutter. Destinationsværten kontrollerer både SHA-256 og den separate signatur for ISO-filen. Værtsagenten skal kunne køre `gpgv`, som følger med BBHyper-installationen og det normale Debian-pakkesæt. [Alpine-udgivelser](https://www.alpinelinux.org/releases/) [Alpine-verifikation](https://docs.alpinelinux.org/user-handbook/0.1a/Installing/medium.html)

Arch Linux vises med den aktuelle, daterede Live ISO og rullende support. En værtsagent med Arch-nøglen verificerer SHA-256 og den separate ISO-signatur, før mediet bruges. FreeBSD viser netinstallation, Disc 1 og DVD til hver understøttet udgave samt udgavens planlagte slutdato. Management verificerer FreeBSDs signerede SHA-256-manifest. [Arch Linux-udgivelser](https://archlinux.org/download/) [FreeBSD-udgivelser](https://www.freebsd.org/releases/) [FreeBSD-support](https://www.freebsd.org/security/#sup)

#### Windows-installationsmedier

1. Åbn **Installationsmedier**, vælg **OS-katalog** og derefter **Microsoft Windows**.
2. Vælg Windows-udgave og destinationsvært. Åbn downloadforløbet hos Microsoft. Vælg samme sprog hos Microsoft og i BBHyper, kopiér linket til 64-bit-ISO’en, og indsæt det i kataloget.
3. Vælg **Hent ISO til værten**. Når opgaven er gennemført, ligger ISO’en i værtens bibliotek. Brug **Upload en ISO-fil**, hvis du allerede har mediet, har hentet det via en licensportal eller har et link, som kun virker i din browser.

Windows 10- og 11-links fra Microsoft gælder i 24 timer. BBHyper kontrollerer de downloadede bytes mod Microsofts SHA-256 for det valgte sprog. Standardopdateringer til Windows 10 22H2 sluttede den 14. oktober 2025. Ved en Windows 11-prøve skal du vælge UEFI, Secure Boot og virtuel TPM 2.0. Et komplet Windows 11-installationsforløb afventer verifikation. [Windows 10-download](https://www.microsoft.com/en-us/software-download/windows10ISO) [Windows 11-download](https://www.microsoft.com/en-us/software-download/windows11) [Windows 11-krav](https://learn.microsoft.com/en-us/windows/whats-new/windows-11-requirements)

Windows Server 2022 og 2025 vises som 180-dages evalueringer. Registrér evalueringen hos Microsoft, og kopiér ISO-linket fra downloadsiden. BBHyper kontrollerer linket mod Microsofts officielle link til det valgte sprog og beregner filens SHA-256 efter hentning. [Windows Server 2022-evaluering](https://www.microsoft.com/en-us/evalcenter/evaluate-windows-server-2022) [Windows Server 2025-evaluering](https://www.microsoft.com/en-us/evalcenter/evaluate-windows-server-2025)

Vælg Windows-ISO’en under **Opret VM → Installationsmedie**. Under **Lager** kan du vælge **SATA (Windows)**, så Windows Setup kan se systemdisken uden en særskilt VirtIO-driver. Under **Beregning** aktiverer **CPU til nyere Windows** SSE4.2 og POPCNT, når den valgte vært understøtter instruktionerne. Guiden foreslår indstillingerne for genkendte Windows-ISO’er, herunder Microsofts originale Windows Server-evalueringsfiler med `SERVER_EVAL_x64FRE` i filnavnet. Du kan vælge dem manuelt, hvis du har omdøbt ISO’en. [Windows Server 2025-hardwarekrav](https://learn.microsoft.com/en-us/windows-server/get-started/hardware-requirements?pivots=windows-server-2025)

Under **Manuel URL** kan du angive én HTTPS-adresse pr. linje og tilføje SHA256 og et filnavn adskilt af mellemrum. Som standard bruges navnet fra adressen. Hver bestilling kan indeholde op til 30 ISO-filer.

Under **Opgaver** vises status, overført størrelse, hastighed og forventet resttid, når downloadkilden oplyser størrelsen. Den færdige fil ligger permanent i værtens ISO-lager og kan vælges under **Opret VM**. Når du angiver en SHA256, kontrollerer værten den før import. Ved URL alene beregner BBHyper filens SHA256 og viser den i opgaven.

Åbn **Opret VM** i driftsoverblikket, vælg vært og skriv VM-navnet. Du kan vælge en udgave fra det signerede OS-katalog, hente en ISO fra en manuel URL, vælge en lokal ISO eller oprette VM’en uden installationsmedie. Katalogvalget foreslår vCPU, RAM og QCOW2-disk. Vælg opstart efter oprettelse, når værten har adgang til KVM.

Samme opgave henter eller genbruger den verificerede udgave, tilslutter ISO’en som skrivebeskyttet medie og opretter VM’en. Katalogmediet placeres som udgangspunkt i værtens midlertidige ISO-cache. Vælg **Behold ISO’en permanent på værten**, hvis den også skal kunne vælges som lokal ISO. Opgavehistorikken og VM-inventaret viser mediet og SHA256.

Følg resultatet under **Opgaver**. En fejl ved opstart kan efterlade den oprettede VM-definition på værten. Kontrollér inventaret og opgavehistorikken, før du indsender en ny oprettelse.

### Vælg gæstefirmware

Vælg **Firmware** under **Opret VM**. BIOS er standard. Med **UEFI** kan du vælge **Secure Boot** med forudinstallerede standardnøgler. **Virtuel TPM 2.0** kan vælges separat. De relevante valg bliver tilgængelige, når destinationsværten har de nødvendige OVMF- og swtpm-filer. **Inventar** viser VM’ens valgte firmware.

En ny BBHyper-installation får pakkerne `ovmf` og `swtpm` fra ISO’en. På en eksisterende Debian 13-vært kan du installere dem fra Debians pakkearkiv eller med BBHypers signerede offline-pakkeprofil. Firmwarevalgene vises ved næste opdatering af inventaret.

EFI-variabler og TPM-tilstand følger den lokale systemdisk, når en VM stoppes eller startes igen. VM-sletning med bevaring af lokal tilstand beholder også disse filer. Ubuntu Server Autoinstall bruger BIOS. Vælg almindelig installation fra ISO’en, hvis Ubuntu-gæsten skal bruge UEFI eller virtuel TPM. [QEMUs TPM-enheder](https://www.qemu.org/docs/master/specs/tpm.html) [Debians OVMF-pakke](https://packages.debian.org/trixie/all/ovmf/filelist)

### Hent en ISO fra en privat HTTPS-kilde

Vælg **Hent fra manuel URL** under **Installationsmedie** i VM-guiden, eller åbn **Installationsmedier → Manuel URL** for at hente flere filer uden at oprette VM’er. Du skal have `media.import` for at bruge en URL. ISO’en gemmes permanent. I VM-guiden hentes den før oprettelsen. Hvis adressen ender uden et gyldigt ISO-filnavn, udfyld filnavnet med endelsen `.iso`. Du kan angive en forventet SHA-256 fra udgiveren.

Vælg **Brugernavn og adgangskode** til HTTP Basic eller **Bearer-token** til en kilde, der kræver det. En underskrevet URL med en adgangsnøgle i adressen kan bruges med **Ingen**. En batch med fælles login skal bruge den samme HTTPS-vært og port.

En Linux-administrator godkender HTTPS-værten og porten på destinationsnoden. Tilføj en systemd-override med `sudo systemctl edit bbh-agent.service` på appliance eller `sudo systemctl edit bbh-remote-agent.service` på en SSH-tilsluttet node. Adskil de godkendte HTTPS-adresser med mellemrum, og brug adresserne uden filsti, query eller login.

```ini
[Service]
Environment="BBHYPER_ISO_HTTPS_ORIGINS=https://images.example.com https://mirror.example.net:8443"
```

Genstart den valgte systemd-tjeneste, når nodens aktive opgaver er færdige. En privat kilde på RFC 1918- eller ULA-adresse skal også godkendes på denne måde. Ved en intern CA skal kildecertifikatet være betroet af nodens operativsystem. En omdirigering fra en godkendt kilde skal blive på samme HTTPS-vært og port. Jobhistorikken viser kun kildevært og eventuel port. Den fulde URL og loginoplysningerne opbevares krypteret i jobkøen.

### Upload en ISO fra din computer

Åbn **Installationsmedier → Upload ISO**, og vælg destinationsværten. I **Opret VM** kan du åbne **Upload ISO fra computer** direkte. Vælg en eller flere filer, eller træk dem ind i uploadfeltet. Du kan ændre hvert filnavn og angive den forventede SHA-256 fra udgiveren. Upload kræver `media.import` og understøtter op til 64 GiB pr. fil.

**Upload alle i køen** sender filerne én efter én og viser de gemte bytes for hver fil. Hvis en fil fejler, fortsætter køen med resten. **Genoptag upload** fortsætter fra seneste bekræftede del, mens det samme panel stadig er åbent. BBHyper kontrollerer ISO- eller UDF-formatet og sammenligner SHA-256, hvis du har angivet den. Værten gemmer godkendte filer i `/var/lib/bbhyper/content/iso` og viser deres SHA-256. Forladte overførsler kan ryddes ved en ny upload, når de har været inaktive i 24 timer.

VM-guiden vælger automatisk mediet efter upload af én ISO. Efter upload af flere filer kan du vælge **Brug som installationsmedie** på den ønskede fil. Alle færdige filer ligger under **Lokale ISO-filer** og bevares efter frakobling og VM-sletning. Hvis et filnavn kolliderer med en fil på værten, kan du give filen i køen et nyt navn og prøve igen.

### Vælg en ISO fra værtens lager

Vælg destinationsværten under **Opret VM**, og åbn **Gennemse ISO-lager**. Du kan vælge et lager, åbne undermapper og søge i den viste mappe. Tabellen viser navn, type, størrelse og ændringsdato. Angiv en absolut sti, hvis du kender ISO’ens placering. Værten opløser stien inden for de registrerede lagre.

Det lokale bibliotek på `/var/lib/bbhyper/content/iso` er registreret automatisk. Værtsadministratoren kan registrere flere eksisterende mapper i `/etc/bbhyper/iso-stores.json`. Brug root som ejer og filtilstand `0644`. Registrér de faktiske mapper, hvor værten har monteret sit lager. VM’ens systemd-tjeneste skal have læseadgang til filerne og opslagsadgang til mapperne på stien.

```json
[
  {
    "id": "server-isoer",
    "name": "Server-ISO'er",
    "directory": "/mnt/storage/iso"
  }
]
```

Oprettelse og opstart validerer den valgte filrevision. Hvis filen er udskiftet, skal du vælge den nye revision. Et eksternt medie forbindes direkte og skrivebeskyttet fra værtens lager. Frakobling og sletning af VM’en bevarer kildefilen. Med tilladelsen `vms.create` kan API-klienter bruge `POST /api/v1/hosts/{host}/iso-library` og sende den returnerede ISO-reference som `externalISO` ved VM-oprettelsen. [QEMUs filbeskrivelser](https://www.qemu.org/docs/master/system/invocation.html)

### Administrér ISO-biblioteket

Vælg **Placering af ISO** i **Installationsmedier** eller VM-guiden for at gemme et nyt medie på et monteret lokalt lager. Listen viser lagerets navn, den fysiske disk, når værten kan identificere den, og ledig plads. Valget bruges ved upload, katalogdownload, overførsel fra en anden vært og download via URL. Permanente medier vises under det valgte lager i ISO-biblioteket. VM-indstillingerne viser lageret ved det tilsluttede installationsmedie. Hvis lageret bliver utilgængeligt, stopper hentning eller tilslutning med en fejl. Midlertidige filer ryddes op på det lager, hvor de blev oprettet.

Afslut eller annullér ISO-overførsler, og fjern eller flyt ISO-filerne, før du frakobler lageret. Et lager, der kun indeholder afsluttede overførselskvitteringer, kan frakobles. Kvitteringerne ligger på disken og bevares ved genimport.

Åbn **Installationsmedier → ISO-bibliotek**. Vælg datacenter, klynge, vært og lager. Du kan markere op til 30 ISO-filer ad gangen, fortsætte markeringen på tværs af mapper og kopiere de absolutte filstier. Den manuelle sti kontrolleres på den valgte vært, inden den føjes til markeringen.

Storage Administrator og Super Administrator kan med `media.delete` vælge **Slet valgte ISO-filer** for medier i roden af værtens indbyggede bibliotek. Bekræft de viste filstier. BBHyper opretter en opgave pr. fil og kontrollerer filrevisionen, VM-referencer og aktive opgaver før sletning. Ved uafklarede referencer bevarer værten filen. Filer på eksterne lagre kan markeres og deres stier kopieres.

Følg de enkelte filer under **Opgaver**. Hvis forbindelsen blev afbrudt, og opgaven afventer genoptagelse, fortsætter **Genoptag ISO-sletning** med samme filrevision.

For eksterne ISO’er kan du med samme rettighed vælge **Skjul valgte i biblioteket**. BBHyper gemmer valget pr. vært og filrevision og bevarer kildefilen. Skjulningen gælder lagerbrowseren, manuelle filstier og nye VM-opgaver. En tidligere opgave kan fortsætte med sit valgte medie. En erstatningsfil med en ny revision vises, og samme fil kan stadig være synlig på andre værter.

Åbn **Skjulte ISO-henvisninger** og vælg **Vis i biblioteket** for at fjerne skjulningen for den viste revision. Både skjulning og gendannelse registreres i revisionsloggen.

### Brug en ISO fra fælles lager

Montér den samme delte mappe på kildeværten og destinationsværten. Tilføj det samme `sharedId` som UUID til lagerets post i `/etc/bbhyper/iso-stores.json` på begge værter. Værterne kan bruge forskellige lokale lagernavne, `id` og monteringspunkter. Hver vært må registrere et givet `sharedId` én gang.

```json
[
  {
    "id": "iso-netlager",
    "name": "Fælles ISO’er",
    "directory": "/mnt/iso",
    "sharedId": "0d253cef-449d-493d-9ab3-f70350a77df2"
  }
]
```

Vælg destinationsværten under **Opret VM**. Åbn **Gennemse ISO-lager**, vælg **Kildevært**, og vælg derefter mediet fra et fælles lager. Begge værter læser filens SHA-256 fra den registrerede mappe. VM-guiden bruger destinationsværtens filrevision, når indhold og størrelse matcher. En fil med samme navn og andet indhold bliver afvist. BBHyper tilslutter mediet skrivebeskyttet direkte fra lageret og bevarer det efter frakobling og VM-sletning.

### Brug en ISO fra en anden vært

Vælg destinationsværten under **Opret VM**. Åbn **Gennemse ISO-lager**, vælg **Kildevært**, og vælg mediet. BBHyper bruger fælles lager, når begge værter kan åbne den samme ISO der. Hvis guiden viser en midlertidig kopi, opretter BBHyper et VM-job, der henter ISO’en direkte til destinationen før VM-oprettelsen.

Begge værter skal have en agent, der understøtter ISO-overførsel. Destinationsværten skal kunne nå kildeværtens registrerede HTTPS-agentadresse. Overførslen godkendes for én fil og ét destinationscertifikat. Hver vært beholder sine egne private nøgler, og management følger opgaven gennem agenternes kontrolforbindelser. Ved et nyt forsøg kan destinationen fortsætte fra den del, den allerede har gemt. Destinationen kontrollerer SHA-256 før VM-oprettelse.

Kildefilen åbnes skrivebeskyttet. Den midlertidige kopi bruger værtens almindelige ISO-cache og kan genbruges af flere installationer. Efter afsluttet installation og frakobling rydder BBHyper den, når øvrige VM’er og jobs har frigivet den. Vælg **Behold ISO’en på værten**, hvis kopien skal bevares.

### Tilslut et lokalt gæstenetværk

Vælg en portgruppe under **Lokalt gæstenetværk** i **Opret VM**. Guiden vælger værtens standard-LAN, hvis der er et. Ellers starter feltet som **Frakoblet**. Værter med aktiv Open vSwitch tilbyder **Lokalt gæstenet · VLAN 1**. VM’ens detaljer viser portgruppen og VLAN-ID’et.

På en stoppet VM uden primært netværk åbner du fanen **Netværk**, vælger en portgruppe og trykker **Tilslut netværk**. Når det primære netkort allerede er tilsluttet, bruger du **Skift netværk** til at vælge en anden portgruppe eller frakoble det. Ændringen anvendes ved næste VM-opstart. Forbindelsen kræver en tilgængelig BBHyper-vært med VM-redigering.

Netkortets VLAN, MAC, IP og forbindelsesstatus står i oversigten. Åbn **Avancerede netværksindstillinger** for at finde værts-MTU, udgående grænse og trafikpolitik.

Vælg **Brug internetdeling (NAT)** under **Netværk** i VM-guiden eller på en stoppet VM. Gem netværksvalget på en eksisterende VM, og start derefter gæsten med IPv4 via DHCP. Panelet viser, hvis værtens NAT-portgruppe mangler. Internetdelingen har sin egen lokale portgruppe med DHCP og DNS. Den opretter ingen portviderestilling, og værtens managementkort beholder sin konfiguration. Friske installationer med VM-understøttelse har pakken `slirp4netns`. Fra dev.165 indeholder den signerede appliance de nødvendige Debian-pakker slirp4netns og libslirp0. Computeværter installerer manglende pakker lokalt ved opstart. Kildebyg uden Debian-pakker kræver installation fra nodeafhængighederne. Start tjenesten med `sudo /usr/lib/bbhyper/bbhyper-compute network internet install`. Kontrollér den med `systemctl is-active bbh-guest-internet.service`, og genindlæs panelet.

En netværksadministrator kan vælge en vært i **Gæstenetværk**, angive navn og VLAN og vælge **Forhåndsvis**. Efter bekræftelse kan du følge oprettelsen i **Opgaver**. En værtsadministrator kan også oprette en portgruppe fra BBHyper-værtens konsol.

Brug **Omdøb** ved en eksisterende portgruppe for at ændre det viste navn. Ved **Fjern** kontrollerer værten både kørende og stoppede VM-definitioner samt aktive switchporte. En ændring på værten kan kræve en ny forhåndsvisning. Opret portgruppen igen med samme VLAN, hvis du vil tage segmentet i brug på ny. VM-opgaver til den tidligere gruppe skal bruge et nyt valg i guiden.

```bash
sudo /usr/lib/bbhyper/bbhyper-compute network list
sudo /usr/lib/bbhyper/bbhyper-compute network define --vlan 203 --name "Testnet"
```

Brug VLAN 2–4094 til egne portgrupper. To gæster på samme vært og portgruppe kan kommunikere over switchen. Tildel en IP-adresse i gæsten, eller tilslut en DHCP-server i den samme portgruppe. Trafikken mellem portgrupper er adskilt. En portgruppe kan også forbindes til en anden vært over VXLAN.

### Opret en fælles portgruppe

Åbn **Gæstenetværk → Fælles portgrupper**, vælg en klynge og markér mellem to og otte tilgængelige værter. Indtast gruppens navn og et ledigt VLAN fra 2 til 4094. Brug **Forhåndsvis** til at kontrollere de valgte værter og bekræft, at VLAN’et fører til samme netværk på dem alle. Tryk derefter **Opret fælles portgruppe**.

Oprettelsen bruger den eksisterende gæsteswitch og det eksisterende VLAN på hver vært. Klargør uplinks og VLAN-trafik på forhånd. Værterne registrerer samme portgruppegeneration. **Opgaver** viser status pr. vært. Ved mistet forbindelse kan du genskabe forbindelsen og vælge **Genoptag portgruppeopgaven**. Værter, der allerede har bekræftet operationen, genkender samme opgave-id. En konflikt med en anden portgruppe kræver gennemgang af gruppen og værtsstatus.

### Forbind gæstenetværk til en fysisk port

Vælg værten i **Gæstenetværk → Fysiske uplinks**. Tryk **Tilføj uplink**, og vælg en ledig, dedikeret Ethernet-port og de portgrupper, som må bruge forbindelsen. Listen over tilsluttede uplinks viser portgrupper og kabelforbindelse. BBHyper viser beskyttede porte, herunder porte i brug af værtens eget netværk.

- **Utagget LAN (routerens DHCP)** forbinder en enkelt portgruppe med routerens LAN. Kører BBHyper selv som VM, kan du bruge et ekstra virtuelt netkort på routerens LAN eller dele administrationsporten som beskrevet nedenfor. Den ydre hypervisor skal tillade gæsternes MAC-adresser på porten.
- **Tagget VLAN-trunk** kræver, at den eksterne switchport fører de samme taggede VLAN.

Markér **Brug som LAN-standard for nye VM’er** på den uplink, der fører routerens LAN. VM-guiden vælger portgruppen på den pågældende vært og viser, hvis uplinket er nede. Gæstens operativsystem skal benytte DHCP for at få en adresse fra routeren. Du kan vælge **Internetdeling (NAT)** eller et andet netværk manuelt i guiden.

Vælg **Forhåndsvis** og kontrollér vært, port, MAC-adresse og portgrupper før **Godkend ændring**. En ændring kan afbryde gæstetrafik på de berørte VLAN. Du kan følge opgaven i **Opgaver**. Hvis værtens bekræftelse mangler, skal du hente portene igen og kontrollere den observerede tilstand. Brug **Forhåndsvis frakobling** for at fjerne en eksisterende forbindelse.

BBHyper aktiverer porten efter godkendelse. Ved agentens opstart aktiveres den igen, hvis port og portgrupper stadig matcher den gemte konfiguration, og porten stadig er dedikeret til gæstenetværket. **Kabelforbindelse** viser den aktuelle fysiske linkstatus.

Fra dev.165 klargør BBHyper portgruppen **LAN** på en tom gæsteswitch, hvis nummer 2 er ledigt. Portgruppen alene giver ingen adgang til routeren. Når du har tilsluttet en port og bekræftet standarden, viser **Internet til VM’en** LAN som valgt for nye VM’er. Eksisterende VM’er bevarer deres netværk. På en eksisterende VM med en adresse i `172.30.254.0/24` kan du vælge **Netværk → Skift netværk → Utagget LAN (routerens DHCP)** og gemme ændringen. Forny derefter gæstens DHCP-leje og kontrollér adressen i routerens klientliste. Skiftet kan afbryde aktive forbindelser. LAN fungerer også uden NAT-pakken `slirp4netns`.

### Del managementporten med gæsternes LAN

På en vært med én Ethernet-port kan Open vSwitch dele routerens utaggede LAN mellem management og gæster. Brug den klargjorte **LAN**-portgruppe, hvis den er ledig. Ellers skal du oprette en lokal portgruppe med et ledigt VLAN fra 2 til 4094. VLAN-nummeret adskiller trafikken inde i BBHyper. Den fysiske port sender utagget til routeren. Værten skal have en aktiv ifupdown-profil med DHCP eller fast IPv4, én standardrute og en portgruppe uden et eksisterende LAN-uplink.

Åbn **Gæstenetværk → Fysiske uplinks → Del værtens LAN med VM’er**. Vælg portgruppen, og tryk **Forhåndsvis**. Kontrollér managementport, MAC, IP og gateway, før du vælger **Prøv fælles LAN**. Panelet kan kortvarigt miste forbindelsen. Når forbindelsen er tilbage over det pågældende LAN, vælg **Gem fælles LAN**. Værten gendanner sin tidligere profil, hvis ændringen udløber eller værten genstartes før bekræftelse.

Du kan også udføre ændringen fra en lokal root-konsol. Erstat `N` med portgruppens VLAN.

```bash
/usr/lib/bbhyper/bbhyper-compute network shared-lan preview --vlan N
/usr/lib/bbhyper/bbhyper-compute network shared-lan apply --vlan N --revision HASH
/usr/lib/bbhyper/bbhyper-compute network shared-lan status
```

Kontrollér port, MAC-adresse, managementadresser og gateway i forhåndsvisningen. Erstat `HASH` med den viste `revision`. Efter aktivering skal du kontrollere, at panelet kan åbnes igen på værtens LAN-adresse. Bekræft derefter med `/usr/lib/bbhyper/bbhyper-compute network shared-lan confirm ID` og brug transaktionens `id`. Uden bekræftelse gendanner værten den tidligere profil efter to minutter eller ved næste opstart, alt efter hvad der sker først. Kommandoen `/usr/lib/bbhyper/bbhyper-compute network shared-lan rollback ID` gendanner også den tidligere profil efter en bekræftet ændring.

Efter bekræftelsen vælger VM-guiden **LAN (routerens DHCP)** for nye VM’er på værten. Gæstens operativsystem skal bruge DHCP. Hvis BBHyper selv kører som VM, skal den overliggende hypervisor og netværket tillade gæsternes MAC-adresser på den delte port. Brug **Gendan den tidligere værtsforbindelse** for at ophæve delingen fra panelet.

### Portspegling til en analysemaskine

Åbn **Gæstenetværk → Portspegling** som netværksadministrator. Vælg et tilsluttet netkort på kilde-VM’en og et netkort på en anden kørende VM på samme vært. Forhåndsvis begge kort og VLAN, og vælg **Start spejling**.

Open vSwitch kopierer indgående og udgående trafik fra det valgte kildekort. **Stop spejling** genåbner analyseporten for normal trafik. Frakobling af et af de to kort fjerner spejlingen. Start og stop registreres i auditloggen.

### Forbind to værter med VXLAN

Opret en portgruppe på hver vært. Vælg et fælles VNI mellem 1 og 16777215 og et dedikeret, betroet transportnet med unicast-adresser. Brug UDP-port 4789 mellem de to endepunkter. Gæster med MTU 1500 kræver en transportvej med mindst 1550 byte over IPv4 eller 1570 byte over IPv6.

I **Gæstenetværk** vælger du begge værter, deres portgrupper, transportadresser og VNI under **VXLAN mellem værter**. Vælg **Forhåndsvis VXLAN** for at se begge lokale ruter og MTU, og bekræft derefter forbindelsen. I **Opgaver** kan du følge begge ender. Ved en ubekræftet tilstand kan du genoptage samme opgave. Brug handlingen **Fjern VXLAN-forbindelse** med de to portgrupper for at forhåndsvise en fjernelse.

Med **Tjek forbindelse** vælger du begge portgrupper og får løbende status fra værterne. Visningen sammenholder VNI og transportadresser, kontrollerer rute og MTU og viser pakketal fra Open vSwitch, hvor de er tilgængelige. Verificér gæstetrafik med en prøve fra gæsterne, når du har brug for at måle hele datapathen. Lokalt kan du læse status med `bbhyper-compute network vxlan status --vlan 203`. [Open vSwitch-tællere](https://www.openvswitch.org/support/dist-docs/ovs-vswitchd.conf.db.5.html)

Værtskonsollen kan anvende en plan for et enkelt tunnelendepunkt.

Forhåndsvis forbindelsen på den første vært. Kommandoen viser den aktuelle og den planlagte tilstand samt den validerede lokale rute og MTU.

```bash
sudo /usr/lib/bbhyper/bbhyper-compute network vxlan preview \
  --vlan 203 --vni 74203 --local 192.0.2.1 --peer 192.0.2.2 > vxlan-plan.json
sudo /usr/lib/bbhyper/bbhyper-compute network vxlan apply --plan vxlan-plan.json > vxlan-rollback.json
```

Gentag på den anden vært med samme VNI, dens lokale VLAN og de ombyttede adresser. Placér gæsterne i de respektive portgrupper. Kontrollér forbindelsen mellem gæsterne efter aktivering af begge ender.

Anvend rollback-filen på hver vært for at føre den tilbage til den tidligere tilstand. Du kan også lave en ny fjernelsesplan med `network vxlan preview --vlan 203 --remove` og anvende den. BBHyper validerer portgruppen og switchens aktuelle tilstand ved anvendelse. VXLAN indkapsler gæstetrafikken på transportnettet. [Open vSwitch VXLAN](https://docs.openvswitch.org/en/latest/faq/vxlan/)

### Installér Ubuntu Server automatisk fra VM-guiden

Vælg en Ubuntu Server 24.04 amd64-udgave fra kataloget på en vært med Autoinstall og KVM. Vælg **Installér Ubuntu automatisk**, og udfyld gæstens hostname, brugernavn og tidszone. Angiv en adgangskode på mindst 12 tegn eller offentlige SSH-nøgler. Installationen kræver mindst 3072 MiB RAM og 12 GiB disk og kører offline.

**Opgaver** viser hentning, installation og første opstart fra systemdisken. Når gæsten har bekræftet profilen, kan BBHyper rydde sit midlertidige medie efter sidste aktive reference. Vælg **Behold ISO’en permanent på værten**, hvis ISO’en skal ligge i det blivende lager.

### Afslut en manuel gæsteinstallation

Vælg VM’en i **Driftsoverblik**, og åbn **Afslut installation og frakobl ISO** i detaljepanelet. Bekræft, at operativsystemet er installeret, og vælg **Frakobl ISO**. Du kan følge opgaven i VM-vinduet. Hvis gæsten låser drevet, skal du frigive det i gæsten, før du prøver igen. Panelet opdaterer inventaret efter frakoblingen og viser først et tomt drev, når værten har bekræftet det. Med adgang til **Opgaver** kan du også vælge **Se opgave**. Den indbyggede superadministrator har tilladelsen `vms.install.finish`.

På en aktiv VM frakobler værten mediet gennem QMP under drift. Hvis gæsten har låst DVD-drevet, skal det frigives i gæsten, før du prøver igen. På en stoppet VM opdaterer værten opstartsdefinitionen.

**Opgaver** viser status for oprydning. En midlertidig ISO kan deles mellem flere VM’er. BBHyper rydder først den registrerede cachefil, når alle har frigivet den, og aktive eller uafklarede opgaver er afsluttet. Ved afslutning kan du vælge **Behold ISO’en på værten** for at mærke den verificerede cachefil til bevaring. **Behold ISO’en permanent på værten** i VM-guiden placerer mediet i det blivende ISO-lager. Ældre cachefiler uden dokumenteret ejerskab bevares også.

## Åbn en VM-konsol i browseren

Klik på en kørende VM i **Inventar** eller i driftsoversigten, og åbn fanen **Konsol**. Fra **Overblik** kan du også trykke **Åbn konsol**.

- **Grafisk** viser VM’ens skærm i noVNC. **Udvid konsol** bruger hele browserens visningsområde, **+** zoomer, og **Tilpas** viser hele gæsteskærmen. Klik i skærmen for at bruge gæstens tastatur og mus. **Send Ctrl+Alt+Del** sender tastekombinationen til gæsten. En VM, der allerede kørte ved opgraderingen, får den grafiske port næste gang dens QEMU-proces startes.
- **Seriel** læser opstartsoutput og sender tastetryk til COM1. Gæsten skal være konfigureret til at bruge serieporten, eksempelvis som `ttyS0` på Linux.

Begge konsoller virker uden netkort i gæsten. Management bruger en mTLS-forbindelse til værtsagenten. QEMU lytter på private Unix-sokler på værten.

Superadministratorer, infrastrukturoperatører og supportteknikere kan åbne konsollerne inden for organisationen. Hver VM kan have én grafisk og én seriel session ad gangen. Ved brud frigives forbindelsen, så du kan trykke **Forbind igen**. Management journalfører åbning og lukning med VM-id, bruger og konsoltype. Webpanelet leverer noVNC-kildehenvisningen og licensteksten under `/third-party/novnc.txt`.

## Tilslut QEMU Guest Agent

**Tilslut QEMU Guest Agent** er markeret som standard i VM-guiden, når værten understøtter kanalen. Du kan også vælge den under **Indstillinger → Rediger virtuel maskine** på en stoppet VM. Den virtuelle kanal bliver tilgængelig ved næste start. Installér QEMU Guest Agent i gæstens operativsystem. På Debian og Ubuntu installerer du pakken `qemu-guest-agent` og kan kontrollere tjenesten med `systemctl status qemu-guest-agent`. Hvis agenten ikke svarer, kan du åbne **Tilslut gæsteagent** i VM’ens overblik for at se kommandoerne til Ubuntu og Debian.

BBHyper registrerer den aktive gæsteagent via en privat virtio-seriel sokkel, også på en VM uden gæstenet. **Overblik**, **Netværk** og **Indstillinger** viser agentens status og den rapporterede version. **Netværk** viser IPv4- og IPv6-adresser ved det tilhørende virtuelle netkort. Hvor gæsteagenten endnu ikke rapporterer netkortet, kan adressen vises som **Observeret på værten**. Værten bruger netkortets MAC-adresse og nylige adresseobservationer fra netkortet eller den tilknyttede delte LAN-forbindelse. Der kan gå noget tid, før en stille VM sender trafik, som værten kan bruge til at vise adressen. [QEMU Guest Agent](https://www.qemu.org/docs/master/interop/qemu-ga-ref.html)

## Se forbrugshistorik

Vælg en VM og åbn **Statistik**. For en vært eller LXC-container skal du vælge ressourcen i **Inventar** og trykke **Se forbrugshistorik**. Vælg perioden og brug tidsvælgeren eller peg på en graf for at se CPU, RAM, diskaktivitet og netværkstrafik for det valgte interval. Panelet viser datoen for seneste måling. Utilgængelige ressourcer og observationer ældre end 90 sekunder markeres som forældede. Der er huller, hvor målinger mangler, eller hvor et tællerskift gør ændringen ukendt.

Værtsagenten læser Linux’ CPU- og hukommelsestal, disk I/O fra værtsdiske og netværkstrafik fra værtsporte. VM’ers RAM og disk I/O er forbrug på værten målt gennem cgroups. VM-netværk måles set fra gæstens side af TAP-porten. For LXC aflæses containerens cgroup og dens eget netværksnavnerum. En serie vises, når den tilsvarende kilde er tilgængelig. VM’er, der allerede kørte ved opgraderingen, får den eksplicitte diskregistrering ved næste start.

Tilgangen kræver superadministrator eller infrastrukturoperatør. Historik gemmes som standard i 30 dage. Indstil `BBHYPER_METRICS_RETENTION_DAYS` til 1–90 på managementtjenesten. På den installerede appliance kan variablen sættes i et systemd-drop-in til `bbh-manager.service`. I Compose kan variablen sættes i miljøet ved opstart. Management rydder udløbne målinger ved opstart og derefter en gang i timen.

## Eksportér målinger til Prometheus og Grafana

1. Åbn **Målingseksport** som superadministrator. Opret et nyt token med navnet på din Prometheus-instans og en gyldighed på 1–365 dage. Gem værdien i en lokal fil, som kun Prometheus kan læse. BBHyper viser værdien ved oprettelsen.
2. Hent **Prometheus-konfiguration** fra samme side. Brug den viste HTTPS-adresse som mål, og ret stierne til tokenfilen og certifikatet. Prometheus skal stole på BBHypers HTTPS-certifikat eller den CA, der udstedte det. Genindlæs konfigurationen og kontrollér målet i Prometheus. [Prometheus scrape-konfiguration](https://prometheus.io/docs/prometheus/latest/configuration/configuration/#scrape_config)
3. Vælg din Prometheus-instans som datakilde i Grafana. Importér filen fra **Grafana-dashboard** i BBHyper, og vælg derefter Prometheus, ressourcetype og den ønskede ressourceregistrering i dashboardet. [Grafana Prometheus-datakilde](https://grafana.com/docs/grafana/latest/datasources/prometheus/) [Import af dashboard](https://grafana.com/docs/grafana/latest/visualizations/dashboards/build-dashboards/import-dashboards/)

På `/metrics` accepterer BBHyper kun et gyldigt Bearer-token til målingseksport. Prometheus kan forhandle Prometheus Text 0.0.4 og OpenMetrics 1.0.0. Målinger bruger `resource_id`, `resource_kind` og `host_id` som labels. Disk- og netværksserier viser rater i byte pr. sekund. CPU-serien viser en brøkdel fra 0 til 1. Ved afbrud udelader BBHyper de aktuelle forbrugsværdier og viser i stedet målingernes tilgængelighed og tidspunktet for seneste indsamlede måling. [Prometheus formater](https://prometheus.io/docs/instrumenting/exposition_formats/)

Ved rotation opretter du et nyt token, opdaterer Prometheus og kontrollerer målet. Vælg derefter **Tilbagekald** på det gamle token. Tilbagekaldelse påvirker det valgte målingstoken.

## Styr virtuelle maskiner

Vælg en VM i inventaret som superadministrator eller infrastrukturoperatør. Panelet viser handlingerne for den senest observerede tilstand. Værtsagenten kontrollerer tilstanden igen, før den udfører handlingen. Start bruger VM’ens egen systemd-tjeneste. Pause stopper de virtuelle CPU’er i hukommelsen, og **Fortsæt VM** genoptager dem.

**Luk gæsten ned** beder QEMU Guest Agent om at lukke operativsystemet ned, når agenten svarer og understøtter kommandoen. Ellers bruger BBHyper ACPI. Opgaven afsluttes først, når værten observerer, at VM’en er stoppet. **Genstart (hård)** bruger QMP’s resetfunktion, og **Gennemtving stop** stopper VM-processen via systemd. Panelet kræver bekræftelse for begge handlinger. [QEMU Guest Agent](https://www.qemu.org/docs/master/interop/qemu-ga-ref.html) [QEMU Machine Protocol](https://www.qemu.org/docs/master/interop/qemu-qmp-ref.html)

Nedlukningsopgaven viser 5 %, når BBHyper kontakter værten, og 10 %, når værten har registreret anmodningen. Når nedlukningen er sendt til gæsten, viser opgaven 15 % og afventer, at VM’en slukker. Den viser 100 %, når værten har bekræftet stoppet.

Det versionerede API tager imod `POST /api/v1/vms/{vm}/start`, `/shutdown`, `/pause`, `/resume`, `/reboot` og `/force-stop`. Brug samme VM-UUID for hver sti. Send et nyt UUID i JSON-feltet `id`, og send `"confirmed": true` ved hård genstart eller tvunget stop. Ved flere mulige værter kan du angive værten via `POST /api/v1/hosts/{host}/vms/{vm}/power` med `id` og `action`. Mutationer kræver login, samme origin og sessionens CSRF-token. Ved HTTP 202 peger `Location` på opgaven.

### Udvid RAM på en kørende VM

1. Stop VM’en og åbn **Indstillinger → VM-grænser**. Vælg et RAM-loft i trin på 128 MiB over den konfigurerede RAM og klik **Gem RAM-loft**.
2. Start VM’en. Angiv den nye samlede RAM-værdi i samme afsnit og klik **Udvid RAM**. Følg opgaven og sammenlign konfigureret RAM med den mængde, værten har bekræftet.
3. Kontrollér den tilføjede hukommelse i gæsten. Gæste-OS’et og dets hukommelsespolitik bestemmer, hvornår det tager de ekstra moduler i brug.

Værten kontrollerer ledig RAM og eventuel HA-reserve, inden den gemmer ændringen. De tilføjede moduler bevares efter genstart. Hvis alle pladser er brugt, kan du på en stoppet VM gemme et RAM-loft igen for at klargøre flere pladser. **Slå RAM-udvidelse fra** beholder den gemte RAM-mængde og fjerner reservationen ved næste start.

API’et tager imod `PATCH /api/v1/hosts/{vært}/vms/{vm}/memory-hotplug` med et opgave-UUID i `id`, den aktuelle konfigurations-`revision` og enten `capacityMiB` til klargøring på en stoppet VM eller `memoryMiB` til udvidelse under drift. En kapacitet på 0 fjerner reservationen. Kaldet kræver `vms.edit` og CSRF-token. Genbrug samme opgave-id, hvis forbindelsen blev afbrudt, mens anmodningen blev sendt.

### Tag et aktivt disksnapshot

Brug VM’ens UUID på dens værts lokale konsol. Gæsten skal køre med QEMU Guest Agent og en selvstændig lokal QCOW2-systemdisk. Ved oprettelse fra konsollen tilføjer `bbhyper-compute define --guest-agent` agentkanalen. Gem opgave-id’et, så du kan gentage den samme anmodning efter en afbrudt konsolforbindelse.

```bash
vm_id='VM-UUID'
operation_id=$(cat /proc/sys/kernel/random/uuid)
sudo /usr/lib/bbhyper/bbhyper-compute guest-filesystem-snapshot "$vm_id" "$operation_id"
```

Kommandoen skriver snapshotnavnet, når værten har bekræftet både snapshot og optøning. Den starter en fast systemd-tjeneste og opretter tjenestefilen ved første brug på en ældre installation, der er opdateret. Systemd starter optøningskontrollen efter et processtop. Ved en ny opstart af VM-tjenesten kontrollerer værten den tidligere journal mod den aktuelle kørsel.

Snapshottet er internt i systemdisken og dækker gæstens filsystemer på disken. Backup- og eksportjobs for en stoppet VM kopierer den aktive diskvisning. De interne snapshots forbliver på kilden, og diskudvidelse kræver en disk uden interne snapshots.

### Bevar de seneste snapshotgenerationer

Gem et plan-UUID til de gentagne kørsler for den valgte VM. Brug et nyt opgave-id for hver generation. Denne kørsel bevarer planens tre senest bekræftede generationer.

```bash
plan_id='PLAN-UUID'
operation_id=$(cat /proc/sys/kernel/random/uuid)
sudo /usr/lib/bbhyper/bbhyper-compute guest-filesystem-roll "$vm_id" "$operation_id" "$plan_id" 3
```

Værten rydder først ældre generationer op, når den nye generation er bekræftet og gæstens filsystemer er optøet. Manuelle snapshots og generationer fra andre planer bevares. Genbrug samme opgave-id, plan-id og antal, hvis en kørsel afbrydes. En gentaget afsluttet kørsel bruger sin oprindelige kvittering.

Værtsagentens interne API binder en modtaget kørsel til værtens identitet, VM’ens konfigurationsrevision, planens UUID og opbevaringsantallet. Tjenesten kører uafhængigt af agentens HTTP-forbindelse, så den kan finde opgavens resultat igen efter en afbrydelse.

### Planlæg snapshotkørsler fra management

Åbn **Backup og gendannelse → Snapshotplaner**, vælg værten, og vælg derefter en VM. Nye planer kræver en tilsluttet vært med snapshotunderstøttelse og en registreret VM med QEMU Guest Agent og lokal QCOW2-systemdisk. Vælg et interval eller angiv fem cron-felter i UTC. Angiv, hvor mange bekræftede generationer planen skal bevare.

Åbn **Rediger** for at ændre planen eller slå **Aktiv plan** fra. Allerede køsatte opgaver kan fortsætte efter en pause. Management udskyder en forfalden kørsel, mens værten er utilgængelig eller VM’en er stoppet eller optaget. **Se opgave** åbner den seneste kørsel. **Genoptag** bruger samme opgave-id, hvis resultatet kræver kontrol.

API’et viser kvalificerede VM’er via `GET /api/v1/hosts/{vært}/snapshot-sources`. Brug `PUT /api/v1/hosts/{vært}/snapshot-plans/{vm}` med `enabled`, `cron` og `keep`. Send den aktuelle `revision` fra `GET /api/v1/hosts/{vært}/snapshot-plans` ved ændring eller pause. Genoptag med `POST /api/v1/jobs/{opgave}/filesystem-snapshot/resume`. Læseadgang til planerne kræver `backups.read`. Kildevalg, planændringer og genoptagelse kræver `backups.create`. Opgavedetaljer kræver `tasks.read`.

### Gendan et disksnapshot

Luk den oprindelige VM ned, og brug værtskommandoen med VM’ens UUID og det gemte opgave-id. Vælg en ny, absolut sti til den gendannede QCOW2-disk.

```bash
sudo /usr/lib/bbhyper/bbhyper-compute guest-filesystem-restore "$vm_id" "$operation_id" /sti/gendannet.qcow2
```

BBHyper læser snapshotgenerationen skrivebeskyttet, sammenligner indholdet med den nye disk og publicerer derefter filen. Du kan importere disken med `import-vm` og vælge gæstens controller og firmware. Brug samme opgave-id ved senere gendannelse af den samme generation.

### Gendan snapshotgenerationen som en VM

Stop kilde-VM’en. Brug VM’ens UUID som `vm_id` og det gemte opgave-id fra snapshottet som `operation_id`. Gem destinations-UUID’et, hvis kommandoen skal gentages.

```bash
revision=$(sudo /usr/lib/bbhyper/bbhyper-compute definition-revision "$vm_id")
destination_id=$(cat /proc/sys/kernel/random/uuid)
sudo /usr/lib/bbhyper/bbhyper-compute guest-filesystem-restore-vm \
  "$vm_id" "$revision" "$operation_id" "$destination_id" 'Gendannet VM'
```

Nye snapshotgenerationer gemmer kilde-VM’ens CPU, RAM, diskcontroller, I/O-grænser, gæsteagentindstilling, EFI-variabler og vedvarende TPM-tilstand, hvor det er relevant. Gendannelse bruger generationens data. Den angivne revision identificerer den nuværende kilde-VM for at opdage ændringer under gendannelse. Den gendannede VM ligger på sin egen disk, er stoppet og har frakoblet netværk. De ekstra netkort beholder deres model og placering og kan tilsluttes igen under **VM → Netværk**. Brug samme UUID og øvrige argumenter ved genforsøg.

Ældre generationer bruger kildens nuværende VM-konfiguration. For en UEFI-kilde uden virtuel TPM opretter BBHyper firmwarevariabler fra værtens skabelon. En ældre generation fra en kilde med virtuel TPM kan gendannes som disk via `guest-filesystem-restore`. Tag en ny generation for at få VM-konfiguration og TPM med i en direkte VM-gendannelse.

En registreret managementserver kan kalde værtsagentens interne `PUT /v1/filesystem-snapshot-restores/{opgave-id}` via mTLS. Anmodningen skal indeholde `sourceVmId`, `sourceRevision`, `generationId`, `vmId` og `name`. Ved en ny VM er `vmId` det samme som opgave-id i URL’en. Ved udskiftning har `vmId` og `sourceVmId` samme værdi, og `replaceOperationId` svarer til det separate opgave-id i URL’en. Agenten kører opgaven i systemd og kan sende resultatet efter en ny forbindelse. Gentag anmodningen med samme destination og parametre for at hente den kvitterede tilstand. På opdaterede installationer klargør den signerede compute-binær systemd-enheden ved agentopstart. En aktiv snapshotgendannelse blokerer værtsgenstart gennem BBHyper.

### Følg snapshotgendannelse i management

Vælg **Backup og gendannelse → Snapshotplaner → Gendan VM** ved den ønskede VM. Vælg en generation fra listen og indtast navnet på den nye VM. Listen viser bekræftede generationer, som værtsagenten stadig kan finde på kildedisken. Stop kilde-VM’en, vælg **Opdatér generationer** og klik **Gendan som ny VM**. Når opgaven er accepteret, kan du følge den i **Opgaver** med `tasks.read`. Du kan også vælge generationen igen på snapshotplanen og følge eller genoptage dens seneste gendannelse der.

Du kan også åbne den enkelte VM og vælge **Snapshots**. Fanen viser VM’ens plan og de generationer, som værten stadig har. Vælg en generation for at se dato, id og tidligere gendannelser. Stop kilde-VM’en for at aktivere gendannelse. Vælg **Ny VM** eller **Denne VM**. Sidstnævnte erstatter den aktuelle disk og gemte firmware. Planen kan oprettes eller redigeres i fanen med `backups.create`, når værten understøtter VM’en. Læseadgang kræver `backups.read`, og gendannelse kræver `backups.restore`.

Vælg **Opret snapshot** i samme fane for at tage en generation med det samme. VM’en skal køre med QEMU Guest Agent og én lokal QCOW2-disk. Manuelle generationer har deres egen opbevaring og berøres ikke af snapshotplanens retention. Snapshots vises med placering på VM’ens systemdisk. Under **Backupplaceringer** kan du vælge et registreret backupmål og se VM’ens backuppunkter på det lokale eller eksterne lager.

API-klienter med `backups.read` kan hente kildens tilstand, revisions-id og de tilgængelige generationer på `GET /api/v1/hosts/{vært}/snapshot-plans/{vm}/generations`. Opslaget kræver en værtsagent, der understøtter kataloget.

Managements `POST /api/v1/hosts/{vært}/snapshot-generations/{generation}/restores` kræver en bekræftet snapshotkørsel på den valgte vært. Brug snapshotkørslens opgave-id som `generation`, og send `id` for den nye VM, kildens aktuelle `sourceRevision` og destinationens `name`. Management kontrollerer den registrerede kilde-VM og dens aktuelle konfiguration, før opgaven køsættes. Værten kontrollerer, at generationen stadig findes på disken.

For **Denne VM** skal `id` være et nyt opgave-id. Send desuden `replaceVmId` med kilde-VM’ens id og `confirmName` med dens nøjagtige navn, som også angives i `name`. Kontrollér først `replaceCapable` i kataloget. Bestilling og genoptagelse kræver `backups.restore` og ved udskiftning også `vms.delete.disk`. Når opgaven er accepteret til kørsel, kan management følge samme anmodning, hvis forbindelsen til værten afbrydes. Gentag den oprindelige bestilling med samme `id` og parametre for at hente opgaven, eller brug `GET` på samme sti til at hente generationens gendannelseshistorik med `backups.read`. Med `tasks.read` kan du også se kildens og destinationens identitet i **Opgaver**. Ved uafklaret status genoptager **Genoptag gendannelse** opgaven med samme id. Det tilsvarende API-kald er `POST /api/v1/jobs/{opgave}/filesystem-snapshot-restore/resume`.

Når VM-disken ejes af en isoleret systembruger, bruger gendannelsen en midlertidig kopi på destinationens filsystem. På et filsystem uden reflink kan kopien kræve op til den allokerede plads på kildedisken ud over pladsen til den gendannede disk.

Ved gentagelse af samme anmodning returnerer BBHyper den eksisterende opgave. Værtsagenten gemmer en kvittering på disk, før den ændrer en VM. Hvis en afbrydelse skjuler udfaldet, kontrollerer agenten tilstanden ved næste forsøg. En hård genstart, som QMP ikke har bekræftet, bliver markeret til manuel kontrol i **Opgaver**.

Vælg **Redigér VM** på en stoppet VM for at ændre navn, antal vCPU’er, RAM eller portgruppe. Ændringerne gælder ved næste opstart. Formen bruger revisionen fra den åbnede konfiguration. Agenten afviser ændringen, hvis VM’en er startet, en anden konfiguration er blevet gemt, eller portgruppen er blevet erstattet. Jobbet viser den nye revision ved fuldførelse.

API-klienter med `vms.edit` kan bruge `PATCH /api/v1/vms/{vm}/configuration` eller `PATCH /api/v1/hosts/{host}/vms/{vm}/configuration`. Send et nyt UUID i `id`, inventarets `configurationRevision` i `revision`, samt `name`, `vcpus`, `memoryMiB` og `networkVlan`. VLAN 0 frakobler VM’en. Ved en tilvalgt portgruppe sendes dens `generation` fra inventaret som `networkGeneration`. Et gentaget kald med samme opgave-id returnerer den eksisterende opgave.

### Konvertér en eksisterende virtuel disk

Eksportér en disk fra den stoppede kildemaskine. På BBHyper-værten skal der være en eksisterende destinationsmappe med plads til den konverterede disk. Brug formatet `raw`, `qcow2`, `vhd`, `vhdx` eller `vmdk` for kildefilen. Kommandoen skriver resultatet til en ny, selvstændig QCOW2-fil og viser den virtuelle kapacitet i byte.

```bash
/usr/lib/bbhyper/bbhyper-compute convert-disk \
  --source /srv/exports/guest.vhdx --format vhdx \
  --destination /srv/imports/guest.qcow2
```

Debian 13-værten skal have `qemu-utils` og `bubblewrap`. Den lokale destinationsmappe skal ligge på et filsystem med understøttelse af unavngivne midlertidige filer (`O_TMPFILE`), eksempelvis ext4. Konvertering understøtter selvstændige diske. Eksportér andre snapshotformater og opdelte VMDK-diske som ét uafhængigt diskimage på kildesiden. Kommandoen udfører diskforberedelse og efterlader den eksporterede kildefil uændret. [QEMU-diskkonvertering](https://www.qemu.org/docs/master/tools/qemu-img.html) [Debians Bubblewrap-manual](https://manpages.debian.org/trixie/bubblewrap/bwrap.1.en.html)

### Saml en ekstern QCOW2-kæde til import

Brug offline kopier i samme mappe. Angiv hvert underliggende lag fra nærmeste forælder til grunddisk. Hver reference skal være et enkelt filnavn med eksplicit QCOW2-format. Alle lag skal have samme virtuelle størrelse, være ejet af den bruger, der kører kommandoen, og være beskyttet mod skrivning fra gruppe og andre. Hardlinks og symbolske links til lagene afvises.

```bash
/usr/lib/bbhyper/bbhyper-compute convert-disk --format qcow2 \
  --source /srv/exports/top.qcow2 --parent /srv/exports/mid.qcow2 \
  --parent /srv/exports/base.qcow2 --destination /srv/imports/current.qcow2
```

Resultatet er én uafhængig disk med tilstanden i øverste lag. Historikken bliver i kildefilerne. Brug højst 32 lag i alt. Kommandoen sammenligner indholdet og kontrollerer kildernes identitet igen før publicering. Uden `--parent` afvises eksterne afhængigheder fortsat.

### Opret en VM fra en eksisterende virtuel disk

Kør importen som root på destinationsværten med et selvstændigt, læsbart RAW-, QCOW2-, VHD-, VHDX- eller VMDK-image. BBHyper konverterer disken, registrerer dens præcise størrelse og opretter VM’en i stoppet tilstand. Importen bruger som standard SATA. Vælg `--disk-bus virtio`, når gæsten allerede har den driver den skal bruge til opstart.

```bash
vm_id=$(cat /proc/sys/kernel/random/uuid)
/usr/lib/bbhyper/bbhyper-compute import-vm --id "$vm_id" \
  --name "Importeret server" --source /srv/exports/server.vmdk --format vmdk \
  --vcpus 4 --ram 8192 --firmware uefi
```

Gem VM-id’et. Ved en afbrudt import skal du gentage samme kommando med samme id og indstillinger. Når VM’en vises i **Inventar**, kan du starte den og åbne dens konsol. Brug `--network-vlan` til at vælge en eksisterende lokal portgruppe. Standardvalget er frakoblet netværk. Vælg `--secure-boot` med UEFI eller `--tpm2`, hvis gæsten kræver det. Importen opretter ny EFI- og TPM-tilstand til destinationen.

### Importér en virtuel disk fra VM-guiden

Vælg **Lager til den importerede disk** for at konvertere systemdisken direkte på et monteret lager. Du kan vælge lager for både enkeltstående diskfiler, VM-eksporter og diske fra gendannelsesoversigten. Importopgaven bekræfter den faktiske placering. Hvis mållageret forsvinder, stopper importen med en fejl. Kilden bevares.

Placér en selvstændig RAW-, QCOW2-, VHD-, VHDX- eller VMDK-eksport i `/var/lib/bbhyper/content/disk-import` som en root-ejet fil, eksempelvis med filtilstand `0600`. Destinationsværten skal have `qemu-utils`, `bubblewrap` og BBHypers importtjeneste.

1. Åbn **Opret VM** på destinationsværten. Vælg **Systemdisk → Importér eksisterende disk**.
2. Skriv eksportfilens navn, og vælg **Kontrollér disk**. Kontrollér den viste virtuelle kapacitet. Vælg CPU, RAM, firmware, diskcontroller og den ønskede lokale portgruppe.
3. Vælg **Importér VM**, og følg køen under **Opgaver**. VM’en oprettes i stoppet tilstand. Jobdetaljen viser den kontrollerede kildedisk, kapaciteten og VM-id’et.

For nyere Windows-udgaver kan du vælge **CPU til nyere Windows (SSE4.2 og POPCNT)** under **Beregning** på en kompatibel vært. Vælg den diskcontroller og firmware, som gæsten blev installeret med.

Hvis forbindelsen til værten afbrydes, gemmer BBHyper opgaven og kan aflæse den samme værtskvittering igen. Knappen **Genoptag VM-import** er tilgængelig, når en opgave afventer afstemning. Hvis diskfilens revision er ændret, skal du kontrollere den aktuelle fil og oprette en ny import. Kildeeksporten bevares.

### Importér en OVF- eller OVA-eksport

Ved OVF skal du placere beskrivelsen, de filer den henviser til og et eventuelt `.mf`-manifest som root-ejede filer i `/var/lib/bbhyper/content/disk-import`. Ved OVA placerer du hele arkivet samme sted. BBHyper understøtter en ukomprimeret OVA med almindelige filer og en eksport med én VM, én selvstændig systemdisk, op til otte ekstra VMDK-diske og op til 16 virtuelle netkort. Ved flere diske skal de stå på samme controller med systemdisken på adresse 0 og datadiskene på entydige adresser 1–8. Datadiske skal have kapacitet i hele GiB. Systemdisken kan bruge valgt lager. Datadiske oprettes i VM’ens lokale tilstandsmappe med nye identiteter. Sammenlæg eventuelle snapshotkæder på en kopi inden import. En selvstændig streamOptimized VMDK kan bruges som systemdisk. [DMTF’s OVF-specifikation](https://www.dmtf.org/sites/default/files/standards/documents/DSP0243_2.1.0.pdf)

1. Åbn **Opret VM**, vælg **Importér eksisterende disk**, og kontrollér navnet på `.ovf`- eller `.ova`-filen.
2. Gennemgå forslagene til navn, CPU, RAM og firmware. Du kan ændre felterne. Hvis en BBHyper-eksport har **CPU til nyere Windows** aktiv, foreslår guiden samme CPU-valg. Vælg en vært med SSE4.2 og POPCNT, eller fjern markeringen under **Beregning**, hvis gæsten kan køre med standard-CPU. Guiden viser kildens netværksnavn, når eksporten indeholder det. Vælg en lokal portgruppe for hvert netkort, du vil tilslutte. De øvrige netkort starter frakoblet.
3. Vælg **Importér VM**, og følg opgaven. Når pakken har et manifest, kontrollerer værten de angivne SHA-1-, SHA-256- eller SHA-512-værdier, før den publicerer VM’en. Kildeeksporten bevares, og importen opretter sin egen EFI- og TPM-tilstand, når den valgte firmware kræver det.

Fra værtskonsollen kan du også bruge `bbhyper-compute import-vm` med `--format ovf` eller `--format ova` og angive VM-indstillingerne i kommandoen. Brug `--modern-cpu`, når gæsten skal have SSE4.2 og POPCNT. Ekstra netkort importeres frakoblet og kan tilsluttes under **VM → Netværk**.

### Importér en XVA-eksport fra XCP-ng

1. Sluk kilde-VM’en, og eksportér hele VM’en som XVA med Xen Orchestra eller `xe vm-export`. BBHyper understøtter XVA-eksportversion 2 med én HVM-gæst, én systemdisk og højst ét virtuelt netkort. Brug et almindeligt VM-arkiv uden snapshot-, suspend-, vTPM- eller vGPU-tilstand. [XCP-ngs eksportkommando](https://docs.xcp-ng.org/appendix/cli_reference/#vm-export)
2. Placér arkivet som en root-ejet fil i `/var/lib/bbhyper/content/disk-import` på BBHyper-værten. Eksempelvis kan det hedde `server.xva`, `server.xva.gz` eller `server.xva.zst`. BBHyper genkender gzip og Zstandard ud fra arkivets indhold.
3. Åbn **Opret VM → Importér eksisterende disk**. Angiv filnavnet, og vælg **Kontrollér disk**. Gennemgå forslag til navn, CPU, RAM og firmware. Vælg den lokale portgruppe ud fra kildens netværksnavn, eller lad netkortet være frakoblet.
4. Vælg **Importér VM**, og følg opgaven. BBHyper kontrollerer checksums for de lagrede blokke og opretter en selvstændig QCOW2-disk. Arkivet bevares. Importen opretter friske firmwarevariabler til UEFI og bruger destinations-VM’ens egen MAC-adresse.

På værtskonsollen kan du bruge `bbhyper-compute import-vm --format xva` sammen med kildefilens absolutte sti og de ønskede VM-indstillinger.

### Eksportér en VM som OVA

1. Luk VM’en ned. Vælg den i **Inventar**, og klik på **Eksportér OVA**.
2. Følg eksporten under **Opgaver**. Værten gemmer det færdige arkiv, dets størrelse og SHA-256. Hvis status afventer gendannelse, kan du fortsætte den samme opgave med **Genoptag VM-eksport**.
3. Vælg **Hent OVA** i jobdetaljen, og sammenlign den hentede fils SHA-256 med jobkvitteringen. Klienter kan bruge HTTP-byteintervaller og ETag til at fortsætte en afbrudt hentning.

Webpanelets eksport og hentning kræver `vms.export`. Værten gemmer arkiverne med adgang for root i `/var/lib/bbhyper/vm-exports`, med opgave-id som filnavn. Downloadlinket afhænger af, at arkivet stadig findes hos værten.

Fra et færdigt eksportjob kan du vælge **Importér som ny VM**. Vælg eksportværten eller en kompatibel destinationsvært, og klik på **Kontrollér arkiv**. Gennemgå de foreslåede VM-indstillinger, vælg en portgruppe på destinationen, og klik på **Importér VM**. Handlingen kræver `vms.create` og `vms.export`.

Ved valg af en anden vært viser jobdetaljen **Overfører VM-arkiv**, inden importen begynder. Management videresender arkivet mellem værterne over mTLS. Destinationen har brug for plads til både den midlertidige OVA og den nye QCOW2-disk. Værten kontrollerer hele arkivets SHA-256 og frigiver den midlertidige kopi, når den har registreret importens resultat. Ved et afbrudt job gemmes fremskridtet, så **Genoptag VM-import** kan fortsætte fra sidste gemte blok, når jobstatus kræver manuel genoptagelse. Den nye VM oprettes stoppet, og eksportarkivet bevares på kilden.

På værtskonsollen kan du køre eksporten som root. Sæt `vm_id` til VM’ens id fra listen, og vælg et nyt filnavn i en eksisterende mappe på et lokalt filsystem, eksempelvis ext4. BBHyper bruger midlertidigt plads til både den konverterede disk og OVA-arkivet.

```bash
/usr/lib/bbhyper/bbhyper-compute list
/usr/lib/bbhyper/bbhyper-compute export-vm --id "$vm_id" --destination /srv/exports/server.ova
sha256sum /srv/exports/server.ova
```

Kommandoen udskriver SHA-256 for hele OVA-filen, størrelsen og VM-id’et. Gem hashværdien sammen med filen, så du kan kontrollere kopien. OVA indeholder navn, CPU, RAM, firmware, en streamOptimized VMDK pr. disk og et manifest med SHA-256 for OVF-beskrivelsen og hver disk. Det oprindelige netværksnavn og BBHypers valgte diskcontroller medfølger til importguiden.

BBHyper understøtter eksport af systemdisken og op til otte tilsluttede QCOW2-datadiske fra en stoppet VM uden virtuel TPM. Frakoblede datadiske blokerer eksporten. Et arkiv indeholder diskens aktuelle indhold og ingen snapshothistorik. En ny VM får sine egne EFI-variabler og sin egen netværksidentitet. En anden OVF-importør skal kunne læse streamOptimized VMDK og kan bruge eksportens standardvalg af SATA, som kræver en SATA-driver i gæsten. Hvis VMDK-filen fylder mindst 8 GiB, skal importøren også kunne læse PAX-udvidelsen til TAR. [DMTF’s OVF-specifikation](https://www.dmtf.org/sites/default/files/standards/documents/DSP0243_2.1.0.pdf)

### Udvid en systemdisk

Åbn en kørende VM i **Inventar** som lager- eller superadministrator. Vælg **Udvid systemdisk**, og angiv den nye samlede størrelse i GiB. Handlingen gælder en lokal, skrivbar QCOW2-systemdisk med et selvstændigt diskimage. I **Opgaver** vises den bekræftede størrelse. Udvid partitionen og filsystemet inde i gæsten, når det er nødvendigt.

Med tilladelsen `vms.disk.resize` kan API-klienter kalde `POST /api/v1/hosts/{host}/vms/{vm}/disk-resize` med et nyt UUID i `id`, inventarets `configurationRevision` i `revision` og den nye kapacitet i `diskGiB`. Hvis opgaven kræver genoptagelse, bruges **Genoptag diskudvidelse** eller `POST /api/v1/jobs/{id}/resume-disk-resize`. Et gentaget kald bruger det oprindelige opgave-id og den oprindelige størrelse.

### Tilføj en lokal datadisk

Åbn **VM → Lager → Virtuelle diske** med tilladelserne `vms.edit` og `vms.disk.resize`. En lokalt ejet VM kan have op til otte ekstra QCOW2-diske. Angiv kapaciteten i GiB og vælg **Tilføj datadisk**. En stoppet VM tilslutter disken ved næste start. Vælg **Klargør live-tilslutning**, mens VM’en er stoppet, hvis den skal kunne tage imod sin første datadisk under drift. Start derefter VM’en. Under drift viser panelet **Tilsluttet**, når værten har bekræftet disken i QEMU. Klargør partitioner og filsystem inde i gæsten, når det er nødvendigt.

Under **VM → Lager → Virtuelle diske** vises systemdisken sammen med eventuelle datadiske. Tabellen viser lageret, det monterede blokdevice og de bagvedliggende diske, hvor Linux kan identificere dem. ZFS-rækken viser de observerede lagermedlemmer for puljen. En controller kan skjule sine fysiske medlemmer, så et ukendt resultat må ikke bruges til at afgøre, om en disk kan fjernes. I **Fysiske diske** kan du åbne tilknyttede VM’er og se deres diske.

Hvis værten har et kompatibelt monteret lager under `/mnt/bbhyper-backup-volumes`, kan du vælge det og se den ledige plads, når du tilføjer en datadisk. Værten kontrollerer lageridentiteten igen, før den publicerer diskfilen. Efter at VM’en er knyttet til disken, afvises et nyt forsøg, hvis disken er forsvundet eller lageret er udskiftet. En VM sat på pause af QEMU på grund af pladsmangel vises med **Disk fuld**.

En kold VM-backup med en lokal QCOW2-systemdisk inkluderer datadiskene. En kold gendannelse som ny VM genskaber dem med egne disk-id’er. VM’er med lokale datadiske skal blive på den lokale vært. Brug kold backup og gendannelse til at kopiere diskene.

### Frakobl eller overdrag en datadisk

For at tage en eksisterende datadisk ud af brug skal du stoppe VM’en, åbne **VM → Lager → Virtuelle diske** og vælge **Frakobl** ved disken. Du kan derefter starte VM’en uden datadisken. Disken bruger fortsat plads og tæller med blandt VM’ens otte diskpladser. Vælg **Tilslut igen**, mens VM’en er stoppet. Værten kontrollerer den gemte disk, inden den tilsluttes på samme SCSI-plads ved næste start. En kold backup medtager diskens data og dens tilslutningsstatus.

VM’er med frakoblede datadiske bruger en nyere konfigurationsversion. Tilslut diskene igen før tilbagevenden til en BBHyper-udgave, der blev udgivet før funktionen.

Stop begge VM’er og frakobl disken på kilde-VM’en for at overdrage den på samme vært. På mål-VM’en åbner du **Lager → Virtuelle diske → Tilslut eksisterende disk**. Vælg kilde-VM og disk, og tryk **Overdrag og tilslut**. Det kræver `vms.edit` og `vms.storage.move`. Disken beholder sit id, indhold og interne QCOW2-snapshots på samme skrivbare lager og bruger næste ledige SCSI-plads på mål-VM’en. Hvis en afbrydelse kræver genoptagelse, skal lageret være tilgængeligt, før du vælger **Genoptag diskoverdragelsen** i den samme opgave. Begge VM’er holdes stoppet, mens overdragelsen færdiggøres.

### Udvid en datadisk

Åbn **VM → Lager → Virtuelle diske**, og vælg **Udvid** ved den ønskede datadisk. Angiv den nye samlede størrelse i GiB. Handlingen kræver `vms.disk.resize` og understøtter selvstændige lokale QCOW2-datadiske uden interne snapshots. Udvidelsen kan gennemføres på en stoppet VM eller på en tilsluttet datadisk, mens VM’en kører.

Kontrollér den bekræftede størrelse i **Opgaver**. Ved en afbrydelse kan du vælge **Genoptag diskudvidelse** i den samme opgave. Hvis den kørende VM's monitor bliver utilgængelig, kan du stoppe VM’en og genoptage opgaven med diskfilen som kilde. Udvid partitionen og filsystemet inde i gæsten, når det er nødvendigt.

### Slet en datadisk

Stop VM’en, og vælg **Frakobl** ved disken under **VM → Lager → Virtuelle diske**. Vælg derefter **Slet** på samme række, kontrollér SCSI-plads, størrelse og lager, og indtast VM’ens navn. Sletning fjerner permanent den valgte diskfil. Det kræver `vms.edit` og `vms.delete.disk`. VM’ens slettebeskyttelse og diskens interne snapshots blokerer handlingen.

Hvis sletningen afbrydes, åbner du den samme opgave og vælger **Genoptag sletning af datadisk**. BBHyper holder VM’en stoppet, mens sletningen færdiggøres.

API-klienter bruger `PATCH /api/v1/hosts/{host}/vms/{vm}/data-disks` med et nyt UUID i `id`, inventarets `revision` og én handling. Sletning angives som `removal` med `diskId` og `confirmName`. Oprettelse bruger `diskGiB` og kan angive `storageId` fra værtens `vmDataStores`. Gentag samme opgave-id og værdier ved mistet svar.

### Find VM-diske til gendannelse

Åbn **Drift → Gendannelsescenter** eller **Lager**, vælg værten, og tryk **Find VM-diske** under **VM-diske til gendannelse**. Brug en konto med gendannelsesrettighed. Listen viser BBHyper-administrerede QCOW2-filer og VM-volumener på importerede OpenZFS-puljer med deres tidligere VM-id. En disk, hvis VM fortsat har en konfiguration eller et runtime-område på værten, udelades.

Prøven læser diskfilernes headere og volumenoplysninger. Ved en backing-kæde, en ukendt header, en uklar datadiskidentitet eller historik fra ZFS-diskflytning viser panelet **Kræver analyse**. Brug det tidligere VM-id til at sammenholde fundet med backup, migrationshistorik eller sletningskvitteringer, før du vælger en gendannelsesvej. CLI-kommandoen `bbhyper-compute recovery-disks` viser samme inventar på værten. Begge veje bevarer kildefiler og puljeindstillinger.

Vælg **Analysér disk** for en fundet QCOW2-disk. Panelet viser filnavnet fra en eventuel reference. En selvstændig disk kontrolleres med QEMU i et isoleret, skrivebeskyttet miljø. Kontrollen undersøger diskformatets metadata. Når diskens metadata kan læses, viser rapporten GPT- eller MBR-partitionerne med startsektor, størrelse og type. Den markerer, hvis kun én GPT-kopi kan bekræftes, eller hvis kopierne er uenige. Brug en gendannelsestest til at kontrollere gæstens opstart og filsystem.

Hvis den kortere kontrol i panelet udløber, kan du analysere den samme disk på værten med `bbhyper-compute recovery-inspect --source-vm "$VM_ID" --revision "$REVISION"`. Brug værdierne fra `recovery-disks`. Tilføj `--disk "$DISK_ID"` for en datadisk.

### Hent filer fra en bevaret QCOW2-disk

Vælg **Gennemse filer** ud for disken i **Gendannelsescenter** eller **Lager**. Vælg et filsystem for at se mapper og filer. Brug **Op ét niveau** til at gå tilbage. Vælg en almindelig fil, tryk **Klargør fil til download**, og vælg derefter **Hent fil**. Linket virker i 30 minutter i den session, der klargjorde filen. BBHyper rydder den midlertidige kopi op på værten.

Kør `bbhyper-compute recovery-files --source-vm "$VM_ID" --revision "$REVISION"` som root på den vært, hvor den selvstændige disk blev fundet. Det viser gæstens filsystemer. Tilføj `--device "$DEVICE" --path /documents` for at se en mappe, eller `--device "$DEVICE" --path /documents/rapport.pdf --target /srv/recovery/rapport.pdf` for at hente en almindelig fil og få dens størrelse og SHA-256. Opret destinationsmappen før filudtrækket. Tilføj `--disk "$DISK_ID"` for en fundet datadisk.

Filsystemet monteres skrivebeskyttet i den isolerede Guestfish-maskine. Den nye fil publiceres med adgang for værtsbrugeren alene, efter værten har kontrolleret kildens revision igen. Vælg et nyt filnavn, hvis destinationen findes i forvejen. Ved ændret diskrevision hentes en ny revision med `recovery-disks`.

### Gendan en systemdisk som en ny VM

Vælg **Gendan som ny VM** ud for systemdisken i lagerpanelet. Handlingen kræver rettigheder til at oprette VM’er og gendanne backups. Angiv navn, vCPU, RAM, firmware og diskcontroller, og følg kopieringen i **Opgaver**. Hvis diskens identitet eller kapacitet er ændret siden søgningen, skal du søge igen. Ved en migrationsmarkør skal den identificerede ZFS-kilde være skrivebeskyttet, og du skal bekræfte den i formularen.

Du kan også køre `bbhyper-compute recovery-import` som root på den vært, hvor disken blev fundet. Vælg et nyt UUID med `uuidgen`, og gem det sammen med kommandoen. Brug samme UUID og indstillinger ved et afbrudt forsøg. Sæt firmware og diskcontroller til de værdier, gæsten tidligere brugte.

```bash
sudo bbhyper-compute recovery-import --source-vm "$TIDLIGERE_VM_ID" \
  --id "$NYT_VM_ID" --name "Gendannet VM" --vcpus 2 --ram 2048 \
  --firmware bios --disk-bus sata
```

Tilføj `--pool-guid` og `--volume-guid` med de to id’er fra `recovery-disks`, hvis du har valgt et OpenZFS-volumen. Ved en migrationsmarkør skal du først identificere den rigtige kopi, importere kildepuljen skrivebeskyttet og tilføje `--confirm-migration-record`. BBHyper kopierer og sammenligner systemdiskens aktuelle indhold, før den registrerer den nye stoppede VM med netværket frakoblet. Datadiske, snapshothistorik og tidligere UEFI- eller TPM-tilstand kræver særskilt gendannelse.

### Indstil I/O-grænser for en systemdisk

Vælg en VM i **Inventar** som lager- eller superadministrator, og åbn **I/O-grænser for systemdisk**. Angiv, hvor mange byte og I/O-operationer gæsten må læse og skrive pr. sekund på sin lokale QCOW2-systemdisk. Brug værdien `0` for ubegrænset i det enkelte felt. QEMU håndhæver de valgte grænser på diskens blok-I/O. Ændringer på en kørende eller pauset VM verificeres direkte hos QEMU, og gemte grænser bliver anvendt, før gæsten kører ved næste opstart. Færdiggør en igangværende Ubuntu Autoinstall, før du indstiller grænserne.

API-klienter med `vms.disk.limits` kan kalde `POST /api/v1/hosts/{host}/vms/{vm}/disk-limits`. Send et nyt UUID i `id`, inventarets `configurationRevision` i `revision` og et `diskLimits`-objekt med `readBytesPerSecond`, `writeBytesPerSecond`, `readIops` og `writeIops`. Objektet erstatter de fire grænser samlet. Udeladte felter får værdien nul. Hvis et svar udebliver, kan det samme opgave-id sendes igen. Hvis opgaven kræver genoptagelse, bruges knappen i **Opgaver** eller `POST /api/v1/jobs/{id}/resume-disk-limits`.

### Se systemdiskens lagerforbrug

Vælg en VM i **Inventar**. **Systemdiskens kapacitet** viser den logiske størrelse i gæsten. **Optaget på værten** viser de fysisk allokerede blokke for den lokale QCOW2-fil inklusive metadata. Nye, endnu ikke oprettede diskfiler vises med nul optaget plads. Tynde diske optager plads på værten, efterhånden som gæsten skriver data.

Brug **Lager → Flyt disk** på systemdisken eller den enkelte datadisk for at flytte en administreret QCOW2-disk til et andet monteret lokalt lager. Mållageret viser ledig plads. Mens VM’en kører, kopierer QEMU den aktive disk og samler de sidste ændringer op, inden VM’en kort sættes på pause for at skifte til målet. Opgaven viser fra- og tillager og kan genoptages efter en afbrydelse. Du kan annullere liveflytningen, indtil værtens skift er registreret. For en disk med interne snapshots skal VM’en stoppes. En offlineflytning kopierer hele QCOW2-filen inklusive dens interne snapshots.

Systemdiske kan også flyttes mellem lokal QCOW2 og OpenZFS på samme vært. Ved offlineflytning mellem formater sammenligner QEMU det logiske diskindhold før skiftet. Ved liveflytning spejler QEMU disken i målets format. Diskens kapacitet skal være delelig med 16 KiB for et OpenZFS-volumen. Hvis disken har interne snapshots, ZFS-snapshots eller afhængige kloner, skal du vælge et lager med samme diskformat. En systemdisk, der er bundet af en OpenZFS-lagerpolitik, kan flyttes til en kompatibel OpenZFS-pulje.

Importerede systemdiske bevarer den oprindelige importkvittering, og værten knytter den til den nye placering ved opstart. Datadiske kan flyttes mellem monterede lokale QCOW2-lagre.

Ved flytning mellem kompatible QCOW2-lagre følger gyldige ændringskort med. Ved liveflytning overfører QEMU kortene under skiftet til måldisken. Næste backup kan genbruge det tidligere gendannelsespunkt i samme repository, når værten kan validere både diskens oprindelse og dens ændringskort. Hvis en af kontrollerne fejler, læses den pågældende disk fuldt. Et tvunget stop kan fjerne eller gøre kortene ugyldige, før QEMU har gemt dem.

Når du udvider en QCOW2-disk, fjerner BBHyper sine egne ugyldige ændringskort på den valgte disk. Gyldige kort bevares. Næste backup læser den udvidede disk fuldt, når dens størrelse afviger fra det tidligere gendannelsespunkt. Hvis et ugyldigt kort fra et andet backupværktøj spærrer udvidelsen, skal du håndtere kortet i det værktøj, der oprettede det.

Før første opstart måler BBHyper, hvor meget plads det tomme image kræver, og sammenligner med pladsen til den almindelige bruger på det valgte filsystem. Hvis pladsen er for lille, afviser værten handlingen, og **Opgaver** viser årsagen. Efter frigivelse af plads kan du starte den gemte VM igen.

Når værten starter VM-processen, prøver BBHyper filsystemets evne til at frigive allokerede blokke i en midlertidig fil. Når lageret består prøven, kan gæsten sende TRIM eller discard gennem den virtuelle disk. Gæsten skal selv sende anmodningen, eksempelvis via `fstrim` på et Linux-filsystem. Inventarets `diskAllocatedBytes` viser det målte forbrug for den lokale fil, og `systemDiskDiscard` viser, om den kørende VM rapporterer funktionen aktiveret. [QEMUs diskindstillinger](https://www.qemu.org/docs/master/system/invocation.html)

### Replikér en OpenZFS-systemdisk lokalt

Åbn **VM → Lager → Lokal replikering** som lager-, datacenter-, klynge- eller superadministrator. Vælg en anden skrivbar OpenZFS-pulje på samme vært, og klik **Replikér systemdisk**. Første overførsel er fuld. Ved næste kørsel vælger BBHyper det senest bekræftede fælles snapshot for samme VM og målpulje. Lagerfanen viser opgavestatus, tidspunktet for kildens snapshot og antal sendte bytes.

Hvis forbindelsen til panelet afbrydes, kan du sende den samme opgave igen. Brug **Genoptag** ved en opgave, der afventer bekræftelse. Hvis den fælles base er gået tabt, kan du vælge **Start en ny fuld replika**. Det opretter et separat volumen til den nye kopi.

Vælg **Planlæg replikering** og angiv målpulje, interval og RPO-mål i minutter. En ny aktiv plan kan køre med det samme. Panelet viser det næste planlagte tidspunkt, det senest bekræftede kildesnapshot og **Faktisk RPO**, som er snapshotalderen målt på managementserveren. Bekræftede manuelle kørsler til samme pulje tæller med. Panelet markerer, når snapshotalderen overstiger RPO-målet.

Under **Redigér plan** kan du fjerne markeringen i **Aktiv plan**. En køet opgave bliver afvist ved opstart, hvis planen er sat på pause i mellemtiden. Ved manglende kontakt venter planen på opdateret inventar. Hvis ejeren mister replikeringsrettigheden, sættes planen på pause, og en administrator med adgang kan aktivere den igen.

En lokal administrator kan også køre replikeringen fra værtskonsollen. BBHyper tager et blokniveau-snapshot, som svarer til diskens tilstand ved et pludseligt stop. Replikaen modtager hvert punkt i et separat, skrivebeskyttet volumen.

```bash
sudo /usr/lib/bbhyper/bbhyper-compute replicate-local-system-disk \
  --vm "$VM_ID" --replica "$REPLICA_ID" --operation "$OPERATION_ID" \
  --destination-pool "$DESTINATION_POOL_GUID"
```

Gem kvitteringen. Brug det samme replika-id og et nyt opgave-id ved næste overførsel. Brug `operationId`, `volumeGuid` og `snapshotGuid` fra den seneste bekræftede kvittering som fælles base.

```bash
sudo /usr/lib/bbhyper/bbhyper-compute replicate-local-system-disk \
  --vm "$VM_ID" --replica "$REPLICA_ID" --operation "$NEXT_OPERATION_ID" \
  --destination-pool "$DESTINATION_POOL_GUID" \
  --base-operation "$BASE_OPERATION_ID" --base-volume "$BASE_VOLUME_GUID" \
  --base-snapshot "$BASE_SNAPSHOT_GUID"
```

En inkrementel overførsel sender blokkene, som OpenZFS har registreret som ændrede siden det fælles snapshot. Kvitteringen angiver tidspunktet for kildens snapshot og antallet af sendte bytes. Efter en afbrydelse kan du gentage den samme kommando med samme opgave-id. Et allerede bekræftet punkt returneres med `reused`. Hvis det fælles snapshot mangler eller destinationen har et nyere punkt, afviser BBHyper overførslen. Brug den senest bekræftede kvittering for den valgte replika. En ny fuld overførsel kræver et nyt replika-id. [OpenZFS send](https://openzfs.github.io/openzfs-docs/man/master/8/zfs-send.8.html), [OpenZFS receive](https://openzfs.github.io/openzfs-docs/man/master/8/zfs-receive.8.html)

### Replikér lokale QCOW2-diske

Luk VM'en ned. Åbn **VM → Lager → Lokal replikering**, vælg et monteret, skrivbart mållager på et andet filsystem end VM'ens diske, og klik **Replikér VM-diske**. Følg opgaven i lagerfanen eller i **Opgaver**. Opgavedetaljerne viser antal diske kopieret fuldt og inkrementelt, replika-id og manifestets SHA-256. Hvis panelet mister svaret, brug **Send samme opgave igen**. Vælg **Start en ny fuld replika**, når du vil begynde en ny historik på samme lager.

På en understøttet kørende VM viser lagerfanen **Replikér under drift**. Værten kontrollerer de faktiske disktilslutninger, før den starter kopieringen. Opgavedetaljerne viser, om punktet blev taget under drift.

Vælg **Planlæg replikering** i samme fane for at angive mållager, interval og RPO-mål. Med **Tillad replikering under drift** kan planen køre, når både værten og VM’ens diskopsætning understøtter det. Ellers afventer planen, at værten bekræfter en stoppet VM. Planen viser alderen på det senest bekræftede replikapunkt fra en manuel eller planlagt opgave til samme mållager. Du kan sætte planen på pause i **Redigér plan**. En køet kørsel afvises, hvis planen er sat på pause, inden værtsopgaven er sendt.

Fra værtskonsollen kan en administrator bruge samme replika-id og et nyt opgave-id for hver generation. Hvis forbindelsen afbrydes, gentag med samme opgave-id for at få den oprindelige kvittering.

```bash
sudo /usr/lib/bbhyper/bbhyper-compute local-qcow2-replica sync \
  --vm "$VM_ID" --replica "$REPLICA_ID" --destination-store "$STORE_ID" \
  --operation "$OPERATION_ID"
```

Første kørsel aflæser hele systemdisken og datadiskene. Ved senere kørsler genbruger BBHyper uændrede blokke fra det seneste punkt. Hvis en disk har mistet sit ændringskort, læses den disk fuldt igen. Datadiske med interne snapshots kopieres som hele QCOW2-filer. Hver fuldført generation bliver liggende på mållageret. Kvitteringen angiver metoden pr. disk eller viser den fulde QCOW2-fil i manifestet. `chunkSourceBytes` tæller læste blokke for diskindekserne. `chunkWrittenBytes` tæller nye komprimerede blokke på målet.

Brug `points` til at finde generationens id og SHA-256 og `restore` til at eksportere en verificeret disk til en ny, absolut `.qcow2`-sti. Tilføj `--disk "$DATA_DISK_ID"` for en datadisk. Eksporten registrerer og starter ingen VM.

```bash
sudo /usr/lib/bbhyper/bbhyper-compute local-qcow2-replica points \
  --vm "$VM_ID" --replica "$REPLICA_ID" --destination-store "$STORE_ID"

sudo /usr/lib/bbhyper/bbhyper-compute local-qcow2-replica restore \
  --vm "$VM_ID" --replica "$REPLICA_ID" --destination-store "$STORE_ID" \
  --operation "$OPERATION_ID" --manifest-sha256 "$MANIFEST_SHA256" \
  --output "$NEW_QCOW2_PATH"
```

Fra værtskonsollen kan du bruge `sync-live` i stedet for `sync` på en kørende BIOS-VM. Systemdisken og alle datadiske skal være tilsluttede QCOW2-filer uden backingfiler eller interne snapshots. Virtuel TPM og UEFI kræver fortsat, at VM’en stoppes. QEMU tager et fælles diskpunkt, som svarer til disktilstanden ved et pludseligt stop. VM’en kan fortsætte med at skrive under kopieringen. Mållageret skal have plads til de midlertidige diskfiler og det nye replikapunkt under kopieringen.

Første livekørsel læser alle diskdata, og næste livekørsel kan genbruge uændrede blokke. Skal en enkelt disk læses fuldt igen, kan de øvrige stadig bruge deres ændringskort. Skift fra stoppet replikering til live kræver en fuld første livekørsel. [QEMU-dokumentation om ændringskort og backup](https://www.qemu.org/docs/master/interop/bitmaps.html)

### Overfør et QCOW2-replikapunkt til en anden vært

Brug en BBHyper-version med `local-qcow2-replica send` og `receive` på begge værter. Vælg et monteret, skrivbart datastore på målværten. Opret først replikapunktet på kilden, og læs punktets id og SHA-256 med `points`. Overfør det via SSH med en verificeret værtsnøgle og en administratorkonto, der kan køre modtagerkommandoen. Eksemplet køres i Bash på kilden efter konfiguration af SSH-værten `replica-target`.

```bash
set -o pipefail
point=(--vm "$VM_ID" --replica "$REPLICA_ID" --operation "$OPERATION_ID"
       --manifest-sha256 "$MANIFEST_SHA256")

sudo /usr/lib/bbhyper/bbhyper-compute local-qcow2-replica send \
  "${point[@]}" --destination-store "$SOURCE_REPLICA_STORE_ID" |
  ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes replica-target \
  sudo -n /usr/lib/bbhyper/bbhyper-compute local-qcow2-replica receive \
  "${point[@]}" --destination-store "$TARGET_STORE_ID"
```

For næste overførsel vælger du det nye punkts id og SHA-256. Tilføj `--base-operation "$BASE_OPERATION_ID" --base-manifest-sha256 "$BASE_MANIFEST_SHA256"` til arrayet `point` med værdierne fra det senest bekræftede fælles punkt. Begge værter kontrollerer basens identitet. Kilden sender indeksene, nye komprimerede blokke og eventuelle hele QCOW2-filer fra punktet. Målværten kontrollerer også de genbrugte blokke, før punktet bliver synligt.

Målværten svarer med punktets oprindelige tidspunkt, tidspunktet for bekræftelse og antallet af modtagne bytes. Ved afbrydelse kan du gentage med samme id og SHA-256. Hvis basen er væk, kan du gentage samme overførsel uden baseflag for at sende alle punktets data. På målværten kan du bruge `points` og `restore` til at vælge og eksportere en disk fra den bekræftede generation.

### Replikér mellem værter fra webpanelet

Åbn **VM → Lager → Replikering mellem værter**. Vælg et særskilt lager til kildepunktet, en anden BBHyper-vært og et mållager. **Replikér under drift** vises for en understøttet kørende QCOW2-VM. For en stoppet VM vælger du **Replikér til værten**. Handlingen kræver rettigheden `vms.storage.replicate.peer`, som følger med rollerne Superadministrator og Datacenteradministrator.

Opgaven gemmer det forseglede kildepunkt, før den starter overførslen. En ny kørsel bruger det senest bekræftede fælles punkt. Ved manglende base sender BBHyper hele det samme kildepunkt. Hvis forbindelsen afbrydes, kan **Genoptag** fortsætte med samme opgave-id og kildepunkt. Kvitteringen viser mål, tidspunkt, manifest og modtagne bytes. VM’ens lagerfane måler RPO fra det nyeste bekræftede kildepunkt for det valgte mållager.

Åbn **Planlagt replikering** i samme afsnit for at gemme interval og RPO-mål pr. VM, målvært og mållager. Aktivér livevalget for automatisk optagelse af en understøttet kørende QCOW2-VM. Planen venter på nedlukning, når VM’en kører og liveoptagelse er fravalgt eller utilgængelig. Den viser også ventestatus ved utilgængelige værter og lagre. Efter nedetid sættes én forfalden kørsel i kø, og næste tidspunkt beregnes ud fra den kørsel. RPO fortsætter med at ældes fra det senest bekræftede kildepunkt, også mens planen er sat på pause eller målet er utilgængeligt.

Pause stopper et planlagt job, der endnu ikke er begyndt at optage. Jobkøen kontrollerer også planen, før den godkender overførsel af et kildepunkt. En godkendt overførsel kan fuldføres med samme opgave-id. Hvis planejeren mister replikeringsrettigheden, sættes planen på pause ved næste forfald. En bruger med replikeringsrettigheden kan aktivere den igen og bliver derefter planejer.

Målværten skal kunne nå kildeagentens registrerede HTTPS-adresse. Management giver en fem minutter lang bevilling til at starte overførslen af ét punkt. Kilden kontrollerer målagentens certifikat og den særskilte adgangsnøgle. Begge værter bruger den eksisterende genstartsspærre, mens data overføres. SSH-registrerede værter med en ældre agentenhed skal have den opdaterede systemd-konfiguration for at annoncere denne kapabilitet.

Det samme forløb bruger `POST /api/v1/hosts/{id}/vms/{vm}/peer-replications` med `id`, `revision`, `sourceStoreId`, `destinationHostId`, `destinationStoreId` og eventuelt `live` og `newReplica`. `GET` på samme sti viser historikken. Med begge destinations-id’er som forespørgselsparametre medfølger seneste bekræftede punkt og observeret RPO. Genoptag med `POST /api/v1/jobs/{id}/resume-peer-replication`.

Hent planer med `GET /api/v1/hosts/{id}/vms/{vm}/peer-replication-plans`. Gem med `PUT` på samme sti efterfulgt af `/{destinationHostId}/{destinationStoreId}`. Angiv `sourceStoreId`, `enabled`, `intervalMinutes`, `rpoMinutes` og eventuelt `allowLive`. Ved redigering og pause skal `revision` matche den senest gemte plan.

### Kør en isoleret øvelse fra et replikapunkt

Åbn **Gendannelsescenter → Isolerede replikaøvelser**. Vælg et punkt, der er bekræftet af målværten, og klik **Start isoleret øvelse**. Tidsgrænsen dækker gæsteopstart og et eventuelt helbredstjek i gæsten. Opgaven viser resultatet, og gendannelsescenteret viser den seneste øvelse for hvert punkt. Hvis målværtens svar forsvinder, kan du sende samme øvelse igen med dens oprindelige opgave-id. En uafklaret øvelse kan genoptages fra opgavedetaljerne.

Adgang kræver `vms.recovery.exercise`, som følger med rollerne Superadministrator og Datacenteradministrator. Management læser målvært, lager og manifest fra den bekræftede replikaoverførsel. En vært behandler én køet eller uafklaret replikaøvelse ad gangen.

Hent punkter med `GET /api/v1/recovery/replica-points`. Start en øvelse med `POST /api/v1/recovery/replica-points/{point}/exercises` med `id`, `timeoutSeconds` og eventuelt `application` og `arguments`. Brug `POST /api/v1/jobs/{id}/resume-replica-exercise` til en uafklaret opgave.

#### Kør fra målværtens konsol

Kør kommandoen som administrator på målværten. Brug `pointId` og `manifestSha256` fra den bekræftede overførsel, og vælg et nyt øvelses-id med `CHECK_ID=$(cat /proc/sys/kernel/random/uuid)`. Gentag kommandoen med samme id og argumenter for at hente status eller det gemte resultat.

```bash
sudo /usr/lib/bbhyper/bbhyper-compute local-qcow2-replica check \
  --vm "$VM_ID" --replica "$REPLICA_ID" --destination-store "$STORE_ID" \
  --operation "$POINT_ID" --manifest-sha256 "$MANIFEST_SHA256" \
  --check-id "$CHECK_ID" --timeout 120
```

Jobbet gendanner diskkopier på mållageret og starter gæsten uden virtuelle netkort i et isoleret netværksnavnerum. Gæsten skal have QEMU-gæsteagenten installeret. Tilføj `--application` og et gentaget `--argument` for at køre et helbredstjek inde i gæsten. Diskenes midlertidige kopier fjernes efter øvelsen.

`actualRpoSeconds` måler punktets alder, da gendannelsen startede. `actualRtoSeconds` måler tiden fra gendannelsens start til bekræftet opstart og bestået helbredstjek, når et tjek er angivet. Et fejlet helbredstjek gemmer opstartsstatus og fejlkode uden at registrere gendannelsen som klar.

#### Kør flere gæster på et fælles isoleret øvelsesnet

Brug målværtens konsol, når flere replikerede gæster på samme vært skal kunne nå hinanden under en øvelse. Kør kommandoen som administrator med en ny øvelses-UUID og planen som JSON på standardinput. Gentag med samme id og samme JSON for at læse status eller den gemte rapport.

```bash
EXERCISE_ID=$(cat /proc/sys/kernel/random/uuid)
sudo /usr/lib/bbhyper/bbhyper-compute replica-network-exercise "$EXERCISE_ID" < exercise.json
```

`exercise.json` har en liste `vms` i opstartsrækkefølge. Angiv `vmId`, `replicaId`, `storeId`, `pointId` og `manifestSha256` fra den bekræftede overførsel samt `timeoutSeconds` for hver VM. Angiv også `segment` og den forventede `ipv4` med præfikslængde. Gæster på samme segment skal have hver sin IPv4-adresse i samme subnet. Angiv `dependsOn` som en liste over tidligere VM-id’er og eventuelt `application` og `arguments` til et helbredstjek i gæsten.

Gæsterne skal have QEMU-gæsteagenten installeret, så værten kan bekræfte deres adresse. Med `configureIpv4: true` indstiller BBHyper adressen gennem `ip` inde i den midlertidige Linux-gæst. Ellers skal gæstens gemte konfiguration give den forventede adresse. Segmenterne bruger lokale Unix-stik og har ingen uplinks til værtens netværk. En bestået gæst bliver kørende, så senere gæster kan kontrollere de tjenester, de afhænger af.

Rapporten viser RPO ud fra det ældste valgte punkt og RTO fra øvelsens start til den sidste bekræftede gæst, inklusive dens eventuelle helbredstjek. Det kræver, at alle bekræftede gæster stadig kører. BBHyper afslutter gæsterne og fjerner deres midlertidige diske efter øvelsen. Ved en afbrudt kørsel genbruger værten samme id og rydder de efterladte arbejdsfiler fra det id før næste forsøg.

### Afprøv en gendannelsesplan for flere VM’er

Åbn **Gendannelsescenter → Gendannelsesplaner → Ny gendannelsesplan**. Vælg primær og sekundær lokation og indtast målene for RPO og RTO. Tilføj VM’erne med deres målværter og mållagre. Justér rækkefølgen og vælg, hvilke tidligere VM’er en VM kræver. For hver VM kan du angive en tidsgrænse og et helbredstjek i gæsten.

Slå **Planlæg replikering** til på trinnet med lokationer og mål. Angiv intervallet i minutter, og vælg, om planen må replikere en kørende VM, når værten og diskene understøtter det. Vælg kildelager for hver VM. Brug **Tilføj VM uden replikapunkt** for at vælge kildens VM, målvært og mållager, før den første replika findes. Planens oversigt viser næste forsøg, seneste bekræftede punkt, alder i forhold til planens RPO-mål og den seneste replikeringsopgave. En øvelse kan begynde, når hvert valgt lager har et bekræftet punkt.

Gendannelsesplanen kan overtage en pauseret replikeringsplan for samme VM og mållager. Hvis en aktiv selvstændig plan eller en anden gendannelsesplan allerede styrer målet, viser guiden konflikten ved gemning. Under **VM → Lager** vises ejeren af administrerede replikeringsplaner. Slå **Planlæg replikering** fra, eller fjern VM’en, for at sætte de berørte replikeringsplaner på pause. Bekræftede replikapunkter forbliver tilgængelige. Ændringer af automatisk replikering kræver `vms.storage.replicate.peer`.

Slå **Brug isoleret øvelsesnet** til på trinnet med VM’er. Vælg målvært og mållager for hver VM, og udfyld segment og IPv4-adresse med præfikslængde. Ved flere målværter skal værtsagenten på hver af dem understøtte øvelser på tværs af værter. Gæster på samme segment skal have unikke IPv4-adresser i samme subnet. **Indstil adressen i Linux-gæsten** beder QEMU-gæsteagenten om at sætte adressen i testkopien. Uden dette valg bekræfter gæsteagenten adressen fra gæstens egen konfiguration.

Vælg **Afprøv planen isoleret** for at gemme planens aktuelle revision og det senest bekræftede replikapunkt for hver VM. Senere ændringer i planen og nye replikapunkter bruges først i næste øvelse. På øvelsesnettet kan en afhængig gæst kontakte en tjeneste, der er bekræftet klar på samme segment. På tværs af værter går trafikken gennem de godkendte værtsforbindelser. Øvelsessegmenterne har ingen uplinks. Opgaven reserverer alle målværter og viser dem i øvelseshistorikken. Ved tab af en værtsforbindelse stoppes øvelsen. **Genoptag øvelse** kører igen med de samme replikapunkter og det samme opgave-id. Planer uden øvelsesnet gendanner og afslutter hver testgæst uden netkort, før den næste starter. Fejl i en krævet VM får de afhængige testgæster til at blive sprunget over.

Planens målte RPO er alderen på det ældste valgte punkt ved øvelsens start. Ved fælles øvelsesnet måles RTO fra øvelsesjobbets start til den sidste bekræftede gæst, inklusive eventuelt helbredstjek. Management bruger sit eget ur til den fælles måling, når flere værter deltager. RTO vises for øvelser, hvor alle VM’er har bestået. Øvelsen gennemføres også, når det valgte replikapunkt overskrider målet for RPO. Øvelseshistorikken viser hvert trin, bekræftede øvelsesadresser og en genvej til opgaven.

Hent planer med `GET /api/v1/recovery/plans`, og gem med `PUT /api/v1/recovery/plans/{plan}` med `config` og den seneste `revision` ved redigering. Brug `replication` med `enabled`, `intervalMinutes` og eventuelt `allowLive` samt `sourceStoreId` for hver VM ved automatisk replikering. Hent replikeringsstatus med `GET /api/v1/recovery/plans/{plan}/replication`. Gem `exerciseNetwork` med `segment`, `ipv4` og eventuelt `configureIpv4` for hver VM, som skal bruge det fælles net. Brug `POST /api/v1/recovery/plans/{plan}/runs` med `id` og `revision` til at starte øvelsen. Hent historik med `GET` på samme sti og trin med `GET /api/v1/recovery/plan-runs/{run}`. En kørsel med øvelsesnet viser `networkJobId` til den fælles testopgave. Adgang kræver `vms.recovery.exercise`.

### Slet en virtuel maskine

Åbn en stoppet VM i **Inventar**, og vælg **Slet VM**. Vælg, om systemdisken skal bevares, og skriv VM’ens nøjagtige navn. Anmodningen gælder den viste konfigurationsrevision. Infrastrukturoperatører kan bevare systemdisken. Superadministratorer kan desuden vælge permanent sletning af systemdisken og den lokale VM-tilstand.

Når opgaven er gennemført, forsvinder VM’en fra inventaret. **Opgaver** viser diskens status og stien på værten, hvis disken er bevaret. VM’ens UUID kan derefter ikke genbruges. Bekræftelsen afslutter også en eventuel afventende installation. Et midlertidigt katalogmedie kan blive ryddet, når alle VM’er og jobs har frigivet det. Permanente, manuelt tilføjede og fastgjorte medier bevares.

API-klienter med `vms.delete` kan bruge `DELETE /api/v1/vms/{vm}` eller `DELETE /api/v1/hosts/{host}/vms/{vm}`. Send et nyt UUID i `id`, konfigurationsrevisionen i `revision`, det nøjagtige navn i `confirmName` og `keep` eller `delete` i `diskPolicy`. `delete` kræver tilladelsen `vms.delete.disk`. Ved HTTP 202 peger `Location` på opgaven. Et identisk kald med samme `id` returnerer den eksisterende opgave.

Hvis **Opgaver** viser, at sletningen kræver genoptagelse, bruges **Genoptag sletning** eller `POST /api/v1/jobs/{id}/resume-deletion`. Jobbet udføres med den oprindelige revision og det oprindelige diskvalg. HTTP-kald med ændringer kræver samme origin og sessionens CSRF-token.

## Tilslut værten til et eksisterende quorum

En klyngeadministrator kan levere en privat tilslutningsfil til en BBHyper-vært, hvis etcd-klyngen allerede er klargjort. Filen indeholder klyngens BBHyper- og etcd-id, værtens agent-id, HTTPS-adresser til quorum, klyngens CA og værtens individuelle klientcertifikat og nøgle. Feltet Common Name i klientcertifikatet skal være værtens agent-id. Værdierne for `certificates`, `clientCertificate` og `clientKey` er base64-kodede PEM-filer.

Kør som root på den vært, hvis agent-id står i tilslutningsfilen.

```sh
bbhyper-compute vm-ownership-enroll < /root/bbhyper-ownership-enrollment.json
```

Kommandoen kontrollerer det forventede etcd-id gennem mTLS og læser gennem quorum før publicering. Den udskifter den private konfiguration som én generation. En gentaget kommando kan opdatere certifikater og adresser for samme klynge. En ændring til et andet klynge-id afvises.

## Læs quorumstatus

Åbn **Infrastruktur → Klyngequorum**, og vælg, hvilken vært der skal læse quorumet. Visningen viser klynge-id, antal stemmeberettigede medlemmer, nødvendig majoritet og den leder, værten har kunnet bekræfte. Medlemstabellen viser desuden medlemmer uden stemmeret og direkte kontakt fra den valgte vært. En tidlig opstart eller et lederskifte kan betyde, at lederen først bliver synlig ved en senere aflæsning.

Værten verificerer quorum via mTLS med identiteten fra den private tilslutningsfil. Direkte kontakt måles på de klientadresser, som værten er tilmeldt med. **Ukendt** betyder, at den valgte vært ikke kunne bekræfte direkte kontakt til det pågældende medlem i aflæsningen. Hvis quorum ikke kan bekræftes, skjules medlemslisten og lederen, indtil en ny aflæsning lykkes. En opdateret standalone-vært viser, at quorumtilslutning mangler.

API-klienter med `inventory.read` kan bruge `GET /api/v1/hosts/{id}/quorum`. Management finder værten og medlemmers visningsnavne inden for den aktuelle organisation.

## Administrér quorumets stemmer

Brug **Infrastruktur → Klyngequorum** med rollen Cluster Administrator eller Super Administrator. Vælg en administrationsvært, der er tilsluttet samme quorum. Klyngen skal have autentificerede HTTPS-peerforbindelser, aktiv rollebaseret adgangskontrol i etcd og en fungerende majoritet.

Administrationsværten bruger et separat klientcertifikat og en privat nøgle fra `/etc/bbhyper/quorum-admin`. Brug samme filstruktur som `/etc/bbhyper/ownership` med `quorum.json`, `ca.pem`, `client.pem` og `client-key.pem`. Angiv samme BBHyper- og etcd-klynge-id som i værtens tilslutningsfil. Registrér klientadresser for alle stemmeberettigede medlemmer, så agenten kan finde den aktive leder. Beskyt mappen med 0700 og filerne med 0600. De private nøgler bruges på administrationsværten.

Vælg **Tilføj medlem uden stemmeret**, **Giv stemmeret** eller **Fjern medlem**. En fjernelse kræver bekræftelse og efterlader mindst tre stemmer, hvis medlemmet havde stemmeret. Følg opgaven og kvitteringen under **Opgaver**. Ved et mistet svar bruger BBHyper samme opgave-id til at genfinde resultatet i Raft. Hvis en reserveret ændring endnu ikke kan bekræftes, kan du godkende **Genoptag medlemsændring** i opgaven. En aktuel eller uafklaret medlemsopgave spærrer for en ny ændring i samme klynge.

API-klienter med `clusters.quorum.manage` kan bruge `POST /api/v1/hosts/{id}/quorum-membership`. Send et nyt UUID i `id`, klyngens UUID i `clusterId` og `add-learner`, `promote-learner` eller `remove` i `kind`. Brug `peerUrl` til tilføjelse og `memberId` til de øvrige handlinger. Send `confirmed: true` ved fjernelse. Genoptag en opgave, der kræver kontrol, med `POST /api/v1/jobs/{id}/resume-quorum-membership` og `confirmed: true`. Brug en session med samme origin og gyldigt CSRF-token ved begge kald.

På administrationsværten kan de samme ændringer udføres lokalt med `bbhyper-compute cluster-membership` som root.

```sh
bbhyper-compute cluster-membership list --cluster "$CLUSTER_UUID"
bbhyper-compute cluster-membership add-learner --cluster "$CLUSTER_UUID" \
  --operation "$ADD_UUID" --peer "https://quorum-node4.example.test:2380"
```

En tilføjet node starter som medlem uden stemmeret. [Klargør medlemmet fra Opgaver](#klargør-et-reserveret-medlem-fra-panelet), eller start det med den [lokale kommando](#klargør-en-nodes-quorumtjeneste). Brug medlems-id'et fra kvitteringen til næste trin. etcd afgør, hvornår noden har indhentet den aktive leder og er klar til at stemme.

```sh
bbhyper-compute cluster-membership promote-learner --cluster "$CLUSTER_UUID" \
  --operation "$PROMOTE_UUID" --member "$MEMBER_ID"
bbhyper-compute cluster-membership remove --cluster "$CLUSTER_UUID" \
  --operation "$REMOVE_UUID" --member "$OLD_MEMBER_ID" --confirm-remove
```

Fjernelse af en stemme kræver mindst tre tilbageværende stemmeberettigede medlemmer. Ved et afbrudt svar kan listen vise en ventende ændring. Genoptag den samme kommando med samme operations-id og mål. Klyngen gemmer en kvittering for den accepterede ændring.

## Klargør et reserveret medlem fra panelet

Åbn den afsluttede opgave **Tilføj medlem uden stemmeret**, vælg **Klargør quorum-medlem**, og vælg destinationsværten. Værten skal være registreret i BBHyper og have quorumprogrammet fra ISO’en eller den signerede offlinepakke. Vælg en dedikeret quorumvært som destination, hvis den kun skal levere en stemme til klyngen. Tildel medlemmet stemmeret i **Klyngequorum**, når klargøringsopgaven har bekræftet det og medlemmet har indhentet lederen.

Indtast destinationsværtens annoncerede HTTPS-klientadresse med port, og vælg **Dan certifikatanmodninger på værten**. Værten danner separate nøgler til peerforbindelser, klientserveren og sin læseidentitet. Hent JSON-filen med de tre offentlige anmodninger. Certifikatadministratoren skal kontrollere klynge-id, medlems-id, destinationsværtens node-id og begge annoncerede adresser inden signering.

Reservér destinationsværtens node-id som læsebruger i etcd. Giv den adgang til det relevante VM-ejerskabsområde, som beskrevet under [tilslutning til quorum](#tilslut-værten-til-et-eksisterende-quorum). Brug klyngens eksisterende peer- og klientautoritet til signeringen. Certifikatadministratoren kører kommandoen på den maskine, der har adgang til CA-nøglerne. Angiv quorumets numeriske etcd-id som decimal eller som hexadecimal med `0x` foran. Tilføj en `--endpoint` for hvert eksisterende klientendepunkt, som værten skal bruge.

```sh
bbhyper-compute quorum-node sign-certificates \
  --peer-ca "$PEER_CA_CERT" --peer-key "$PEER_CA_KEY" \
  --client-ca "$CLIENT_CA_CERT" --client-key "$CLIENT_CA_KEY" \
  --bind "$DESTINATION_IP" --etcd-cluster "$ETCD_CLUSTER_ID" \
  --endpoint "https://quorum-node1.example.test:2379" \
  --endpoint "https://quorum-node2.example.test:2379" \
  --endpoint "https://quorum-node3.example.test:2379" \
  < bbhyper-quorum-csr.json > bbhyper-quorum-certificates.json
```

Upload `bbhyper-quorum-certificates.json` som **Signerede quorumcertifikater (JSON)** og opret klargøringsopgaven. Værten matcher certifikaterne med de lokale nøgler og kontrollerer reservationen over mTLS. **Klar og bekræftet** betyder, at systemd-tjenesten svarede fra det forventede quorum med det reserverede medlems-id. Værten fjerner den midlertidige nøglekopi efter bekræftelsen. Ubrugte anmodninger har syv dages gyldighed. Efter et mistet svar kan du genoptage samme klargøringsopgave og beholde opgave-id'et.

API-klienter med `clusters.quorum.manage` sender `id`, `hostId` og `clientUrl` til `POST /api/v1/jobs/{medlemsopgave}/quorum-certificate-requests`. Genbrug samme `id` og adresse ved et afbrudt svar. Send et nyt opgave-id, `hostId` og den signerede fil som `bundle` til `POST /api/v1/jobs/{medlemsopgave}/provision-quorum-member`. Bevar alle cifre i `ownership.etcdClusterId`. `POST /api/v1/jobs/{klargøringsopgave}/resume-quorum-provision` genoptager en opgave, der kræver kontrol.

## Klargør en nodes quorumtjeneste

BBHypers ISO indeholder Debians `etcd-server`. Værten starter quorumtjenesten efter klargøring. Værter, der er opdateret fra et ældre image og mangler etcd, kan importere eksekverbaren fra en særskilt signeret offlinepakke. Brug den lokale procedure til en klynges første medlemmer eller til en reservation oprettet fra kommandolinjen.

Byg pakkesættet på en Debian 13 amd64-buildvært med den betroede private udgivelsesnøgle.

```sh
sudo bash packaging/build-node-dependencies.sh \
  /sti/til/bbhyper-release /sti/til/release-signing.pem ./quorum-dependencies \
  host-os/quorum.packages.list.chroot
sha256sum ./quorum-dependencies/node-dependencies.json
```

Kopiér pakkesættet til noden, og placér den offentlige udgivelsesnøgle i `/etc/bbhyper/update-keys`. Brug det godkendte manifest-id fra buildværten. Importen kontrollerer signatur og pakkens bytes og installerer kun etcd-eksekverbaren til BBHypers quorumtjeneste.

```sh
sudo bbhyper-compute quorum-node import-runtime \
  --bundle /mnt/quorum-dependencies --manifest "$QUORUM_MANIFEST_SHA256"
```

Opret en privat JSON-fil med `clusterId`, `nodeId`, `state`, `bindAddress`, `peerUrl`, `clientUrl`, `peerTls` og `clientTls`. Brug værtens agent-id som `nodeId`, en lokal managementadresse som `bindAddress` og to forskellige porte til de annoncerede HTTPS-adresser, for eksempel 2380 til peers og 2379 til klienter. TLS-felterne indeholder `ca`, `certificate` og `key` som base64-kodede PEM-filer. Peer-certifikatet skal både kunne fungere som TLS-klient og -server. Begge servercertifikater skal matche det annoncerede navn eller IP.

- På et nyt quorum bruges `state: new` og samme `initialPeers` på alle de oprindelige noder. Hvert element har `name` (nodens agent-id) og `url` (nodens peeradresse). Start normalt med mindst tre stemmeberettigede medlemmer til HA. Brug en dedikeret klient-CA og begræns klientforbindelserne til bootstrap-administratoren, indtil etcd-rollerne er aktiveret.
- På et eksisterende quorum bruges `state: existing` efter `vm-ownership-enroll` og administratorens `cluster-membership add-learner`. Nodens `peerUrl` skal matche den reserverede adresse. Tjenesten bruger den aktuelle medlemsliste fra det godkendte quorum.

Kør på den pågældende node som root. Kommandoen kan gentages med samme konfiguration, for eksempel efter en afbrudt klargøring. systemd starter medlemmet med privat dataområde, en separat bruger og mTLS til både peers og klienter.

```sh
bbhyper-compute quorum-node configure < /root/bbhyper-quorum-node.json
systemctl status bbh-quorum.service
```

Kontrollér derefter medlemslisten på administrationsværten. Fortsæt med `promote-learner`, når det nye medlem er oppe og har indhentet lederen.

## Manuel overtagelse med Redfish-fencing

Udviklingsgrenen har en lokal gendannelseskommando til klyngebeskyttede VM’er. Brug den på destinationsværten, når dens quorumforbindelse og adgang til VM’ens diske er verificeret. En overtagelse kan afbryde alle gæster på kildeværten.

Destinationen skal have sin klynges private mTLS-konfiguration i `/etc/bbhyper/ownership`. Registrér kildeværtens Redfish-system under `/etc/bbhyper/fencing` med disse tre filer, hvor `NODE-ID` er kildeværtens BBHyper-node-id.

- `NODE-ID.json` med felterne `clusterId`, `origin` (HTTPS-adressen til den betroede BMC), `systemPath` (den registrerede Redfish-systemsti), `systemUuid` (den verificerede fysiske maskines UUID) og `username`.
- `NODE-ID-ca.pem` med det certifikat, som destinationen skal stole på for denne BMC.
- `NODE-ID-password` med adgangskoden til den afgrænsede Redfish-konto.

Mapperne skal være ejet af root med tilladelse 0700. Brug en konto med adgang til systemstatus og tvungen slukning af netop kildeværten. Filerne skal være ejet af root med tilladelse 0600. Kildens registrerede Redfish-system skal rapportere `SystemType: Physical` og `PowerRestorePolicy: AlwaysOff`. Kontrollér systemets UUID mod kildeværtens fysiske inventar.

```sh
bbhyper-compute vm-ownership-handoff \
  --cluster CLUSTER-UUID --vm VM-UUID --handoff HANDOFF-UUID \
  --previous-node NODE-UUID --previous-boot BOOT-UUID \
  --previous-generation GENERATION --confirm-power-off
```

Kommandoen læser destinationens agent-id og aktuelle Linux-boot-id. Den reserverer overdragelsen i etcd, kontrollerer kildens registrerede identitet og kontrollerer quorum igen før en eventuel slukning. Først efter to aflæsninger af `PowerState: Off` kan etcd godkende den nye ejerskabsgeneration. Brug samme overdragelses-id og identiske kildeoplysninger ved genforsøg. Kommandoens resultat er den nye ejerskabspost.

### Start den overtagne VM

Gem VM’ens oprindelige definition fra `/etc/bbhyper/vms/VM-UUID.json` og dens revision fra `bbhyper-compute definition-revision VM-UUID`, mens kilden er tilgængelig. Bevar definitionens ejerskabsoplysninger. Klargør den nøjagtige definition på destinationen. Brug et eksisterende lagerforløb, der gør VM’ens oprindelige skrivbare OpenZFS-volumen tilgængeligt på destinationen efter fencing. BBHyper kontrollerer pool-id, volumen-id, angivet VM-ejer og diskstørrelse før opstart.

Aktivering understøtter BIOS-gæster uden monteret installationsmedie. En tilknyttet portgruppe skal have samme identitet på destinationen. Kør aktiveringen på den Linux-opstart, der modtog overdragelsen.

```sh
bbhyper-compute vm-ownership-activate \
  --cluster CLUSTER-UUID --vm VM-UUID --handoff HANDOFF-UUID \
  --previous-revision SOURCE-DEFINITION-REVISION
```

Kommandoen bekræfter den afsluttede overdragelse i quorum, gemmer den nye ejerskabsgeneration i definitionen og starter VM’en gennem dens normale systemd-tjeneste. Tjenesten kontrollerer ejerskab igen ved opstart. Resultatets `state` er `running`, når QEMU og quorum begge har bekræftet resultatet. Gentag aktiveringen med samme værdier efter et afbrudt svar.

## Registrér værters heartbeat i quorum

Tilslut hver vært til quorum med dens eget klientcertifikat. Bevar værtens eksisterende læseadgang til VM-ejerskab og tildel en separat heartbeat-rolle. Rollen kan læse gruppens heartbeat-nøgler og opdatere nøglen med værtens eget node-id. Kør nedenstående med administrationsidentiteten på den etablerede etcd-klynge. [Rollebaseret adgang i etcd](https://etcd.io/docs/v3.6/op-guide/authentication/rbac/)

```sh
prefix="/bbhyper/v1/liveness/$CLUSTER_UUID/"
role="bbhyper-heartbeat-$NODE_UUID"
etcdctl role add "$role"
etcdctl role grant-permission "$role" --prefix=true read "$prefix"
etcdctl role grant-permission "$role" readwrite "$prefix$NODE_UUID"
etcdctl user grant-role "$NODE_UUID" "$role"
```

Kør derefter som root på den tilsluttede vært.

```sh
bbhyper-compute cluster-ha enable-heartbeat
bbhyper-compute cluster-ha host-presence "$NODE_UUID"
```

Den uprivilegerede systemd-tjeneste registrerer værtens aktuelle Linux-boot-id. En lease i etcd udløber, når heartbeat mangler. En aflæsning med `present: false` betyder, at quorum har bekræftet fraværet af en gyldig lease. Når adgangskontrollen eller quorum ikke kan bekræftes, returnerer kommandoen en fejl. Værtsstatus er et signal til HA. Fencing og VM-ejerskab kræver særskilte beviser.

Genstart `bbh-ha-heartbeat.service` efter rotation af værtens certifikat, så systemd indlæser de nye legitimationsoplysninger.

## Registrér en VM til HA

Gem VM’ens aktuelle, klyngebeskyttede definition fra kildeværten. Den skal beskrive den oprindelige OpenZFS-disk og den aktive ejer. Quorum kontrollerer kildens heartbeat for samme Linux-opstart, når en godkendelse gemmes. Medtag mindst én destinationsvært, og angiv dem i den ønskede rækkefølge.

En læser af politikken skal have etcd-læserettigheder under `/bbhyper/v1/ha-protection/CLUSTER-UUID/`. Selve godkendelsen bruger [administrationsværtens separate quorumidentitet](#administrér-quorumets-stemmer). Kør kommandoerne som root på en tilsluttet vært med den relevante rolle.

```sh
bbhyper-compute cluster-ha protection "$CLUSTER_UUID" "$VM_UUID"
bbhyper-compute cluster-ha protect --operation "$APPROVAL_UUID" \
  --expect-generation 0 --destination "$PRIMARY_DESTINATION_UUID" \
  --destination "$SECONDARY_DESTINATION_UUID" < /root/trusted-vm-definition.json
bbhyper-compute cluster-ha protections "$CLUSTER_UUID"
```

Generation 0 betyder, at VM’en endnu ikke har en politik. Brug generationen fra `protection`, når listen over destinationsværter eller VM-definitionen ændres. Status viser den godkendte kilde, definitionens revision, diskens identitet og de godkendte destinationer. `protections` viser de aktive godkendelser i klyngen.

Brug et nyt operations-id til at slå beskyttelsen fra. En igangværende ejerskabsoverdragelse skal afklares først.

```sh
bbhyper-compute cluster-ha unprotect --operation "$DISABLE_UUID" \
  --cluster "$CLUSTER_UUID" --vm "$VM_UUID" --expect-generation "$CURRENT_GENERATION"
```

Genbrug samme operations-id og parametre ved et afbrudt svar. Quorum gemmer en kvittering, så et genforsøg kan afklares efter senere ændringer.

## Se udfald for HA-beskyttede VM’er

Kør kommandoen som root på en tilsluttet vært. Værtens læseidentitet i quorum skal kunne læse de godkendte politikker, VM-ejerskab og værtsleases for klyngen. Managementserveren kan være offline under aflæsningen.

```sh
bbhyper-compute cluster-ha outages "$CLUSTER_UUID"
```

Resultatet viser quorumrevisionen og de godkendte VM’er, hvor kilden manglede en heartbeat, ejeren svarede til politikken, og der var ingen igangværende overdragelse. En kilde med en aktiv heartbeat efter genstart bliver udeladt. Hvert udfald viser godkendte destinationer med en aktiv heartbeat i godkendelsens rækkefølge. Listen kan være tom, hvis alle destinationer er utilgængelige. Feltet `pendingHandoffs` viser eksisterende HA-reservationer med handoff-id, den reserverede vært, kildens heartbeat-status og destinationens aktuelle boot-id, hvis den har en aktiv lease. Feltet `pendingActivations` viser tildelt skriveejerskab, hvor quorum endnu mangler bekræftelse på VM-opstarten. Utilgængeligt quorum giver en fejl. En overtagelse kræver særskilt bekræftelse af fencing, diskadgang, destinationens egnethed og skriveejerskab.

## Vælg en valideret destination

Giv de deltagende quorumidentiteter læseadgang til klyngens parathedsmeldinger. Giv hver destination skriveadgang til nøglerne under dens eget node-id. Eksemplet køres på den etablerede etcd-klynge med administrationsidentiteten.

```sh
prefix="/bbhyper/v1/ha-readiness/$CLUSTER_UUID/"
role="bbhyper-ha-readiness-$NODE_UUID"
etcdctl role add "$role"
etcdctl role grant-permission "$role" --prefix=true read "$prefix"
etcdctl role grant-permission "$role" --prefix=true readwrite "$prefix$NODE_UUID/"
etcdctl user grant-role "$NODE_UUID" "$role"
```

Kør nedenstående som root på en godkendt destination, hvor VM’ens originale definition allerede er klargjort.

```sh
bbhyper-compute cluster-ha report-readiness "$CLUSTER_UUID" "$VM_UUID"
bbhyper-compute cluster-ha placement "$CLUSTER_UUID" "$VM_UUID"
```

Parathedsmeldingen kræver QEMU, plads til VM’ens CPU- og RAM-behov ved kontrollen, en matchende netværkskonfiguration og det forventede skrivbare OpenZFS-volumen. Meldingen er bundet til den aktive politik og værtens aktuelle boot. Den udløber efter højst 30 sekunder. Ved udfald vælger kommandoen den første aktuelle kandidat efter rækkefølgen i politikken. Den returnerer et svar uden en destination, mens kilden stadig har heartbeat, eller hvis der ingen validerede kandidater er.

## Overtag en HA-beskyttet VM

Kør som root på en godkendt destinationsvært med den nøjagtige kilde-definition og kildens [Redfish-konfiguration](#manuel-overtagelse-med-redfish-fencing). Værtens quorumidentitet skal kunne læse klyngens HA-politikker og heartbeat-nøgler samt læse og opdatere den valgte VM’s ejerskabspost. En overtagelse kan afbryde alle gæster på kildeværten.

Giv hver destinationsværts eksisterende quorumrolle læse- og skriveadgang til værtens egen hændelsesjournal på etcd. Opret også denne tilladelse ved opgradering af en allerede konfigureret HA-klynge, før de opdaterede værter gennemfører overtagelser.

```sh
etcdctl role grant-permission "$DESTINATION_ROLE" --prefix=true readwrite \
  "/bbhyper/v1/ha-events/$CLUSTER_UUID/$NODE_UUID/"
```

Hvis VM’en har [QEMU Guest Agent](#tilslut-qemu-guest-agent) tilsluttet, skal destinationsrollen også have adgang til sin private kø til gæstetjek. BBHyper kontrollerer tilladelsen før parathedsmelding og fencing.

```sh
etcdctl role grant-permission "$DESTINATION_ROLE" --prefix=true readwrite \
  "/bbhyper/v1/ha-guest-checks/$CLUSTER_UUID/$NODE_UUID/"
```

```sh
bbhyper-compute cluster-ha recover --cluster "$CLUSTER_UUID" --vm "$VM_UUID" \
    --approval "$HA_APPROVAL_UUID" --handoff "$HANDOFF_UUID" --confirm-power-off
```

Brug `--require-placement` for at kræve den aktuelle destination fra quorum. Quorum kontrollerer valget ved reservationen og kræver en frisk melding fra den valgte boot, før Redfish må sende en slukkommando. Opdatér meldingen med `report-readiness` ved genforsøg efter udløb. Brug politikkens `operationId` som `--approval` og et vedvarende, særskilt id til `--handoff`. Quorum kontrollerer den aktive politik, fravær af heartbeat fra kilden og en aktiv lease for destinationens aktuelle boot. Hvis en af betingelserne ændres, stopper operationen ved den gældende ejerskabspost. Så længe kildeværten stadig står som diskejer i quorum, kan samme destinationsvært genoptage reservationen med de samme parametre efter en genstart. Quorum kontrollerer den nye boot-lease og kræver en ny bekræftelse fra Redfish. Efter ejerskiftet kan kvitteringen kun bruges fra den boot, der modtog ejerskabet.

Destinationen kontrollerer volumenets identitet, størrelse og skrivebeskyttelse før fencing. Efter bekræftet isolering og ejerskifte forsøger den at åbne det oprindelige OpenZFS-volumen til skrivning. Hvis adgangen ændres under overtagelsen, bliver VM’en stående, og den bekræftede overdragelse bevares til et genforsøg.

Aktivér automatiske genforsøg på destinationsværten med `bbhyper-compute cluster-ha enable-activation`. Timeren bruger værtens quorumidentitet og læser de aktive politikker, hvor værten er godkendt som destination. Den kan genoptage VM-opstart fra samme boot efter bekræftet ejerskifte. Kør `bbhyper-compute cluster-ha resume-activations` for at gennemføre et tjek med det samme. Når QEMU har meldt VM’en kørende, gemmer quorum startbekræftelsen sammen med HA-hændelsen eller det ventende gæstetjek. Senere genforsøg respekterer en bevidst nedlukning.

Se overtagelsen i webpanelets alarmer. Hændelsen viser VM, kildevært, destinationsvært og tidspunktet, hvor QEMU meldte VM’en kørende. Med gæsteagenten tilsluttet gemmer quorum et ventende tjek sammen med opstartsbekræftelsen. Destinationsagenten kontrollerer den samme systemd-opstart i op til to minutter og registrerer, om gæsteagenten svarer. Udløber tjekket, eller skifter VM’en opstart eller ejer, registreres en advarsel.

Destinationsagenten kan gennemføre tjekket, mens management er offline. Management indhenter gemte hændelser fra den tilsluttede destination efter et udfald. Ved kvittering flyttes hændelsen til historikken. Aktive notifikationskanaler får én levering pr. registreret hændelse.


## Aktivér automatisk HA-failover

Konfigurér heartbeat og adgang til parathedsmeldinger på de godkendte destinationsværter. Klargør den oprindelige VM-definition, den forventede OpenZFS-disk og den betroede Redfish-konfiguration for kilden på hver destination. Registrér eller opdatér VM’ens politik med et separat operations-id og den aktuelle politikgeneration.

```sh
bbhyper-compute cluster-ha protect --operation "$APPROVAL_UUID" \
  --expect-generation "$CURRENT_GENERATION" --destination "$DESTINATION_UUID" \
  --authorize-automatic-fencing < /root/trusted-vm-definition.json
bbhyper-compute cluster-ha enable-failover
```

Kør `enable-failover` på hver godkendt destination, hvor arbejdsprocessen skal køre. Brug samme quorumrettighed til hændelsesjournalen som ved [godkendt overtagelse](#overtag-en-ha-beskyttet-vm). Godkendelsen omfatter tvungen slukning af kildeværten og kan afbryde alle dens gæster. Timeren bruger de lokale quorum- og Redfish-forbindelser. Managementserveren kan være offline.

Ved et registreret udfald kontrollerer værterne parathed, og quorum reserverer den valgte destination. Hvis den reserverede vært forsvinder før ejerskiftet, kan en anden valideret destination få reservationen ved en ny quorumafgørelse. Redfish bekræfter altid isoleringen, før ejerskabet skifter. Destinationen starter VM’en gennem dens lokale systemd-tjeneste og gemmer opstartsbekræftelsen i quorum.

Kør `bbhyper-compute cluster-ha run-failover` for at gennemføre én arbejdsgang med det samme. Hændelser fra timeren kan ses med `journalctl -u bbh-ha-failover.service`. Brug den nye ejers konfiguration ved en senere godkendelse af en ny HA-politik for samme VM.

## Kontrollér N+1- og N+2-kapacitet for HA

Brug en konfigurationsfil med `failures` sat til 1 eller 2 og en `hosts`-liste. Angiv hvert `nodeId` med `available.vcpus` og `available.memoryMiB`. Tallene er det kapacitetsbudget, der er afsat til HA-VM’er på værten efter værtsreserven og kapaciteten til gæster uden for politikken.

```sh
bbhyper-compute cluster-ha set-admission --cluster "$CLUSTER_UUID" \
  --operation "$OPERATION_UUID" --expect-generation 0 < /root/ha-admission.json
bbhyper-compute cluster-ha admission "$CLUSTER_UUID"
```

Kør kommandoerne som lokal quorumadministrator. Brug den aktuelle generation ved ændringer, og genbrug operations-id'et ved et afbrudt svar. BBHyper beregner, om hver VM kan blive på sin godkendte kilde eller få plads på en godkendt, tilbageværende destination under hvert udfald, politikken dækker. Resultatet viser antal afprøvede scenarier og eventuelle værtsudfald, der gør planen utilstrækkelig. Ældre HA-politikker kan godkendes igen med VM-definitionen for at registrere vCPU og RAM.

En ændring af kapacitetspolitikken eller en ny HA-godkendelse kræver, at den samlede godkendte plan stadig kan dækkes. Quorum serialiserer samtidige godkendelser. Opdater klyngens HA-processer før aktivering af politikken, så noderne bruger samme regler for reservation.

Ved en overtagelse regner quorum med allerede reserverede og flyttede HA-VM’er. En destination får kun en reservation, hvis VM’ens CPU og RAM kan være der, og øvrige berørte VM’er stadig kan få plads på godkendte, aktive værter. Det kan betyde, at en VM vælger sin anden prioritet. En manuel overtagelse følger samme kapacitetskontrol. Værten kontrollerer også sin aktuelle kapacitet som del af den almindelige overtagelse.

Når politikken er aktiveret, skal hver destinationsidentitet kunne læse ejerskabsposterne under `/bbhyper/v1/ownership/$CLUSTER_UUID/`. Den skal fortsat kun have skriveadgang til posterne for de VM’er, den må overtage. Giv klyngelæsning til destinationens eksisterende etcd-rolle som quorumadministrator.

```sh
etcdctl role grant-permission "$DESTINATION_ROLE" --prefix=true read "/bbhyper/v1/ownership/$CLUSTER_UUID/"
```

Tilføj `guestLimit` med `vcpus` og `memoryMiB` til værternes budgetter for at håndhæve reserven ved VM-opstart. Angiv den samlede kapacitet til BBHyper-gæster efter værtens systemreserve. `available` er den del af dette budget, som er afsat til HA. Hvis `guestLimit` er 8 vCPU og 8192 MiB, mens `available` er 2 vCPU og 2048 MiB, har almindelige gæster tilsammen 6 vCPU og 6144 MiB. Ældre budgetter uden `guestLimit` beholder kapacitetskontrollen ved HA-godkendelse og overtagelse.

Brug de samme læserettigheder til HA-politikker og ejerskab på alle værter, hvor `guestLimit` håndhæves. Værten tæller aktive, pauserede og allerede godkendte samtidige opstarter. Et afslag vises i **Opgaver**. En ny opstart kan gennemføres, når der er plads efter nedlukning af en gæst. Ved afbrudt quorumforbindelse afventer nye opstarter, at budgettet igen kan verificeres.

## Krypteret backup af platformmetadata

Opret en separat age-nøgle med `bbhyper-compute backup offsite-keygen --file /beskyttet/offline.age-key` på gendannelsesværten, og overfør den offentlige `age1…`-værdi til den vært, der skal sikkerhedskopieres. Kør følgende som root med en destinationsmappe på et beskyttet backupmedie. Gem JSON-kvitteringen og den private nøgle, så de kan nås efter tab af systemdisken. Brug kvitteringens SHA-256 fra en betroet kopi ved gendannelse.

```bash
bbhyper-compute metadata capture --output "$ARKIV" --recipient "$OFFENTLIG_MODTAGER" > "$KVITTERING"
```

Arkivet omfatter VM-konfigurationer, netværk, backup- og klyngekonfiguration, nodens certifikater og relevante nøgler. På en managementvært indeholder det også et logisk PostgreSQL-udtræk. Værtens VM-diske og ISO-filer bliver på deres eksisterende lager.

Planlæg platformbackup på den vært, hvor quorumadministratorens legitimationsoplysninger er registreret, for at medtage et snapshot af den aktive klyngetilstand. BBHyper henter snapshot fra klyngens aktuelle leder over den registrerede mTLS-forbindelse og verificerer etcd’s checksum. Hvis quorum eller lederskab ikke kan bekræftes, afbryder tjenesten den generation og prøver igen. Kvitteringen angiver `quorum` og `quorumBytes`, når arkivet indeholder et snapshot.

For et registreret lokalt backupmål kan du angive målets UUID. Opret et nyt generations-id med `uuidgen`, og brug samme id ved et afbrudt forsøg. Arkivet og kvitteringen bliver publiceret samlet i `platform-metadata/<generations-id>/` på backupmålet. De tæller med i målets konfigurerede kapacitet.

```bash
bbhyper-compute metadata capture --repository "$BACKUPMÅL_ID" --id "$GENERATION_ID" \
  --recipient "$OFFENTLIG_MODTAGER"
```

For daglig backup skal du vælge et registreret backupmål og aktivere timeren som root på den relevante vært. Timeren kører kl. 02.15 UTC med en spredning på op til fire minutter. Hvis en kørsel afbrydes eller målet er optaget, prøver tjenesten igen. En gentagelse samme UTC-dag genbruger den verificerede generation på samme mål med samme nøgle.

```bash
bbhyper-compute metadata schedule --repository "$BACKUPMÅL_ID" --recipient "$OFFENTLIG_MODTAGER"
systemctl list-timers bbh-platform-metadata.timer
journalctl -u bbh-platform-metadata.service
```

Sæt kommende kørsler på pause med `systemctl disable --now bbh-platform-metadata.timer`. Når et eksternt backupmål tilsluttes igen, bruger BBHyper den registrerede lageridentitet ved næste kørsel. Hvis værten har den tidligere standardtjeneste til lokal platformbackup, opgraderer `metadata schedule` tjenesten ved valg af det nye mål. En ændret tjenestefil kræver, at administratoren gennemgår sin lokale konfiguration.

Brug samme `--repository`-valg med UUID’et fra et registreret NFS- eller SMB-mål. BBHyper kontrollerer monteringen og lageridentiteten og publicerer den krypterede generation med dens kvittering i én fil med endelsen `.bbh-metadata`. Hent det krypterede arkiv på en gendannelsesvært, der har registreret samme mål. Brug generations-id og SHA-256 fra den oprindelige kvittering.

```bash
bbhyper-compute metadata fetch-mounted --repository "$NAS_ID" --id "$GENERATION_ID" \
  --sha256 "$SHA256" --output "$ARKIV"
```

Til ekstern backup over SSH kan du bruge UUID’et fra et [registreret SFTP-mål](#registrér-sftp-som-backupmål). Planlæg daglig kørsel med `metadata schedule --sftp` eller kør en enkelt backup med `metadata capture --sftp`. SFTP-målet modtager kun det krypterede arkiv og dets kvittering.

```bash
bbhyper-compute metadata schedule --sftp "$SFTP_ID" --recipient "$OFFENTLIG_MODTAGER"
bbhyper-compute metadata capture --sftp "$SFTP_ID" --id "$GENERATION_ID" \
  --recipient "$OFFENTLIG_MODTAGER"
```

Gem generations-id og SHA-256 fra den oprindelige kvittering et sted, du kan nå efter tab af værten. Registrér SFTP-målet på gendannelsesværten med den adgang, der skal bruges til gendannelse. Webpanelet behøver ikke at køre for at hente arkivet. Kommandoen verificerer checksum, inden den gemmer filen.

```bash
bbhyper-compute metadata fetch-sftp --sftp "$SFTP_ID" --id "$GENERATION_ID" \
  --sha256 "$SHA256" --output "$ARKIV"
```

Et registreret S3-mål kan bruges med `--s3`. BBHyper verificerer det krypterede arkiv på målet, inden kvitteringen publiceres. Hvis målet har S3 Object Lock, beskytter BBHyper de konkrete versioner af arkivet og kvitteringen med den registrerede opbevaringsperiode.

```bash
bbhyper-compute metadata schedule --s3 "$S3_ID" --recipient "$OFFENTLIG_MODTAGER"
bbhyper-compute metadata capture --s3 "$S3_ID" --id "$GENERATION_ID" \
  --recipient "$OFFENTLIG_MODTAGER"
bbhyper-compute metadata fetch-s3 --s3 "$S3_ID" --id "$GENERATION_ID" \
  --sha256 "$SHA256" --output "$ARKIV"
```

En [registreret BBHyper-backupnode](#aktivér-en-bbhyper-backupnode) kan modtage platformbackup over samme TLS-forbindelse og med samme eksporttoken som almindelige backups. Eksportens lagergrænse inkluderer metadata. Det krypterede arkiv og kvitteringen bliver publiceret som én generation. Gendannelsesværten kan [registrere eksporten fra CLI](#registrér-en-backupnode-uden-managementpanelet).

```bash
bbhyper-compute metadata schedule --backup-node "$NODE_EXPORT_ID" --recipient "$OFFENTLIG_MODTAGER"
bbhyper-compute metadata capture --backup-node "$NODE_EXPORT_ID" --id "$GENERATION_ID" \
  --recipient "$OFFENTLIG_MODTAGER"
bbhyper-compute metadata fetch-backup-node --backup-node "$NODE_EXPORT_ID" --id "$GENERATION_ID" \
  --sha256 "$SHA256" --output "$ARKIV"
```

Brug offline-nøglen og kvitteringens SHA-256 til at gennemlæse arkivet eller klargøre det i en ny, privat mappe. Staging gemmer nodefilerne under `node`, deres oprindelige ejere og rettigheder i `node-permissions.json`, et eventuelt PostgreSQL-udtræk i `management.pgcustom` og et eventuelt quorumsnapshot i `quorum.etcd.db`. Det gør det muligt at gennemgå lageridentiteter og konfiguration før ændringer på den nye vært. Test PostgreSQL-udtrækket i en tom database med `pg_restore --exit-on-error --single-transaction`. Brug destinationens særskilte databasenavn og forbindelsesindstillinger.

```bash
bbhyper-compute metadata verify --input "$ARKIV" --sha256 "$SHA256" --identity-file "$PRIVAT_NØGLE"
bbhyper-compute metadata stage --input "$ARKIV" --sha256 "$SHA256" \
  --identity-file "$PRIVAT_NØGLE" --output "$NY_GENDANNELSESMAPPE"
```

### Gendan ejerskabsdata efter tab af quorum

Gennemgå et autentificeret quorumsnapshot med arkivet, SHA-256-kvitteringen og den oprindelige nodes id. Rapporten viser det logiske klynge-id, kildens etcd-id og ejerskab ved snapshotrevisionen. Kommandoen kan læse arkivet offline og tager højde for slettede ejerskabsnøgler.

```bash
bbhyper-compute metadata recover-quorum --input "$ARKIV" --sha256 "$SHA256" \
    --identity-file /media/recovery/offline.age --source-node "$KILDENODE"
```

Klargør et nyt, separat quorum med frisk mTLS-tillid, samme logiske klynge-id og eget etcd-id. Brug den nye administratoradgang fra en tilsluttet værts aktuelle installation. Gentag kommandoen med `--apply --target-etcd-cluster "$NYT_ETCD_ID"`. ID’et er heltallet fra den nye tilslutningskonfiguration. Importen kræver tomt ejerskabsområde og gemmer arkivets oplysninger i det nye quorum med status `ownership-held`. Samme arkiv og kontrolsum kan bruges til at fortsætte efter en afbrydelse.

Spærringen omfatter de berørte VM’ers opstart samt klyngens overdragelser og nye ejerskaber. En ny etcd-identitet beskytter mod gamle quorumforbindelser. Du kan frigive opstart af en enkelt VM efter kontrol af dens oprindelige disk og tidligere diskbrugeres isolation. [Etcds gendannelsesvejledning](https://etcd.io/docs/v3.6/op-guide/recovery/)

#### Bekræft tidligere diskbrugeres isolation

Brug lagerets uafhængige adgangsinventar til at samle alle pensionerede værter, som kunne have skriveadgang, også værter der blev tilføjet efter snapshotdatoen. Gem et JSON-dokument i en root-ejet mappe med tilladelse 0700, og sæt filen til 0600. Angiv `version` som 1, `clusterId`, `archiveSha256`, `sourceEtcdClusterId` og `targetEtcdClusterId` fra importkvitteringen samt `storageIsolationReference` til den udførte lagerisolation. Listen `retiredWriters` angiver hvert tidligere `nodeId` og dets fysiske `systemUuid`.

Registrér en Redfish-konto med læseadgang for hver af de pensionerede værter under `/etc/bbhyper/fencing`. BBHyper sammenholder listen med de historiske ejerskaber og læser de fysiske systemers UUID, strømpolitik og slukket status to gange. BBHyper gemmer en kvittering, der er gyldig i fem minutter. Gentag en udløbet kontrol med et nyt opgave-id. Kør kontrollen på den erstatningsvært, der skal genregistrere og starte VM’en. Kvitteringen gælder for erstatningsværtens aktuelle opstart. [Registrér en Redfish-vært](#manuel-overtagelse-med-redfish-fencing)

```bash
bbhyper-compute metadata attest-quorum-isolation \
    --inventory /etc/bbhyper/fencing/recovery-writers.json --operation "$OPGAVE_ID"
```

#### Genregistrér en VM efter tab af hele quorum

Brug metadataarkivet fra VM’ens senest kendte ejer, dets betroede SHA-256 og den oprindelige disk. Brug isoleringskvitteringens opgave-id fra erstatningsværtens aktuelle opstart. Gennemgå først arkivet med lageret skrivebeskyttet.

```bash
bbhyper-compute metadata recover-vm --input "$VM_ARKIV" --sha256 "$VM_SHA256" \
    --identity-file "$PRIVAT_NØGLE" --vm "$VM_ID" --source-node "$KILDE_NODE_ID" \
    --isolation-receipt "$OPGAVE_ID"
```

Afskær de tidligere værter fra lageret som angivet i adgangsinventaret. Montér eller importér det verificerede lager skrivbart på erstatningsværten. Gentag kommandoen med `--source-stopped --apply`, mens isoleringskvitteringen er gyldig. BBHyper validerer den oprindelige disk og dens afhængigheder og gentager Redfish-kontrollen, før det nye quorum tildeler skriveejerskab for VM’en. VM’en registreres stoppet med automatisk opstart slået fra. Kontrollér dens tilslutninger, og start den manuelt.

Hvis registreringen blev afbrudt efter tildeling, kan du gentage den samme kommando på den samme opstart, også efter kvitteringens udløb. Nyt skriveejerskab kan kun bruges fra den validerede opstart og med den oprindelige disk. De øvrige VM’er, almindelige ejerskifter og automatisk overtagelse forbliver under klyngens gendannelsesspærring.

#### Genstart en erstatningsvært efter quorumgendannelse

Luk den gendannede VM ned. BBHyper kræver, at VM-tjenesten er stoppet eller afsluttet efter en opstartsfejl. Forbered et vedvarende genstartspunkt pr. gendannet VM, og gem hvert opgave-id før værtsgenstart. Kommandoen viser den forventede ændring uden `--apply`. Med `--apply` spærrer quorum for, at den aktuelle opstart kan starte VM’en igen.

```bash
bbhyper-compute metadata restart-recovered-vm --vm "$VM_ID" \
    --operation "$GENSTART_ID" --phase prepare --apply
```

Efter værtsgenstart skal lager og VM-definition stadig matche. Gentag isoleringskontrollen med et nyt opgave-id fra erstatningsværtens aktuelle opstart. Gennemgå derefter genoptagelsen, og tilføj `--apply`, når den er klar.

```bash
bbhyper-compute metadata attest-quorum-isolation \
    --inventory /etc/bbhyper/fencing/recovery-writers.json --operation "$NY_ISOLATION"
bbhyper-compute metadata restart-recovered-vm --vm "$VM_ID" \
    --operation "$GENSTART_ID" --phase resume --isolation-receipt "$NY_ISOLATION"
```

Ved genoptagelse kontrollerer BBHyper isolation og disk igen. Quorum bruger samme node med et nyt opstarts-id og næste ejerskabsgeneration. Gentag den anvendte genoptagelseskommando efter en afbrydelse, og start derefter VM’en manuelt. Hvis værten stadig er på den oprindelige opstart, og genstarten er aflyst, kan `--phase cancel --apply` med samme genstart-id genåbne det tidligere ejerskab. Efter et uplanlagt udfald uden genstartspunkt kan en anden erstatningsvært overtage VM’en med den seneste ejers arkiv.

#### Overtag en gendannet VM efter værtsudfald

Brug en anden erstatningsvært, som er tilmeldt det fungerende gendannelsesquorum. Find metadataarkivet fra VM’ens seneste ejer. Gem den oprindelige disk og den betroede SHA-256 for arkivet. Afskær den seneste ejer fra lageret, og kontrollér, at den forbliver slukket.

Lav en kopi af det uafhængige adgangsinventar. Tilføj `takeoverVm` med VM’ens UUID, og medtag den seneste ejer med node-id og fysisk Redfish-system-id i `retiredWriters`. Bevar alle tidligere diskbrugere og angiv referencen til den udførte lagerisolation. Kør en ny isoleringskontrol på erstatningsværten.

```bash
bbhyper-compute metadata attest-quorum-isolation \
    --inventory /etc/bbhyper/fencing/takeover-writers.json --operation "$NY_ISOLATION"
```

Kvitteringen viser den aktuelle ejer og ejerskabsrevision i quorum. BBHyper afviser den, hvis ejerskabet har ændret sig undervejs. Brug proceduren for genregistrering med `metadata recover-vm --isolation-receipt "$NY_ISOLATION"` og VM’ens nyeste arkiv fra den seneste ejer. Tilføj `--source-stopped --apply`, når lager og tilslutninger er klar. Quorum kontrollerer isoleringen igen og tildeler den næste ejerskabsgeneration. VM’en registreres stoppet til manuel opstart på erstatningsværten. Andre VM’er følger hver deres ejerskab og gendannelsesstatus.

#### Gennemgå VM’erne før normal drift

Åbn **Drift → Gendannelsescenter** med rettigheden `clusters.quorum.manage`. Vælg den værtsagent, der har quorumadministration for den gendannede klynge. Oversigten viser antallet af verificerede VM’er og status for hver VM, som organisationens inventar kender. Vælg **Kontrollér VM** for at køre kontrollen på den aktuelle skriveejer. Hvis kun optællingen viser VM’en, eller den aktuelle ejer endnu ikke er i inventaret, kan du fortsætte fra værtskonsollen. **Opdatér status** henter en ny rapport.

Fra konsollen bruges værten med den aktuelle skriveadgang til at registrere en kontrol af VM’ens definition, netværk og oprindelige skrivbare systemdisk. Kontrollen kan køres med gæsten i drift. Quorum gemmer værtens opstarts-id, ejerskabsrevisionen og tidspunktet for kontrollen.

```bash
bbhyper-compute metadata verify-recovered-vm --vm "$VM_ID"
bbhyper-compute metadata recovery-readiness --cluster "$KLYNGE_ID"
```

Rapporten viser alle VM’er fra quorumsnapshottet. `awaiting-recovery` betyder, at VM’en stadig mangler en gendannet ejer. `restart-held` viser et aktivt genstartspunkt, og `awaiting-verification` betyder, at den aktuelle ejer eller revision mangler sin kontrol. `verified` betyder, at quorum har en kvittering for den aktuelle ejer og revision. En ændring af ejerskabet kræver en ny kontrol. Kør kontrollen igen efter en lokal ændring af VM-definitionen. Gendannelsesspærringen gælder, indtil overgangen er bekræftet. Når alle VM’er i rapporten er verificeret, bruges en frisk isoleringskvittering for hele klyngen fra værten, der gennemfører overgangen. Brug inventaret uden `takeoverVm`, og medtag alle tidligere diskbrugere. Gem opgave-id’et til genoptagelse.

```bash
bbhyper-compute metadata attest-quorum-isolation \
    --inventory /etc/bbhyper/fencing/recovery-writers.json --operation "$NY_ISOLATION"
bbhyper-compute metadata finalize-quorum-recovery --cluster "$KLYNGE_ID" \
    --operation "$AFSLUTNING_ID" --isolation-receipt "$NY_ISOLATION"
```

Status `ready` viser, at gennemgangen er bestået. Gentag med `--apply` for at klargøre de almindelige ejerskabsregistre og frigive quorum. En kørende VM beholder sin aktuelle ejer og kan fortsætte under overgangen. Ved afbrydelse bruges samme afslutnings-id igen. Hent en frisk isoleringskvittering, hvis den gamle er udløbet. Status `finalized` betyder, at normal ejerskabsstyring er genoptaget. Genopret relevante HA-politikker særskilt og gennemgå fysisk afskæring, før værter fra den oprindelige klynge får adgang til lageret igen.

### Gendan management på en ny installation

Installér Alt-i-én på den nye systemdisk med samme BBHyper-version som arkivet eller en nyere version. Lad installationskontoen være uregistreret i panelet. Sørg for, at den mistede master er slukket. Brug arkivets betroede SHA-256, offline-nøglen og det oprindelige node-id.

```bash
bbhyper-compute metadata recover-management --input "$ARKIV" --sha256 "$SHA256" \
  --identity-file "$PRIVAT_NØGLE" --source-node "$KILDE_NODE_ID"
```

Når gennemgangen viser `ready`, gentag med `--apply --source-stopped`. BBHyper gendanner PostgreSQL, brugere, roller og værtsregistreringer med den oprindelige masternøgle og de tilhørende agentcertifikater. Den nye installations webadresse og HTTPS-konfiguration bevares. Den oprindelige tomme installationsdatabase bevares under navnet, som kvitteringen viser.

Under genaktiveringen holdes manager, web og lokal agent stoppet, også efter en afbrydelse eller genstart. Gentag kommandoen med samme arkiv ved en afbrudt gendannelse. Når panelet kommer op, kan du logge ind med din tidligere konto. Gamle sessioner er udløbet, og tidligere opgaver og driftsplaner kræver gennemgang. Midlertidige ISO-filer bevares, hvis de stod til automatisk oprydning i arkivet. En klynge med genoprettet quorum kræver særskilt verificering af ejerskab og fencing før VM-genaktivering.

### Genregistrér en lokal VM fra bevaret lager

Brug denne vej på en virtualiseringsvært efter geninstallation. Find VM-id og kildeværtens node-id i den betroede metadata. Importér den oprindelige OpenZFS-pulje ved dens GUID, eller montér det oprindelige lokale filsystem, så VM’ens bevarede tilstand er tilgængelig i BBHypers sædvanlige mappe under `/var/lib`. Start gennemgangen med lageret skrivebeskyttet.

Kommandoen læser VM-definitionen direkte fra det krypterede arkiv. For OpenZFS kontrollerer den volumenets GUID, størrelse, ejer og snapshot-GUID’er. For QCOW2 kontrollerer den identiteten af det oprindelige filsystem og den oprindelige fil, den virtuelle kapacitet og den interne snapshottabel. En nyere metadata-backup optager filidentiteten, når filsystemet leverer UUID og oprettelsestid. Ved flere Btrfs-subvolumener bruges også det oprindelige subvolumens id. Ved begge lagertyper kontrollerer kommandoen de datadiske og firmwarefiler, som definitionen kræver.

```bash
bbhyper-compute metadata recover-vm --input "$ARKIV" --sha256 "$SHA256" \
  --identity-file "$PRIVAT_NØGLE" --vm "$VM_ID" --source-node "$KILDE_NODE_ID"
```

Når den oprindelige vært er slukket og afskåret fra lageret, kan erstatningsværten importere puljen eller montere filsystemet skrivbart. Bekræft disk og netværkskonfiguration før registrering. Gentag kommandoen med `--apply --source-stopped`. BBHyper bruger samme VM-id og systemdisk og registrerer VM’en stoppet med automatisk opstart slået fra. Kontrollér tilslutningerne i inventaret, før du starter VM’en manuelt. Gentag samme kommando, hvis kvitteringen fra en tidligere registrering gik tabt.

En QCOW2-backup fra før arkivet gemte filidentiteter kan stadig bruges til at læse konfigurationen. Brug diskgenfinding og gendannelse som en ny VM, hvis du mangler en verificerbar identitet til den oprindelige disk. OpenZFS-volumener med en bevaret migrationsmarkør eller en klonafhængighed kræver særskilt gennemgang. Hvis den lokale EFI-, TPM- eller datadisktilstand er gået tabt, skal de krævede filer gendannes, før registreringen kan gennemføres.

For en klynge-VM tilslutter du først erstatningsværten til det fungerende quorum med dens eget node-id. Kør arkivgennemgangen uden `--apply`. Status `awaiting-fenced-handoff` betyder, at lageret er genkendt, og at quorum stadig bekræfter ejeren vist i `sourceOwnership`. Møder du en nyere ejer eller en igangværende overdragelse i quorum, skal den gennemgås og afsluttes før registrering.

Brug `sourceOwnership.vm.clusterId`, `owner.nodeId`, `owner.bootId` og `generation` fra gennemgangen ved den administrative overdragelse med `vm-ownership-handoff`. Gem handoffets UUID. Når overdragelsen har bekræftet fencing, gentager du `metadata recover-vm` med `--handoff <uuid> --apply --source-stopped`. BBHyper bekræfter overdragelsen i quorum for den aktuelle destinationsopstart, kontrollerer lager og portgrupper og gemmer VM'en med den nye ejer og automatisk opstart slået fra. Start den derefter via det almindelige VM-flow. Ved tab af hele quorum bruges proceduren for [genregistrering efter tab af quorum](#genregistrér-en-vm-efter-tab-af-hele-quorum).

## Lokal VM-backup og gendannelse

Værtskonsollen kan gemme en stoppet VM med én administreret systemdisk på et lokalt Linux-filsystem. Opret en privat mappe på den ønskede disk. Eksemplet bruger en allerede monteret disk under `/mnt/backupdisk`.

```bash
repo=/mnt/backupdisk/bbhyper
compute=/usr/lib/bbhyper/bbhyper-compute
sudo install -d -m 0700 "$repo"
sudo "$compute" backup init --repository "$repo"
sudo "$compute" list
sudo "$compute" backup create --repository "$repo" --vm-id "$source_vm_id"
sudo "$compute" backup list --repository "$repo"
```

Brug `manifest.id` og `sha256` fra den oprettede backup eller fra listen. Gem SHA-256 separat, hvis du vil kontrollere gendannelsespunktet mod en tidligere registreret værdi.

```bash
sudo "$compute" backup verify --repository "$repo" \
  --id "$point_id" --expect-manifest "$manifest_sha256"
sudo "$compute" backup restore --repository "$repo" \
  --id "$point_id" --expect-manifest "$manifest_sha256" --name "Gendannet VM"
```

Gendannelsen opretter en stoppet VM med nyt id, selvstændig QCOW2-disk og den oprindelige firmwaretilstand. Brug `--network-vlan` til at vælge en portgruppe på destinationen. Standardindstillingen er frakoblet netværk. Tilslut eventuelt installationsmedie på destinationen. Brug et fast `--id` ved backup og et nyt fast `--vm-id` ved restore, hvis arbejdet skal kunne gentages med samme id.

Brug `--network-adapter 1:203 --network-adapter 2:0` for at tilslutte det ekstra netkort i VIF #1 til VLAN 203 og lade VIF #2 være frakoblet. Angiv hvert ekstra netkort, hvis du bruger flaget. Se `manifest.definition.additionalNetworkAdapters` i gendannelsespunktet for de gemte placeringer. Uden flaget bevares de ekstra netkort som frakoblede.

Destinationen skal understøtte privat filadgang, låsning, synkronisering og atomisk omdøbning. Den skal have plads til en selvstændig kopi af VM-disken. Backup- og gendannelseskommandoerne kører lokalt på værten uden management.

Brug `restore-disk` til at gendanne systemdisken eller én datadisk. Angiv en ny `.qcow2`-fil i en eksisterende mappe på destinationslageret. Udelad `--disk-id` for systemdisken. Brug UUID’et fra `manifest.definition.dataDisks` i svaret fra `backup list` for en datadisk.

```bash
sudo "$compute" backup restore-disk --repository "$repo" \
  --id "$point_id" --expect-manifest "$manifest_sha256" \
  --target /mnt/restore/gendannet-systemdisk.qcow2
```

Kommandoen kontrollerer manifestet og diskens checksum. Den gemmer en selvstændig QCOW2-fil uden at registrere en VM. En eksisterende destinationsfil bevares, og resultatet kan senere bruges som kilde til `import-vm`. Ved fuld kontrol af alle filer i gendannelsespunktet bruges `backup verify`.

På værten med et registreret lokalt backuplager kan du angive lagerets UUID sammen med gendannelsespunktets SHA-256.

```bash
sudo "$compute" backup restore-disk --repository-id "$repository_id" \
  --id "$point_id" --expect-manifest "$manifest_sha256" --disk-id "$disk_id" \
  --target /mnt/restore/gendannet-datadisk.qcow2
```

I webpanelet åbner du et lokalt gendannelsespunkt under **Backup og gendannelse** og vælger **Gendan disk**. Vælg systemdisken eller en datadisk, vælg destinationen og tryk **Klargør QCOW2**. Standarddestinationen er værtens diskimport. En bruger med adgang til VM-oprettelse kan åbne diskimporten med vært og filnavn udfyldt.

Vælg et tilgængeligt lokalt lager, hvis kopien skal gemmes separat. Panelet viser ledig plads på hvert lager. Værten gemmer den verificerede QCOW2 under `.bbhyper-restored-disks` på det valgte lager og viser den fulde sti samt virtuel størrelse i opgaven. Værten kontrollerer lagerets identitet igen ved publicering. Hvis disken er frakoblet eller monteringen er udskiftet, viser opgaven en lagerfejl.

Fra et krypteret offsite-lager kan du også åbne **Gendan disk**. Angiv gendannelsespunktets id og backupmanifestets SHA-256. Systemdisken kan vælges direkte. Tryk **Kontrollér backup** for at se datadiskene i det bekræftede manifest. Gendannelsesværten henter og verificerer backupen igen med lagerets registrerede gendannelsesnøgle. Værten klargør den valgte QCOW2 og fjerner derefter den midlertidigt dekrypterede backup. Der skal være ledig plads på værten til det midlertidige arbejdsområde ud over pladsen på destinationen.

Vælg **Gennemse filer** og **Klargør filbrowser** på samme offsite-punkt for at hente en enkelt fil. Opgaven henter og verificerer den krypterede backup i værtens midlertidige arbejdsområde. Når den er klar, kan du vælge disk, filsystem og mappe og hente den ønskede fil. Den klargjorte kopi kan bruges i 45 minutter fra din konto. Værten rydder selv kopien op efter udløb. Downloadlinket gælder for den session, hvor du oprettede det.

Brug `filesystems`, `browse` og `restore-file` til at finde og hente en enkelt almindelig fil. Vælg `device` fra det første svar, og brug de viste fil- og mappenavne med deres nøjagtige stavning. Stierne i gæsten starter ved roden af det valgte filsystem.

```bash
sudo "$compute" backup filesystems --repository "$repo" --id "$point_id" \
  --expect-manifest "$manifest_sha256"
sudo "$compute" backup browse --repository "$repo" --id "$point_id" \
  --expect-manifest "$manifest_sha256" --device /dev/sda1 --path /documents
sudo "$compute" backup restore-file --repository "$repo" --id "$point_id" \
  --expect-manifest "$manifest_sha256" --device /dev/sda1 --path '/documents/report.pdf' \
  --target /mnt/restore/report.pdf
```

På værten med et registreret lokalt backuplager kan du bruge `--repository-id "$repository_id"` i stedet for `--repository "$repo"` i alle tre filkommandoer. Med lagerets UUID kræves `--expect-manifest` fra det valgte gendannelsespunkt. Værten kontrollerer lagerets registrerede identitet og manifestets SHA-256, før den læser gæstens filsystem.

I webpanelet åbner du **Backup og gendannelse**, vælger et lokalt backuplager og åbner et gendannelsespunkt. Vælg **Gennemse filer**, åbn et filsystem og gå til filen. Hvis punktet også indeholder datadiske, kan du vælge disk efter pladsnummer og størrelse under **Disk i backup**. Ved skift af disk starter filvisningen forfra på den nye disk. Første opslag kan tage længere tid, mens værten bygger læsemiljøet. **Klargør fil til download** læser filen skrivebeskyttet. Når filen er klar, er **Hent fil** tilgængelig i samme login-session i 30 minutter. Luk filvisningen for at beholde det valgte gendannelsespunkt. For et krypteret offsite-punkt bruges det eksisterende kopiforløb til et lokalt backuplager før filudtræk.

Kommandoerne bruger `guestfish` og `libguestfs-xfs` fra Debian 13. Pakkerne følger med nye BBHyper-ISO’er og nodeafhængigheder. På en ældre installation skal de bibliotekspakker, som værten mangler, installeres, før filkommandoerne kan bruges. Det første opslag bygger læsemiljøet i `/var/cache/bbhyper/guestfs` og kan tage længere tid. Værten returnerer filens længde og SHA-256 og gemmer resultatet privat med tilstand `0600`. Vælg en ny destinationssti i en eksisterende mappe. Brug `browse` til mapper. `restore-file` accepterer almindelige filer og afviser symbolske links og specialfiler.

### Montér en backupdisk skrivebeskyttet

Åbn **Backup og gendannelse**, vælg gendannelsespunkt og **Gennemse filer**. Vælg systemdisken eller den ønskede datadisk. Tryk **Montér skrivebeskyttet** ved filsystemet. Ved en krypteret ekstern kopi vælger du først **Klargør filbrowser**. Panelet viser stien, når filsystemet er klar. Åbn stien som root på den valgte vært.

Vælg **Afmontér backupdisk**, når du er færdig. Hver bruger kan have én aktiv montering pr. gendannelsespunkt på en vært. Åbn samme punkt igen for at se eller afslutte en aktiv montering. Værten lukker den automatisk 15 minutter efter, at filsystemet blev klar. Start og afmontering registreres i auditloggen.

Fra værtskonsollen lister du filsystemerne på den ønskede disk og vælger enheden fra svaret. Eksemplet viser systemdisken. Tilføj `--disk-id "$disk_id"` til begge kommandoer for at vælge en datadisk fra manifestet.

```bash
sudo "$compute" backup filesystems --repository-id "$repository_id" --id "$point_id" \
  --expect-manifest "$manifest_sha256"
sudo "$compute" backup mount-read-only --repository-id "$repository_id" --id "$point_id" \
  --expect-manifest "$manifest_sha256" --device /dev/sda1
```

Læs `mountpoint` fra svaret, og åbn stien som root fra en anden terminal. Afslut monteringen med Ctrl+C i den første terminal. BBHyper holder backup-punktet åbent imens, så lagerets oprydning respekterer den aktive læsning. Et blokbaseret backup-punkt bruger midlertidig plads på værten til rekonstruktion af diskens data.

På en ældre installation kræver monteringen Debian 13-pakken `guestmount` og en tilgængelig FUSE-enhed. For en krypteret ekstern kopi skal du først klargøre punktet i et lokalt repository. Vælg en almindelig diskenhed eller et logisk volumen fra filsystemlisten. [Debians guestmount-reference](https://manpages.debian.org/trixie/guestmount/guestmount.1.en.html)

### Afprøv gendannelsespunktet

Brug `restore-test` på en KVM-vært til at starte en midlertidig kopi fra gendannelsespunktet. Installér og aktivér QEMU Guest Agent i originalgæsten før backup. Tidsgrænsen dækker opstart og en eventuel applikationskontrol. Kopiering og kontrol af backupdata sker inden opstart.

```bash
sudo "$compute" backup restore-test --repository "$repo" --id "$point_id" \
  --expect-manifest "$manifest_sha256" --timeout 3m \
  --check-program /usr/local/bin/check-service --check-arg 'ready'
sudo "$compute" backup test-results --repository "$repo" --id "$point_id"
```

Testgæsten får nyt VM-id, ny MAC-adresse og et privat netværk uden forbindelse til værten eller produktionsnettet. En kørende QEMU-proces og et svar fra gæsteagenten bekræfter opstart. `--check-program` er valgfrit. Programmet kører i testgæsten og rapporterer succes med exitkode 0. Resultatet viser backup, integritet, opstart, gæsteagent, applikationskontrol og oprydning særskilt. En mislykket prøve gemmer også sin rapport og returnerer en exitkode forskellig fra 0. En fejlet applikationskontrol vises særskilt fra en bestået VM-gendannelse.

### Overskriv en eksisterende VM fra webpanelet

Åbn gendannelsespunktet i **Backup og gendannelse**, vælg destinationsværten, og vælg **Overskriv eksisterende VM** under **Gendannelsestype**. Vælg den stoppede VM på destinationsværten, og skriv dens navn for at bekræfte. **Overskriv og gendan** erstatter diske og VM-konfiguration fra den viste backup. Destinations-VM’en beholder sit id, navn og sin opstartspolitik. Brug netværksvalgene til at tilknytte destinationens portgrupper.

Overskrivning kræver både adgang til at gendanne backups og ret til at slette VM-diske. Destinationsværten skal understøtte overskrivning. VM’en kan bruge lokale QCOW2-diske eller en OpenZFS-systemdisk. Dens diske skal være uden snapshots. Ved OpenZFS reserverer værten plads til det nye systemvolumen på den samme pulje, så det oprindelige volumen er tilgængeligt indtil konfigurationsskiftet. Værten kontrollerer konfiguration, opstartstilstand og slettebeskyttelse igen før udskiftningen. Ved en ændret revision opdaterer du destinationen, vælger VM’en igen og bekræfter navnet.

En datadisk gendannes på samme monterede lager, hvis destinations-VM’en bruger det på den pågældende SCSI-plads. Datadiske på nye pladser gemmes som lokale QCOW2-filer. Værten holder den gamle disktilstand tilgængelig, indtil den gendannede konfiguration er gemt. Datadiske på pladser, som mangler i backupen, fjernes derefter.

Hvis opgaven viser **Kræver kontrol**, genmontér eventuelt det oprindelige lager og vælg **Genoptag gendannelse** ved den samme opgave. Den bevarer den allerede godkendte VM og det konkrete gendannelsespunkt. VM’en kan startes, når skiftet er færdigt.

### Overskriv en eksisterende VM fra værtskonsollen

Kør kommandoerne på den vært, hvor destinations-VM’en allerede findes. Brug et lokalt gendannelsespunkt og en stoppet VM med lokale QCOW2-diske eller en OpenZFS-systemdisk. Klyngeejede VM’er, beskyttede VM’er og diske med snapshots afvises. En OpenZFS-systemdisk gendannes på den samme pulje som det oprindelige volumen. Puljen skal have plads til begge volumener, mens skiftet klargøres. Gendannelsen bevarer destinationens VM-id, navn og opstartspolitik. Den erstatter systemdisk, datadiske, firmwaretilstand og øvrig VM-konfiguration med data fra gendannelsespunktet. Netkort er frakoblet som standard. Brug de eksisterende valg for destinationsnetværk, hvis de skal tilsluttes igen.

```bash
compute=/usr/lib/bbhyper/bbhyper-compute
sudo "$compute" backup restore-target --vm-id "$target_vm_id"
```

Kontrollér VM-id og navn i svaret. Brug værdien `revision` som `target_revision` for at godkende overskrivning af den viste VM. Hvis konfigurationen ændres, kræver værten en ny godkendelse. Gem en separat backup af de nuværende diske, hvis de også skal kunne gendannes.

```bash
sudo "$compute" backup restore --repository "$repo" --id "$point_id" \
  --expect-manifest "$manifest_sha256" --vm-id "$target_vm_id" \
  --replace-revision "$target_revision"
```

Værten beholder den oprindelige tilstand, mens de gendannede diske klargøres og verificeres. For datadiske på monteret lager bestemmer den eksisterende SCSI-plads, hvilket lager der bruges. Efter en afbrydelse kan du genmontere berørte lagre og gentage den samme kommando. Hvis diskene blev klargjort færdigt, kan du også færdiggøre skiftet uden adgang til backupmålet med den oprindelige godkendelse.

```bash
sudo "$compute" backup resume-replacement --vm-id "$target_vm_id" \
  --replace-revision "$target_revision"
```

Start VM’en, når kommandoen har bekræftet gendannelsen.

## Vis lokale backupmål i management

Registrér et initialiseret repository fra værtskonsollen. Gem det UUID, du vælger, sammen med navnet og stien, hvis registreringen skal gentages.

```bash
read -r repository_id < /proc/sys/kernel/random/uuid
sudo "$compute" backup register --repository "$repo" --id "$repository_id" --name "Lokal backup"
```

Registreringen gemmer en privat konfiguration på værten og det samme UUID på backupmålet. Management læser kun registrerede mål, hvor identiteten stadig matcher. Åbn **Backup og gendannelse**, vælg vært og backupmål, og åbn et gendannelsespunkt. Oversigten kræver `backups.read`, som tildeles Super Administrator og Backup Administrator.

Under **Backupopgaver** kan du vælge en stoppet VM og trykke **Opret backup**. Handlingen kræver `backups.create`. Værten kontrollerer VM’ens revision og stoptilstand og offentliggør først punktet, når disk, manifest og firmware er gemt. Historikken viser status, backupfilernes størrelse og det færdige gendannelsespunkt.

På en vært med QEMU og en lokal QCOW2-systemdisk tager det første backupjob en fuld backup. Senere job læser de ændrede blokke, når værten kan validere ændringskortet for det seneste gendannelsespunkt i samme repository. Et manglende eller ugyldigt kort udløser en fuld scanning. Backupmotoren komprimerer diskblokkene og genbruger identiske blokke i samme repository. Åbn **Gendannelsespunkter** for at se, om en kørsel var fuld eller inkrementel. Den signerede offlineopdatering bruger værtens eksisterende QEMU-installation til at læse kortet.

Under **VM → Lager → Virtuelle diske** vises **CBT** på hver diskrække. Backupjob for en VM med QCOW2-systemdisk bruger separate ændringskort til systemdisken og de enkelte selvstændige QCOW2-datadiske. En ændring på én disk kan derfor udløse fuld læsning af den disk, mens en anden disk fortsætter inkrementelt. Ændringskortet kræver et tilsvarende gendannelsespunkt i samme repository. Datadiske med interne snapshots gemmes som fulde QCOW2-kopier. VM’er med en OpenZFS-systemdisk bruger den fulde diskbackup.

Gendannelsespunkter med komprimerede datadiske bruger backupformat version 3. BBHyper kan fortsat læse punkter i version 1 og 2. Brug en version af BBHyper med støtte til version 3 til at gendanne eller verificere de nye punkter, også når de ligger i et eksternt krypteret arkiv.

#### Nulstil ændringssporing

Åbn **VM → Lager → Virtuelle diske**, vælg **Nulstil ændringssporing** på den ønskede disks række, og vælg **Bekræft nulstilling**. Handlingen kræver backuprettigheder og en tilsluttet vært. Den er tilgængelig for understøttede QCOW2-systemdiske og selvstændige datadiske med ændringskort, også på monterede lokale lagre. BBHyper fjerner sine egne backupkort på den valgte disk via QEMU ved live drift eller direkte fra diskfilen, når disken er frakoblet eller VM’en er stoppet. Næste backup læser den valgte disk fuldt. Andre diske kan fortsætte inkrementelt, og eksisterende gendannelsespunkter kan fortsat bruges.

BBHyper registrerer anmodningen og resultatet i revisionsloggen med den berørte disks id for en datadisk og VM’ens id for systemdisken. Hvis diskens ændringskort eller VM-konfiguration er ændret, siden du åbnede bekræftelsen, viser panelet den aktuelle status, så du kan tage stilling igen.

Vælg **Kontrollér backup** for at sætte en integritetskontrol i kø. Handlingen kræver `backups.verify`. Værten kontrollerer den valgte version af manifestet og alle dets deklarerede filer. Historikken under punktet viser køstatus, eventuel fejl og hvor mange filer der blev verificeret. En bestået integritetskontrol vises særskilt fra gendannelsestestens opstart og applikationskontrol.

#### Kontrollér integriteten af en ekstern backup

Vælg værten og det registrerede SFTP-, NFS- eller SMB-mål i **Backup og gendannelse**. Indtast gendannelsespunktets id og SHA-256 fra den oprindelige backup eller kopikvittering. Vælg **Kontrollér backup**, og følg status under **Integritetskontrol**.

Værten bruger den registrerede adgang til målet og dets private recovery-nøgle. Den læser det krypterede arkiv og kontrollerer manifestet, de deklarerede filer og alle blokke, som diskindekset henviser til. En kontrol markerer integriteten for den valgte version. En separat gendannelsestest kontrollerer opstart og gæsteagent.

#### Separate offline-nøgler og nøglerotation

Hvert age-krypteret backupmål har sin egen værtsnøgle. Du kan tilføje en separat offentlig age-modtager, så nye kopier også kan åbnes med en offline-nøgle. Opret den private offline-nøgle på en separat Linux-gendannelsesvært med BBHyper. Opbevar filen dér eller på et beskyttet offline-medie, og overfør kun den offentlige `age1…`-værdi til backupværten.

```bash
compute=/usr/lib/bbhyper/bbhyper-compute
sudo "$compute" backup offsite-keygen --file /root/offline-1.age-key
```

Find det konfigurerede `identityFile` i backupmålets profil under `/etc/bbhyper/backup-repositories`. Angiv den private værtsfil og den offentlige offline-modtager på backupværten. Eksemplet viser stien for en S3-profil oprettet fra panelet, hvor `repository_id` er målets UUID, og `offline_recipient` er den offentlige værdi fra gendannelsesværten. Brug et root-ejet bibliotek med rettighed `0700`. Vent på igangværende kopijob, så du ved, hvilke kopier der bruger hver generation.

```bash
compute=/usr/lib/bbhyper/bbhyper-compute
keyring="/etc/bbhyper/backup-repositories/.${repository_id}.s3-age"
sudo "$compute" backup offsite-keyring --file "$keyring" \
  --offline-recipient "$offline_recipient"
```

Når du vil rotere, kan du generere en ny nøgle på backupværten og en ny offline-nøgle på gendannelsesværten, eller skifte kun den ene. Værtsfilen opdateres atomisk og kan beholde op til 16 værtsidentiteter. Nye kopier bruger den aktive værtsnøgle og den aktuelle offline-modtager. Eksisterende arkiver beholder deres kryptering, også på mål med opbevaringslås. Behold de tidligere offline-nøgler sammen med deres kopiers punkt-id og manifest-SHA-256. Kopier fra før første opsætning af offline-modtageren kræver en beskyttet kopi af den oprindelige værtsnøgle. En ældre BBHyper-version, der kun læser én identitet, kan ikke læse en roteret værtsfil med flere identiteter.

```bash
sudo "$compute" backup offsite-keygen --file /root/node-2.age-key
sudo "$compute" backup offsite-keyring --file "$keyring" \
  --active-key /root/node-2.age-key --offline-recipient "$new_offline_recipient"
```

Overfør det krypterede arkiv til gendannelsesværten. Filbaserede mål bruger `<punkt-id>.bbh.age`. På S3 findes arkivets `archiveId` og eventuelle `versionId` i `points/<punkt-id>.bbh.age` under backupmålets præfiks. Hent `archives/<archiveId>.bbh.age` med den angivne objektversion, og gem den lokalt som `<punkt-id>.bbh.age`. Brug det punkt-id og den manifest-SHA-256, du gemte fra backupkvitteringen. Klargør et tomt privat lokalt repository, hvis nødvendigt. Importen kontrollerer manifest, filer og diskblokke og gør først punktet synligt efter fuld verifikation. Kommandoen kan gentages på samme punkt og verificerer både arkivet og den allerede importerede kopi.

```bash
compute=/usr/lib/bbhyper/bbhyper-compute
sudo install -d -m 0700 /root/bbhyper-recovery
sudo "$compute" backup init --repository /root/bbhyper-recovery
sudo "$compute" backup offsite-import --repository /root/bbhyper-recovery \
  --archive "/root/$point_id.bbh.age" --identity /root/offline-1.age-key \
  --id "$point_id" --expect-manifest "$manifest_sha256"
```

Brug derefter den normale [lokale gendannelse](#lokal-vm-backup-og-gendannelse) på det importerede punkt. Importen kan køre med managementserveren og det oprindelige backupmål utilgængelige.

Kør samme kontrol fra værtskonsollen med det registrerede repository-id, punkt-id og den gemte manifestdigest.

```bash
sudo bbhyper-compute backup verify-offsite \
  --repository-id "$repository_id" --id "$point_id" --expect-manifest "$manifest_sha256"
```

Under **Gendan som ny VM** kan du vælge en anden registreret vært i samme organisation, også i et andet datacenter. Vælg et backup-lager, som destinationsværten kan læse den samme kopi fra. Destinationen kontrollerer gendannelsespunktets id og SHA-256 for manifestet. For en krypteret kopi skal destinationsværten have adgang til den registrerede backupdestination og en gendannelsesnøgle, der kan åbne arkivet. Afsæt plads på destinationsværten til både den midlertidigt dekrypterede backup og den færdige VM. BBHyper fjerner den midlertidige backup, når værten har gemt gendannelsesresultatet.

Hvis det krypterede backupmål mangler på destinationen, vælg **Tilslut samme backupmål** under gendannelsen. Angiv forbindelsen til samme backupplacering og gendannelsesnøglen. Gendannelsespunktet og backupmålets id følger med, og panelet vælger målet efter registrering. Registrering kræver `backups.repositories.manage`. På en ny managementserver kan du under **Tilføj backupmål** vælge **Tilknyt med backupmål-id** og indsætte id’et fra den oprindelige registrering. For en BBHyper-backupnode står id’et i eksportens HTTPS-adresse.

#### Vælg lager til systemdisken ved gendannelse

Vælg destinationsværten under **Gendan som ny VM**. Når værten understøtter gendannelse til OpenZFS, viser **Lager til systemdisk** de online, skrivbare puljer. Standardvalget er **Lokal QCOW2**. En OpenZFS-systemdisk skal have en kapacitet i hele GiB. EFI og TPM placeres på destinationsværtens lokale lager. Datadiske bruger som standard samme lokale lager. Ved en blokbaseret backup gendanner BBHyper systemdisken direkte til OpenZFS og verificerer indholdet på volumenet. Ved en backup med en samlet QCOW2-systemdisk skal værten også have lokal plads til den midlertidige systemdisk.

Monter et skrivbart ext4-, XFS- eller Btrfs-lager direkte under `/mnt/bbhyper-backup-volumes` på destinationsværten. Åbn **Gendan som ny VM** og vælg **Lager til datadiske**. Listen viser destinationsværtens monterede lagre med ledig plads. Ved værtskift skal du vælge lageret på den nye vært. Du kan vælge lager til systemdisken særskilt. Ved en krypteret kopi viser **Kontrollér backup**, om punktet indeholder datadiske.

Fra værtskonsollen bruger du lager-ID’et fra `restore-data-stores`. Du kan også angive `--zfs-pool-guid` til systemdisken.

```bash
sudo bbhyper-compute backup restore-data-stores
sudo bbhyper-compute backup restore --repository /var/lib/bbhyper/backups/recovery \
  --id GENDANNELSESPUNKT_UUID --expect-manifest MANIFEST_SHA256 \
  --vm-id NY_VM_UUID --data-storage-id LAGER_UUID
```

Montér det valgte lager på samme sti før VM-opstart. Et andet filsystem monteret på den sti får et nyt lager-ID. Hvis lageret forsvinder, viser panelet, at du skal vælge det igen. [Overskriv en VM med datadiske på monteret lager](#overskriv-en-eksisterende-vm-fra-webpanelet)

Et genforsøg bruger den valgte puljes GUID. Hvis puljen forsvinder, afvises gendannelsen til den pulje. BBHyper binder det klargjorte volumen til gendannelsesjobbet og verificerer diskens indhold før registrering af den nye VM. Fra værtskonsollen kan du tilføje `--zfs-pool-guid <puljens GUID>` til `bbhyper-compute backup restore` for en lokal backup.

Angiv et VM-navn, eller lad feltet stå tomt for at bruge navnet fra backupen. Handlingen kræver `backups.restore` og opretter en stoppet VM på destinationsværten. Følg opgaven i historikken. Når den er færdig, viser historikken VM’ens id og oplysninger om det valgte lager til systemdisken og datadiskene. Destinationsagenten opdaterer sit inventar.

Hvis backupen indeholder ekstra netkort, vises deres placering og tidligere VLAN. Brug først **Kontrollér backup** for at finde de ekstra netkort i en krypteret kopi. Vælg en destinationsportgruppe for hvert netkort, eller behold **Frakoblet**. Den nye VM får sine egne MAC-adresser, og hvert ekstra netkort bevarer sin model og placering. Værten kontrollerer destinationsgrupperne igen før den registrerer VM’en.

Under **Gendannelsestest** kan du vælge tidsgrænse og starte en isoleret test af det valgte punkt. Installér og aktivér QEMU Guest Agent i originalgæsten før backup. Tidsgrænsen dækker opstart, gæsteagent og en valgfri applikationskontrol. Angiv en kommando, der findes i testgæsten, og skriv ét argument pr. linje. En exitkode på nul godkender applikationskontrollen. Handlingen kræver `backups.test` og en vært med KVM. Historikken viser køstatus, og rapportlisten viser resultatet for integritet, opstart, gæsteagent, applikation og oprydning.

Vælg et gendannelsespunkt og derefter **Planlæg test for valgt VM** for at oprette en testplan på det valgte backupmål. Angiv et første tidspunkt i din lokale tidszone, og vælg, hvor mange timer der skal være mellem kørslerne. Et tomt første tidspunkt gør planen klar med det samme. Ved hver kørsel finder BBHyper VM’ens seneste læsbare gendannelsespunkt. Planen sætter ét job i kø pr. kombination af punkt og manifestdigest. Du kan starte en ny manuel test af det samme punkt fra **Gendannelsestest**.

Under **Planlagte gendannelsestests** kan du redigere eller pausere værtsplaner og se næste kørsel og seneste jobstatus. Pause gælder kommende kørsler. Et job, der allerede er sat i kø, fortsætter i jobkøen. Efter nedetid behandler planlæggeren én forfalden kørsel og fortsætter derefter med det valgte interval.

### Bevar og ryd op i lokale gendannelsespunkter

Åbn **Backup og gendannelse**, vælg et lokalt backupmål og find **Backupbevaring**. Brug **Omfang** til at vælge hele backupmålet eller den VM, hvis gendannelsespunkt du har åbnet. Angiv antallet af bevarede punkter for de ønskede perioder, og vælg **Forhåndsvis**. Tabellen viser hvert punkts beslutning og lader dig ændre manuel tilbageholdelse og beskyttelse. Ændringer i kataloget eller beskyttelsen kan kræve en ny forhåndsvisning.

Godkend de viste kandidater for at sætte udløb i kø. Brug **Frigiv ubrugte blokke** til at returnere lagerplads efter udløb. Panelet viser resultatet af hver opgave. Ved en uafklaret status bruger **Genoptag** det samme opgave-id og den oprindelige godkendelse. Funktionerne kræver `backups.retention` og en vært med backupbevaring.

På værten kan `backup retention preview` vise, hvilke gendannelsespunkter en politik bevarer. Angiv `--vm-id` for én VM. Ellers vurderes politikken for hver VM på backupmålet. Du kan kombinere `--keep-last`, `--keep-hourly`, `--keep-daily`, `--keep-weekly`, `--keep-monthly` og `--keep-yearly`. Hver UTC-periode med et gendannelsespunkt bidrager med det nyeste punkt i perioden. Punkter under manuel tilbageholdelse eller med beskyttelse bevares ud over kvoterne.

```bash
sudo "$compute" backup retention preview --repository "$repository" \
  --keep-last 3 --keep-daily 14 --keep-weekly 8 > retention-preview.json
```

Gennemgå `points` i JSON-filen. Felterne `keep` og `manifestSha256` viser beslutningen og det konkrete manifest for hvert punkt. Brug den samme fil til at gennemføre oprydningen. Hvis kataloget eller beskyttelsen ændrede sig inden første kørsel, skal du lave en ny forhåndsvisning. Ved en afbrudt kørsel kan du genbruge den godkendte fil, og en ny beskyttelse på et punkt, der stadig ligger i kataloget, bliver respekteret.

```bash
sudo "$compute" backup retention apply --repository "$repository" \
  --plan-file retention-preview.json
sudo "$compute" backup retention collect --repository "$repository"
```

`apply` viser, hvilke punkter der blev fjernet eller bevaret, og `collect` viser, hvor mange blokke og bytes der blev frigivet efter kontrol af alle aktive blokreferencer. En igangværende gendannelse kan gøre backupmålet midlertidigt optaget for `apply`.

Angiv begge beskyttelsesfelter, når du ændrer dem. Brug `off` til den beskyttelse, der skal være slået fra.

```bash
sudo "$compute" backup retention protect --repository "$repository" \
  --id "$point_id" --expect-manifest "$manifest_sha256" \
  --manual-hold on --protected off
```

#### Planlæg backupbevaring

Vælg **Ny opbevaringspolitik** under **Planlagt backupbevaring**. Indstil opbevaringsgrænserne og tidsplanen med fem cron-felter. Udtrykket `0 3 * * *` kører dagligt klokken 03.00 UTC. Vælg **Aktivér planlagt udløb** for at sætte nye kørsler i gang. Der kan være én aktiv politik for hele backupmålet, eller separate aktive politikker for individuelle VM’er på målet.

Under hver kørsel læser planlæggeren en ny forhåndsvisning fra værten og sætter udløb i kø med den præcise godkendelse. Ved et midlertidigt utilgængeligt backupmål beholder planen sit forfaldne tidspunkt. Valgfri blokoprydning starter efter bekræftet udløb. En afbrudt opgave kan genoptages fra opgavelisten. Pausering gælder nye kørsler, mens den igangværende kørsel følger sine gemte indstillinger.

### Planlæg lokal VM-backup

Vælg en vært, et backupmål og en kilde-VM under **Planlagte VM-backups**. Vælg en standardplan for hver time, dag, uge eller måned, eller indtast de fem cron-felter. Udtrykket evalueres i UTC. Tabellen viser næste kørsel, tidspunkt for seneste backup og seneste trin eller fejl.

Ved kørselstidspunktet kontrollerer BBHyper, at VM’en er stoppet. En aktiv VM bliver sprunget over for den pågældende kørsel. En utilgængelig vært eller en VM med en igangværende opgave udskyder kørslen. Tilføj et eller flere registrerede mål under **Kopimål i kørselsrækkefølge**. Brug **Op** og **Ned** til at vælge rækkefølgen. Backupplanen verificerer det primære punkt, før den kopierer det til hvert mål. Under **Test gendannelse fra** kan du vælge den oprindelige backup eller en kopi. Planen bruger den sidste kopi som standard, eller det primære punkt, hvis der ikke er valgt kopimål.

Efter en verifikations- eller kopifejl stopper kørslen før de efterfølgende trin. Tidligere gennemførte kopier er fortsat tilgængelige. Følg resultatet for hvert kopimål og åbn de enkelte opgaver fra **Seneste kørsel**. Pausering og ændringer af planen gælder kommende kørsler. Den igangværende kæde følger de indstillinger, den startede med.

### Kopiér et gendannelsespunkt

Initialisér og registrér et separat backupmål på samme vært. Målfilssystemet skal understøtte privat root-ejerskab og atomisk publicering af backupmetadata og punktmapper. Vælg derefter målet i **Kopiér gendannelsespunkt** til manuel kopiering eller i **Kopimål efter verifikation** i en backupplan. Handlingen kræver `backups.copy`. Kopien beholder punktets id og SHA-256, og den kan åbnes og gendannes fra destinationens katalog.

Brug de registrerede UUID’er til at køre den samme kopiering fra værtskonsollen.

```bash
sudo "$compute" backup copy --source-id "$source_repo_id" --destination-id "$copy_repo_id" \
  --id "$point_id" --expect-manifest "$manifest_sha256"
```

### Registrér lokalt backupmål

Vælg **Backup og gendannelse → Tilføj backupmål → Lokalt lager** som superadministrator. Vælg vært og pladsen til backupdata. Værtens indbyggede backupområde er `/var/lib/bbhyper/backups`. Administratormonterede ext4-, XFS- og Btrfs-drev direkte under `/mnt/bbhyper-backup-volumes` kan bruges som særskilte mål. Start agenten efter monteringen, så den kan se drevet.

Angiv en tom mappe relativt til lageret og en eventuel kapacitetsgrænse. **Test forbindelse** afprøver læsning og sikker publicering og viser ledig plads. Angiv navn og vælg derefter **Registrér backupmål**. Giv backupmål hver sin mappe.

Kapacitetsgrænsen måler størrelsen af de gemte backupfiler og komprimerede blokke. Fælles blokke tæller én gang. En backup eller kopi, der overskrider grænsen, bliver afvist før publicering. Lageret skal også have ledig plads til arbejdsfiler under konvertering af ældre backupformater.

### Registrér et eksternt USB-drev

Montér et forberedt ext4- eller XFS-drev fra værtskonsollen på en mappe direkte under `/mnt/bbhyper-backup-volumes`. Brug f.eks. filsystemets UUID som kilde. Efter montering skal agenten kunne se monteringen. Kør `sudo systemctl restart bbh-agent` efter et skift af drev, hvis monteringen ellers mangler i panelet.

Som superadministrator vælger du værten og **Backup og gendannelse → Tilføj backupmål → Eksternt USB-drev**. Vælg drevet og den relative backupmappe. Angiv en kapacitetsgrænse i GiB efter behov. Vælg **Test forbindelse**, angiv målets navn, og registrér det. Panelet viser målet som **USB-drev monteret**, når værten kan åbne det. Brug det til lokale backups, kopier, verifikation og gendannelse. Krypter selve drevet på værten, hvis det skal kunne opbevares sikkert uden for værten.

Afmontér drevet, når ingen backup- eller gendannelsesopgave bruger det, og fjern det derefter fysisk. Ved genmontering bruges den samme monteringsmappe. BBHyper kræver både det registrerede filsystems identitet og den oprindelige backupmappe, før det åbner målet igen.

### Registrér SFTP som backupmål

Brug en dedikeret mappe på en SFTP-server med OpenSSH-udvidelserne til hardlink og fsync. Få serverens SSH-fingeraftryk bekræftet via serveradministratoren, og opret en separat age X25519-gendannelsesidentitet på BBHyper-noden. Kommandoen viser den offentlige modtager, mens den private identitet gemmes i filen.

```bash
sudo install -d -m 0700 /etc/bbhyper/sftp
sudo "$compute" backup sftp-keygen --file /etc/bbhyper/sftp/recovery.age-key
```

Gem en privat JSON-profil, hvor id, serveradresse, mappe og fingeraftryk passer til målet. `sshKeyFile` peger på en privat SSH-nøgle til uovervåget login. Du kan vælge `passwordFile` i stedet. Loginhemmeligheden og age-identiteten ligger i root-ejede filer med adgang kun for root. `bandwidthKiBps` begrænser den krypterede datastrøm pr. opgave. Brug nul for ubegrænset båndbredde.

```json
{
  "id": "fd2bb802-dfd0-43f9-8ee8-d6aba0552af8",
  "name": "Ekstern backup",
  "host": "backup.example.net",
  "port": 22,
  "user": "bbhyper-backup",
  "remotePath": "/srv/backup/bbhyper",
  "hostFingerprint": "SHA256:ERSTAT_MED_SERVERENS_GODKENDTE_FINGERAFTRYK",
  "sshKeyFile": "/etc/bbhyper/sftp/ssh-key",
  "identityFile": "/etc/bbhyper/sftp/recovery.age-key",
  "bandwidthKiBps": 8192
}
```

```bash
sudo "$compute" backup sftp-register --file /etc/bbhyper/sftp/repository.json
```

Fra webpanelet kan en superadministrator vælge **Backup og gendannelse → Tilføj backupmål → SFTP**. Angiv værtsnavn, port, brugernavn, den absolutte mappe på SFTP-serveren og enten adgangskode eller privat SSH-nøgle uden passphrase. Angiv eventuelt en båndbredde i KiB/s. Tryk **Test forbindelse** for at hente serverens SSH-fingeraftryk fra backupværten. Sammenlign det med serverens fingeraftryk, og vælg **Godkend fingeraftryk og test** for at kontrollere login og verificere, at et prøveobjekt kan publiceres, læses og fjernes. Hvis serveren oplyser ledig plads, viser panelet resultatet. Navngiv derefter målet, angiv den private age-gendannelsesidentitet og tryk **Registrér backupmål**.

Vælg det registrerede SFTP-mål under **Kopiér gendannelsespunkt** eller som backupplanens kopimål. Gem punkt-id og manifestets SHA-256 fra kopijobbets detaljer. Opbevar gendannelsesidentiteten separat fra SFTP-serveren.

Registrér den samme målidentitet på en eventuel recovery-node. Den kan bruge sin egen SSH-loginfil og skal bruge den gendannelsesnøgle, der svarer til kopien. Vælg SFTP-målet i webpanelet, indtast id og SHA-256 og kopiér punktet til et lokalt backupmål. Derefter kan du åbne punktet i det lokale katalog til gendannelse eller gendannelsestest. Brug denne kommandolinje, hvis management er utilgængeligt.

```bash
sudo "$compute" backup sftp-fetch --source-id "$sftp_repo_id" --destination-id "$local_repo_id" \
  --id "$point_id" --expect-manifest "$manifest_sha256"
```

Du kan også vælge **Start gendannelsestest** direkte på SFTP-målet med samme punkt-id og SHA-256. En backupplan med SFTP som kopimål kan køre testen automatisk efter en gennemført kopi. Værten skal have KVM og ledig plads til både den dekrypterede kopi og testgæstens disk. Resultatet viser integritet, opstart, gæsteagent, eventuel applikationskontrol og oprydning. Testen fjerner de midlertidige arbejdsfiler ved afslutning.

### Aktivér en BBHyper-backupnode

Vælg modtagerværten under **Backup og gendannelse → BBHyper-backupnode → Administrér**. Aktivér rollen og opret en eksport til afsenderen. Du kan angive en lagergrænse pr. eksport. Ellers bruger den værtens ledige plads med en systemreserve. Panelet viser HTTPS-adressen, eksportens adgangstoken og modtagerværtens TLS-certifikat. Kopiér tokenet, mens det vises.

Modtageren bruger TCP 9452 på sin management-IP. Ved fjernbackup skal afsenderen kunne nå den adresse over et routet netværk, for eksempel en site-to-site-VPN. Eksporter ligger under **/var/lib/bbhyper/backup-node** på modtageren. Hold plads til det komplette krypterede arbejdsarkiv på afsenderen.

På afsenderen vælger du **Tilføj backupmål → BBHyper-backupnode**. Indsæt eksportens adresse, token og TLS-certifikat fra modtageren. Vælg **Test forbindelse**, angiv et navn og den private age-gendannelsesidentitet, og registrér målet. Vælg den nye eksport som kopimål manuelt eller i en backupplan. Modtageren gemmer det krypterede arkiv efter afsenderens verifikation. Hver afsender kan få sin egen eksport med separat adgang.

Registrér samme eksport på en gendannelsesvært med den relevante gendannelsesidentitet. Vælg eksporten, angiv gendannelsespunktets id og backupmanifestets SHA-256, og kopiér punktet til et lokalt backupmål. Derfra kan du starte gendannelse eller gendannelsestest. Gem punkt-id, manifestets SHA-256 og den separate offline-gendannelsesnøgle sammen med dine gendannelsesoplysninger.

Deaktivering af en eksport spærrer nye forespørgsler og publicering af igangværende uploads. Deaktivering af rollen stopper modtagertjenesten. Arkiverne bevares i begge tilfælde. Hvis tokenet eller managementcertifikatet skiftes, skal du registrere den samme eksport på afsenderen igen med samme navn og gendannelsesidentitet samt de nye forbindelsesoplysninger.

Aktive overførsler gennem backupmodtageren blokerer en anmodning om genstart via BBHyper. Panelet viser, hvornår en overførsel spærrer. Under en godkendt genstart afviser modtageren midlertidigt nye overførsler, så igangværende arbejde kan nå at afslutte.

### Registrér en backupnode uden managementpanelet

Gem eksportens adresse, UUID, token og det betroede TLS-certifikat separat fra afsenderen. Opret en root-ejet JSON-fil med rettigheder `0600`. Brug samme eksport-UUID og den komplette adresse til eksporten, inklusive `/v1/repositories/<UUID>/`. Felterne `certificateAuthority` og `recoveryIdentity` indeholder henholdsvis certifikatets PEM-tekst og age-identiteten til backupmålet. Platformbackup kan bruge en særskilt offline age-identitet.

```json
{
  "native": true,
  "repositoryId": "<eksportens UUID>",
  "endpoint": "https://192.0.2.90:9452/v1/repositories/<eksportens UUID>/",
  "token": "<eksportens token>",
  "certificateAuthority": "<backupnodens PEM-certifikat>",
  "name": "BBHyper-backupnode",
  "recoveryIdentity": "<backupmålets private age-identitet>"
}
```

Kør `bbhyper-compute backup native-register --file /sikker/sti/backupnode.json` som root. Hent derefter den ønskede platformbackup med det oprindelige generations-id og den betroede kvitterings SHA-256.

### Registrér WebDAV som backupmål

Brug en dedikeret WebDAV-mappe over HTTPS. Kontoen skal kunne læse, oprette, flytte og fjerne prøvefiler i mappen. Som superadministrator vælger du **Backup og gendannelse → Tilføj backupmål → WebDAV / HTTPS** og angiver mappens URL. Brug et brugernavn med adgangskode eller et adgangstoken. Angiv certifikatmyndigheden som PEM, hvis serveren bruger en privat udsteder.

Vælg **Test forbindelse**. Værten afprøver login, læsning og publicering af en prøvefil uden at overskrive en eksisterende fil. Panelet viser ledig plads, når serveren rapporterer den. Angiv derefter navn og privat age-gendannelsesidentitet, og vælg **Registrér backupmål**.

Brug målet til kopier, verifikation og lokal gendannelse. Værten bruger midlertidig lokal plads til det krypterede arkiv, før det uploades. Gem gendannelsesnøglen separat fra WebDAV-serveren. [WebDAV MOVE og Overwrite](https://www.rfc-editor.org/rfc/rfc4918.html#section-9.9) [WebDAV-kvoter](https://www.rfc-editor.org/rfc/rfc4331.html)

### Registrér FTPS som backupmål

Brug en dedikeret, tom mappe på en FTPS-server, hvor kontoen kan liste, oprette, læse, omdøbe og fjerne prøvefiler. Serveren skal afvise forsøg på at omdøbe en fil oven i en anden, og den skal gemme færdige filer på holdbart lager. FTPS rapporterer serverens svar på overførslen, mens serveren og lageret styrer, hvornår data er skrevet fysisk.

Vælg **Backup og gendannelse → Tilføj backupmål → FTPS** som superadministrator. Angiv værtsnavn, port, mappe og login. Guiden understøtter eksplicit og implicit TLS med kryptering på kontrol- og dataforbindelsen. Brug certifikatmyndighedens PEM-fil, hvis serveren bruger en privat udsteder. Brug en passiv portserie, som værten kan nå på FTPS-serveren.

Vælg **Test forbindelse**, angiv navn og privat age-gendannelsesidentitet, og vælg **Registrér backupmål**. BBHyper læser og verificerer det krypterede arkiv på serveren før publicering. Brug målet til planlagte kopier, verifikation eller hentning til lokal gendannelse. Gem gendannelsesnøglen separat fra serveren. [FTP med TLS](https://www.rfc-editor.org/rfc/rfc4217.html)

### Registrér Rsync som backupmål

Brug en dedikeret, tom mappe på en Linux-server med OpenSSH, Rsync og almindelige Linux-filværktøjer. Kontoen skal kunne starte Rsync over SSH og have læse-, skrive- og hardlinkadgang til mappen. Serverens filsystem skal understøtte hardlinks og synkron lagring.

Vælg **Backup og gendannelse → Tilføj backupmål → Rsync / SSH** som superadministrator. Angiv vært, port, mappe og brugernavn. Brug en SSH-adgangskode eller en privat SSH-nøgle, og angiv eventuelt en grænse for overførselshastigheden. **Test forbindelse** henter serverens SHA-256-fingeraftryk. Kontrollér det og vælg **Godkend fingeraftryk og test**.

Test forbindelsen, og gem derefter målets navn og private age-gendannelsesidentitet. Brug målet til kopiering, integritetskontrol og lokal gendannelse. Værten bruger lokal arbejdsplads til det krypterede arkiv under overførsel og verifikation. Gem gendannelsesnøglen separat fra serveren. [Rsync via SSH](https://download.samba.org/pub/rsync/rsync.1)

### Registrér NFS som backupmål

Brug en dedikeret, skrivbar NFSv4.1- eller NFSv4.2-eksport med synkron lagring og mulighed for hardlinks. Giv værtens NFS-identitet læse- og skriveadgang til mappen. Med `root_squash` skal den tilknyttede serverbruger have adgang.

Som superadministrator vælger du **Backup og gendannelse → Tilføj backupmål → NFS**. Angiv serveren, den absolutte eksportsti, NFS-versionen og godkendelsen. Til Kerberos skal værten allerede have en fungerende Kerberos-konfiguration. Vælg **Test forbindelse** for at kontrollere monteringen, læse et prøveobjekt og bekræfte sikker publicering og oprydning. Panelet viser ledig plads. Angiv derefter navn og privat age-gendannelsesidentitet, og vælg **Registrér backupmål**. Reparér serverforbindelsen, hvis målet står som utilgængeligt. Værtsagenten forsøger at genoprette monteringen ved opstart og derefter én gang i minuttet.

Følgende kommandolinjeforløb bruges til manuelt monterede mål og til at knytte en eksisterende eksports repository-id til en recovery-node. Eksemplet bruger `sec=sys` på et betroet lagernet og lægger profilen og den separate gendannelsesnøgle under `/root`. Med Kerberos angiver du det samme sikkerhedsvalg i monteringen og profilen.

```bash
compute=/usr/lib/bbhyper/bbhyper-compute
sudo install -d -m 0700 /mnt/bbhyper-nfs
sudo mount -t nfs4 -o vers=4.2,hard,sec=sys,nodev,nosuid,noexec \
  nas.example.net:/bbhyper /mnt/bbhyper-nfs
sudo "$compute" backup offsite-keygen --file /root/bbhyper-nfs.age-key
```

Brug de samme indstillinger i værtens monteringskonfiguration, hvis monteringen skal genoprettes efter en genstart. Opret den følgende profil som en root-ejet fil med rettighed `0600` i `/root/bbhyper-nfs.json`. Vælg et nyt UUID ved første registrering, og genbrug UUID’et ved registrering af den samme eksport på en recovery-node.

```json
{
  "id": "8072afa9-11ec-4857-b73b-5db132deeee1",
  "name": "Ekstern NFS-backup",
  "mountPath": "/mnt/bbhyper-nfs",
  "source": "nas.example.net:/bbhyper",
  "version": "4.2",
  "security": "sys",
  "identityFile": "/root/bbhyper-nfs.age-key"
}
```

```bash
sudo "$compute" backup nfs-test --file /root/bbhyper-nfs.json
sudo "$compute" backup nfs-register --file /root/bbhyper-nfs.json
```

Begge kommandoer viser samlet og ledig kapacitet efter en vellykket skrive-, læse- og publiceringsprøve. Registreringen tilføjer målet i **Backup og gendannelse**. Vælg det som manuelt kopimål eller som kopimål i en backupplan. Gem punkt-id og manifestets SHA-256 fra kopijobbets detaljer. Med de to værdier kan du starte en isoleret VM-test fra NFS eller hente punktet til en registreret lokal mappe. Behold gendannelsesnøglen separat fra eksporten. Behandl kopier på en almindelig NFS-eksport som sletbare.

```bash
sudo "$compute" backup copy --source-id "$nfs_repo_id" --destination-id "$local_repo_id" \
  --id "$point_id" --expect-manifest "$manifest_sha256"
```

En monteret NFS-eksport kan stå som klar i kataloget, selv om serveren efterfølgende mister forbindelsen. En aktiv operation på en `hard`-montering kan afvente serveren. Hvis selve monteringen mangler eller er ændret, afviser BBHyper operationen. [Linux NFS-montering](https://man7.org/linux/man-pages/man5/nfs.5.html)

### Registrér SMB som backupmål

Brug et SMB3-share med plads til backup og serverunderstøttelse af hardlinks og synkronisering. Opret den ønskede mappe på serveren, og giv backupkontoen læse- og skriveadgang til den. Værten skal have `mount.cifs` fra pakken `cifs-utils`, som følger med nye BBHyper-installationer.

Som superadministrator vælger du **Backup og gendannelse → Tilføj backupmål → SMB / Samba**. Angiv server, sharenavn, login og eventuelt domæne eller arbejdsgruppe. En undermappe angives relativt til sharets rod. Vælg SMB-version. Guiden kræver som standard en krypteret SMB-forbindelse. Vælg **Test forbindelse** for at kontrollere login og sikker filpublicering. Navngiv derefter mål, angiv den private age-gendannelsesidentitet og vælg **Registrér backupmål**. Agenten gemmer login og gendannelsesnøgle i hver sin private fil og genopretter monteringen efter en genstart.

Det følgende kommandolinjeforløb bruges til manuelt monterede mål og recovery-noder med et eksisterende repository-id. Eksemplet viser NTLMSSP og krypteret SMB-transport. Gem bruger, adgangskode og eventuelt domæne eller arbejdsgruppe i `/root/bbhyper-smb.credentials` som en root-ejet fil med rettighed `0600`. Formatet er `username=...`, `password=...` og eventuelt `domain=...` på hver sin linje.

```bash
compute=/usr/lib/bbhyper/bbhyper-compute
sudo install -d -m 0700 /mnt/bbhyper-smb
sudo mount -t cifs //nas.example.net/backup /mnt/bbhyper-smb \
  -o credentials=/root/bbhyper-smb.credentials,vers=3.1.1,sec=ntlmssp,seal,nodfs,nosuid,nodev,noexec,cache=strict,strictsync,uid=0,gid=0,file_mode=0600,dir_mode=0700
sudo "$compute" backup offsite-keygen --file /root/bbhyper-smb.age-key
```

Opret en root-ejet profil med rettighed `0600` i `/root/bbhyper-smb.json`. Brug kilde, version og sikkerhedstype fra monteringen. Vælg et nyt UUID, og behold det sammen med gendannelsesnøglen til brug på en recovery-node. Angiv `subdirectory` relativt til sharets rod, eller udelad feltet for at bruge roden. SMB 3.1.1 er anbefalet. BBHyper accepterer også SMB 3.0 og 3.02, når serveren og monteringen tilbyder samme version. Vælg kun `allowUnencryptedTransport: true` i profilen, hvis netværket er betroet, og serveren kræver en montering uden `seal`. Backupfilerne krypteres stadig med age.

```json
{
  "id": "6525d87d-a72f-4df6-b0a1-2df6dfb5d512",
  "name": "Ekstern SMB-backup",
  "mountPath": "/mnt/bbhyper-smb",
  "source": "//nas.example.net/backup",
  "version": "3.1.1",
  "security": "ntlmssp",
  "subdirectory": "bbhyper",
  "identityFile": "/root/bbhyper-smb.age-key"
}
```

```bash
sudo "$compute" backup smb-test --file /root/bbhyper-smb.json
sudo "$compute" backup smb-register --file /root/bbhyper-smb.json
```

Registreringen tester læsning, skrivning og publicering uden overskrivning. Den viser samlet og ledig kapacitet. Gendan monteringen efter genstart med samme indstillinger. Vælg derefter målet i **Backup og gendannelse** eller i en backupplan. Gem punkt-id og manifestets SHA-256 til senere hentning eller gendannelsestest. Fra værtskonsollen kan du hente punktet til et registreret lokalt mål, hvis management er utilgængeligt.

```bash
sudo "$compute" backup copy --source-id "$smb_repo_id" --destination-id "$local_repo_id" \
  --id "$point_id" --expect-manifest "$manifest_sha256"
```

### Registrér S3 som backupmål

Brug en eksisterende bucket i S3 eller på en S3-kompatibel server som MinIO. Vælg et særskilt prefix til BBHyper. Adgangsnøglen skal kunne læse, liste og skrive objekter i prefixet samt starte, afslutte og afbryde multipartoverførsler. Sletterettighed til testobjekterne giver BBHyper mulighed for at rydde op efter forbindelsesprøven. På en versioneret bucket skal adgangen også kunne læse de arkivversioner, kataloget peger på.

Som superadministrator kan du åbne **Backup og gendannelse**, vælge værten og trykke **Tilføj S3-mål**. Angiv HTTPS-endpoint, bucket, region, præfiks og adgangsnøgler. Tilføj certifikatmyndighed i PEM-format ved privat TLS og et sessionstoken ved midlertidige adgangsnøgler. Tryk **Test forbindelse**. Når værten har bekræftet forbindelsen, angiver du et navn og den private age X25519-gendannelsesnøgle, før du registrerer målet.

Gem en separat kopi af gendannelsesnøglen til brug ved tab af værten. Forbindelsesprøven opretter et kort testobjekt på destinationen. Registrering gemmer adgangs- og gendannelsesmateriale i root-ejede filer på den valgte vært.

For at kræve tidslåste kopier skal du bruge en bucket med Object Lock. Angiv **Object Lock i dage** mellem 1 og 3650, eller brug `immutableDays` i den lokale profil. Adgangsnøglen skal kunne læse bucketens Object Lock-konfiguration, liste og læse versioner samt læse og sætte retention på de konkrete versioner. BBHyper bruger COMPLIANCE-lås og bevarer en længere standardperiode fra bucketen. Brug 0 for at anvende bucketens normale politik. BBHyper viser først en tidslås på en kopi efter at have verificeret de konkrete objektversioner.

#### Registrering fra værtskonsollen

Gem adgangsnøglen i en root-ejet fil med rettighed `0600`. Filen har felterne `accessKey` og `secretKey` samt valgfrit `sessionToken`. Opret eller genbrug en separat age-gendannelsesnøgle. Angiv en root-ejet `caFile` med rettighed `0600`, hvis serveren bruger en privat certifikatmyndighed.

Eksempel på `/root/bbhyper-s3.json` med rettighed `0600`.

```json
{
  "id": "10cc1f7e-09a1-4e31-95cb-b237dee1a0b7",
  "name": "Ekstern S3-backup",
  "endpoint": "https://minio.example.net:9000",
  "bucket": "backups",
  "region": "us-east-1",
  "prefix": "bbhyper/office",
  "credentialsFile": "/root/bbhyper-s3-credentials.json",
  "identityFile": "/root/bbhyper-s3.age-key",
  "caFile": "/root/minio-ca.pem"
}
```

```bash
sudo "$compute" backup s3-test --file /root/bbhyper-s3.json
sudo "$compute" backup s3-register --file /root/bbhyper-s3.json
```

Forbindelsesprøven tester læsning og betinget skrivning, så samtidige uploads bliver behandlet uden overskrivning. `objectLockEnabled` vises, når bucketen har bekræftet sin konfiguration. Arkivers eventuelle låseperiode følger bucketens storagepolitik. Under multipartupload bruger BBHyper én krypteret, midlertidig del ad gangen på værten. Standardstien er `/var/lib/bbhyper`, og den kan vælges med `spoolDirectory`.

Vælg det registrerede S3-mål ved kopiering eller som destination i en backupplan. Gem gendannelsespunktets id og manifestets SHA-256 til verifikation eller gendannelse. Store arkiver bliver synlige i backupmålets katalog, efter værten har downloadet og verificeret arkivet og knyttet den konkrete version til punktet.

```bash
sudo "$compute" backup verify-offsite --repository-id "$s3_repo_id" \
  --id "$point_id" --expect-manifest "$manifest_sha256"
sudo "$compute" backup copy --source-id "$s3_repo_id" --destination-id "$local_repo_id" \
  --id "$point_id" --expect-manifest "$manifest_sha256"
```

## Styr LXC-containere

BBHyper klargør sin lokale LXC-motor ved opstart. Den reserverer 64 adskilte sæt på 65.536 underordnede bruger- og gruppe-id’er. Hvis området overlapper en anden tildeling, stopper klargøringen af LXC, og værtskonsollen viser fejlen med `bbhyper-compute container prepare`. BBHyper bruger cgroups v2, en systemd-enhed pr. container og POSIX-adgangslister på containerlageret `/var/lib/bbhyper-lxc`. Installationsmediet medtager Debians `apparmor`-pakke, som indlæser LXC-profilerne under opstart. På en ældre installation med AppArmor aktiveret i kernen skal pakken være installeret og `apparmor.service` aktiv, før LXC kan starte en container.

Placér en betroet, root-ejet `.tar.gz`-skabelon med nummeriske Linux-ejere og en `/sbin/init` i `/var/lib/bbhyper/container-templates`. Giv pakken et navn som `debian-13.tar.gz`. Arkivets indhold skal starte ved roden af gæstens filsystem. `bbhyper-compute container templates` viser de tilgængelige navne.

I **Driftsoverblik** vælger du **Opret container**, vælger værten og en af dens lokale skabeloner og indtaster et navn. Vælg en administreret container i inventaret for at se de handlinger, dens tilstand tillader. Kilden skal være stoppet før kloning eller sletning. Ved sletning skal du skrive det nøjagtige navn, før BBHyper kan fjerne filsystemet. En infrastrukturoperatør kan styre uprivilegerede containere. En superadministrator kan styre privilegerede containere og skal aktivt bekræfte privilegeret oprettelse og kloning.

**Opgaver** viser, når en handling er sendt til værten eller har et bekræftet resultat. Værten lagrer anmodningen, inden en separat systemd-opgave udfører den. Opgaven fortsætter, hvis browseren eller management mister forbindelsen. En aktiv eller uafklaret opgave reserverer containeren og en eventuel klonekilde. Brug **Genoptag containeropgaven**, hvis BBHyper ikke kan bekræfte udfaldet.

API-klienter med `containers.manage` bruger `POST /api/v1/hosts/{id}/containers` til `create` og `clone`. Brug `POST /api/v1/hosts/{id}/containers/{container}/operations` til `start`, `stop`, `freeze`, `thaw` og `delete`. Send et nyt opgave-UUID i `id` samt `action`. `create` kræver `name` og `template`, mens `clone` kræver `name` og kilde-UUID i `source`. Sletning kræver det nøjagtige `name` og `"confirmed": true`. Privilegeret oprettelse og kloning kræver `"privileged": true`, `"confirmed": true` og tilladelsen `containers.privileged`. Den tilladelse kræves også for øvrige handlinger på privilegerede containere. Genoptagelse bruger `POST /api/v1/jobs/{id}/resume-container`. Skrivehandlinger bruger samme origin og sessionens CSRF-token.

### Brug værtskonsollen

Opret containeren fra værtskonsollen og brug det returnerede UUID i de efterfølgende kommandoer. Nye containere er frakoblet værtsnetværket.

```bash
sudo /usr/lib/bbhyper/bbhyper-compute container create --name Tjeneste --template debian-13
sudo /usr/lib/bbhyper/bbhyper-compute container start --id "$container_id"
sudo /usr/lib/bbhyper/bbhyper-compute container freeze --id "$container_id"
sudo /usr/lib/bbhyper/bbhyper-compute container thaw --id "$container_id"
sudo /usr/lib/bbhyper/bbhyper-compute container stop --id "$container_id"
sudo /usr/lib/bbhyper/bbhyper-compute container clone --source "$container_id" --name Kopi
```

Klonekilden skal være stoppet. En uprivilegeret klon får en separat kopi af containerens filer og et nyt id-område. Brug `container list` til at få UUID’er og tilstand. I webpanelets **Containere** vises både BBHyper-ejede og eksternt administrerede containere.

Vælg kun privilegeret drift for en betroet skabelon. Den giver gæstens root samme bruger-id som root på værten. Oprettelse og kloning i privilegeret tilstand kræver både `--privileged` og `--confirm`.

Slet en stoppet container med `container delete --id "$container_id" --name Tjeneste --confirm`. Det nøjagtige navn skal matche. **Sletning fjerner containerens filer permanent.** Angiv `--operation-id` med et UUID for at kunne gentage samme handling efter et afbrudt svar. En ny handling for samme container afløser en ældre, uafklaret ændring. For oprettelse og kloning bruges målcontainerens UUID som opgave-id.

## Alarmer og notifikationer

**Alarmer** viser tilstanden for værter uden kontakt og job, som er fejlet eller kræver manuel genoptagelse. Panelet samler gentagne observationer af samme åbne hændelse. Værter, der bliver tilgængelige igen, og job, der forlader fejltilstanden, flyttes til **Historik**. En superadministrator eller infrastrukturoperatør kan se og kvittere for alarmer.

Værtsagenten genkender uventede VM-stop via QEMU eller en fejlet systemd-tjeneste. Et normalt stop udløser ingen crashalarm. For det administrerede ISO-lager vises en kritisk alarm, hvis stien eller filsystemet ikke kan læses. Lagerforbruget udløser en advarsel ved 90 % og lukker den ved 85 %.

Ved 90 % gennemsnitlig CPU-belastning over 55–90 sekunder åbner BBHyper en advarsel, som lukkes ved højst 80 %. Hukommelsesalarmen bruger Linux PSI og åbner, når opgaver har ventet på hukommelse i mindst 10 % af tiden målt over 60 sekunder. Den lukkes ved højst 5 %. Efter genstart kræver CPU-alarmen målinger fra samme opstart, og et manglende signal efterlader en eksisterende alarm åben. [Linux Pressure Stall Information](https://docs.kernel.org/accounting/psi.html)

I **Alarmer → Indstillinger** kan superadministratoren planlægge vedligeholdelse for én vært eller hele organisationen. Panelet viser alarmen med vedligeholdelsesstatus, mens levering venter. Når vinduet slutter, kan den fortsat åbne og ukvitterede alarm afleveres. BBHyper springer ventende leveringer over, hvis alarmen afsluttes eller kvitteres, eller hvis kanalen deaktiveres. Et vindue kan sluttes før tid.

Ekstern levering er valgfri. Tilføj en eller flere kanaler i samme visning.

- **SMTP.** Angiv server og port, afsender og modtager. Brug STARTTLS eller implicit TLS med et certifikat, som management stoler på. SMTP AUTH PLAIN er valgfri og kører efter TLS. En lokal relay kan tillades ved at sætte `BBHYPER_NOTIFICATION_SMTP_RELAY` til den præcise værtsadresse og port. Sæt den i Compose-miljøet eller i et systemd-drop-in til `bbh-manager.service` på appliance-installationen. Certifikatkontrollen gælder også den lokale relay.
- **Webhook.** Angiv en offentlig HTTPS-URL. Modtageren får et JSON-objekt med alarmens id, type, alvorlighed, kilde, værts-id, emne-id og første observation. Ved en konfigureret HMAC-nøgle er `X-BBHyper-Signature-256` HMAC-SHA256 af requestens nøjagtige body i formatet `sha256=<hex>`. Brug `Idempotency-Key` til at genkende et gentaget leveringsforsøg. BBHyper følger ingen omdirigeringer.
- **Slack, Microsoft Teams og Discord.** Vælg kanaltypen og indsæt den modtagende HTTPS-webhook. Til Teams skal workflowet acceptere Adaptive Cards fra webhook-URL'en. [Slack Incoming Webhooks](https://api.slack.com/messaging/webhooks) [Microsoft Teams Workflows](https://learn.microsoft.com/en-us/microsoftteams/platform/webhooks-and-connectors/how-to/add-incoming-webhook) [Discord webhooks](https://discord.com/developers/docs/resources/webhook#execute-webhook)

Kanalindstillinger krypteres ved lagring, og URL'er, adgangskoder og signeringsnøgler vises kun ved indtastning. En ny observation kan lægge en leverance til en ny kanal for en stadig åben alarm. BBHyper gemmer leveringskøen i PostgreSQL, genoptager afbrudte leveringer efter genstart og forsøger midlertidigt fejlede leveringer op til fem gange. Efter et leveringsforsøg venter BBHyper mindst 15 minutter, før kanalen kan afsende en ny alarm for samme kilde. En SMTP-modtager eller webhook kan modtage den samme leverance igen, hvis management mister bekræftelsen efter afsendelse.

### Skift den statiske management-gateway fra værtskonsollen

For en fjernvært kan en administrator med adgang til værtsforbindelser vælge værten under **Gæstenetværk** og åbne **Management-gateway**. Brug **Forhåndsvis** til at kontrollere den aktuelle og den nye gateway, og vælg derefter **Prøv gateway i 90 sekunder**. **Gem gateway** sender bekræftelsen gennem en ny godkendt TLS-forbindelse fra managementserveren til værten. Hvis forbindelsen afbrydes, henter panelet status igen, når værten vender tilbage.

Brug den lokale administrator-shell på en installeret vært med én statisk IPv4-default route via ifupdown. Den nye gateway skal ligge på samme subnet. Ændringen bevarer værtens management-IP og agentens certifikat.

1. Kør `sudo /usr/lib/bbhyper/bbhyper-management-gateway preview 192.0.2.1` med den ønskede gateway. Kontrollér enheden, den aktuelle gateway og den nye gateway i svaret. Kopiér værdien under `revision`.
2. Kør `sudo /usr/lib/bbhyper/bbhyper-management-gateway apply 192.0.2.1 --revision REVISION` med den viste revision. Gatewayen testes i 90 sekunder. Kopiér det returnerede opgave-id.
3. Kontrollér fra managementserveren, at den stadig kan nå værten. Bekræft derefter fra den lokale shell med `sudo /usr/lib/bbhyper/bbhyper-management-gateway confirm OPGAVE_ID`. Først ved bekræftelsen gemmes gatewayen i værtens opstartskonfiguration.

Ved manglende bekræftelse gendanner værten den gamle rute automatisk. Kør `sudo /usr/lib/bbhyper/bbhyper-management-gateway status` for at se resultatet, eller brug `rollback OPGAVE_ID` til at tilbageføre en ventende ændring med det samme. En genstart under prøveperioden bruger den oprindelige netværkskonfiguration.

## Første VM fra den lokale konsol

Placér et godkendt ISO-medie i `/var/lib/bbhyper/content/iso`. Compute-motoren bruger samme konfiguration, når en VM genstartes.

```bash
sudo /usr/lib/bbhyper/bbhyper-compute define --name linux-test --vcpus 2 \
  --ram 2048 --disk 20 --iso linux.iso
sudo /usr/lib/bbhyper/bbhyper-compute start <vm-uuid>
sudo /usr/lib/bbhyper/bbhyper-compute status <vm-uuid>
```

Sæt den ønskede VM’s UUID ind fra outputtet af `define`. Foretag yderligere installationstest efter [milepæl 1](ROADMAP.md).

### Ubuntu Server 24.04 Autoinstall fra værtskonsollen

Brug et officielt Ubuntu Server 24.04 amd64-ISO i det lokale ISO-lager og SHA256 fra Canonicals signerede liste. Gem en JSON-profil med rettigheder `0600`. Profilen bruger `hostname`, `username`, `timezone` og mindst en af `passwordHash` og `sshKeys`. Generér værdien til `passwordHash` med `openssl passwd -6`, og angiv offentlige SSH-nøgler som en liste. [Kontrollér Ubuntu-mediet](https://documentation.ubuntu.com/security/software-integrity/image-verification/)

```bash
sudo /usr/lib/bbhyper/bbhyper-compute define --name ubuntu-test --vcpus 2 \
  --ram 4096 --disk 24 --iso <ubuntu-server-iso> --iso-sha256 <verificeret-sha256> \
  --ubuntu-profile <privat-profil.json>
sudo /usr/lib/bbhyper/bbhyper-compute start <vm-uuid>
sudo /usr/lib/bbhyper/bbhyper-compute ubuntu-status <vm-uuid>
```

Installationen bruger gæstens nye VirtIO-disk og et privat NoCloud-medie. Denne vej kører uden gæstenetværk og bevarer den lokale kildes ISO. `verified` betyder, at den installerede gæst bekræftede første opstart fra systemdisken. Den samme status ses under VM’ens detaljer i inventaret.

## Docker i BBHyper

Åbn **Docker** og vælg **Opret Docker-vært**. Du skal kunne læse inventaret, administrere containere og åbne værtskonsollen som root. Oprettelse kræver også ret til at oprette VM’er. Brug en opdateret vært med understøttelse af Docker-profilen. Eksisterende LXC-gæster forbliver i **LXC**.

1. Importér et ubrugt Debian- eller Ubuntu-cloud-image i QCOW2- eller RAW-format med NoCloud. Sørg for plads til Docker-images og data på systemdisken. Angiv en offentlig SSH-nøgle og vælg en portgruppe med DNS og adgang til distributionsarkivet.
2. Start VM’en. Cloud-init installerer distributionens `docker.io` og `qemu-guest-agent` og starter tjenesterne. BBHyper bruger gæsteagentens lokale kanal. Docker-motoren skal ikke lytte på en TCP-port.
3. Vælg VM’en under **Docker** og tryk **Opdatér**. Ved installationsfejl kan du kontrollere `cloud-init status --long` og `systemctl status docker qemu-guest-agent` inde i VM’en.
4. Vælg **Tilføj container**. Eksempelvis kan du angive `web`, `nginx:alpine`, VM-port 8080 og containerport 80. En angivet port offentliggøres på VM’ens netkort. BBHypers NAT opretter ingen portviderestilling til VM’en. Vælg et tilgængeligt LAN, hvis andre maskiner skal kunne nå tjenesten.
5. Angiv eventuelt en navngivet volumen og en absolut mappe i containeren. **Fjern** kræver en stoppet container og en bekræftelse. Volumener bevares, mens containerens eget skrivbare lag slettes.

Et stort image kan tage længere end panelets svartid. Opdatér status før du gentager en handling. Vælg betroede images. Alle administratorer med adgang til Docker-værten kan se dens containere og de seneste 100 loglinjer. Undgå hemmeligheder i loggen.

Åbn **Flere porte, lager, miljøvariabler og genstart** for flere bindinger. Skriv én pr. linje, eksempelvis `8443:443/tcp`, `5353:53/udp`, `config:/config` eller `TZ=Europe/Copenhagen` i de respektive felter. Grænsen er 16 porte, 16 volumener og 32 variabler. Miljøvariabler kan læses i VM’en og er uegnede til adgangskoder.

## Kontrollér netværket før en flytning

Vælg en visning med begge værter, åbn **Netværk → Topologi** og vælg kildeværten over kortet. Vælg derefter VM og målvært. Sammenligningen viser portgrupper, VLAN-generation, NAT, tagging, link og MTU for hvert tilknyttet netkort. Ukendte uplinks kan være tilsigtet på et net med VXLAN. Kontrollér i så fald tunnelens aktuelle status under **VXLAN**. Sammenligningen er rådgivende og tester ingen pakker mellem værterne.

## Reservér en statisk IPv4-adresse

1. Åbn **Netværk → IP-adresser** med adgang til portgruppeadministration. Vælg **Ny adressepulje**, eller udfyld den første pulje. Angiv VLAN, undernet med præfikslængde, første og sidste adresse samt DNS. En eventuel gateway skal være i undernettet og uden for puljen.
2. Hold intervallet uden for eksterne DHCP-puljer og eksisterende statiske tildelinger. BBHyper deler adresseregisteret på tværs af organisationens værter pr. VLAN. Tallet for ledige adresser viser frie pladser i registeret. Ved reservation og joboprettelse kontrolleres også kendte adresser fra VM’ernes primære og ekstra netkort. Ukendte enheder og eksterne DHCP-leases kan ikke ses.
3. Vælg en online vært med den ønskede portgruppe, skriv VM-navnet og reservér adressen. Den lokale NAT-gruppe med egen DHCP er undtaget.
4. Brug samme vært, navn og VLAN i VM-guiden. Ved cloud-init eller automatisk Ubuntu-installation skal du vælge **Hent reservation** under **Netværk**. Kontrollér IPv4, gateway og DNS før du opretter gæsten. Tildeling fra en pulje kræver både VM-oprettelse og portgruppeadministration.
5. Når VM’en slettes gennem BBHyper, bliver reservationen ledig til samme navn. Vælg **Frigiv** og bekræft for at gøre adressen tilgængelig for andre navne. En fejlet oprettelse kan først frigives efter en nyere observation fra en tilgængelig vært, hvor VM’en ikke findes. Et job med uafklaret resultat beholder reservationen. En pulje kan kun fjernes, når alle reservationer er frigivet.

## Docker i webpanelet

Vælg Docker, og opret en dedikeret Linux-VM med cloud-init, netværk og SSH-nøgle. Gæsten skal kunne hente Docker og QEMU-gæsteagenten ved første opstart. Vælg Opdatér, når pakketilføjelsen er færdig. Docker kører i VM’en. Angiv VM’ens IP-adresse og den publicerede port for at nå appen.

Brug **Tilføj container** til et nyt image, eller vælg **Lokale images** og **Brug image** for at genbruge det præcise SHA-256-ID uden download. CPU angives i procent af én virtuel kerne. 150 svarer til halvanden kerne. RAM angives i MiB. Tomme felter lader VM’ens egne grænser gælde. Brug navngivne volumener til vedvarende data, og undlad hemmeligheder i miljøfelterne.

Stop en container før fjernelse. Lokale ændringer i containerens skrivbare lag går tabt. Navngivne volumener og images bevares. Fjern et ubrugt image separat fra **Lokale images**. Docker kan afvise fjernelsen, hvis flere tags eller en stoppet container stadig refererer til samme ID. BBHyper bruger ikke tvungen sletning.

## EVPN på et dedikeret gatewaypar

Brug én isoleret Linux-gateway pr. side med FRRouting, zebra, bgpd, iproute2 og BBHypers compute-værktøj. Brug kun et administreret, betroet transportnet. Begge endepunkter skal have direkte IPv4-forbindelse og mindst 1550 byte MTU. Hold managementforbindelsen separat. Denne konfiguration bruger samme private AS på begge sider og en separat Linux-bro pr. VNI.

På den første gateway kan du danne konfigurationen og oprette broen sådan. Byt om på adresserne på den anden gateway.

```bash
gateway=(/usr/lib/bbhyper/bbhyper-compute network evpn)
params=(--local 192.0.2.1 --peer 192.0.2.2 --asn 65020 --vni 7020)
"${gateway[@]}" config "${params[@]}"
"${gateway[@]}" up "${params[@]}"
```

Indlæs den viste BGP-konfiguration i den dedikerede FRRouting-instans efter gennemgang. Den annoncerer alle lokale VNI’er i denne instans. Brug kun én konfiguration pr. gatewaypar. Gentag up for yderligere VNI’er. Forbind kun det tilhørende gæstenets separate adgangsport til bbebr7020. Kommandoen overtager ingen eksisterende kort og ændrer ikke FRR-filer. Broerne er midlertidige og skal genskabes ved opstart. Kør ikke en eksisterende punkt-til-punkt-tunnel og EVPN på samme segment.

Kontrollér ruter med `vtysh -c 'show bgp l2vpn evpn'` og adresser med `bridge fdb show dev bbevx7020`. Ved nedtagning skal du først frakoble adgangsporten, køre `"${gateway[@]}" down "${params[@]}"` og fjerne BGP-konfigurationen, når sidste VNI er væk. Se [FRRouting om EVPN](https://docs.frrouting.org/en/latest/evpn.html).

### Firewall på udvalgte porte

Gem hele værtens ønskede regelsæt i policy.json. Erstat eksemplets port med Docker-containerens aktuelle veth på værten. Brug kind vm med gæstens TAP-navn eller host med værtens kortnavn til andre porte.

```json
{"version":1,"cluster":[],"host":[],"ports":[{"kind":"container","device":"veth1234567","rules":[{"direction":"out","action":"drop","protocol":"tcp","port":25}]}]}
```

```sh
bbhyper-compute network firewall preview < policy.json
bbhyper-compute network firewall check < policy.json
bbhyper-compute network firewall apply < policy.json
```

Første match gælder i rækkefølgen klynge, vært, port. Retningen er set fra gæsten for vm og container og fra værten for host. Øvrig trafik tillades af denne tabel. Andre tabeller, herunder beskyttelse mod falske afsenderadresser, gælder stadig. Kontrollér adgangen til administration via en separat konsol før aktivering.

Aktivering udskifter hele netdev-tabellen bbh_scoped i én nft-transaktion. Gem den tidligere fil til tilbagerulning. Kommandoen `bbhyper-compute network firewall remove` fjerner hele denne tabel. Fordel selv klyngereglerne til alle berørte værter og tilpas portlisten på hver vært. Kontrollér portnavne og genanvend filen efter genstart eller genskabelse af en port.

For en klynge kan samme fil bruges på flere værter. Her afviser begge værter udgående SMTP, også når en lokal regel tillader trafikken.

```json
{"version":1,"cluster":[{"direction":"out","action":"drop","protocol":"tcp","port":25}],"nodes":[
  {"name":"east","ports":[{"kind":"host","device":"ens3"}]},
  {"name":"west","ports":[{"kind":"host","device":"ens4"}]}
]}
```

Brug `bbhyper-compute network firewall check --node east < cluster.json` på east og tilsvarende med west på west. Alle medlemmers regler valideres, og den valgte værts porte kontrolleres lokalt. Når alle kontroller er bestået, gentages kommandoerne med apply. Aktivering og tilbagerulning er separate pr. vært. Hvis en vært fejler, genanvendes den tidligere fil på de værter, som allerede har skiftet.

### Se effektive rettigheder fra kommandolinjen

Byg klienten fra kildekoden på en administrationsmaskine med Go. Brug BBHypers HTTPS-adresse med et betroet certifikat. Eksemplet bruger Bash og læser adgangskoden uden at vise den. Undlad shell-sporing under login.

```bash
go build -o ./bbhyper-access ./backend/cmd/bbhyper-access
(
  set +x
  read -rsp 'Adgangskode: ' password || exit 1
  echo >&2
  printf '%s\n' "$password" | ./bbhyper-access --server https://bbhyper.example.org --user admin
)
```

Resultatet er JSON med bruger-id, organisations-id og aktuelle rettigheder. Tilføj `--search brugernavn` for at søge i organisationens brugerkatalog. Det kræver læseadgang til brugere. Klienten følger ingen omdirigeringer og gemmer ingen session på disk. Den logger ud efter opslaget og giver fejl, hvis udlogning ikke kan bekræftes.

### Eksportér et krypteret gendannelsespunkt til et monteret medie

Brug et separat, betroet filsystem med sekventiel skrivning, genlæsning, synkronisering af mapper og atomisk omdøbning uden overskrivning. Kontrollér enheden med `findmnt -M /mnt/export -o ID,SOURCE,FSTYPE,TARGET`. Hent derefter den opstartsbundne identifikator med `bbhyper-compute backup offsite-mount /mnt/export`, og gem værdien som `mount_id`. Den kræver STATX_MNT_ID_UNIQUE. Brug ikke det korte nummer fra findmnt. Et nyt medie eller en genmontering kræver ny kontrol. Opbevar nøgle og kilde adskilt fra eksportmediet.

```bash
bbhyper-compute backup offsite-export --repository /srv/backup --mount /mnt/export --mount-id "$mount_id" \
  --identity /etc/bbhyper/offsite.age-key --id "$point" --expect-manifest "$digest"
bbhyper-compute backup offsite-import --repository /srv/recovery --archive "/mnt/export/$point.bbh.age" \
  --identity /etc/bbhyper/offsite.age-key --id "$point" --expect-manifest "$digest"
```

Brug punktets UUID og manifestets SHA-256 fra kildekataloget. Eksporten dekrypterer og kontrollerer den skrevne kopi før publicering. Gentagelse kontrollerer en eksisterende kopi og afviser afvigelser. Et afbrudt værtsforløb kan efterlade en skjult .partial-fil. Et råt bånddrev er ikke en filsystemdestination. To virtuelle kassetter er afprøvet med LTFS-referencedriverens filmodul. Fysisk LTO-udstyr er ikke verificeret.

### Krypteret datastrøm til et eksternt båndprogram

Båndprogrammet skal gemme præcis én datastrøm pr. punkt og returnere alle byte uden ekstra udfyldning. Det håndterer drev, position, medieskift, skrivebeskyttelse og afslutning af skrivningen. Først når programmet har bekræftet skrivningen, og en separat tilbagelæsning har bestået, er kopien verificeret. Gem punkt-ID, manifestets SHA-256 og mediets identifikation separat. Hold den private nøgle adskilt fra mediet.

Eksemplet bruger Bash. Erstat funktionerne `skriv_punkt` og `læs_punkt` med båndprogrammets kommandoer. De skal henholdsvis læse standardinput og skrive til standardoutput. Kontrollér returstatus på hele røret ved hvert trin. Brug et initialiseret gendannelseslager.

```bash
set -eo pipefail
opts=(--identity /etc/bbhyper/offsite.age-key --id "$point" --expect-manifest "$digest")
bbhyper-compute backup stream-export --repository /srv/backup "${opts[@]}" | skriv_punkt "$point"
læs_punkt "$point" | bbhyper-compute backup stream-verify "${opts[@]}"
læs_punkt "$point" | bbhyper-compute backup stream-import --repository /srv/recovery "${opts[@]}"
```

Eksport kræver et rør. Verifikation kræver intet lokalt lager. Import kontrollerer et eksisterende punkt ved gentagelse. Den virtuelle prøve omfatter datastrømmen og udelader fysisk drevstyring.

#### Arkiv på monterede medier under udvikling, krav 072 og 077

Opret som root `/etc/bbhyper/data/daily.json` med rettigheder 0600. Brug en separat monteret mappe pr. medie. I roden af hvert medie skal filen `.bbhyper-label` indeholde den tilsvarende nøgle fra `volumes`. Begge medier i eksemplet skal være monteret samtidig.

For ét udskifteligt drev med monterede filsystemer, eksempelvis LTFS, kan `volumes` erstattes med `"drive":"/mnt/ltfs","labels":["a","b"],"wait_seconds":900,"catalog_label":"b"`. Montér det efterspurgte medie, når værktøjet beder om det. Det læser mærkningen og holder monteringen åben under brug. Vælg `catalog_label` svarende til sidste medie i det aktuelle sæt ved kataloggendannelse. Tag også backup af det lokale katalog. Hvis det mangler, bruges `bbhyper-compute data recover-catalog daily PUNKT-UUID MANIFEST-SHA256`. Gendannelse kræver den oprindelige identitet, korrekt manifest og alle medier. Værktøjet foretager ingen rå skrivning til bånddrev og styrer ikke en fysisk robot.

```json
{
  "name": "daily",
  "identity": "/etc/bbhyper/offsite.age-key",
  "repository": "/srv/backup",
  "restore": "/srv/recovery",
  "volumes": {"tape-a": "/mnt/a", "tape-b": "/mnt/b"},
  "volume_bytes": 1073741824,
  "limits": {"jobs": 1, "bytes": 10485760, "ops": 80, "job_bytes": 5242880, "job_ops": 40}
}
```

Kør `bbhyper-compute data archive daily "$point" "$digest"` med samme punkt-id og manifest som ovenfor. Brug `verify` for at kontrollere arkivet kan læses og `restore` for at importere det i gendannelseslageret. Gem en separat sikkerhedskopi af `/var/lib/bbhyper/data-services/catalog/daily` og beskyt nøglen. Hvert punkt kan bruge højst `volume_bytes` pr. medie. Tidligere punkter bevares, så kontrollér den ledige plads.

Grænserne gælder for dataoverførsel gennem denne kommando på én vært. `bytes` og `ops` angiver byte og blokoverførsler pr. sekund for profilen. `job_bytes` og `job_ops` gælder pr. job. Sæt `jobs` højere for parallel kontrol og gendannelse af forskellige punkter. Én arkivskriver ad gangen styrer rotationen. Grænserne omfatter også læsning af kontrolsummer. Monter hvert medie på sit eget filsystem. Fysiske drev og automatiske medieskift er ikke afprøvet.

### Direkte og arvet læseadgang

Vælg Administration → Brugere og rettigheder, vælg en aktiv konto og tryk Vis adgang. Søg efter navn, type eller id. En direkte læserolle på en klynge omfatter også dens værter og deres aktuelle ressourcer. Fjernelse af direkte adgang ændrer ikke arvede roller. En konto med organisationsdækkende læseadgang bevarer den adgang. Vælg en organisationsrolle uden inventory.read, hvis kun udvalgte grene skal være synlige.

Ved login uden global inventaradgang viser panelet kun de tildelte ressourcers type, navn, id og læseroller. Samme visning findes på GET /api/v1/identity/access og med `bbhyper-access --inventory`. Den lokale rolle giver ingen adgang til den fulde værtsoversigt eller til handlinger som start, stop og sletning.

### Delegeret VM-styring

Vælg en konto under Brugere og rettigheder, åbn Vis adgang, og vælg Giv VM-styring. Operatørrollen giver læseadgang til den valgte gren og mulighed for at starte, lukke, genstarte, pause, genoptage eller gennemtvinge stop af dens VM’er. Styring på en gren omfatter også VM’er, der senere flyttes ind under den. Vælg en enkelt VM for at afgrænse adgangen til netop den inventarpost. En tidligere tildeling uden særskilt godkendelse af styring giver fortsat kun læseadgang i grenen.

Ressourceadgang viser VM-status og brugerens seneste delegerede opgave. Vælg Opdatér status efter en ændring. Fjern VM-styring fjerner den direkte operatørrolle på det valgte niveau. Adgang fra andre niveauer gælder fortsat. Opgaver, som afventer afsendelse, kontrollerer adgangen igen. En handling, der allerede er sendt til værten, kan ikke trækkes tilbage ved at fjerne rollen.

### Opdater en klynge i rækkefølge

Klargør og planlæg samme version på alle klyngens værter. Vælg Opdatér én vært ad gangen i Opdateringscentret. Bekræft rækkefølgen. Vedligeholdelsesvinduet skal omfatte alle værter i planen. Klyngen skal have mellem 2 og 128 værter. En anden aktiv eller pauset plan i klyngen blokerer en ny plan.

Management gemmer planen og hver operations identitet i PostgreSQL. Efter genstart kontrolleres den installerede version og den tilhørende kvittering. Ukendt tilstand, tab af rettigheder, aktive gæster eller 30 minutter uden fremdrift sætter planen på pause. Flyt eller luk aktive gæster efter den aftalte driftsprocedure inden genoptagelse. Ingen gæster lukkes automatisk. Ved fejl i installationen eller ændring af plan eller klyngemedlemskab skal forløbet undersøges og godkendes på ny. Stop udrulning afbryder de resterende trin. En genstart, der allerede er afsendt, kan stadig gennemføres.

### ACME til webpanelets DNS-navn

På en managementvært med Certbot og den aktuelle Nginx-konfiguration kan root aktivere HTTP-01. DNS-navnet skal pege på værten, og certifikatudstederen skal kunne nå port 80 under valideringen. Installationen åbner ingen firewallporte. Brug en autoritet, som systemet har tillid til.

1. Gem ét DNS-navn med små bogstaver i `/etc/bbhyper/acme-domain`.
2. Gem `/etc/bbhyper/acme.json` med rettigheder 0600. Angiv udstederens HTTPS-URL, en kontaktadresse og eksplicit accept af udstederens vilkår efter gennemlæsning. Eksempel med en intern udsteder
   `{"directory":"https://ca.example.org/dir","email":"admin@example.org","agree_tos":true}`
3. Kør `/usr/lib/bbhyper/bbhyper-compute web-acme enable`. Første udstedelse skal lykkes, før timeren aktiveres. Kontrollér `systemctl status bbh-acme.timer`. Timeren kontrollerer fornyelse to gange dagligt med tilfældig forsinkelse.
4. Brug `journalctl -u bbh-acme.service` ved fejl. `web-acme renew` kontrollerer manuelt. `web-acme disable` fjerner DNS-lytteren og standser timeren. Konto og nøgler bevares under `/var/lib/bbhyper/web-acme`.

DNS-navnet bruger en separat TLS-konfiguration. Værtens IP-adresse og nodeindmelding beholder det oprindelige certifikat. Første skift fra IP til DNS kræver login på det nye domæne. Fornyelse på samme domæne genindlæser kun Nginx.

### Midlertidigt lager under livebackup

For planlagte livebackups af QCOW2-diske kan root vælge et separat monteret lager pr. VM. Find lagerets id med `bbhyper-compute backup restore-data-stores`. Vælg lager med `bbhyper-compute backup-scratch set VM-UUID LAGER-ID`. Kontrollér valget med `bbhyper-compute backup-scratch status VM-UUID` og gendan standarden med `bbhyper-compute backup-scratch clear VM-UUID`. Ændringer gælder fra næste optagelse. Brug en hurtig disk med plads til alle virtuelle diske samt metadata.

Et konfigureret lager skal være tilgængeligt og have et andet filsystem end kilde og backupmål. Der tillades én aktiv optagelse pr. midlertidigt lager. Arbejdsfilerne har ingen filnavne og frigives, når sidste åbne filreference lukkes. Slet kun VM’ens konfigurationsfil for igen at bruge backupmålets arbejdsområde ved næste backup. Forkert konfiguration giver fejl. En separat disk garanterer ikke hurtigere backup.

### Backupområder

Brug et separat lokalt backupmål for hvert område. En administrator med `roles.manage`, `users.read`, `backups.read` og `backups.retention` vælger målet i **Backup og gendannelse → Adgang til dette backupmål**. Søg efter kontoen og vælg læseadgang eller styring af opbevaring. Sidstnævnte giver adgang til udløb, beskyttelse og oprydning. Giv kun denne rolle til personer, der må slette udløbne punkter.

Direkte adgang gælder én kombination af organisation, vært og backupmål. En bruger uden global backupadgang ser sine områder under **Mine backupområder**. En overordnet organisationsrolle gælder fortsat, så brug en rolle uden globale backuprettigheder til afgrænsede brugere. Fjernelse af direkte adgang standser fremtidige planlagte kørsler for brugeren, hvis ingen anden ret gælder. Allerede godkendte job kan fortsætte.

`GET /api/v1/backup-namespaces` viser tildelinger. Administratoren kan bruge `PUT` med `hostId`, `repositoryId`, `userId` og `level`. Angiv `reader`, `retention` eller `none`. Tildelinger giver ingen rettigheder til VM-konsol, gendannelse eller registrering af nye backupmål.

### Selvbetjening af virtuelle maskiner

Åbn en aktiv konto under lokale brugere og vælg **Selvbetjening og VM-kvoter**. Administratoren skal have både `roles.manage` og `vms.create`. Angiv en samlet kvote for vCPU, MiB RAM og GiB systemdisk. Vælg vært, ISO fra biblioteket, størrelse og netværk. Kontrollér valget af utagget LAN eller frakoblet netkort før godkendelse.

På oversigten kan brugere uden `vms.create` bestille fra deres godkendte skabeloner. Brugeren vælger kun navn og skabelon. Værten kontrollerer ISO-revision og portgruppe ved bestilling. Godkendelsen giver ingen ekstra konsolrettigheder. Andre roller gælder fortsat, så undlad at tildele almindelige oprettelsesrettigheder til konti, der skal være kvotebegrænsede.

Bestillingen reserverer ressourcer med det samme. En genprøvning med samme bestillings-id tæller kun én gang. En fjernet godkendelse blokerer nye bestillinger. Hvis første forsøg afvises før oprettelse på grund af manglende eller ændret ISO eller portgruppe, frigives kvoten automatisk. Andre bestillinger beholder deres reservation indtil bekræftet sletning af VM og disk, også ved en uafklaret startfejl. Kvoten måler bestilte ressourcer og omfatter ikke senere administratorændringer.

### Live Restore på en isoleret vært

Under udvikling. Prøven understøtter et lokalt, blokindekseret punkt med én BIOS-systemdisk, VirtIO og portabel CPU. Start i en tom, privat mappe på et lager med plads til hele disken.

```sh
bbhyper-compute backup live-restore --repository-id "$REPO" --id "$POINT" --expect-manifest "$SHA256" --target /var/lib/bbh-recovery-01
```

Processen kører i forgrunden med frakoblet gæstenet. Brug serielforbindelsen `run/serial` i destinationsmappen. Kilden er skrivebeskyttet. Hvert læst stykke kontrolleres mod det godkendte indeks. Nye writes lander kun i den nye QCOW2-disk. Bevar kilden og brug samme mappe og manifest ved afbrudt materialisering. Frigiv først backup efter bekræftet tilstand `independent` og gæstens nedlukning. Efter nedlukning kan du importere `disk.qcow2`. En fil med navnet `pending-…` må ikke importeres.

### Begræns belastning fra backupjob

På den udførende vært kan administratoren oprette `/etc/bbhyper/backup-limits/<lager-UUID>.json` for hvert registreret lager. Brug for eksempel følgende indhold.

```json
{"jobs":2,"bytes":52428800,"ops":250,"job_bytes":31457280,"job_ops":150}
```

`jobs` begrænser antallet af samtidige job. `bytes` og `ops` angiver byte og logiske overførsler pr. sekund for lageret. `job_bytes` og `job_ops` gælder det enkelte job. Blokke på op til 4 MiB kan ankomme samlet. En overførsel kan medføre flere fysiske diskoperationer. Ved kopiering gælder begge lagres grænser. Kontrolsummer og verificering tæller også. Indstillingerne læses ved start af et administreret job til oprettelse, kopiering, kontrol eller gendannelse af VM. En fil med ufuldstændige grænser afvises. Uden fil kører lageret uden begrænsning. Hver vært koordinerer sine egne processer gennem låse i `/run`.

### Krypteret VM-lager

En administrator kan oprette et nyt LUKS2-lager under `/var/lib/bbhyper/encrypted-stores`. Hvert lager bruger en separat UUID og en versioneret nøgle fra en ekstern KV v2-tjeneste. Angiv `endpoint` som `https://<udbyder>/v1/secret/data/bbhyper` og `token` med læseadgang til den relevante nøglesti i `/etc/bbhyper/key-provider.json`. Filen skal tilhøre root med rettigheder 0600. Angiv eventuelt `ca` med stien til udbyderens CA-certifikat. Gem hos udbyderen feltet `key` med 32 tilfældige byte kodet som base64 på stien `bbhyper/<lager-UUID>`. Hold nøglebackup adskilt fra værten.

```sh
bbhyper-compute encrypted-store create "$STORE_UUID" --version 1 --gib 32
bbhyper-compute encrypted-store status "$STORE_UUID"
bbhyper-compute encrypted-store rotate "$STORE_UUID" --version 2
bbhyper-compute encrypted-store close "$STORE_UUID"
bbhyper-compute encrypted-store open "$STORE_UUID"
```

Vælg det monterede `sealed-<lager-UUID>` i VM-guiden. Pladsen reserveres ved oprettelse. Gentag `create` med samme UUID, nøgleversion og størrelse efter afbrydelse. Et færdigformateret, endnu ikke registreret lager kan genbruges efter kontrol af nøgle, filstørrelse, tilknytning og begge UUID’er. Ved uafklaret status skal den afbrudte fil undersøges, før der fortsættes. Opret først den nye version hos udbyderen. Rotation udskifter adgangsnøglen til LUKS uden at genskrive gæstens disk. Ved afbrydelse gentages rotation med samme version. Slet aldrig tidligere nøgler, som stadig kræves af arkiverede kopier. Stop brugerne af lageret før lukning. Efter genstart åbnes lageret før de tilknyttede VM’er. Krypteringen dækker kun diske på det valgte lager. Kopier, RAM, eksporter og snapshots uden for lageret kræver separat beskyttelse.

### Eksterne lagre

Registrér et allerede monteret NFS-, SMB-, iSCSI-, Fibre Channel- eller RBD-lager. Brug henholdsvis `nfs`, `smb`, `iscsi`, `fc` og `rbd`. Vælg et særskilt monteringspunkt uden symbolske links. SAN-lager skal være formateret og monteret af administratoren. Kun filsystemer med korrekt koordinering må deles mellem skrivende værter.

Til Ceph RBD skal kernelklientens mapping og den tilhørende VM-disk være monteret på den skrivende vært. Anvend et replikeret pool med en placering, der passer til klyngens fejldomæner. Brug `/etc/ceph/ceph.conf` og en separat læseidentitet `client.bbh-observer` med rettigheder til klyngestatus i `/etc/ceph/ceph.client.bbh-observer.keyring`, ejet af root med rettigheder 0600. Ved manglende læseadgang eller afvigende klynge-id viser panelet ukendt tilstand. Kapacitet og forbindelse vises separat. Overvågning kan ikke erstatte Ceph-administration eller sikre eksklusiv montering af ext4.

```sh
bbhyper-compute storage-link register kontor nfs /mnt/kontor
bbhyper-compute storage-link check kontor
bbhyper-compute storage-link forget kontor
```

Registrering og kontrol opretter en tilfældig prøvefil på 4 KiB, synkroniserer, læser og fjerner den igen. En manglende montering eller forkert kildetype afvises før skrivning. Under Lager vises op til 32 registreringer. Den løbende kontrol læser kapacitet og kildeidentitet. En afbrudt kontrol kan vise utilgængelig status efter 30 sekunder. `forget` fjerner kun registreringen. Brug den eksisterende NFS- eller SMB-guide til at oprette et backupområde med egne loginoplysninger.

### Dedikeret PCI-enhed til en VM

På en separat Linux-vært med IOMMU kan en administrator reservere én isoleret funktion til en stoppet VM uden klyngeejerskab. Funktionen skal være alene i sin IOMMU-gruppe. Brug en dedikeret GPU bundet til `vfio-pci`, en eksisterende medieret GPU med `vfio-pci`-API eller en dedikeret netværks-VF. Værtens opstartsgrafik afvises. Gæsten skal have den korrekte driver og eventuel leverandørlicens. Direkte netværksfunktioner går uden om den virtuelle switch. Konfigurér derfor trafikadskillelse på PF og den fysiske switch.

```sh
bbhyper-compute pci create-vfs "$PF_BDF" 2
bbhyper-compute pci attach "$VM_UUID" vf "$VF_BDF"
bbhyper-compute pci show "$VM_UUID"
bbhyper-compute pci detach "$VM_UUID"
```

`create-vfs` er kun for en dedikeret PF uden eksisterende VF’er. Gentagelse med samme antal kontrollerer den registrerede gruppe. Efter stop og `detach` af alle reservationer kan `bbhyper-compute pci remove-vfs "$PF_BDF"` fjerne gruppen. Ændringer af virtuelle funktioner, driver eller IOMMU-grupper afviser fjernelsen. Hvis en driver afviser oprettelsen, kontrollér de faktisk oprettede funktioner før en ny handling. Ved GPU vælges `gpu` og PCI-adressen. Ved medieret GPU vælges `vgpu` og enhedens UUID. På en vært med kompatibel mdev-driver opretter `bbhyper-compute pci create-vgpu PCI-ADRESSE TYPE UUID` instansen. Brug type-mappens navn fra `mdev_supported_types` og en ny UUID. Linux-referencedriverens `mdpy` accepteres desuden som virtuel forælder til laboratoriebrug. Genbrug samme kald ved genstart. Efter `detach` kan `bbhyper-compute pci remove-vgpu UUID` fjerne en instans oprettet af BBHyper. Grafikkort uden funktionsnulstilling forbliver knyttet til samme VM-id efter frigivelse af driftsadgangen. Tilstanden i `/etc/bbhyper/pci/gpu-owners` overlever genstart. Brug dedikeret hardware mellem tillidsdomæner, da en PCI-nulstilling ikke garanterer sletning af grafikhukommelse. Ingen automatisk ændring af værtens eksisterende drivertildeling. Start kontrollerer gruppen og identiteten igen. Driftsadgangen fjernes efter stop. Reservationen gælder til `detach` og forhindrer sletning af VM’en. Opret de samme virtuelle funktioner på værten før VM-start efter genstart. Hardwareprøver udestår.

## Gendan en VM fra et snapshot

Åbn **VM → Snapshots**. Vælg tidspunktet under **Bevarede generationer** og kontrollér kilde og tidspunkt. Stop kilde-VM’en normalt. Opdatér generationerne når den er stoppet. Samme valg findes ved en snapshotplan i backupvisningen.

- **Ny VM** er standard. Skriv et ledigt navn, og vælg **Gendan som ny VM**. Der oprettes en separat, stoppet VM med frakoblet netværk. Vælg netværk og kontrollér eventuelle statiske adresser i kopien, før original og kopi sættes på samme LAN.
- **Denne VM** erstatter den aktuelle systemdisk og gendanner den gemte firmwaretilstand. Senere ændringer på den aktive disk går tabt. Tag først en uafhængig backup af data du skal beholde. Skriv navnet på den valgte VM, og vælg **Gendan denne VM**. VM-id, netværk, den nuværende hardwareopsætning og bevarede interne snapshots følger med. Værten klargør en separat diskkopi, så der skal være ledig plads. Skifter du generation, skal navnet indtastes igen.

Udskiftning kræver en opdateret vært, rettighederne `backups.restore` og `vms.delete.disk`, en stoppet fritstående VM med lokal QCOW2-systemdisk, kompatibel størrelse og firmware, ingen ekstra diske og ingen slettebeskyttelse. Brug en separat kopi ved tvivl. Et snapshot indeholder ikke en kørende RAM-session. Se status under **Opgaver**. Efter Fuldført skal du starte VM’en, se efter normal opstart i Konsol, kontrollere gæsteagent og IP og åbne den ønskede tjeneste. Hvis en afbrudt udskiftning kræver kontrol, genoptag samme job, så værten kan kontrollere den gemte udskiftning.

## Importér en VM fra din computer eller en URL

1. Opdatér både panel og destinationsvært. Vælg **Importér VM**, giv kopien et nyt navn og vælg en tilgængelig vært. Du skal have `vms.create` samt `media.import` til overførsel.
2. Vælg **Diskkilde** og en selvstændig diskfil eller et direkte offentligt HTTPS-link. Vælg korrekt format og **Overfør og kontrollér**. En opdelt VMDK skal først samles. En ISO er installationsmedie. Brug **Opret VM** til den.
3. Under **Lager** kan du også skrive navnet på en eksisterende fil i `/var/lib/bbhyper/content/disk-import`. Gem det viste uploadnavn til genbrug. Afsæt plads til både den bevarede kilde og den nye disk.
4. Sammenlign RAM, vCPU, diskcontroller og firmware med originalen. Vælg SATA hvis der mangler VirtIO-drivere. Start kopien på et isoleret net, hvis originalen har fast IP og stadig kører. Kontrollér opgaven og første opstart i konsollen.

## Skift til privat kildekode med fortsatte panelopdateringer

1. Mens kildekoden er offentlig, klargør ejeren et separat offentligt `skovhuus1/BBHyper-Updates` med egen `main` og kun en kort README. Kopiér ingen historik fra kildekoden. Opdateringsfilerne er offentligt tilgængelige. Panelet viser BBHyper, men en netværksadministrator kan se downloadadressen.
2. Begræns udgivelsestokenet til dette ene distributionsrepo med Contents read/write. Gem det i kilderepoets Actions-miljø `bbh-release` som `BBHYPER_UPDATES_TOKEN` og sæt miljøvariablen under Variables `BBHYPER_DISTRIBUTE_UPDATES=true`. Ingen kunde skal have dette token. [GitHubs udgivelsesrettigheder](https://docs.github.com/en/rest/releases/releases#create-a-release)
3. Udgiv overgangsversionen via GitHub-signering. Skriv kun offentlige oplysninger i ændringer og begrænsninger. Kontrollér begge publiceringstrin. Distributionsrepoet skal kun have pakken, manifestet og signaturen som vedhæftninger. Ved fejl genkøres samme build med uændrede filer. Udgivelsen er ikke færdig, før begge trin er grønne.
4. Opdatér alle gamle managementpaneler via den oprindelige kilde inden skiftet. Et ældre panel kan også peges direkte på distributionsrepoet med `Environment=BBHYPER_UPDATE_REPOSITORY=skovhuus1/BBHyper-Updates` i managementservicens drop-in. Fjern en eventuel tidligere `BBHYPER_UPDATE_TOKEN_FILE` for den offentlige kanal. Genindlæs systemd og genstart managementservicen. Kontrollér særskilt værter, som har været offline.
5. Udgiv en nyere prøveversion i samme kanal. Kontrollér på et opdateret panel uden login til GitHub, at søgning og download lykkes med adgang til kildekoderepoet blokeret. Kontrollér versionsnummer og signatur. Først derefter kan ejeren ændre kildekodens synlighed. Sørg også for at forny udgivelsestokenet inden udløb.

Den nye standard prøver først distributionsrepoet. Kun hvis GitHubs første release-forespørgsel svarer 404, bruges den tidligere kilde i overgangsperioden. En eksplicit kilde eller tokenfil fastholder den valgte opsætning. Ved signaturfejl stopper overførslen. Den automatiske videredistribution gælder GitHub-signering, ikke lokale, manuelt signerede builds.
