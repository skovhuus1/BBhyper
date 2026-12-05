# BBHyper – Enterprise Virtualization Platform
## Komplet Master-MVP v1.0

---

## 1. Projektbeskrivelse

Udvikl BBHyper, en komplet, selvstændig og professionel bare-metal virtualiseringsplatform, som skal konkurrere direkte med:

- VMware ESXi og vCenter.
- Proxmox VE.
- XCP-ng og Xen Orchestra.
- Microsoft Hyper-V.
- Enterprise backup- og disaster recovery-platforme.

BBHyper skal være vores helt egen virtualiseringsplatform med eget operativsystem, egne systemservices, eget administrationsinterface, egen virtualiseringsstyring, egen cluster manager, egen backupmotor, egen storageadministration og eget opdateringssystem.

BBHyper må ikke være et webinterface eller en wrapper omkring en eksisterende virtualiseringsplatform.

Følgende produkter må ikke anvendes som runtime-backend:

- Proxmox VE.
- Proxmox Datacenter Manager.
- Proxmox Backup Server.
- XCP-ng.
- Xen Orchestra.
- VMware ESXi.
- VMware vCenter.
- Microsoft Hyper-V.
- OpenStack.

Etablerede open source-grundkomponenter som Linux, KVM, QEMU, LXC, Ceph og OpenZFS må anvendes.

Vi skal selv kontrollere hele administrationslaget, virtualiseringsstyringen, sikkerhedsmodellen og produktets videre udvikling.

Alle funktioner i denne specifikation skal indgå i projektet fra begyndelsen.

---

## 2. Grundlæggende produktkrav

BBHyper skal være:

- 100 % selvhostet.
- Uafhængig af konkurrerende virtualiseringsplatforme.
- Uden obligatoriske eksterne cloudservices.
- Uden obligatorisk telemetri.
- Uden applikationsfastsatte begrænsninger på antal VM'er, hosts, CPU'er, storage eller clusters.
- Modulopbygget.
- Skalerbar fra én fysisk server til flere datacentre.
- Anvendelig uden internetforbindelse.
- Administrerbar gennem webinterface, API og CLI.
- Udviklet med fokus på sikkerhed, stabilitet og dataintegritet.
- Understøttet af dokumentation og automatiserede tests.
- Tilgængelig på dansk og engelsk.
- Designet med både dark mode og light mode.

Eksisterende virtuelle maskiner skal fortsætte med at fungere, hvis administrationspanelet, masterserveren eller GitHub bliver utilgængeligt.

Ingen funktioner må simuleres i produktionsmiljøet.

---

## 3. Ét samlet system

Der skal kun være ét officielt installationsimage:

**BBHyper-amd64.iso**

Der skal ikke udvikles separate installationsimages til management, backup, recovery eller storage.

Alle funktioner skal være en integreret del af BBHyper.

Hver BBHyper-installation skal kunne varetage én eller flere roller:

- Master / Management Controller.
- Secondary Controller.
- Compute Node.
- Storage Node.
- Backup Node.
- Replication Node.
- Quorum Member.
- All-in-One.

Den første server fungerer som standard som master og virtualiseringshost.

Administrator skal efter installation kunne aktivere eller deaktivere relevante serverroller fra webinterfacet, under hensyntagen til eksisterende workloads, clusterkrav og storage.

Alle servere anvender samme BBHyper-distribution.

En dedikeret backupserver skal derfor ikke være et separat produkt. Det skal blot være en BBHyper-node med backuprollen aktiveret.

---

## 4. Teknologisk arkitektur

| Komponent | Teknologi |
|---|---|
| Host OS | Minimal Debian Stable-baseret Linux-distribution |
| Hypervisor | Linux KVM |
| Virtual Machine Engine | QEMU og QMP |
| Containers | LXC / liblxc |
| Backend | Go |
| Backup og dataoverførsel | Go eller Rust |
| Frontend | React, TypeScript og Tailwind CSS |
| Management Database | PostgreSQL |
| Cluster Consensus | etcd / Raft |
| Virtual Switching | Open vSwitch |
| Routing | FRRouting |
| Distributed Storage | Ceph |
| Local Storage | ZFS, LVM og LVM-thin |
| Browser Console | noVNC og xterm.js |
| Metrics | Prometheus og OpenMetrics |
| API | REST, OpenAPI, WebSocket og SSE |
| Hardware Management | Redfish, IPMI og iDRAC |
| Service Management | systemd |
| Source Control | GitHub |
| CI/CD | GitHub Actions |
| Distribution | GitHub Releases og signerede pakker |

BBHyper skal have egne services og abstraherede interfaces til alle grundkomponenter.

Anvend dokumenterede, stabile interfaces frem for ukontrollerede shellkommandoer.

Alle afhængigheder skal versionsstyres, og relevante licensvilkår skal overholdes.

---

## 5. GitHub – styring af hele projektet

Vi har GitHub til at holde styr på hele projektet.

BBHyper skal udvikles og vedligeholdes gennem vores GitHub-repository.

Codex skal først undersøge det eksisterende GitHub-repository, Git-konfigurationen, branches, dokumentation og eventuel eksisterende kode.

Eksisterende funktionalitet må ikke overskrives eller fjernes uden en begrundet ændring.

GitHub skal anvendes til:

- Versionsstyring.
- Kildekode.
- Dokumentation.
- Issues og fejlrapporter.
- Feature requests.
- Pull requests.
- Udviklingsplaner.
- Milestones.
- Automatiserede tests.
- Security scanning.
- Build af installationsimages.
- Build af installationspakker.
- Build af opdateringspakker.
- Release notes.
- Versionshistorik.
- Distribution af opdateringer.

Opret og vedligehold følgende dokumenter i repositoryet:

    README.md
    AGENTS.md
    ROADMAP.md
    CHANGELOG.md
    ARCHITECTURE.md
    INSTALLATION.md
    SECURITY.md
    CONTRIBUTING.md
    FEATURE-REGISTRY.md
    TESTING.md
    RECOVERY.md

Anvend versionsstyrede branches, beskyttet produktionsbranch, review og automatiserede tests.

Alle ændringer skal dokumenteres med meningsfulde commits.

Anvend Semantic Versioning:

    0.1.0
    0.2.0
    1.0.0
    1.0.1
    1.1.0

Repositoryets ejer og navn skal kunne konfigureres.

Der må ikke hardcodes et ukendt GitHub-repository, oprettes dubletter eller pushes hemmeligheder, adgangskoder og private nøgler.

---

## 6. Installation af første server

BBHyper skal kunne installeres direkte på fysisk hardware fra det officielle ISO-image.

Installer skal understøtte:

- Boot fra USB.
- Virtuelt installationsmedie.
- BIOS og UEFI.
- PXE.
- Automatisk installation.
- Manuel installation.
- iDRAC Virtual Media.
- iLO og kompatible BMC-systemer.
- Offline-installation.
- Recovery mode.

Installationsguiden skal indeholde:

1. Velkomstskærm med BBHyper-branding.
2. Hardware- og kompatibilitetskontrol.
3. Valg af sprog, tastatur og tidszone.
4. Valg af installationsdisk.
5. Valg af filsystem og understøttet RAID-konfiguration.
6. Valg af management-netværkskort.
7. Hostname og IP-adresse.
8. Gateway og DNS.
9. Administratoroplysninger.
10. Valg af serverroller.
11. Installation af systemkomponenter.
12. Genstart og visning af management-adresse.

Installer skal identificere eksisterende storage og advare, hvis diske indeholder data.

Installationsdisken og VM-storage skal behandles separat.

Eksisterende VM-storage må aldrig automatisk formateres.

Efter installation skal BBHyper være klar til drift uden yderligere installation af tredjepartsvirtualiseringsprodukter.

Eksempel:

    https://192.168.1.100

Brugeren skal kunne logge ind og straks oprette sin første virtuelle maskine.

---

## 7. Automatisk installation af nodes via SSH

Dette er et obligatorisk kernekrav.

Efter installation af den første master skal alle yderligere kompatible Linux-servere kunne installeres direkte fra BBHypers webinterface.

Menu:

    Infrastructure > Nodes > Add Node

Administrator skal som udgangspunkt kun angive:

- IP-adresse eller hostname.
- SSH-port, standard 22.
- SSH-brugernavn, standard root.
- Root-adgangskode eller SSH private key.

BBHyper skal selv håndtere resten.

Avancerede valg skal være tilgængelige, men ikke nødvendige:

- Node name.
- Datacenter.
- Cluster.
- Compute role.
- Storage role.
- Backup role.
- Management role.
- Netværksinterfaces.
- Storageplacering.

### 7.1 Preflight og discovery

BBHyper skal automatisk:

1. Etablere SSH-forbindelse.
2. Verificere SSH-hostens fingerprint.
3. Kontrollere root-rettigheder.
4. Identificere operativsystem.
5. Identificere CPU og CPU-arkitektur.
6. Kontrollere hardwarevirtualisering.
7. Identificere RAM.
8. Identificere fysiske diske og RAID.
9. Identificere netværkskort.
10. Kontrollere ledig plads.
11. Kontrollere eksisterende services.
12. Kontrollere eksisterende VM'er og containere.
13. Kontrollere kompatibilitet.
14. Foreslå en passende nodekonfiguration.

Hvis installationen risikerer at påvirke eksisterende data eller aktive tjenester, skal processen stoppes og kræve administratorens godkendelse.

### 7.2 Automatisk installation

Masteren skal:

1. Overføre den godkendte BBHyper-installationspakke.
2. Validere dens digitale signatur.
3. Installere alle nødvendige afhængigheder.
4. Installere kompatibel Linux-kernel.
5. Installere KVM, QEMU og LXC.
6. Installere storage- og netværkskomponenter.
7. Installere BBHypers egen Node Agent.
8. Installere relevante systemservices.
9. Konfigurere valgte serverroller.
10. Konfigurere firewall og management-kommunikation.
11. Generere unikke certifikater.
12. Konfigurere nodeidentitet.
13. Installere watchdog.
14. Genstarte serveren, hvis nødvendigt.
15. Genoptage installationen automatisk.
16. Registrere noden hos masteren.
17. Tilføje noden til den valgte cluster.
18. Synkronisere konfiguration.
19. Indlæse ressourcer og hardwarestatus.
20. Udføre health checks.
21. Markere noden som Online og Ready.

