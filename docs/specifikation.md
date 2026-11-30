# MVP – Unified Virtualization Platform v1.0

## 1. Projektbeskrivelse

Udvikl en komplet, selvhostet virtualiseringsplatform til central administration af fysiske servere, virtuelle maskiner, containere, storage, netværk, backup og disaster recovery på tværs af flere datacentre.

Platformen skal kombinere de bedste funktioner fra:

- VMware vCenter og vSphere
- Xen Orchestra og XCP-ng
- Proxmox Virtual Environment
- Proxmox Datacenter Manager
- Proxmox Backup Server

Der skal udvikles et selvstændigt, moderne administrationsinterface med reel funktionalitet gennem API-integrationer og egne backendmoduler.

Der skal ikke udvikles en ny hypervisor fra bunden. Proxmox VE skal anvendes som virtualiseringsmotor.

Alle 100 funktionskrav skal indgå i projektet fra begyndelsen. Hardware- og versionsafhængige funktioner skal aktiveres efter kompatibilitetskontrol. Funktioner, der kræver særskilt forskning og udvikling, må ikke præsenteres som produktionsklare, før de er testet.

## 2. Grundlæggende krav

- 100 % selvhostet.
- Ingen obligatoriske eksterne cloudtjenester.
- Ingen obligatorisk telemetri.
- Administration af eksisterende Proxmox-installationer uden geninstallation.
- Understøttelse af standalone-servere og klynger.
- Understøttelse af flere geografiske lokationer.
- Ingen applikationsfastsatte begrænsninger på antal værter, VM'er eller containere.
- Modulopbygget arkitektur.
- Central opdateringsfunktion.
- Dansk og engelsk sprog.
- Light mode og dark mode.
- Alle primære funktioner skal kunne betjenes direkte fra webinterfacet.
- Eksisterende VM'er skal fortsætte med at fungere, hvis administrationsplatformen er offline.
- Platformen skal kunne installeres både fysisk og som virtuel maskine.
- Ingen mockdata eller knapper uden reel funktionalitet i produktionsmiljøet.

## 3. Teknisk arkitektur

Anvend følgende teknologier som udgangspunkt:

| Komponent | Teknologi |
|---|---|
| Frontend | React, TypeScript, Tailwind CSS |
| Backend | Go |
| Database | PostgreSQL |
| Job Engine | Redis med persistent jobstatus i PostgreSQL |
| Hypervisor | Proxmox VE / KVM |
| Container Engine | LXC |
| Multi-cluster | Proxmox Datacenter Manager |
| Backup Engine | Proxmox Backup Server |
| Metrics | Prometheus |
| Browser Console | noVNC, xterm.js |
| Reverse Proxy | Nginx |
| API | REST API med OpenAPI |
| Realtime | WebSocket og SSE |
| Hardware Management | Redfish, IPMI og iDRAC |
| Deployment | Docker Compose og systemd |

Backend skal implementere separate adapters til PVE, PDM og PBS.

Brug dokumenterede API'er frem for direkte manipulation af systemfiler. Hvis en funktion ikke har en egnet API, kan en sikker, begrænset host-agent anvendes.

Host-agenten må ikke give ubegrænset root-shell-adgang til administrationspanelet.

Proxmox skal være autoritativ datakilde for den faktiske tilstand af infrastrukturen. Platformens egen database skal indeholde politikker, brugerindstillinger, opgavehistorik og synkroniserede metadata.

## 4. Webinterface og navigation

Designet skal være professionelt, minimalistisk og informationsrigt. Det skal visuelt fremstå som et moderne enterprise- og NOC-system.

Hovedmenuen skal indeholde:

- Dashboard
- Datacenters
- Clusters
- Hosts
- Virtual Machines
- Containers
- Storage
- Networking
- Content Library
- Backups
- Replication
- Disaster Recovery
- High Availability
- Maintenance
- Automation
- Monitoring
- Alerts
- Tasks
- Activity Log
- Users & Permissions
- Settings
- System Updates

Interfacet skal understøtte et hierarkisk ressourcetræ, global søgning, filtrering, tags, massehandlinger, favoritter, brugerdefinerede dashboards og liveopdatering af opgaver.

## 5. Installation og klargøring – funktion 1–10

