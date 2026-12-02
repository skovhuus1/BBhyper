# Arkitektur

BBHyper kører som en Debian Stable-baseret appliance. Samme image installeres på hver fysisk node. Nodefunktioner tilføjes i samme distribution.

## Implementerede komponenter på udviklingsgrenen

| Komponent | Kode | Ansvar |
|---|---|---|
| Debian-appliance | `host-os`, `iso-builder`, `installer` | Debian-pakker i et hybridimage, installationsforløb, systemd-services og lokal konsol |
| Compute | `compute-engine`, `backend/cmd/bbhyper-compute` | Versionerede VM-definitioner, kontrolleret QCOW2-oprettelse, QEMU-launch og QMP på afgrænset UNIX-socket |
| Gæstenetværk | `network-engine` | VLAN-portgrupper, TAP-enheder og punkt-til-punkt VXLAN i Open vSwitch |
| Nodeagent | `backend/agent` | Værts-, QMP-, LXC- og lagerobservationer over mTLS |
| Management | `backend/api`, `backend/auth`, `backend/inventory` | REST, opstart af første administrator, sessions, rettigheder og overvågning |
| Releaseintegritet | `update-engine`, `backend/cmd/bbhyper-release` | Versionsformat, Ed25519-manifest og offline-verifikation af releasefiler |
| Persistens | `migrations` | PostgreSQL, krypterede credential-referencer, inventar og revisionshændelser |
| Web | `frontend` | Driftsoverblik, ressourcetræ, værtstilknytning og kravregister |

QEMU-processer har en systemd-enhed pr. VM samt individuelle data- og runtime-mapper. En genstart af management ændrer dermed ikke QEMUs proceslivscyklus. Nodeagenten læser VM’ens aktuelle tilstand fra dens lokale QMP-socket. En VM-definition er forankret i nodekonfigurationen, og management gemmer sin observation med tidspunktet for kontakt.