Installationen skal være idempotent og kunne genoptages efter en mistet forbindelse eller genstart.

### 7.3 Installation fra master uden internet på noden

Masteren skal kunne opbevare og distribuere nødvendige installationspakker lokalt.

Noder skal ikke være afhængige af individuel internetadgang for installation og opdatering.

### 7.4 Kommunikation efter installation

SSH-rootoplysninger skal som udgangspunkt kun anvendes til bootstrap.

Efter installation skal kommunikationen foregå gennem:

- BBHyper Node Agent.
- BBHyper Management API.
- Mutual TLS.
- Unikke nodecertifikater.
- Afgrænsede systemrettigheder.

Midlertidige bootstrap-credentials skal fjernes efter installation.

### 7.5 Understøttede installationsmiljøer

Første understøttede SSH-installationsmiljø skal være kompatible Debian Stable-servere.

Arkitekturen skal kunne udvides med andre kompatible Linux-distributioner.

En helt tom fysisk server uden operativsystem skal kunne installeres gennem PXE, ISO eller kompatibel BMC-integration.

BBHyper må ikke ukontrolleret overskrive eksisterende ESXi-, Proxmox- eller XCP-ng-installationer.

---

## 8. Cluster og master-arkitektur

BBHyper skal understøtte:

- Standalone-servere.
- Flere clusters.
- Flere datacentre.
- Flere geografiske lokationer.
- Redundante management-controllere.
- Dedikerede backup-noder.
- Dedikerede storage-noder.
- Dedikerede compute-noder.

Masterrollen må ikke være permanent bundet til én fysisk server.

Udvikl egen cluster manager med:

- Leader election.
- Quorum.
- Raft-baseret konsensus.
- Heartbeats.
- Distributed locking.
- VM ownership.
- Storage ownership.
- Fencing.
- Watchdog.
- Witness nodes.
- Cluster recovery.
- Controller failover.
- Split-brain-beskyttelse.

Produktionsclusters med HA skal som udgangspunkt have mindst tre stemmeberettigede medlemmer.

To-host-konfigurationer med et separat quorum-medlem skal kunne understøttes.

Kritiske clusterbeslutninger må ikke alene afhænge af masterens PostgreSQL-database.

Eksisterende VM'er skal fortsætte, hvis masteren går offline, medmindre en dokumenteret HA- eller fencingpolitik kræver sikker nedlukning.

Samme VM må aldrig utilsigtet kunne køre samtidigt på flere hosts med skrivende adgang til samme disk.

Geografisk adskilte datacentre skal kunne fungere som selvstændige clusters med fælles management.

---

## 9. Webinterface og design

BBHyper skal have et moderne, minimalistisk, professionelt enterprise-interface.

Designet skal være hurtigt, responsivt og informationsrigt uden unødvendige grafiske elementer.

Den primære handling og de vigtigste oplysninger skal være synlige med det samme på både desktop og mobil. Saml avancerede indstillinger bag en tydelig åbning, og vis årsagen tæt på en blokeret handling. Nye visninger skal fungere på dansk og engelsk og kunne betjenes med tastatur.

Hovednavigation:

- Dashboard
- Datacenters
- Clusters
- Nodes
- Virtual Machines
- Containers
- Storage
- Virtual Disks
- Networks
- ISO & Templates
- Backups
- Backup Repositories
- Replication
- Disaster Recovery
- High Availability
- Recovery Center
- Hardware
- Monitoring
- Alerts
- Automation
- Maintenance
- Updates
- Tasks
- Activity Log
- Users & Permissions
- Settings

Understøt:

- Dark mode.
- Light mode.
- Global søgning.
- Ressourcetræ.
- Mapper.
- Tags.
- Favoritter.
- Massehandlinger.
- Filtrering.
- Sortering.
- Brugerdefinerede dashboards.
- Realtime-opdateringer.
- Kontekstmenuer.
- Browserkonsoller.
- Tastaturgenveje.
- CSV- og JSON-eksport.
- Notifikationer.
- Advarsler ved kritiske handlinger.

Alle handlinger skal anvende reelle backendfunktioner.

---

## 10. Samtlige 100 obligatoriske funktionskrav

### Installation og klargøring

| ID | Funktion | Krav |
|---|---|---|
| 001 | Fælles administrationsinterface | Administrer alle hosts, VM'er, containere, storage og netværk på tværs af clusters og datacentre. |
| 002 | KVM | Native virtualisering af Windows og Linux. |
| 003 | LXC | Native systemcontainere med egen lifecycle management. |
| 004 | VM-templates | Full clones, linked clones og masseudrulning. |
| 005 | Dynamisk ISO-katalog | Automatisk download fra officielle kilder, batch-download, manuel filsti, upload, storage browser og automatisk oprydning. |
| 006 | Cloud-init | Automatisk gæstekonfiguration med brugere, SSH-nøgler og netværk. |
| 007 | UEFI og vTPM | UEFI, Secure Boot, EFI-diske og virtuel TPM. |
| 008 | Import | Guidet import fra VMware, XCP-ng, Proxmox og andre kompatible formater. |
| 009 | Eksport | Eksport af VM-diske og konfiguration i transportable formater. |
| 010 | PXE | Netværksinstallation og konfigurerbar bootrækkefølge. |

### VM-ressourcer og hardware

| ID | Funktion | Krav |
|---|---|---|
| 011 | Resource policies | CPU- og RAM-reservationer, prioritering og grænser. |
| 012 | Hotplug | Tilføj CPU, RAM, NIC og diske under drift, hvor understøttet. |
| 013 | Memory ballooning | Dynamisk hukommelsesstyring. |
| 014 | NUMA | CPU-affinitet og NUMA-konfiguration. |
| 015 | CPU compatibility | CPU-profiler til migration mellem kompatible processorer. |
| 016 | GPU | GPU-passthrough og vGPU på understøttet hardware. |
| 017 | Nested virtualization | Virtualisering inde i virtuelle maskiner. |
| 018 | SR-IOV | Direkte adgang til understøttede virtuelle PCI-funktioner. |
| 019 | Guest Agent | IP-adresser, gæstestatus, shutdown og filesystem freeze. |
| 020 | Startup order | Automatisk opstarts- og nedlukningsrækkefølge. |

### Storage og kapacitet

| ID | Funktion | Krav |
|---|---|---|
| 021 | ZFS | Lokal storage med checksums, komprimering og redundans. |
| 022 | Ceph | Distribueret storage med redundans. |
| 023 | NAS og SAN | NFS, SMB, iSCSI og Fibre Channel. |
| 024 | Thin provisioning | Dynamisk fysisk allokering. |
| 025 | Storage policies | Krav til redundans, ydelse og placering pr. VM. |
| 026 | I/O limits | Begræns IOPS og throughput pr. disk. |
| 027 | Physical disk inventory | Model, serienummer, placering og SMART-status. |
| 028 | Multipath | Administration og overvågning af SAN-forbindelser. |
| 029 | Storage balancing | Automatisk placering og flytning efter politikker og kapacitet. |
| 030 | Disk resize | Udvidelse af virtuelle diske under drift, hvor understøttet. |

### Networking

| ID | Funktion | Krav |
|---|---|---|
| 031 | Distributed Virtual Switch | Central administration af virtuelle switches, uplinks og portgrupper. |
| 032 | SDN | VLAN, VXLAN og EVPN. |
| 033 | Firewall | Firewall pr. VM, container, host og cluster. |
| 034 | Bonding | Active-backup og LACP. |
| 035 | Dedicated networks | Separate management-, storage-, migrations- og backupnetværk. |
| 036 | IPAM og DHCP | Subnet, puljer og reservationer. |
| 037 | Network QoS | Båndbreddebegrænsning og trafikprioritering. |
| 038 | Routing | BGP og WireGuard mellem lokationer. |
| 039 | Port mirroring | Kopiér virtuel netværkstrafik til autoriseret analyse. |
| 040 | Network health check | Valider VLAN, MTU, uplinks og netværksforbindelser. |

### Cluster og vedligeholdelse

| ID | Funktion | Krav |
|---|---|---|
| 041 | Live migration | Flyt aktive VM'er mellem kompatible hosts. |
| 042 | Live storage migration | Flyt virtuelle diske mellem storage under drift. |
| 043 | Dynamic load balancing | Automatisk ressourceoptimering. |
| 044 | Placement rules | Affinity og anti-affinity. |
| 045 | Rolling updates | Evakuer og opdater én node ad gangen. |
| 046 | Host compliance | Versions-, driver- og softwareprofiler. |
| 047 | Cross-cluster migration | Live migration mellem kompatible clusters. |
| 048 | Automated node installation | Automatisk installation gennem SSH, PXE og kompatibelt BMC. |
| 049 | Maintenance mode | Automatisk evakuering af egnede VM'er. |
| 050 | Power management | Konsolidering, standby og automatisk opvågning. |

### High Availability og Disaster Recovery

| ID | Funktion | Krav |
|---|---|---|
| 051 | HA | Automatisk sikker genstart ved hostnedbrud. |
| 052 | Admission control | N+1- og N+2-kapacitetsreservation. |
| 053 | Fault Tolerance | Synkronisering og overtagelse af aktiv VM-kørselstilstand. |
| 054 | Local replication | Inkrementel replikering af lokale VM-diske. |
| 055 | Cross-site replication | Replikering mellem geografiske lokationer. |
| 056 | Recovery plans | Testbare failover-planer med opstartsafhængigheder. |
| 057 | Quorum og fencing | Forebyg split-brain og samtidige writes. |
| 058 | Proactive HA | Evakuering ved kritiske hardwarealarmer. |
| 059 | Application monitoring | Guest heartbeat og applikations-health checks. |
| 060 | Failback | Reverse replication og kontrolleret tilbageflytning. |

### Backup og restore