1. **Fælles webpanel:** Registrer og administrer alle PVE-, PDM- og PBS-instanser på tværs af lokationer. Automatisk discovery af ressourcer efter godkendt tilslutning.
2. **KVM:** Oprettelse, redigering, start, stop, genstart, suspendering og sletning af Windows- og Linux-VM'er.
3. **LXC:** Komplet administration af privilegerede og uprivilegerede containere.
4. **Templates:** Oprettelse af skabeloner, linked clones, full clones og masseudrulning.
5. **ISO Library:** Centralt ISO-katalog med direkte serverdownload, batch-download, private mirrors, checksum og distribution.
6. **Cloud-init:** Automatisk konfiguration af brugere, SSH-nøgler, DNS, IP-adresser og netværk.
7. **UEFI og TPM:** Administration af BIOS, OVMF, Secure Boot, EFI-diske og vTPM.
8. **Import:** Guidet import fra VMware ESXi, XCP-ng og andre kompatible formater med konvertering af diske og hardwarekonfiguration.
9. **Eksport:** Eksport af VM-konfiguration og diske i kompatible formater såsom RAW, QCOW2, VMDK og OVF/OVA.
10. **PXE:** Netværksinstallation og konfigurerbar bootrækkefølge.

## 6. VM-ressourcer og hardware – funktion 11–20

11. CPU- og RAM-grænser, prioritering og ressourcepolitikker. Reservationer håndhæves via understøttede mekanismer og admission control.
12. CPU-, RAM-, disk- og NIC-hotplug, hvor gæsten understøtter det.
13. Dynamisk memory ballooning.
14. NUMA og CPU-affinitet.
15. CPU-kompatibilitetsprofiler mellem værter.
16. GPU-passthrough og vGPU på understøttet hardware med nødvendige drivere og licenser.
17. Nested virtualization.
18. SR-IOV og PCI-passthrough.
19. QEMU Guest Agent med IP-adresser, gæstestatus og filesystem freeze.
20. Automatisk opstarts- og nedlukningsrækkefølge med afhængigheder.

## 7. Storage Management – funktion 21–30

21. Lokalt ZFS-lager med komprimering, snapshots og redundans.
22. Ceph med OSD-, MON-, MGR-, pool- og kapacitetsadministration.
23. NFS, SMB, iSCSI, Fibre Channel og kompatibel SAN/NAS.
24. Thin provisioning med overvågning af overprovisionering.
25. Lagerpolitikker pr. VM, herunder redundans, ydelse og placering.
26. Begrænsning af disk-IOPS og throughput.
27. Fysisk diskoversigt med serienummer, model, SMART og diskstatus.
28. Multipath-management og overvågning af SAN-forbindelser.
29. Automatisk lagerplacering og anbefalinger om diskflytning.
30. Udvidelse af virtuelle diske under drift, hvor understøttet.

Der skal desuden vises storage latency, disk queue depth, læse- og skrivehastighed, IOPS, faktisk forbrug og forventet restkapacitet.

## 8. Networking – funktion 31–40

31. Central administration af virtuelle switches, bridges, VLAN og uplinks. Distribuerede switchpolitikker implementeres gennem en konfigurations- og synkroniseringsmotor.
32. SDN med understøttelse af VXLAN og EVPN.
33. Firewall pr. VM, container, host og klynge.
34. Redundante netværksforbindelser via bonding og LACP.
35. Separate management-, storage-, migrations- og backupnetværk.
36. IPAM, DHCP, subnet, IP-puljer og reservationer.
37. Trafikprioritering og båndbreddebegrænsninger gennem understøttede QoS-mekanismer.
38. BGP-routing og krypterede WireGuard-forbindelser mellem lokationer.
39. Port mirroring gennem kompatible switch- eller hostintegrationer.
40. Automatisk validering af VLAN, MTU, uplinks og netværkstilgængelighed.

Netværksændringer skal have en preview-funktion og en sikker rollback-mekanisme, hvor det teknisk er muligt. Fejlkonfiguration må ikke uden advarsel kunne afbryde administrationsforbindelsen.

## 9. Cluster Management – funktion 41–50

