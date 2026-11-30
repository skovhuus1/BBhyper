# Roadmap

Hele produktets omfang står i [Master-MVP v1.0](docs/specifikation.md). Hvert nummereret funktionskrav har sin egen GitHub-sag og sine acceptkriterier i [kravregistret](FEATURE-REGISTRY.md).

| Milepæl | Leverancer | Bevis for afslutning |
|---|---|---|
| 1 · Fundament | GitHub, CI, Debian-distribution, ét ISO, installer, lokal konsol, nodeagent og første KVM-VM | Installer fra mediet, boot installeret system, start en faktisk KVM-gæst og verificér lokal konsol og status |
| 2 · Management og installation | API, web, inventar, VM- og containerstyring, SSH-bootstrap og Update Center | Installér en ekstra node fra webpanelet og dokumentér mTLS, genoptagelse og håndtering af lokale pakker |
| 3 · Storage og networking | Storage- og netværksmotor, lokale og distribuerede backends, ISO-katalog, browser og unattended installation | Afprøv hver backend og gennemfør en verificeret ISO-installation med sikker oprydning |
| 4 · Cluster | etcd/Raft, quorum, fencing, ownership, migration og scheduler | Gennemfør migration på belastede gæster og validér skriveejerskab under klyngefejl |
| 5 · Backup og recovery | Universal backup, destinationer, CBT, integritet, restore og metadata recovery | Gendan VM, disk, fil og platform efter fejl, og verificér protokoller separat |
| 6 · Enterprise | HA, DR, replikering, rolling updates, hardware, monitoring, politikker og integrationer | Afprøv automatiserede forløb og sikker fejlstop i en komplet testklynge |
| 7 · Produktionsvalidering | Hardwarematrix, belastning, sikkerhed, signerede builds og releases | Verificér alle kriterier i §46 og dokumentér særskilt produktionsbevis for Fault Tolerance |