| ID | Funktion | Krav |
|---|---|---|
| 061 | Rolling snapshots | Automatiske snapshots med retention. |
| 062 | Incremental backup | CBT, deduplikering og komprimering. |
| 063 | Backup verification | Kontrol af backupdata og checksums. |
| 064 | Restore | Gendan VM, virtuel disk eller enkelte filer. |
| 065 | Restore health check | Automatisk gendannelse og opstartstest. |
| 066 | Immutable backup | Tidslåste backups på understøttet storage. |
| 067 | Off-site backup | Krypteret backup til anden lokation. |
| 068 | Metadata backup | Backup af hele platformens konfiguration. |
| 069 | Retention | Daglige, ugentlige, månedlige og årlige recovery points. |
| 070 | Live Restore | Start VM, mens gendannelse fortsætter. |

### Enterprise Backup

| ID | Funktion | Krav |
|---|---|---|
| 071 | Universal backup destinations | BBHyper, SFTP, SMB/Samba, NFS, S3, lokale diske og alternative backupmål. |
| 072 | Tape backup | Mediesæt, rotation og langtidsarkivering. |
| 073 | Backup proxies | Lokal dataoverførsel under central styring. |
| 074 | Backup sequences | Afhængigheder mellem backup, verificering og kopiering. |
| 075 | Backup Fleecing | Midlertidigt hurtigt storage til reduceret backupbelastning. |
| 076 | Recovery keys | Separate offline recovery keys. |
| 077 | Backup throttling | Styr samtidighed, båndbredde og I/O. |
| 078 | Backup namespaces | Adskilte områder, brugere og retention policies. |
| 079 | Protection status | RPO, backupstatus, replikering og restore-test pr. VM. |
| 080 | Live Mount | Skrivebeskyttet adgang til understøttede backupdiske. |

### Sikkerhed og automatisering

| ID | Funktion | Krav |
|---|---|---|
| 081 | SSO og 2FA | OpenID Connect, TOTP og WebAuthn. |
| 082 | RBAC | Granulære adgangsrettigheder. |
| 083 | Self-service | VM-oprettelse med ressourcekvoter. |
| 084 | Automation | REST API, CLI, Terraform og Ansible. |
| 085 | Audit log | Logning af administrative handlinger. |
| 086 | API tokens | Afgrænsede rettigheder, udløb og tilbagekaldelse. |
| 087 | AD og LDAP | Synkronisering af brugere og grupper. |
| 088 | ACME | Automatisk TLS-certifikatfornyelse. |
| 089 | VM encryption | Diskkryptering og central nøglestyring. |
| 090 | Encrypted migration | Krypteret overførsel af VM-data. |

### Overvågning og fejlfinding

| ID | Funktion | Krav |
|---|---|---|
| 091 | Browser console | HTML5-konsol med tastatur og mus. |
| 092 | Historical metrics | Historiske CPU-, RAM-, disk- og netværksgrafer. Forsidens I/O-serie viser værternes I/O-ventetid i procent. |
| 093 | Notifications | Alarmer via e-mail, webhooks og webinterface. |
| 094 | Tag-based backups | Automatisk backup baseret på VM-tags. |
| 095 | Task Manager | Samlet opgavehistorik og realtime-status. |
| 096 | Metrics export | Prometheus, OpenMetrics og Grafana-integration. |
| 097 | Central logging | Central logopsamling og syslog. |
| 098 | Support bundles | Diagnostikpakker med fjernelse af følsomme oplysninger. |
| 099 | Hardware monitoring | RAID, diske, temperatur, strømforsyninger og sensorer. |
| 100 | Capacity planning | Prognoser og kapacitetssimulering. |

Alle 100 funktioner skal registreres i projektets FEATURE-REGISTRY.md og GitHub Issues.

Hver funktion skal have:

- Entydigt ID.
- Beskrivelse.
- Tekniske afhængigheder.
- Implementeringsstatus.
- Kompatibilitetskrav.
- Teststatus.
- Individuelle acceptkriterier.

---

## 11. Native Compute Engine

Udvikl BBHypers egen VM-manager direkte oven på QEMU og KVM.

Anvend QMP til styring af virtuelle maskiner og deres hardware.

Implementer:

- Create VM.
- Edit VM.
- Start.
- Shutdown.
- Reboot.
- Force stop.
- Pause.
- Resume.
- Suspend.
- Save state.
- Restore state.
- Snapshots med og uden RAM, hvor understøttet.
- Full clone.
- Linked clone.
- Templates.
- Hotplug.
- CPU pinning.
- NUMA.
- Hugepages.
- VirtIO.
- Virtuel TPM.
- UEFI.
- Secure Boot.
- GPU-passthrough.
- PCI-passthrough.
- SR-IOV.
- USB-passthrough.
- Nested virtualization.
- Live migration.
- Storage migration.
- Automatisk opstart.

Understøt flere virtuelle diske, netkort og CD/DVD-drev pr. VM.

Hver VM skal have en global UUID og en versionsstyret konfiguration.

VM-processer skal være isoleret gennem separate procesrettigheder, cgroups og relevante sikkerhedsprofiler.

Genstart af management-services må ikke stoppe aktive VM'er.

QMP-sockets må ikke eksponeres direkte mod internettet.

---

## 12. Create Virtual Machine Wizard

Udvikl en enkel og intelligent oprettelsesguide.

Brugeren skal kunne vælge:

1. Datacenter og cluster.
2. Node eller automatisk placering.
3. Operativsystem.
4. Operativsystemversion.
5. Installationsmetode.
6. VM-navn.
7. CPU.
8. RAM.
9. Diskstørrelse.
10. Storage.
11. Netværk.
12. Eventuelle avancerede hardwareindstillinger.
13. Backup- og HA-politik.
14. Create and Start.

BBHyper skal automatisk foreslå:

- CPU-model.
- Antal vCPU'er.
- RAM.
- Minimum diskstørrelse.
- Diskcontroller.
- VirtIO.
- BIOS eller UEFI.
- Secure Boot.
- TPM.
- Netværkskort.
- Guest Agent.

Standardbrugeren skal ikke gennemgå unødvendige avancerede indstillinger.

Avancerede administratorer skal fortsat have fuld kontrol.

Understøt også VM-oprettelse fra eksisterende disk, template, importeret VM, cloud image eller helt uden installationsmedie.

---

## 13. Dynamic Operating System Catalog

BBHyper skal ikke kræve, at samtlige ISO-filer downloades og opbevares permanent.

Udvikl et dynamisk katalog over operativsystemer.

Understøt blandt andet:

- Ubuntu Server.
- Ubuntu Desktop.
- Debian.
- Fedora Server og Workstation.
- AlmaLinux.
- Rocky Linux.
- CentOS Stream.
- Linux Mint.
- openSUSE.
- Arch Linux.
- Alpine Linux.
- FreeBSD.
- Windows 10.
- Windows 11.
- Windows Server.
- Rescue-systemer.
- Egne operativsystemer.

Kataloget skal vise:

- Operativsystemets navn.
- Logo.
- Versioner.
- LTS-versioner.
- Arkitektur.
- Officiel downloadkilde.
- Checksums.
- Signaturer, hvor tilgængelige.
- Filstørrelse.
- Anbefalede VM-ressourcer.
- Understøttelse af unattended installation.
- Supportstatus.
- EOL-dato.

BBHyper skal kunne opdatere kataloget automatisk, så nye operativsystemversioner bliver tilgængelige uden en fuld BBHyper-opdatering.

Katalogdefinitioner skal også kunne vedligeholdes gennem vores GitHub-repository.

Anvend officielle kilder eller godkendte mirrors.

Hvis et installationsimage ikke længere findes eller kræver manuel adgang, skal BBHyper tilbyde alternative installationsmetoder.

Windows-medier skal anvendes i overensstemmelse med gældende licens- og adgangsvilkår.

---

## 14. Just-in-Time ISO Download

Når en bruger eksempelvis vælger Ubuntu Server 24.04 LTS, skal BBHyper selv vide, hvor ISO-filen kan hentes.

Brugeren skal ikke manuelt finde et downloadlink.

Arbejdsgang:

1. Brugeren vælger Ubuntu Server 24.04 LTS.
2. BBHyper finder det relevante officielle installationsimage.
3. Systemet kontrollerer, om ISO-filen allerede findes.
4. Hvis den ikke findes, downloades den direkte til destinationsnoden.
5. BBHyper validerer checksum og eventuel signatur.
6. ISO-filen tilsluttes VM'ens virtuelle DVD-drev.
7. VM'en startes.
8. Operativsystemet installeres.
9. BBHyper verificerer installationen.
10. ISO-filen frakobles.
11. Midlertidig ISO slettes, når den ikke længere anvendes.

Masteren skal som udgangspunkt ikke være mellemstation for ISO-trafikken.

ISO-filen skal ligge på et midlertidigt storageområde på den node, hvor VM'en skal køre.

Den må ikke kopieres ind på VM'ens virtuelle systemdisk.

Hvis destinationsnoden ikke har internetadgang, skal BBHyper kunne anvende masteren, en godkendt lokal mirror eller en anden node som downloadproxy.

Understøt:

- Batch-download.
- Download queue.
- Download progress.
- Download speed.
- ETA.
- Resume.
- Automatisk genforsøg.
- Båndbreddebegrænsning.
- Checksums.
- Signaturvalidering.
- Kontrol af ledig plads.
- Alternative mirrors.
- Download cancellation.
- Private downloadkilder.
- Midlertidig caching.

Den konkrete ISO-version og checksum skal registreres i VM'ens installationshistorik.

---

## 15. Manuel ISO, filbrowser og permanente ISO-filer

Hvis BBHyper ikke selv kan finde en ISO, skal administratoren kunne angive den manuelt.

Under Create VM skal følgende installationskilder være tilgængelige:

- Download from OS Catalog.
- Download from custom URL.
- Use existing ISO file.
- Browse Storage.
- Upload ISO.
- Use VM Template.
- Import Virtual Disk.
- Network Boot.
- No Installation Media.

### 15.1 Manuel URL

Brugeren skal kunne indsætte en direkte URL til en ISO-fil.

Eksempel:

    https://download.example.com/custom.iso

Understøt godkendte private kilder med relevante credentials.

Manuelt downloadede ISO-filer skal være permanente som standard.

### 15.2 Manuel filsti

Brugeren skal kunne angive en eksisterende filsti.

Eksempel:

    /mnt/storage/iso/windows-server.iso

BBHyper skal kontrollere filens eksistens, adgangsrettigheder og tilgængelighed.