41. Live migration mellem kompatible værter.
42. Live storage migration.
43. Dynamisk load balancing med manuel, anbefalet og automatisk tilstand.
44. Affinity- og anti-affinity-regler.
45. Rolling host updates.
46. Host compliance med standardiserede kernel-, pakke-, driver- og softwareprofiler.
47. Live migration mellem kompatible, selvstændige klynger.
48. Automatisk installation og registrering af fysiske servere.
49. Maintenance mode med automatisk evakuering af egnede VM'er.
50. Energistyring med konsolidering, standby og Wake-on-LAN eller BMC-integration.

Energistyring må aldrig kompromittere quorum, redundans eller reserveret HA-kapacitet.

## 10. High Availability og Disaster Recovery – funktion 51–60

51. Automatisk HA-genstart af beskyttede VM'er ved værtsnedbrud.
52. N+1- og N+2-kapacitetsreservation med admission control.
53. Synkron Fault Tolerance med replikering af aktiv VM-kørselstilstand. Implementeres som særskilt R&D-modul og holdes eksperimentelt, indtil reel overtagelse af CPU-, RAM-, disk- og enhedstilstand er valideret.
54. Planlagt inkrementel ZFS-replikering mellem kompatible værter.
55. Replikering af VM'er til andre datacentre med synlig replikeringsforsinkelse.
56. Disaster Recovery-planer med automatisk opstartsrækkefølge, netværksmapping og isoleret testmiljø.
57. Central overvågning af quorum, fencing og watchdog.
58. Proaktiv HA baseret på hardwarefejl og sundhedstilstand.
59. Guest heartbeat og applikationsovervågning med politisk styrede genstartshandlinger.
60. Kontrolleret failback, reverse replication og tilbageflytning efter nedbrud.

HA, backup, replikering og Fault Tolerance skal behandles som separate beskyttelsesmetoder.

Cross-site failover må ikke automatisk starte en sekundær instans, før den primære er sikkert isoleret, eller en anden valideret mekanisme forhindrer samtidige writes.

## 11. Backup og Restore – funktion 61–70

61. Automatiske snapshots med opbevaringspolitik.
62. Inkrementel og deduplikeret backup via PBS.
63. Automatisk verifikation af backupintegritet.
64. Full VM Restore, Disk Restore og File Restore.
65. Automatisk restore health check med isoleret opstartstest.
66. Immutable og tidslåste backups på understøttede lagersystemer med reel slettebeskyttelse.
67. Krypteret off-site backup og synkronisering.
68. Backup af administrationsplatformen, PDM-konfiguration, klyngemetadata og VM-konfigurationer.
69. Retention policies med daglige, ugentlige, månedlige og årlige backups.
70. Live Restore, hvor PBS og gæstetype understøtter det.

Backup skal kunne gennemføres for både aktive og stoppede gæster. Snapshot- og backupstatus skal vises separat.

## 12. Enterprise Backup – funktion 71–80

71. Fleksible backupmål, herunder lokale datastores, NFS, SMB og understøttet S3.
72. Tape backup, mediesæt og arkivrotation.
73. Lokale backup gateways eller PBS-instanser pr. datacenter.
74. Backupsekvenser med afhængigheder mellem backup, verificering, replikering og restore test.
75. Backup Fleecing.
76. Krypteringsnøgler og offline recovery keys.
77. Begrænsning af samtidige jobs, I/O og netværksbelastning.
78. Backup namespaces med separate adgangsrettigheder og retention.
79. Individuel beskyttelsesstatus, RPO og restore health pr. VM.
80. Skrivebeskyttet adgang til understøttede backupdiske uden fuld restore.

Ingen backup må vises som verified, hvis den kun er gennemført uden integritetskontrol. Ingen backup må vises som restore tested, før en egentlig gendannelsestest er bestået.

## 13. Security og adgangsstyring – funktion 81–90

81. SSO, OpenID Connect og 2FA.
82. Granulær RBAC på datacenter-, klynge-, host-, VM- og storageniveau.
83. Self-service portal med CPU-, RAM- og storagekvoter.
84. REST API, OpenAPI, Terraform- og Ansible-integration.
85. Revisionslog over alle administrative handlinger.
86. API-tokens med afgrænsede rettigheder, udløb og tilbagekaldelse.
87. AD- og LDAP-integration med gruppesynkronisering.
88. Automatisk TLS-certifikatfornyelse via ACME.
89. VM-diskkryptering med central nøglestyring gennem understøttede storage- eller hypervisorintegrationer.
90. Krypteret migration med validering af transport og certifikater.