Værtsagenten annoncerer hvilke gæstefirmwarekomponenter den kan køre. Management afviser nye VM-jobs, når de valgte komponenter mangler, og agenten kontrollerer dem igen før oprettelse. Ved UEFI læser QEMU OVMF-koden fra Debian-pakken og gemmer variablerne i VM’ens private systemd-datamappe. Secure Boot bruger OVMF med SMM og den forudindlæste nøglesamling. Virtuel TPM 2.0 bruger en separat swtpm-proces i samme systemd-enhed og en privat UNIX-socket. TPM-tilstanden ligger ved siden af EFI-variablerne. [QEMUs TPM-enheder](https://www.qemu.org/docs/master/specs/tpm.html) [Debians OVMF-pakke](https://packages.debian.org/trixie/all/ovmf/filelist)

Gæstens serielle konsol bruger en særskilt UNIX-socket i samme private runtime-mappe. QEMU åbner konsollen lokalt, og gæsten kan starte, før nogen forbinder sig.

VM-oprettelse bruger samme UUID for operation og VM. Management gemmer job, aktør, vært, input og statusovergange i PostgreSQL. Arbejdere anvender tidsbegrænsede leases, og agenten accepterer gentagelser med samme definition via mTLS. Den afviser genbrug af UUID’et med en anden definition. Ved udløbne forsøg med uafklaret resultat markeres jobbet til manuel kontrol.

Diskkonvertering kører qemu-img i et Bubblewrap-miljø med eget netværks- og filsystemnavnerum. Diskfilerne leveres gennem åbne filbeskrivelser. Enheden læser kilden, måler pladsbehovet og sammenligner læsbart blokindhold med destinationen. Destinationen ligger i en unavngiven fil på det valgte lager. Efter kapacitetskontrol og synkronisering knytter BBHyper filen til destinationsnavnet atomisk uden at erstatte en eksisterende fil. [QEMU-diskkonvertering](https://www.qemu.org/docs/master/tools/qemu-img.html) [Debians Bubblewrap-manual](https://manpages.debian.org/trixie/bubblewrap/bwrap.1.en.html)

Agenten annoncerer værtslokale portgrupper i inventaret, når Open vSwitch og TUN er tilgængelige. Management kontrollerer valget, før en opgave køsættes. Værten kontrollerer portgruppen igen, og VLAN’et gemmes i VM-definitionen. Systemd opretter og fjerner en TAP ved start og stop, og et fast hjælpeprogram kontrollerer BBHyper-ejerskab og tildeler TAP-enheden til VM’ens dynamiske bruger. QEMU åbner den eksisterende TAP som en VirtIO-enhed. Porten kører i access-tilstand på den dedikerede switch `bbhyper-sw0`. [Open vSwitch VLAN](https://docs.openvswitch.org/en/latest/faq/vlan/)

Forhåndsvisning af en ny portgruppe læser nodekonfigurationen over mTLS. Management godkender selve planen med en tidsbegrænset kvittering bundet til bruger, organisation, vært og opgave. Oprettelsen bruger den persistente opgavekø og registrerer en revisionshændelse. Agenten publicerer den komplette definition atomisk og afviser en samtidig oprettelse med en anden definition på samme VLAN. Efter et mistet svar kan arbejderen læse den identiske konfiguration ved genforsøg.

Omdøbning og fjernelse anvender samme forhåndsvisning og er bundet til den læste revision. Ved fjernelse validerer agenten VM-definitioner og Open vSwitch under samme lokale lås, som benyttes ved oprettelse af VM’er med gæstenetværk og ved klargøring af deres switchporte. Den persisterede kvittering gør fjernelse genoptagelig. Et genbrugt VLAN får en ny identitet. Management fastlåser portgruppens identitet i VM-opgaven, og værten kontrollerer den ved oprettelse og opstart.

VXLAN forbinder en VLAN-accessport på `bbhyper-sw0` med et unicast-endepunkt og et fast VNI. Værtsagenten og CLI’en kontrollerer lokalt adresseejerskab, rute, MTU og VNI-konflikter. Planen er bundet til portgruppens identitet og den læste tunnelkonfiguration. Open vSwitch gemmer port og tunnelparametre i én transaktion. BBHyper verificerer portaktivering og gendanner den tidligere tilstand ved en bekræftet lokal aktiveringsfejl. [Open vSwitch-databaseskema](https://www.openvswitch.org/support/dist-docs/ovs-vswitchd.conf.db.5.html)

Management forhåndsviser begge ender over mTLS og binder de gensidige planer til bruger og opgave. En PostgreSQL-reservation udelukker overlappende opgaver på samme vært og VLAN. Første værts bekræftelse og en eventuel beslutning om tilbagerulning gemmes i opgavekøen, før arbejdet fortsætter. En afvisning på anden vært udløser en kontrolleret tilbagerulning på første. Ved et mistet svar genforsøges samme fase. En ubekræftet opgave beholder reservationen og kan genoptages fra panelet.

Før VXLAN-opgaven afsluttes, genlæser arbejderen begge tunnelporte og deres transportveje via de installerede agenter. Samme status læser tunnelkonfiguration, OpenFlow-port, Linux-linktilstand og Open vSwitch-tællere fra værten. Panelet skelner mellem gensidige bindinger, fejl i transportvejen og manglende svar fra en vært. [Open vSwitch Interface](https://www.openvswitch.org/support/dist-docs/ovs-vswitchd.conf.db.5.html) [Linux-linktilstand](https://www.kernel.org/doc/html/latest/networking/operstates.html)

Manuelle ISO-downloads kører som selvstændige job gennem samme motor. Den offentlige opgavehistorik viser kildens vært, og den fulde URL opbevares krypteret. Destinationsagenten henter data direkte over HTTPS og sender status til management over mTLS. Agenten reserverer 256 MiB ledig plads på ISO-lageret, validerer mediets format og kontrollerer en eventuelt oplyst SHA256. Delvist hentede filer ligger skjult, og fuldførte filer publiceres uden at overskrive eksisterende medier.

Management opdaterer OS-kataloget fra de udbydere, der er registreret i `backend/catalog/sources.json`. Kataloget verificerer signerede checksums med indbyggede udgivernøgler gennem `gpgv`. PostgreSQL bevarer det seneste udvalg, når en kilde er utilgængelig. Bestillinger bruger katalog-id og fastfryser version, nøgleidentitet og checksums i opgaven. Når udgiveren signerer selve ISO-filen, gemmer opgaven også den separate signatur. Destinationsagenten annoncerer de udgivernøgler, den understøtter, og tjekker signaturen mod filen før import eller genbrug. Management kræver agentens signaturkvittering, før VM-jobbet går videre.

Microsoft-medier bruger samme kataloglager og downloadkø. Kataloget læser de offentliggjorte sprog og checksums, og brugeren henter ISO-linket gennem Microsoft. Management beskytter det brugerleverede downloadlink i den krypterede kildepost. Ved Windows Server-evaluering kontrollerer management det officielle link fra Microsofts sprogtabel ved et HEAD-opslag til en godkendt Microsoft-distributionsvært. Destinationsagenten henter ISO-filen direkte.

En katalogbaseret VM-oprettelse journalfører hentning og oprettelse i samme persistente job. Agenten genbruger en checksumidentisk permanent ISO eller deler en fil under `.catalog` på destinationsværten. Jobbet gemmer den verificerede fil og dens opbevaring, før VM-definitionen oprettes. Ved genforsøg fortsætter oprettelsen med den samme reference. En permanent import kan beholde et verificeret cachemedie uden en ny overførsel, mens eksisterende VM-referencer fortsat virker.

Den manuelle afslutning af en installation bruger et særskilt job-id og en eksplicit administratorbekræftelse. Agenten sammenholder den valgte ISO med VM-definitionen og den aktive QMP-enhed. Når QEMU har frigivet mediet eller systemd har bekræftet, at VM’en er stoppet, gemmer agenten den afsluttede reference atomisk og fjerner ISO’en fra næste boot. En gentaget anmodning kan læse den gemte bekræftelse. [QEMU QMP-reference](https://www.qemu.org/docs/master/interop/qemu-qmp-ref.html)

Ved verificeret download til ISO-cachen mærker agenten den nyskrevne inode med et id og dens filidentitet før publicering. Jobbet og VM-definitionen gemmer id’et. Afslutningsjobbet journalfører en persistent oprydningskandidat i samme transaktion som bekræftelsen. Management kontrollerer aktive og uafklarede medieopgaver under en transaktionslås pr. agent, mens agenten kontrollerer de lokale VM-definitioner og genlæser den konkrete cachefils identitet. Når administratoren vælger at beholde ISO’en ved afslutning, registrerer agenten en vedvarende bevaringsmarkering på den samme inode. Oprydningen beskytter også indgange med ændret eller ukendt identitet og inoder med flere navne, herunder efter permanent import via hardlink. [Linux’ inodemetadata](https://www.man7.org/linux/man-pages/man2/fsetxattr.2.html)

Tilsluttede noder er grupperet efter datacenter og klynge i inventaret. Kritisk klyngeejerskab og fencing hører til en separat etcd/Raft-baseret klyngemotor i milepæl 4. Dataflytning og HA afhænger af dens write-ownership og quorum.

Ubuntu Server 24.04 Autoinstall indlæser en privat profil fra systemd-credentials og bygger et NoCloud-medie i VM’ens runtime-mappe. Compute verificerer Ubuntu-ISO’ens SHA256 og indlæser kernel og initrd fra mediet. Den første QEMU-proces kører Ubuntu-installeren med adgang til den nye VirtIO-disk. Compute starter fra systemdisken, når installeren har sendt en autentificeret slutkvittering. Gæsten verificerer hostname, konto og tidszone ved første opstart og kvitterer via en dedikeret VirtIO-port. Værten gemmer kun godkendte kvitteringer. Efter en afbrudt installation bevares systemdisken til kontrol. [Canonical Autoinstall](https://canonical-subiquity.readthedocs-hosted.com/en/latest/howto/autoinstall-quickstart.html) [NoCloud](https://docs.cloud-init.io/en/latest/reference/datasources/nocloud.html) [Systemd-credentials](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec)

Værtsagenten kan oprette en Ubuntu-profil som privat credential, køsætte opstart i systemd og returnere installationsfasen via mTLS. Når kvitteringen fra den installerede gæst er verificeret, journalfører agenten mediets frigivelse i VM-definitionen. Inventaret indeholder kun fasen.

VM-guiden sender Autoinstall-profilen til management via HTTPS. Management beregner adgangskodehash via OpenSSL og krypterer den normaliserede profil i en separat tabel, mens den offentlige opgave kun viser, at Autoinstall er valgt. Hvert statusopslag frigiver opgaveleasen og registrerer tidspunktet for næste opslag. Efter genstart kan en ny worker fortsætte fra PostgreSQL og registrere den verificerede afslutning og eventuel ISO-oprydning i samme transaktion. [OpenSSL passwd](https://docs.openssl.org/3.5/man1/openssl-passwd/)

Appliance-bygget anvender Debian Installer og offline-filsystemet på det samme image. Systemd starter BBHypers services på det installerede system. Første oprettelse af en administrator registrerer den lokale node i samme databasetransaktion. Compose-installationen kan anvendes som isoleret udviklingsmiljø for management.

Se [Master-MVP v1.0](docs/specifikation.md) for krav til klynge-, storage-, netværks-, download-, backup-, recovery- og opdateringsmotorerne.