### 15.3 Visuel filbrowser

Udvikl en integreret storage browser.

Understøt:

- Valg af datacenter.
- Valg af cluster.
- Valg af node.
- Valg af storage.
- Navigation gennem mapper.
- Søgning efter ISO-filer.
- Filstørrelser.
- Filtyper.
- Ændringsdato.
- Manuel indtastning af sti.
- Automatisk discovery.
- Valg af flere ISO-filer.
- Upload fra computer.
- Drag-and-drop.

Filbrowseren skal kunne arbejde med:

- Lokale diske.
- ZFS.
- Directory storage.
- NFS.
- SMB/Samba.
- Godkendte eksterne storageområder.

Filbrowseren må kun vise områder, som brugeren er autoriseret til at anvende.

### 15.4 ISO på en anden node

Hvis den ønskede ISO ligger på en anden node, skal BBHyper:

- Anvende fælles storage, hvis muligt.
- Alternativt overføre en midlertidig kopi direkte til destinationsnoden.
- Beholde den originale ISO uændret.
- Kun slette den midlertidige kopi efter brug.

### 15.5 ISO storagepolitikker

| Politik | Betydning |
|---|---|
| TEMPORARY | Automatisk downloadet installationsmedie. Kan opryddes efter brug. |
| PERMANENT | Manuelt uploadet, importeret eller downloadet ISO. Må aldrig automatisk slettes. |
| EXTERNAL | Eksisterende ISO, som BBHyper henviser til. Kildefilen må ikke ændres eller slettes automatisk. |
| PINNED | ISO, som administrator har markeret til permanent opbevaring. |

Alle brugeroprettede og eksterne ISO-filer skal beskyttes mod automatisk oprydning.

### 15.6 Genbrug af ISO-filer

Hvis flere VM'er skal installeres med samme ISO, skal BBHyper kunne genbruge den samme verificerede fil.

Implementer reference tracking.

En ISO må aldrig slettes, mens den anvendes af en VM eller et aktivt job.

### 15.7 Automatisk oprydning

Før automatisk sletning skal BBHyper kontrollere:

- At filen er TEMPORARY.
- At BBHyper selv ejer og har oprettet filen.
- At installationen er gennemført eller eksplicit afsluttet.
- At filen er frakoblet alle VM'er.
- At ingen aktive jobs anvender filen.
- At filen ikke er PINNED.
- At filen ikke er en permanent eller ekstern kildefil.
- At filens identitet og placering stadig matcher det registrerede objekt.

Ved usikkerhed skal filen beholdes.

Administrator skal altid kunne vælge Keep ISO.

Manuel sletning af permanente ISO-filer skal kræve relevante rettigheder og eksplicit godkendelse.

Eksterne ISO-filer skal som standard kun kunne fjernes fra kataloget, ikke fra det underliggende storage.

---

## 16. Automatisk installation af gæsteoperativsystemer

BBHyper skal understøtte unattended installation, hvor operativsystemet tillader det.

Integrer:

- Ubuntu Autoinstall.
- Cloud-init.
- Debian unattended installation.
- Kickstart.
- Windows Unattend.
- Kompatible cloud images.

Automatisk konfiguration af:

- Hostname.
- Brugernavn.
- Adgangskode.
- SSH-nøgler.
- Tidszone.
- Diskpartitionering.
- Netværk.
- DNS.
- Guest Agent.
- VirtIO-drivere.
- Godkendte sikkerhedsopdateringer.

Installationsstatus skal verificeres gennem Guest Agent, valideret installer-callback eller anden dokumenteret mekanisme.

BBHyper må ikke antage, at installationen er færdig alene på grund af en VM-genstart.

Ved manuel installation skal administrator kunne vælge:

    Finish Installation & Eject ISO

Efter bekræftet installation skal automatisk oprydning gennemføres efter ISO-filens storagepolitik.

---

## 17. Native Storage Engine

Udvikl et selvstændigt storage-abstraktionslag.

Understøt:

- Local Directory.
- Local Disk.
- ZFS.
- LVM.
- LVM-thin.
- Ceph RBD.
- NFS.
- SMB/Samba.
- iSCSI.
- Fibre Channel.
- Multipath.
- Hardware RAID.
- Understøttet software RAID.

Native VM-diskformater:

- RAW.
- QCOW2.
- Storage-backendens native volumeformat.

Import og konvertering:

- VHD.
- VHDX.
- VMDK.
- RAW.
- QCOW2.
- OVF.
- OVA.
- XVA, hvor dokumenteret kompatibelt.

Storage Engine skal håndtere:

- Storage pools.
- Storage repositories.
- Virtuelle diske.
- Diskoprettelse.
- Disk resize.
- Snapshots.
- Clones.
- Thin provisioning.
- TRIM og discard.
- Disk locking.
- Disk ownership.
- Storage migration.
- Replikering.
- Kryptering.
- Kapacitetsreservation.
- Storage policies.
- Snapshot chains.
- Orphaned disks.
- Multipath.
- Automatisk storageplacering.

Vis:

- Fysisk kapacitet.
- Logisk kapacitet.
- Allokeret kapacitet.
- Faktisk forbrug.
- Tilgængelig kapacitet.
- Overprovisionering.
- IOPS.
- Read/write throughput.
- Latency.
- Disk queue depth.
- CBT-status.
- Snapshot-afhængigheder.

Storagefunktioner skal aktiveres efter den enkelte backends faktiske capabilities.

Undgå ukontrolleret overskrivning af eksisterende partitioner eller storage pools.

---

## 18. Changed Block Tracking – CBT

BBHyper skal have egen CBT-implementering gennem QEMU dirty bitmaps og storage-specifikke ændringsmekanismer.

CBT skal anvendes til:

- Inkrementel backup.
- Inkrementel replikering.
- Block-level synchronization.
- Effektiv VM-migrering, hvor relevant.
- Reduktion af backuptrafik.

Understøt:

- CBT pr. virtuel disk.
- Ændrede diskblokke.
- Bitmap validation.
- Persistent tracking, hvor diskformatet understøtter det.
- Tracking gennem understøttede migrationer.
- CBT-reset.
- Automatisk fallback til fuld backup eller fuld scanning.

QEMU understøtter persistent dirty bitmap-lagring i QCOW2. Andre formater skal håndteres gennem transient tracking eller særskilte validerede storage-mekanismer.

Efter ukontrolleret værtsnedbrud skal bitmapintegritet kontrolleres.

En ugyldig eller manglende bitmap må aldrig medføre en ufuldstændig backup.

Vis CBT-status direkte under hver VM's virtuelle diske.

---

## 19. Integreret Universal Backup Engine

Backup skal være en indbygget del af BBHyper.

Der må ikke kræves Proxmox Backup Server, Xen Orchestra, Veeam eller andre separate backupapplikationer.

Det skal heller ikke være et krav, at backupdestinationen kører BBHyper.

Vi skal kunne anvende eksisterende NAS-enheder, Linux-servere, Windows-servere, objektstorage og lokale diske.

### 19.1 Backupdestinationer

| Destination | Understøttelse |
|---|---|
| BBHyper Backup Node | Native backupdestination med integreret administration. |
| Local Storage | Lokal mappe, disk eller storage pool. |
| USB / External Drive | Ekstern fysisk disk. |
| SFTP | Backup til almindelig SSH/SFTP-server. |
| SMB / Samba | Windows-share, Samba-server eller NAS. |
| NFS | Linux- og NAS-baserede shares. |
| S3 | S3-kompatibelt objektstorage. |
| MinIO | Selvhostet S3-kompatibelt storage. |
| SSH / Rsync | Sikker fil- og dataoverførsel. |
| FTPS | Kompatible krypterede FTP-servere. |
| WebDAV / HTTPS | Kompatible eksterne filservere. |
| Tape | LTO og understøttede tape libraries. |
| Remote BBHyper | En anden lokation med BBHyper. |

Almindelig ukrypteret FTP kan understøttes som eksplicit aktiveret legacy-funktion, men skal som standard være deaktiveret og ledsages af en sikkerhedsadvarsel.

Arkitekturen skal være modulopbygget, så flere storage- og transferprotokoller kan tilføjes senere.

### 19.2 Add Backup Repository

Udvikl en wizard, hvor administratoren vælger destinationstype.

Ved SFTP skal følgende kunne konfigureres:

- Hostname eller IP-adresse.
- Port.
- Brugernavn.
- Adgangskode eller SSH-nøgle.
- Remote path.
- SSH-host fingerprint.
- Båndbreddebegrænsning.

Ved SMB/Samba:

- Hostname eller IP-adresse.
- Share name.
- Domain eller workgroup.
- Brugernavn.
- Adgangskode.
- Undermappe.
- SMB-version.
- Transportbeskyttelse, hvor understøttet.

Ved NFS:

- Serveradresse.
- Export path.
- NFS-version.
- Godkendte mountindstillinger.

Ved S3:

- Endpoint.
- Bucket.
- Region.
- Access key.
- Secret key.
- Prefix.
- TLS.
- Object Lock, hvor understøttet.

Ved local storage:

- Node.
- Storage.
- Mappe.
- Maksimal repositorykapacitet.

Alle destinationer skal have Test Connection.

BBHyper skal kontrollere:

- Forbindelse.
- Autentifikation.
- Læseadgang.
- Skriveadgang.
- Tilgængelig plads, hvis oplysningen findes.
- Understøttede storagefunktioner.
- Konsistens og publicering af backupdata.
- Repositoryformat.
- Kompatibilitet med restore.
- Understøttelse af låsning og immutability.

### 19.3 Backupfunktioner

Implementer:

- Full backup.
- Incremental backup.
- Differential backup.
- CBT.
- Chunk-baseret storage.
- Deduplikering.
- Komprimering.
- Kryptering.
- Checksums.
- Backup manifests.
- Live backup.
- Cold backup.
- Rolling snapshots.
- Backup verification.
- Automatic restore testing.
- File-level restore.
- Disk-level restore.
- Full VM restore.
- Live Restore.
- Read-only backup mounting.
- Off-site synchronization.
- Tape archive.
- Retention.
- Garbage collection.
- Bandwidth limits.
- Concurrent job limits.
- Backup Fleecing.
- Backup namespaces.
- Tagbaserede backups.
- Separate recovery keys.
- Backup chains.
- Automatic retry.