API-tokens, adgangskoder og krypteringsnøgler skal opbevares sikkert. Ingen hemmeligheder må sendes til browseren eller skrives i almindelige logfiler.

## 14. Monitoring og Diagnostic – funktion 91–100

91. HTML5-browserkonsol til VM'er og containere.
92. Historiske grafer for CPU, RAM, netværk, storage og latency.
93. Alarmer og notifikationer via e-mail, SMTP og webhooks.
94. Tagbaserede backupjobs.
95. Central Task Manager med liveopdateringer og opgavelog.
96. Eksport af metrics til Prometheus og Grafana.
97. Central logopsamling og søgning via syslog.
98. Automatisk generering af support- og diagnostic bundles med fjernelse af følsomme oplysninger.
99. Hardwareovervågning via Redfish, IPMI, iDRAC og understøttede sensorer.
100. Kapacitetsprognoser for CPU, RAM, storage og netværk.

## 15. Globalt dashboard

Dashboardet skal vise:

- Antal datacentre og klynger.
- Samlet antal fysiske værter.
- Online, offline og fejlramte værter.
- Aktive, stoppede og suspenderede VM'er.
- Aktive og stoppede containere.
- Samlet fysisk og virtuel CPU-kapacitet.
- Samlet RAM, allokeret RAM og faktisk RAM-forbrug.
- Samlet storagekapacitet, faktisk forbrug og thin provisioning.
- Netværkstrafik og diskaktivitet.
- HA-status og tilgængelig reservekapacitet.
- Backupstatus og fejlede backups.
- Aktive migrationer, downloads og vedligeholdelsesopgaver.
- Kritiske hardwarealarmer.
- Kommende vedligeholdelse.
- Seneste hændelser.

Alle widgets skal kunne tilpasses, flyttes og filtreres efter datacenter, klynge eller host.

## 16. Central ISO- og Content Library

Content Library skal være et selvstændigt modul med et samlet katalog over:

- Ubuntu
- Debian
- Fedora
- AlmaLinux
- Rocky Linux
- Linux Mint
- FreeBSD
- Windows 10 og 11
- Windows Server
- Proxmox VE
- Rescue- og recovery-systemer
- Egne ISO-filer
- Cloud Images
- LXC Templates
- OVF/OVA-pakker
- Virtuelle diskskabeloner

Automatisk download fra officielle og godkendte kilder, hvor licens- og adgangsvilkår tillader det.

Brugeren skal kunne markere flere images og vælge destination.

Downloadmotoren skal understøtte kø, prioritet, hastighedsbegrænsning, genforsøg, progress bar, ETA, checksum, delvis download og resume, hvor kilden understøtter det.

Private kilder skal understøtte sikre adgangsoplysninger. URL-download skal beskyttes mod SSRF, DNS-rebinding, uautoriseret adgang til interne tjenester og overskrivning af eksisterende filer.

Færdige ISO-filer skal automatisk vises i Create VM Wizard. Filer med forkert checksum må ikke kunne anvendes.

Platformen skal kunne genbruge og distribuere verificerede ISO-filer mellem klynger uden unødvendig gendownload fra internettet.

## 17. Create VM Wizard

Oprettelsesguiden skal samle hele processen:

1. Vælg datacenter, klynge og fysisk vært, eller anvend automatisk placering.
2. Vælg ISO, template, cloud image eller import.
3. Angiv navn, beskrivelse og tags.
4. Konfigurer vCPU, sockets og CPU-model.
5. Konfigurer RAM og memory ballooning.
6. Vælg storage, diskformat, controller og cache.
7. Konfigurer netværk, VLAN, MAC og IP.
8. Konfigurer BIOS, UEFI, Secure Boot og TPM.
9. Konfigurer GPU og passthrough efter behov.
10. Vælg backup-, HA- og replikeringspolitik.
11. Vis samlet konfiguration og kompatibilitetskontrol.
12. Opret VM, start den og åbn konsollen efter brugerens valg.

VM'en skal kunne oprettes med en anbefalet standardkonfiguration uden at brugeren behøver gennemgå alle avancerede indstillinger.

## 18. Host Management og hardware

Hver fysisk vært skal have sin egen administrationsside med:

- Producent, model og serienummer.
- CPU-model, sockets, kerner og tråde.
- RAM-moduler og ECC-fejl, hvor tilgængeligt.
- Fysiske diske og storagecontrollere.
- RAID-status og virtuelle RAID-diske.
- SMART-data.
- Strømforsyninger.
- Temperaturer og blæsere.
- Netværkskort og forbindelseshastighed.
- Firmware- og BIOS-version.
- iDRAC, IPMI eller Redfish-status.
- Uptime og seneste genstart.
- Installerede pakker og opdateringer.
- Alle VM'er og containere på værten.

Platformen skal så vidt muligt kunne skelne mellem fejl på fysiske diske, RAID-controllere, storage paths, virtuelle diske og gæstens filsystem.

Hardwaredata, der ikke kan indhentes, skal vises som ukendt eller ikke understøttet – aldrig som fejlfrit.

## 19. Disk Recovery Center

Udvid backup- og storageadministrationen med et selvstændigt recovery-modul.

Modulet skal kunne håndtere:

- VM'er, der ikke længere kan starte.
- Defekte storage repositories.
- Forældreløse virtuelle diske.
- Manglende VM-konfigurationer.
- Beskadigede snapshot-kæder.
- Import af VHD, VHDX, QCOW2, RAW og VMDK.
- Kontrol af backing-file- og snapshot-afhængigheder.
- Skrivebeskyttet montering af virtuelle diske.
- Filudtræk fra understøttede filsystemer.
- Redning af læsbare data fra delvist beskadigede diskimages.
- Gendannelse af VM-metadata.
- Eksport af reddede data til et andet storageområde.

Recovery skal som standard arbejde skrivebeskyttet på kildedata. Reparation og konvertering skal udføres på en kopi, aldrig direkte på den originale beskadigede disk.

Der må ikke loves gendannelse af fysisk ulæselige data.

## 20. Automated Maintenance Engine

Rolling Update skal fungere som en samlet arbejdsgang:

1. Kontroller klyngens quorum, hardwarestatus og redundans.
2. Kontroller backupstatus og tilgængelig kapacitet.
3. Vælg en vært.
4. Sæt værten i maintenance mode.
5. Migrer kompatible VM'er til andre værter.
6. Stop processen, hvis kritiske VM'er ikke kan migreres.
7. Installer godkendte opdateringer.
8. Genstart værten, hvis nødvendigt.
9. Verificer kernel, netværk, storage og cluster membership.
10. Afslut maintenance mode.
11. Fortsæt til næste vært, hvis alle kontroller er bestået.
12. Generer en vedligeholdelsesrapport.

Der må ikke fortsættes til næste vært, hvis den foregående vært ikke er stabil.

En mislykket opdatering skal resultere i en tydelig fejlstatus og en kontrolleret recovery-procedure. Automatisk package rollback må kun anvendes, hvor det er dokumenteret sikkert.

## 21. Disaster Recovery Engine

Brugeren skal kunne oprette Recovery Plans med:

- Primært og sekundært datacenter.
- Beskyttede VM'er.
- RPO og RTO.
- Replikeringsinterval.
- Storage mapping.
- Network mapping.
- IP-adresser på reserveplaceringen.
- Opstartsrækkefølge.
- Afhængigheder mellem tjenester.
- Health checks.
- Manuel eller politisk godkendt automatisk failover.
- Isoleret failover-test.
- Reverse replication og failback.

Systemet skal gemme det faktiske opnåede RPO og RTO ved hver test eller failover.

Automatisk failover skal afvises, hvis primær vært eller primært datacenter ikke kan isoleres sikkert.

## 22. Intelligent Resource Scheduler

Udvikl en central policy engine, der kan evaluere:

- CPU-belastning.
- RAM-forbrug.
- Storage latency.
- Tilgængelige IOPS.
- Netværksbelastning.
- Hardwaretilstand.
- Ledig HA-kapacitet.
- VM-affinitet.
- CPU-kompatibilitet.
- GPU- og passthrough-krav.
- Energiforbrug.
- Migrationens forventede omkostning.

Scheduler skal have tre tilstande:

**Manual:** Administratoren vælger selv placering.

**Advisory:** Systemet foreslår optimeringer og viser begrundelsen.