Backupdata skal anvende et dokumenteret, versionsstyret og transportabelt format.

### 19.4 Backup uden agent på destinationen

BBHyper skal selv kunne skrive backupdata til SFTP, SMB, NFS og andre godkendte destinationer.

Der må ikke kræves installation af BBHyper på en ekstern filserver.

En almindelig NAS eller SFTP-server skal kunne fungere som backuprepository.

Deduplikering, komprimering og kryptering skal kunne foretages på BBHyper-noden eller backupgatewayen, før data overføres.

Backupmotoren skal tilpasse sig destinationens capabilities. Den må ikke antage, at alle protokoller har samme locking-, versions-, atomic rename- eller konsistensegenskaber.

Et repository skal kun åbnes for samtidige skrivende klienter, hvis der findes en valideret koordinationsmekanisme.

### 19.5 Backup consistency

Understøt:

- Crash-consistent backup.
- Filesystem-consistent backup.
- Application-consistent backup, hvor gæsteintegrationer understøtter det.

Anvend Guest Agent, filesystem freeze og kompatible Windows VSS-mekanismer efter behov.

En backup skal først registreres som gennemført, når alle nødvendige data og metadata er sikkert publiceret.

En afbrudt backup må aldrig beskadige tidligere recovery points.

---

## 20. Backupjobs og planlægning

Administrator skal kunne oprette backupjobs for:

- Individuelle VM'er.
- Individuelle virtuelle diske.
- Containere.
- Hele clusters.
- Hele datacentre.
- VM-tags.
- Dynamiske grupper.
- Platformens egne metadata.

Understøt:

- Timebaseret backup.
- Daglig backup.
- Ugentlig backup.
- Månedlig backup.
- Brugerdefineret cron-lignende planlægning.
- Manuelle backups.
- Backup før opdatering.
- Backup før migration, efter politik.
- Backup efter bestemte hændelser.

Et backupjob skal kunne anvende flere destinationer.

Eksempel:

- Primær backup til lokal BBHyper Backup Node.
- Sekundær kopi til ekstern SFTP-server.
- Tertiær kopi til S3 eller tape.

Backupjobs skal understøtte afhængigheder:

    Backup > Verification > Off-site Copy > Restore Test

Backupjobbet skal vise:

- Kilde.
- Destination.
- Starttidspunkt.
- Sluttidspunkt.
- Status.
- Datamængde.
- Overførte ændrede blokke.
- Deduplikeringsgrad.
- Komprimeringsgrad.
- Hastighed.
- Fejl.
- Seneste succesfulde backup.
- Næste planlagte backup.

Administrator skal kunne angive maksimal samtidighed og båndbredde pr. repository, cluster, node og job.

---

## 21. Retention og immutable backup

Implementer fleksible opbevaringspolitikker.

Eksempel:

- Seneste 24 timebaserede backups.
- Seneste 14 daglige backups.
- Seneste 8 ugentlige backups.
- Seneste 12 månedlige backups.
- Seneste 5 årlige backups.

Administrator skal kunne konfigurere individuelle politikker.

Understøt:

- Keep last.
- Hourly.
- Daily.
- Weekly.
- Monthly.
- Yearly.
- Manual hold.
- Legal hold, hvor understøttet.
- Protected backups.
- Immutable retention.

Immutable backup skal anvende reel slettebeskyttelse på kompatible destinationer, eksempelvis S3 Object Lock eller understøttet WORM-storage.

En almindelig SMB-, NFS- eller SFTP-destination må ikke vises som immutable, hvis den reelt kan slettes eller ændres gennem administrative credentials.

Backupdata skal kunne beskyttes med separate adgangsrettigheder, separate repositories og separate recovery keys.

Understøt 3-2-1-backupstrategier og vis, om VM'ernes konfigurerede beskyttelsespolitik er opfyldt.

Garbage collection må ikke slette blokke, som stadig refereres af gyldige recovery points.

---

## 22. Restore Center

Udvikl en komplet gendannelsesguide.

Administrator skal kunne vælge:

- Backuprepository.
- Virtuel maskine.
- Gendannelsespunkt.
- Destinationscluster.
- Destinationsnode.
- Destinationsstorage.
- Destinationsnetværk.
- Restore type.

Restoretyper:

- Gendan hele VM'en.
- Gendan enkelte virtuelle diske.
- Gendan enkelte filer.
- Gendan containere.
- Gendan som ny VM.
- Gendan på anden node.
- Gendan på anden lokation.
- Overskriv eksisterende VM efter godkendelse.
- Start VM direkte fra understøttet backup gennem Live Restore.
- Montér backupdisk skrivebeskyttet.

Understøt filbrowsing i kompatible gæstefilsystemer, herunder:

- NTFS.
- FAT.
- exFAT.
- ext4.
- XFS.
- Btrfs.
- Understøttede LVM-partitioner.

Filgendannelse skal kunne udføres uden at gendanne hele VM'en.

Live Restore skal anvende en valideret block-device- eller storage-gateway, der håndterer læsninger, nye writes og efterfølgende fuld materialisering af disken.

Udvikl en selvstændig recovery-CLI, der kan gendanne backups uden en fungerende master.

---

## 23. Automatisk restore health check

BBHyper skal kunne teste, om en backup reelt kan gendannes.

Testprocessen:

1. Vælg et recovery point.
2. Gendan en midlertidig test-VM.
3. Tilslut et isoleret testnetværk.
4. Start VM'en.
5. Kontrollér boot.
6. Kontrollér Guest Agent.
7. Udfør eventuelle applikations-health checks.
8. Registrer testresultat.
9. Fjern midlertidig test-VM og testressourcer sikkert.

Test-VM'en må ikke utilsigtet kommunikere med produktionsnetværket eller anvende samme produktionsidentitet.

Vis separat:

- Backup completed.
- Integrity verified.
- Restore tested.
- Application health verified.

En backup må ikke markeres som restore-tested alene, fordi checksumverificering er gennemført.

---

## 24. Recovery Center – dataredning

BBHyper skal have et avanceret integreret Recovery Center.

Understøt:

- VM'er, der ikke kan starte.
- Defekte storage repositories.
- Orphaned virtuelle diske.
- Manglende VM-konfigurationer.
- Beskadigede snapshot-kæder.
- Beskadigede VHD- og QCOW2-images.
- Import af eksisterende storage.
- Analyse af backing files.
- Analyse af partitionsstrukturer.
- Skrivebeskyttet diskmontering.
- Filudtræk.
- Konvertering af diskimages.
- Redning af læsbare data fra delvist beskadigede images.
- Rekonstruktion af VM-metadata.
- Cluster recovery.
- Master recovery.

Dataredning skal være skrivebeskyttet som standard.

Reparationer og rekonstruktion skal udføres på kopier.

Recoverymiljøet skal isolere behandling af ukendte eller beskadigede diskimages fra almindelige systemservices.

Den almindelige BBHyper ISO skal indeholde:

    Install BBHyper
    Automated Installation
    Recovery Mode
    Hardware Diagnostics
    Rescue Shell

Der skal ikke eksistere et separat Recovery ISO-produkt.

---

## 25. Beskyttelse mod tab af systemdisk

Dette er et særligt vigtigt krav.

Hvis en fysisk hosts operativsystemdisk går i stykker, må administratoren ikke miste adgang til alle eksisterende VM'er alene på grund af manglende metadata.

BBHyper skal automatisk sikkerhedskopiere:

- VM-konfigurationer.
- Diskidentiteter.
- Storage-mapping.
- Snapshot-afhængigheder.
- Cluster metadata.
- Nodekonfiguration.
- Netværkskonfiguration.
- Backupkonfiguration.
- Adgangspolitikker.
- Relevante certifikater og krypterede nøgler.

Metadata skal kunne opbevares:

- I redundant cluster state.
- På en dedikeret BBHyper-node.
- På eksisterende VM-storage i et beskyttet metadataområde, hvor egnet.
- På SFTP.
- På SMB/Samba.
- På NFS.
- På S3.
- Som krypteret offline-backup.

Efter geninstallation skal BBHyper kunne:

1. Identificere eksisterende storage.
2. Importere storage uden formatering.
3. Indlæse tidligere metadata.
4. Rekonstruere VM-konfigurationer.
5. Identificere eksisterende virtuelle diske.
6. Validere disk- og snapshot-afhængigheder.
7. Kontrollere VM ownership.
8. Genregistrere VM'er.
9. Gøre VM'erne tilgængelige igen.

Hvis metadata mangler, skal Recovery Center kunne identificere orphaned disks og tilbyde manuel rekonstruktion.

Der må ikke loves automatisk gendannelse af information, som ikke længere findes.

---

## 26. VM Import og Export

Udvikl en integreret Migration & Import Wizard.

Understøt import fra:

- XCP-ng.
- XenServer.
- VMware ESXi.
- VMware vCenter.
- Proxmox.
- Hyper-V.
- Eksisterende virtuelle diskimages.

Understøt:

- Eksportfiler.
- VHD.
- VHDX.
- VMDK.
- QCOW2.
- RAW.
- OVF.
- OVA.
- XVA, hvor kompatibelt.
- Direkte import gennem understøttede kilde-API'er.

Importguiden skal håndtere:

- CPU.
- RAM.
- Diskkonvertering.
- BIOS og UEFI.
- Boot mode.
- Virtuelle netværkskort.
- Network mapping.
- Storage mapping.
- MAC-adresser.
- VirtIO-drivere.
- Guest Agent.
- Snapshot-afhængigheder.

Kildemaskinen skal som standard bevares uændret.

BBHyper må ikke slette den oprindelige VM efter import uden særskilt administratorgodkendelse.

Understøt cold migration og kompatible inkrementelle migreringsmetoder.

Cross-hypervisor live migration må kun tilbydes, hvis den konkrete metode er teknisk valideret.

---

## 27. Native Network Engine

Anvend Open vSwitch og FRRouting som fundament for BBHypers egen netværksstyring.

Implementer:

- Distributed Virtual Switch.
- Virtual bridges.
- Port groups.
- VLAN.
- VLAN trunking.
- VXLAN.
- EVPN.
- BGP.
- Routing.
- DHCP.
- IPAM.
- NAT.
- Firewall.
- Traffic shaping.
- Network QoS.
- NIC bonding.
- LACP.
- Active-backup.
- Port mirroring.
- WireGuard.
- IPv4.
- IPv6.
- Jumbo frames.
- Redundant uplinks.

Understøt separate netværk til:

- Management.
- VM-trafik.
- Storage.
- Backup.
- Live migration.
- Cluster heartbeat.
- Replikering.

Netværksændringer skal have preview, validering og sikker rollback.

En lokal watchdog skal kunne tilbageføre en management-netværksændring, hvis forbindelsen til masteren mistes.

Kontrollér VLAN, MTU og netværkstilgængelighed før migration.

---

## 28. High Availability

BBHyper skal have sin egen HA-motor.

Overvåg:

- Hoststatus.
- Cluster quorum.
- VM-processer.
- Guest Agent.
- Storage availability.
- Netværk.
- Hardwarestatus.
- CPU- og RAM-kapacitet.

Ved værtsnedbrud skal HA-motoren:

1. Registrere fejlen.
2. Kontrollere quorum.
3. Identificere beskyttede VM'er.
4. Isolere den fejlramte vært gennem fencing.
5. Validere adgang til VM-diske eller replikaer.
6. Vælge en kompatibel destinationshost.
7. Overtage disk ownership sikkert.
8. Starte VM'en.
9. Udføre health checks.
10. Registrere hændelsen.
11. Sende notifikation.

HA må ikke alene baseres på manglende ping-respons.

HA skal fungere uden en aktiv central management-server, når clusterens nødvendige services fortsat er tilgængelige.

Automatisk failover skal afvises ved ukendt disk ownership eller manglende fencing.

Understøt N+1- og N+2-reservation, så clusterens kapacitet er tilstrækkelig ved værtsnedbrud.

---

## 29. Synkron Fault Tolerance

Udvikl et særskilt Fault Tolerance-modul.

Målet er, at en sekundær VM kan overtage en primær VM's aktive kørselstilstand uden almindelig genstart.

Undersøg og evaluer:

- QEMU COLO.
- Checkpoint-replikering.
- CPU-state synchronization.
- Memory-state synchronization.
- Disk write synchronization.
- Network-state synchronization.
- Device-state synchronization.
- Fencing.
- Single-primary-garantier.

Denne funktion skal have en separat kompatibilitetsmatrix.

Almindelig HA-genstart, backup og diskreplikering må aldrig markedsføres som synkron Fault Tolerance.

Funktionen skal betragtes som eksperimentel, indtil overtagelse af reel kørselstilstand er valideret under kontrollerede fejltests.

---

## 30. Resource Scheduler

Udvikl egen intelligent ressourcefordeling.

Analyser:

- CPU-forbrug.
- CPU ready time eller tilsvarende ventetidsmålinger.
- RAM-forbrug.
- NUMA.
- Storage latency.
- IOPS.
- Storagekapacitet.
- Netværksbelastning.
- GPU-tilgængelighed.
- Hardwarestatus.
- HA-reserve.
- CPU-kompatibilitet.
- Affinity.
- Anti-affinity.
- Placeringspolitikker.
- Energiforbrug.

Understøt tre tilstande:

**Manual:** Administratoren vælger selv placering.

**Advisory:** BBHyper foreslår optimeringer og forklarer hvorfor.

**Automatic:** BBHyper udfører godkendte optimeringer automatisk.

Implementer hysterese, cooldown og samtidighedsgrænser.

VM'er må ikke flyttes konstant mellem hosts som følge af kortvarige belastningsændringer.

Energistyring skal kunne konsolidere workloads og sætte ledige værter i standby gennem understøttet Wake-on-LAN eller BMC.

Quorum, HA-reserve og storage-redundans må aldrig kompromitteres.

---

## 31. Replication og Disaster Recovery

BBHyper skal understøtte:

- Lokal diskreplikering.
- Cross-host replication.
- Cross-cluster replication.
- Cross-site replication.
- CBT-baseret inkrementel replikering.
- Planlagt replikering.
- Kontinuerlig replikering, hvor understøttet.
- Reverse replication.
- Failback.

Udvikl en Recovery Plan Wizard.

Administrator skal kunne konfigurere:

- Primær lokation.
- Sekundær lokation.
- Beskyttede VM'er.
- RPO.
- RTO.
- Replikeringsinterval.
- Storage mapping.
- Network mapping.
- IP-adresser.
- Opstartsrækkefølge.
- Afhængigheder mellem tjenester.
- Health checks.
- Manuel eller automatisk failover efter politik.
- Isolerede recovery-tests.

Systemet skal dokumentere faktisk opnået RPO og RTO.

Cross-site failover må ikke aktivere en sekundær VM, før den primære er sikkert isoleret, eller en valideret mekanisme forhindrer samtidige writes.

---

## 32. Hardware Management

BBHyper skal kunne overvåge fysisk serverhardware direkte.

Prioriter kompatibilitet med:

- Dell PowerEdge.
- Dell PowerEdge VRTX.
- Dell blade-servere, herunder M620.
- HPE ProLiant.
- Lenovo ThinkSystem.
- Supermicro.
- Specialbyggede servere.

Anvend:

- Redfish.
- IPMI.
- Dell iDRAC.
- SMART.
- NVMe health logs.
- Hardware RAID-værktøjer.
- Linux hardware sensors.

Vis:

- Producent.
- Model.
- Serienummer.
- CPU-model.
- Sockets.
- Kerner.
- Tråde.
- RAM-moduler.
- ECC-fejl.
- RAID-controllere.
- RAID-arrays.
- Fysiske diske.
- Virtuelle RAID-diske.
- Diskserienumre.
- Fysisk diskplacering.
- Disktemperaturer.
- Blæsere.
- Strømforsyninger.
- Strømforbrug.
- Netværkskort.
- Firmwareversioner.
- BIOS-version.
- Hardwarealarmer.

BBHyper skal så vidt muligt kunne skelne mellem problemer på:

- Fysisk disk.
- RAID-controller.
- SAN-forbindelse.
- Storage backend.
- Virtuel disk.
- Gæstens filsystem.

Hardwaredata, der ikke kan indhentes, skal vises som Unknown eller Unsupported.

---

## 33. GitHub Update Center

BBHyper skal have et fuldt integreret opdateringssystem baseret på vores GitHub-repository.

Administrator skal kunne opdatere hele infrastrukturen direkte fra webinterfacet.

Der må ikke kræves manuel SSH eller git pull på hver node.

### 33.1 Release channels

Understøt:

- Stable.
- Beta.
- Development.

Stable skal være standard på produktionsservere.

### 33.2 Update Center

Vis:

- Installeret version.
- Seneste tilgængelige version.
- Version pr. node.
- Release notes.
- Sikkerhedsopdateringer.
- Kompatibilitetsstatus.
- Downloadstatus.
- Opdateringsstatus.
- Behov for genstart.
- Opdateringshistorik.
- Fejl.

Handlinger:

- Check for updates.
- Download update.
- Update selected nodes.
- Update entire cluster.
- Schedule update.
- Retry update.
- Cancel pending update.
- Rollback, hvor sikkert understøttet.

### 33.3 Opdatering gennem master

Masteren skal:

1. Kontrollere GitHub Releases for nye versioner.
2. Hente release manifest.
3. Validere manifestets signatur.
4. Kontrollere versionskompatibilitet.
5. Hente opdateringspakken.
6. Validere SHA256-checksum.
7. Opbevare pakken i lokal update cache.
8. Distribuere pakken til valgte nodes.
9. Verificere pakken på hver node.
10. Starte godkendte opdateringsjobs.
11. Gennemføre health checks.

Nodes skal som udgangspunkt ikke hente den samme opdatering individuelt fra GitHub.

GitHub skal understøttes både som offentligt og privat repository.

Private repositories skal anvende sikre, afgrænsede read-only credentials.

### 33.4 Offline-opdatering

BBHyper skal kunne:

- Importere signerede update packages.
- Anvende lokale mirrors.
- Distribuere opdateringer uden internetadgang på nodes.
- Fortsætte normal drift, hvis GitHub er utilgængeligt.

GitHub skal være distributionskanal, ikke en nødvendig driftsafhængighed.

### 33.5 Sikker softwaredistribution

Implementer:

- Digital signering.
- Betroede signeringsnøgler.
- SHA256-checksums.
- Release manifest.
- Beskyttelse mod uautoriseret downgrade.
- Nøglerotation.
- Kompatibilitetskontrol.
- Backup af konfiguration før opdatering.
- Sikker database migration.
- Reconciliation efter afbrudte opdateringer.
- Kontrolleret rollback.

Produktionsservere må ikke opdateres gennem ukontrolleret git pull.

---

## 34. Rolling Cluster Updates

Når administratoren vælger Update entire cluster, skal BBHyper:

1. Kontrollere cluster quorum.
2. Kontrollere hardwarestatus.
3. Kontrollere storage-redundans.
4. Kontrollere HA-reserve.
5. Kontrollere backupstatus.
6. Kontrollere versionskompatibilitet.
7. Vælge første node.
8. Aktivere maintenance mode.
9. Migrere kompatible VM'er væk.
10. Installere opdateringen.
11. Genstarte noden, hvis nødvendigt.
12. Kontrollere kernel.
13. Kontrollere systemservices.
14. Kontrollere netværk.
15. Kontrollere storage.
16. Kontrollere cluster membership.
17. Afslutte maintenance mode.
18. Fortsætte med næste node.

VM'er med passthrough eller migrationsbegrænsninger skal identificeres før opdateringen.

Hvis en node fejler efter opdatering, skal processen stoppes.

Administratorens godkendelse skal kræves ved nødvendig nedetid.

Rollback skal kun tilbydes, hvis versions- og dataformatkompatibilitet er valideret.

---

## 35. Persistent Job Engine

Udvikl en persistent distribueret jobmotor.

Alle længerevarende opgaver skal afvikles som jobs:

- Nodeinstallation.
- VM-oprettelse.
- VM-import.
- Migration.
- ISO-download.
- Storageoperationer.
- Snapshots.
- Backup.
- Restore.
- Replikering.
- Recovery.
- Opdateringer.
- Vedligeholdelse.