**Automatic:** Systemet udfører tilladte optimeringer inden for godkendte politikker.

Brug hysterese, cooldown og samtidighedsgrænser, så VM'er ikke flyttes konstant mellem værter.

Undgå konkurrerende beslutninger mellem platformens scheduler og Proxmox' native load balancer.

## 23. Job Engine

Alle længerevarende opgaver skal afvikles gennem en persistent jobmotor.

Det gælder blandt andet installation, migration, backup, restore, snapshots, downloads, konvertering, updates og disaster recovery.

Jobstatus:

- Queued
- Validating
- Running
- Waiting for approval
- Retrying
- Paused
- Completed
- Failed
- Cancelled
- Recovery required

Hver opgave skal have job-ID, bruger, destination, timestamps, progress, log, fejlbeskrivelse og relevante provider-task-ID'er.

Jobmotoren skal kunne genoptage overvågningen af eksisterende opgaver efter en genstart.

Destruktive opgaver skal være idempotente, have ressource-locking og valideres mod den aktuelle infrastrukturs tilstand, før der foretages genforsøg.

## 24. Brugere og roller

Standardroller:

- Super Administrator
- Datacenter Administrator
- Cluster Administrator
- Infrastructure Operator
- Backup Administrator
- Network Administrator
- Storage Administrator
- Support Technician
- Auditor
- Read Only
- Self-Service User

Rettigheder skal kunne tildeles på individuelle ressourcer og arves gennem hierarkiet.

Særligt kritiske handlinger, eksempelvis sletning af backupdatastores, diskformatering og cross-site failover, skal understøtte ekstra godkendelse.

## 25. Databasemodel

Opret separate, relationelle entiteter for:

- Organizations
- Datacenters
- Clusters
- Hosts
- Virtual machines
- Containers
- Virtual disks
- Physical disks
- Storage repositories
- Networks
- IP pools
- Content library
- Backup servers
- Backup jobs
- Backup snapshots
- Replication jobs
- Recovery plans
- Resource policies
- Users
- Roles
- Permissions
- API tokens
- Tasks
- Events
- Alerts
- Audit logs
- Hardware inventory
- Capability registry
- Encrypted credential references

Ressourcer skal have globalt entydige ID'er. En VMID må ikke alene anvendes som global identifikation, da samme VMID kan eksistere i flere klynger.

## 26. API og automatisering

Implementer et versioneret API, eksempelvis:

- GET /api/v1/datacenters
- GET /api/v1/clusters
- GET /api/v1/hosts
- GET /api/v1/vms
- POST /api/v1/vms
- POST /api/v1/vms/:id/start
- POST /api/v1/vms/:id/migrate
- POST /api/v1/vms/:id/backup
- GET /api/v1/storage
- GET /api/v1/networks
- POST /api/v1/content/download
- GET /api/v1/backups
- POST /api/v1/restore
- GET /api/v1/tasks
- GET /api/v1/alerts
- GET /api/v1/metrics
- POST /api/v1/recovery-plans/:id/test
- POST /api/v1/recovery-plans/:id/failover

Alle ændringer skal valideres gennem backendens adgangskontrol, også når handlingen udføres via API i stedet for webinterfacet.

## 27. Installation og onboarding

Projektet skal indeholde:

- Automatisk installationsscript.
- Docker Compose-konfiguration.
- Alternativ systemd-installation.
- Automatisk databaseinitialisering og migrationer.
- Førstegangsopsætning af administrator.
- Automatisk generering af hemmeligheder.
- TLS-konfiguration.
- Health checks.
- Opdateringsmekanisme.
- Backup og restore af administrationsplatformen.
- Dokumenteret afinstallationsprocedure.

Ved første login skal administratoren kunne registrere eksisterende Proxmox-værter, PDM og PBS med hostname/IP, API-token og valideret TLS-certifikat.

Discovery skal indlæse eksisterende infrastruktur uden automatisk at ændre konfigurationen.

Bare-metal-installation af nye værter skal foregå separat med eksplicit bekræftelse af måldiske og risiko for datatab.

## 28. Projektstruktur

Anvend et monorepository:

    virtualization-platform/
      frontend/
      backend/
        api/
        auth/
        providers/
          proxmox-ve/
          proxmox-pdm/
          proxmox-pbs/
          hardware/
          import/
        inventory/
        jobs/
        scheduler/
        networking/
        storage/
        backups/
        recovery/
        monitoring/
        policies/
      agent/
      migrations/
      deployment/
      scripts/
      tests/
      docs/

Alle moduler skal have dokumenterede interfaces og enhedstests.

## 29. Sikkerheds- og stabilitetskrav

- Backend skal validere alle brugerinput.
- Ingen ukontrolleret shell execution.
- Alle eksterne API-forbindelser skal anvende verificeret TLS.
- Management API må ikke som standard eksponeres direkte mod internettet.
- Krypterede secrets og rotation af API-tokens.
- Rate limiting og beskyttelse mod brute force.
- Beskyttelse mod CSRF, XSS, SQL injection og SSRF.
- Audit logging med aktør, handling og resultat.
- Separate credentials til produktion og backup.
- Beskyttelse mod samtidige modstridende handlinger.
- Status på utilgængelige værter skal markeres som ukendt med tidspunkt for seneste kontakt.
- Ingen automatisk destruktiv handling ved timeout eller mistet forbindelse.
- Understøttelse af backup og gendannelse af selve administrationsplatformen.
- Respekt for Proxmox' licensvilkår og eventuelle tredjepartslicenser.

## 30. Definition of Done

Platformen må ikke betragtes som færdig, før følgende er demonstreret i et reelt testmiljø:

- Mindst to selvstændige Proxmox-klynger kan administreres samtidigt.
- Eksisterende VM'er opdages uden at blive ændret.
- Windows-VM, Linux-VM og LXC-container kan oprettes og administreres.
- ISO-batchdownload fungerer og afviser forkert checksum.
- En eksisterende XCP-ng-VM og VMware-VM kan importeres gennem understøttede importmetoder.
- Browserkonsollen fungerer uden gæstens netværksforbindelse.
- VM- og storage migration er testet.
- Rolling updates er gennemført med validering og stop ved fejl.
- Fysisk værtsnedbrud er testet med HA.
- Backup, verifikation, full restore, disk restore og file restore er testet.
- Automatisk restore test fungerer på isoleret netværk.
- Off-site replikering og disaster recovery er testet.
- Split-brain-forhindring er valideret.
- Administrationsplatformen kan selv gendannes fra backup.
- RBAC og adgangsisolering er testet.
- Jobs kan håndteres efter backend- og databasegenstart.
- Produktions-VM'er fortsætter ved nedbrud på administrationsplatformen.

Opret en feature registry med ID 001–100. Hver funktion skal have dokumenterede afhængigheder, implementeringsstatus, teststatus, nødvendige rettigheder og understøttede versioner.

Status skal være én af:

- Not implemented
- In development
- Experimental
- Unsupported on current environment
- Implemented
- Production validated

En funktion må ikke markeres Production validated alene på baggrund af mocktests.

## 31. Instruktion til Codex

Start med at undersøge eksisterende repository og afhængigheder.

Implementer derefter platformen i følgende rækkefølge:

1. Infrastruktur, database, autentifikation og sikkerhedsmodel.
2. PVE-, PDM- og PBS-adapters samt capability discovery.
3. Inventory, dashboard og ressourcetræ.
4. VM-, container-, host-, storage- og netværksadministration.
5. ISO-katalog, import, eksport og browserkonsol.
6. Jobmotor, backup, restore og recovery.
7. HA, replikering og migration.
8. Rolling updates, scheduler og disaster recovery.
9. Avancerede enterpriseintegrationer.
10. Integrationstests, sikkerhedstest og produktionsvalidering.

Implementeringsrækkefølgen er ikke en reduktion af projektets scope. Alle 100 krav skal være registreret fra begyndelsen.

Undersøg de faktiske API-endpoints og deres dokumentation, før integrationerne implementeres. Opfind ikke endpoints, og vis ikke funktioner som virksomme, hvis de ikke er implementeret.

Alle almindeligt understøttede funktioner skal implementeres og testes som reelle produktionsfunktioner. Funktion 53, Synkron Fault Tolerance, skal håndteres som særskilt R&D, indtil den er teknisk valideret.

Det endelige mål er en komplet central virtualiseringsplatform, hvor administratoren kan håndtere hele sin infrastruktur fra ét webpanel.