Jobstatus:

- Queued.
- Validating.
- Installing.
- Downloading.
- Running.
- Migrating.
- Rebooting.
- Waiting for node.
- Waiting for approval.
- Paused.
- Retrying.
- Completed.
- Failed.
- Cancelled.
- Recovery required.

Hvert job skal have:

- Globalt job-ID.
- Bruger.
- Berørte ressourcer.
- Starttid.
- Sluttid.
- Progress.
- ETA, hvor beregnelig.
- Log.
- Fejlbeskrivelse.
- Operation journal.

Implementer idempotency, resource locking, timeouts, genforsøg og sikker oprydning.

Jobmotoren skal kunne genoptage overvågning efter genstart af master eller nodes.

Destruktive jobs må ikke automatisk gentages, hvis tidligere resultat er ukendt.

---

## 36. Dashboard og Monitoring

Dashboard skal vise:

- Datacentre.
- Clusters.
- Antal nodes.
- Online og offline nodes.
- Aktive og stoppede VM'er.
- Containere.
- CPU-kapacitet.
- RAM-kapacitet.
- Allokerede ressourcer.
- Faktisk ressourceforbrug.
- Storagekapacitet.
- Storage latency.
- IOPS.
- Diskaktivitet.
- Netværkstrafik.
- Hardwarestatus.
- HA-status.
- Backupstatus.
- Replikeringsstatus.
- RPO og RTO.
- Aktive jobs.
- Opdateringer.
- Kritiske hændelser.
- Kapacitetsprognoser.

Understøt historiske grafer og retention for målinger.

Administrator skal kunne tilpasse dashboardwidgets og filtrere efter datacenter, cluster, node eller VM.

Status for utilgængelige nodes skal markeres som ukendt med tidspunktet for seneste kontakt.

Vis aldrig gamle målinger som realtime-data.

---

## 37. Alarmer og notifikationer

Understøt notifikationer ved:

- Host offline.
- VM stopped unexpectedly.
- Storage failure.
- Disk failure.
- RAID degraded.
- SMART warning.
- ECC error.
- High temperature.
- High CPU usage.
- Memory pressure.
- Storage capacity warning.
- Backup failed.
- Restore failed.
- Replication delayed.
- HA failover.
- Quorum lost.
- Update available.
- Update failed.
- Certificate expiration.
- Node installation failed.

Notifikationskanaler:

- Webinterface.
- E-mail / SMTP.
- Webhooks.
- Microsoft Teams.
- Slack.
- Discord.
- Andre kompatible webhook-integrationer.

Eksterne notifikationsintegrationer skal være valgfrie.

Understøt severity levels, deduplikering af alarmer, cooldown, maintenance suppression og acknowledgement.

---

## 38. Brugere, roller og Self-Service

Standardroller:

- Super Administrator.
- Datacenter Administrator.
- Cluster Administrator.
- Infrastructure Operator.
- Backup Administrator.
- Storage Administrator.
- Network Administrator.
- Support Technician.
- Auditor.
- Read Only.
- Self-Service User.

Understøt:

- Ressourcebaserede rettigheder.
- Arvede rettigheder.
- Brugergrupper.
- Organisationer.
- Ressourcepuljer.
- CPU-kvoter.
- RAM-kvoter.
- Storagekvoter.
- Netværksadgang.
- VM-skabeloner.
- Konsoladgang.
- Backupadgang.

Self-service-brugere skal kunne oprette VM'er fra godkendte templates inden for deres tildelte kvoter.

Kritiske handlinger skal kunne kræve ekstra godkendelse.

---

## 39. Sikkerhed

Implementer sikkerhed fra første commit.

Krav:

- Lokal autentifikation.
- OpenID Connect.
- SSO.
- TOTP.
- WebAuthn.
- Active Directory.
- LDAP.
- Granulær RBAC.
- API-tokens.
- Token expiration.
- Token revocation.
- Mutual TLS.
- Unikke nodecertifikater.
- Krypteret kommunikation.
- Krypteret migration.
- Storage encryption, hvor understøttet.
- Central nøglestyring.
- Audit logging.
- Signed updates.
- Rate limiting.
- Session management.
- Secret storage.
- Isolerede VM-processer.
- Uprivilegerede containere som standard.
- Sikker browserkonsol.
- Beskyttelse mod privilege escalation.

Implementer beskyttelse mod:

- SQL injection.
- XSS.
- CSRF.
- SSRF.
- DNS-rebinding.
- Path traversal.
- Command injection.
- Brute force.
- Uautoriseret adgang.
- Supply chain-angreb.

ISO-download og storage browser skal være særligt beskyttet mod SSRF og uautoriseret adgang til systemfiler.

Privilegerede handlinger skal anvende begrænsede, typede og validerede systeminterfaces.

Ingen standardadgangskoder.

Ingen credentials i GitHub, logfiler eller frontend-bundles.

Ingen permanent eksponering af interne management-sockets.

Separate produktions- og backupcredentials skal understøttes.

---

## 40. REST API og CLI

Udvikl et versioneret REST API med OpenAPI-dokumentation.

Eksempler:

    GET /api/v1/datacenters
    GET /api/v1/clusters
    GET /api/v1/nodes
    POST /api/v1/nodes/install
    GET /api/v1/vms
    POST /api/v1/vms
    POST /api/v1/vms/:id/start
    POST /api/v1/vms/:id/migrate
    GET /api/v1/storage
    GET /api/v1/iso/catalog
    POST /api/v1/iso/download
    GET /api/v1/backup/repositories
    POST /api/v1/backup/repositories
    POST /api/v1/backup/jobs
    POST /api/v1/restore
    GET /api/v1/updates
    POST /api/v1/updates/check
    POST /api/v1/updates/install
    GET /api/v1/tasks
    GET /api/v1/alerts

Udvikl en selvstændig CLI:

    bbhyper node list
    bbhyper node add
    bbhyper node install
    bbhyper cluster create
    bbhyper cluster join
    bbhyper vm list
    bbhyper vm create
    bbhyper vm start
    bbhyper vm migrate
    bbhyper disk inspect
    bbhyper storage list
    bbhyper iso catalog
    bbhyper iso download
    bbhyper backup repository add
    bbhyper backup create
    bbhyper backup verify
    bbhyper backup restore
    bbhyper recovery inspect
    bbhyper update check
    bbhyper update download
    bbhyper update install
    bbhyper update cluster
    bbhyper diagnostics collect

De angivne kommandoer og endpoints er planlagte grænseflader, som skal implementeres og dokumenteres.

API, CLI og webinterface skal anvende samme backend og sikkerhedsmodel.

Understøt automatisering gennem Terraform og Ansible.

---

## 41. Lokal serverkonsol

Udvikl BBHyper Console som lokal terminalbaseret administrationskonsol.

Vis ved opstart:

- BBHyper-logo.
- Hostname.
- Management-IP.
- Softwareversion.
- CPU.
- RAM.
- Storage.
- Aktive VM'er.
- Clusterstatus.
- Hardwarestatus.

Lokal konsol skal kunne håndtere:

- Netværkskonfiguration.
- Genstart.
- Nedlukning.
- Diagnostik.
- Recovery mode.
- Cluster join.
- Kontrolleret shell-adgang.
- Reset af management-netværk.
- Opdateringer.
- Certifikat- og adgangsrecovery efter sikker godkendelse.

Konsollen skal fungere, selv hvis master eller management-netværket er utilgængeligt.

### Værtskonsol i webpanelet

Superadministratorer kan fra en tilsluttet værts side åbne en root-terminal med deres aktive BBHyper-session. Management og agenten verificerer den valgte vært over mTLS. BBHyper registrerer bruger, vært og tidspunkt ved åbning og lukning. Terminalen afsluttes ved afbrudt forbindelse eller tilbagekaldt adgang.

---

## 42. Datamodel

Anvend PostgreSQL til management-data, brugere, historik, rapportering og jobadministration.

Anvend etcd til distribueret cluster state og kritisk ownership.

Datamodellen skal indeholde:

- Organizations.
- Datacenters.
- Clusters.
- Nodes.
- Node roles.
- Virtual machines.
- Containers.
- Virtual disks.
- Physical disks.
- Storage repositories.
- Storage pools.
- Networks.
- IP pools.
- ISO catalog.
- ISO files.
- ISO references.
- Installation jobs.
- Templates.
- Backup repositories.
- Backup jobs.
- Backup snapshots.
- Backup manifests.
- Backup chunks.
- Replication jobs.
- Recovery plans.
- Resource policies.
- Users.
- Groups.
- Roles.
- Permissions.
- API tokens.
- Tasks.
- Events.
- Alerts.
- Audit logs.
- Hardware inventory.
- Capabilities.
- Update packages.
- Release history.
- Encrypted credential references.

Alle ressourcer skal anvende globalt entydige UUID'er.

Runtime-status skal indhentes fra den faktiske host, QEMU-processen og relevante storagekomponenter.

Management-databasen må ikke kunne tilsidesætte kritisk VM ownership uden clusterens sikre koordinationsmekanismer.

---

## 43. Repository-struktur

Anvend ét samlet monorepository:

    BBHyper/
      host-os/
      iso-builder/
      installer/
      ssh-bootstrap/
      node-agent/
      compute-engine/
      container-engine/
      cluster-engine/
      storage-engine/
      network-engine/
      backup-engine/
        repositories/
          native/
          local/
          sftp/
          smb/
          nfs/
          s3/
          rsync/
          ftps/
          webdav/
          tape/
        deduplication/
        compression/
        encryption/
        verification/
        restore/
      recovery-engine/
      replication-engine/
      ha-engine/
      fault-tolerance/
      scheduler/
      hardware-engine/
      update-engine/
      update-distributor/
      content-library/
        os-catalog/
        download-engine/
        storage-browser/
        iso-lifecycle/
        unattended-install/
      monitoring/
      job-engine/
      management-api/
      management-ui/
      authentication/
      cli/
      guest-tools/
      database/
      packaging/
      deployment/
      security/
      tests/
      documentation/
      .github/
        workflows/
        ISSUE_TEMPLATE/

Alle moduler skal være dele af samme BBHyper-produkt.

Ingen parallelle separate produkter skal udvikles.

---

## 44. GitHub Actions og automatiserede releases

GitHub Actions skal automatisk kunne udføre:

- Code validation.
- Formatting.
- Linting.
- Unit tests.
- Integration tests.
- Security scanning.
- Dependency scanning.
- Database migration tests.
- API contract tests.
- Package build.
- ISO build.
- Update package build.
- Release signing.
- SBOM generation.
- Release publication.

En godkendt release skal indeholde:

    BBHyper-amd64.iso
    bbhyper-update-amd64.tar.zst
    release-manifest.json
    release-manifest.sig
    SHA256SUMS
    SBOM.json

Hvis installationsimaget overstiger GitHubs maksimale størrelse for individuelle releasefiler, skal der anvendes signerede downloadreferencer til godkendt ekstern filhosting eller en verificeret opsplitning, som automatisk rekonstruerer det ene officielle ISO-image.

Brugeren skal fortsat opleve BBHyper som ét installationsimage.

Alle releases skal indeholde:

- Versionsnummer.
- Release notes.
- Digital signatur.
- Checksums.
- Kompatibilitetsmatrix.
- Testresultater.
- Kendte begrænsninger.

Produktionsreleases må ikke publiceres alene på baggrund af en vilkårlig commit.

---

## 45. Feature Registry og Capability Management

Alle 100 funktioner skal registreres i en central feature registry.

Status:

- Not implemented.
- In development.
- Experimental.
- Implemented.
- Production validated.
- Unsupported on current environment.

Systemet skal identificere understøttede capabilities på:

- Node.
- Cluster.
- Storage.
- Netværk.
- CPU.
- GPU.
- Backuprepository.
- Operativsystem.
- Installeret softwareversion.

Hvis en funktion ikke understøttes, skal brugerinterfacet forklare hvorfor.

Eksempel:

- GPU-passthrough kræver kompatibel IOMMU.
- Live migration kræver kompatibel CPU og hardware.
- Immutable backup kræver en destination med reel slettebeskyttelse.
- Persistent CBT afhænger af diskformat og storage.
- Synkron Fault Tolerance kræver valideret hardware- og gæstekompatibilitet.

Ingen funktion må markeres som produktionsklar alene på baggrund af mocktests.

---

## 46. Definition of Done

BBHyper må ikke betragtes som produktionsklar, før følgende er demonstreret i et reelt testmiljø:

### Installation

- Installation fra ét samlet ISO-image.
- Første server fungerer som master og virtualiseringshost.
- Yderligere node installeres automatisk via SSH.
- Installation kan genoptages efter reboot.
- Node registreres automatisk.
- Bootstrap-credentials fjernes.
- Installation fungerer med lokale installationspakker.

### Virtualisering

- Linux-VM kan oprettes og startes.
- Windows-VM kan oprettes og startes.
- LXC-container kan oprettes.
- Browserkonsol fungerer.
- Hotplug fungerer på understøttede gæster.
- VM'er fortsætter ved genstart af management-services.

### ISO

- Valg af Ubuntu 24.04 finder korrekt installationsimage automatisk.
- ISO downloades direkte til destinationsnoden.
- ISO tilsluttes VM'en.
- Automatisk installation fungerer på kompatible operativsystemer.
- Midlertidig ISO fjernes efter verificeret installation.
- Manuel URL fungerer.
- Manuel filsti fungerer.
- Visuel storage browser fungerer.
- Upload fungerer.
- Permanente ISO-filer slettes aldrig automatisk.
- Eksterne ISO-filer forbliver uændrede.
- ISO-filer kan genbruges af flere samtidige installationer.

### Storage og recovery

- Virtuelle diske kan oprettes og udvides.
- Storage migration fungerer.
- VHD og VMDK kan importeres.
- CBT-baseret backup fungerer.
- Orphaned disks kan identificeres.
- Eksisterende storage kan importeres uden formatering.
- Tab af systemdisk kan håndteres gennem metadata recovery.

### Backup

- Backup til BBHyper-node fungerer.
- Backup til lokal disk fungerer.
- Backup til SFTP fungerer.
- Backup til SMB/Samba fungerer.
- Backup til NFS fungerer.
- Backup til S3 fungerer.
- Alternative repositories testes individuelt.
- Inkrementel backup fungerer.
- Deduplikering fungerer.
- Komprimering og kryptering fungerer.
- Backup verification fungerer.
- File Restore fungerer.
- Disk Restore fungerer.
- Full VM Restore fungerer.
- Restore uden fungerende master fungerer.
- Automatisk restore-test fungerer.
- Afbrudt backup beskadiger ikke tidligere recovery points.
- Ugyldig CBT medfører sikker fallback.
- Immutable-status vises kun ved reel understøttelse.

### Cluster og HA

- Flere hosts kan danne cluster.
- Live migration fungerer under reel belastning.
- HA fungerer ved fysisk værtsnedbrud.
- Quorum håndteres korrekt.
- Fencing fungerer.
- Split-brain forhindres.
- Eksisterende VM'er fortsætter ved tab af master.
- Redundant controller-failover fungerer.
- Disaster recovery og failback fungerer.

### GitHub og opdateringer

- GitHub Actions kan bygge BBHyper ISO.
- GitHub Actions kan bygge signerede opdateringspakker.
- Update Center kan finde en godkendt release.
- Master kan hente og distribuere opdateringer.
- Manipulerede pakker afvises.
- Rolling updates fungerer.
- En fejlet opdatering stopper videre udrulning.
- Offline-opdatering fungerer.
- BBHyper fungerer ved tab af GitHub eller internet.

### Sikkerhed

- RBAC er valideret.
- Adgangsisolering er valideret.
- API-sikkerhed er testet.
- ISO-download er beskyttet mod SSRF.
- Storage browser er beskyttet mod path traversal.
- Secrets forekommer ikke i logs.
- Audit logging fungerer.
- Sikkerheds- og belastningstests er gennemført.

Alle 100 funktioner skal have individuelle acceptkriterier.

Hardwareafhængige funktioner skal testes på relevant hardware.

Synkron Fault Tolerance skal have særskilt produktionsvalidering, før den må markedsføres som færdig.

---

## 47. Udviklingsrækkefølge til Codex

Start med at undersøge vores eksisterende GitHub-repository og eventuelle tidligere udviklede komponenter.

Opret derefter projektets arkitektur, dokumentation, feature registry og automatiserede buildsystem.

### Milepæl 1 – Fundament

- GitHub repository.
- Projektstruktur.
- CI/CD.
- Host OS.
- Samlet ISO.
- Installer.
- Lokal konsol.
- Node Agent.
- Første native KVM-VM.

### Milepæl 2 – Management og installation

- Management API.
- Webinterface.
- Dashboard.
- Ressourcetræ.
- VM-manager.
- Container-manager.
- Automatisk SSH-nodeinstallation.
- GitHub Update Center.

### Milepæl 3 – Storage og networking

- Storage Engine.
- Network Engine.
- Virtuelle diske.
- ZFS.
- LVM-thin.
- NFS.
- SMB.
- Ceph.
- ISO-katalog.
- Automatisk ISO-download.
- Visuel storage browser.
- ISO-livscyklus.
- Unattended installation.

### Milepæl 4 – Cluster

- Cluster Engine.
- Quorum.
- Fencing.
- Ownership.
- Live migration.
- Storage migration.
- Resource Scheduler.

### Milepæl 5 – Backup og recovery

- Universal Backup Engine.
- SFTP.
- SMB/Samba.
- NFS.
- S3.
- Alternative backupdestinationer.
- CBT.
- Deduplikering.
- Komprimering.
- Kryptering.
- Backup verification.
- Restore Center.
- Recovery Center.
- Metadata recovery.

### Milepæl 6 – Enterprise

- High Availability.
- Disaster Recovery.
- Replikering.
- Rolling updates.
- Hardware Management.
- Avanceret monitoring.
- Resource policies.
- Self-service.
- Terraform og Ansible.
- Enterprise backupfunktioner.

### Milepæl 7 – Produktionsvalidering

- Fysiske hardwaretests.
- Nested virtualization tests.
- Belastningstests.
- Fejlinjektion.
- Security tests.
- Dokumentation.
- Signerede builds.
- GitHub Releases.
- Kompatibilitetsmatrix.

Milepælene beskriver implementeringsrækkefølgen. De reducerer ikke kravene til den komplette platform.

---

## 48. Afsluttende instruktion til Codex

BBHyper skal udvikles som én komplet selvstændig virtualiseringsplatform.

Det skal ikke være et dashboard oven på Proxmox, XCP-ng, VMware eller andre eksisterende virtualiseringsprodukter.

Vi har GitHub til at holde styr på hele udviklingen, versionshistorikken, dokumentationen, fejlrettelserne, automatiserede builds og fremtidige opdateringer.

Alt skal indgå i samme projekt.

Vi skal kunne installere BBHyper på den første fysiske server fra ét ISO-image.

Derefter skal vi kunne installere yderligere nodes ved blot at angive IP-adresse og SSH-rootoplysninger i administrationspanelet.

BBHyper skal selv installere alle nødvendige komponenter og automatisk registrere noden.

Når vi opretter en VM, skal vi kunne vælge eksempelvis Ubuntu 24.04, hvorefter BBHyper selv finder og downloader det korrekte installationsimage, tilslutter det til VM'en og rydder op efter installationen.

Hvis vi selv har lagt en ISO-fil ind, uploadet den eller angivet dens placering, må BBHyper aldrig automatisk slette den.

Backup skal kunne gemmes på både BBHyper-noder og eksisterende eksterne destinationer som SFTP, SMB/Samba, NFS, S3, lokale diske og andre kompatible storageprotokoller.

Vi må ikke være tvunget til at installere en bestemt backupserver hos destinationen.

BBHyper skal kunne opdatere sig selv gennem vores GitHub-releases og distribuere opdateringer automatisk til alle tilknyttede nodes.

Der skal ikke være falske knapper, simuleret funktionalitet eller skjulte afhængigheder af konkurrerende virtualiseringsplatforme.

Det endelige produkt skal være et reelt, komplet og professionelt alternativ til VMware, Proxmox og XCP-ng.

**Ét system. Ét installationsimage. Ét GitHub-repository. Ét administrationsinterface. BBHyper.**